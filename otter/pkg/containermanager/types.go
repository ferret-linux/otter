package containermanager

import (
	"errors"
	"strconv"
	"strings"
)

// ErrContainerNotFound reports that the runtime has no container with the
// requested name. It is distinct from runtime/daemon errors returned while
// inspecting a container.
var ErrContainerNotFound = errors.New("container not found")

type Container struct {
	ID     string
	Image  string
	Name   string
	Status string
	Labels map[string]string
}

// ImageInfo is the image-inspect data otter commands need. Labels is the
// image's label map (never mutated by callers); an empty ID means the engine
// did not report one.
type ImageInfo struct {
	ID     string
	Labels map[string]string
	// Platform is the image's os/architecture.
	Platform string
}

// ImageSummary is the read-only image data returned by ListImages. Labels are
// informational only: destructive commands always confirm provenance with a
// fresh InspectImage call before acting.
type ImageSummary struct {
	ID       string
	RepoTags []string
	Labels   map[string]string
}

type InspectResult struct {
	ContainerID     string
	ContainerStatus string
	// ContainerExitCode is the engine's last exit code for the container
	// (State.ExitCode); BrokenExitCode marks a broken container.
	ContainerExitCode int
	ContainerHome     string
	// ContainerCustomHomeSource is the custom home the anchor points at; empty
	// for a shared home or an anchor that is missing.
	ContainerCustomHomeSource string
	// HomeAnchor is the host link mounted as the container's home.
	HomeAnchor string
	// HomeTarget is the host directory the anchor points at: the custom home,
	// or the user's home for a shared one. Empty when the anchor is missing.
	HomeTarget     string
	ContainerPath  string
	ContainerImage string
	// ImageID is the ID of the image the container runs.
	ImageID string
	// ContainerPlatform is left to callers that need it: it costs an image
	// inspect, which only otter inspect shows.
	ContainerPlatform string
	ContainerCreated  string
	ContainerHostname string
	ContainerShell    string
	Memory            string
	CPUThreads        int
	// Swap is the swap on top of Memory, in Memory's "<n>mb" format; empty
	// when the engine sets no swap limit.
	Swap           string
	Cpuset         string
	PidsLimit      int
	UnshareGroups  bool
	UnshareIPC     bool
	UnshareNetNS   bool
	UnshareProcess bool
	UnshareDevsys  bool
	UnshareHostFs  bool
	UnshareTmpfs   bool
	Init           bool
	GPU            string
	Rootful        bool
	UsernsNoLimit  bool
	// Nopasswd is true when the container mounts NopasswdMountPath.
	Nopasswd bool
	// PrivateImage is the otter-owned image the container runs on, from
	// LabelPrivateImage; empty for a container on a shared image.
	PrivateImage string
	// CreationToken identifies the create attempt that made this container.
	CreationToken string
	// OwnerUID is the host UID of the user who created it, from
	// LabelOwnerUID.
	OwnerUID string
}

type CreateOptions struct {
	ContainerName  string
	ContainerImage string
	// PrivateImage is the otter-owned image ContainerImage names, when the
	// container runs on one; it is recorded in LabelPrivateImage.
	PrivateImage            string
	CreationToken           string
	ContainerUserCustomHome string
	// TargetUserHome is the home of the user on whose behalf otter is acting.
	// It is the base for the otter-managed custom-home marker, which must use
	// the same home that remove checks rather than the escalator's own HOME.
	TargetUserHome    string
	ContainerHostname string
	// ContainerHostnameExplicit is true when the user explicitly passed
	// --hostname, as opposed to ContainerHostname being a computed default.
	// This is the real signal for "is this hostname custom", instead of
	// guessing by comparing the resolved hostname string against the host's
	// current hostname (which breaks if a user's explicit --hostname
	// coincidentally matches the host's hostname at creation time).
	ContainerHostnameExplicit bool
	ContainerPlatform         string
	ContainerShell            string
	Nopasswd                  bool
	UnshareDevsys             bool
	UnshareGroups             bool
	UnshareIPC                bool
	UnshareNetNS              bool
	UnshareProcess            bool
	UnshareHostFs             bool
	UnshareTmpfs              bool
	AdditionalFlags           []string
	AdditionalVolumes         []string
	Init                      bool
	GPU                       string
	NoUsernsLimit             bool
	Memory                    string
	CPUThreads                int
	Swap                      string
	Cpuset                    string
	PidsLimit                 int
	ImageVariant              string
	ScriptsDir                string
	// ReceiptDir is the host folder the box writes its session receipts
	// into, mounted at ReceiptMountPath.
	ReceiptDir string
}

type EnterOptions struct {
	ContainerName string
	// InspectResult is the container inspection already performed by the
	// caller. Providers reuse it instead of inspecting the container again.
	InspectResult   *InspectResult
	AdditionalFlags []string
	CustomCommand   []string
	AddEnv          []string
	Background      bool
	NoTTY           bool
	NoWorkDir       bool
	CleanPath       bool
	EmptyEnv        bool
}

type JournalOptions struct {
	Follow     bool
	Since      string
	Until      string
	Timestamps bool
	Tail       int
}

type RmOptions struct {
	Force         bool
	RemoveHome    bool
	ContainerHome string
	// HomeCleanupImage, when set, is the image a throwaway container runs
	// from to delete the home's content as the engine's root first: on
	// rootless docker and nerdctl the home may hold files of sub-UIDs that
	// you can't delete yourself.
	HomeCleanupImage string
}

func (c Container) IsOtterContainer() bool {
	return c.Labels["otter.managed_container"] == "1"
}

// Key names the listed box on the engine manager lists from.
func (c Container) Key(manager string) BoxKey {
	return BoxKey{Manager: manager, Rootful: c.Labels["otter.rootful"] == "1", ID: c.ID}
}

// Key names the inspected box on the engine manager inspects with.
func (r *InspectResult) Key(manager string) BoxKey {
	return BoxKey{Manager: manager, Rootful: r.Rootful, ID: r.ContainerID}
}

// Container states otter reports. These ten are the only states that ever
// appear in otter's output; engine-specific wording never does.
const (
	StateCreated    = "created"
	StateStarting   = "starting"
	StateRunning    = "running"
	StateRestarting = "restarting"
	StateStopping   = "stopping"
	StatePaused     = "paused"
	StateStopped    = "stopped"
	StateRemoving   = "removing"
	// StateCopying: otter is copying files into or out of a stopped
	// container, which rootless nerdctl can only do while it runs.
	StateCopying = "copying"
	StateBroken  = "broken"
)

// BrokenExitCode is the exit status otter-init reserves for "first-time setup
// failed" (EX_SOFTWARE from sysexits.h). A stopped container that exited with
// it is broken. otter-init's other exit statuses are ordinary shell codes.
const BrokenExitCode = 70

// ParseEngineStatus maps an engine's status text — free-form `ps` wording
// ("Up 2 hours", "Up 5 minutes (Paused)", "Exited (0) 3 hours ago") or an
// inspect State.Status word ("running", "exited", "configured") — to the
// engine-visible states: created, running, restarting, stopping, paused,
// stopped or removing. starting, broken and otter's own operations need more
// than the engine's word; the state resolver in pkg/commands adds them.
// exitCode is the N of "Exited (N)", or -1 when the text carries none.
// Anything unrecognized, "dead" included, is stopped.
func ParseEngineStatus(status string) (string, int) {
	s := strings.ToLower(strings.TrimSpace(status))
	firstWord, rest, _ := strings.Cut(s, " ")
	switch {
	case s == PausedStatus || strings.Contains(s, "(paused)"):
		return StatePaused, -1
	case firstWord == "up" || firstWord == RunningStatus:
		return StateRunning, -1
	case firstWord == "exited":
		return StateStopped, parseExitCode(rest)
	case firstWord == "created" || firstWord == "configured" || firstWord == "initialized":
		return StateCreated, -1
	case firstWord == "stopping":
		return StateStopping, -1
	case firstWord == "restarting":
		return StateRestarting, -1
	case firstWord == "removing" || firstWord == "removal":
		return StateRemoving, -1
	default:
		return StateStopped, -1
	}
}

// parseExitCode reads the "(N)" that follows "Exited" in ps status text.
func parseExitCode(rest string) int {
	inner, ok := strings.CutPrefix(rest, "(")
	if !ok {
		return -1
	}
	digits, _, ok := strings.Cut(inner, ")")
	if !ok {
		return -1
	}
	code, err := strconv.Atoi(digits)
	if err != nil {
		return -1
	}
	return code
}

func (c Container) IsRunning() bool {
	s := strings.ToLower(c.Status)
	if strings.Contains(s, PausedStatus) {
		return false
	}
	return strings.Contains(s, "up") || strings.Contains(s, RunningStatus)
}

// RemoveHomeCopyOptions name a folder CopyHome wrote into, and the image
// it copied through (empty when it copied on the host). With Keep the
// folder itself stays and only what is in it goes.
type RemoveHomeCopyOptions struct {
	Path  string
	Image string
	Keep  bool
}

// UpdateOptions are the limits modify changes on an existing container.
// A zero field is left as it is. Swap is on top of Memory, as in
// CreateOptions, and needs Memory.
type UpdateOptions struct {
	Memory     string
	Swap       string
	Cpuset     string
	CPUThreads int
	PidsLimit  int
}

// CopyHomeOptions name the home to copy, the folder to copy it into, and the
// image of a throwaway container to copy through: set on rootless docker and
// nerdctl, where the home may hold files owned by sub-UIDs.
type CopyHomeOptions struct {
	From  string
	To    string
	Image string
}
