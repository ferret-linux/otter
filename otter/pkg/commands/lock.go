package commands

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ui"
)

const lockFilePath = "/usr/lib/otter/container.lock"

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

//nolint:dupl // lock and unlock share the same batch envelope plumbing
func (c *LockCommand) Execute(ctx context.Context, opts LockOptions) (*BatchResult, error) {
	containerNames, err := resolveContainerNames(ctx, c.listCmd, opts.ContainerNames, opts.All)
	if err != nil {
		return nil, err
	}

	outcome := runBatchWithResults(ctx, containerNames, func(ctx context.Context, name string) (bool, ActionResult, error) {
		result := batchActionResult(name, "lock", c.containerManager, opts.Rootful)
		if err := c.lockOne(ctx, name, opts.JSON); err != nil {
			if errors.Is(err, ErrAlreadyLocked) {
				result.Status = ActionSkipped
				result.StatusCode = StatusCodeLocked
				result.Detail = "container is already locked"
				if !opts.JSON {
					ui.DefaultLogger.Warn("already locked, skipping", "name", name)
				}
				return true, result, nil
			}
			result.Status = ActionFailed
			result.StatusCode = StatusCodeManagerError
			result.Detail = SanitizeDetail(err.Error())
			if !opts.JSON {
				ui.DefaultLogger.Error("failed to lock", "name", name, "err", err)
			}
			return false, result, err
		}
		result.Status = ActionChanged
		result.Detail = "locked"
		return false, result, nil
	})

	if opts.JSON {
		return &BatchResult{Results: outcome.Results}, nil
	}
	return &BatchResult{Results: outcome.Results}, summarizeBatch(outcome, batchSummaryConfig{
		PastVerb: "locked",
		BaseVerb: "lock",
	})
}

func (c *LockCommand) lockOne(ctx context.Context, name string, jsonOutput bool) error {
	if !c.containerManager.Exists(ctx, name) {
		return fmt.Errorf("container '%s' not found", name)
	}

	if isLocked(ctx, c.containerManager, name) {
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

// isLocked checks whether a container has a lock file present.
// Shared by lock, unlock, remove, and upgrade.
func isLocked(ctx context.Context, cm containermanager.ContainerManager, containerName string) bool {
	tmp, err := os.CreateTemp("", "otter-lockcheck-*")
	if err != nil {
		return false
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Close(); err != nil {
		return false
	}

	return cm.CopyFromContainer(ctx, containerName, lockFilePath, tmp.Name()) == nil
}
