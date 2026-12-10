package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/hoststate"
	"github.com/ferret-linux/otter/pkg/ui"
)

var ErrNotLocked = errors.New("container is not locked")

type UnlockOptions struct {
	ContainerNames []string
	All            bool
	Rootful        bool
	JSON           bool
}

type UnlockCommand struct {
	containerManager containermanager.ContainerManager
	listCmd          *ListCommand
}

func NewUnlockCommand(cm containermanager.ContainerManager) *UnlockCommand {
	return &UnlockCommand{
		containerManager: cm,
		listCmd:          NewListCommand(cm),
	}
}

func (c *UnlockCommand) Execute(ctx context.Context, opts UnlockOptions) (*BatchResult, error) {
	return runLockLikeBatch(
		ctx,
		c.listCmd,
		c.containerManager,
		opts.ContainerNames,
		opts.All,
		opts.Rootful,
		opts.JSON,
		lockLikeBatchConfig{
			Action:         "unlock",
			PastVerb:       "unlocked",
			BaseVerb:       "unlock",
			SkipErr:        ErrNotLocked,
			SkipStatusCode: StatusCodeInvalidState,
			SkipDetail:     "container is not locked",
			SkipLog:        "already unlocked, skipping",
			FailureLog:     "failed to unlock",
			SuccessDetail:  "unlocked",
		},
		c.unlockOne,
	)
}

func (c *UnlockCommand) unlockOne(ctx context.Context, name string, jsonOutput bool) error {
	inspect, err := lockTarget(ctx, c.containerManager, name)
	if err != nil {
		return err
	}

	locked, err := sweptLockState(ctx, c.containerManager, inspect, name)
	if err != nil {
		return err
	}
	if !locked {
		return fmt.Errorf("'%s' %w", name, ErrNotLocked)
	}

	if err := updateBoxRecord(ctx, c.containerManager, inspect, func(r *hoststate.Record) bool { r.Locked = false; return true }); err != nil {
		return fmt.Errorf("failed to unlock '%s': %w", name, err)
	}

	if !jsonOutput {
		ui.DefaultLogger.Info("unlocked", "name", name)
	}
	return nil
}
