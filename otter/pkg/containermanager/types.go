package containermanager

import (
	"errors"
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
	ContainerID               string
	ContainerStatus           string
	ContainerHome             string
	ContainerCustomHomeSource string
	ContainerPath             string
	ContainerImage            string
	ContainerPlatform         string
	ContainerCreated          string
	ContainerHostname         string
	ContainerShell            string
	Memory                    string
	CPUThreads                int
	UnshareGroups             bool
	UnshareIPC                bool
	UnshareNetNS              bool
	UnshareProcess            bool
	UnshareDevsys             bool
	UnshareHostFs             bool
	UnshareTmpfs              bool
	Init                      bool
	GPU                       string
	Rootful                   bool
	UsernsNoLimit             bool
}

type CreateOptions struct {
	ContainerName           string
	ContainerImage          string
	ContainerClone          string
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
	ContainerUserHome         string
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
	AdditionalPackages        []string
	ContainerPreInitHook      string
	ContainerInitHook         string
	Init                      bool
	GPU                       string
	NoUsernsLimit             bool
	Memory                    string
	CPUThreads                int
	ImageVariant              string
	ScriptsDir                string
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
}

func (c Container) IsOtterContainer() bool {
	return c.Labels["otter.managed_container"] == "1"
}

// Normalized container states reported by Container.State.
const (
	StateRunning = "running"
	StatePaused  = "paused"
	StateStopped = "stopped"
	StateCreated = "created"
	StateOther   = "other"
)

// State maps the manager's free-form status text ("Up 2 hours",
// "Up 5 minutes (Paused)", "Exited (0) 3 hours ago", "Created", ...) to one
// of the State* keywords, so scripts don't have to parse engine-specific
// wording. Anything unrecognized (restarting, dead, removing) is StateOther.
func (c Container) State() string {
	s := strings.ToLower(strings.TrimSpace(c.Status))
	firstWord, _, _ := strings.Cut(s, " ")
	switch {
	case s == PausedStatus || strings.Contains(s, "(paused)"):
		return StatePaused
	case firstWord == "up" || firstWord == RunningStatus:
		return StateRunning
	case firstWord == "exited" || firstWord == "stopped":
		return StateStopped
	case firstWord == "created" || firstWord == "configured":
		return StateCreated
	default:
		return StateOther
	}
}

func (c Container) IsRunning() bool {
	s := strings.ToLower(c.Status)
	if strings.Contains(s, PausedStatus) {
		return false
	}
	return strings.Contains(s, "up") || strings.Contains(s, RunningStatus)
}
