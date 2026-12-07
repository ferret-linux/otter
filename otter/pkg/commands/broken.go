package commands

import (
	"context"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

// BrokenError is the one message otter gives for a broken container: its
// first-time setup failed, so it can never become usable.
func BrokenError(name string) error {
	return fmt.Errorf(
		"container '%s' is broken: its first-time setup failed; remove and recreate it (see 'otter journal %s')",
		name, name,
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
func startContainer(ctx context.Context, cm containermanager.ContainerManager, name string) error {
	if inspect, err := cm.InspectContainer(ctx, name); err == nil && isBroken(ctx, cm, name, inspect) {
		return BrokenError(name)
	}
	if err := cm.Start(ctx, name); err != nil {
		if inspect, inspectErr := cm.InspectContainer(ctx, name); inspectErr == nil && isBroken(ctx, cm, name, inspect) {
			return BrokenError(name)
		}
		return fmt.Errorf("failed to start container '%s': %w", name, err)
	}
	return nil
}
