package containermanager

// LabelCreationToken lets failed operations identify their own container.
const LabelCreationToken = "otter.creation_token"

const (
	RunningStatus = "running"
	PausedStatus  = "paused"
)

const (
	containerFileExistsScript = `if [ -f "$1" ]; then printf '%s\n' OTTER_FILE_PRESENT; else printf '%s\n' OTTER_FILE_ABSENT; fi`
	filePresentSentinel       = "OTTER_FILE_PRESENT"
	fileAbsentSentinel        = "OTTER_FILE_ABSENT"

	customHomeMarkerName = ".otter-custom-home"
	// CustomHomeMarker names the box a custom home belongs to.
	CustomHomeMarker = customHomeMarkerName
)
