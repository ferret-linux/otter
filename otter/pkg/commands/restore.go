package commands

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/backupfmt"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/ui"
)

// RestoreOptions is the caller-facing input for a restore operation.
type RestoreOptions struct {
	Archive     string
	Name        string
	Manager     string
	Replace     bool
	ReplaceHome bool
	NoApply     bool
	JSON        bool
	Rootful     bool
}

// RestoreResult holds the single concrete action row produced by a restore.
type RestoreResult struct {
	Results []ActionResult
	dryRun  bool
}

// RestoreCommand recreates a container from a portable container archive.
type RestoreCommand struct {
	cfg *config.Values
	cm  containermanager.ContainerManager
}

// NewRestoreCommand builds a restore command around the caller's config and
// container manager. The manager is already configured for opts.Rootful.
func NewRestoreCommand(cfg *config.Values, cm containermanager.ContainerManager) *RestoreCommand {
	return &RestoreCommand{cfg: cfg, cm: cm}
}

// Envelope returns the action envelope for this restore.
func (r *RestoreResult) Envelope() ActionEnvelope {
	if r == nil {
		return NewActionEnvelope("restore", false, nil, nil)
	}
	return NewActionEnvelope("restore", r.dryRun, r.Results, nil)
}

// restoreError carries one of the closed action status codes.
type restoreError struct {
	code   string
	detail string
}

func (e *restoreError) Error() string { return e.detail }

// restoreErr accepts either a ready detail (an error or string) or a format
// string with arguments, so call sites can wrap both static and dynamic text.
func restoreErr(code string, detailOrFormat any, args ...any) error {
	detail := fmt.Sprint(detailOrFormat)
	if format, ok := detailOrFormat.(string); ok && len(args) > 0 {
		detail = fmt.Sprintf(format, args...)
	}
	return &restoreError{code: code, detail: detail}
}

func restoreCode(err error) string {
	if failure, ok := errors.AsType[*restoreError](err); ok {
		return failure.code
	}
	return StatusCodeManagerError
}

func restoreDetail(err error) string {
	return SanitizeDetail(err.Error())
}

func restoreExtractError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return restoreErr(StatusCodeManagerError, "failed to stage restore data: %v", err)
	}
	if errors.Is(err, backupfmt.ErrPayloadDigest) || errors.Is(err, backupfmt.ErrChecksumMismatch) ||
		errors.Is(err, backupfmt.ErrChecksumSyntax) {
		return restoreErr(StatusCodeChecksumMismatch, "archive checksum verification failed: %v", err)
	}
	return restoreErr(StatusCodeUnsupportedArchive, "failed to extract archive: %v", err)
}

func restoreRow(opts RestoreOptions, manager, target, source string, homeIncluded bool, exports int) ActionResult {
	if target == "" {
		target = "restore"
	}
	if manager == "" {
		manager = unknownValue
	}
	return ActionResult{
		Name:         target,
		Manager:      manager,
		Rootful:      opts.Rootful,
		Status:       ActionChanged,
		Action:       "restore",
		Archive:      opts.Archive,
		TargetName:   target,
		SourceName:   source,
		HomeIncluded: homeIncluded,
		Exports:      exports,
	}
}

type restoreInspection struct {
	Archive       string `json:"archive"`
	Format        string `json:"format"`
	Version       int    `json:"archive_version"`
	CreatedAt     string `json:"created_at"`
	Container     string `json:"container"`
	Image         string `json:"image"`
	Manager       string `json:"manager"`
	Rootful       bool   `json:"rootful"`
	Locked        bool   `json:"locked"`
	Home          string `json:"custom_home"`
	HomeIncluded  bool   `json:"home_included"`
	AppExports    int    `json:"app_exports"`
	BinaryExports int    `json:"binary_exports"`
	ArchiveBytes  int64  `json:"archive_bytes"`
	ImageTarBytes int64  `json:"decoded_image_tar_bytes"`
	HomeFileBytes int64  `json:"custom_home_file_bytes"`
	StagingBytes  int64  `json:"restore_staging_bytes"`
}

// InspectRestoreArchive writes a metadata summary without contacting a runtime
// or extracting payloads.
func InspectRestoreArchive(path string, w io.Writer, jsonOutput bool) error {
	archive, err := backupfmt.Open(path)
	if err != nil {
		return fmt.Errorf("failed to inspect restore archive: %w", err)
	}
	defer func() { _ = archive.Close() }()
	manifest, err := archive.Manifest()
	if err != nil {
		return fmt.Errorf("failed to read restore manifest: %w", err)
	}
	sizes := archive.RestoreStagingSizes()
	info := restoreInspection{
		Archive: path, Format: archive.Profile(), Version: manifest.Version, CreatedAt: manifest.CreatedAt,
		Container: manifest.Source.Name, Image: manifest.Source.Image,
		Manager: manifest.Source.Manager, Rootful: manifest.Source.Rootful, Locked: manifest.Locked,
		Home: manifest.Source.Home, HomeIncluded: manifest.Source.HomeIncluded,
		ArchiveBytes: sizes.ArchiveBytes, ImageTarBytes: sizes.ImageTarBytes, HomeFileBytes: sizes.HomeFileBytes,
		StagingBytes: sizes.ImageTarBytes + sizes.HomeFileBytes,
	}
	for _, record := range manifest.Exports {
		switch record.Kind {
		case exportKindApp:
			info.AppExports++
		case exportKindBinary:
			info.BinaryExports++
		}
	}
	if jsonOutput {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(info); err != nil {
			return fmt.Errorf("failed to write restore inspection: %w", err)
		}
		return nil
	}
	return printRestoreInspection(w, info)
}

func printRestoreInspection(w io.Writer, info restoreInspection) error {
	encoding := map[string]string{backupfmt.ProfileOCL: "raw tar", backupfmt.ProfileOCB: "gzip", backupfmt.ProfileOCX: "Zstandard"}
	mode := rootlessValue
	if info.Rootful {
		mode = rootfulValue
	}
	locked := "No"
	if info.Locked {
		locked = "Yes"
	}
	home := "None"
	switch {
	case info.HomeIncluded:
		home = info.Home
	case info.Home != "":
		home = info.Home + " (omitted)"
	}
	_, err := fmt.Fprintf(w, `Archive
  File               %s
  Format             %s (%s)
  Archive version    %d
  Created            %s
  Archive size       %s

Source container
  Name               %s
  Image              %s
  Runtime            %s (%s)
  Locked             %s
  Custom home        %s
  Exports            %d apps, %d binaries

Restore staging
  Decoded image tar  %s
  Custom-home files  %s
  Total              %s
`, info.Archive, info.Format, encoding[info.Format], info.Version, info.CreatedAt, archiveByteSize(info.ArchiveBytes),
		info.Container, info.Image, info.Manager, mode, locked, home, info.AppExports, info.BinaryExports,
		archiveByteSize(info.ImageTarBytes), archiveByteSize(info.HomeFileBytes), archiveByteSize(info.StagingBytes))
	if err != nil {
		return fmt.Errorf("failed to write restore inspection: %w", err)
	}
	return nil
}

func archiveByteSize(size int64) string {
	const kibibyte = 1024
	value := float64(size)
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		if value < kibibyte {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
		value /= kibibyte
	}
	return fmt.Sprintf("%d B", size)
}

// PlanRestore performs only bounded backupfmt.Open+Probe reads. It never uses a
// manager, temp files, payload hashes, locks, or writes.
func PlanRestore(ctx context.Context, opts RestoreOptions) (ActionEnvelope, error) {
	_ = ctx
	target := opts.Name
	row := restoreRow(opts, unknownValue, target, "", false, 0)
	fail := func(code string, err error) (ActionEnvelope, error) {
		row.Status = ActionFailed
		row.StatusCode = code
		row.Detail = restoreDetail(err)
		return NewActionEnvelope("restore", true, []ActionResult{row}, nil), nil
	}

	if opts.Archive == "" {
		return fail(StatusCodeInvalidInput, errors.New("restore requires an archive path"))
	}
	if target != "" && !validContainerName(target) {
		return fail(StatusCodeInvalidInput, fmt.Errorf("invalid target container name %q", target))
	}

	archive, err := backupfmt.Open(opts.Archive)
	if err != nil {
		return fail(StatusCodeUnsupportedArchive, err)
	}
	defer func() { _ = archive.Close() }()

	info, err := archive.Probe()
	if err != nil {
		return fail(StatusCodeUnsupportedArchive, err)
	}
	if target == "" {
		target = info.Name
	}
	row = restoreRow(opts, info.Manager, target, info.Name, info.HomeIncluded, info.Exports)
	if !validContainerName(info.Name) {
		return fail(StatusCodeUnsupportedArchive, fmt.Errorf("archive has invalid source name %q", info.Name))
	}
	if opts.Rootful != info.Rootful {
		return fail(StatusCodeUnsupportedArchive, errors.New("root flag does not match the archive's rootful mode"))
	}
	// The CLI passes the configured manager verbatim; "autodetect" is the
	// default sentinel and is resolved only for apply. A read-only plan must
	// not reject the default configuration before that resolution occurs.
	if opts.Manager != "" && opts.Manager != config.Autodetect && opts.Manager != info.Manager {
		return fail(StatusCodeUnsupportedArchive, fmt.Errorf("archive manager %q does not match selected manager %q", info.Manager, opts.Manager))
	}

	exports, err := archive.Exports()
	if err != nil {
		return fail(StatusCodeUnsupportedArchive, err)
	}
	owner := ExportOwner{
		Container: info.Name,
		Manager:   info.Manager,
		Rootful:   info.Rootful,
	}
	for _, record := range exports {
		if record.Owner.Container != owner.Container ||
			record.Owner.Manager != owner.Manager ||
			record.Owner.Rootful != owner.Rootful {
			return fail(StatusCodeUnsupportedArchive, errors.New("archive export owner disagrees with its source"))
		}
	}

	row.Status = ActionWouldChange
	row.Detail = "would restore archive"
	return NewActionEnvelope("restore", true, []ActionResult{row}, nil), nil
}

// Run plans or applies a restore and writes its user-facing result.
func (c *RestoreCommand) Run(ctx context.Context, w io.Writer, opts RestoreOptions) error {
	result, err := c.Execute(ctx, opts)
	envelope := result.Envelope()
	if opts.NoApply {
		return writePlanResult(w, envelope, err, opts.JSON, "restore", printRestorePlan)
	}
	if opts.JSON {
		scope := ActionEnvelopeScope{Manager: opts.Manager, Rootful: opts.Rootful}
		if c != nil && c.cm != nil {
			scope.Manager = c.cm.Name()
		}
		return WriteActionEnvelopeResult(w, envelope, err, scope, "restore failed")
	}
	if err != nil {
		return fmt.Errorf("failed to restore archive: %w", err)
	}
	if !envelope.OK {
		return fmt.Errorf("restore failed: %d target(s)", envelope.Summary.Failed)
	}
	for _, row := range envelope.Results {
		ui.DefaultLogger.Info("restored", "name", row.Name, "archive", row.Archive)
	}
	return nil
}

func printRestorePlan(w io.Writer, envelope ActionEnvelope) {
	for _, result := range envelope.Results {
		switch result.Status {
		case ActionWouldChange:
			fmt.Fprintf(w, "Would restore: %s\n", result.Name)
			if result.TargetName != "" && result.TargetName != result.SourceName {
				fmt.Fprintf(w, "Rename: %s -> %s\n", result.SourceName, result.TargetName)
			}
			if result.HomeIncluded {
				fmt.Fprintln(w, "Would restore custom home")
			}
			if result.Exports > 0 {
				fmt.Fprintf(w, "Would regenerate exports: %d\n", result.Exports)
			}
		case ActionFailed:
			fmt.Fprintf(w, "Failed: %s (%s)\n", result.Name, result.StatusCode)
		}
	}
}

// Execute validates the archive, stages its payloads, recreates the container
// from a local scratch image tag, and regenerates its exports.
func (c *RestoreCommand) Execute(ctx context.Context, opts RestoreOptions) (*RestoreResult, error) {
	if opts.NoApply {
		envelope, err := PlanRestore(ctx, opts)
		if err != nil {
			return nil, err
		}
		return &RestoreResult{Results: envelope.Results, dryRun: envelope.DryRun}, nil
	}
	if c == nil || c.cm == nil {
		return nil, errors.New("container manager is required")
	}
	if c.cfg == nil {
		return nil, errors.New("config values are required")
	}

	s := &restoreRun{
		opts:    opts,
		cfg:     c.cfg,
		cm:      c.cm,
		manager: c.cm.Name(),
		target:  opts.Name,
		status:  ActionChanged,
		detail:  "restored archive",
	}
	result := &RestoreResult{Results: []ActionResult{}}
	defer func() {
		row := restoreRow(opts, s.manager, s.target, s.sourceName, s.homeIncluded, s.exportCount)
		row.Status = s.status
		row.StatusCode = s.statusCode
		row.Detail = s.detail
		result.Results = []ActionResult{row}
	}()

	if err := c.restoreApply(ctx, s); err != nil {
		s.status = ActionFailed
		s.statusCode = restoreCode(err)
		s.detail = restoreDetail(err)
	}
	return result, nil
}

// restoreRun holds all mutable state for one apply, including rollback flags.
type restoreRun struct {
	opts    RestoreOptions
	cfg     *config.Values
	cm      containermanager.ContainerManager
	manager string

	target       string
	sourceName   string
	status       string
	statusCode   string
	detail       string
	homeIncluded bool
	exportCount  int

	homePath   string
	stageHome  string
	oldHome    string
	homeMoved  bool
	homeStaged bool

	workspace   string
	imageTar    string
	scratchTag  string
	imageLoaded bool

	targetExisted    bool
	targetRemoved    bool
	containerCreated bool
	startedForExport bool

	// targetKey and targetToken are the box restore replaces; created is
	// the box it restored, once its host record is written.
	targetKey   containermanager.BoxKey
	targetToken string
	created     *containermanager.InspectResult
	lockWritten bool

	expandedPaths   []string
	generatedPaths  []string
	removedRecords  []ExportRecord
	replacedRecords []ExportRecord
	liveExports     []ExportRecord
	createOpts      CreateOptions
	originalOpts    *CreateOptions

	// privateImage is the restored container's own image name. The image
	// it named before, if any, is replacedImage: put back on rollback and
	// removed, once unused, on success.
	privateImage  string
	replacedImage string
	privateTagged bool
}

// preflightPrivateImage names the restored container's private image and
// refuses one that another container runs on. An image under that name that
// nothing uses, or that only the replaced target uses, is taken over.
func (c *RestoreCommand) preflightPrivateImage(ctx context.Context, s *restoreRun, targetPrivate string) error {
	ref, err := containermanager.PrivateImageRef(containermanager.ContainerKey(s.manager, s.opts.Rootful, s.target))
	if err != nil {
		return restoreErr(StatusCodeInvalidInput, "container name: %v", err)
	}
	s.privateImage, s.replacedImage = ref, ""
	id, exists := c.cm.ImageID(ctx, ref)
	if !exists {
		return nil
	}
	if !s.targetExisted || targetPrivate != ref {
		used, err := privateImageInUse(ctx, c.cm, ref)
		if err != nil {
			return restoreErr(StatusCodeManagerError, "failed to check the private image %s: %v", ref, err)
		}
		if used {
			return restoreErr(StatusCodeImageInUse,
				fmt.Errorf("image %s is already used by another container", ref))
		}
	}
	s.replacedImage = id
	return nil
}

//nolint:cyclop,funlen,gocognit,gocyclo // archive validation and collision checks stay explicit
func (c *RestoreCommand) restoreApply(ctx context.Context, s *restoreRun) error {
	if s.opts.Archive == "" {
		return restoreErr(StatusCodeInvalidInput, errors.New("restore requires an archive path"))
	}
	if s.target != "" && !validContainerName(s.target) {
		return restoreErr(StatusCodeInvalidInput, fmt.Errorf("invalid target container name %q", s.target))
	}

	archive, err := backupfmt.Open(s.opts.Archive)
	if err != nil {
		return restoreErr(StatusCodeUnsupportedArchive, "%v", err)
	}
	defer func() { _ = archive.Close() }()

	// Apply must finish integrity verification before any archive metadata is
	// used for a create, home, export, or lock decision.
	if err := archive.Verify(); err != nil {
		return restoreExtractError(err)
	}
	info, err := archive.Probe()
	if err != nil {
		return restoreErr(StatusCodeUnsupportedArchive, "%v", err)
	}
	s.sourceName = info.Name
	if s.target == "" {
		s.target = info.Name
	}
	s.homeIncluded = info.HomeIncluded
	if !validContainerName(s.target) || !validContainerName(info.Name) {
		return restoreErr(StatusCodeUnsupportedArchive, errors.New("archive carries an invalid container name"))
	}

	manifest, err := archive.Manifest()
	if err != nil {
		return restoreErr(StatusCodeUnsupportedArchive, "failed to read archive manifest: %v", err)
	}
	archiveExports, err := archive.Exports()
	if err != nil {
		return restoreErr(StatusCodeUnsupportedArchive, "failed to read archive exports: %v", err)
	}
	s.exportCount = len(archiveExports)

	if info.Manager != c.cm.Name() || manifest.Source.Manager != c.cm.Name() {
		return restoreErr(StatusCodeUnsupportedArchive, errors.New("archive manager does not match the active manager"))
	}
	if manifest.Source.Name != info.Name {
		return restoreErr(StatusCodeUnsupportedArchive, errors.New("archive manifest name disagrees with probe"))
	}
	if manifest.Source.Rootful != s.opts.Rootful || info.Rootful != s.opts.Rootful {
		return restoreErr(StatusCodeUnsupportedArchive, errors.New("archive rootful mode does not match the requested mode"))
	}
	if s.homeIncluded {
		s.homePath = manifest.Source.Home
	}

	sourceOwner := ExportOwner{
		Container: manifest.Source.Name,
		Manager:   manifest.Source.Manager,
		Rootful:   manifest.Source.Rootful,
	}
	targetOwner := ExportOwner{
		Container: s.target,
		Manager:   c.cm.Name(),
		Rootful:   s.opts.Rootful,
	}
	records := make([]ExportRecord, 0, len(archiveExports))
	for _, record := range archiveExports {
		if record.Kind != exportKindApp && record.Kind != exportKindBinary {
			return restoreErr(StatusCodeUnsupportedArchive, "archive has an unsupported export kind")
		}
		if record.Owner.Container != sourceOwner.Container ||
			record.Owner.Manager != sourceOwner.Manager ||
			record.Owner.Rootful != sourceOwner.Rootful {
			return restoreErr(StatusCodeUnsupportedArchive, errors.New("archive export owner disagrees with its source"))
		}
		converted := fromBackupExportRecord(record)
		converted.Owner = sourceOwner
		records = append(records, converted)
	}

	paths, err := newExportPaths(ctx)
	if err != nil {
		return restoreErr(StatusCodeManagerError, "failed to resolve export paths: %v", err)
	}
	env := userenv.LoadTargetUserEnvironment(ctx)
	if env == nil || env.Home == "" {
		return restoreErr(StatusCodeManagerError, errors.New("cannot determine the target user's home directory"))
	}
	userHome := filepath.Clean(env.Home)

	live, err := auditExportIndex(ctx)
	if err != nil {
		return restoreErr(StatusCodeManagerError, "failed to audit export index: %v", err)
	}
	s.liveExports = live
	ownedPaths := make(map[string]bool)
	for _, record := range live {
		if !sameExportOwner(record.Owner, targetOwner) {
			continue
		}
		if path, err := restoreExpandPath(record.Path, userHome); err == nil {
			ownedPaths[path] = true
		}
	}

	expandedPaths := make([]string, 0, len(archiveExports))
	for _, record := range archiveExports {
		path, err := restoreExportDestination(record, paths, userHome)
		if err != nil {
			return restoreErr(StatusCodeUnsupportedArchive, "%v", err)
		}
		if !paths.underHome(path) && !ownedPaths[path] {
			return restoreErr(StatusCodeUnsupportedArchive,
				fmt.Errorf("archive export path '%s' is outside the target home and is not already owned by %s", path, targetOwner.label()))
		}
		expandedPaths = append(expandedPaths, path)
	}
	s.expandedPaths = expandedPaths

	if err := c.restorePreflight(ctx, s, userHome, targetOwner, expandedPaths, live); err != nil {
		return err
	}

	defer func() {
		if s.workspace != "" {
			_ = os.RemoveAll(s.workspace)
		}
	}()

	if err := paths.withCleanupLock(ctx, func() error {
		if err := c.restorePreflight(ctx, s, userHome, targetOwner, expandedPaths, live); err != nil {
			return err
		}
		return c.restoreApplyLocked(ctx, s, archive, manifest, archiveExports, records, paths, userHome, expandedPaths)
	}); err != nil {
		return err
	}

	s.detail = fmt.Sprintf("restored archive into '%s'", s.target)
	return nil
}

// restorePreflight repeats all read-only collision checks both before and
// inside the cleanup lock. It never changes the host or a container.
//
//nolint:gocognit // collision checks are intentionally explicit
func (c *RestoreCommand) restorePreflight(
	ctx context.Context,
	s *restoreRun,
	userHome string,
	targetOwner ExportOwner,
	expandedPaths []string,
	live []ExportRecord,
) error {
	s.targetExisted = c.cm.Exists(ctx, s.target)
	targetPrivate := ""
	//nolint:nestif // target collision checks are intentionally explicit
	if s.targetExisted {
		if !s.opts.Replace {
			return restoreErr(StatusCodeInvalidInput,
				fmt.Errorf("container '%s' already exists; use --replace", s.target))
		}
		inspect, err := c.cm.InspectContainer(ctx, s.target)
		if err != nil {
			return restoreErr(StatusCodeManagerError, "failed to inspect target container: %v", err)
		}
		if inspect == nil {
			return restoreErr(StatusCodeManagerError, errors.New("target inspection returned no result"))
		}
		switch inspect.ContainerStatus {
		case containermanager.RunningStatus, containermanager.PausedStatus:
			return restoreErr(StatusCodeInvalidState,
				fmt.Errorf("target container '%s' must be stopped before restore", s.target))
		}
		s.targetKey, s.targetToken = inspect.Key(c.cm.Name()), inspect.CreationToken
		record, err := readBoxRecord(ctx, c.cm, inspect)
		if err != nil {
			return restoreErr(StatusCodeManagerError, "failed to read target lock state: %v", err)
		}
		if record.Locked {
			return restoreErr(StatusCodeLocked, fmt.Errorf("container '%s' is locked", s.target))
		}
		originalHome := backupCustomHome(inspect)
		targetPrivate = inspect.PrivateImage
		s.originalOpts = &CreateOptions{
			ContainerName:           s.target,
			ContainerImage:          inspect.ContainerImage,
			PrivateImage:            inspect.PrivateImage,
			ContainerHostname:       inspect.ContainerHostname,
			ContainerShell:          inspect.ContainerShell,
			ContainerUserCustomHome: originalHome,
			UnshareDevsys:           inspect.UnshareDevsys,
			UnshareGroups:           inspect.UnshareGroups,
			UnshareIpc:              inspect.UnshareIPC,
			UnshareNetNs:            inspect.UnshareNetNS,
			UnshareProcess:          inspect.UnshareProcess,
			UnshareHostFs:           inspect.UnshareHostFs,
			UnshareTmpfs:            inspect.UnshareTmpfs,
			Init:                    inspect.Init,
			GPU:                     inspect.GPU,
			Memory:                  inspect.Memory,
			CPUThreads:              inspect.CPUThreads,
			Rootful:                 s.opts.Rootful,
			NoFetch:                 true,
			JSON:                    true,
			ContainerAlwaysPull:     false,
			ContainerPreInitHook:    "",
			ContainerInitHook:       "",
		}
	}

	if err := c.preflightPrivateImage(ctx, s, targetPrivate); err != nil {
		return err
	}

	if s.homeIncluded {
		if err := restoreValidateHomePath(s.homePath, userHome, s.opts.ReplaceHome); err != nil {
			return err
		}
	}

	claimed := make(map[string]bool, len(expandedPaths))
	for _, path := range expandedPaths {
		claimed[path] = true
	}
	for _, record := range live {
		if sameExportOwner(record.Owner, targetOwner) {
			// A replaced container owns its existing records. They are
			// snapshotted before regeneration and restored on rollback; they
			// must not be treated as a foreign collision.
			if !s.opts.Replace || !s.targetExisted {
				return restoreErr(StatusCodeExportConflict,
					fmt.Errorf("export index already contains records owned by %s", targetOwner.label()))
			}
			continue
		}
		livePath, pathErr := restoreExpandPath(record.Path, userHome)
		if pathErr == nil && claimed[livePath] {
			return restoreErr(StatusCodeExportConflict,
				fmt.Errorf("export path '%s' is already owned by %s", livePath, record.Owner.label()))
		}
	}
	return nil
}

//nolint:cyclop,funlen,gocognit,gocyclo // every staged mutation and rollback flag is intentionally visible
func (c *RestoreCommand) restoreApplyLocked(
	ctx context.Context,
	s *restoreRun,
	archive *backupfmt.Archive,
	manifest backupfmt.Manifest,
	archiveExports []backupfmt.ExportRecord,
	records []ExportRecord,
	paths *exportPaths,
	userHome string,
	expandedPaths []string,
) (runErr error) {
	committed := false
	defer func() {
		if runErr == nil && committed {
			return
		}
		cleanupCtx, cancel := archiveCleanupContext(ctx)
		defer cancel()
		if rollbackErr := s.rollback(cleanupCtx, paths); rollbackErr != nil {
			runErr = restoreErr(StatusCodeCleanupError, "%v; rollback failed: %v", runErr, rollbackErr)
		}
	}()

	if s.homeIncluded {
		s.homePath = manifest.Source.Home
		if err := restoreValidateHomePath(s.homePath, userHome, s.opts.ReplaceHome); err != nil {
			return err
		}
	}

	workspaceParent := os.TempDir()
	if s.homeIncluded {
		workspaceParent = filepath.Dir(s.homePath)
	}
	workspace, err := os.MkdirTemp(workspaceParent, ".otter-restore-*")
	if err != nil {
		return restoreErr(StatusCodeManagerError, "failed to create restore workspace: %v", err)
	}
	s.workspace = workspace
	s.stageHome = ""
	if s.homeIncluded {
		s.stageHome = filepath.Join(workspace, "home")
		if err := os.Mkdir(s.stageHome, 0o700); err != nil {
			return restoreErr(StatusCodeManagerError, "failed to create home staging directory: %v", err)
		}
	}
	s.imageTar = filepath.Join(workspace, "image.tar")
	if _, err := os.Lstat(s.imageTar); err == nil {
		return restoreErr(StatusCodeUnsupportedArchive, "image tar destination already exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return restoreErr(StatusCodeManagerError, "failed to inspect image tar destination: %v", err)
	}

	if err := archive.Extract(s.stageHome, s.imageTar); err != nil {
		return restoreExtractError(err)
	}
	if s.homeIncluded {
		if err := restoreChownTree(s.stageHome); err != nil {
			return restoreErr(StatusCodeManagerError, "failed to hand staged home to target user: %v", err)
		}
		if err := s.stageHomeAtFinalPath(); err != nil {
			return err
		}
	}

	s.scratchTag = fmt.Sprintf("otter-restore-%s-%s",
		strings.ToLower(s.target), time.Now().UTC().Format("20060102t150405.000000000"))
	if err := c.cm.LoadImage(ctx, s.imageTar, s.scratchTag); err != nil {
		return restoreErr(StatusCodeManagerError, "failed to load archived image: %v", err)
	}
	s.imageLoaded = true

	if s.targetExisted {
		if err := c.cm.Remove(ctx, s.target, containermanager.RmOptions{Force: true}); err != nil {
			return restoreErr(StatusCodeManagerError, "failed to remove existing target container: %v", err)
		}
		s.targetRemoved = true
		if err := deleteBoxRecord(ctx, s.targetKey, s.targetToken); err != nil {
			return restoreErr(StatusCodeManagerError, "failed to remove the existing target's host record: %v", err)
		}
	}

	// The container runs on its own name for the image, so removing it can
	// remove the image.
	if err := c.cm.TagImage(ctx, s.scratchTag, s.privateImage); err != nil {
		return restoreErr(StatusCodeManagerError, "failed to name the restored image: %v", err)
	}
	s.privateTagged = true

	if s.opts.Replace && s.targetExisted && len(records) > 0 {
		targetOwner := ExportOwner{Container: s.target, Manager: s.manager, Rootful: s.opts.Rootful}
		for _, path := range expandedPaths {
			if _, err := paths.safePath(path); err != nil {
				// Out-of-home exports have no otter index record to repair.
				continue
			}
			for _, live := range s.liveExports {
				if !sameExportOwner(live.Owner, targetOwner) {
					continue
				}
				livePath, err := restoreExpandPath(live.Path, userHome)
				if err != nil || livePath != path {
					continue
				}
				s.replacedRecords = append(s.replacedRecords, live)
				if err := paths.removeRecord(targetOwner, path); err != nil {
					return restoreErr(StatusCodeManagerError, "failed to clear replaced export record: %v", err)
				}
				break
			}
		}
	}

	// Every recorded option is recreated. The hooks and packages only land in
	// the new markers: the image already carries the bootstrapped marker (backup
	// refuses a container that never ran), so otter-init does not run them.
	src := manifest.Source
	s.createOpts = CreateOptions{
		ContainerName:        s.target,
		ContainerImage:       s.privateImage,
		PrivateImage:         s.privateImage,
		OCIImage:             src.Image,
		ContainerHostname:    src.Hostname,
		ContainerPlatform:    src.Platform,
		ContainerShell:       src.Shell,
		Nopasswd:             src.Nopasswd,
		UnshareDevsys:        src.Unshare.Devsys,
		UnshareGroups:        src.Unshare.Groups,
		UnshareIpc:           src.Unshare.IPC,
		UnshareNetNs:         src.Unshare.Netns,
		UnshareProcess:       src.Unshare.Process,
		UnshareHostFs:        src.Unshare.HostFS,
		UnshareTmpfs:         src.Unshare.Tmpfs,
		AdditionalFlags:      src.AdditionalFlags,
		AdditionalVolumes:    src.Volumes,
		AdditionalPackages:   src.ExtraPackages,
		ContainerPreInitHook: src.PreInitHooks,
		ContainerInitHook:    src.PostInitHooks,
		Init:                 src.Init,
		GPU:                  src.GPU,
		NoUsernsLimit:        src.UsernsNoLimit,
		Memory:               src.Memory,
		Swap:                 src.Swap,
		Cpuset:               src.Cpuset,
		CPUThreads:           src.CPUThreads,
		PidsLimit:            src.PidsLimit,
		HomeMapping:          src.HomeMapping,
		GenerateEntry:        src.GenerateEntry,
		ClonedFrom:           restoreCloneOrigin(src.ClonedFrom),
		Rootful:              s.opts.Rootful,
		NoFetch:              true,
		JSON:                 true,
		ContainerAlwaysPull:  false,
	}
	if s.homeIncluded {
		s.createOpts.ContainerUserCustomHome = manifest.Source.Home
	}
	// The token lets a rollback find the restored box's receipt folder.
	s.createOpts.creationToken = rand.Text()
	created, err := NewCreateCommand(s.cfg, c.cm, ui.NewDevNullProgress()).Execute(ctx, s.createOpts)
	if err != nil {
		return restoreErr(StatusCodeManagerError, "failed to create restored container: %v", err)
	}
	if created == nil || created.AlreadyExisted {
		return restoreErr(StatusCodeInvalidState, errors.New("target container appeared during restore"))
	}
	s.containerCreated = true

	// A new box has no host record, which reads as unlocked.
	if manifest.Locked {
		s.created, err = c.cm.InspectContainer(ctx, s.target)
		if err != nil {
			return restoreErr(StatusCodeManagerError, "failed to inspect restored container: %v", err)
		}
		if err := s.restoreLock(ctx, true); err != nil {
			return err
		}
	}
	if len(records) > 0 {
		// Exports are regenerated inside the box, so it runs until they are
		// and is left stopped on success.
		if err := c.cm.Start(ctx, s.target); err != nil {
			return restoreErr(StatusCodeManagerError, "failed to start restored container: %v", err)
		}
		s.startedForExport = true
		if err := s.regenerateExports(ctx, records, archiveExports, expandedPaths); err != nil {
			return err
		}
	}
	if s.startedForExport {
		if err := c.cm.Stop(ctx, []string{s.target}, false); err != nil {
			return restoreErr(StatusCodeManagerError, "failed to stop restored container: %v", err)
		}
		s.startedForExport = false
	}

	if s.target != manifest.Source.Name {
		oldOwner := ExportOwner{
			Container: manifest.Source.Name,
			Manager:   c.cm.Name(),
			Rootful:   s.opts.Rootful,
		}
		for _, path := range expandedPaths {
			if _, err := paths.safePath(path); err != nil {
				// Out-of-home exports have no otter index record to repair.
				continue
			}
			for _, live := range s.liveExports {
				if !sameExportOwner(live.Owner, oldOwner) {
					continue
				}
				livePath, err := restoreExpandPath(live.Path, userHome)
				if err != nil || livePath != path {
					continue
				}
				s.removedRecords = append(s.removedRecords, live)
				break
			}
			if err := paths.removeRecord(oldOwner, path); err != nil {
				return restoreErr(StatusCodeManagerError, "failed to remove stale export record: %v", err)
			}
		}
	}

	// Release the scratch tag before the irreversible old-home deletion. If
	// this cleanup fails, rollback still has both the staged home and the saved
	// original home and can restore the original safely. Only the name goes:
	// the restored container keeps using the image.
	if err := c.cm.UntagImage(ctx, s.scratchTag); err != nil {
		return restoreErr(StatusCodeImageInUse, "failed to remove scratch image tag: %v", err)
	}
	s.imageLoaded = false
	s.privateTagged = false
	removePrivateImage(ctx, c.cm, s.replacedImage, s.opts.JSON)

	if s.homeMoved && s.oldHome != "" {
		if err := os.RemoveAll(s.oldHome); err != nil {
			return restoreErr(StatusCodeCleanupError, "failed to remove replaced home: %v", err)
		}
		s.homeMoved = false
		s.oldHome = ""
	}

	committed = true
	return nil
}

func (s *restoreRun) stageHomeAtFinalPath() error {
	home := s.homePath
	if err := restoreCheckRealPath(home, true); err != nil {
		return restoreErr(StatusCodeHomeConflict, "unsafe restore home path: %v", err)
	}
	info, err := os.Lstat(home)
	switch {
	case err == nil:
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return restoreErr(StatusCodeHomeConflict, errors.New("restore home exists and is not a real directory"))
		}
		if !s.opts.ReplaceHome {
			entries, readErr := os.ReadDir(home)
			if readErr != nil {
				return restoreErr(StatusCodeHomeConflict, "failed to inspect existing restore home: %v", readErr)
			}
			if len(entries) > 0 {
				return restoreErr(StatusCodeHomeConflict, errors.New("restore home is not empty; use --replace-home"))
			}
		}
		old, tempErr := restoreTempSibling(home)
		if tempErr != nil {
			return restoreErr(StatusCodeHomeConflict, "failed to reserve old home path: %v", tempErr)
		}
		if renameErr := os.Rename(home, old); renameErr != nil {
			_ = os.Remove(old)
			return restoreErr(StatusCodeHomeConflict, "failed to move old home aside: %v", renameErr)
		}
		s.oldHome = old
		s.homeMoved = true
	case errors.Is(err, fs.ErrNotExist):
		// A missing final component is created by the rename below.
	default:
		return restoreErr(StatusCodeHomeConflict, "failed to inspect restore home: %v", err)
	}

	if err := restoreCheckRealPath(home, true); err != nil {
		return restoreErr(StatusCodeHomeConflict, "restore home changed before staging: %v", err)
	}
	if err := os.Rename(s.stageHome, home); err != nil {
		return restoreErr(StatusCodeHomeConflict, "failed to stage restored home: %v", err)
	}
	s.homeStaged = true
	return nil
}

// restoreLock sets the restored box's lock in its host record.
// createdKey is the restored box's key, zero when otter never read it.
func (s *restoreRun) createdKey() containermanager.BoxKey {
	if s.created == nil {
		return containermanager.BoxKey{}
	}
	return s.created.Key(s.manager)
}

func (s *restoreRun) restoreLock(ctx context.Context, locked bool) error {
	if err := updateBoxRecord(ctx, s.cm, s.created, func(r *hoststate.Record) bool { r.Locked = locked; return true }); err != nil {
		return restoreErr(StatusCodeManagerError, "failed to restore the lock: %v", err)
	}
	s.lockWritten = locked
	return nil
}

func (s *restoreRun) regenerateExports(
	ctx context.Context,
	records []ExportRecord,
	archiveExports []backupfmt.ExportRecord,
	expandedPaths []string,
) error {
	enter := NewEnterCommand(s.cm)
	for i, record := range records {
		if i >= len(expandedPaths) {
			return restoreErr(StatusCodeUnsupportedArchive, errors.New("archive export paths are incomplete"))
		}
		archived := backupfmt.ExportRecord{}
		if i < len(archiveExports) {
			archived = archiveExports[i]
		}

		// Use the same derived destination that preflight claimed and
		// rollback tracks. Archive-controlled path fields must never choose
		// a different regeneration target.
		archived.Kind, archived.Source = record.Kind, record.Source
		archived.Requested = restoreArchiveText(archived.Requested, record.Requested, record.Source)
		command, err := exportCommand(archived, expandedPaths[i])
		if err != nil {
			return restoreErr(StatusCodeUnsupportedArchive, "archive has an unsupported export kind")
		}

		if _, err := enter.Execute(ctx, EnterOptions{
			ContainerName: s.target,
			CustomCommand: command,
			JSON:          true,
		}); err != nil {
			return restoreErr(StatusCodeManagerError, "failed to regenerate export: %v", err)
		}
		if i < len(expandedPaths) {
			s.generatedPaths = append(s.generatedPaths, expandedPaths[i])
		}
	}
	return nil
}

// restoreExportDestination derives the one path restore will claim, generate,
// snapshot, and roll back. Binary paths are recomputed from export_path and
// exported_as; app paths must sit directly in the fixed applications dir.
func restoreExportDestination(record backupfmt.ExportRecord, paths *exportPaths, userHome string) (string, error) {
	switch record.Kind {
	case exportKindApp:
		dest, err := restoreExpandPath(record.Path, userHome)
		if err != nil {
			return "", fmt.Errorf("archive has an unsafe app export path: %w", err)
		}
		safe, err := paths.safePath(dest)
		if err != nil || filepath.Dir(safe) != filepath.Clean(paths.appsDir) {
			return "", fmt.Errorf("archive app export path '%s' is outside the applications directory", dest)
		}
		return dest, nil
	case exportKindBinary:
		dest, err := restoreExpandPath(record.Path, userHome)
		if err != nil {
			return "", fmt.Errorf("archive has an unsafe binary export path: %w", err)
		}
		dir, err := restoreExpandPath(record.ExportPath, userHome)
		if err != nil {
			return "", fmt.Errorf("archive has an unsafe binary export path: %w", err)
		}
		if !restoreSafeExportName(record.ExportedAs) {
			return "", fmt.Errorf("archive has an unsafe binary export name %q", record.ExportedAs)
		}
		// export_path is the destination's folder; the generator always
		// receives the basename of dest as --as.
		if dir != filepath.Dir(dest) {
			return "", fmt.Errorf("archive binary export path '%s' disagrees with '%s'", record.Path, record.ExportPath)
		}
		return dest, nil
	default:
		return "", errors.New("archive has an unsupported export kind")
	}
}

func restoreSafeExportName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		filepath.Base(name) == name &&
		!strings.ContainsAny(name, "/\\\x00\n\r")
}

// restoreArchiveText returns the first non-empty candidate. Archived generator
// inputs are safe to replay as flags; wrapper and icon bytes are never read.
func restoreArchiveText(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// rollback reverses every mutation restoreApplyLocked performed. Its caller
// converts any rollback error into cleanup_error.
//
//nolint:cyclop,funlen,gocognit,gocyclo // rollback mirrors the staged mutation order and rejects partial recovery
func (s *restoreRun) rollback(ctx context.Context, paths *exportPaths) error {
	var problems []error

	// Clear a restored lock before the container is removed, so a failed
	// rollback never leaves a locked half-restored container.
	if s.lockWritten {
		if err := s.restoreLock(ctx, false); err != nil {
			problems = append(problems, fmt.Errorf("clear the lock: %w", err))
		}
	}
	if s.startedForExport {
		if err := s.cm.Stop(ctx, []string{s.target}, false); err != nil {
			problems = append(problems, fmt.Errorf("stop restored container: %w", err))
		}
		s.startedForExport = false
	}

	needOriginal := s.targetRemoved
	if s.containerCreated {
		if err := s.cm.Remove(ctx, s.target, containermanager.RmOptions{Force: true}); err != nil {
			problems = append(problems, fmt.Errorf("remove restored container: %w", err))
			needOriginal = false
		} else if err := deleteBoxRecord(ctx, s.createdKey(), s.createOpts.creationToken); err != nil {
			problems = append(problems, err)
		}
		s.containerCreated = false
	}

	if paths != nil {
		targetOwner := ExportOwner{Container: s.target, Manager: s.manager, Rootful: s.opts.Rootful}
		for _, path := range s.generatedPaths {
			if _, err := paths.safePath(path); err != nil {
				continue
			}
			if err := paths.removeRecord(targetOwner, path); err != nil {
				problems = append(problems, fmt.Errorf("remove regenerated export record: %w", err))
			}
		}
		for _, record := range s.removedRecords {
			if err := paths.writeRecord(record); err != nil {
				problems = append(problems, fmt.Errorf("restore stale export record: %w", err))
			}
		}
		for _, record := range s.replacedRecords {
			if err := paths.writeRecord(record); err != nil {
				problems = append(problems, fmt.Errorf("restore replaced export record: %w", err))
			}
		}
	}
	s.generatedPaths = nil
	s.removedRecords = nil
	s.replacedRecords = nil

	//nolint:nestif // home rollback must refuse an unexpected filesystem shape
	if s.homeStaged && s.homePath != "" {
		if err := restoreCheckRealPath(s.homePath, false); err == nil {
			info, statErr := os.Lstat(s.homePath)
			if statErr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
				if err := os.RemoveAll(s.homePath); err != nil {
					problems = append(problems, fmt.Errorf("remove staged home: %w", err))
				}
			} else {
				problems = append(problems, errors.New("staged home is no longer a real directory"))
			}
		} else {
			problems = append(problems, fmt.Errorf("inspect staged home: %w", err))
		}
		s.homeStaged = false
	}
	if s.homeMoved {
		if err := os.Rename(s.oldHome, s.homePath); err != nil {
			problems = append(problems, fmt.Errorf("restore old home: %w", err))
		} else {
			s.homeMoved = false
			s.oldHome = ""
		}
	}

	// Give the private name back to the image it named before, or drop it.
	if s.privateTagged {
		var err error
		if s.replacedImage != "" {
			err = s.cm.TagImage(ctx, s.replacedImage, s.privateImage)
		} else {
			err = s.cm.UntagImage(ctx, s.privateImage)
		}
		if err != nil {
			problems = append(problems, fmt.Errorf("restore the private image name: %w", err))
		}
		s.privateTagged = false
	}

	// If --replace removed the original container, put it back using the live
	// image and flags captured before removal, not the archive's settings.
	if needOriginal && s.originalOpts != nil {
		original := *s.originalOpts
		created, err := NewCreateCommand(s.cfg, s.cm, ui.NewDevNullProgress()).Execute(ctx, original)
		switch {
		case err != nil:
			problems = append(problems, fmt.Errorf("restore replaced container: %w", err))
		case created == nil || created.AlreadyExisted:
			problems = append(problems, errors.New("restored replacement container did not report success"))
		default:
			s.targetRemoved = false
		}
	}

	// A non-forced removal frees an image nothing else uses and refuses one
	// that another container still needs, such as an image an earlier restore
	// of the same archive created. Then only the scratch name is dropped.
	if s.imageLoaded && s.scratchTag != "" {
		if err := s.cm.RemoveImage(ctx, s.scratchTag, false); err != nil {
			if untagErr := s.cm.UntagImage(ctx, s.scratchTag); untagErr != nil {
				problems = append(problems, fmt.Errorf("remove scratch image: %w", errors.Join(err, untagErr)))
			}
		}
		s.imageLoaded = false
	}
	if s.workspace != "" {
		if err := os.RemoveAll(s.workspace); err != nil {
			problems = append(problems, fmt.Errorf("remove restore workspace: %w", err))
		}
		s.workspace = ""
	}

	return errors.Join(problems...)
}

func restoreValidateHomePath(path, userHome string, replaceHome bool) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return restoreErr(StatusCodeHomeConflict, errors.New("restore home path must be absolute and canonical"))
	}
	cleanHome := filepath.Clean(userHome)
	switch path {
	case string(os.PathSeparator), "/home", "/root", "/usr", "/etc", "/var", "/opt", "/srv", "/boot", "/dev", "/proc", "/sys":
		return restoreErr(StatusCodeHomeConflict, fmt.Errorf("refusing to restore home to system path %q", path))
	}
	if path == cleanHome {
		return restoreErr(StatusCodeHomeConflict, errors.New("refusing to replace the target user's home directory"))
	}
	if err := restoreCheckRealPath(path, true); err != nil {
		return restoreErr(StatusCodeHomeConflict, "unsafe restore home path: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return restoreErr(StatusCodeHomeConflict, "failed to inspect restore home: %v", err)
		}
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return restoreErr(StatusCodeHomeConflict, errors.New("restore home exists and is not a real directory"))
	}
	if replaceHome {
		return nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return restoreErr(StatusCodeHomeConflict, "failed to inspect restore home: %v", err)
	}
	if len(entries) > 0 {
		return restoreErr(StatusCodeHomeConflict, errors.New("restore home is not empty; use --replace-home"))
	}
	return nil
}

// restoreCheckRealPath verifies an absolute canonical path has no symlink
// components. The final component may be missing when allowMissingFinal is set.
func restoreCheckRealPath(path string, allowMissingFinal bool) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("path must be absolute and canonical")
	}
	parts := strings.Split(strings.TrimPrefix(path, string(os.PathSeparator)), string(os.PathSeparator))
	current := string(os.PathSeparator)
	for i, part := range parts {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && allowMissingFinal && i == len(parts)-1 {
				return nil
			}
			return fmt.Errorf("inspect path component %s: %w", current, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink component %s", current)
		}
		if !info.IsDir() {
			return fmt.Errorf("path component %s is not a directory", current)
		}
	}
	return nil
}

func restoreTempSibling(path string) (string, error) {
	parent := filepath.Dir(path)
	if err := restoreCheckRealPath(parent, false); err != nil {
		return "", err
	}
	candidate, err := os.MkdirTemp(parent, ".otter-restore-old-*")
	if err != nil {
		return "", fmt.Errorf("create temporary old-home path: %w", err)
	}
	if err := os.Remove(candidate); err != nil {
		return "", fmt.Errorf("remove temporary old-home directory: %w", err)
	}
	return candidate, nil
}

func restoreChownTree(root string) error {
	uid, gid, ok := config.EscalatedTargetOwner()
	if !ok {
		return nil
	}
	if err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		//nolint:gosec // the staged tree was written by otter and each component was path-checked
		if err := os.Lchown(path, uid, gid); err != nil {
			return fmt.Errorf("chown %s: %w", path, err)
		}
		_ = entry
		return nil
	}); err != nil {
		return fmt.Errorf("walk staged home: %w", err)
	}
	return nil
}

func restoreExpandPath(value, home string) (string, error) {
	if value == "" {
		return "", errors.New("empty export path")
	}
	if strings.HasPrefix(value, "~") {
		if !strings.HasPrefix(value, "~/") || home == "" {
			return "", fmt.Errorf("invalid export path %q", value)
		}
		return filepath.Join(home, strings.TrimPrefix(value, "~/")), nil
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("export path %q is not absolute", value)
	}
	clean := filepath.Clean(value)
	if clean != value {
		return "", fmt.Errorf("export path %q is not canonical", value)
	}
	return clean, nil
}

func fromBackupExportRecord(record backupfmt.ExportRecord) ExportRecord {
	return ExportRecord{
		Version:      record.Version,
		Kind:         record.Kind,
		Owner:        ExportOwner{Container: record.Owner.Container, Manager: record.Owner.Manager, Rootful: record.Owner.Rootful},
		Path:         record.Path,
		Icon:         record.Icon,
		Source:       record.Source,
		Requested:    record.Requested,
		OriginalName: record.OriginalName,
		CreatedAt:    record.CreatedAt,
		UpdatedAt:    record.UpdatedAt,
	}
}

func restoreCloneOrigin(origin *backupfmt.CloneOrigin) containermanager.CloneOrigin {
	if origin == nil {
		return containermanager.CloneOrigin{}
	}
	return containermanager.CloneOrigin{Source: origin.Source, From: origin.From}
}
