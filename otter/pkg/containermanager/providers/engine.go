//nolint:goconst // engine CLI arguments are spelled out where they are passed, like in each provider
package providers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ferret-linux/otter/internal/insidecontainer"
	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/registry"
	"github.com/ferret-linux/otter/pkg/ttyutil"
	"github.com/ferret-linux/otter/pkg/ui"
)

// engine holds what every provider needs to run its CLI and implements the
// ContainerManager methods whose behavior is the same for podman, docker and
// nerdctl. Providers embed it and keep only their engine-specific logic.
type engine struct {
	binary      string
	root        bool
	sudoCommand string
	// asRoot is true in a process that is already root, which runs even a
	// rootful engine itself.
	asRoot bool
	// homeLayerTimeout bounds CheckHomeLayer; zero means
	// defaultHomeLayerTimeout.
	homeLayerTimeout time.Duration
}

// newEngine is an engine running binary, rootful through sudoCommand
// unless the process is already root.
func newEngine(binary string, root bool, sudoCommand string) engine {
	return engine{binary: binary, root: root, sudoCommand: sudoCommand, asRoot: os.Geteuid() == 0}
}

// escalates reports whether the engine runs through the escalator: a
// rootful engine in a process that is not root.
func (e *engine) escalates() bool { return e.root && !e.asRoot }

// defaultHomeLayerTimeout is how long CheckHomeLayer waits for the home
// layer to answer before it calls the layer stuck.
const defaultHomeLayerTimeout = 10 * time.Second

// provider is the per-engine surface the shared lifecycle helpers below use.
type provider interface {
	run(ctx context.Context, args []string, opts runOptions) (string, error)
	InspectContainer(ctx context.Context, containerName string) (*containermanager.InspectResult, error)
	Unpause(ctx context.Context, containerName string) error
	Name() string
	containerStatus(ctx context.Context, containerName string) (string, error)
	execDetachKeys() bool
}

func (e *engine) run(ctx context.Context, args []string, opts runOptions) (string, error) {
	command := e.binary
	if e.escalates() {
		args = append([]string{command}, args...)
		command = e.sudoCommand
	}

	cmd := exec.CommandContext(ctx, command, args...)

	if opts.Interactive {
		cmd.Stdout = os.Stdout
		cmd.Stdin = os.Stdin
		cmd.Stderr = os.Stderr

		err := cmd.Run()
		if err != nil {
			return "", fmt.Errorf("error running the interactive command: %w", err)
		}
		return "", nil
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdin = opts.Stdin
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		captured := strings.TrimSpace(stderr.String())
		if captured != "" {
			return "", fmt.Errorf("command execution failed: %s", captured)
		}
		return "", fmt.Errorf("command execution failed: %w", err)
	}
	return stdout.String(), nil
}

// Commit copies a box's filesystem to an image. otter commits only boxes
// that aren't running, which need no pause, and nerdctl can't pause, so
// can't commit, a box that never started.
func (e *engine) Commit(ctx context.Context, containerID string, tag string) error {
	_, err := e.run(ctx, []string{"container", "commit", "--pause=false", containerID, tag}, runOptions{})
	return err
}

func (e *engine) CopyFromContainer(ctx context.Context, containerName string, srcPath string, destPath string) error {
	_, err := e.run(ctx, []string{"cp", "--", containerName + ":" + srcPath, destPath}, runOptions{})
	return err
}

func (e *engine) DeleteFromContainer(ctx context.Context, containerName string, filePath string) error {
	_, err := e.run(ctx, []string{"exec", containerName, "rm", "-rf", "--", filePath}, runOptions{})
	return err
}

func (e *engine) FileExistsInContainer(ctx context.Context, containerName string, path string) (bool, error) {
	exists, err := containermanager.ProbeFileExistsInContainer(ctx, e.binary, e.escalates(), e.sudoCommand, containerName, path)
	if err != nil {
		return false, fmt.Errorf("docker file probe: %w", err)
	}
	return exists, nil
}

func (e *engine) SessionProbe(ctx context.Context, containerID string, pids []int) (string, map[int]uint64, error) {
	args := []string{"exec", "--user", "root", containerID, "sh", "-c", containermanager.SessionProbeScript, "otter-probe"}
	for _, pid := range pids {
		args = append(args, strconv.Itoa(pid))
	}
	out, err := e.run(ctx, args, runOptions{})
	if err != nil {
		return "", nil, fmt.Errorf("probe the sessions in the box: %w", err)
	}
	bootID, alive, err := containermanager.ParseSessionProbe(out)
	if err != nil {
		return "", nil, fmt.Errorf("probe the sessions in the box: %w", err)
	}
	return bootID, alive, nil
}

// signalSessionScript sends a session's helper a signal, if the process
// with that PID is still the one that started at those ticks, and waits
// for it to end. The helper stops its command; one that ignores
// termination is killed.
const signalSessionScript = `pid=$1 ticks=$2 sig=$3
alive() {
	stat=$(cat "/proc/$pid/stat" 2>/dev/null) || return 1
	stat=${stat##*) }
	set -- $stat
	[ "${20}" = "$ticks" ]
}
alive || exit 0
kill -"$sig" "$pid" 2>/dev/null || exit 0
tries=0
while [ "$tries" -lt 30 ] && alive; do
	if [ "$sig" = TERM ] && [ "$tries" -eq 20 ]; then
		kill -KILL "$pid" 2>/dev/null || :
	fi
	sleep 0.1 || break
	tries=$((tries+1))
done`

func sessionSignalName(sig syscall.Signal) (string, error) {
	if sig == syscall.SIGHUP {
		return "HUP", nil
	}
	if sig == syscall.SIGTERM {
		return "TERM", nil
	}
	return "", fmt.Errorf("unsupported session signal %v", sig)
}

func (e *engine) SignalSession(
	ctx context.Context, containerID, user string, pid int, ticks uint64, sig syscall.Signal,
) error {
	sigName, err := sessionSignalName(sig)
	if err != nil {
		return err
	}
	_, err = e.run(ctx, []string{
		"exec", "--user", user, containerID, "sh", "-c", signalSessionScript, "otter-signal",
		strconv.Itoa(pid), strconv.FormatUint(ticks, 10), sigName,
	}, runOptions{})
	return err
}

func (e *engine) IsSetupDone(ctx context.Context, containerName string) bool {
	// A borked container must never be reported as ready, even if a stale
	// ready marker survived a failed marker removal during init.
	_, err := e.run(ctx, []string{"exec", containerName, "sh", "-c",
		"test -f /usr/lib/otter/container.ready && [ ! -f /usr/lib/otter/container.borked ]"}, runOptions{})
	return err == nil
}

func (e *engine) ListImages(ctx context.Context) ([]containermanager.ImageSummary, error) {
	out, err := e.run(ctx, []string{"image", "ls", "--no-trunc", formatFlag, jsonFormat}, runOptions{})
	if err != nil {
		return nil, err
	}
	return parseImageList(out)
}

func (e *engine) Pause(ctx context.Context, containerName string) error {
	_, err := e.run(ctx, []string{"pause", containerName}, runOptions{})
	if err != nil {
		return fmt.Errorf("error pausing container '%s': %w", containerName, err)
	}
	return nil
}

func (e *engine) Unpause(ctx context.Context, containerName string) error {
	_, err := e.run(ctx, []string{"unpause", containerName}, runOptions{})
	if err != nil {
		return fmt.Errorf("error unpausing container '%s': %w", containerName, err)
	}
	return nil
}

func (e *engine) PullImage(ctx context.Context, imageName string, platform string, interactive bool) (*exec.Cmd, error) {
	var args []string
	if platform != "" {
		args = []string{"pull", "--platform", platform, imageName}
	} else {
		args = []string{"pull", imageName}
	}

	if !interactive {
		_, err := e.run(ctx, args, runOptions{})
		return nil, err
	}

	command := e.binary
	if e.escalates() {
		args = append([]string{command}, args...)
		command = e.sudoCommand
	}
	return exec.CommandContext(ctx, command, args...), nil
}

func (e *engine) Remove(
	ctx context.Context,
	containerName string,
	options containermanager.RmOptions,
) error {
	args := []string{"rm"}
	if options.Force {
		args = append(args, "--force")
	}

	args = append(args, []string{"--volumes", containerName}...)

	_, err := e.run(ctx, args, runOptions{})
	if err != nil {
		return fmt.Errorf("error removing the container: %w", err)
	}

	if options.RemoveHome {
		var cleanupErr error
		if options.HomeCleanupImage != "" {
			// find -delete never follows a link, and -xdev never leaves the home.
			_, cleanupErr = e.run(ctx, []string{
				"run", "--rm", "--net", "none", "--user", "0:0", "--entrypoint", "/bin/sh",
				"-v", options.ContainerHome + ":/otter-home", options.HomeCleanupImage,
				"-c", "find /otter-home -xdev -mindepth 1 -delete",
			}, runOptions{})
			if cleanupErr != nil {
				cleanupErr = fmt.Errorf("error emptying home directory %s through the engine: %w", options.ContainerHome, cleanupErr)
			}
		}
		err = os.RemoveAll(options.ContainerHome)
		if err != nil {
			return errors.Join(cleanupErr, fmt.Errorf("error removing home directory %s: %w", options.ContainerHome, err))
		}
	}

	return nil
}

// copyHomeScript copies "$1/." into "$2/": archive mode keeps owners, modes
// and links (never followed), it stays on one filesystem where cp can, and
// shares blocks through reflinks where the filesystem has them. The
// source's owner marker is not the copy's: the box the copy is made for
// marks it its own.
const copyHomeScript = `set -e
flags=-a
help=$(cp --help 2>&1 || :)
case $help in *one-file-system*) flags="$flags -x" ;; esac
case $help in *reflink*) flags="$flags --reflink=auto" ;; esac
cp $flags "$1/." "$2/"
rm -f "$2/` + containermanager.CustomHomeMarker + `"`

// CopyHome copies through a throwaway container of opts.Image as its root,
// else on the host as you (rootful: through the escalation program).
func (e *engine) CopyHome(ctx context.Context, opts containermanager.CopyHomeOptions) error {
	if opts.Image != "" {
		from, to, done, err := mountSources(opts.From, opts.To)
		if err != nil {
			return err
		}
		defer done()
		_, err = e.run(ctx, []string{
			"run", "--rm", "--net", "none", "--user", "0:0", "--entrypoint", "/bin/sh",
			"-v", from + ":/from:ro", "-v", to + ":/to", opts.Image,
			"-c", copyHomeScript, "sh", "/from", "/to",
		}, runOptions{})
		if err != nil {
			return fmt.Errorf("copy home %s through the engine: %w", opts.From, err)
		}
		return nil
	}
	args := []string{"sh", "-c", copyHomeScript, "sh", opts.From, opts.To}
	if e.escalates() {
		args = append([]string{e.sudoCommand}, args...)
	}
	//nolint:gosec // the script is a constant; the paths are its arguments
	if out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("copy home %s: %w: %s", opts.From, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// mountSources gives each path a name -v can take: one with a colon, which
// -v would split, is given through a link of a safe name, as homes are
// through their anchors. An empty path stays empty. done removes the links.
func mountSources(first, second string) (string, string, func(), error) {
	dir := ""
	done := func() {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}
	paths := []*string{&first, &second}
	for i, path := range paths {
		if !strings.Contains(*path, ":") {
			continue
		}
		if dir == "" {
			var err error
			if dir, err = os.MkdirTemp("", "otter-mount-"); err != nil {
				return "", "", func() {}, fmt.Errorf("make a link for %s: %w", *path, err)
			}
		}
		link := filepath.Join(dir, strconv.Itoa(i))
		if err := os.Symlink(*path, link); err != nil {
			done()
			return "", "", func() {}, fmt.Errorf("make a link for %s: %w", *path, err)
		}
		*path = link
	}
	return first, second, done, nil
}

// emptyHomeScript deletes what is in "$1": find -delete never follows a
// link, and -xdev never leaves the folder's filesystem.
const emptyHomeScript = `find "$1" -xdev -mindepth 1 -delete`

// RemoveHomeCopy deletes through a throwaway container of opts.Image as its
// root, else on the host as you (rootful: through the escalation program),
// as CopyHome copied.
func (e *engine) RemoveHomeCopy(ctx context.Context, opts containermanager.RemoveHomeCopyOptions) error {
	if opts.Image != "" {
		if err := e.emptyHomeThroughEngine(ctx, opts); err != nil {
			return err
		}
	} else {
		args := []string{"sh", "-c", emptyHomeScript, "sh", opts.Path}
		if e.escalates() {
			args = append([]string{e.sudoCommand}, args...)
		}
		//nolint:gosec // the script is a constant; the path is its argument
		if out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("empty %s: %w: %s", opts.Path, err, strings.TrimSpace(string(out)))
		}
	}
	return removeHomeCopyFolder(opts)
}

// emptyHomeThroughEngine empties a home through a throwaway container of
// opts.Image as its root.
func (e *engine) emptyHomeThroughEngine(ctx context.Context, opts containermanager.RemoveHomeCopyOptions) error {
	path, _, done, err := mountSources(opts.Path, "")
	if err != nil {
		return err
	}
	defer done()
	if _, err := e.run(ctx, []string{
		"run", "--rm", "--net", "none", "--user", "0:0", "--entrypoint", "/bin/sh",
		"-v", path + ":/otter-home", opts.Image, "-c", emptyHomeScript, "sh", "/otter-home",
	}, runOptions{}); err != nil {
		return fmt.Errorf("empty %s through the engine: %w", opts.Path, err)
	}
	return nil
}

// removeHomeCopyFolder removes the emptied folder unless it is kept.
func removeHomeCopyFolder(opts containermanager.RemoveHomeCopyOptions) error {
	if opts.Keep {
		return nil
	}
	if err := os.Remove(opts.Path); err != nil {
		return fmt.Errorf("remove %s: %w", opts.Path, err)
	}
	return nil
}

func (e *engine) TagImage(ctx context.Context, src, dst string) error {
	_, err := e.run(ctx, []string{"tag", src, dst}, runOptions{})
	return err
}

func (e *engine) Update(ctx context.Context, containerName string, opts containermanager.UpdateOptions) error {
	args, err := updateArgs(containerName, opts)
	if err != nil {
		return err
	}
	_, err = e.run(ctx, args, runOptions{})
	return err
}

func (e *engine) RemoveImage(ctx context.Context, imageName string, force bool) error {
	args := []string{"rmi", imageName}
	if force {
		args = []string{"rmi", "--force", imageName}
	}
	_, err := e.run(ctx, args, runOptions{})
	return err
}

func (e *engine) Journal(ctx context.Context, containerName string, opts containermanager.JournalOptions) error {
	args := []string{"logs"}
	if opts.Follow {
		args = append(args, "--follow")
	}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	if opts.Until != "" {
		args = append(args, "--until", opts.Until)
	}
	if opts.Timestamps {
		args = append(args, "--timestamps")
	}
	if opts.Tail >= 0 {
		args = append(args, "--tail", strconv.Itoa(opts.Tail))
	}
	args = append(args, containerName)
	_, err := e.run(ctx, args, runOptions{Interactive: true})
	return err
}

func (e *engine) WriteToContainer(ctx context.Context, containerName string, srcPath string, destPath string) error {
	idx := strings.LastIndex(destPath, "/")
	if idx == -1 {
		return fmt.Errorf("invalid destPath %q: must be an absolute path", destPath)
	}
	dir := destPath[:idx]
	if _, err := e.run(ctx, []string{"exec", containerName, "mkdir", "-p", dir}, runOptions{}); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}
	_, err := e.run(ctx, []string{"cp", "--", srcPath, containerName + ":" + destPath}, runOptions{})
	return err
}

// startContainer starts a stopped container (or unpauses a paused one) and
// waits for otter-init to finish its setup.
func startContainer(ctx context.Context, m provider, containerName string) error {
	status, err := m.containerStatus(ctx, containerName)
	if err != nil {
		if errors.Is(err, containermanager.ErrContainerNotFound) {
			return fmt.Errorf("container '%s' not found", containerName)
		}
		return fmt.Errorf("failed to inspect container '%s': %w", containerName, err)
	}
	if status == containermanager.RunningStatus {
		ui.DefaultLogger.Info("container is already running", "container", containerName)
		return nil
	}
	if status == containermanager.PausedStatus {
		return m.Unpause(ctx, containerName) //nolint:wrapcheck // Unpause names the container in its error
	}

	progress := ui.NewProgress(os.Stderr)
	bootStart := readyBootTime()
	logTimestamp := bootStart.UTC().Format(time.RFC3339Nano)

	_, err = m.run(ctx, []string{"start", containerName}, runOptions{})
	if err != nil {
		return err
	}

	status, err = m.containerStatus(ctx, containerName)
	if err != nil || status != containermanager.RunningStatus {
		logs, err := m.run(ctx, []string{"logs", containerName}, runOptions{})
		if err != nil {
			return fmt.Errorf("could not inspect container logs: %w", err)
		}
		return fmt.Errorf("could not start entrypoint.\n%s", logs)
	}

	progress.Next("starting container...")

	if err := waitForSetup(ctx, m, containerName, bootStart, logTimestamp, progress); err != nil {
		return err
	}

	progress.Finalize("container setup complete!")
	return nil
}

// waitForRunningSetup follows an already running container until otter-init
// finishes its setup. otter-init removes a previous boot's ready marker
// before setup starts, so a container without one is still in this boot's
// setup and any marker that appears from now on is this boot's: the marker
// check accepts any mtime, and the logs are followed from now.
func waitForRunningSetup(ctx context.Context, m provider, containerName string) error {
	progress := ui.NewProgress(os.Stderr)
	since := time.Now().UTC().Format(time.RFC3339Nano)
	progress.Next("waiting for container setup...")

	if err := waitForSetup(ctx, m, containerName, time.Time{}, since, progress); err != nil {
		return err
	}

	progress.Finalize("container setup complete!")
	return nil
}

// stopContainers stops containers, first asking any running init system to
// shut down cleanly unless force is set.
func stopContainers(ctx context.Context, m provider, containerNames []string, force bool) error {
	var inits []string
	for _, name := range containerNames {
		inspectResult, err := m.InspectContainer(ctx, name)
		if err != nil {
			if errors.Is(err, containermanager.ErrContainerNotFound) {
				return fmt.Errorf("container '%s' not found", name)
			}
			return fmt.Errorf("failed to inspect container '%s': %w", name, err)
		}
		if inspectResult.ContainerStatus == containermanager.PausedStatus {
			if err := m.Unpause(ctx, name); err != nil {
				return err //nolint:wrapcheck // Unpause names the container in its error
			}
		}
		if !force && inspectResult.Init && (inspectResult.ContainerStatus == containermanager.RunningStatus ||
			inspectResult.ContainerStatus == containermanager.PausedStatus) {
			inits = append(inits, name)
		}
	}

	if len(inits) > 0 {
		containermanager.ShutdownInits(ctx, inits,
			func(ctx context.Context, name string) error {
				args := append([]string{"exec", "--user", "root", name}, containermanager.InitShutdownCommand...)
				_, err := m.run(ctx, args, runOptions{})
				return err
			},
			func(ctx context.Context, name string) bool {
				status, err := m.containerStatus(ctx, name)
				return err == nil && status == containermanager.RunningStatus
			},
			containermanager.InitShutdownTimeout,
		)
	}

	args := []string{"stop"}
	if force {
		args = append(args, "-t", "0")
	}
	args = append(args, containerNames...)

	_, err := m.run(ctx, args, runOptions{})
	if err != nil {
		return fmt.Errorf("error stopping containers: %w", err)
	}
	return nil
}

// enterContainer runs a shell or command in a running container.
func enterContainer(ctx context.Context, m provider, options containermanager.EnterOptions) error {
	inspectResult, err := resolveInspectResult(
		ctx, options.ContainerName, options.InspectResult, m.InspectContainer,
	)
	if err != nil {
		return err
	}

	if inspectResult.ContainerStatus != containermanager.RunningStatus {
		return fmt.Errorf("container '%s' is not running, use 'otter start' first", options.ContainerName)
	}

	tty := !options.Background && !options.NoTTY && ttyutil.IsTTY()
	command, err := enterCommand(ctx, inspectResult, options, m.execDetachKeys(), tty)
	if err != nil {
		return err
	}

	user := userenv.LoadUserEnvironment(ctx).User
	commandArgs := containermanager.BuildCommandArgs(options.CustomCommand, user, tty, inspectResult.UnshareGroups)

	runOpt := runOptions{Interactive: true}
	if options.Background {
		runOpt = runOptions{}
	}
	_, err = m.run(ctx, append(command, commandArgs...), runOpt)
	return err
}

// waitForSetup follows a starting container until otter-init reports that
// setup finished. It gives up once setup stops making progress, meaning no new
// log line for setupIdleTimeout: a hung in-container helper (for example a
// stalled network connect while installing host-spawn) then fails with a
// clear message instead of holding `otter start` until an outer timeout kills
// the CLI, while long but chatty steps such as package installs keep going.
//
//nolint:gocognit,funlen // setup watcher: explicit per-line branches with marker fast path
func waitForSetup(
	ctx context.Context,
	m provider,
	containerName string,
	bootStart time.Time,
	since string,
	progress *ui.Progress,
) error {
	idleTimeout := setupIdleTimeout()
	parentCtx := ctx
	setupCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(idleTimeout, func() { cancel(errSetupStalled) })
	defer idle.Stop()
	ctx = setupCtx
	waitError := func(err error) error {
		return setupWaitError(parentCtx, setupCtx, err, idleTimeout, m.Name())
	}

	seen := make(map[string]struct{})
	logRetryDelay := logsRetryInterval

	// Otter-managed containers always write container.ready before their
	// setup is complete. The log cursor deliberately overlaps by a couple of
	// seconds, so a restart can re-read the previous boot's
	// "container_setup_done" line. Only use that line as a completion signal
	// for images that do not carry the otter marker directory.
	otterManaged := hasOtterManagedMarker(ctx, m.run, containerName)

	for {
		if err := ctx.Err(); err != nil {
			return waitError(err)
		}

		// Status-only inspect: one runtime call instead of InspectContainer's
		// container-inspect + image-inspect pair.
		status, err := m.containerStatus(ctx, containerName)
		if err != nil {
			if ctx.Err() != nil {
				return waitError(err)
			}
			return fmt.Errorf("container stopped during setup: %w", err)
		}
		if status != containermanager.RunningStatus {
			return fmt.Errorf("container stopped during setup: status=%s", status)
		}

		// A container.ready marker written during this boot is the
		// authoritative setup-complete signal. The log-line check below
		// remains as a fallback for images that do not write the marker.
		if readyMarkerWrittenSince(ctx, m.run, containerName, bootStart) {
			return nil
		}

		// Advance the cursor with a small overlap: compute the next cursor
		// before fetching so a line emitted mid-fetch is still picked up by
		// the following poll. The seen set prevents processing it twice.
		nextSince := time.Now().UTC().Add(-logCursorOverlap).Format(time.RFC3339Nano)
		output, err := m.run(ctx, []string{"logs", "--since", since, containerName}, runOptions{})
		if err != nil {
			if err := sleepContext(ctx, logRetryDelay); err != nil {
				return waitError(err)
			}
			logRetryDelay = min(logRetryDelay*2, setupRetryBackoffMax)
			continue
		}
		logRetryDelay = logsRetryInterval
		since = nextSince

		for line := range strings.SplitSeq(output, "\n") {
			line = strings.TrimSpace(line)
			if _, ok := seen[line]; ok {
				continue
			}
			seen[line] = struct{}{}
			idle.Reset(idleTimeout)

			switch {
			case strings.HasPrefix(line, "+"):
				// Shell trace lines only show that setup is still moving.
				continue

			case isFatalSetupError(line):
				progress.Fail()
				return fmt.Errorf("container setup error: %s", line)

			case strings.HasPrefix(line, "Error:"):
				ui.DefaultLogger.Warn("ignoring non-fatal setup log line", "line", line)

			case strings.HasPrefix(line, "Warning:"):
				ui.DefaultLogger.Warn(line)

			case strings.HasPrefix(line, "otter:"):
				if _, message, ok := strings.Cut(line, " "); ok {
					progress.Done()
					progress.Next("%s", message)
				}

			case strings.HasPrefix(line, "container_setup_done"):
				if !otterManaged {
					return nil
				}
			}
		}

		if err := sleepContext(ctx, setupPollInterval); err != nil {
			return waitError(err)
		}
	}
}

// enterCommand builds the engine exec arguments that enter a container:
// user, TTY, working directory and environment. detachKeys is false for
// engines whose exec lacks --detach-keys.
func enterCommand(
	ctx context.Context,
	containerConfig *containermanager.InspectResult,
	opts containermanager.EnterOptions,
	detachKeys, tty bool,
) ([]string, error) {
	cmd := []string{"exec"}
	switch {
	case opts.Background:
		cmd = append(cmd, "--detach")
	case detachKeys:
		// An empty value disables the engine's detach sequence, so ctrl-p
		// in the shell is not swallowed.
		cmd = append(cmd, "--interactive", "--detach-keys=")
	default:
		cmd = append(cmd, "--interactive")
	}

	user := "root"
	if !containerConfig.UnshareGroups {
		user = userenv.LoadUserEnvironment(ctx).User
	}
	cmd = append(cmd, "--user="+user)

	if tty {
		cmd = append(cmd, "--tty")
	}

	hostHome := cmp.Or(containerConfig.HomeTarget, containerConfig.ContainerHome)
	workdir, err := containermanager.GetWorkDir(hostHome, containerConfig.ContainerHome, opts.NoWorkDir, containerConfig.UnshareHostFs)
	if err != nil {
		return nil, fmt.Errorf("error getting the workdir: %w", err)
	}

	cmd = append(cmd, "--workdir="+workdir, "--env=PWD="+workdir)

	executablePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("error getting the executable path: %w", err)
	}

	cmd = append(cmd, "--env=CONTAINER_ID="+opts.ContainerName, "--env=OTTER_PATH="+executablePath)
	hostEnv := userenv.LoadTargetUserEnvironment(ctx)
	if hostEnv != nil && hostEnv.Home != "" {
		cmd = append(cmd, fmt.Sprintf("--env=OTTER_HOST_HOME=%s", hostEnv.Home))
	}
	cmd = append(cmd, fmt.Sprintf("--env=OTTER_HOST_PATH=%s", os.Getenv("PATH")))

	if !opts.EmptyEnv {
		for _, env := range containermanager.FilterEnvVars() {
			cmd = append(cmd, fmt.Sprintf("--env=%s", env))
		}
	}
	// PATH is deliberately left unset here so the exec inherits the
	// container's own native PATH (needed by BuildCommandArgs's
	// getent/cut shell resolution below, which only exists under the
	// image's own package-manager-specific paths on some images, e.g.
	// Nix). The host's PATH is passed separately as HOST_PATH and merged
	// in by posix_integration.sh/fish_integration.fish once an interactive shell
	// actually starts, so host CLI tools stay reachable without
	// clobbering the container's own PATH first. --clean-path means "no
	// host paths added", so HOST_PATH is omitted entirely in that case.
	if !opts.CleanPath {
		cmd = append(cmd, fmt.Sprintf("--env=HOST_PATH=%s", os.Getenv("PATH")))
	}

	home := containerConfig.ContainerHome
	cmd = append(cmd,
		"--env=XDG_DATA_DIRS="+containermanager.BuildXDGPaths([]string{"/usr/local/share", "/usr/share"}),
		"--env=XDG_CONFIG_DIRS="+containermanager.BuildXDGPaths([]string{"/etc/xdg"}),
		"--env=XDG_CACHE_HOME="+home+"/.cache",
		"--env=XDG_CONFIG_HOME="+home+"/.config",
		"--env=XDG_DATA_HOME="+home+"/.local/share",
		"--env=XDG_STATE_HOME="+home+"/.local/state",
	)

	// Explicit --add-env values are applied last so they take precedence
	// over otter's own auto-computed PATH/XDG_* values above.
	for _, env := range opts.AddEnv {
		if strings.Contains(env, "=") {
			cmd = append(cmd, fmt.Sprintf("--env=%s", env))
		} else if val, ok := os.LookupEnv(env); ok {
			cmd = append(cmd, fmt.Sprintf("--env=%s=%s", env, val))
		} else {
			ui.DefaultLogger.Warn("env-var not found on host, skipping", "env", env)
		}
	}

	cmd = append(cmd, opts.AdditionalFlags...)
	return append(cmd, opts.ContainerName), nil
}

// ReadMarkers copies containermanager.MarkerDir out of the container as a
// tar stream and returns its marker files.
func (e *engine) ReadMarkers(ctx context.Context, containerName string) (map[string][]byte, error) {
	out, err := e.run(ctx, []string{"cp", "--", containerName + ":" + containermanager.MarkerDir, "-"}, runOptions{})
	if err != nil {
		// A box without the folder has no markers; callers that need one
		// say which is missing.
		if containermanager.MarkerDirMissing(err.Error(), containerName) {
			return map[string][]byte{}, nil
		}
		return nil, fmt.Errorf("read markers of %s: %w", containerName, err)
	}
	files, err := containermanager.ReadMarkerTar(strings.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("read markers of %s: %w", containerName, err)
	}
	return files, nil
}

// WriteMarkers streams the files as a tar into /usr/lib, so the engine
// creates containermanager.MarkerDir if the image lacks it.
func (e *engine) WriteMarkers(ctx context.Context, containerName string, files map[string][]byte) error {
	var archive bytes.Buffer
	if err := containermanager.WriteMarkerTar(&archive, files); err != nil {
		return fmt.Errorf("write markers of %s: %w", containerName, err)
	}
	dest := containerName + ":" + containermanager.MarkerWriteDest
	if _, err := e.run(ctx, []string{"cp", "--", "-", dest}, runOptions{Stdin: &archive}); err != nil {
		return fmt.Errorf("write markers of %s: %w", containerName, err)
	}
	return nil
}

// homeLayerCheck prints "stopped" when the home layer otter-init recorded
// can no longer be reached ("Transport endpoint is not connected").
const homeLayerCheck = `p="$(cat ` + containermanager.MarkerDir + "/" + containermanager.MarkerHomeLayer +
	` 2>/dev/null)" || exit 0; [ -z "$p" ] || stat "$p" >/dev/null 2>&1 || echo stopped`

// CheckHomeLayer runs the check inside the container. A layer that is
// alive but stuck never answers, and a process waiting on it can't be
// killed inside the container, so the wait is bounded here instead.
func (e *engine) CheckHomeLayer(ctx context.Context, containerName string) error {
	timeout := cmp.Or(e.homeLayerTimeout, defaultHomeLayerTimeout)
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := e.run(checkCtx, []string{"exec", containerName, "sh", "-c", homeLayerCheck}, runOptions{})
	switch {
	case errors.Is(checkCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
		return errors.New("the home layer is not responding; restart the container")
	case err == nil && strings.TrimSpace(out) == "stopped":
		return errors.New("the home layer stopped; restart the container")
	}
	return nil
}

// createFlavor is what one engine adds to the create command every engine
// shares.
type createFlavor struct {
	// gpuToolkit hands the box every GPU through the NVIDIA Container
	// Toolkit, for --gpu=nvidia-toolkit.
	gpuToolkit []string
	// labels are labels only this engine records.
	labels []string
	// hostRoot mounts the host's root at /run/host; nil binds / whole.
	hostRoot []string
	// afterDevices come right after /dev and /sys.
	afterDevices []string
	// groups forwards the user's supplementary groups by number.
	groups bool
	// tail comes after the user's own flags and volumes.
	tail []string
}

// dockerFlavor is docker's and nerdctl's: neither maps the user or keeps
// the user's groups, and neither has podman's --systemd.
func dockerFlavor(_ context.Context, opts containermanager.CreateOptions) createFlavor {
	flavor := createFlavor{gpuToolkit: []string{"--gpus", "all"}, groups: true}
	if opts.Init {
		// What podman's --systemd does, as flags (see
		// https://docs.podman.io/en/latest/markdown/options/systemd.html):
		// the host's cgroups, systemd's stop signal, and tmpfs on /run,
		// /run/lock and /var/lib/journal. /tmp is private for every init.
		flavor.afterDevices = []string{
			"--cgroupns", "host",
			"--stop-signal", "SIGRTMIN+3",
			"--mount", "type=tmpfs,destination=/run",
			"--mount", "type=tmpfs,destination=/run/lock",
			"--mount", "type=tmpfs,destination=/var/lib/journal",
		}
	}
	return flavor
}

// create makes the box: it provisions otter's scripts and the box's home,
// then runs the engine's create command.
func (e *engine) create(
	ctx context.Context,
	opts containermanager.CreateOptions,
	name string,
	flavorOf func(context.Context, containermanager.CreateOptions) createFlavor,
) error {
	userEnv := userenv.LoadUserEnvironment(ctx)
	userEnv.Shell = opts.ContainerShell

	scriptsDir, _, err := insidecontainer.ProvisionScripts(opts.ScriptsDir)
	if err != nil {
		return fmt.Errorf("failed to provision scripts: %w", err)
	}
	flavor := flavorOf(ctx, opts)
	if _, err := insidecontainer.ProvisionHelperBinary(scriptsDir); err != nil {
		return fmt.Errorf("failed to provision scripts: %w", err)
	}

	home, err := prepareCreateHome(ctx, opts, name, e.root)
	if err != nil {
		return err
	}
	cmd := e.createCommand(opts, name, userEnv, home, scriptsDir, flavor)
	if _, err := e.run(ctx, cmd, runOptions{}); err != nil {
		return home.discard(fmt.Errorf("failed to create container: %w", err))
	}
	return nil
}

// createCommand builds the engine's create command: otter's scripts as the
// entrypoint, the host shared into the box unless an --unshare flag keeps
// it out, and the box's options recorded in labels.
func (e *engine) createCommand(
	opts containermanager.CreateOptions,
	name string,
	userEnv *userenv.UserEnvironment,
	home createHome,
	scriptsDir string,
	flavor createFlavor,
) []string {
	// containerHome is the box's home, always /home/<user>: the box mounts
	// its home anchor there, and the anchor points at a custom home or at
	// the host's.
	containerHome := "/home/" + userEnv.User

	options := isolationFlags(opts, flavor)
	options = append(options, e.labelFlags(opts, flavor)...)
	options = append(options, envFlags(opts, name, userEnv, containerHome)...)
	options = append(options, containermanager.TmpMountOptions(privateTmp(opts))...)
	options = append(options, otterMounts(scriptsDir, opts.ReceiptDir, home, containerHome)...)
	options = append(options, hostMounts(opts, userEnv.UserID, flavor)...)
	options = append(options, opts.AdditionalFlags...)
	options = append(options,
		"--label", containermanager.LabelCreationToken+"="+opts.CreationToken,
		"--label", containermanager.LabelOwnerUID+"="+userEnv.UserID,
	)
	for _, volume := range opts.AdditionalVolumes {
		options = append(options, "--volume", volume)
	}
	options = append(options, flavor.tail...)
	// otter-init comes last, so it overrides any entrypoint the user's
	// flags set.
	options = append(options,
		"--volume", filepath.Join(scriptsDir, "otter-init")+":/usr/lib/otter/scripts/otter-init:ro",
		"--volume", filepath.Join(scriptsDir, "initialization-scripts")+":/usr/lib/otter/scripts/initialization-scripts:ro",
		"--entrypoint", "/usr/lib/otter/scripts/otter-init",
	)

	// otter-init's own arguments; see otter-init -h.
	args := []string{
		"--verbose",
		"--name", userEnv.User,
		"--user", userEnv.UserID,
		"--group", userEnv.GroupID,
		"--home", containerHome,
		"--init", strconv.Itoa(containermanager.Btoi(opts.Init)),
		"--nvidia", strconv.Itoa(containermanager.Btoi(opts.GPU == "nvidia")),
		"--hold-key", home.key,
	}
	if e.root {
		args = append(args, "--rootful")
	}

	cmd := make([]string, 0, len(options)+len(args)+2) //nolint:mnd // "create" and the image
	cmd = append(cmd, "create")
	cmd = append(cmd, options...)
	cmd = append(cmd, opts.ContainerImage)
	return append(cmd, args...)
}

// privateTmp is whether the box gets its own /tmp. An init's boot cleans
// /tmp: never hand it the host's, whatever the caller asked for.
func privateTmp(opts containermanager.CreateOptions) bool {
	return opts.UnshareTmpfs || opts.Init
}

// isolationFlags are the box's limits and what it shares with the host.
func isolationFlags(opts containermanager.CreateOptions, flavor createFlavor) []string {
	var flags []string
	if opts.ContainerPlatform != "" {
		flags = append(flags, "--platform="+opts.ContainerPlatform)
	}
	if opts.Memory != "" {
		flags = append(flags, "--memory", opts.Memory)
	}
	if opts.CPUThreads > 0 {
		flags = append(flags, "--cpus", strconv.Itoa(opts.CPUThreads))
	}
	flags = append(flags, resourceLimitArgs(opts)...)
	flags = append(flags,
		"--hostname", opts.ContainerHostname,
		"--name", opts.ContainerName,
		"--privileged",
		"--security-opt", "label=disable",
		"--security-opt", "apparmor=unconfined",
		"--pids-limit=-1",
		"--user", "root:root",
	)
	if !opts.UnshareIPC {
		flags = append(flags, "--ipc", "host")
	}
	if !opts.UnshareNetNS {
		flags = append(flags, "--network", "host")
	}
	if !opts.UnshareProcess {
		flags = append(flags, "--pid", "host")
	}
	// --gpu=nvidia-toolkit delegates GPU access to the NVIDIA Container
	// Toolkit's CDI injection instead of otter's own driver-mirroring
	// (setup_nvidia_gpu.sh, which only runs when --gpu=nvidia is set).
	if opts.GPU == "nvidia-toolkit" {
		flags = append(flags, flavor.gpuToolkit...)
	}
	return flags
}

// labelFlags record the box's create options, which inspect reads back.
func (e *engine) labelFlags(opts containermanager.CreateOptions, flavor createFlavor) []string {
	flags := []string{"--label", "otter.managed_container=1"}
	if opts.PrivateImage != "" {
		flags = append(flags, "--label", containermanager.LabelPrivateImage+"="+opts.PrivateImage)
	}
	for _, label := range []struct {
		key string
		on  bool
	}{
		{"otter.unshare_groups", opts.UnshareGroups},
		{"otter.unshare_ipc", opts.UnshareIPC},
		{"otter.unshare_netns", opts.UnshareNetNS},
		{"otter.unshare_process", opts.UnshareProcess},
		{"otter.unshare_devsys", opts.UnshareDevsys},
		{"otter.unshare_host_fs", opts.UnshareHostFs},
		{"otter.unshare_tmpfs", privateTmp(opts)},
		{"otter.init", opts.Init},
	} {
		flags = append(flags, "--label", fmt.Sprintf("%s=%d", label.key, containermanager.Btoi(label.on)))
	}
	flags = append(flags,
		"--label", "otter.gpu="+opts.GPU,
		"--label", fmt.Sprintf("otter.rootful=%d", containermanager.Btoi(e.root)),
	)
	for _, label := range flavor.labels {
		flags = append(flags, "--label", label)
	}
	return flags
}

// envFlags are the environment otter-init and otter's tools read.
func envFlags(
	opts containermanager.CreateOptions, name string, userEnv *userenv.UserEnvironment, containerHome string,
) []string {
	terminfoDirs := "/usr/share/terminfo:/run/host/usr/share/terminfo"
	flags := []string{
		"--env", "SHELL=" + filepath.Base(userEnv.Shell),
		"--env", "HOME=" + containerHome,
		// The host's home, which otter-init links to containerHome when
		// they differ (e.g. /var/home/alice on ostree hosts).
		"--env", "OTTER_HOST_HOME=" + userEnv.Home,
		"--env", "OTTER_HOST_PATH=" + os.Getenv("PATH"),
		"--env", "container=" + name,
	}
	if opts.UnshareHostFs {
		terminfoDirs = "/usr/share/terminfo"
		flags = append(flags, "--env", "OTTER_UNSHARE_HOST_FS=1")
	}
	flags = append(flags,
		"--env", "TERMINFO_DIRS="+terminfoDirs,
		"--env", "CONTAINER_ID="+opts.ContainerName,
		"--env", "OTTER_HOST_UID="+userEnv.UserID,
		"--env", "OTTER_IMAGE_VARIANT="+cmp.Or(opts.ImageVariant, registry.VariantGeneric),
	)
	// Only an explicitly requested hostname must survive the host-file
	// watcher. nerdctl does not expose its generated /etc/hostname as a
	// container-owned bind mount, so the watcher would otherwise replace it
	// with the host's hostname.
	if opts.ContainerHostnameExplicit {
		flags = append(flags, "--env", "OTTER_HOSTNAME_EXPLICIT=1")
	}
	return flags
}

// otterMounts are otter's tools, read-only, the box's home anchor and hold
// folder, and its receipt folder.
func otterMounts(scriptsDir, receiptDir string, home createHome, containerHome string) []string {
	var flags []string
	for _, script := range []string{
		"otter-export", "otter-host-exec", "otter-subreaper", "otter-doctor", "otter-redirect", "otter-service",
	} {
		flags = append(flags, "--volume", filepath.Join(scriptsDir, script)+":/usr/lib/otter/scripts/"+script+":ro")
	}
	flags = append(flags, "--volume", filepath.Join(scriptsDir, "otter")+":/usr/bin/otter:ro")
	// Outside /usr/lib/otter, which ReadMarkers copies out whole.
	flags = append(flags, "--volume",
		filepath.Join(scriptsDir, insidecontainer.HelperBinary)+":"+containermanager.HelperPath+":ro")
	if receiptDir != "" {
		flags = append(flags, "--volume", receiptDir+":"+containermanager.ReceiptMountPath)
	}
	return append(flags,
		"--volume", home.anchor+":"+containerHome+containermanager.BindPropagation(),
		"--volume", home.holdDir+":"+containermanager.HoldMountPath+":ro",
		"--volume", filepath.Dir(home.anchor)+":"+containermanager.AnchorMountPath+":ro",
	)
}

// hostMounts share the host's root, devices, runtime dir and network files
// with the box, as far as its --unshare flags allow.
func hostMounts(opts containermanager.CreateOptions, uid string, flavor createFlavor) []string {
	var flags []string
	// The host's root at /run/host, for the host's dynamic configuration.
	if !opts.UnshareHostFs {
		if flavor.hostRoot != nil {
			flags = append(flags, flavor.hostRoot...)
		} else {
			flags = append(flags, "--volume", "/:/run/host/"+containermanager.BindPropagation())
		}
	}
	// The host's devices, such as webcams and disks. An empty /dev/pts gives
	// the box its own devpts instance: otter-init mounts one with the right
	// flags, and no package manager touches the host's /dev/pts/X, which it
	// could not write.
	devices := []string{
		"--volume", "/dev:/dev" + containermanager.BindPropagation(),
		"--volume", "/sys:/sys" + containermanager.BindPropagation(),
	}
	ptys := []string{"--volume", "/dev/pts", "--volume", "/dev/null:/dev/ptmx"}
	if opts.UnshareDevsys {
		devices, ptys = nil, nil
	}
	flags = append(flags, devices...)
	flags = append(flags, flavor.afterDevices...)
	flags = append(flags, ptys...)
	// On SELinux hosts the host's selinuxfs would show through and break
	// policies installed in a rootless box (podman issue 4452).
	if containermanager.PathExists("/sys/fs/selinux") {
		flags = append(flags, "--volume", "/sys/fs/selinux")
	}
	// systemd and journald set ACLs on this path, which overlayfs and
	// fuse-overlayfs refuse; an anonymous volume is a plain filesystem.
	// otter-init's package manager hooks hand the systemd install this blank
	// path and mount the host's journal afterwards.
	flags = append(flags, "--volume", "/var/log/journal")
	// Where /dev/shm is a symlink (to /run/shm on some sysvinit hosts), the
	// target must be there too.
	if !opts.UnshareIPC && containermanager.IsSymlink("/dev/shm") {
		if target, err := filepath.EvalSymlinks("/dev/shm"); err == nil {
			flags = append(flags, "--volume", target+":"+target)
		}
	}
	flags = append(flags, subscriptionMounts()...)
	// The user's runtime dir, which apps need; an init box runs its own
	// systemd user session instead.
	if runtimeDir := "/run/user/" + uid; !opts.Init && containermanager.PathExists(runtimeDir) {
		flags = append(flags, "--volume", runtimeDir+":"+runtimeDir+containermanager.BindPropagation())
	}
	if !opts.UnshareNetNS {
		flags = append(flags, networkFileMounts(opts.ContainerHostnameExplicit)...)
	}
	// A mountpoint tells otter-init to set up passwordless sudo.
	if opts.Nopasswd {
		flags = append(flags, "--volume", "/dev/null:"+containermanager.NopasswdMountPath+":ro")
	}
	if flavor.groups {
		flags = append(flags, groupFlags()...)
	}
	return flags
}

// subscriptionMounts forward a RedHat subscription to where RHEL images look
// for it (/run/secrets, which /etc/rhsm-host points at), so otter-init can
// install from the subscribed repos.
func subscriptionMounts() []string {
	var flags []string
	for _, file := range [][2]string{
		{"/etc/pki/entitlement/", "/run/secrets/etc-pki-entitlement"},
		{"/etc/rhsm/", "/run/secrets/rhsm"},
		{"/etc/yum.repos.d/redhat.repo", "/run/secrets/redhat.repo"},
	} {
		if containermanager.PathExists(file[0]) {
			flags = append(flags, "--volume", file[0]+":"+file[1]+":ro")
		}
	}
	return flags
}

// groupFlags forward the user's supplementary groups by number: device
// nodes carry the host's numeric gids, and docker and nerdctl cannot keep
// the user's groups as podman on crun does.
func groupFlags() []string {
	groups, err := os.Getgroups()
	if err != nil {
		return nil
	}
	flags := make([]string, 0, 2*len(groups)) //nolint:mnd // flag and value
	for _, gid := range groups {
		flags = append(flags, "--group-add", strconv.Itoa(gid))
	}
	return flags
}

// networkFileMounts bind the host's network files, now rather than in
// otter-init because some distros link them by absolute path; otter-init
// keeps them in sync. An explicit --hostname is fixed: the box never
// tracks the host's.
func networkFileMounts(hostnameExplicit bool) []string {
	var flags []string
	if !hostnameExplicit {
		hostnameFile := "/etc/hostname"
		if resolved, err := filepath.EvalSymlinks(hostnameFile); err == nil {
			hostnameFile = resolved
		}
		flags = append(flags, "--volume", hostnameFile+":/etc/hostname:ro")
	}
	for _, file := range []string{"/etc/hosts", "/etc/resolv.conf"} {
		if containermanager.PathExists(file) {
			flags = append(flags, "--volume", file+":"+file+":ro")
		}
	}
	return flags
}

type inspectOutput struct {
	ID      string `json:"Id"`
	Created string `json:"Created"`
	Image   string `json:"Image"`
	State   struct {
		Status   string `json:"Status"`
		ExitCode int    `json:"ExitCode"`
	} `json:"State"`
	Config struct {
		Image    string            `json:"Image"`
		Hostname string            `json:"Hostname"`
		Labels   map[string]string `json:"Labels"`
		Env      []string          `json:"Env"`
	} `json:"Config"`
	HostConfig struct {
		Memory     int64  `json:"Memory"`
		MemorySwap int64  `json:"MemorySwap"`
		NanoCpus   int64  `json:"NanoCpus"`
		CPUQuota   int64  `json:"CpuQuota"`
		CPUPeriod  int64  `json:"CpuPeriod"`
		CpusetCpus string `json:"CpusetCpus"`
		PidsLimit  *int64 `json:"PidsLimit"`
	} `json:"HostConfig"`
	Mounts []inspectMount `json:"Mounts"`
}

type inspectMount struct {
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

type InspectImageOutput struct {
	ID           string `json:"ID"`
	Os           string `json:"Os"`
	Architecture string `json:"Architecture"`
	Config       struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
}

// inspectArgs inspect one container as JSON; every engine takes them.
func inspectArgs(format, containerName string) []string {
	return []string{"container", "inspect", formatFlag, format, containerName}
}

// InspectContainer reads a box's state and the create options its labels,
// environment and mounts record.
func (e *engine) InspectContainer(ctx context.Context, containerName string) (*containermanager.InspectResult, error) {
	inspect, err := e.inspectBox(ctx, containerName)
	if err != nil {
		return nil, err
	}
	config := containermanager.InspectResult{
		ContainerID:       inspect.ID,
		ContainerStatus:   engineStatus(inspect.State.Status),
		ContainerExitCode: inspect.State.ExitCode,
		ContainerCreated:  inspect.Created,
		ContainerImage:    inspect.Config.Image,
		ImageID:           inspect.Image,
		ContainerHostname: inspect.Config.Hostname,
	}

	host := inspect.HostConfig
	if host.Memory > 0 {
		config.Memory = fmt.Sprintf("%dmb", host.Memory/1024/1024)
	}
	config.CPUThreads = cpuThreads(host.NanoCpus, host.CPUQuota, host.CPUPeriod)
	applyResourceLimits(&config, host.Memory, host.MemorySwap, host.CpusetCpus, host.PidsLimit)

	labels := inspect.Config.Labels
	config.UnshareGroups = labels["otter.unshare_groups"] == "1"
	config.UnshareIPC = labels["otter.unshare_ipc"] == "1"
	config.UnshareNetNS = labels["otter.unshare_netns"] == "1"
	config.UnshareProcess = labels["otter.unshare_process"] == "1"
	config.UnshareDevsys = labels["otter.unshare_devsys"] == "1"
	config.UnshareHostFs = labels["otter.unshare_host_fs"] == "1"
	config.UnshareTmpfs = labels["otter.unshare_tmpfs"] == "1"
	config.Init = labels["otter.init"] == "1"
	config.GPU = cmp.Or(labels["otter.gpu"], "mesa")
	config.PrivateImage = labels[containermanager.LabelPrivateImage]
	config.CreationToken = labels[containermanager.LabelCreationToken]
	config.OwnerUID = labels[containermanager.LabelOwnerUID]
	config.Rootful = labels["otter.rootful"] == "1"
	config.UsernsNoLimit = labels["otter.userns_nolimit"] == "1"

	for _, env := range inspect.Config.Env {
		key, value, _ := strings.Cut(env, "=")
		switch key {
		case "HOME":
			config.ContainerHome = value
		case "PATH":
			config.ContainerPath = value
		case "SHELL":
			config.ContainerShell = value
		}
	}

	applyMounts(ctx, &config, inspect.Mounts)
	return &config, nil
}

// inspectBox runs the engine's inspect for one box. podman and docker
// print a list, nerdctl one object.
func (e *engine) inspectBox(ctx context.Context, containerName string) (inspectOutput, error) {
	output, err := e.run(ctx, inspectArgs(jsonFormat, containerName), runOptions{})
	if err != nil {
		return inspectOutput{}, inspectError(containerName, err)
	}
	var inspect inspectOutput
	if trimmed := strings.TrimSpace(output); strings.HasPrefix(trimmed, "[") {
		var inspects []inspectOutput
		err = json.Unmarshal([]byte(trimmed), &inspects)
		if len(inspects) > 0 {
			inspect = inspects[0]
		}
	} else {
		err = json.Unmarshal([]byte(trimmed), &inspect)
	}
	if err != nil {
		return inspectOutput{}, fmt.Errorf("error unmarshaling json into containerInspect: %w", err)
	}
	if inspect.ID == "" {
		return inspectOutput{}, fmt.Errorf("container %q: %w", containerName, containermanager.ErrContainerNotFound)
	}
	return inspect, nil
}

// ContainerImageID is the ID of the image the box was made from.
func (e *engine) ContainerImageID(ctx context.Context, containerName string) (string, bool) {
	inspect, err := e.inspectBox(ctx, containerName)
	if err != nil || inspect.Image == "" {
		return "", false
	}
	return inspect.Image, true
}

func (e *engine) Exists(ctx context.Context, containerName string) bool {
	_, err := e.containerStatus(ctx, containerName)
	return err == nil
}

func (e *engine) containerStatus(ctx context.Context, containerName string) (string, error) {
	return inspectStatus(ctx, e.run, inspectArgs("{{.State.Status}}", containerName), containerName)
}

func (e *engine) inspectImage(ctx context.Context, imageName string) (*InspectImageOutput, error) {
	out, err := e.run(ctx, []string{"image", "inspect", formatFlag, jsonFormat, imageName}, runOptions{})
	if err != nil {
		return nil, err
	}
	return decodeInspect[InspectImageOutput](out)
}

// decodeInspect reads the first entry of an engine's JSON inspect: a list
// (podman, docker), or, depending on nerdctl's version, one object or JSON
// lines.
func decodeInspect[T any](output string) (*T, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return nil, errors.New("empty image inspect output")
	}
	if strings.HasPrefix(trimmed, "[") {
		var entries []T
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil || len(entries) == 0 {
			return nil, errors.New("failed to parse image inspect output")
		}
		return &entries[0], nil
	}
	var single T
	if err := json.Unmarshal([]byte(trimmed), &single); err == nil {
		return &single, nil
	}
	for line := range strings.SplitSeq(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var candidate T
		if err := json.Unmarshal([]byte(line), &candidate); err == nil {
			return &candidate, nil
		}
	}
	return nil, errors.New("failed to parse image inspect output")
}

func (e *engine) ImageExists(ctx context.Context, imageName string) bool {
	_, err := e.inspectImage(ctx, imageName)
	return err == nil
}

func (e *engine) ImageID(ctx context.Context, imageName string) (string, bool) {
	info, err := e.inspectImage(ctx, imageName)
	if err != nil || info.ID == "" {
		return "", false
	}
	return info.ID, true
}

func (e *engine) ImageLabel(ctx context.Context, imageName, key string) (string, bool) {
	info, err := e.inspectImage(ctx, imageName)
	if err != nil {
		return "", false
	}
	value, ok := info.Config.Labels[key]
	return value, ok
}

func (e *engine) InspectImage(ctx context.Context, imageName string) (containermanager.ImageInfo, bool) {
	image, err := e.inspectImage(ctx, imageName)
	if err != nil {
		return containermanager.ImageInfo{}, false
	}
	return containermanager.ImageInfo{
		ID: image.ID, Labels: image.Config.Labels, Platform: image.Os + "/" + image.Architecture,
	}, true
}

// SaveImage writes imageName to archivePath in the engine's own format;
// podman's writes an OCI archive.
func (e *engine) SaveImage(ctx context.Context, imageName string, archivePath string) error {
	return e.saveImage(ctx, archivePath, []string{"save", imageName})
}

func (e *engine) saveImage(ctx context.Context, archivePath string, args []string) error {
	out, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer out.Close()
	if err := runImageStream(ctx, e.binary, e.sudoCommand, e.escalates(), args, nil, out); err != nil {
		return fmt.Errorf("save image: %w", err)
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("sync image archive: %w", err)
	}
	return nil
}

// UntagImage removes the reference with rmi --force. docker and nerdctl
// then drop only that name, or the image record, and leave every container
// in place; podman's untags instead.
func (e *engine) UntagImage(ctx context.Context, imageRef string) error {
	return e.RemoveImage(ctx, imageRef, true)
}

// loadImage loads archivePath, names the loaded image targetTag and drops
// the names the load added, with the engine's own untag. byName tags from
// one of the image's own names: nerdctl lists manifest digests as IDs, but
// tag needs a named image.
func (e *engine) loadImage(
	ctx context.Context, archivePath, targetTag string, untag func(context.Context, string) error, byName bool,
) error {
	before, err := e.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images before load: %w", err)
	}
	in, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer in.Close()
	var output bytes.Buffer
	if err := runImageStream(ctx, e.binary, e.sudoCommand, e.escalates(), []string{"load"}, in, &output); err != nil {
		return fmt.Errorf("load image: %w", err)
	}
	after, err := e.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images after load: %w", err)
	}
	id, err := loadedImageID(output.String(), before, after)
	if err != nil {
		return err
	}
	tag := []string{"tag", id, targetTag}
	if byName {
		tag = nil
		for _, image := range after {
			if image.ID == id && len(image.RepoTags) > 0 {
				tag = []string{"tag", "--", image.RepoTags[0], targetTag}
				break
			}
		}
		if tag == nil {
			return errors.New("loaded image has no local tag")
		}
	}
	if _, err := e.run(ctx, tag, runOptions{}); err != nil {
		return fmt.Errorf("tag loaded image: %w", err)
	}
	return dropLoadedNames(ctx, id, targetTag, before, after, untag)
}

// dockerContainer represents the JSON output from `docker ps --format '{{json .}}'`.
type dockerContainer struct {
	ID     string `json:"ID"`
	Image  string `json:"Image"`
	Names  string `json:"Names"`
	Status string `json:"Status"`
	Labels string `json:"Labels"`
}

type runOptions struct {
	Interactive bool
	// Stdin feeds the command's standard input (non-interactive runs).
	Stdin io.Reader
}

func parseContainerList(output string) ([]containermanager.Container, error) {
	var containers []containermanager.Container

	for line := range strings.SplitSeq(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}

		var dc dockerContainer
		if err := json.Unmarshal([]byte(line), &dc); err != nil {
			return nil, fmt.Errorf("failed to parse container JSON: %w", err)
		}

		containers = append(containers, containermanager.Container{
			ID:     dc.ID,
			Image:  dc.Image,
			Name:   dc.Names,
			Status: dc.Status,
			Labels: parseLabels(dc.Labels),
		})
	}

	return containers, nil
}

func parseLabels(labels string) map[string]string {
	result := make(map[string]string)
	if labels == "" {
		return result
	}

	for label := range strings.SplitSeq(labels, ",") {
		key, value, found := strings.Cut(label, "=")
		if found {
			result[key] = value
		}
	}
	return result
}

// engineImage is the common subset of `image ls --format json` output across
// podman, docker and nerdctl. Engines differ in how they spell the ID, expose
// tags (RepoTags, Names or Repository/Tag) and attach labels (top-level Labels
// vs Config.Labels), so all variants are accepted here.
type engineImage struct {
	ID         string          `json:"ID"`
	IDAlt      string          `json:"Id"`
	RepoTags   []string        `json:"RepoTags"`
	Names      json.RawMessage `json:"Names"`
	Repository string          `json:"Repository"`
	Tag        string          `json:"Tag"`
	Labels     json.RawMessage `json:"Labels"`
	Config     struct {
		Labels json.RawMessage `json:"Labels"`
	} `json:"Config"`
}

// parseImageList accepts both a JSON array of objects and newline-delimited
// JSON objects. Any malformed or unusable row is a hard error: a partial image
// list must never be treated as complete for cleanup's tag protections. Rows
// that describe the same image are merged so one-row-per-tag engines cannot
// bypass the multiple-tag guard.
func parseImageList(output string) ([]containermanager.ImageSummary, error) {
	output = strings.TrimSpace(output)
	if output == "" {
		return nil, nil
	}

	var entries []engineImage
	if strings.HasPrefix(output, "[") {
		if err := json.Unmarshal([]byte(output), &entries); err != nil {
			return nil, fmt.Errorf("failed to parse image list JSON: %w", err)
		}
	} else {
		for line := range strings.SplitSeq(output, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var entry engineImage
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				return nil, fmt.Errorf("failed to parse image list JSON line: %w", err)
			}
			entries = append(entries, entry)
		}
	}

	byID := make(map[string]int)
	var images []containermanager.ImageSummary
	for _, entry := range entries {
		image, ok := normalizeEngineImage(entry)
		if !ok {
			return nil, errors.New("failed to parse image list JSON: no usable image entries")
		}
		key := imageListID(image.ID)
		if index, exists := byID[key]; exists {
			images[index].RepoTags = mergeImageTags(images[index].RepoTags, image.RepoTags)
			images[index].Labels = mergeImageLabels(images[index].Labels, image.Labels)
			continue
		}
		byID[key] = len(images)
		images = append(images, image)
	}
	return images, nil
}

func imageListID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "sha256:")
	return strings.ToLower(id)
}

func decodeImageNames(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err == nil {
		return names
	}
	var name string
	if err := json.Unmarshal(raw, &name); err == nil && name != "" {
		return []string{name}
	}
	return nil
}

func mergeImageTags(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing))
	for _, tag := range existing {
		if tag != "" {
			seen[tag] = struct{}{}
		}
	}
	for _, tag := range incoming {
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		existing = append(existing, tag)
	}
	return existing
}

func mergeImageLabels(existing, incoming map[string]string) map[string]string {
	if len(incoming) == 0 {
		return existing
	}
	if existing == nil {
		existing = make(map[string]string, len(incoming))
	}
	maps.Copy(existing, incoming)
	return existing
}

func normalizeEngineImage(entry engineImage) (containermanager.ImageSummary, bool) {
	id := entry.ID
	if id == "" {
		id = entry.IDAlt
	}
	if id == "" {
		return containermanager.ImageSummary{}, false
	}

	tags := mergeImageTags(nil, entry.RepoTags)
	tags = mergeImageTags(tags, decodeImageNames(entry.Names))
	if entry.Repository != "" {
		if entry.Tag == "" || entry.Tag == "<none>" {
			tags = mergeImageTags(tags, []string{entry.Repository})
		} else {
			tags = mergeImageTags(tags, []string{entry.Repository + ":" + entry.Tag})
		}
	} else if len(tags) == 0 && strings.ContainsAny(entry.Tag, "/:") {
		// Some engines emit a complete ref in Tag with no Repository field.
		tags = []string{entry.Tag}
	}

	return containermanager.ImageSummary{
		ID:       id,
		RepoTags: tags,
		Labels:   engineImageLabels(entry),
	}, true
}

func engineImageLabels(entry engineImage) map[string]string {
	var labels map[string]string
	for _, raw := range []json.RawMessage{entry.Labels, entry.Config.Labels} {
		labels = mergeImageLabels(labels, decodeImageLabelSet(raw))
	}
	if len(labels) == 0 {
		return nil
	}
	return labels
}

func decodeImageLabelSet(raw json.RawMessage) map[string]string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var labels map[string]string
	if err := json.Unmarshal(raw, &labels); err == nil {
		return labels
	}
	var joined string
	if err := json.Unmarshal(raw, &joined); err == nil {
		return parseLabels(joined)
	}
	return nil
}
