//nolint:goconst // engine CLI arguments are spelled out where they are passed, like in each provider
package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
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
}

// provider is the per-engine surface the shared lifecycle helpers below use.
type provider interface {
	run(ctx context.Context, args []string, opts runOptions) (string, error)
	InspectContainer(ctx context.Context, containerName string) (*containermanager.InspectResult, error)
	Unpause(ctx context.Context, containerName string) error
	Name() string
	containerStatus(ctx context.Context, containerName string) (string, error)
	generateEnterCommand(
		ctx context.Context,
		containerName string,
		containerConfig *containermanager.InspectResult,
		additionalFlags []string,
		background bool,
		noWorkDir bool,
		cleanPath bool,
		emptyEnv bool,
		addEnv []string,
	) ([]string, error)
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
		err = os.RemoveAll(options.ContainerHome)
		if err != nil {
			return fmt.Errorf("error removing home directory %s: %w", options.ContainerHome, err)
		}
	}

	return nil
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
	bootStart := time.Now()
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

	command, err := m.generateEnterCommand(
		ctx,
		options.ContainerName,
		inspectResult,
		options.AdditionalFlags,
		options.Background,
		options.NoWorkDir,
		options.CleanPath,
		options.EmptyEnv,
		options.AddEnv,
	)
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
