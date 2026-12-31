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

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/oplock"
	"github.com/reynard-linux/otter/pkg/ui"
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

	inspectResult, err := c.containerManager.InspectContainer(ctx, opts.ContainerName)
	if err != nil {
		return nil, fmt.Errorf("container '%s' not found", opts.ContainerName)
	}
	// Another otter may be removing it (the user daemon found it due).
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

	removed, err := c.enterSession(ctx, NewSweeper(c.containerManager), cmdOpts, opts.JSON)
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

// enterSession runs a session the box admits first, so it counts toward
// the box's policy and protects it while open, and settles the box's
// sessions when it returns; an ephemeral box's policy is then applied by
// the user daemon, and enterSession reports whether it removed the box.
// A box that can't admit the session refuses it when ephemeral, and runs
// it uncounted otherwise. Some engine clients leave their remote session
// running after SIGHUP or when ctx cancels the client process, so a
// foreground session is signalled through its helper before it is
// counted.
func (c *EnterCommand) enterSession(
	ctx context.Context,
	sweeper *Sweeper,
	cmdOpts containermanager.EnterOptions,
	quiet bool,
) (bool, error) {
	token := rand.Text()
	if ephemeralBox, err := admitSession(ctx, c.containerManager, cmdOpts.InspectResult, token); err != nil {
		if ephemeralBox {
			return false, fmt.Errorf("could not admit the session into '%s': %w", cmdOpts.ContainerName, err)
		}
		if !quiet {
			ui.DefaultLogger.Warn("the session will not be counted", containerValue, cmdOpts.ContainerName, "error", err)
		}
		return false, c.containerManager.Enter(ctx, cmdOpts) //nolint:wrapcheck // the caller wraps the session's error
	}
	cmdOpts.AddEnv = append(cmdOpts.AddEnv, "OTTER_SESSION_TOKEN="+token)
	foreground := !cmdOpts.Background
	var err error
	if foreground {
		signals := make(chan os.Signal, 2)
		signal.Notify(signals, syscall.SIGHUP, syscall.SIGTERM)
		defer signal.Stop(signals)
		done := make(chan struct{})
		handled := make(chan struct{})
		go c.forwardSessionSignal(ctx, signals, done, handled, cmdOpts.InspectResult, token)
		err = c.containerManager.Enter(ctx, cmdOpts)
		close(done)
		<-handled
	} else {
		err = c.containerManager.Enter(ctx, cmdOpts)
	}
	ctx = context.WithoutCancel(ctx)
	key := cmdOpts.InspectResult.Key(c.containerManager.Name())
	ephemeralBox, endErr := sweeper.SessionEnded(ctx, cmdOpts.ContainerName, key, token, foreground)
	if endErr != nil && !quiet {
		ui.DefaultLogger.Warn("could not count the session", containerValue, cmdOpts.ContainerName, "error", endErr)
	}
	removed := ephemeralBox && passAfterSession(ctx, cmdOpts.ContainerName, key, quiet)
	return removed, err //nolint:wrapcheck // the caller wraps the session's error
}

// passAfterSession asks the user daemon to apply the policies now that a
// session in the box key names has ended, and reports whether it removed
// the box. Without the daemon the policy waits for it.
func passAfterSession(ctx context.Context, name string, key containermanager.BoxKey, quiet bool) bool {
	reply, err := requestUserPass(ctx)
	if err != nil {
		if !quiet {
			ui.DefaultLogger.Warn("its removal policy waits for the user daemon", containerValue, name,
				"error", withDaemonHint(err))
		}
		return false
	}
	for _, row := range reply.Results {
		if row.Name == name && row.Manager == key.Manager && row.Rootful == key.Rootful && row.Action == SweepRemoved {
			fmt.Fprintf(os.Stderr, "%s removed: %s\n", name, row.Reason)
			return true
		}
	}
	return false
}

// admitSession reserves token for a session in the inspected box, after
// settling the sessions it holds, and reports whether the box is
// ephemeral, as far as its host record could be read.
func admitSession(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult, token string,
) (bool, error) {
	now := time.Now()
	ephemeralBox := false
	err := settleBoxSessions(ctx, cm, inspect, now, settle{revoke: stale(now)}, func(r *hoststate.Record) (bool, error) {
		ephemeralBox = r.Ephemeral != nil
		err := r.Admit(token, now)
		if errors.Is(err, hoststate.ErrTooManySessions) {
			// Sessions whose helper died without a receipt fill the record
			// until a probe sees them gone.
			if _, err := completeGone(ctx, cm, inspect, r, now); err != nil {
				return true, err
			}
			err = r.Admit(token, now)
		}
		return err == nil, err //nolint:wrapcheck // worded by hoststate
	})
	return ephemeralBox, err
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
	signalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	start, ok := sessionStart(signalCtx, inspect, token)
	if !ok {
		return
	}
	user := "root"
	if !inspect.UnshareGroups {
		if u := userenv.LoadUserEnvironment(signalCtx).User; u != "" {
			user = u
		}
	}
	_ = c.containerManager.SignalSession(signalCtx, inspect.ContainerID, user, start.PID, start.StartTicks, targetSig)
}

// sessionStart is the start receipt of the session token, to signal it. A
// session that has not started yet is revoked instead, so it never does.
func sessionStart(
	ctx context.Context, inspect *containermanager.InspectResult, token string,
) (hoststate.StartReceipt, bool) {
	dir, err := receiptDirOf(ctx, inspect)
	if err != nil {
		return hoststate.StartReceipt{}, false
	}
	if revoked, err := hoststate.Revoke(dir, token); revoked || err != nil {
		return hoststate.StartReceipt{}, false
	}
	receipts, err := hoststate.ReadReceipts(dir)
	start, ok := receipts.Starts[token]
	return start, err == nil && ok && !start.Revoked
}
