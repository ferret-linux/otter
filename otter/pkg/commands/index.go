package commands

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/ui"
)

var errExportNotManaged = errors.New("not an otter-managed export")

// Only artifact names matching otter-export's generated suffixes are removed;
// unrelated files that merely contain .otter.tmp. or .otter.bak. are left alone.
var otterArtifactSuffix = regexp.MustCompile(`\.otter\.(tmp\.\d+\.[0-9a-f]{8}|bak\.\d+\.\d+)$`)

func isOtterArtifactName(name string) bool {
	return otterArtifactSuffix.MatchString(name)
}

func regularFileExists(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// ExportOwner identities who owns an export: the container name, the runtime
// that created it, and whether that runtime was running as root. The tuple is
// absolute: a different owner can never overwrite or delete an export.
type ExportOwner struct {
	Container string `json:"container"`
	Manager   string `json:"manager"`
	Rootful   bool   `json:"rootful"`
}

// ExportRecord is one entry in otter's export index. The index is stored next
// to the exports themselves and is authoritative for ownership; the markers
// inside each exported file are the recoverable fallback.
type ExportRecord struct {
	Version      int         `json:"version"`
	Kind         string      `json:"kind"`
	Owner        ExportOwner `json:"owner"`
	Path         string      `json:"path"`
	Icon         string      `json:"icon,omitempty"`
	Source       string      `json:"source,omitempty"`
	Requested    string      `json:"requested,omitempty"`
	OriginalName string      `json:"original_name,omitempty"`
	CreatedAt    string      `json:"created_at,omitempty"`
	UpdatedAt    string      `json:"updated_at,omitempty"`
}

type exportMetadata struct {
	Kind         string
	Owner        ExportOwner
	Icon         string
	Source       string
	Requested    string
	OriginalName string
}

type exportPaths struct {
	home      string
	indexRoot string
	lockPath  string
	appsDir   string
	iconsDir  string
	binDir    string
}

func newExportPaths(ctx context.Context) (*exportPaths, error) {
	env := userenv.LoadTargetUserEnvironment(ctx)
	if env == nil || env.Home == "" {
		return nil, errors.New("cannot determine the target user's home directory")
	}
	dataRoot := filepath.Join(env.Home, ".local", "share")
	otterRoot := filepath.Join(dataRoot, "otter")
	paths := &exportPaths{
		home:      env.Home,
		indexRoot: filepath.Join(otterRoot, "exports", "index"),
		lockPath:  filepath.Join(otterRoot, "exports", ".lock"),
		appsDir:   filepath.Join(dataRoot, "applications"),
		iconsDir:  filepath.Join(otterRoot, "icons", "apps"),
		binDir:    filepath.Join(env.Home, ".local", "bin"),
	}
	for _, path := range []string{paths.indexRoot, paths.lockPath, paths.appsDir, paths.iconsDir, paths.binDir} {
		if _, err := paths.safePath(path); err != nil {
			return nil, fmt.Errorf("unsafe export path %s: %w", path, err)
		}
	}
	return paths, nil
}

// resolveExportParent finds the nearest existing component of path and returns
// its real location plus the missing components below it. The final component
// must never be a symlink because export files are opened without following
// one. An ancestor symlink is allowed; its resolved target is checked against
// the target home by safePath.
func (p *exportPaths) resolveExportParent(path string) (string, []string, error) {
	probe := path
	var tail []string
	for {
		info, statErr := os.Lstat(probe)
		if statErr != nil {
			if !errors.Is(statErr, fs.ErrNotExist) {
				return "", nil, fmt.Errorf("inspect export path: %w", statErr)
			}
			parent := filepath.Dir(probe)
			if parent == probe {
				return "", nil, fmt.Errorf("cannot resolve export path %s", path)
			}
			tail = append([]string{filepath.Base(probe)}, tail...)
			probe = parent
			continue
		}
		if info.Mode()&os.ModeSymlink == 0 {
			break
		}
		if len(tail) == 0 {
			return "", nil, fmt.Errorf("refusing symlinked export path %s", path)
		}
		resolved, err := filepath.EvalSymlinks(probe)
		if err != nil {
			return "", nil, fmt.Errorf("resolve export parent: %w", err)
		}
		return resolved, tail, nil
	}
	realProbe, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return "", nil, fmt.Errorf("resolve export parent: %w", err)
	}
	return realProbe, tail, nil
}

// safePath resolves a path inside the target user's home without following a
// final symlink or a symlinked ancestor out of the home. Missing trailing
// components are allowed because export directories are created on demand.
func (p *exportPaths) safePath(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty export path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve export path: %w", err)
	}
	clean := filepath.Clean(abs)
	if !pathWithin(p.home, clean) {
		return "", errors.New("path is outside the target user's home")
	}
	realHome, err := filepath.EvalSymlinks(p.home)
	if err != nil {
		return "", fmt.Errorf("resolve target home: %w", err)
	}
	realParent, tail, err := p.resolveExportParent(clean)
	if err != nil {
		return "", err
	}
	resolved := filepath.Join(append([]string{realParent}, tail...)...)
	if !pathWithin(realHome, resolved) {
		return "", errors.New("path resolves outside the target user's home")
	}
	return clean, nil
}

func (p *exportPaths) safePaths(paths []string) ([]string, error) {
	result := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		safe, err := p.safePath(path)
		if err != nil {
			return nil, err
		}
		result = append(result, safe)
	}
	return result, nil
}

func (p *exportPaths) validIconPath(icon string) bool {
	if icon == "" {
		return false
	}
	safe, err := p.safePath(icon)
	if err != nil {
		return false
	}
	return pathWithin(filepath.Clean(p.iconsDir), safe)
}

func (p *exportPaths) ownerDir(owner ExportOwner) string {
	mode := rootlessValue
	if owner.Rootful {
		mode = rootfulValue
	}
	return filepath.Join(p.indexRoot, owner.Manager, mode, owner.Container)
}

func (p *exportPaths) recordFile(owner ExportOwner, exportPath string) string {
	sum := sha256.Sum256([]byte(exportPath))
	return filepath.Join(p.ownerDir(owner), hex.EncodeToString(sum[:])[:16]+".json")
}

func (o ExportOwner) valid() bool {
	if o.Manager != managerPodman && o.Manager != managerDocker && o.Manager != managerNerdctl {
		return false
	}
	if !validContainerName(o.Container) {
		return false
	}
	return true
}

func sameExportOwner(a, b ExportOwner) bool {
	return a.Container == b.Container && a.Manager == b.Manager && a.Rootful == b.Rootful
}

func (o ExportOwner) label() string {
	mode := rootlessValue
	if o.Rootful {
		mode = rootfulValue
	}
	return fmt.Sprintf("%s (%s, %s)", o.Container, o.Manager, mode)
}

func nowExportTimestamp() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// withExportLock serialises every mutating export operation against the same
// host user. A single flock covers the whole operation so a concurrent export
// cannot observe a half-written file or a record that points at one.
func (p *exportPaths) withExportLock(fn func() error) error {
	lockPath, err := p.safePath(p.lockPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o750); err != nil {
		return fmt.Errorf("failed to create export index directory: %w", err)
	}
	if info, err := os.Lstat(lockPath); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to use symlinked export lock %s", lockPath)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("failed to inspect export lock: %w", err)
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("failed to open export lock: %w", err)
	}
	defer file.Close()

	if uid, gid, ok := config.EscalatedTargetOwner(); ok {
		if err := syscall.Fchown(int(file.Fd()), uid, gid); err != nil {
			return fmt.Errorf("failed to hand export lock to target user: %w", err)
		}
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("failed to lock export index: %w", err)
	}
	defer func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	}()

	return fn()
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create export directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".otter.write.*")
	if err != nil {
		return fmt.Errorf("create temporary export file: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary export file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temporary export file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary export file: %w", err)
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return fmt.Errorf("set export file permissions: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("replace export file: %w", err)
	}
	return nil
}

func (p *exportPaths) writeRecord(record ExportRecord) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("encode export record: %w", err)
	}
	data = append(data, '\n')
	recordPath, err := p.safePath(p.recordFile(record.Owner, record.Path))
	if err != nil {
		return err
	}
	return writeFileAtomic(recordPath, data, 0o644)
}

//nolint:gocognit // stale-record cleanup: explicit canonical and legacy branches
func (p *exportPaths) removeRecord(owner ExportOwner, exportPath string) error {
	recordPath, err := p.safePath(p.recordFile(owner, exportPath))
	if err != nil {
		return err
	}
	if err := os.Remove(recordPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove export record: %w", err)
	}

	// Older writers used non-canonical record filenames. Those records still
	// load, so remove them here too instead of leaving stale index entries.
	ownerDir, err := p.safePath(p.ownerDir(owner))
	if err != nil {
		return err
	}
	canonical := filepath.Base(recordPath)
	entries, err := os.ReadDir(ownerDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read export index: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == canonical || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		filePath, err := p.safePath(filepath.Join(ownerDir, entry.Name()))
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}
		var record ExportRecord
		if err := json.Unmarshal(data, &record); err != nil || !sameExportOwner(record.Owner, owner) {
			continue
		}
		if !filepath.IsAbs(record.Path) {
			record.Path = filepath.Join(p.home, record.Path)
		}
		if safe, err := p.safePath(record.Path); err != nil || safe != p.cleanExportPath(exportPath) {
			continue
		}
		if err := os.Remove(filePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove stale export record: %w", err)
		}
	}
	return nil
}

func (p *exportPaths) cleanExportPath(path string) string {
	if !filepath.IsAbs(path) {
		path = filepath.Join(p.home, path)
	}
	return filepath.Clean(path)
}

func (p *exportPaths) loadRecordsInDir(dir string) []ExportRecord {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var records []ExportRecord
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var record ExportRecord
		if err := json.Unmarshal(data, &record); err != nil {
			continue
		}
		if record.Path == "" || !record.Owner.valid() {
			continue
		}
		if !filepath.IsAbs(record.Path) {
			record.Path = filepath.Join(p.home, record.Path)
		}
		safePath, err := p.safePath(record.Path)
		if err != nil {
			continue
		}
		record.Path = safePath
		records = append(records, record)
	}
	return records
}

func (p *exportPaths) loadOwnerRecords(owner ExportOwner) []ExportRecord {
	var owned []ExportRecord
	for _, record := range p.loadRecordsInDir(p.ownerDir(owner)) {
		if sameExportOwner(record.Owner, owner) {
			owned = append(owned, record)
		}
	}
	return owned
}

//nolint:gocognit // record aggregation: explicit source loops keep ownership rules visible
func (p *exportPaths) loadAllRecords() []ExportRecord {
	managers, err := os.ReadDir(p.indexRoot)
	if err != nil {
		return nil
	}
	byPath := make(map[string]ExportRecord)
	for _, manager := range managers {
		if !manager.IsDir() {
			continue
		}
		modes, err := os.ReadDir(filepath.Join(p.indexRoot, manager.Name()))
		if err != nil {
			continue
		}
		for _, mode := range modes {
			if !mode.IsDir() {
				continue
			}
			containers, err := os.ReadDir(filepath.Join(p.indexRoot, manager.Name(), mode.Name()))
			if err != nil {
				continue
			}
			for _, container := range containers {
				if !container.IsDir() {
					continue
				}
				dir := filepath.Join(p.indexRoot, manager.Name(), mode.Name(), container.Name())
				for _, record := range p.loadRecordsInDir(dir) {
					// The directory is authoritative for the owner bucket. A
					// record whose JSON identity disagrees with it is corrupt;
					// ignoring it prevents cross-owner deletes.
					if record.Owner.Manager != manager.Name() ||
						record.Owner.Container != container.Name() ||
						(record.Owner.Rootful && mode.Name() != rootfulValue) ||
						(!record.Owner.Rootful && mode.Name() != rootlessValue) {
						continue
					}
					existing, ok := byPath[record.Path]
					if !ok || record.UpdatedAt >= existing.UpdatedAt {
						byPath[record.Path] = record
					}
				}
			}
		}
	}

	records := make([]ExportRecord, 0, len(byPath))
	for _, record := range byPath {
		records = append(records, record)
	}
	slices.SortFunc(records, func(a, b ExportRecord) int {
		if ownerOrder := strings.Compare(a.Owner.Container, b.Owner.Container); ownerOrder != 0 {
			return ownerOrder
		}
		return strings.Compare(a.Path, b.Path)
	})
	return records
}

func readExportMetadata(path string) (*exportMetadata, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect export metadata: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errExportNotManaged
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read export metadata: %w", err)
	}
	text := string(data)

	if strings.Contains(text, exportBinaryMarker) {
		values := parsePrefixedLines(text, map[string]string{
			containerValue: "# otter-container:",
			managerValue:   "# otter-manager:",
			rootfulValue:   "# otter-rootful:",
			sourceValue:    "# otter-source:",
		})
		return metadataFromValues(values)
	}

	if strings.Contains(text, exportDesktopMarker) {
		values := parseLastPrefixedLines(text, map[string]string{
			containerValue:  "X-Otter-Container=",
			managerValue:    "X-Otter-Manager=",
			rootfulValue:    "X-Otter-Rootful=",
			sourceValue:     "X-Otter-Source=",
			"requested":     "X-Otter-Requested=",
			"original_name": "X-Otter-Original-Name=",
			"icon":          "X-Otter-Icon=",
		})
		metadata, err := metadataFromValues(values)
		if err != nil {
			return nil, err
		}
		metadata.Kind = exportKindApp
		return metadata, nil
	}

	return nil, errExportNotManaged
}

// parsePrefixedLines extracts the first value for each supplied prefix. This
// matches the container script's regex search for wrapper markers.
func parsePrefixedLines(text string, keys map[string]string) map[string]string {
	values := make(map[string]string, len(keys))
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		for key, prefix := range keys {
			if _, found := values[key]; found || !strings.HasPrefix(line, prefix) {
				continue
			}
			values[key] = strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return values
}

// parseLastPrefixedLines extracts the last value for each supplied prefix.
// Desktop files are key/value documents, so a later duplicate key is
// authoritative, matching the container script's desktop-metadata parser.
func parseLastPrefixedLines(text string, keys map[string]string) map[string]string {
	values := make(map[string]string, len(keys))
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		for key, prefix := range keys {
			if !strings.HasPrefix(line, prefix) {
				continue
			}
			values[key] = strings.TrimSpace(strings.TrimPrefix(line, prefix))
		}
	}
	return values
}

func metadataFromValues(values map[string]string) (*exportMetadata, error) {
	for _, key := range []string{containerValue, managerValue, rootfulValue, sourceValue} {
		if values[key] == "" {
			return nil, errExportNotManaged
		}
	}
	rootful := strings.EqualFold(values[rootfulValue], "true")
	if !rootful && !strings.EqualFold(values[rootfulValue], "false") {
		return nil, errExportNotManaged
	}
	owner := ExportOwner{
		Container: values[containerValue],
		Manager:   values[managerValue],
		Rootful:   rootful,
	}
	if !owner.valid() {
		return nil, errExportNotManaged
	}
	kind := exportKindBinary
	if values["requested"] != "" || values["icon"] != "" {
		kind = exportKindApp
	}
	return &exportMetadata{
		Kind:         kind,
		Owner:        owner,
		Icon:         values["icon"],
		Source:       values[sourceValue],
		Requested:    values["requested"],
		OriginalName: values["original_name"],
	}, nil
}

func recordFromMetadata(path string, metadata *exportMetadata) ExportRecord {
	timestamp := nowExportTimestamp()
	return ExportRecord{
		Version:      exportIndexVersion,
		Kind:         metadata.Kind,
		Owner:        metadata.Owner,
		Path:         path,
		Icon:         metadata.Icon,
		Source:       metadata.Source,
		Requested:    metadata.Requested,
		OriginalName: metadata.OriginalName,
		CreatedAt:    timestamp,
		UpdatedAt:    timestamp,
	}
}

func metadataMatchesRecord(metadata *exportMetadata, record ExportRecord) bool {
	return metadata != nil &&
		metadata.Kind == record.Kind &&
		sameExportOwner(metadata.Owner, record.Owner) &&
		metadata.Source == record.Source
}

func (p *exportPaths) underHome(path string) bool {
	path = filepath.Clean(path)
	rel, err := filepath.Rel(p.home, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func removeFileIfExists(path string) bool {
	err := os.Remove(path)
	if err == nil {
		return true
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	ui.DefaultLogger.Warn("failed to remove file", "path", path, "err", err)
	return false
}

func (p *exportPaths) deleteRecordArtifacts(record ExportRecord) {
	if safe, err := p.safePath(record.Path); err == nil {
		removeFileIfExists(safe)
		_ = cleanupOtterArtifacts(safe)
	} else if record.Path != "" {
		ui.DefaultLogger.Warn("skipping unsafe export cleanup", "path", record.Path, "err", err)
	}
	if record.Kind == exportKindApp && p.validIconPath(record.Icon) {
		removeFileIfExists(filepath.Clean(record.Icon))
		_ = cleanupOtterArtifacts(filepath.Clean(record.Icon))
	}
}

// cleanupOtterArtifacts removes the temp and backup siblings a staged export
// may have left behind after a crash and reports how many were removed.
func cleanupOtterArtifacts(path string) int {
	if path == "" {
		return 0
	}
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, base+".otter.tmp.") &&
			!strings.HasPrefix(name, base+".otter.bak.") &&
			!strings.HasPrefix(name, ".otter.tmp.") {
			continue
		}
		if !isOtterArtifactName(name) {
			continue
		}
		if removeFileIfExists(filepath.Join(dir, name)) {
			removed++
		}
	}
	return removed
}

func cleanupTempArtifacts(root string, includeRootful bool) int {
	removed := 0
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best-effort scan: skip unreadable entries
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !includeRootful && strings.HasPrefix(name, exportRootfulPrefix) {
			return nil
		}
		if isOtterArtifactName(name) {
			if removeFileIfExists(path) {
				removed++
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		ui.DefaultLogger.Warn("failed to scan for export artifacts", "path", root, "err", err)
	}
	return removed
}

// IndexListCommand lists every export recorded in this user's export index,
// across every container, manager, and mode.
type IndexListCommand struct{}

type IndexListOptions struct {
	JSON bool
}

type IndexListResult struct {
	Exports []ExportRecord
}

// IndexListJSONRecord is the stable machine-readable export record. Its
// field order is part of the public `index list --json` contract.
type IndexListJSONRecord struct {
	Version int         `json:"version"`
	Path    string      `json:"path"`
	Source  string      `json:"source"`
	Kind    string      `json:"kind"`
	Owner   ExportOwner `json:"owner"`
}

func NewIndexListCommand() *IndexListCommand {
	return &IndexListCommand{}
}

// Run lists the recorded exports in the requested format.
func (c *IndexListCommand) Run(ctx context.Context, w io.Writer, opts IndexListOptions) error {
	result, err := c.Execute(ctx, opts)
	if err != nil {
		return fmt.Errorf("failed to list exports: %w", err)
	}
	if opts.JSON {
		if err := WriteIndexListJSON(w, result.Exports); err != nil {
			return fmt.Errorf("failed to write index list JSON: %w", err)
		}
	}
	return nil
}

// WriteIndexListJSON writes one bare JSON array and exactly one newline.
func WriteIndexListJSON(w io.Writer, exports []ExportRecord) error {
	records := make([]IndexListJSONRecord, 0, len(exports))
	for _, export := range exports {
		records = append(records, IndexListJSONRecord{
			Version: export.Version,
			Path:    export.Path,
			Source:  export.Source,
			Kind:    export.Kind,
			Owner:   export.Owner,
		})
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal index list JSON: %w", err)
	}
	data = append(data, '\n')
	if _, err := w.Write(data); err != nil {
		return fmt.Errorf("failed to write index list JSON: %w", err)
	}
	return nil
}

func (c *IndexListCommand) Execute(ctx context.Context, opts IndexListOptions) (*IndexListResult, error) {
	paths, err := newExportPaths(ctx)
	if err != nil {
		return nil, err
	}
	records := paths.loadAllRecords()
	if opts.JSON {
		return &IndexListResult{Exports: records}, nil
	}
	if len(records) == 0 {
		ui.DefaultLogger.Info("no exports found")
		return &IndexListResult{}, nil
	}

	table := ui.NewTable(os.Stdout, "NAME", "TYPE", "CONTAINER", "MANAGER", "MODE", "PATH")
	for _, record := range records {
		name := record.OriginalName
		if name == "" {
			name = record.Requested
		}
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(record.Path), filepath.Ext(record.Path))
		}
		mode := rootlessValue
		if record.Owner.Rootful {
			mode = rootfulValue
		}
		table.AddRow(
			[]string{name, record.Kind, record.Owner.Container, record.Owner.Manager, mode, record.Path},
			[]func(string) string{ui.Teal, ui.Dim, nil, nil, ui.Dim, ui.Dim},
		)
	}
	table.Render()
	return &IndexListResult{Exports: records}, nil
}

// IndexRebuildCommand re-indexes otter-managed export files found on disk.
// It is additive and metadata-refreshing only: it never deletes an export file
// and it can move a record when the ownership metadata inside a file changed.
type IndexRebuildCommand struct{}

type IndexRebuildOptions struct {
	ScanPaths []string
	JSON      bool
}

type IndexRebuildResult struct {
	Added   int
	Updated int
	Skipped int
}

// Envelope returns the stable apply-mode envelope for a rebuild result.
func (r *IndexRebuildResult) Envelope() ActionEnvelope {
	if r == nil {
		return NewActionEnvelope("index rebuild", false, nil, nil)
	}
	status := ActionUnchanged
	if r.Added+r.Updated > 0 {
		status = ActionChanged
	}
	return NewActionEnvelope("index rebuild", false, []ActionResult{{
		Name:    exportSummaryName,
		Manager: managerHost,
		Status:  status,
		Detail:  fmt.Sprintf("added=%d updated=%d skipped=%d", r.Added, r.Updated, r.Skipped),
		Action:  "rebuild",
		Exports: r.Added + r.Updated,
	}}, nil)
}

func NewIndexRebuildCommand() *IndexRebuildCommand {
	return &IndexRebuildCommand{}
}

// Run rebuilds the export index and reports the result in JSON mode.
func (c *IndexRebuildCommand) Run(ctx context.Context, w io.Writer, opts IndexRebuildOptions) error {
	result, err := c.Execute(ctx, opts)
	if err != nil {
		return fmt.Errorf("failed to rebuild export index: %w", err)
	}
	if opts.JSON {
		return WriteActionEnvelopeResult(w, result.Envelope(), nil, ActionEnvelopeScope{}, "index rebuild failed")
	}
	return nil
}

//nolint:gocognit // rebuild flow: explicit validation and scan steps
func (c *IndexRebuildCommand) Execute(ctx context.Context, opts IndexRebuildOptions) (*IndexRebuildResult, error) {
	paths, err := newExportPaths(ctx)
	if err != nil {
		return nil, err
	}
	scanPaths, err := paths.safePaths(opts.ScanPaths)
	if err != nil {
		return nil, fmt.Errorf("unsafe export scan path: %w", err)
	}

	result := &IndexRebuildResult{}
	err = paths.withExportLock(func() error {
		// Scan while holding the lock so records cannot change between the
		// candidate scan and the index updates below.
		candidates, err := collectExportCandidates(append([]string{paths.binDir, paths.appsDir}, scanPaths...))
		if err != nil {
			return err
		}

		existing := make(map[string]ExportRecord)
		for _, record := range paths.loadAllRecords() {
			existing[record.Path] = record
		}

		for _, candidate := range candidates {
			metadata, err := readExportMetadata(candidate)
			if err != nil {
				result.Skipped++
				continue
			}

			record, found := existing[candidate]
			if found && sameExportOwner(record.Owner, metadata.Owner) {
				record.Kind = metadata.Kind
				record.Source = metadata.Source
				record.Icon = metadata.Icon
				record.Requested = metadata.Requested
				record.OriginalName = metadata.OriginalName
				record.UpdatedAt = nowExportTimestamp()
				record.Version = exportIndexVersion
				if err := paths.writeRecord(record); err != nil {
					return fmt.Errorf("failed to update export record: %w", err)
				}
				result.Updated++
				continue
			}

			if found {
				if err := paths.removeRecord(record.Owner, record.Path); err != nil {
					return fmt.Errorf("failed to move export record: %w", err)
				}
			}

			record = recordFromMetadata(candidate, metadata)
			if err := paths.writeRecord(record); err != nil {
				return fmt.Errorf("failed to write export record: %w", err)
			}
			if found {
				result.Updated++
			} else {
				result.Added++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if !opts.JSON {
		ui.DefaultLogger.Info(
			"export index rebuilt",
			"added", result.Added,
			"updated", result.Updated,
			"skipped", result.Skipped,
		)
	}
	return result, nil
}

//nolint:gocognit // candidate collection: explicit source checks
func collectExportCandidates(roots []string) ([]string, error) {
	seen := make(map[string]struct{})
	var candidates []string
	for _, root := range roots {
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve export path %s: %w", root, err)
		}
		root = filepath.Clean(absRoot)
		info, err := os.Lstat(root)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("failed to scan export path %s: %w", root, err)
		}
		if !info.IsDir() {
			if info.Mode().IsRegular() {
				if _, ok := seen[root]; !ok {
					seen[root] = struct{}{}
					candidates = append(candidates, root)
				}
			}
			continue
		}
		err = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // best-effort scan: skip unreadable entries
			}
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			if _, ok := seen[path]; !ok {
				seen[path] = struct{}{}
				candidates = append(candidates, path)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("failed to scan export path %s: %w", root, err)
		}
	}
	slices.Sort(candidates)
	return candidates, nil
}

// IndexPruneCommand removes stale records, orphaned otter-managed files,
// unreferenced icons, and leftover temp/backup artifacts. It is global and
// destructive, but only within the target user's own export locations.
type IndexPruneCommand struct{}

type IndexPruneOptions struct {
	ScanPaths []string
	Root      bool
	JSON      bool
}

type IndexPruneResult struct {
	RemovedRecords   int
	RemovedFiles     int
	RemovedIcons     int
	RemovedTemps     int
	RemovedEmptyDirs int
}

// Envelope returns the stable apply-mode envelope for a prune result.
func (r *IndexPruneResult) Envelope() ActionEnvelope {
	if r == nil {
		return NewActionEnvelope("index prune", false, nil, nil)
	}
	status := ActionUnchanged
	detail := "no stale exports or leftovers found"
	if r.RemovedRecords+r.RemovedFiles+r.RemovedIcons+r.RemovedTemps+r.RemovedEmptyDirs > 0 {
		status = ActionChanged
		detail = fmt.Sprintf("stale_records=%d orphan_files=%d orphan_icons=%d temp_artifacts=%d empty_dirs=%d",
			r.RemovedRecords, r.RemovedFiles, r.RemovedIcons, r.RemovedTemps, r.RemovedEmptyDirs)
	}
	return NewActionEnvelope("index prune", false, []ActionResult{{
		Name:    exportSummaryName,
		Manager: managerHost,
		Status:  status,
		Detail:  detail,
		Action:  "prune",
		Exports: r.RemovedRecords + r.RemovedFiles,
	}}, nil)
}

func NewIndexPruneCommand() *IndexPruneCommand {
	return &IndexPruneCommand{}
}

// RunIndexPrunePlan writes a read-only plan for pruning exports.
func RunIndexPrunePlan(ctx context.Context, w io.Writer, opts IndexPruneOptions) error {
	envelope, err := PlanIndexPrune(ctx, opts)
	return writePlanResult(w, envelope, err, opts.JSON, "index prune", printIndexPrunePlan)
}

func printIndexPrunePlan(w io.Writer, envelope ActionEnvelope) {
	fmt.Fprintf(w, "Would prune exports: %s\n", envelope.Results[0].Detail)
}

// Run prunes stale export records and artifacts, with JSON reporting on request.
func (c *IndexPruneCommand) Run(ctx context.Context, w io.Writer, opts IndexPruneOptions) error {
	result, err := c.Execute(ctx, opts)
	if err != nil {
		return fmt.Errorf("failed to prune exports: %w", err)
	}
	if opts.JSON {
		return WriteActionEnvelopeResult(w, result.Envelope(), nil, ActionEnvelopeScope{}, "index prune failed")
	}
	return nil
}

//nolint:gocognit // prune flow: explicit confirmation and scan steps
func (c *IndexPruneCommand) Execute(ctx context.Context, opts IndexPruneOptions) (*IndexPruneResult, error) {
	paths, err := newExportPaths(ctx)
	if err != nil {
		return nil, err
	}
	scanPaths, err := paths.safePaths(opts.ScanPaths)
	if err != nil {
		return nil, fmt.Errorf("unsafe export scan path: %w", err)
	}

	result := &IndexPruneResult{}
	err = paths.withExportLock(func() error {
		records := paths.loadAllRecords()
		validRecords := make(map[string]ExportRecord)
		for _, record := range records {
			if record.Owner.Rootful && !opts.Root {
				validRecords[record.Path] = record
				continue
			}
			metadata, err := readExportMetadata(record.Path)
			if err != nil || !metadataMatchesRecord(metadata, record) {
				if err := paths.removeRecord(record.Owner, record.Path); err != nil {
					ui.DefaultLogger.Warn("failed to remove stale export record", "path", record.Path, "err", err)
				} else {
					result.RemovedRecords++
				}
				continue
			}
			validRecords[record.Path] = record
		}

		candidates, err := collectExportCandidates(append([]string{paths.binDir, paths.appsDir}, scanPaths...))
		if err != nil {
			return err
		}
		for _, candidate := range candidates {
			if _, ok := validRecords[candidate]; ok {
				continue
			}
			metadata, err := readExportMetadata(candidate)
			if err != nil {
				continue
			}
			if metadata.Owner.Rootful && !opts.Root {
				continue
			}
			if removeFileIfExists(candidate) {
				result.RemovedFiles++
			}
			if metadata.Kind == exportKindApp && paths.validIconPath(metadata.Icon) {
				if removeFileIfExists(filepath.Clean(metadata.Icon)) {
					result.RemovedIcons++
				}
			}
			result.RemovedTemps += cleanupOtterArtifacts(candidate)
			if paths.validIconPath(metadata.Icon) {
				result.RemovedTemps += cleanupOtterArtifacts(filepath.Clean(metadata.Icon))
			}
		}

		referencedIcons := make(map[string]struct{})
		for _, record := range paths.loadAllRecords() {
			if paths.validIconPath(record.Icon) {
				referencedIcons[filepath.Clean(record.Icon)] = struct{}{}
			}
		}
		result.RemovedIcons += removeOrphanIcons(paths.iconsDir, referencedIcons, opts.Root)

		for _, root := range []string{paths.binDir, paths.appsDir, paths.iconsDir, paths.indexRoot} {
			result.RemovedTemps += cleanupTempArtifacts(root, opts.Root)
		}

		result.RemovedEmptyDirs = removeEmptyDirs(paths.indexRoot)
		return nil
	})
	if err != nil {
		return nil, err
	}

	if !opts.JSON {
		ui.DefaultLogger.Info(
			"exports pruned",
			"records", result.RemovedRecords,
			"files", result.RemovedFiles,
			"icons", result.RemovedIcons,
			"artifacts", result.RemovedTemps,
			"empty_dirs", result.RemovedEmptyDirs,
		)
	}
	return result, nil
}

// PlanIndexPrune mirrors the prune decision tree without taking the export
// lock or removing anything. It reports one host-scope row whose detail carries
// the individual counters used by the apply path.
//
//nolint:cyclop,funlen,gocognit,gocyclo // prune planning mirrors the apply decision tree explicitly
func PlanIndexPrune(ctx context.Context, opts IndexPruneOptions) (ActionEnvelope, error) {
	paths, err := newExportPaths(ctx)
	if err != nil {
		return ActionEnvelope{}, err
	}
	scanPaths, err := paths.safePaths(opts.ScanPaths)
	if err != nil {
		return ActionEnvelope{}, fmt.Errorf("unsafe export scan path: %w", err)
	}

	records := paths.loadAllRecords()
	validRecords := make(map[string]ExportRecord, len(records))
	staleExportPaths := make(map[string]struct{})
	removedPaths := make(map[string]struct{})
	staleRecords := 0
	for _, record := range records {
		if record.Owner.Rootful && !opts.Root {
			validRecords[record.Path] = record
			continue
		}
		metadata, err := readExportMetadata(record.Path)
		if err == nil && metadataMatchesRecord(metadata, record) {
			validRecords[record.Path] = record
			continue
		}
		staleRecords++
		staleExportPaths[record.Path] = struct{}{}
		for _, file := range plannedRecordFiles(paths, record) {
			removedPaths[file] = struct{}{}
		}
	}

	roots := append([]string{paths.binDir, paths.appsDir}, scanPaths...)
	candidates, err := collectExportCandidates(roots)
	if err != nil {
		return ActionEnvelope{}, err
	}
	orphanFiles := make(map[string]struct{})
	orphanIcons := make(map[string]struct{})
	for _, candidate := range candidates {
		if _, ok := validRecords[candidate]; ok {
			continue
		}
		metadata, err := readExportMetadata(candidate)
		if err != nil {
			continue
		}
		if metadata.Owner.Rootful && !opts.Root {
			continue
		}
		orphanFiles[candidate] = struct{}{}
		if metadata.Kind == exportKindApp && paths.validIconPath(metadata.Icon) {
			icon := filepath.Clean(metadata.Icon)
			if regularFileExists(icon) {
				orphanIcons[icon] = struct{}{}
			}
		}
	}

	artifactPaths := make(map[string]struct{})
	for _, path := range append(pathKeys(orphanFiles), pathKeys(orphanIcons)...) {
		for _, artifact := range plannedSiblingArtifacts(path) {
			artifactPaths[artifact] = struct{}{}
		}
	}

	referencedIcons := make(map[string]struct{})
	for _, record := range records {
		if _, stale := staleExportPaths[record.Path]; stale {
			continue
		}
		if paths.validIconPath(record.Icon) {
			referencedIcons[filepath.Clean(record.Icon)] = struct{}{}
		}
	}
	for _, icon := range plannedOrphanIcons(paths.iconsDir, referencedIcons, opts.Root) {
		orphanIcons[icon] = struct{}{}
		for _, artifact := range plannedSiblingArtifacts(icon) {
			artifactPaths[artifact] = struct{}{}
		}
	}

	tempArtifacts := make(map[string]struct{})
	for _, root := range []string{paths.binDir, paths.appsDir, paths.iconsDir, paths.indexRoot} {
		for _, artifact := range plannedTempArtifacts(root, opts.Root) {
			tempArtifacts[artifact] = struct{}{}
		}
	}
	for path := range tempArtifacts {
		removedPaths[path] = struct{}{}
	}
	for path := range artifactPaths {
		removedPaths[path] = struct{}{}
	}
	for path := range orphanIcons {
		removedPaths[path] = struct{}{}
	}
	emptyDirs := plannedEmptyIndexDirs(paths.indexRoot, removedPaths)

	detail := fmt.Sprintf(
		"stale_records=%d orphan_files=%d orphan_icons=%d temp_artifacts=%d empty_dirs=%d",
		staleRecords, len(orphanFiles), len(orphanIcons), len(tempArtifacts), len(emptyDirs),
	)
	status := ActionWouldChange
	if staleRecords+len(orphanFiles)+len(orphanIcons)+len(tempArtifacts)+len(emptyDirs) == 0 {
		status = ActionUnchanged
		detail = "no stale exports or leftovers found"
	}
	result := ActionResult{
		Name:    exportSummaryName,
		Manager: managerHost,
		Status:  status,
		Detail:  detail,
		Action:  "prune",
		Exports: staleRecords + len(orphanFiles),
	}
	return NewActionEnvelope("index prune", true, []ActionResult{result}, nil), nil
}

func pathKeys(set map[string]struct{}) []string {
	paths := make([]string, 0, len(set))
	for path := range set {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

func plannedRecordFiles(paths *exportPaths, record ExportRecord) []string {
	canonical := paths.recordFile(record.Owner, record.Path)
	files := []string{canonical}
	ownerDir := paths.ownerDir(record.Owner)
	entries, err := os.ReadDir(ownerDir)
	if err != nil {
		return files
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == filepath.Base(canonical) ||
			!strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(ownerDir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var candidate ExportRecord
		if err := json.Unmarshal(data, &candidate); err != nil ||
			!sameExportOwner(candidate.Owner, record.Owner) {
			continue
		}
		if !filepath.IsAbs(candidate.Path) {
			candidate.Path = filepath.Join(paths.home, candidate.Path)
		}
		if safe, err := paths.safePath(candidate.Path); err != nil ||
			safe != paths.cleanExportPath(record.Path) {
			continue
		}
		files = append(files, path)
	}
	return files
}

func plannedSiblingArtifacts(path string) []string {
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var artifacts []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, base+".otter.tmp.") &&
			!strings.HasPrefix(name, base+".otter.bak.") &&
			!strings.HasPrefix(name, ".otter.tmp.") {
			continue
		}
		if !isOtterArtifactName(name) {
			continue
		}
		artifact := filepath.Join(dir, name)
		if regularFileExists(artifact) {
			artifacts = append(artifacts, artifact)
		}
	}
	return artifacts
}

func plannedOrphanIcons(iconsDir string, referenced map[string]struct{}, includeRootful bool) []string {
	var icons []string
	err := filepath.WalkDir(iconsDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best-effort scan: skip unreadable entries
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
			return nil
		}
		if _, ok := referenced[filepath.Clean(path)]; ok {
			return nil
		}
		if !includeRootful && strings.HasPrefix(entry.Name(), exportRootfulPrefix) {
			return nil
		}
		if isOtterArtifactName(entry.Name()) {
			return nil
		}
		icons = append(icons, path)
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return icons
}

func plannedTempArtifacts(root string, includeRootful bool) []string {
	var artifacts []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best-effort scan: skip unreadable entries
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !includeRootful && strings.HasPrefix(name, exportRootfulPrefix) {
			return nil
		}
		if isOtterArtifactName(name) && regularFileExists(path) {
			artifacts = append(artifacts, path)
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return artifacts
}

func plannedEmptyIndexDirs(root string, removed map[string]struct{}) []string {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() && path != root {
			dirs = append(dirs, path)
		}
		return nil
	})
	slices.SortFunc(dirs, func(a, b string) int {
		return len(b) - len(a)
	})

	var empty []string
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		removable := true
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if _, ok := removed[path]; ok {
				continue
			}
			if entry.IsDir() {
				if slices.Contains(empty, path) {
					continue
				}
			}
			removable = false
			break
		}
		if removable {
			removed[dir] = struct{}{}
			empty = append(empty, dir)
		}
	}
	return empty
}

func removeOrphanIcons(iconsDir string, referenced map[string]struct{}, includeRootful bool) int {
	removed := 0
	err := filepath.WalkDir(iconsDir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best-effort scan: skip unreadable entries
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if _, ok := referenced[filepath.Clean(path)]; ok {
			return nil
		}
		if !includeRootful && strings.HasPrefix(entry.Name(), exportRootfulPrefix) {
			return nil
		}
		if isOtterArtifactName(entry.Name()) {
			return nil
		}
		if removeFileIfExists(path) {
			removed++
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		ui.DefaultLogger.Warn("failed to scan export icons", "path", iconsDir, "err", err)
	}
	return removed
}

func removeEmptyDirs(root string) int {
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // best-effort cleanup: skip unreadable entries
		}
		if entry.IsDir() && path != root {
			dirs = append(dirs, path)
		}
		return nil
	})
	slices.SortFunc(dirs, func(a, b string) int {
		return len(b) - len(a)
	})
	removed := 0
	for _, dir := range dirs {
		if err := os.Remove(dir); err == nil {
			removed++
		}
	}
	return removed
}

// IndexDeleteCommand deletes exactly one export by its host path. The path
// is validated against the target user's home and the file must carry a valid
// owner marker, so a desktop action cannot delete an arbitrary host file.
type IndexDeleteCommand struct{}

type IndexDeleteOptions struct {
	Path string
}

type IndexDeleteResult struct {
	Name    string
	Path    string
	Owner   ExportOwner
	Changed bool
	Detail  string
}

// Envelope returns the stable apply-mode envelope for a delete result.
func (r *IndexDeleteResult) Envelope() ActionEnvelope {
	if r == nil {
		return NewActionEnvelope("index delete", false, nil, nil)
	}
	status := ActionUnchanged
	if r.Changed {
		status = ActionChanged
	}
	manager := r.Owner.Manager
	if manager == "" {
		manager = managerHost
	}
	return NewActionEnvelope("index delete", false, []ActionResult{{
		Name:    r.Name,
		Manager: manager,
		Rootful: r.Owner.Rootful,
		Status:  status,
		Detail:  r.Detail,
		Action:  "delete",
	}}, nil)
}

func NewIndexDeleteCommand() *IndexDeleteCommand {
	return &IndexDeleteCommand{}
}

// Run deletes an export and reports the result in JSON mode.
func (c *IndexDeleteCommand) Run(ctx context.Context, w io.Writer, opts IndexDeleteOptions, jsonOutput bool) error {
	result, err := c.Execute(ctx, opts)
	if err != nil {
		return fmt.Errorf("failed to delete export: %w", err)
	}
	if jsonOutput {
		return WriteActionEnvelopeResult(w, result.Envelope(), nil, ActionEnvelopeScope{}, "index delete failed")
	}
	return nil
}

//nolint:gocognit // delete flow: explicit validation and cleanup steps
func (c *IndexDeleteCommand) Execute(ctx context.Context, opts IndexDeleteOptions) (*IndexDeleteResult, error) {
	if strings.TrimSpace(opts.Path) == "" {
		return nil, errors.New("export path is required")
	}
	paths, err := newExportPaths(ctx)
	if err != nil {
		return nil, err
	}

	exportPath, err := paths.safePath(opts.Path)
	if err != nil {
		return nil, fmt.Errorf("refusing to delete %s: %w", opts.Path, err)
	}
	result := &IndexDeleteResult{
		Name: filepath.Base(exportPath),
		Path: exportPath,
	}

	err = paths.withExportLock(func() error {
		var record *ExportRecord
		for _, candidate := range paths.loadAllRecords() {
			if candidate.Path == exportPath {
				recordCopy := candidate
				record = &recordCopy
				break
			}
		}

		info, err := os.Lstat(exportPath)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				if record != nil {
					result.Owner = record.Owner
					result.Changed = true
					result.Detail = "stale export record removed"
					paths.deleteRecordArtifacts(*record)
					return paths.removeRecord(record.Owner, record.Path)
				}
				result.Detail = "no export found"
				return nil
			}
			return fmt.Errorf("failed to inspect export: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to delete %s: not a regular file", exportPath)
		}

		metadata, err := readExportMetadata(exportPath)
		if err != nil {
			if errors.Is(err, errExportNotManaged) {
				return fmt.Errorf("refusing to delete %s: not an otter-managed export", exportPath)
			}
			return fmt.Errorf("failed to read export metadata: %w", err)
		}
		if record != nil && !sameExportOwner(record.Owner, metadata.Owner) {
			return fmt.Errorf("refusing to delete %s: ownership metadata does not match the export index", exportPath)
		}

		deleted := *metadata
		recordToDelete := recordFromMetadata(exportPath, &deleted)
		if record != nil {
			recordToDelete = *record
		}
		result.Owner = metadata.Owner
		result.Changed = true
		result.Detail = "export removed"
		paths.deleteRecordArtifacts(recordToDelete)
		return paths.removeRecord(metadata.Owner, exportPath)
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// CleanupContainerExports removes every export belonging to one owner. It is
// used by `otter remove` and by scoped pruning; callers outside the host
// export commands get the same lock and the same absolute ownership rule.
//
//nolint:gocognit // cleanup flow: explicit per-container checks
func CleanupContainerExports(ctx context.Context, manager, container string, rootful, prune bool) error {
	owner := ExportOwner{Container: container, Manager: manager, Rootful: rootful}
	if !owner.valid() {
		return fmt.Errorf("cannot clean exports for %s: invalid owner", owner.label())
	}
	paths, err := newExportPaths(ctx)
	if err != nil {
		return err
	}

	return paths.withExportLock(func() error {
		records := paths.loadOwnerRecords(owner)
		known := make(map[string]struct{}, len(records))
		for _, record := range records {
			known[record.Path] = struct{}{}
			paths.deleteRecordArtifacts(record)
			if err := paths.removeRecord(owner, record.Path); err != nil {
				ui.DefaultLogger.Warn("failed to remove export record", "path", record.Path, "err", err)
			}
		}

		// The index is authoritative, but a container may have been removed
		// before its record was written, so sweep the managed directories for
		// files carrying the same owner marker.
		candidates, err := collectExportCandidates([]string{paths.binDir, paths.appsDir})
		if err != nil {
			return err
		}
		for _, candidate := range candidates {
			if _, ok := known[candidate]; ok {
				continue
			}
			metadata, err := readExportMetadata(candidate)
			if err != nil || !sameExportOwner(metadata.Owner, owner) {
				continue
			}
			if removeFileIfExists(candidate) {
				ui.DefaultLogger.Info("removed export", "path", candidate)
			}
			if metadata.Kind == exportKindApp && paths.validIconPath(metadata.Icon) {
				removeFileIfExists(filepath.Clean(metadata.Icon))
				_ = cleanupOtterArtifacts(filepath.Clean(metadata.Icon))
			}
			_ = cleanupOtterArtifacts(candidate)
		}

		if prune {
			ownerPath, err := paths.safePath(paths.ownerDir(owner))
			if err == nil {
				_ = os.RemoveAll(ownerPath)
			} else {
				ui.DefaultLogger.Warn("skipping unsafe owner cleanup", "path", paths.ownerDir(owner), "err", err)
			}
			_ = removeEmptyDirs(paths.indexRoot)
		}
		return nil
	})
}
