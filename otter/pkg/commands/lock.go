package commands

import (
	"context"
	"errors"
	"fmt"
	"os"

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
	if !c.containerManager.Exists(ctx, name) {
		return fmt.Errorf("container '%s' not found", name)
	}

	locked, err := readLockState(ctx, c.containerManager, name)
	if err != nil {
		return err
	}
	if locked {
		return fmt.Errorf("'%s' %w", name, ErrAlreadyLocked)
	}

	f, err := os.CreateTemp("", "otter-lock-*")
	if err != nil {
		return fmt.Errorf("failed to create lock file: %w", err)
	}
	defer os.Remove(f.Name())
	if err := f.Close(); err != nil {
		return fmt.Errorf("failed to close temp lock file: %w", err)
	}

	if err := c.containerManager.WriteToContainer(ctx, name, f.Name(), lockFilePath); err != nil {
		return fmt.Errorf("failed to write lock file into '%s': %w", name, err)
	}

	if !jsonOutput {
		ui.DefaultLogger.Info("locked", "name", name)
	}
	return nil
}

func readLockState(ctx context.Context, cm containermanager.ContainerManager, containerName string) (bool, error) {
	locked, err := cm.FileExistsInContainer(ctx, containerName, lockFilePath)
	if err != nil {
		return false, fmt.Errorf("could not verify lock state for %q: %w", containerName, err)
	}
	return locked, nil
}
