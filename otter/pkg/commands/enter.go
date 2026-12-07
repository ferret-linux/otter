package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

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

func (c *EnterCommand) Execute(ctx context.Context, opts EnterOptions) (*EnterResult, error) {
	if strings.Contains(opts.ContainerName, ",") {
		return nil, errors.New("enter only accepts a single container name")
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
	if !c.containerManager.IsSetupDone(ctx, opts.ContainerName) {
		return nil, fmt.Errorf("container '%s' is initializing, please wait", opts.ContainerName)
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

	err = c.containerManager.Enter(ctx, cmdOpts)
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && !opts.Background && exitErr.ExitCode() > 0 {
			return nil, &EnterCommandExitError{Code: exitErr.ExitCode()}
		}
		return nil, fmt.Errorf("failed to enter the container: %w", err)
	}

	if !opts.Background && !opts.JSON {
		// stderr, like the log line: stdout belongs to the entered command.
		fmt.Fprintln(os.Stderr)
		ui.DefaultLogger.Info("container still running — use 'otter stop' to stop it", containerValue, opts.ContainerName)
	}

	return &EnterResult{}, nil
}
