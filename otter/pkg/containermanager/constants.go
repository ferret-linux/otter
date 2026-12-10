package containermanager

// LabelCreationToken lets failed operations identify their own container,
// and binds a box to its host record.
const LabelCreationToken = "otter.creation_token"

// LabelOwnerUID is the host UID of the user who created the box, which a
// rootful engine shared by several users needs to tell their boxes apart.
const LabelOwnerUID = "otter.owner_uid"

const (
	RunningStatus = "running"
	PausedStatus  = "paused"
	// CreatedStatus is a box that has never started; nerdctl reports it as
	// no status at all.
	CreatedStatus = "created"
)

const (
	containerFileExistsScript = `if [ -f "$1" ]; then printf '%s\n' OTTER_FILE_PRESENT; else printf '%s\n' OTTER_FILE_ABSENT; fi`
	filePresentSentinel       = "OTTER_FILE_PRESENT"
	fileAbsentSentinel        = "OTTER_FILE_ABSENT"

	customHomeMarkerName = ".otter-custom-home"
	// CustomHomeMarker names the box a custom home belongs to.
	CustomHomeMarker = customHomeMarkerName
)
