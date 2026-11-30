package commands

const (
	// Shared values used as metadata keys, settings sections, and export modes.
	containerValue   = "container"
	managerValue     = "manager"
	rootfulValue     = "rootful"
	sourceValue      = "source"
	imagesValue      = "images"
	settingsValue    = "settings"
	preferencesValue = "preferences"
	rootlessValue    = "rootless"
	autodetectValue  = "autodetect"

	// Shell values.
	shellBash = "bash"
	shellZsh  = "zsh"
	shellFish = "fish"
	shellNu   = "nu"

	// Shared command values used by create, assemble, backup and restore.
	otterExportCommand = "otter-export"
	gpuMesa            = "mesa"
	gpuNvidia          = "nvidia"
	gpuNvidiaToolkit   = "nvidia-toolkit"
	unknownValue       = "unknown"

	// Shared action and container-manager values.
	actionRemove   = "remove"
	actionCreate   = "create"
	actionReplace  = "replace"
	verbRemoved    = "removed"
	managerDocker  = "docker"
	managerHost    = "host"
	managerNerdctl = "nerdctl"
	managerPodman  = "podman"
)

// supportedManagers is the canonical installed-manager preference order.
//
//nolint:gochecknoglobals // immutable lookup table
var supportedManagers = []string{managerPodman, managerNerdctl, managerDocker}
