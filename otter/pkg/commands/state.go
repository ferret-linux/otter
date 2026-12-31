package commands

import (
	"context"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/oplock"
)

// ResolveState turns what otter can observe about a container into one of
// the nine states. Precedence: an otter operation in progress (op, while a
// live process holds its lock) wins; then the reserved broken exit code;
// then, for a running container, the in-container setup markers. ready is
// only called for running containers and reports whether setup finished and
// whether the container is marked broken.
func ResolveState(engineState string, exitCode int, op string, opHeld bool, ready func() (setupDone, borked bool)) string {
	if opHeld && op != "" {
		return op
	}
	switch engineState {
	case containermanager.StateStopped:
		if exitCode == containermanager.BrokenExitCode {
			return containermanager.StateBroken
		}
		return containermanager.StateStopped
	case containermanager.StateRunning:
		setupDone, borked := ready()
		switch {
		case borked:
			return containermanager.StateBroken
		case !setupDone:
			return containermanager.StateStarting
		default:
			return containermanager.StateRunning
		}
	default:
		return engineState
	}
}

// readyConcurrency bounds the in-container setup checks list runs at once.
const readyConcurrency = 8

// readyCheck reports whether a running container finished its first-time
// setup, and whether otter-init marked it broken. The broken marker is only
// probed when setup is not done, since IsSetupDone already requires it to be
// absent.
func readyCheck(ctx context.Context, cm containermanager.ContainerManager, name string) (bool, bool) {
	if cm.IsSetupDone(ctx, name) {
		return true, false
	}
	borked, err := cm.FileExistsInContainer(ctx, name, brokenMarkerPath)
	return false, err == nil && borked
}

// ResolveListStates resolves the state of every container, keyed by ID. The
// in-container setup checks run only for running containers, in parallel:
// each is an independent read.
func ResolveListStates(
	ctx context.Context,
	cm containermanager.ContainerManager,
	containers []containermanager.Container,
) map[string]string {
	states := make(map[string]string, len(containers))
	var mu sync.Mutex
	var group errgroup.Group
	group.SetLimit(readyConcurrency)
	for _, c := range containers {
		engineState, exitCode := containermanager.ParseEngineStatus(c.Status)
		op, held := oplock.Current(c.Key(cm.Name()))
		if held || engineState != containermanager.StateRunning {
			mu.Lock()
			states[c.ID] = ResolveState(engineState, exitCode, op, held, nil)
			mu.Unlock()
			continue
		}
		group.Go(func() error {
			setupDone, borked := readyCheck(ctx, cm, c.Name)
			state := ResolveState(engineState, exitCode, "", false, func() (bool, bool) { return setupDone, borked })
			mu.Lock()
			states[c.ID] = state
			mu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	return states
}

// resolveInspectState resolves one inspected container's state, an otter
// operation in progress included.
func resolveInspectState(
	ctx context.Context,
	cm containermanager.ContainerManager,
	name string,
	inspect *containermanager.InspectResult,
) string {
	if op, held := oplock.Current(inspect.Key(cm.Name())); held && op != "" {
		return op
	}
	return inspectedState(ctx, cm, name, inspect)
}

// inspectedState is an inspected container's state as list resolves it,
// before any operation lock counts.
func inspectedState(
	ctx context.Context,
	cm containermanager.ContainerManager,
	name string,
	inspect *containermanager.InspectResult,
) string {
	engineState, exitCode := containermanager.ParseEngineStatus(inspect.ContainerStatus)
	if engineState == containermanager.StateStopped {
		exitCode = inspect.ContainerExitCode
	}
	return ResolveState(engineState, exitCode, "", false, func() (bool, bool) { return readyCheck(ctx, cm, name) })
}

// holdOperation marks op (restarting or removing) on the box until the
// returned release runs, so list and inspect report it, and returns the
// context the operation runs in. It waits while another flow runs an
// operation on the same box. Best effort: if the lock cannot be taken, the
// operation still runs, only unmarked.
func holdOperation(ctx context.Context, key containermanager.BoxKey, op string) (context.Context, func()) {
	held, release, err := oplock.Hold(ctx, key, op)
	if err != nil {
		return ctx, func() {}
	}
	return held, release
}
