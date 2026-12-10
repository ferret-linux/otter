package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Daemon and overall states in a status.
const (
	StateStopped     = "stopped"
	StateStarting    = "starting"
	StateReady       = "ready"
	StateDegraded    = "degraded"
	StateUnreachable = "unreachable"
)

// TypeStatus is a status reply's type.
const TypeStatus = "status"

// Status is what otter daemon status reports: the overall state, each
// daemon's, and every scope with the latest error of those that failed.
type Status struct {
	Type    string     `json:"type,omitempty"`
	State   string     `json:"state"`
	Daemons []Instance `json:"daemons"`
	Scopes  []Scope    `json:"scopes"`
	Errors  []Error    `json:"errors"`
}

// Instance is one daemon and its state.
type Instance struct {
	Kind  string `json:"kind"`
	State string `json:"state"`
}

// ScopesState is a daemon's state from its scopes': starting while one is,
// degraded when one failed, ready otherwise.
func ScopesState(scopes []Scope) string {
	state := StateReady
	for _, scope := range scopes {
		switch scope.State {
		case ScopeStarting:
			return StateStarting
		case ScopeFailed:
			state = StateDegraded
		}
	}
	return state
}

// Running reports whether a daemon holds dir's lock, without taking it.
func Running(dir string) (bool, error) {
	lock, err := os.Open(filepath.Join(dir, lockFile))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open the daemon lock: %w", err)
	}
	defer lock.Close()
	// A shared lock is free unless a daemon holds the exclusive one; it is
	// released at once, and Listen retries past it.
	err = unix.Flock(int(lock.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("check the daemon lock: %w", err)
	}
	return false, nil
}
