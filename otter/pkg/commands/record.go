package commands

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

// CreateRecord is every option a container was created with, read back from
// its labels, the engine's values, the home anchor, the desktop entry and
// the marker files. Values are in create's own units, so a record can be
// passed back to create.
type CreateRecord struct {
	// Image is the registry image (the oci-image marker), never a commit or
	// restore scratch tag.
	Image    string `json:"image"`
	Hostname string `json:"hostname"`
	Platform string `json:"platform"`
	Shell    string `json:"shell"`
	GPU      string `json:"gpu"`
	// Home is the custom home the anchor points at; empty for a shared home.
	Home            string        `json:"home"`
	Volumes         []string      `json:"volumes"`
	AdditionalFlags []string      `json:"additional_flags"`
	ExtraPackages   []string      `json:"extra_packages"`
	PreInitHooks    string        `json:"pre_init_hooks"`
	PostInitHooks   string        `json:"post_init_hooks"`
	Memory          string        `json:"memory"`
	Swap            string        `json:"swap"`
	Cpuset          string        `json:"cpuset"`
	CPUThreads      int           `json:"cpu_threads"`
	PidsLimit       int           `json:"pids_limit"`
	Init            bool          `json:"init"`
	Rootful         bool          `json:"rootful"`
	UsernsNoLimit   bool          `json:"userns_nolimit"`
	Nopasswd        bool          `json:"nopasswd"`
	Entry           bool          `json:"entry"`
	Unshare         RecordUnshare `json:"unshare"`
	// HomeMapping is how the home is shared on rootless docker and nerdctl
	// (auto, acl, fuse, chown); empty where the engine maps users itself.
	HomeMapping string `json:"home_mapping"`
	// ClonedFrom is what the container was cloned from; null when it is not
	// a clone.
	ClonedFrom *containermanager.CloneOrigin `json:"cloned_from"`
}

// RecordUnshare is the record's set of unshare options.
type RecordUnshare struct {
	Devsys  bool `json:"devsys"`
	Groups  bool `json:"groups"`
	IPC     bool `json:"ipc"`
	Netns   bool `json:"netns"`
	Process bool `json:"process"`
	HostFS  bool `json:"host_fs"`
	Tmpfs   bool `json:"tmpfs"`
}

// ReadCreateRecord returns the options the container was created with. A
// missing marker file is an error, never a default.
func ReadCreateRecord(
	ctx context.Context,
	cm containermanager.ContainerManager,
	manager, name string,
	rootful bool,
	desktopBaseDir string,
) (*CreateRecord, error) {
	inspect, err := cm.InspectContainer(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", name, err)
	}
	record, _, err := readCreateRecord(ctx, cm, inspect, manager, name, rootful, desktopBaseDir)
	return record, err
}

// readCreateRecord builds the record from an inspect already run, and also
// returns the raw marker files (for the bootstrapped marker).
func readCreateRecord(
	ctx context.Context,
	cm containermanager.ContainerManager,
	inspect *containermanager.InspectResult,
	manager, name string,
	rootful bool,
	desktopBaseDir string,
) (*CreateRecord, map[string][]byte, error) {
	files, err := cm.ReadMarkers(ctx, name)
	if err != nil {
		return nil, nil, fmt.Errorf("read the create options of %s: %w", name, err)
	}
	markers, err := containermanager.ParseMarkers(files)
	if err != nil {
		return nil, nil, fmt.Errorf("read the create options of %s: %w", name, err)
	}
	var origin *containermanager.CloneOrigin
	if markers.ClonedFrom != (containermanager.CloneOrigin{}) {
		origin = &markers.ClonedFrom
	}
	return &CreateRecord{
		ClonedFrom:      origin,
		Image:           markers.OCIImage,
		Hostname:        inspect.ContainerHostname,
		Platform:        markers.Platform,
		Shell:           recordShell(inspect.ContainerShell),
		GPU:             inspect.GPU,
		Home:            inspect.ContainerCustomHomeSource,
		Volumes:         nonNil(markers.Volumes),
		AdditionalFlags: nonNil(markers.AdditionalFlags),
		ExtraPackages:   nonNil(markers.ExtraPackages),
		PreInitHooks:    markers.PreInitHooks,
		PostInitHooks:   markers.PostInitHooks,
		HomeMapping:     markers.HomeMapping,
		Memory:          recordMemory(inspect.Memory),
		Swap:            recordMemory(inspect.Swap),
		Cpuset:          inspect.Cpuset,
		CPUThreads:      inspect.CPUThreads,
		PidsLimit:       inspect.PidsLimit,
		Init:            inspect.Init,
		Rootful:         rootful,
		UsernsNoLimit:   inspect.UsernsNoLimit,
		Nopasswd:        inspect.Nopasswd,
		Entry:           desktopEntryExists(desktopBaseDir, manager, name, rootful),
		Unshare: RecordUnshare{
			Devsys:  inspect.UnshareDevsys,
			Groups:  inspect.UnshareGroups,
			IPC:     inspect.UnshareIPC,
			Netns:   inspect.UnshareNetNS,
			Process: inspect.UnshareProcess,
			HostFS:  inspect.UnshareHostFs,
			Tmpfs:   inspect.UnshareTmpfs,
		},
	}, files, nil
}

// recordShell turns the engine's shell path into create's --shell name.
func recordShell(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return filepath.Base(value)
}

// recordMemory turns inspect's "512mb"/"2gb" into create's "512m"/"2g".
func recordMemory(value string) string {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	if len(value) > 2 && (strings.HasSuffix(lower, "mb") || strings.HasSuffix(lower, "gb")) {
		return value[:len(value)-1]
	}
	return value
}

// nonNil makes an absent list an empty one, so the manifest says [] rather
// than null.
func nonNil(items []string) []string {
	if items == nil {
		return []string{}
	}
	return items
}

// homeMappingStatus is what otter-init did with the home at the last boot:
// the mode in use and, after a fallback, why.
type homeMappingStatus struct {
	InUse    string
	Fallback string
}

// readHomeMappingStatus reads the home mapping state from marker files.
func readHomeMappingStatus(files map[string][]byte) homeMappingStatus {
	return homeMappingStatus{
		InUse:    strings.TrimSpace(string(files[containermanager.MarkerHomeMapped])),
		Fallback: strings.TrimSpace(string(files[containermanager.MarkerHomeFallback])),
	}
}
