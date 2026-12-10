package containermanager

import (
	"context"
	"os/exec"
	"syscall"
)

//nolint:revive // ContainerManagerType is intentionally named for clarity despite the stutter
type ContainerManagerType string

type ContainerManager interface {
	Name() string
	// CloneAsRoot returns a copy of the manager configured to run in root
	// mode. The original instance is not modified.
	CloneAsRoot() ContainerManager
	Enter(ctx context.Context, options EnterOptions) error
	ListContainers(ctx context.Context) ([]Container, error)
	// ListByID is ListContainers for the boxes with these full IDs; one
	// that is gone is missing from it.
	ListByID(ctx context.Context, ids []string) ([]Container, error)
	// Events follows the engine's box events until ctx ends or the engine
	// closes the stream, calling seen with the full ID of each box an event
	// is about.
	Events(ctx context.Context, seen func(id string)) error
	Create(ctx context.Context, opts CreateOptions) error
	Remove(ctx context.Context, containerName string, opts RmOptions) error
	Exists(ctx context.Context, containerName string) bool
	ImageExists(ctx context.Context, imageName string) bool
	// ImageLabel returns the value of the given label on a locally present
	// image. It returns ("", false) if the image doesn't exist locally, the
	// engine call fails, or the label isn't set — no error, matching the
	// ImageExists precedent.
	ImageLabel(ctx context.Context, imageName, key string) (string, bool)
	// ImageID returns the local image ID for the given image name/ref. It
	// returns ("", false) if the image doesn't exist locally or the engine
	// call fails — no error, matching the ImageExists/ImageLabel precedent.
	ImageID(ctx context.Context, imageName string) (string, bool)
	// InspectImage returns existence, ID and labels from one engine inspect.
	// ok is false if the image is missing locally or the inspect fails.
	InspectImage(ctx context.Context, imageName string) (ImageInfo, bool)
	// ListImages returns locally present images with their IDs, tags and labels.
	// A non-empty error means the engine query failed and callers must fail closed.
	ListImages(ctx context.Context) ([]ImageSummary, error)
	// ContainerImageID returns the image ID a container was actually created
	// from — its frozen binding, not the (possibly since-moved) tag it was
	// created with. Unlike resolving a tag through ImageID, this value does
	// not change if the tag is later re-pulled to a different build. Returns
	// ("", false) if the container doesn't exist or the engine call fails.
	ContainerImageID(ctx context.Context, containerName string) (string, bool)
	Start(ctx context.Context, containerName string) error
	Stop(ctx context.Context, containerNames []string, force bool) error
	InspectContainer(ctx context.Context, containerName string) (*InspectResult, error)
	// PullImage pulls imageName. When interactive is false, the pull runs
	// synchronously and (nil, err) is returned. When interactive is true, an
	// unstarted *exec.Cmd (with any root/sudo prefix already applied) is
	// returned for the caller to drive itself (e.g. via a pty).
	PullImage(ctx context.Context, imageName string, platform string, interactive bool) (*exec.Cmd, error)
	RemoveImage(ctx context.Context, imageName string, force bool) error
	// UntagImage removes one image reference and never removes a container
	// that uses the image. The image itself stays while it is still in use.
	UntagImage(ctx context.Context, imageRef string) error
	// TagImage points dst at the image src names, moving dst off any image
	// it named before.
	TagImage(ctx context.Context, src, dst string) error
	// Update changes a container's limits, running or stopped.
	Update(ctx context.Context, containerName string, opts UpdateOptions) error
	// CopyHome copies one home folder's contents into another, keeping
	// owners, modes and links, with the reach remove --rm-home has.
	CopyHome(ctx context.Context, opts CopyHomeOptions) error
	// RemoveHomeCopy deletes what CopyHome wrote, with the reach the copy
	// had: files the copy kept may belong to root or a sub-UID.
	RemoveHomeCopy(ctx context.Context, opts RemoveHomeCopyOptions) error
	Commit(ctx context.Context, containerID string, imageTag string) error
	// SaveImage writes imageName as an uncompressed engine tar stream to
	// archivePath. The stream is written to a pre-created file handle rather
	// than buffered in memory.
	SaveImage(ctx context.Context, imageName string, archivePath string) error
	// LoadImage reads an uncompressed engine tar stream from archivePath and
	// tags the loaded image with caller-generated targetTag. The image may
	// already be present locally.
	LoadImage(ctx context.Context, archivePath string, targetTag string) error
	// CopyFromContainer copies a file from the container filesystem to the host.
	CopyFromContainer(ctx context.Context, containerName string, srcPath string, destPath string) error
	// WriteToContainer copies a file from the host into the container filesystem.
	WriteToContainer(ctx context.Context, containerName string, srcPath string, destPath string) error
	// DeleteFromContainer removes a file or directory from inside the container filesystem.
	DeleteFromContainer(ctx context.Context, containerName string, filePath string) error
	// FileExistsInContainer reports whether a regular file exists at an
	// absolute path inside a container. It is a strictly read-only probe;
	// callers must fail closed on errors or ambiguous output.
	FileExistsInContainer(ctx context.Context, containerName string, path string) (bool, error)
	// ReadMarkers returns the marker files in containermanager.MarkerDir, by
	// name, from a running or stopped container.
	ReadMarkers(ctx context.Context, containerName string) (map[string][]byte, error)
	// SessionProbe reads, in a running box, the kernel's boot ID and which
	// of pids are alive, with their start ticks (see SessionProbeScript).
	SessionProbe(ctx context.Context, containerID string, pids []int) (string, map[int]uint64, error)
	// SignalSession sends a hangup or termination signal to a session's
	// helper, the process pid started at ticks, as user, and waits for it
	// to end.
	SignalSession(ctx context.Context, containerID, user string, pid int, ticks uint64, sig syscall.Signal) error
	// WriteMarkers writes marker files into containermanager.MarkerDir of a
	// running or stopped container.
	WriteMarkers(ctx context.Context, containerName string, files map[string][]byte) error
	// NeedsHomeMapping reports whether the engine runs the container user
	// as a host sub-UID rather than as you (rootless docker and nerdctl,
	// which have no keep-id), so a home needs otter's home mapping.
	NeedsHomeMapping(ctx context.Context) (bool, error)
	// CheckHomeLayer reports a home mapping layer (FUSE) that has stopped
	// in a running container. Any other outcome, a failed check included,
	// is nil: enter goes on, and doctor reports the details.
	CheckHomeLayer(ctx context.Context, containerName string) error
	// IsSetupDone returns true if the container has completed its initial setup.
	IsSetupDone(ctx context.Context, containerName string) bool

	// WaitForSetup follows a running container until its first-time setup
	// finishes, showing the same progress and idle limit as Start.
	WaitForSetup(ctx context.Context, containerName string) error
	// Journal streams the logs of a container to stdout.
	Journal(ctx context.Context, containerName string, opts JournalOptions) error
	// Pause freezes a running container without stopping it.
	Pause(ctx context.Context, containerName string) error
	// Unpause resumes a paused container.
	Unpause(ctx context.Context, containerName string) error
}
