package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

type EnterResult struct{}

// EnterCommandExitError reports that the command run by a foreground enter
// exited non-zero. The command has already reported its own failure on the
// terminal, so `otter enter` exits with Code instead of adding a message.
type EnterCommandExitError struct {
	Code int
}

func (e *EnterCommandExitError) Error() string {
	return fmt.Sprintf("command in the container exited with status %d", e.Code)
}

type EnterOptions struct {
	ContainerName   string
	AdditionalFlags []string
	CustomCommand   []string
	AddEnv          []string
	Background      bool
	CleanPath       bool
	EmptyEnv        bool
	NoWorkDir       bool
	// Wait waits for a container that is still running its first-time
	// setup instead of refusing to enter it.
	Wait bool
	// JSON suppresses human log output when assemble wraps enter.
	JSON bool
}

type EnterCommand struct {
	containerManager containermanager.ContainerManager
}

func NewEnterCommand(
	cm containermanager.ContainerManager,
) *EnterCommand {
	return &EnterCommand{
		containerManager: cm,
	}
}

// awaitSetup returns once the running container has finished its
// first-time setup. Without wait, a container still setting up is refused.
func (c *EnterCommand) awaitSetup(ctx context.Context, name string, wait bool) error {
	if c.containerManager.IsSetupDone(ctx, name) {
		return nil
	}
	if !wait {
		return fmt.Errorf("container '%s' is initializing, please wait", name)
	}
	if err := c.containerManager.WaitForSetup(ctx, name); err != nil {
		// A setup that fails while we wait leaves the container broken.
		if after, inspectErr := c.containerManager.InspectContainer(ctx, name); inspectErr == nil &&
			isBroken(ctx, c.containerManager, name, after) {
			return BrokenError(name)
		}
		return fmt.Errorf("failed while waiting for '%s' to finish setup: %w", name, err)
	}
	return nil
}

func (c *EnterCommand) Execute(ctx context.Context, opts EnterOptions) (*EnterResult, error) {
	if strings.Contains(opts.ContainerName, ",") {
		return nil, errors.New("enter only accepts a single container name")
	}

	// A box whose policy is due is removed instead of entered.
	sweeper := NewSweeper(c.containerManager)
	swept, err := sweeper.One(ctx, opts.ContainerName)
	if err != nil {
		return nil, err
	}
	if swept.Removed {
		return nil, &RemovedError{Name: opts.ContainerName, Reason: swept.Reason}
	}

	inspectResult, err := c.containerManager.InspectContainer(ctx, opts.ContainerName)
	if err != nil {
		return nil, fmt.Errorf("container '%s' not found", opts.ContainerName)
	}
	if isBroken(ctx, c.containerManager, opts.ContainerName, inspectResult) {
		return nil, BrokenError(opts.ContainerName)
	}
	if inspectResult.ContainerStatus != containermanager.RunningStatus {
		if !opts.JSON {
			ui.DefaultLogger.Info("starting...", containerValue, opts.ContainerName)
		}
		if err := startContainer(ctx, c.containerManager, opts.ContainerName); err != nil {
			return nil, err
		}
		inspectResult.ContainerStatus = containermanager.RunningStatus
	}
	if err := c.awaitSetup(ctx, opts.ContainerName, opts.Wait); err != nil {
		return nil, err
	}
	if err := c.containerManager.CheckHomeLayer(ctx, opts.ContainerName); err != nil {
		return nil, fmt.Errorf("cannot enter '%s': %w", opts.ContainerName, err)
	}

	cmdOpts := containermanager.EnterOptions{
		ContainerName:   opts.ContainerName,
		InspectResult:   inspectResult,
		AdditionalFlags: opts.AdditionalFlags,
		CustomCommand:   opts.CustomCommand,
		AddEnv:          opts.AddEnv,
		Background:      opts.Background,
		CleanPath:       opts.CleanPath,
		EmptyEnv:        opts.EmptyEnv,
		NoWorkDir:       opts.NoWorkDir,
	}

	if !opts.Background && !opts.JSON {
		ui.DefaultLogger.Info("entering...", containerValue, opts.ContainerName)
	}

	removed := false
	if swept.Ephemeral && !opts.Background {
		removed, err = c.enterEphemeral(ctx, sweeper, cmdOpts, opts.JSON)
	} else {
		err = c.containerManager.Enter(ctx, cmdOpts)
	}
	// A removed box's removal was reported; there is no box left to mention.
	return finishEnter(err, opts.ContainerName, opts.Background, opts.JSON || removed)
}

// finishEnter turns the session's end into enter's result.
func finishEnter(err error, name string, background, quiet bool) (*EnterResult, error) {
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && !background && exitErr.ExitCode() > 0 {
			return nil, &EnterCommandExitError{Code: exitErr.ExitCode()}
		}
		return nil, fmt.Errorf("failed to enter the container: %w", err)
	}
	if !background && !quiet {
		// stderr, like the log line: stdout belongs to the entered command.
		fmt.Fprintln(os.Stderr)
		ui.DefaultLogger.Info("container still running — use 'otter stop' to stop it", containerValue, name)
	}
	return &EnterResult{}, nil
}

// enterEphemeral runs a session in an ephemeral box and counts it when it
// ends, even if the terminal closes (SIGHUP) or otter is asked to stop
// (SIGTERM): otter outlives the signal and waits. A shell ends with its
// terminal; a command that never reads it runs on to its end, as under
// nohup, and the policy applies then. A background session runs on
// detached; a sweep catches its end.
func (c *EnterCommand) enterEphemeral(
	ctx context.Context,
	sweeper *Sweeper,
	cmdOpts containermanager.EnterOptions,
	quiet bool,
) (bool, error) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(signals)
	err := c.containerManager.Enter(ctx, cmdOpts)
	ended, endErr := sweeper.SessionEnded(context.WithoutCancel(ctx), cmdOpts.ContainerName, cmdOpts.InspectResult.ContainerID)
	if endErr != nil && !quiet {
		ui.DefaultLogger.Warn("could not count the session", containerValue, cmdOpts.ContainerName, "error", endErr)
	}
	return ended.Removed, err //nolint:wrapcheck // the caller wraps the session's error
}
