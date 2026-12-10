package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/hoststate"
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
	inspect, err := lockTarget(ctx, c.containerManager, name)
	if err != nil {
		return err
	}

	locked, err := sweptLockState(ctx, c.containerManager, inspect, name)
	if err != nil {
		return err
	}
	if locked {
		return fmt.Errorf("'%s' %w", name, ErrAlreadyLocked)
	}

	if err := updateBoxRecord(ctx, c.containerManager, inspect, func(r *hoststate.Record) bool { r.Locked = true; return true }); err != nil {
		return fmt.Errorf("failed to lock '%s': %w", name, err)
	}

	if !jsonOutput {
		ui.DefaultLogger.Info("locked", "name", name)
	}
	return nil
}

// lockTarget inspects the box lock or unlock changes, from this command's
// sweep when it read the box.
func lockTarget(
	ctx context.Context, cm containermanager.ContainerManager, name string,
) (*containermanager.InspectResult, error) {
	inspect, err := sweptInspect(ctx, cm, name)
	if errors.Is(err, containermanager.ErrContainerNotFound) {
		return nil, fmt.Errorf("container '%s' not found", name)
	}
	if err != nil {
		return nil, fmt.Errorf("inspect '%s': %w", name, err)
	}
	return inspect, nil
}

// sweptLockState is whether the inspected box is locked, from the sweep's
// host record when this command's sweep read it. The same rule as
// sweptRead applies.
func sweptLockState(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult, name string,
) (bool, error) {
	record, err := sweptBoxRecord(ctx, cm, inspect, name)
	return record.Locked, err
}

// readLockState inspects the box and reads whether it is locked.
func readLockState(ctx context.Context, cm containermanager.ContainerManager, name string) (bool, error) {
	inspect, err := cm.InspectContainer(ctx, name)
	if err != nil {
		return false, fmt.Errorf("could not verify lock state for %q: %w", name, err)
	}
	return boxLocked(ctx, cm, inspect, name)
}

// boxLocked reads whether the inspected box is locked from its host record.
func boxLocked(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult, name string,
) (bool, error) {
	record, err := lockRecord(ctx, cm, inspect, name)
	return record.Locked, err
}

// sweptBoxRecord is the inspected box's host record, from this command's
// sweep when it read it. The same rule as sweptRead applies.
func sweptBoxRecord(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult, name string,
) (hoststate.Record, error) {
	if result, ok := swept(ctx, name); ok && result.record != nil {
		return *result.record, nil
	}
	return lockRecord(ctx, cm, inspect, name)
}

// lockRecord is readBoxRecord, whose failure leaves the lock state unknown.
func lockRecord(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult, name string,
) (hoststate.Record, error) {
	record, err := readBoxRecord(ctx, cm, inspect)
	if err != nil {
		return record, fmt.Errorf("could not verify lock state for %q: %w", name, err)
	}
	return record, nil
}
