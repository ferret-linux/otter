package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type InspectOptions struct {
	ContainerName string
	Manager       string
	JSON          bool
	// DesktopEntryBaseDir is the XDG data dir holding applications/; empty
	// resolves it from the target user's environment.
	DesktopEntryBaseDir string
}

type InspectCommand struct {
	containerManager containermanager.ContainerManager
}

func NewInspectCommand(cm containermanager.ContainerManager) *InspectCommand {
	return &InspectCommand{
		containerManager: cm,
	}
}

func boolToEnabledStr(b bool) string {
	if b {
		return "enabled"
	}
	return "disabled"
}

func boolToSharedStr(b bool) string {
	if b {
		return "unshared"
	}
	return "shared"
}

// inspectHomeValue returns the host directory a container's home is: where
// its anchor points (a custom home, or the user's home when shared).
func inspectHomeValue(result *containermanager.InspectResult) string {
	return cmp.Or(result.HomeTarget, result.ContainerHome)
}

func printInspectJSON(
	result *containermanager.InspectResult,
	record *CreateRecord,
	mapping homeMappingStatus,
	state string,
	locked bool,
	eph *EphemeralInfo,
	opts InspectOptions,
) error {
	out := struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Created        string `json:"created"`
		State          string `json:"state"`
		Image          string `json:"image"`
		Platform       string `json:"platform"`
		Hostname       string `json:"hostname"`
		Shell          string `json:"shell"`
		Home           string `json:"home"`
		CustomHome     bool   `json:"custom_home"`
		Locked         bool   `json:"locked"`
		Entry          bool   `json:"entry"`
		Rootful        bool   `json:"rootful"`
		Manager        string `json:"manager"`
		Memory         string `json:"memory"`
		CPUThreads     int    `json:"cpu_threads"`
		Init           bool   `json:"init"`
		GPU            string `json:"gpu"`
		UnshareIPC     bool   `json:"unshare_ipc"`
		UnshareNetNS   bool   `json:"unshare_netns"`
		UnshareProcess bool   `json:"unshare_process"`
		UnshareDevsys  bool   `json:"unshare_devsys"`
		UnshareGroups  bool   `json:"unshare_groups"`
		UnshareHostFs  bool   `json:"unshare_host_fs"`
		UnshareTmpfs   bool   `json:"unshare_tmpfs"`
		UsernsNoLimit  bool   `json:"userns_nolimit"`
		// HomeMappingInUse is the home mapping mode of the last boot, and
		// HomeMappingFallback why it isn't the one chosen.
		HomeMappingInUse    string `json:"home_mapping_in_use"`
		HomeMappingFallback string `json:"home_mapping_fallback"`
		// Ephemeral is the box's marker, null for a normal box.
		Ephemeral *EphemeralInfo `json:"ephemeral"`
		// Options is every option the container was created with.
		Options *CreateRecord `json:"options"`
	}{
		ID:                  result.ContainerID,
		Name:                opts.ContainerName,
		Created:             result.ContainerCreated,
		State:               state,
		Image:               result.ContainerImage,
		Platform:            result.ContainerPlatform,
		Hostname:            result.ContainerHostname,
		Shell:               result.ContainerShell,
		Home:                inspectHomeValue(result),
		CustomHome:          result.ContainerCustomHomeSource != "",
		Locked:              locked,
		Entry:               record.Entry,
		Rootful:             result.Rootful,
		Manager:             opts.Manager,
		Memory:              result.Memory,
		CPUThreads:          result.CPUThreads,
		Init:                result.Init,
		GPU:                 result.GPU,
		UnshareIPC:          result.UnshareIPC,
		UnshareNetNS:        result.UnshareNetNS,
		UnshareProcess:      result.UnshareProcess,
		UnshareDevsys:       result.UnshareDevsys,
		UnshareGroups:       result.UnshareGroups,
		UnshareHostFs:       result.UnshareHostFs,
		UnshareTmpfs:        result.UnshareTmpfs,
		UsernsNoLimit:       result.UsernsNoLimit,
		HomeMappingInUse:    mapping.InUse,
		HomeMappingFallback: mapping.Fallback,
		Ephemeral:           eph,
		Options:             record,
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("failed to encode inspect output as JSON: %w", err)
	}
	return nil
}

// inspectCreatedDisplay trims an RFC 3339 creation timestamp to
// "YYYY-MM-DD HH:MM:SS" for the table.
func inspectCreatedDisplay(created string) string {
	if len(created) > 19 {
		return created[:10] + " " + created[11:19]
	}
	return created
}

// inspectDesktopBaseDir is where inspect looks for the pinned desktop entry.
func inspectDesktopBaseDir(ctx context.Context, opts InspectOptions) string {
	if opts.DesktopEntryBaseDir != "" {
		return opts.DesktopEntryBaseDir
	}
	return userenv.LoadTargetUserEnvironment(ctx).DesktopEntryBaseDir
}

// inspectList shows a list option, or "none".
func inspectList(items []string, sep string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, sep)
}

// inspectHook shows a hook on one line, or "none".
func inspectHook(hook string) string {
	hook = strings.TrimSpace(hook)
	if hook == "" {
		return "none"
	}
	return strings.Join(strings.Split(hook, "\n"), "; ")
}

func (c *InspectCommand) Execute(ctx context.Context, opts InspectOptions) error {
	if opts.ContainerName == "" {
		return errors.New("please specify a container name")
	}

	if strings.Contains(opts.ContainerName, ",") {
		return errors.New("inspect only accepts a single container name")
	}

	// The sweep before this command has just read the box; inspect changes
	// nothing, so it shows that read.
	result, err := sweptInspect(ctx, c.containerManager, opts.ContainerName)
	if errors.Is(err, containermanager.ErrContainerNotFound) {
		return fmt.Errorf("container '%s' not found", opts.ContainerName)
	}
	if err != nil {
		return fmt.Errorf("failed to inspect container: %w", err)
	}
	if image, ok := c.containerManager.InspectImage(ctx, result.ImageID); ok {
		result.ContainerPlatform = image.Platform
	}
	_, markerFiles := sweptRead(ctx, opts.ContainerName)
	if markerFiles == nil {
		markerFiles, err = c.containerManager.ReadMarkers(ctx, opts.ContainerName)
		if err != nil {
			return fmt.Errorf("could not read the markers of %q: %w", opts.ContainerName, err)
		}
	}
	boxRecord, err := sweptBoxRecord(ctx, c.containerManager, result, opts.ContainerName)
	if err != nil {
		return err
	}
	locked := boxRecord.Locked

	record, err := createRecord(result, markerFiles,
		opts.Manager, opts.ContainerName, result.Rootful, inspectDesktopBaseDir(ctx, opts))
	if err != nil {
		return err
	}
	state := resolveInspectState(ctx, c.containerManager, opts.ContainerName, result)
	mapping := readHomeMappingStatus(markerFiles)

	if opts.JSON {
		return printInspectJSON(result, record, mapping, state, locked, inspectEphemeral(boxRecord.Ephemeral, locked), opts)
	}

	rows := inspectRows(result, record, mapping, opts, state, locked)
	facts := inspectEphemeralFacts(ctx, c.containerManager, opts.ContainerName, boxRecord.Ephemeral, state, locked)
	rows = append(rows, inspectEphemeralRows(boxRecord.Ephemeral, facts)...)

	t := ui.NewTable(os.Stdout, "SECTION", "KEY", "VALUE")
	lastSection := ""
	for i, r := range rows {
		section := r.section
		if section == lastSection {
			section = ""
		} else {
			if i > 0 {
				t.AddSeparator()
			}
			lastSection = section
		}
		t.AddRow(
			[]string{section, r.key, r.value},
			[]func(string) string{ui.Yellow, ui.Teal, ui.Dim},
		)
	}
	t.Render()

	return nil
}

type inspectRow struct {
	section string
	key     string
	value   string
}

// inspectRows lays out inspect's table.
func inspectRows(
	result *containermanager.InspectResult,
	record *CreateRecord,
	mapping homeMappingStatus,
	opts InspectOptions,
	state string,
	locked bool,
) []inspectRow {
	created := inspectCreatedDisplay(result.ContainerCreated)

	memory := result.Memory
	if memory == "" {
		memory = "unlimited"
	}

	cpuThreads := "unlimited"
	if result.CPUThreads > 0 {
		cpuThreads = fmt.Sprintf("%d threads", result.CPUThreads)
	}

	id := result.ContainerID
	if len(id) > containerIDDisplayLength {
		id = id[:containerIDDisplayLength]
	}

	//nolint:goconst // A new constant is useless here
	rows := []inspectRow{
		{"General", "Name", opts.ContainerName},
		{"General", "ID", id},
		{"General", "Created", created},
		{"General", "State", state},
		{"General", "Image", ui.TrimImageRef(result.ContainerImage)},
		{"General", "Platform", result.ContainerPlatform},
		{"General", "Hostname", result.ContainerHostname},
		{"General", "Shell", result.ContainerShell},
		{"General", "Home", inspectHomeValue(result)},
		{"General", "Custom Home", boolToEnabledStr(result.ContainerCustomHomeSource != "")},
		{"General", "Locked", strconv.FormatBool(locked)},
		{"General", "Rootful", strconv.FormatBool(result.Rootful)},
		{"General", "Manager", opts.Manager},
		{"Resources", "Memory", memory},
		{"Resources", "CPU", cpuThreads},
		{"Resources", "Swap", cmp.Or(result.Swap, "default")},
		{"Resources", "CPU Set", cmp.Or(result.Cpuset, "all")},
		{"Resources", "PIDs Limit", inspectPidsLimit(result.PidsLimit)},
		{"Features", "Init", boolToEnabledStr(result.Init)},
		{"Features", "GPU", result.GPU},
		{"Features", "Desktop Entry", boolToEnabledStr(record.Entry)},
		{"Isolation", "IPC", boolToSharedStr(result.UnshareIPC)},
		{"Isolation", "Network", boolToSharedStr(result.UnshareNetNS)},
		{"Isolation", "Process", boolToSharedStr(result.UnshareProcess)},
		{"Isolation", "Devices", boolToSharedStr(result.UnshareDevsys)},
		{"Isolation", "Groups", boolToSharedStr(result.UnshareGroups)},
		{"Isolation", "Host Root Bridge", boolToEnabledStr(!result.UnshareHostFs)},
		{"Isolation", "Tmpfs", boolToSharedStr(result.UnshareTmpfs)},
		{"Isolation", "Userns No Limit", boolToEnabledStr(result.UsernsNoLimit)},
		{"Created with", "OCI Image", ui.TrimImageRef(record.Image)},
		{"Created with", "Volumes", inspectList(record.Volumes, ", ")},
		{"Created with", "Additional Flags", inspectList(record.AdditionalFlags, " ")},
		{"Created with", "Extra Packages", inspectList(record.ExtraPackages, " ")},
		{"Created with", "Pre-init Hooks", inspectHook(record.PreInitHooks)},
		{"Created with", "Post-init Hooks", inspectHook(record.PostInitHooks)},
		{"Created with", "No Password", boolToEnabledStr(record.Nopasswd)},
	}
	if origin := record.ClonedFrom; origin != nil {
		rows = append(rows, inspectRow{"Created with", "Cloned from", origin.Source + " (" + origin.From + ")"})
	}
	if record.HomeMapping != "" {
		inUse := cmp.Or(mapping.InUse, "not started yet")
		if mapping.Fallback != "" {
			inUse += " (" + mapping.Fallback + ")"
		}
		rows = append(rows,
			inspectRow{"Created with", "Home Mapping", record.HomeMapping},
			inspectRow{"Created with", "Home Mapping In Use", inUse},
		)
	}
	return rows
}

func inspectPidsLimit(limit int) string {
	if limit <= 0 {
		return "default"
	}
	return strconv.Itoa(limit)
}
