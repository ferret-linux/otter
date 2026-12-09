//nolint:goconst // engine CLI arguments are spelled out where they are passed, like in each provider
package providers

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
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
	// homeLayerTimeout bounds CheckHomeLayer; zero means
	// defaultHomeLayerTimeout.
	homeLayerTimeout time.Duration
}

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
	if e.root {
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

func (e *engine) Commit(ctx context.Context, containerID string, tag string) error {
	_, err := e.run(ctx, []string{"container", "commit", containerID, tag}, runOptions{})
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
	exists, err := containermanager.ProbeFileExistsInContainer(ctx, e.binary, e.root, e.sudoCommand, containerName, path)
	if err != nil {
		return false, fmt.Errorf("docker file probe: %w", err)
	}
	return exists, nil
}

func (e *engine) OpenSessions(ctx context.Context, containerName string) (int, error) {
	out, err := e.run(ctx, []string{"exec", "--user", "root", containerName, "sh", "-c",
		containermanager.OpenSessionsScript}, runOptions{})
	if err != nil {
		return 0, fmt.Errorf("count the sessions in '%s': %w", containerName, err)
	}
	n, err := containermanager.ParseOpenSessions(out)
	if err != nil {
		return 0, fmt.Errorf("count the sessions in '%s': %w", containerName, err)
	}
	return n, nil
}

// signalSessionScript looks up a single live session by the token its launcher
// wrote alongside its pid in SessionsDir, sends the requested signal, and
// waits until the process is gone. On TERM it escalates to KILL if the session
// ignores termination. The exec uses the same user as the session launcher.
const signalSessionScript = `for file in "` + containermanager.SessionsDir + `"/*; do
	pid=${file##*/}
	case "$pid" in ''|0*|*[!0-9]*) continue ;; esac
	[ -f "$file" ] && [ ! -L "$file" ] || continue
	IFS= read -r token < "$file" || continue
	[ "$token" = "$1" ] || continue
	kill -"$2" "$pid" 2>/dev/null || { [ -d "/proc/$pid" ] || rm -f "$file"; exit 0; }
	tries=0
	while [ "$tries" -lt 20 ] && [ -d "/proc/$pid" ]; do
		if [ "$2" = "TERM" ] && [ "$tries" -eq 10 ]; then
			kill -KILL "$pid" 2>/dev/null || :
		fi
		sleep 0.1 || break
		tries=$((tries+1))
	done
	[ -d "/proc/$pid" ] || rm -f "$file"
	break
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

func (e *engine) SignalSession(ctx context.Context, containerID, user, token string, sig syscall.Signal) error {
	sigName, err := sessionSignalName(sig)
	if err != nil {
		return err
	}
	_, err = e.run(ctx, []string{
		"exec", "--user", user, containerID, "sh", "-c", signalSessionScript, "otter-signal", token, sigName,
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
	out, err := e.run(ctx, []string{"image", "ls", "--no-trunc", "--format", "json"}, runOptions{})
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
	if e.root {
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
	if e.root {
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
		if e.root {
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
	inspectResult, err := m.InspectContainer(ctx, containerName)
	if err != nil {
		if errors.Is(err, containermanager.ErrContainerNotFound) {
			return fmt.Errorf("container '%s' not found", containerName)
		}
		return fmt.Errorf("failed to inspect container '%s': %w", containerName, err)
	}
	if inspectResult.ContainerStatus == containermanager.RunningStatus {
		ui.DefaultLogger.Info("container is already running", "container", containerName)
		return nil
	}
	if inspectResult.ContainerStatus == containermanager.PausedStatus {
		return m.Unpause(ctx, containerName) //nolint:wrapcheck // Unpause names the container in its error
	}

	progress := ui.NewProgress(os.Stderr)
	bootStart := readyBootTime()
	logTimestamp := bootStart.UTC().Format(time.RFC3339Nano)

	_, err = m.run(ctx, []string{"start", containerName}, runOptions{})
	if err != nil {
		return err
	}

	inspectResult, err = m.InspectContainer(ctx, containerName)
	if err != nil || inspectResult.ContainerStatus != containermanager.RunningStatus {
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
				result, err := m.InspectContainer(ctx, name)
				return err == nil && result.ContainerStatus == containermanager.RunningStatus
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

	command, err := enterCommand(ctx, inspectResult, options, m.execDetachKeys())
	if err != nil {
		return err
	}

	user := userenv.LoadUserEnvironment(ctx).User
	commandArgs := containermanager.BuildCommandArgs(options.CustomCommand, user, !options.Background && ttyutil.IsTTY(), inspectResult.UnshareGroups)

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
	detachKeys bool,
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

	// Allocate a TTY only when stdin and stdout are terminals.
	if !opts.Background && ttyutil.IsTTY() {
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
