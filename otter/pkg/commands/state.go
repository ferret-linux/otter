package commands

import "github.com/ferret-linux/otter/pkg/containermanager"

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

// engineStateOnly is the engine's view alone, without the ready check or
// operation locks.
func engineStateOnly(status string) string {
	state, _ := containermanager.ParseEngineStatus(status)
	return state
}
