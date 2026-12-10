package commands

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/backupfmt"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

// BackupOptions controls one archive write.
type BackupOptions struct {
	Name    string
	Output  string
	Format  string
	NoHome  bool
	JSON    bool
	Rootful bool
}

// BackupResult carries the single action row produced by a backup run.
type BackupResult struct {
	Results []ActionResult
}

// BackupCommand writes portable container archives from stopped containers.
type BackupCommand struct {
	cfg              *config.Values
	containerManager containermanager.ContainerManager
}

// NewBackupCommand builds a backup command bound to one container-manager scope.
func NewBackupCommand(cfg *config.Values, cm containermanager.ContainerManager) *BackupCommand {
	return &BackupCommand{cfg: cfg, containerManager: cm}
}

// Envelope returns the stable action envelope for this result.
func (r *BackupResult) Envelope() ActionEnvelope {
	if r == nil {
		return NewActionEnvelope(backupActionName, false, nil, nil)
	}
	return NewActionEnvelope(backupActionName, false, r.Results, nil)
}

// Run writes a backup and emits its action envelope in JSON mode.
func (c *BackupCommand) Run(ctx context.Context, w io.Writer, opts BackupOptions) error {
	result, err := c.Execute(ctx, opts)
	envelope := result.Envelope()
	if opts.JSON {
		scope := ActionEnvelopeScope{Rootful: opts.Rootful}
		if c != nil && c.containerManager != nil {
			scope.Manager = c.containerManager.Name()
		}
		return WriteActionEnvelopeResult(w, envelope, err, scope, "backup failed")
	}
	if err != nil {
		return fmt.Errorf("failed to back up container: %w", err)
	}
	if !envelope.OK {
		return fmt.Errorf("backup failed: %d target(s)", envelope.Summary.Failed)
	}
	for _, row := range envelope.Results {
		ui.DefaultLogger.Info("backed up", "name", row.Name, "archive", row.Archive)
	}
	return nil
}

//nolint:gocognit,funlen,gocyclo,cyclop,nonamedreturns // named returns let deferred cleanup update the final error
func (c *BackupCommand) Execute(ctx context.Context, opts BackupOptions) (result *BackupResult, err error) {
	if c == nil || c.containerManager == nil {
		return nil, errors.New("backup requires a container manager")
	}
	if !validContainerName(opts.Name) {
		return nil, fmt.Errorf("invalid container name %q", opts.Name)
	}

	managerName := c.containerManager.Name()
	result = &BackupResult{Results: []ActionResult{{
		Name:    opts.Name,
		Manager: managerName,
		Rootful: opts.Rootful,
		Action:  backupActionName,
	}}}
	row := &result.Results[0]

	fail := func(code, detail string, cause error) (*BackupResult, error) {
		row.Status = ActionFailed
		row.StatusCode = code
		row.Detail = SanitizeDetail(detail)
		if cause == nil {
			cause = errors.New(detail)
		}
		return result, cause
	}

	profile, extension, formatErr := backupResolveFormat(opts.Format)
	if formatErr != nil {
		return fail(StatusCodeInvalidInput, formatErr.Error(), formatErr)
	}

	ctx, err = SweepBefore(ctx, c.containerManager, opts.Name)
	if err != nil {
		code := StatusCodeManagerError
		if _, removed := errors.AsType[*RemovedError](err); removed {
			code = StatusCodeNotFound
		}
		return fail(code, err.Error(), err)
	}

	// The sweep has just read the box, and backup reads it before changing
	// anything.
	inspect, inspectErr := sweptInspect(ctx, c.containerManager, opts.Name)
	if inspectErr != nil {
		code := StatusCodeManagerError
		if errors.Is(inspectErr, containermanager.ErrContainerNotFound) {
			code = StatusCodeNotFound
		}
		return fail(code, fmt.Sprintf("failed to inspect container: %v", inspectErr), inspectErr)
	}
	if inspect == nil {
		cause := errors.New("container inspect returned no data")
		return fail(StatusCodeManagerError, cause.Error(), cause)
	}
	if inspect.ContainerStatus != backupStoppedStatus && inspect.ContainerStatus != backupCreatedStatus {
		detail := fmt.Sprintf("container must be stopped for backup (status %q)", inspect.ContainerStatus)
		return fail(StatusCodeInvalidState, detail, errors.New(detail))
	}
	desktopBaseDir := userenv.LoadTargetUserEnvironment(ctx).DesktopEntryBaseDir
	_, markerFiles := sweptRead(ctx, opts.Name)
	var record *CreateRecord
	var recordErr error
	if markerFiles == nil {
		record, markerFiles, recordErr = readCreateRecord(ctx, c.containerManager, inspect,
			managerName, opts.Name, opts.Rootful, desktopBaseDir)
	} else {
		record, recordErr = createRecord(inspect, markerFiles, managerName, opts.Name, opts.Rootful, desktopBaseDir)
	}
	if recordErr != nil {
		return fail(StatusCodeManagerError, recordErr.Error(), recordErr)
	}
	if _, bootstrapped := markerFiles[containermanager.MarkerBootstrapped]; !bootstrapped {
		// Its filesystem is still the unprovisioned image, and not every
		// engine can commit a container that has never run. A rootless
		// nerdctl container quick-started before its first boot shows
		// "exited", so the marker, not the status, decides.
		detail := "container has never been started; start it once and stop it before backup"
		return fail(StatusCodeInvalidState, detail, errors.New(detail))
	}
	if inspect.ContainerID == "" {
		cause := errors.New("container has no id to commit")
		return fail(StatusCodeManagerError, cause.Error(), cause)
	}

	locked, lockErr := sweptLockState(ctx, c.containerManager, inspect, opts.Name)
	if lockErr != nil {
		return fail(StatusCodeLockStateUnknown, lockErr.Error(), lockErr)
	}

	customHome := backupCustomHome(inspect)
	homeDir, sourceHome, homeReason, homeIncluded, homeErr := backupHomePolicy(opts, customHome)
	if homeErr != nil {
		return fail(StatusCodeManagerError, homeErr.Error(), homeErr)
	}
	row.HomeIncluded = homeIncluded

	records, auditErr := auditExportIndex(ctx)
	if auditErr != nil {
		detail := fmt.Sprintf("failed to audit export index: %v", auditErr)
		return fail(StatusCodeManagerError, detail, auditErr)
	}
	owner := ExportOwner{Container: opts.Name, Manager: managerName, Rootful: opts.Rootful}
	exports := make([]backupfmt.ExportRecord, 0, len(records))
	for _, record := range records {
		if sameExportOwner(record.Owner, owner) {
			exports = append(exports, toBackupExportRecord(record))
		}
	}
	row.Exports = len(exports)

	outputPath, outputErr := backupResolveOutput(opts.Output, opts.Name, extension)
	if outputErr != nil {
		return fail(StatusCodeManagerError, outputErr.Error(), outputErr)
	}
	outputDir := filepath.Dir(outputPath)
	if homeIncluded && pathWithin(homeDir, outputPath) {
		detail := "archive output is inside the custom home; choose an output path outside it or use --no-home"
		return fail(StatusCodeInvalidInput, detail, nil)
	}
	if err := backupNoSymlinkComponents(outputDir); err != nil {
		return fail(StatusCodeManagerError, err.Error(), err)
	}
	createdDirs := backupMissingDirs(outputDir)
	if err := os.MkdirAll(outputDir, 0o750); err != nil {
		detail := fmt.Sprintf("failed to create archive directory: %v", err)
		return fail(StatusCodeManagerError, detail, err)
	}
	if uid, gid, ok := config.EscalatedTargetOwner(); ok {
		for _, dir := range createdDirs {
			if err := os.Lchown(dir, uid, gid); err != nil {
				detail := fmt.Sprintf("failed to hand archive directory %s to target user: %v", dir, err)
				return fail(StatusCodeManagerError, detail, err)
			}
		}
	}
	if err := backupNoSymlinkComponents(outputDir); err != nil {
		return fail(StatusCodeManagerError, err.Error(), err)
	}
	if err := backupCheckDestination(outputPath); err != nil {
		return fail(StatusCodeManagerError, err.Error(), err)
	}

	tempDir, err := os.MkdirTemp(outputDir, ".otter-backup-*")
	if err != nil {
		detail := fmt.Sprintf("failed to create temporary archive directory: %v", err)
		return fail(StatusCodeManagerError, detail, err)
	}

	tag := backupTag(opts.Name)
	var cleanupErrs []error
	cleanupDone := false
	tagCommitted := false
	workSucceeded := false
	cleanup := func() {
		if cleanupDone {
			return
		}
		cleanupDone = true
		if tagCommitted {
			cleanupCtx, cancel := archiveCleanupContext(ctx)
			defer cancel()
			if removeErr := c.containerManager.RemoveImage(cleanupCtx, tag, true); removeErr != nil {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("remove temporary image tag %s: %w", tag, removeErr))
			}
		}
		if tempDir != "" {
			if removeErr := os.RemoveAll(tempDir); removeErr != nil {
				cleanupErrs = append(cleanupErrs, fmt.Errorf("remove temporary backup directory: %w", removeErr))
			}
		}
	}
	defer func() {
		cleanup()
		if len(cleanupErrs) == 0 {
			return
		}
		details := make([]string, 0, len(cleanupErrs))
		for _, cleanupErr := range cleanupErrs {
			details = append(details, cleanupErr.Error())
		}
		detail := SanitizeDetail("backup cleanup failed: " + strings.Join(details, "; "))
		if workSucceeded {
			row.Status = ActionFailed
			row.StatusCode = StatusCodeCleanupError
			row.Detail = detail
			err = errors.Join(err, errors.New(detail))
			return
		}
		row.Detail = SanitizeDetail(row.Detail + "; " + detail)
		err = errors.Join(err, errors.New(detail))
	}()

	imageTarPath := filepath.Join(tempDir, "image.tar")
	if err := c.containerManager.Commit(ctx, inspect.ContainerID, tag); err != nil {
		detail := fmt.Sprintf("failed to commit temporary image: %v", err)
		return fail(StatusCodeManagerError, detail, err)
	}
	tagCommitted = true
	if err := c.containerManager.SaveImage(ctx, tag, imageTarPath); err != nil {
		detail := fmt.Sprintf("failed to save temporary image: %v", err)
		return fail(StatusCodeManagerError, detail, err)
	}

	hostname := backupHostname(inspect.ContainerHostname, opts.Name, c.cfg)
	manifest := backupfmt.Manifest{
		Kind:      backupfmt.Kind,
		Profile:   profile,
		Version:   backupfmt.Version,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Source: backupfmt.Source{
			Name:               opts.Name,
			Image:              cmp.Or(record.Image, inspect.ContainerImage),
			Manager:            managerName,
			Rootful:            opts.Rootful,
			Hostname:           hostname,
			Platform:           record.Platform,
			Shell:              backupShell(record.Shell),
			Init:               record.Init,
			GPU:                backupGPU(record.GPU),
			Unshare:            backupfmt.Unshare(record.Unshare),
			Home:               sourceHome,
			HomeIncluded:       homeIncluded,
			HomeIncludedReason: homeReason,
			Volumes:            record.Volumes,
			AdditionalFlags:    record.AdditionalFlags,
			ExtraPackages:      record.ExtraPackages,
			Memory:             record.Memory,
			Swap:               record.Swap,
			Cpuset:             record.Cpuset,
			CPUThreads:         record.CPUThreads,
			PidsLimit:          record.PidsLimit,
			UsernsNoLimit:      record.UsernsNoLimit,
			Nopasswd:           record.Nopasswd,
			AlwaysPull:         false,
			GenerateEntry:      record.Entry,
			PreInitHooks:       record.PreInitHooks,
			PostInitHooks:      record.PostInitHooks,
			HomeMapping:        record.HomeMapping,
			ClonedFrom:         backupCloneOrigin(record.ClonedFrom),
		},
		Locked:  locked,
		Exports: exports,
	}

	archiveTemp := filepath.Join(tempDir, "archive"+extension)
	if err := backupWriteArchive(archiveTemp, manifest, imageTarPath, homeDir, tempDir, exports); err != nil {
		detail := fmt.Sprintf("failed to write archive: %v", err)
		return fail(StatusCodeManagerError, detail, err)
	}
	archive, openErr := backupfmt.Open(archiveTemp)
	if openErr != nil {
		detail := fmt.Sprintf("archive validation failed: %v", openErr)
		return fail(StatusCodeManagerError, detail, openErr)
	}
	_, probeErr := archive.Probe()
	closeErr := archive.Close()
	if probeErr != nil {
		detail := fmt.Sprintf("archive validation failed: %v", probeErr)
		return fail(StatusCodeManagerError, detail, probeErr)
	}
	if closeErr != nil {
		detail := fmt.Sprintf("failed to close archive probe: %v", closeErr)
		return fail(StatusCodeManagerError, detail, closeErr)
	}
	if err := backupCheckDestination(outputPath); err != nil {
		return fail(StatusCodeManagerError, err.Error(), err)
	}
	if err := os.Rename(archiveTemp, outputPath); err != nil {
		detail := fmt.Sprintf("failed to finalize archive: %v", err)
		return fail(StatusCodeManagerError, detail, err)
	}

	row.Archive = outputPath
	row.Status = ActionChanged
	row.Detail = "archive created"
	workSucceeded = true
	return result, nil
}

func backupWriteArchive(
	path string,
	manifest backupfmt.Manifest,
	imageTarPath, homeDir, tempDir string,
	exports []backupfmt.ExportRecord,
) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("create temporary archive: %w", err)
	}
	committed := false
	defer func() {
		_ = file.Close()
		if !committed {
			_ = os.Remove(path)
		}
	}()

	if err := backupfmt.Write(file, backupfmt.WriteSpec{
		Manifest:     manifest,
		ImageTarPath: imageTarPath,
		HomeDir:      homeDir,
		Exports:      exports,
		TempDir:      tempDir,
	}); err != nil {
		return fmt.Errorf("write archive stream: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		return fmt.Errorf("set archive permissions: %w", err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync archive: %w", err)
	}
	if uid, gid, ok := config.EscalatedTargetOwner(); ok {
		if err := syscall.Fchown(int(file.Fd()), uid, gid); err != nil {
			return fmt.Errorf("hand archive to target user: %w", err)
		}
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close archive: %w", err)
	}
	committed = true
	return nil
}

func backupResolveFormat(value string) (string, string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		value = backupfmt.ProfileOCB
	}
	profile, err := backupfmt.ParseProfile(value)
	if err != nil {
		return "", "", fmt.Errorf("invalid archive format: %w", err)
	}
	extension, err := backupfmt.ProfileExtension(profile)
	if err != nil {
		return "", "", fmt.Errorf("resolve archive profile extension: %w", err)
	}
	return profile, extension, nil
}

// backupResolveOutput applies the profile extension to the destination. An
// explicit path keeps a matching suffix and gets the chosen one appended
// otherwise; only the auto-generated name is built from scratch.
func backupResolveOutput(output, name, extension string) (string, error) {
	switch {
	case output == "":
		output = fmt.Sprintf("%s-%s%s", name, time.Now().UTC().Format("20060102T150405Z"), extension)
	case strings.TrimSpace(output) == "":
		return "", errors.New("archive output path is empty")
	case !strings.HasSuffix(strings.ToLower(output), extension):
		output += extension
	}
	abs, err := filepath.Abs(output)
	if err != nil {
		return "", fmt.Errorf("resolve archive output path: %w", err)
	}
	return filepath.Clean(abs), nil
}

func backupCheckDestination(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlinked archive destination %s", path)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular archive destination %s", path)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect archive destination: %w", err)
	}
	return nil
}

func backupNoSymlinkComponents(path string) error {
	current := filepath.Clean(path)
	for {
		info, err := os.Lstat(current)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink component %s", current)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return nil
		}
		current = parent
	}
}

// backupMissingDirs lists the path components that MkdirAll will create,
// starting at the deepest component and stopping at the first existing parent.
// Only these directories need target-owner repair after an escalated backup.
func backupMissingDirs(dir string) []string {
	var missing []string
	for current := filepath.Clean(dir); current != "" && current != string(os.PathSeparator); current = filepath.Dir(current) {
		if _, err := os.Lstat(current); err == nil {
			break
		}
		missing = append(missing, current)
	}
	return missing
}

func backupCustomHome(inspect *containermanager.InspectResult) string {
	return strings.TrimSpace(inspect.ContainerCustomHomeSource)
}

func backupCanonicalHomePath(value string) (string, error) {
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("custom home %q must be an absolute path", value)
	}
	clean := filepath.Clean(value)
	if clean != value {
		return "", fmt.Errorf("custom home %q must be a canonical path", value)
	}
	return clean, nil
}

func backupHomePolicy(
	opts BackupOptions,
	customHome string,
) (string, string, string, bool, error) {
	if customHome == "" {
		return "", "", backupHomeReasonNone, false, nil
	}
	if opts.NoHome {
		return "", customHome, backupHomeReasonNoHome, false, nil
	}
	clean, err := backupValidateHomeDir(customHome)
	if err != nil {
		return "", "", "", false, err
	}
	return clean, clean, backupHomeReasonCustom, true, nil
}

func backupValidateHomeDir(path string) (string, error) {
	clean, err := backupCanonicalHomePath(path)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", fmt.Errorf("inspect custom home: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("custom home %s must be a real directory", clean)
	}
	if err := backupNoSymlinkComponents(clean); err != nil {
		return "", err
	}
	return clean, nil
}

// backupHostname records the container's hostname, falling back to the
// configured default and then to one derived from the container name when the
// engine reports a value the backup format would reject.
func backupHostname(value, fallback string, cfg *config.Values) string {
	if config.ValidHostname(value) {
		return value
	}
	if cfg != nil && config.ValidHostname(cfg.DefaultHostname) {
		return cfg.DefaultHostname
	}
	return config.HostnameLabel(fallback)
}

func backupShell(value string) string {
	value = strings.TrimSpace(value)
	if value != "" {
		value = filepath.Base(value)
	}
	switch strings.ToLower(value) {
	case shellBash, shellZsh, shellFish, shellNu:
		return strings.ToLower(value)
	default:
		return ""
	}
}

func backupGPU(value string) string {
	switch value {
	case "", gpuMesa, gpuNvidia, gpuNvidiaToolkit:
		return value
	default:
		return ""
	}
}

// backupTag returns a temporary image reference. It is a repository name, not
// repository:tag, and repository names must be lowercase, so the timestamp
// separator is a literal lowercase "t".
func backupTag(name string) string {
	return backupTagPrefix + strings.ToLower(name) + "-" + time.Now().UTC().Format("20060102t150405.000000000")
}

//nolint:gocognit,cyclop,funlen,gocyclo // index traversal keeps every validation check at the point of use
func auditExportIndex(ctx context.Context) ([]ExportRecord, error) {
	paths, err := newExportPaths(ctx)
	if err != nil {
		return nil, err
	}
	indexRoot, err := paths.safePath(paths.indexRoot)
	if err != nil {
		return nil, err
	}
	managerEntries, err := os.ReadDir(indexRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []ExportRecord{}, nil
		}
		return nil, fmt.Errorf("read export index: %w", err)
	}

	records := make([]ExportRecord, 0)
	seenPaths := make(map[string]struct{})
	for _, managerEntry := range managerEntries {
		if managerEntry.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("refusing symlinked export index entry %s", managerEntry.Name())
		}
		if !managerEntry.IsDir() {
			return nil, fmt.Errorf("unexpected non-directory entry in export index: %s", managerEntry.Name())
		}
		managerName := managerEntry.Name()
		if err := backupValidOwnerPart(managerName); err != nil {
			return nil, fmt.Errorf("invalid export manager bucket %q: %w", managerName, err)
		}
		switch managerName {
		case managerPodman, managerDocker, managerNerdctl:
		default:
			return nil, fmt.Errorf("unsupported export manager bucket %q", managerName)
		}

		managerDir := filepath.Join(indexRoot, managerName)
		modeEntries, err := os.ReadDir(managerDir)
		if err != nil {
			return nil, fmt.Errorf("read export index %s: %w", managerDir, err)
		}
		for _, modeEntry := range modeEntries {
			if modeEntry.Type()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("refusing symlinked export index entry %s", filepath.Join(managerDir, modeEntry.Name()))
			}
			if !modeEntry.IsDir() {
				return nil, fmt.Errorf("unexpected non-directory entry in export index: %s", filepath.Join(managerDir, modeEntry.Name()))
			}
			modeName := modeEntry.Name()
			if modeName != rootfulValue && modeName != rootlessValue {
				return nil, fmt.Errorf("unsupported export mode bucket %q", modeName)
			}

			modeDir := filepath.Join(managerDir, modeName)
			containerEntries, err := os.ReadDir(modeDir)
			if err != nil {
				return nil, fmt.Errorf("read export index %s: %w", modeDir, err)
			}
			for _, containerEntry := range containerEntries {
				if containerEntry.Type()&os.ModeSymlink != 0 {
					return nil, fmt.Errorf("refusing symlinked export index entry %s", filepath.Join(modeDir, containerEntry.Name()))
				}
				if !containerEntry.IsDir() {
					return nil, fmt.Errorf("unexpected non-directory entry in export index: %s", filepath.Join(modeDir, containerEntry.Name()))
				}
				containerName := containerEntry.Name()
				if err := backupValidOwnerPart(containerName); err != nil {
					return nil, fmt.Errorf("invalid export container bucket %q: %w", containerName, err)
				}

				ownerDir := filepath.Join(modeDir, containerName)
				files, err := os.ReadDir(ownerDir)
				if err != nil {
					return nil, fmt.Errorf("read export index %s: %w", ownerDir, err)
				}
				expectedOwner := ExportOwner{
					Container: containerName,
					Manager:   managerName,
					Rootful:   modeName == rootfulValue,
				}
				for _, file := range files {
					filePath := filepath.Join(ownerDir, file.Name())
					if file.Type()&os.ModeSymlink != 0 {
						return nil, fmt.Errorf("refusing symlinked export record %s", filePath)
					}
					if file.IsDir() || !file.Type().IsRegular() {
						return nil, fmt.Errorf("unexpected non-regular export record %s", filePath)
					}
					if !strings.HasSuffix(file.Name(), ".json") {
						return nil, fmt.Errorf("unexpected export index file %s", filePath)
					}
					data, err := os.ReadFile(filePath)
					if err != nil {
						return nil, fmt.Errorf("read export record %s: %w", filePath, err)
					}
					var record ExportRecord
					if err := decodeBackupExportRecord(data, &record); err != nil {
						return nil, fmt.Errorf("invalid export record %s: %w", filePath, err)
					}
					if err := backupValidateAuditedRecord(&record, expectedOwner); err != nil {
						return nil, fmt.Errorf("invalid export record %s: %w", filePath, err)
					}
					if expected := paths.recordFile(record.Owner, record.Path); expected != filePath {
						return nil, fmt.Errorf("non-canonical export record filename %s", filePath)
					}
					if !filepath.IsAbs(record.Path) {
						record.Path = filepath.Join(paths.home, record.Path)
					}
					safePath, err := paths.safePath(record.Path)
					if err != nil {
						return nil, fmt.Errorf("unsafe export path in %s: %w", filePath, err)
					}
					record.Path = safePath
					if err := backupCheckExportMetadata(record); err != nil {
						return nil, fmt.Errorf("export record %s: %w", filePath, err)
					}
					if _, duplicate := seenPaths[safePath]; duplicate {
						return nil, fmt.Errorf("duplicate export path %s", safePath)
					}
					seenPaths[safePath] = struct{}{}
					records = append(records, record)
				}
			}
		}
	}

	slices.SortFunc(records, func(a, b ExportRecord) int {
		if order := strings.Compare(a.Owner.Container, b.Owner.Container); order != 0 {
			return order
		}
		return strings.Compare(a.Path, b.Path)
	})
	return records, nil
}

//nolint:wrapcheck // decoder errors are wrapped by the audit caller with the record path
func decodeBackupExportRecord(data []byte, record *ExportRecord) error {
	if err := backupCheckJSONDuplicateKeys(data); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(record); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

//nolint:gocognit,wrapcheck // recursive JSON key walk stays local and strict
func backupCheckJSONDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		delim, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := make(map[string]struct{})
			for dec.More() {
				keyToken, err := dec.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok {
					return errors.New("non-string JSON object key")
				}
				if _, duplicate := seen[key]; duplicate {
					return fmt.Errorf("duplicate JSON key %q", key)
				}
				seen[key] = struct{}{}
				if err := walk(); err != nil {
					return err
				}
			}
			end, err := dec.Token()
			if err != nil {
				return err
			}
			if end != json.Delim('}') {
				return errors.New("unterminated JSON object")
			}
			return nil
		case '[':
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			end, err := dec.Token()
			if err != nil {
				return err
			}
			if end != json.Delim(']') {
				return errors.New("unterminated JSON array")
			}
			return nil
		default:
			return fmt.Errorf("unexpected JSON delimiter %q", delim)
		}
	}
	if err := walk(); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("trailing JSON value")
		}
		return err
	}
	return nil
}

func backupValidOwnerPart(value string) error {
	if value == "" || value == "." || value == ".." || strings.HasPrefix(value, "-") || len(value) > 128 {
		return errors.New("invalid owner name length or shape")
	}
	if strings.ContainsAny(value, "/\\\x00\n\r") {
		return errors.New("invalid owner name characters")
	}
	return nil
}

func backupValidateAuditedRecord(record *ExportRecord, expectedOwner ExportOwner) error {
	if record.Path == "" {
		return errors.New("empty export path")
	}
	if record.Version != exportIndexVersion {
		return fmt.Errorf("unsupported version %d", record.Version)
	}
	switch record.Kind {
	case exportKindBinary, exportKindApp:
	default:
		return fmt.Errorf("unsupported kind %q", record.Kind)
	}
	if err := backupValidOwnerPart(record.Owner.Container); err != nil {
		return fmt.Errorf("invalid owner container: %w", err)
	}
	if err := backupValidOwnerPart(record.Owner.Manager); err != nil {
		return fmt.Errorf("invalid owner manager: %w", err)
	}
	if !record.Owner.valid() || !sameExportOwner(record.Owner, expectedOwner) {
		return errors.New("owner does not match index bucket")
	}
	if _, err := time.Parse(time.RFC3339, record.CreatedAt); err != nil {
		return fmt.Errorf("invalid created_at: %w", err)
	}
	if _, err := time.Parse(time.RFC3339, record.UpdatedAt); err != nil {
		return fmt.Errorf("invalid updated_at: %w", err)
	}
	return nil
}

func backupCheckExportMetadata(record ExportRecord) error {
	info, err := os.Lstat(record.Path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("export target is not a regular file")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect export target: %w", err)
	}

	metadata, metaErr := readExportMetadata(record.Path)
	if metaErr == nil {
		if !metadataMatchesRecord(metadata, record) {
			return errors.New("export markers disagree with index record")
		}
		return nil
	}
	if errors.Is(metaErr, fs.ErrNotExist) {
		return nil
	}
	return fmt.Errorf("read export metadata: %w", metaErr)
}

func toBackupExportRecord(record ExportRecord) backupfmt.ExportRecord {
	base := strings.TrimSuffix(filepath.Base(record.Path), filepath.Ext(record.Path))
	requested := backupTextValue(record.Requested, backupTextValue(record.OriginalName, base, 256), 256)
	source := backupTextValue(record.Source, requested, 1024)
	originalName := backupTextValue(record.OriginalName, "", 256)

	return backupfmt.ExportRecord{
		Version:      record.Version,
		Kind:         record.Kind,
		Path:         filepath.ToSlash(record.Path),
		Source:       source,
		Icon:         filepath.ToSlash(record.Icon),
		Requested:    requested,
		OriginalName: originalName,
		ExportLabel:  backupTextValue(requested, originalName, 256),
		ExportPath:   filepath.ToSlash(filepath.Dir(record.Path)),
		ExportedAs:   backupNameValue(base, "export"),
		Sudo:         false,
		EnterFlags:   "",
		ExtraFlags:   "",
		SkipAsk:      false,
		CreatedAt:    record.CreatedAt,
		UpdatedAt:    record.UpdatedAt,
		Owner: backupfmt.ExportOwner{
			Container: record.Owner.Container,
			Manager:   record.Owner.Manager,
			Rootful:   record.Owner.Rootful,
		},
	}
}

func backupTextValue(value, fallback string, limit int) string {
	value = SanitizeDetail(value)
	value = strings.TrimSpace(strings.TrimLeft(value, "-"))
	if value == "" {
		value = SanitizeDetail(fallback)
		value = strings.TrimSpace(strings.TrimLeft(value, "-"))
	}
	if len(value) > limit {
		for limit > 0 && !utf8.RuneStart(value[limit]) {
			limit--
		}
		value = value[:limit]
	}
	return value
}

func backupAlphaNumeric(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9'
}

func backupNameValue(value, fallback string) string {
	value = SanitizeDetail(strings.TrimSpace(value))
	var b strings.Builder
	for i := range len(value) {
		ch := value[i]
		valid := backupAlphaNumeric(ch)
		if i > 0 && (ch == '_' || ch == '.' || ch == '-') {
			valid = true
		}
		if valid {
			b.WriteByte(ch)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 128 {
		out = out[:128]
	}
	out = strings.Trim(out, "._-")
	if out == "" || out == "." || out == ".." {
		out = fallback
	}
	if !backupAlphaNumeric(out[0]) {
		out = fallback + out
	}
	return out
}

// archiveCleanupContext keeps backup and restore cleanup running after the
// caller's context is cancelled (for example by Ctrl-C), because engine calls
// bound to a cancelled context fail at once and would leave temporary images
// and half-restored containers behind. The timeout still bounds the cleanup.
func archiveCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), archiveCleanupTimeout)
}

func backupCloneOrigin(origin *containermanager.CloneOrigin) *backupfmt.CloneOrigin {
	if origin == nil {
		return nil
	}
	return &backupfmt.CloneOrigin{Source: origin.Source, From: origin.From}
}
