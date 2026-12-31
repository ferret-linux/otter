package commands

import (
	"context"
	"fmt"
	"os"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/oplock"
)

// BrokenError is the one message otter gives for a broken container: its
// first-time setup failed, so it can never become usable.
func BrokenError(name string) error {
	return &BrokenBoxError{Name: name}
}

// BrokenBoxError is a box whose first-time setup failed.
type BrokenBoxError struct {
	Name string
}

func (e *BrokenBoxError) Error() string {
	return fmt.Sprintf(
		"container '%s' is broken: its first-time setup failed; remove and recreate it (see 'otter journal %s')",
		e.Name, e.Name,
	)
}

// brokenByExit reports a stopped container whose last exit was otter-init's
// reserved broken status.
func brokenByExit(inspect *containermanager.InspectResult) bool {
	state, _ := containermanager.ParseEngineStatus(inspect.ContainerStatus)
	return state == containermanager.StateStopped && inspect.ContainerExitCode == containermanager.BrokenExitCode
}

// brokenMarkerPath is written by otter-init when setup fails.
const brokenMarkerPath = "/usr/lib/otter/container.borked"

// isBroken reports a broken container: stopped with the reserved exit code,
// or running with otter-init's broken marker.
func isBroken(ctx context.Context, cm containermanager.ContainerManager, name string, inspect *containermanager.InspectResult) bool {
	if brokenByExit(inspect) {
		return true
	}
	if inspect.ContainerStatus != containermanager.RunningStatus {
		return false
	}
	exists, err := cm.FileExistsInContainer(ctx, name, brokenMarkerPath)
	return err == nil && exists
}

// startContainer starts a container, reporting a broken one with
// BrokenError instead of the engine's or the setup watcher's wording:
// before starting when its last exit already says so, and after a failed
// start when otter-init has just found or recorded the broken marker.
// inspect is a read of the box the caller has just made, nil to read it
// here; a caller that has changed the box since its read passes nil.
func startContainer(
	ctx context.Context, cm containermanager.ContainerManager, name string, inspect *containermanager.InspectResult,
) error {
	if inspect == nil {
		inspect, _ = cm.InspectContainer(ctx, name)
	}
	if inspect != nil {
		if isBroken(ctx, cm, name, inspect) {
			return BrokenError(name)
		}
		// A quick start copying markers holds the lock; let it finish.
		if err := oplock.Wait(ctx, inspect.Key(cm.Name())); err != nil {
			return fmt.Errorf("cannot start container '%s': %w", name, err)
		}
		if err := containermanager.CheckHomeAnchor(inspect); err != nil {
			return fmt.Errorf("cannot start container '%s': %w", name, err)
		}
	}
	// The hold directory is mounted into every container; the engine
	// refuses to start one whose mount source is gone.
	holdDir := containermanager.HoldDir(userenv.LoadTargetUserEnvironment(ctx).Home)
	//nolint:gosec // 0755: mounted read-only into containers
	if err := os.MkdirAll(holdDir, 0o755); err != nil {
		return fmt.Errorf("create hold directory: %w", err)
	}
	if err := cm.Start(ctx, name); err != nil {
		if after, inspectErr := cm.InspectContainer(ctx, name); inspectErr == nil && isBroken(ctx, cm, name, after) {
			return BrokenError(name)
		}
		return fmt.Errorf("failed to start container '%s': %w", name, err)
	}
	return nil
}
