package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

var ErrAlreadyLocked = errors.New("container is already locked")

type LockOptions struct {
	ContainerNames []string
	All            bool
	Rootful        bool
	JSON           bool
}

type LockCommand struct {
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
}

func NewLockCommand(cm containermanager.ContainerManager) *LockCommand {
	return &LockCommand{
		containerManager: cm,
		listCmd:          NewListCommand(cm),
	}
}

func (c *LockCommand) Execute(ctx context.Context, opts LockOptions) (*BatchResult, error) {
	return runLockLikeBatch(
		ctx,
		c.listCmd,
		c.containerManager,
		opts.ContainerNames,
		opts.All,
		opts.Rootful,
		opts.JSON,
		lockLikeBatchConfig{
			Action:         lockActionName,
			PastVerb:       "locked",
			BaseVerb:       lockActionName,
			SkipErr:        ErrAlreadyLocked,
			SkipStatusCode: StatusCodeLocked,
			SkipDetail:     "container is already locked",
			SkipLog:        "already locked, skipping",
			FailureLog:     "failed to lock",
			SuccessDetail:  "locked",
		},
		c.lockOne,
	)
}

func (c *LockCommand) lockOne(ctx context.Context, name string, jsonOutput bool) error {
	// A box the sweep read exists; it changes nothing before this read.
	if _, files := sweptRead(ctx, name); files == nil && !c.containerManager.Exists(ctx, name) {
		return fmt.Errorf("container '%s' not found", name)
	}

	locked, err := sweptLockState(ctx, c.containerManager, name)
	if err != nil {
		return err
	}
	if locked {
		return fmt.Errorf("'%s' %w", name, ErrAlreadyLocked)
	}

	if err := c.containerManager.WriteMarkers(ctx, name, containermanager.LockMarker(true)); err != nil {
		return fmt.Errorf("failed to lock '%s': %w", name, err)
	}

	if !jsonOutput {
		ui.DefaultLogger.Info("locked", "name", name)
	}
	return nil
}

// sweptLockState is readLockState from the sweep's markers when this
// command's sweep read them. The same rule as sweptRead applies.
func sweptLockState(ctx context.Context, cm containermanager.ContainerManager, name string) (bool, error) {
	if _, files := sweptRead(ctx, name); files != nil {
		return containermanager.Locked(files), nil
	}
	return readLockState(ctx, cm, name)
}

func readLockState(ctx context.Context, cm containermanager.ContainerManager, containerName string) (bool, error) {
	files, err := cm.ReadMarkers(ctx, containerName)
	if err != nil {
		return false, fmt.Errorf("could not verify lock state for %q: %w", containerName, err)
	}
	return containermanager.Locked(files), nil
}
