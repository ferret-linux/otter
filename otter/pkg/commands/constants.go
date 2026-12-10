package commands

import "time"

const (
	// Shared values used as metadata keys, settings sections, and export modes.
	containerValue   = "container"
	managerValue     = "manager"
	rootfulValue     = "rootful"
	sourceValue      = "source"
	imagesValue      = "images"
	settingsValue    = "settings"
	preferencesValue = "preferences"
	ephemeralValue   = "ephemeral"
	rootlessValue    = "rootless"

	// Shell values.
	flagShell = "shell"
	shellBash = "bash"
	shellZsh  = "zsh"
	shellFish = "fish"
	shellNu   = "nu"

	// Shared command values used by create, assemble, backup and restore.
	flagAlwaysPull = "always-pull"

	// otterExportCommand is otter-export's path inside a box; it is not
	// on the box's PATH (`otter export` reaches it there).
	otterExportCommand = "/usr/lib/otter/scripts/otter-export"
	gpuMesa            = "mesa"
	gpuNvidia          = "nvidia"
	gpuNvidiaToolkit   = "nvidia-toolkit"
	unknownValue       = "unknown"

	// Shared action and container-manager values.
	actionRemove   = "remove"
	actionCreate   = "create"
	actionReplace  = "replace"
	verbRemoved    = "removed"
	verbStopped    = "stopped"
	managerDocker  = "docker"
	managerHost    = "host"
	managerNerdctl = "nerdctl"
	managerPodman  = "podman"
)

// Action statuses are shared by every command that emits an action envelope.
const (
	ActionWouldChange = "would_change"
	ActionChanged     = "changed"
	ActionUnchanged   = "unchanged"
	ActionSkipped     = "skipped"
	ActionFailed      = "failed"

	// actionSettingsSet is the field-scoped action label whose rows omit
	// container-manager identity.
	actionSettingsSet = "settings set"
)

// Closed status codes shared by action and listing envelopes.
const (
	StatusCodeLocked             = "locked"
	StatusCodeLockStateUnknown   = "lock_state_unknown"
	StatusCodeRootfulUnverified  = "rootful_unverified"
	StatusCodeInvalidInput       = "invalid_input"
	StatusCodeNotFound           = "not_found"
	StatusCodeManagerError       = "manager_error"
	StatusCodeChecksumMismatch   = "checksum_mismatch"
	StatusCodeUnsupportedArchive = "unsupported_archive"
	StatusCodeHomeConflict       = "home_conflict"
	StatusCodeExportConflict     = "export_conflict"
	StatusCodeImageInUse         = "image_in_use"
	StatusCodeInvalidState       = "invalid_state"
	StatusCodeCleanupError       = "cleanup_error"
)

// Shared detail text for target queries whose result cannot be trusted.
const detailRootfulUnverified = "rootful query failed or escalator could not be resolved"

// Operation limits and identifiers.
const (
	assembleCleanupTimeout   = 30 * time.Second
	archiveCleanupTimeout    = 2 * time.Minute
	containerIDDisplayLength = 12
	lockActionName           = "lock"
	// upgradeScript runs otter-init --upgrade as root from the container
	// user's session: directly when already root, else through doas or sudo.
	// One branch runs, so a failed upgrade is never retried under another tool.
	// su-exec is not an option: it only drops privileges. doas and sudo reset
	// the environment, so container is passed on: on nerdctl it is how
	// otter-init knows it runs in a container.
	upgradeScript = "" +
		"if [ \"$(id -u)\" -eq 0 ]; then exec /usr/lib/otter/scripts/otter-init --upgrade; " +
		"elif command -v doas >/dev/null 2>&1; then " +
		"exec doas env \"container=${container:-}\" /usr/lib/otter/scripts/otter-init --upgrade; " +
		"else exec sudo -S env \"container=${container:-}\" /usr/lib/otter/scripts/otter-init --upgrade; fi"
)

// Backup and cleanup metadata.
const (
	backupActionName    = "backup"
	backupStoppedStatus = "exited"
	backupCreatedStatus = "created"

	backupHomeReasonNone   = "none"
	backupHomeReasonNoHome = "no-home"
	backupHomeReasonCustom = "custom-home"

	backupTagPrefix = "otter-backup-"

	cleanupPinMarkerKey   = "X-Otter-Pin"
	cleanupPinMarkerValue = "v1:"
)

// Export index metadata and row values.
const (
	exportIndexVersion  = 1
	exportBinaryMarker  = "# otter_binary"
	exportDesktopMarker = "X-Otter-Export=app"

	exportKindBinary = "binary"
	exportKindApp    = "app"

	exportSummaryName   = "exports"
	exportRootfulPrefix = "rootful-"
)

// Documentation viewer layout constants.
const (
	// glamourGutter accounts for glamour's left margin on top of the
	// viewport's own border/padding.
	glamourGutter = 2

	// treePaneFraction is the fixed left-pane fraction of terminal width.
	treePaneFraction = 0.25

	// minTreeWidth keeps the tree pane usable on narrow terminals.
	minTreeWidth = 12

	// docPaneFrameSize is the width/height a RoundedBorder adds per pane.
	docPaneFrameSize = 2
)

const (
	docFocusTree docFocusPane = iota
	docFocusContent
)

// Settings TUI field kinds and focus panes.
const (
	settingsKindToggle settingsFieldKind = iota
	settingsKindText
)

const (
	settingsFocusTree settingsFocusPane = iota
	settingsFocusDetail
)

// gib is bytes per gibibyte, used for SIZE cell formatting.
const gib = 1024 * 1024 * 1024

// supportedManagers is the canonical installed-manager preference order.
//
//nolint:gochecknoglobals // immutable lookup table
var supportedManagers = []string{managerPodman, managerNerdctl, managerDocker}
