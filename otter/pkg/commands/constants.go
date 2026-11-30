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
	unknownManager     = "unknown"
)
