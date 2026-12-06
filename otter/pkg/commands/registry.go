package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/registry"
	"github.com/ferret-linux/otter/pkg/ui"
)

// blockingContainers returns the names of otter-managed containers (running
// or stopped) whose image resolves to the same local image ID as imageRef.
// Comparison uses ContainerImageID, each container's frozen image binding
// from when it was created, rather than resolving Container.Image (a tag
// string) through ImageID — a tag can move to a different build after the
// container was created (e.g. a later registry pull refresh), and
// re-resolving it would silently report whatever the tag points to now,
// not what the container is actually running on.
func blockingContainers(
	ctx context.Context,
	cm containermanager.ContainerManager,
	containers []containermanager.Container,
	imageRef string,
) ([]string, error) {
	targetID, ok := cm.ImageID(ctx, imageRef)
	if !ok {
		return nil, fmt.Errorf("failed to resolve image ID for '%s'", imageRef)
	}

	var names []string
	for _, c := range containers {
		if !c.IsOtterContainer() {
			continue
		}
		containerImageID, ok := cm.ContainerImageID(ctx, c.Name)
		if !ok {
			continue
		}
		if containerImageID == targetID {
			names = append(names, c.Name)
		}
	}
	return names, nil
}

// relativeTime returns a human-readable relative time string for an RFC3339 timestamp.
func relativeTime(s string) string {
	if s == "" {
		return unknownValue
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return unknownValue
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		m := int(d.Minutes())
		if m == 1 {
			return "1 minute ago"
		}
		return fmt.Sprintf("%d minutes ago", m)
	case d < 24*time.Hour:
		h := int(d.Hours())
		if h == 1 {
			return "1 hour ago"
		}
		return fmt.Sprintf("%d hours ago", h)
	case d < 7*24*time.Hour:
		day := int(d.Hours() / 24)
		if day == 1 {
			return "1 day ago"
		}
		return fmt.Sprintf("%d days ago", day)
	case d < 30*24*time.Hour:
		w := int(d.Hours() / 24 / 7)
		if w == 1 {
			return "1 week ago"
		}
		return fmt.Sprintf("%d weeks ago", w)
	case d < 365*24*time.Hour:
		mo := int(d.Hours() / 24 / 30)
		if mo == 1 {
			return "1 month ago"
		}
		return fmt.Sprintf("%d months ago", mo)
	default:
		y := int(d.Hours() / 24 / 365)
		if y == 1 {
			return "1 year ago"
		}
		return fmt.Sprintf("%d years ago", y)
	}
}

type RegistryListOptions struct {
	All  bool
	JSON bool
}

type RegistryListCommand struct {
	containerManager containermanager.ContainerManager
}

func NewRegistryListCommand(cm containermanager.ContainerManager) *RegistryListCommand {
	return &RegistryListCommand{containerManager: cm}
}

func (c *RegistryListCommand) Execute(ctx context.Context, opts RegistryListOptions) error {
	props, err := registry.Fetch(ctx)
	if err != nil {
		return fmt.Errorf("failed to fetch registry: %w", err)
	}
	index := registry.IndexByOfficialImage(props)
	if opts.JSON {
		return registryListJSON(ctx, c.containerManager, props, index, opts.All)
	}
	registryList(ctx, c.containerManager, props, index, opts.All)
	return nil
}

type RegistryPullOptions struct {
	Names   []string
	All     bool
	Force   bool
	Rootful bool
	JSON    bool
}

// RegistryPullResult carries per-image rows from an apply-mode pull.
type RegistryPullResult struct {
	Results []ActionResult
}

// Envelope returns the finalized apply-mode envelope for a pull result.
func (r *RegistryPullResult) Envelope() ActionEnvelope {
	if r == nil {
		return NewActionEnvelope("registry pull", false, nil, nil)
	}
	return NewActionEnvelope("registry pull", false, r.Results, nil)
}

type RegistryPullCommand struct {
	containerManager containermanager.ContainerManager
	progress         *ui.Progress
}

func NewRegistryPullCommand(cm containermanager.ContainerManager) *RegistryPullCommand {
	return &RegistryPullCommand{
		containerManager: cm,
		progress:         ui.NewProgress(os.Stderr),
	}
}

// Run pulls registry images and reports the result in JSON mode.
func (c *RegistryPullCommand) Run(ctx context.Context, w io.Writer, opts RegistryPullOptions) error {
	result, err := c.Execute(ctx, opts)
	if opts.JSON {
		return WriteActionEnvelopeResult(w, result.Envelope(), err, ActionEnvelopeScope{}, "registry pull failed")
	}
	if err != nil {
		return fmt.Errorf("failed to pull from registry: %w", err)
	}
	return nil
}

func (c *RegistryPullCommand) Execute(ctx context.Context, opts RegistryPullOptions) (*RegistryPullResult, error) {
	props, err := registry.Fetch(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch registry: %w", err)
	}
	index := registry.IndexByOfficialImage(props)
	targets, err := resolvePullTargets(ctx, c.containerManager, props, index, opts.Names, opts.All, opts.Force)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve pull targets: %w", err)
	}

	if !opts.JSON {
		for _, ref := range targets {
			if err := registry.Pull(ctx, c.containerManager, ref, "", c.progress); err != nil {
				return nil, fmt.Errorf("failed to pull image '%s': %w", ref, err)
			}
		}
		return &RegistryPullResult{Results: []ActionResult{}}, nil
	}

	c.progress = ui.NewProgress(io.Discard)
	results := make([]ActionResult, 0, len(targets))
	for _, ref := range targets {
		result := batchActionResult(ref, "registry pull", c.containerManager, opts.Rootful)
		if err := registry.Pull(ctx, c.containerManager, ref, "", c.progress); err != nil {
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
		} else {
			result.Status = ActionChanged
			result.Detail = "pulled"
		}
		results = append(results, result)
	}
	return &RegistryPullResult{Results: results}, nil
}

type RegistryRemoveOptions struct {
	Names   []string
	All     bool
	Force   bool
	Rootful bool
	JSON    bool
}

// RegistryRemoveResult carries per-image rows from an apply-mode remove.
type RegistryRemoveResult struct {
	Results []ActionResult
}

// Envelope returns the finalized apply-mode envelope for a remove result.
func (r *RegistryRemoveResult) Envelope() ActionEnvelope {
	if r == nil {
		return NewActionEnvelope("registry remove", false, nil, nil)
	}
	return NewActionEnvelope("registry remove", false, r.Results, nil)
}

type RegistryRemoveCommand struct {
	containerManager containermanager.ContainerManager
}

func NewRegistryRemoveCommand(cm containermanager.ContainerManager) *RegistryRemoveCommand {
	return &RegistryRemoveCommand{
		containerManager: cm,
	}
}

// Run removes registry images and reports the result in JSON mode.
func (c *RegistryRemoveCommand) Run(ctx context.Context, w io.Writer, opts RegistryRemoveOptions) error {
	result, err := c.Execute(ctx, opts)
	if opts.JSON {
		return WriteActionEnvelopeResult(w, result.Envelope(), err, ActionEnvelopeScope{}, "registry remove failed")
	}
	if err != nil {
		return fmt.Errorf("failed to remove from registry: %w", err)
	}
	return nil
}

func (c *RegistryRemoveCommand) Execute(ctx context.Context, opts RegistryRemoveOptions) (*RegistryRemoveResult, error) {
	props, err := registry.Fetch(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch registry: %w", err)
	}
	targets, err := resolveRemoveTargets(ctx, c.containerManager, props, opts.Names, opts.All)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve remove targets: %w", err)
	}

	if opts.JSON {
		results, err := c.removeTargetsApply(ctx, opts, targets)
		if err != nil {
			return nil, err
		}
		return &RegistryRemoveResult{Results: results}, nil
	}

	if opts.Force {
		return nil, c.removeTargets(ctx, targets, opts.Force)
	}

	containers, err := c.containerManager.ListContainers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list containers: %w", err)
	}

	removable, blocked, err := c.partitionRemoveTargets(ctx, targets, containers)
	if err != nil {
		return nil, err
	}
	if len(blocked) == len(targets) && len(targets) > 0 {
		return nil, allTargetsBlockedError(targets, blocked)
	}
	for _, ref := range targets {
		if names, ok := blocked[ref]; ok {
			ui.DefaultLogger.Warn("image in use, skipping", "image", ref, "containers", strings.Join(names, ", "))
		}
	}
	return nil, c.removeTargets(ctx, removable, opts.Force)
}

// blockedImages reports every target that is still in use by an otter
// container. Images that vanished while being checked are ignored.
func (c *RegistryRemoveCommand) blockedImages(
	ctx context.Context,
	targets []string,
) (map[string][]string, error) {
	containers, err := c.containerManager.ListContainers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list containers: %w", err)
	}
	blocked := make(map[string][]string)
	for _, ref := range targets {
		if !c.containerManager.ImageExists(ctx, ref) {
			continue
		}
		names, err := blockingContainers(ctx, c.containerManager, containers, ref)
		if err != nil {
			if !c.containerManager.ImageExists(ctx, ref) {
				continue
			}
			return nil, fmt.Errorf("failed to check image usage for '%s': %w", ref, err)
		}
		if len(names) > 0 {
			blocked[ref] = names
		}
	}
	return blocked, nil
}

// removeTargetsApply resolves block reasons once and emits one row per target
// in target order. Partial blocks are skipped; an all-blocked request fails
// every row with image_in_use instead of a scope-level error.
func (c *RegistryRemoveCommand) removeTargetsApply(
	ctx context.Context,
	opts RegistryRemoveOptions,
	targets []string,
) ([]ActionResult, error) {
	blocked := make(map[string][]string)
	if !opts.Force {
		var err error
		blocked, err = c.blockedImages(ctx, targets)
		if err != nil {
			return nil, err
		}
	}

	allBlocked := !opts.Force && len(targets) > 0 && len(blocked) == len(targets)
	results := make([]ActionResult, 0, len(targets))
	for _, ref := range targets {
		result := batchActionResult(ref, "registry remove", c.containerManager, opts.Rootful)
		if !c.containerManager.ImageExists(ctx, ref) {
			result.Status = ActionSkipped
			result.StatusCode = StatusCodeNotFound
			result.Detail = "image not found locally"
			results = append(results, result)
			continue
		}
		if names, ok := blocked[ref]; ok {
			if allBlocked {
				result.Status = ActionFailed
			} else {
				result.Status = ActionSkipped
			}
			result.StatusCode = StatusCodeImageInUse
			result.Detail = "in use by: " + strings.Join(names, ", ")
			results = append(results, result)
			continue
		}
		if err := c.containerManager.RemoveImage(ctx, ref, opts.Force); err != nil {
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
		} else {
			result.Status = ActionChanged
			result.Detail = verbRemoved
		}
		results = append(results, result)
	}
	return results, nil
}

func (c *RegistryRemoveCommand) partitionRemoveTargets(
	ctx context.Context,
	targets []string,
	containers []containermanager.Container,
) ([]string, map[string][]string, error) {
	removable := make([]string, 0, len(targets))
	blocked := make(map[string][]string)
	for _, ref := range targets {
		if !c.containerManager.ImageExists(ctx, ref) {
			ui.DefaultLogger.Warn("image not found locally, skipping", "image", ref)
			continue
		}
		names, err := blockingContainers(ctx, c.containerManager, containers, ref)
		if err != nil {
			if !c.containerManager.ImageExists(ctx, ref) {
				ui.DefaultLogger.Warn("image not found locally, skipping", "image", ref)
				continue
			}
			return nil, nil, fmt.Errorf("failed to check image usage for '%s': %w", ref, err)
		}
		if len(names) > 0 {
			blocked[ref] = names
			continue
		}
		removable = append(removable, ref)
	}
	return removable, blocked, nil
}

func allTargetsBlockedError(targets []string, blocked map[string][]string) error {
	var b strings.Builder
	b.WriteString("all target images are in use, nothing removed:")
	for _, ref := range targets {
		fmt.Fprintf(&b, "\n  %s (in use by: %s)", ref, strings.Join(blocked[ref], ", "))
	}
	return errors.New(b.String())
}

// removeTargets attempts to remove every ref in targets, continuing past
// individual failures so every target is attempted before reporting.
// Images that are not present locally are skipped with a warning; only
// actual removal failures produce a non-nil error after all targets
// have been tried.
func (c *RegistryRemoveCommand) removeTargets(ctx context.Context, targets []string, force bool) error {
	var failed []string
	for _, ref := range targets {
		if !c.containerManager.ImageExists(ctx, ref) {
			ui.DefaultLogger.Warn("image not found locally, skipping", "image", ref)
			continue
		}
		if err := c.containerManager.RemoveImage(ctx, ref, force); err != nil {
			ui.DefaultLogger.Warn("failed to remove image", "image", ref, "error", err)
			failed = append(failed, ref)
			continue
		}
		ui.DefaultLogger.Info(verbRemoved, "image", ref)
	}
	if len(failed) > 0 {
		return fmt.Errorf("failed to remove: %s", strings.Join(failed, ", "))
	}
	return nil
}

//nolint:gochecknoglobals // package-level family display lookup table is effectively a constant
var familyDisplayNames = map[string]string{
	"alma":        "AlmaLinux",
	"alpine":      "Alpine",
	"amazonlinux": "Amazon Linux",
	"arch":        "Archlinux",
	"artix":       "Artix",
	"blackarch":   "BlackArch",
	"centos":      "CentOS",
	"chimera":     "Chimera",
	"debian":      "Debian",
	"devuan":      "Devuan",
	"fedora":      "Fedora",
	"gentoo":      "Gentoo",
	"guix":        "GNU Guix",
	"homebrew":    "Homebrew",
	"kali":        "Kali Linux",
	"opensuse":    "OpenSUSE",
	"oracle":      "Oracle Linux",
	"rhel":        "RHEL UBI",
	"rocky":       "Rocky Linux",
	"slackware":   "Slackware",
	"steamos":     "SteamOS",
	"ubuntu":      "Ubuntu",
	"void":        "Void Linux",
	"wolfi":       "Wolfi",
}

// sortedEntries returns the properties' image entries, optionally filtered
// to enabled-only (when all is false), grouped by raw family key and ordered
// by name length (shortest first). Ties sort alphabetically. This keeps the
// registry list stable across runs regardless of the order properties were
// fetched in.
func sortedEntries(images []registry.ImageEntry, all bool) []registry.ImageEntry {
	entries := make([]registry.ImageEntry, 0, len(images))
	for _, entry := range images {
		if !all && !entry.Enabled {
			continue
		}
		entries = append(entries, entry)
	}

	slices.SortFunc(entries, func(a, b registry.ImageEntry) int {
		if byFamily := strings.Compare(familyKey(a), familyKey(b)); byFamily != 0 {
			return byFamily
		}
		byLen := len(a.Name) - len(b.Name)
		if byLen != 0 {
			return byLen
		}
		return strings.Compare(a.Name, b.Name)
	})
	return entries
}

// reportUnknownImage renders the available short names when a bare image name
// is not in the live catalog. The table mirrors `otter registry list` but keeps
// only the family and image columns, which are the useful choices here. It is
// a diagnostic, so it belongs on stderr and must not pollute --json stdout.
func reportUnknownImage(props *registry.ImagesProperties, err error) error {
	var unknown *registry.UnknownShortNameError
	if !errors.As(err, &unknown) || props == nil {
		return err
	}
	entries := sortedEntries(props.Images, true)
	t := ui.NewTable(os.Stderr, "FAMILY", "IMAGES")
	lastKey := ""
	first := true
	var names []string
	flush := func(display string) {
		if lastKey == "" {
			return
		}
		if !first {
			t.AddSeparator()
		}
		first = false
		t.AddRow([]string{display, strings.Join(names, ", ")}, []func(string) string{ui.Dim, ui.Teal})
	}
	display := ""
	for _, entry := range entries {
		key := familyKey(entry)
		if key != lastKey {
			flush(display)
			lastKey = key
			display = familyDisplayName(entry)
			names = nil
		}
		names = append(names, entry.Name)
	}
	flush(display)
	t.Render()
	return err
}

func displayImageRef(entry registry.ImageEntry) (string, bool) {
	if entry.Enabled {
		return entry.OfficialImage, true
	}
	if entry.IsReliableFallback && entry.FallbackVendorImage != "" {
		return entry.FallbackVendorImage, true
	}
	return "", false
}

func familyKey(entry registry.ImageEntry) string {
	if entry.Family == "" {
		return "-"
	}
	return entry.Family
}

// familyDisplayName returns the human-facing label for an image family. The
// raw family key remains the source of truth for sorting and JSON output.
func familyDisplayName(entry registry.ImageEntry) string {
	key := familyKey(entry)
	if name, ok := familyDisplayNames[key]; ok {
		return name
	}
	return key
}

// registryList renders a table of available images from props.
// ARCH and IMAGE are only shown in the --all view; the default view drops
// them and keeps NAME, LOCAL, plus the new SIZE column.
// Images are grouped by raw family key and sorted by name length (shortest
// first) so output is stable regardless of the order properties list them in.
// Only the first row of each family shows its display label; continuation
// rows leave the FAMILY cell blank and use a light row divider, while a full
// divider marks the start of each family group.
// SIZE reflects whether the image is pulled: the compressed (download) size
// when not pulled yet, otherwise the on-disk size. A LOCAL column is shown
// for enabled entries, reflecting whether the image is pulled and, if so,
// how it compares to the latest known remote build.
//
//nolint:gocognit // registry list rendering: explicit status and availability branches
func registryList(
	ctx context.Context,
	cm containermanager.ContainerManager,
	props *registry.ImagesProperties,
	index map[string]*registry.ImageEntry,
	all bool,
) {
	var t *ui.Table
	if all {
		t = ui.NewTable(os.Stdout, "FAMILY", "NAME", "ARCH", "STATUS", "BUILT", "LOCAL", "SIZE", "IMAGE")
	} else {
		t = ui.NewTable(os.Stdout, "FAMILY", "NAME", "LOCAL", "SIZE")
	}

	entries := sortedEntries(props.Images, all)
	lastFamilyKey := ""

	for _, entry := range entries {
		key := familyKey(entry)
		if lastFamilyKey != "" {
			if key != lastFamilyKey {
				t.AddSeparator()
			} else {
				t.AddRowSeparator()
			}
		}
		familyCell := ""
		if key != lastFamilyKey {
			familyCell = familyDisplayName(entry)
		}
		lastFamilyKey = key

		status := "enabled"
		statusColor := ui.Green
		imageRef, available := displayImageRef(entry)

		if !entry.Enabled {
			status = "disabled"
			statusColor = ui.Yellow
			if !available {
				status = "unavailable"
			}
		}

		local, localColor := "", ui.Dim
		pulled := false
		if entry.Enabled && available {
			local, localColor = localStatus(ctx, cm, index[imageRef], imageRef)
			pulled = local != "not pulled"
		}

		arch := strings.Join(entry.Architecture, ", ")
		imageRef = ui.TrimImageRef(imageRef)
		size := ""
		if entry.Enabled {
			size = sizeCell(entry, pulled)
		}

		if all {
			t.AddRow(
				[]string{familyCell, entry.Name, arch, status, relativeTime(entry.BuiltAt), local, size, imageRef},
				[]func(string) string{ui.Dim, ui.Teal, ui.Dim, statusColor, ui.Dim, localColor, ui.Dim, ui.Dim},
			)
		} else {
			t.AddRow(
				[]string{familyCell, entry.Name, local, size},
				[]func(string) string{ui.Dim, ui.Teal, localColor, ui.Dim},
			)
		}
	}
	t.Render()
}

// registryListJSON prints props's entries as JSON, with a structured
// pulled/staleness/behind_count breakdown instead of registryList's
// single human-readable LOCAL string, so scripts can branch on state
// without parsing prose. built_at is also left as the raw RFC3339 value
// rather than relativeTime's phrasing, for the same reason.
func registryListJSON(
	ctx context.Context,
	cm containermanager.ContainerManager,
	props *registry.ImagesProperties,
	index map[string]*registry.ImageEntry,
	all bool,
) error {
	type registryEntryJSON struct {
		Name               string   `json:"name"`
		Family             string   `json:"family"`
		ImageVariant       string   `json:"image_variant"`
		IsReliableFallback bool     `json:"is_reliable_fallback"`
		Architecture       []string `json:"architecture"`
		Enabled            bool     `json:"enabled"`
		BuiltAt            string   `json:"built_at"`
		Pulled             bool     `json:"pulled"`
		Staleness          string   `json:"staleness,omitempty"`
		BehindCount        int      `json:"behind_count,omitempty"`
		Size               int64    `json:"size,omitempty"`
		Image              string   `json:"image"`
	}

	out := make([]registryEntryJSON, 0, len(props.Images))
	for _, entry := range sortedEntries(props.Images, all) {
		imageRef, available := displayImageRef(entry)
		if !available {
			imageRef = ""
		}

		row := registryEntryJSON{
			Name:               entry.Name,
			Family:             familyKey(entry),
			ImageVariant:       entry.ImageVariant,
			IsReliableFallback: entry.IsReliableFallback,
			Architecture:       entry.Architecture,
			Enabled:            entry.Enabled,
			BuiltAt:            entry.BuiltAt,
			Image:              ui.TrimImageRef(imageRef),
		}

		if entry.Enabled && available {
			info, pulled := cm.InspectImage(ctx, imageRef)
			row.Pulled = pulled
			if !pulled {
				row.Staleness = "not_pulled"
			} else {
				st := registry.StalenessFromInfo(index[imageRef], info)
				switch st.State {
				case registry.StalenessCurrent:
					row.Staleness = "current"
				case registry.StalenessBehind:
					row.Staleness = "behind"
					row.BehindCount = st.Diff
				case registry.StalenessAhead:
					row.Staleness = "ahead"
				case registry.StalenessNotOtterImage, registry.StalenessUnknown:
					row.Staleness = unknownValue
				default:
					row.Staleness = unknownValue
				}
			}

			// size follows the same rule as the table's SIZE column:
			// the compressed (download) size when not pulled, otherwise the
			// on-disk size. staleness above tells the consumer which one this is.
			if bytes, ok := sizeBytes(entry, row.Pulled); ok {
				row.Size = bytes
			}
		}

		out = append(out, row)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("failed to encode registry list output as JSON: %w", err)
	}
	return nil
}

// formatSizeGiB renders a byte count as a value in GiB (binary, 1024-based)
// with two decimal places.
func formatSizeGiB(bytes int64) string {
	return fmt.Sprintf("%.2f GiB", float64(bytes)/float64(gib))
}

// sizeBytes returns the base byte size for a registry entry, choosing the
// value based on pull state: the compressed (download) size when pulled is
// false, or the on-disk size once pulled. Only the host architecture's size
// (runtime.GOARCH) is reported, since that's the image otter would actually
// pull. Returns (0, false) when no size data exists for the host arch (e.g.
// a disabled entry with no official image).
func sizeBytes(entry registry.ImageEntry, pulled bool) (int64, bool) {
	size, ok := entry.Sizes[runtime.GOARCH]
	if !ok {
		return 0, false
	}
	if pulled {
		return size.DiskSize, true
	}
	return size.CompressedSize, true
}

// sizeCell returns the SIZE cell for a registry entry: the compressed
// (download) size when the image isn't pulled yet, or the on-disk size once
// it is. Returns "" when no size data exists (see sizeBytes).
func sizeCell(entry registry.ImageEntry, pulled bool) string {
	bytes, ok := sizeBytes(entry, pulled)
	if !ok {
		return ""
	}
	if pulled {
		return fmt.Sprintf("🖫 %s", formatSizeGiB(bytes))
	}
	return fmt.Sprintf("⤓ %s", formatSizeGiB(bytes))
}

// localStatus returns a human-readable LOCAL column value and its color for
// an enabled registry entry's official image ref.
func localStatus(
	ctx context.Context,
	cm containermanager.ContainerManager,
	entry *registry.ImageEntry,
	imageRef string,
) (string, func(string) string) {
	info, ok := cm.InspectImage(ctx, imageRef)
	if !ok {
		return "not pulled", ui.Dim
	}

	st := registry.StalenessFromInfo(entry, info)
	switch st.State {
	case registry.StalenessCurrent:
		return "up to date", ui.Green
	case registry.StalenessBehind:
		return fmt.Sprintf("%d behind", st.Diff), ui.Yellow
	case registry.StalenessAhead:
		return "ahead", ui.Yellow
	case registry.StalenessUnknown, registry.StalenessNotOtterImage:
		return unknownValue, ui.Dim
	default:
		return unknownValue, ui.Dim
	}
}

// resolvePullCandidates returns the set of image refs eligible for pulling,
// before any local-existence or staleness filtering is applied: either all
// enabled registry entries, or the explicitly named ones.
func resolvePullCandidates(props *registry.ImagesProperties, names []string, all bool) ([]string, error) {
	if all {
		var candidates []string
		for _, entry := range props.Images {
			if !entry.Enabled {
				continue
			}
			ref, err := registry.Resolve(props, entry.Name)
			if err != nil {
				continue
			}
			candidates = append(candidates, ref)
		}
		return candidates, nil
	}

	if len(names) == 0 {
		return nil, errors.New("specify at least one image name or use --all")
	}
	candidates := make([]string, 0, len(names))
	for _, name := range names {
		ref, err := registry.Resolve(props, name)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve image '%s': %w", name, reportUnknownImage(props, err))
		}
		candidates = append(candidates, ref)
	}
	return candidates, nil
}

// resolvePullTargets returns the list of image refs to pull. A ref is
// skipped only if it already exists locally and is not stale; --force
// bypasses this check entirely. This applies uniformly whether targets come
// from --all or from explicitly named images.
func resolvePullTargets(
	ctx context.Context,
	cm containermanager.ContainerManager,
	props *registry.ImagesProperties,
	index map[string]*registry.ImageEntry,
	names []string,
	all bool,
	force bool,
) ([]string, error) {
	candidates, err := resolvePullCandidates(props, names, all)
	if err != nil {
		return nil, err
	}

	refs := make([]string, 0, len(candidates))
	for _, ref := range candidates {
		if !force {
			info, ok := cm.InspectImage(ctx, ref)
			if ok {
				st := registry.StalenessFromInfo(index[ref], info)
				if st.State != registry.StalenessBehind && st.State != registry.StalenessUnknown {
					ui.DefaultLogger.Info("skipping, already up to date", "image", ref)
					continue
				}
			}
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// resolveRemoveTargets returns the list of image refs to remove.
func resolveRemoveTargets(
	ctx context.Context,
	cm containermanager.ContainerManager,
	props *registry.ImagesProperties,
	names []string,
	all bool,
) ([]string, error) {
	if all {
		var refs []string
		for _, entry := range props.Images {
			if !entry.Enabled {
				continue
			}
			ref, err := registry.Resolve(props, entry.Name)
			if err != nil {
				continue
			}
			if cm.ImageExists(ctx, ref) {
				refs = append(refs, ref)
			}
		}
		return refs, nil
	}

	if len(names) == 0 {
		return nil, errors.New("specify at least one image name or use --all")
	}

	refs := make([]string, 0, len(names))
	for _, name := range names {
		ref, err := registry.Resolve(props, name)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve image '%s': %w", name, reportUnknownImage(props, err))
		}
		refs = append(refs, ref)
	}
	return refs, nil
}
