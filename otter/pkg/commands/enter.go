package commands

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/oplock"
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
	NoTTY           bool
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
	ctx, err := SweepBefore(ctx, c.containerManager, opts.ContainerName)
	if err != nil {
		return nil, err
	}
	inspectResult, err := sweptInspect(ctx, c.containerManager, opts.ContainerName)
	if err != nil {
		return nil, fmt.Errorf("container '%s' not found", opts.ContainerName)
	}
	// Another otter may be removing it (a sweep elsewhere found it due).
	if op, held := oplock.Current(inspectResult.Key(c.containerManager.Name())); held && op == containermanager.StateRemoving {
		return nil, fmt.Errorf("another otter is removing '%s'", opts.ContainerName)
	}
	if isBroken(ctx, c.containerManager, opts.ContainerName, inspectResult) {
		return nil, BrokenError(opts.ContainerName)
	}
	if inspectResult.ContainerStatus != containermanager.RunningStatus {
		if !opts.JSON {
			ui.DefaultLogger.Info("starting...", containerValue, opts.ContainerName)
		}
		if err := startContainer(ctx, c.containerManager, opts.ContainerName, inspectResult); err != nil {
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
		NoTTY:           opts.NoTTY,
		CleanPath:       opts.CleanPath,
		EmptyEnv:        opts.EmptyEnv,
		NoWorkDir:       opts.NoWorkDir,
	}

	if !opts.Background && !opts.JSON {
		ui.DefaultLogger.Info("entering...", containerValue, opts.ContainerName)
	}

	removed := false
	if result, _ := swept(ctx, opts.ContainerName); result.Ephemeral && !opts.Background {
		removed, err = c.enterEphemeral(ctx, NewSweeper(c.containerManager), cmdOpts, opts.JSON)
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

// enterEphemeral counts a foreground session even when its terminal closes or
// otter is terminated. Some engine clients leave their remote session running
// after SIGHUP or when ctx cancels the client process, so identify every
// foreground session by token and signal it before counting open sessions.
func (c *EnterCommand) enterEphemeral(
	ctx context.Context,
	sweeper *Sweeper,
	cmdOpts containermanager.EnterOptions,
	quiet bool,
) (bool, error) {
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(signals)
	done := make(chan struct{})
	handled := make(chan struct{})
	token := rand.Text()
	cmdOpts.AddEnv = append(cmdOpts.AddEnv, "OTTER_SESSION_TOKEN="+token)
	go c.forwardSessionSignal(ctx, signals, done, handled, cmdOpts.InspectResult, token)
	err := c.containerManager.Enter(ctx, cmdOpts)
	close(done)
	<-handled
	ended, endErr := sweeper.SessionEnded(context.WithoutCancel(ctx), cmdOpts.ContainerName, cmdOpts.InspectResult.Key(c.containerManager.Name()))
	if endErr != nil && !quiet {
		ui.DefaultLogger.Warn("could not count the session", containerValue, cmdOpts.ContainerName, "error", endErr)
	}
	return ended.Removed, err //nolint:wrapcheck // the caller wraps the session's error
}

func (c *EnterCommand) forwardSessionSignal(
	ctx context.Context, signals <-chan os.Signal, done <-chan struct{}, handled chan<- struct{},
	inspect *containermanager.InspectResult, token string,
) {
	defer close(handled)
	var received os.Signal
	select {
	case received = <-signals:
	case <-done:
		select {
		case received = <-signals:
		default:
			if ctx.Err() == nil {
				return
			}
			// main.go cancels ctx on SIGTERM/SIGINT and SIGKILLs the engine
			// client; terminate the orphaned remote session before sweeping.
			received = syscall.SIGTERM
		}
	}
	targetSig := syscall.SIGHUP
	if received == syscall.SIGTERM {
		targetSig = syscall.SIGTERM
	}
	if token == "" {
		return
	}
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	user := "root"
	if !inspect.UnshareGroups {
		if u := userenv.LoadUserEnvironment(signalCtx).User; u != "" {
			user = u
		}
	}
	_ = c.containerManager.SignalSession(signalCtx, inspect.ContainerID, user, token, targetSig)
}
