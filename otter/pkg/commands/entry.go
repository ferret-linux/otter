//nolint:goconst // "auto" is a sentinel value used in multiple places independently
package commands

import (
	"bufio"
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

//go:embed assets/desktop_entry.toml.tmpl
var desktopEntryTmpl string

//go:embed assets/terminal-otter-icon.svg
var defaultIconData []byte

//go:embed assets/distros
var distroIconsFS embed.FS

//nolint:gochecknoglobals // package-level distro icon lookup table is effectively a constant
var distroIconMap = map[string]string{
	"ol":                  "oracle-box.svg",
	"amzn":                "amazonlinux-box.svg",
	"brew":                "brew-box.svg",
	"guix":                "guix-box.svg",
	"arch":                "arch-box.svg",
	"kali":                "kali-box.svg",
	"alma":                "alma-box.svg",
	"void":                "void-box.svg",
	"rhel":                "rhel-box.svg",
	"rocky":               "rocky-box.svg",
	"artix":               "artix-box.svg",
	"wolfi":               "wolfi-box.svg",
	"ubuntu":              "ubuntu-box.svg",
	"debian":              "debian-box.svg",
	"fedora":              "fedora-box.svg",
	"alpine":              "alpine-box.svg",
	"centos":              "centos-box.svg",
	"gentoo":              "gentoo-box.svg",
	"devuan":              "devuan-box.svg",
	"chimera":             "chimera-box.svg",
	"blackarch":           "blackarch-box.svg",
	"slackware":           "slackware-box.svg",
	"opensuse-leap":       "leap-box.svg",
	"opensuse-tumbleweed": "tumbleweed-box.svg",
	// cachyos: steamos images intentionally keep the upstream CachyOS
	// ID= value (see images/steam.Containerfile), so we map it here
	// rather than "steamos".
	"cachyos": "steamos-box.svg",
}

type EntryOptions struct {
	Delete              bool
	Root                bool
	JSON                bool
	DesktopEntryBaseDir string
	OtterPath           string
	All                 bool
	Icon                string   // ignored when All=true or multiple names
	ContainerNames      []string // ignored when All=true
	// List prints the launchers otter owns (of ContainerNames, if any)
	// instead of creating or deleting any.
	List bool
}

// EntryResult carries per-container rows from an apply-mode run.
type EntryResult struct {
	Results []ActionResult
}

// Envelope returns the finalized apply-mode envelope for this result.
func (r *EntryResult) Envelope(command string) ActionEnvelope {
	if r == nil {
		return NewActionEnvelope(command, false, nil, nil)
	}
	return NewActionEnvelope(command, false, r.Results, nil)
}

type EntryCommand struct {
	listCommand      *ListCommand
	containerManager containermanager.ContainerManager
}

func NewEntryCommand(listCommand *ListCommand, cm containermanager.ContainerManager) *EntryCommand {
	return &EntryCommand{
		listCommand:      listCommand,
		containerManager: cm,
	}
}

// Run applies the desktop entry operation and reports its result in JSON mode.
func (c *EntryCommand) Run(ctx context.Context, w io.Writer, opts *EntryOptions) error {
	if opts.List {
		baseDir := opts.DesktopEntryBaseDir
		if baseDir == "" {
			baseDir = userenv.LoadTargetUserEnvironment(ctx).DesktopEntryBaseDir
		}
		rows, err := listPins(baseDir, opts.ContainerNames)
		if err != nil {
			return err
		}
		return writePinList(w, rows, opts.JSON)
	}
	result, err := c.Execute(ctx, opts)
	if opts.JSON {
		return WriteActionEnvelopeResult(w, result.Envelope("entry"), err, ActionEnvelopeScope{}, "entry failed")
	}
	if err != nil {
		return fmt.Errorf("failed to generate entry: %w", err)
	}
	return nil
}

//nolint:gocognit,funlen,nestif // function orchestrates multi-step desktop entry generation with JSON log suppression
func (c *EntryCommand) Execute(
	ctx context.Context,
	opts *EntryOptions) (*EntryResult, error) {
	// Determine whether is a single or all entries generation
	// If all is set, fetch the list of all containers
	// If not, use the provided container name or the default one
	var containerNames []string
	var icon string
	switch {
	case opts.All:
		// Generate entries for all containers
		listResult, err := c.listCommand.Execute(ctx, ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to list containers: %w", err)
		}

		containerNames = make([]string, 0, len(listResult.Containers))
		for _, container := range listResult.Containers {
			containerNames = append(containerNames, container.Name)
		}
		// Set icon to auto for all entries
		icon = "auto"
	case len(opts.ContainerNames) > 0:
		if !opts.Delete {
			for _, name := range opts.ContainerNames {
				if _, err := c.containerManager.InspectContainer(ctx, name); err != nil {
					return nil, fmt.Errorf("container '%s' not found", name)
				}
			}
		}
		containerNames = opts.ContainerNames
		if len(opts.ContainerNames) == 1 {
			icon = opts.Icon
		} else {
			icon = "auto"
		}
	default:
		return nil, errors.New("please specify a container name or use --all")
	}

	for _, name := range containerNames {
		if !validContainerName(name) {
			return nil, fmt.Errorf("invalid container name %q", name)
		}
	}

	// Determine the desktop entry base dir
	desktopEntryBaseDir := opts.DesktopEntryBaseDir
	if desktopEntryBaseDir == "" {
		userEnv := userenv.LoadTargetUserEnvironment(ctx)
		desktopEntryBaseDir = userEnv.DesktopEntryBaseDir
	}

	results := make([]ActionResult, 0, len(containerNames))
	appendResult := func(name, status, statusCode, detail string) {
		results = append(results, ActionResult{
			Name:       name,
			Manager:    c.containerManager.Name(),
			Rootful:    opts.Root,
			Status:     status,
			StatusCode: statusCode,
			Detail:     SanitizeDetail(detail),
			Action:     "entry",
		})
	}

	if opts.Delete {
		for _, containerName := range containerNames {
			removed, err := c.deleteEntry(containerName, desktopEntryBaseDir, opts.Root)
			if err != nil {
				if !opts.JSON {
					return nil, fmt.Errorf("failed to delete desktop entry for container %s: %w", containerName, err)
				}
				appendResult(containerName, ActionFailed, StatusCodeManagerError, err.Error())
				continue
			}
			if !removed {
				if opts.JSON {
					appendResult(containerName, ActionUnchanged, "", "no desktop entry found")
				} else {
					ui.DefaultLogger.Info("no desktop entry found", containerValue, containerName)
				}
				continue
			}
			if opts.JSON {
				appendResult(containerName, ActionChanged, "", "desktop entry removed")
			} else {
				ui.DefaultLogger.Info("desktop entry removed", containerValue, containerName)
			}
		}

		return &EntryResult{Results: results}, nil
	}

	// Determine OtterPath
	otterPath := opts.OtterPath
	if otterPath == "" {
		p, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("cannot read otter path, %w", err)
		}
		otterPath = p
	}

	// Create the desktop entries for all the containers
	for _, containerName := range containerNames {
		if err := c.createEntry(ctx, containerName, icon, desktopEntryBaseDir, otterPath, opts.Root); err != nil {
			if !opts.JSON {
				return nil, fmt.Errorf("failed to create desktop entry for container %s: %w", containerName, err)
			}
			appendResult(containerName, ActionFailed, StatusCodeManagerError, err.Error())
			continue
		}
		if opts.JSON {
			appendResult(containerName, ActionChanged, "", "desktop entry created")
		} else {
			ui.DefaultLogger.Info("desktop entry created", containerValue, containerName)
		}
	}

	return &EntryResult{Results: results}, nil
}

func (c *EntryCommand) deleteEntry(containerName string, desktopEntryBaseDir string, root bool) (bool, error) {
	desktopEntryAppsDir := filepath.Join(desktopEntryBaseDir, "applications")
	removed := false
	entryFilePath, err := c.getEntryFilePath(desktopEntryAppsDir, c.managerName(), containerName, root)
	if err != nil {
		return false, err
	}
	if err := os.Remove(entryFilePath); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("failed to delete desktop entry for container %s: %w", containerName, err)
		}
	} else {
		removed = true
	}
	// Remove the pre-ownership filename as well. Old exports are unmanaged
	// from the export index's point of view, but their pinned entry is still
	// ours to clean up.
	legacyPath, err := c.getLegacyEntryFilePath(desktopEntryAppsDir, containerName, root)
	if err != nil {
		return false, err
	}
	if err := os.Remove(legacyPath); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("failed to delete legacy desktop entry for container %s: %w", containerName, err)
		}
	} else {
		removed = true
	}
	return removed, nil
}

func (c *EntryCommand) createEntry(
	ctx context.Context,
	containerName string,
	icon string,
	desktopEntryBaseDir string,
	otterPath string,
	root bool,
) error {
	desktopEntryAppsDir, desktopEntryIconsDir, err := c.ensureDesktopEntryDirExists(desktopEntryBaseDir)
	if err != nil {
		return fmt.Errorf("failed to ensure desktop entry directories exist: %w", err)
	}

	entryFilePath, err := c.getEntryFilePath(desktopEntryAppsDir, c.managerName(), containerName, root)
	if err != nil {
		return err
	}
	imageID, _ := c.containerManager.ContainerImageID(ctx, containerName)
	data := c.composeDesktopEntryData(
		containerName,
		c.getIconPath(ctx, containerName, icon, desktopEntryIconsDir),
		otterPath,
		root,
		imageID,
	)
	if err := c.writeDesktopEntryFile(entryFilePath, data); err != nil {
		return fmt.Errorf("failed to write desktop entry file for container %s: %w", containerName, err)
	}

	legacyPath, err := c.getLegacyEntryFilePath(desktopEntryAppsDir, containerName, root)
	if err != nil {
		return err
	}
	if err := os.Remove(legacyPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		ui.DefaultLogger.Warn("failed to remove legacy desktop entry", "path", legacyPath, "err", err)
	}

	return nil
}

func (c *EntryCommand) ensureDesktopEntryDirExists(desktopEntryBaseDir string) (string, string, error) {
	desktopEntryAppsDir := filepath.Join(desktopEntryBaseDir, "applications")
	if err := os.MkdirAll(desktopEntryAppsDir, 0750); err != nil {
		return "", "", fmt.Errorf("failed to create desktop entry applications directory: %w", err)
	}
	desktopEntryIconsDir := filepath.Join(desktopEntryBaseDir, "otter", "icons", "distros")
	if err := os.MkdirAll(desktopEntryIconsDir, 0750); err != nil {
		return "", "", fmt.Errorf("failed to create desktop entry icons directory: %w", err)
	}
	return desktopEntryAppsDir, desktopEntryIconsDir, nil
}

// composeDesktopEntry generates the desktop entry for a single container
func (c *EntryCommand) composeDesktopEntryData(
	containerName string,
	icon string,
	otterPath string,
	root bool,
	imageID string,
) map[string]string {
	extraFlags := ""
	if root {
		extraFlags += "--root"
	}
	marker := encodePinMarker(cleanupPinPayload{
		Container: containerName,
		Manager:   c.managerName(),
		Rootful:   root,
		ID:        imageID,
	})

	return map[string]string{
		"entry_name":        getEntryName(containerName, root),
		"container_name":    containerName,
		"container_manager": c.managerName(),
		"otter_path":        otterPath,
		"icon":              icon,
		"extra_flags":       extraFlags,
		"pin_marker":        marker,
	}
}

// getEntryName returns the formatted entry name for the desktop entry
// based on the container name, capitalizing the first letter.
func getEntryName(containerName string, root bool) string {
	if containerName == "" {
		return ""
	}
	first := strings.ToUpper(containerName[:1])
	var name string
	if len(containerName) > 1 {
		name = first + containerName[1:]
	} else {
		name = first
	}
	if root {
		return name + " (rootful)"
	}
	return name
}

func (c *EntryCommand) writeDesktopEntryFile(
	entryFilePath string,
	data map[string]string,
) error {
	t, err := template.New("desktopEntry").Parse(desktopEntryTmpl)
	if err != nil {
		return fmt.Errorf("failed to parse desktop entry template: %w", err)
	}
	var rendered strings.Builder
	if err := t.Execute(&rendered, data); err != nil {
		return fmt.Errorf("failed to execute desktop entry template: %w", err)
	}
	if err := writeFileAtomic(entryFilePath, []byte(rendered.String()), 0644); err != nil {
		return fmt.Errorf("failed to write desktop entry file: %w", err)
	}
	return nil
}

func (c *EntryCommand) getEntryFilePath(desktopEntryDir, manager, containerName string, root bool) (string, error) {
	if !validContainerName(containerName) {
		return "", fmt.Errorf("invalid container name %q", containerName)
	}
	filename := manager + "-" + containerName + ".desktop"
	if root {
		filename = exportRootfulPrefix + filename
	}
	path := filepath.Join(desktopEntryDir, filename)
	if !pathWithin(desktopEntryDir, path) {
		return "", fmt.Errorf("invalid desktop entry path for container %q", containerName)
	}
	return path, nil
}

// desktopEntryExists reports whether a container's pinned desktop entry is
// present under desktopEntryBaseDir/applications, by its owner-qualified
// name or by the pre-ownership legacy name.
func desktopEntryExists(desktopEntryBaseDir, manager, containerName string, root bool) bool {
	c := &EntryCommand{}
	appsDir := filepath.Join(desktopEntryBaseDir, "applications")
	for _, pathFor := range []func() (string, error){
		func() (string, error) { return c.getEntryFilePath(appsDir, manager, containerName, root) },
		func() (string, error) { return c.getLegacyEntryFilePath(appsDir, containerName, root) },
	} {
		path, err := pathFor()
		if err != nil {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func validContainerName(name string) bool {
	if name == "" || len(name) > 255 {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_', r == '.', r == '-':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func sanitizeTempPrefix(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	prefix := b.String()
	if len(prefix) > 32 {
		prefix = prefix[:32]
	}
	return prefix
}

func (c *EntryCommand) getLegacyEntryFilePath(desktopEntryDir, containerName string, root bool) (string, error) {
	if !validContainerName(containerName) {
		return "", fmt.Errorf("invalid container name %q", containerName)
	}
	filename := containerName + ".desktop"
	if root {
		filename = exportRootfulPrefix + filename
	}
	path := filepath.Join(desktopEntryDir, filename)
	if !pathWithin(desktopEntryDir, path) {
		return "", fmt.Errorf("invalid legacy desktop entry path for container %q", containerName)
	}
	return path, nil
}

func (c *EntryCommand) managerName() string {
	if name := c.containerManager.Name(); name != "" {
		return name
	}
	return unknownValue
}

// getIconPath returns the local icon path for the desktop entry.
// If icon is "auto", reads /etc/os-release from the container to detect the distro,
// writes the matching embedded SVG to iconsDir, and returns the path.
// Falls back to the generic otter icon silently on any failure.
func (c *EntryCommand) getIconPath(ctx context.Context, containerName string, icon string, iconsDir string) string {
	if icon != "auto" && icon != "" {
		return icon
	}

	distroID := c.readDistroID(ctx, containerName)
	iconFileName, ok := distroIconMap[distroID]

	var iconData []byte
	var destFileName string

	if ok {
		if data, err := distroIconsFS.ReadFile("assets/distros/" + iconFileName); err == nil {
			iconData = data
			destFileName = iconFileName
		}
	}

	if iconData == nil {
		iconData = defaultIconData
		destFileName = "terminal-otter-icon.svg"
	}

	destPath := filepath.Join(iconsDir, destFileName)
	if _, err := os.Stat(destPath); errors.Is(err, fs.ErrNotExist) {
		//nolint:gosec // 644 is standard for icon files
		if err := os.WriteFile(destPath, iconData, 0644); err != nil {
			ui.DefaultLogger.Warn("failed to write icon file", "err", err)
			return ""
		}
	}

	return destPath
}

// readDistroID copies /etc/os-release from the container and returns the ID= value.
// Returns empty string if detection fails.
func (c *EntryCommand) readDistroID(ctx context.Context, containerName string) string {
	prefix := "otter-os-release-" + sanitizeTempPrefix(containerName) + "-"
	tmp, err := os.CreateTemp("", prefix)
	if err != nil {
		return ""
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return ""
	}
	defer os.Remove(tmpPath)

	if err := c.containerManager.CopyFromContainer(ctx, containerName, "/etc/os-release", tmpPath); err != nil {
		return ""
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if id, ok := strings.CutPrefix(line, "ID="); ok {
			id = strings.Trim(id, "\"'")
			return strings.ToLower(strings.TrimSpace(id))
		}
	}

	if err := scanner.Err(); err != nil {
		ui.DefaultLogger.Warn("failed to read os-release", "err", err)
	}

	return ""
}
