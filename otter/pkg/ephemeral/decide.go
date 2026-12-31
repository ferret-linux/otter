package ephemeral

import (
	"fmt"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// Facts are what the removal decision reads about a box besides its state.
type Facts struct {
	// State is the box's state (containermanager.State*).
	State string
	// Sessions is how many sessions are open in it.
	Sessions int
	// SetUp is true once the box has finished its first-time setup.
	SetUp  bool
	Locked bool
	// BootID is the host's boot id now.
	BootID string
	Now    time.Time
}

// Decide reports whether an ephemeral box is due for removal, and why.
// A locked box, one another otter is changing, one in use or still
// setting up, is never due; one whose first setup failed always is. A
// box that broke on a later boot (a failed upgrade) is kept: its home may
// hold work.
func Decide(m State, f Facts) (bool, string) {
	if f.Locked {
		return false, ""
	}
	if f.State == containermanager.StateBroken {
		if !f.SetUp {
			return true, "its first-time setup failed"
		}
		return false, ""
	}
	if !unused(f) {
		return false, ""
	}
	switch m.Policy.Kind {
	case KindExit:
		if m.Runs >= 1 {
			return true, "its last session ended"
		}
	case KindRuns:
		if m.Runs >= m.Policy.Runs {
			return true, fmt.Sprintf("%d of %d runs done", m.Runs, m.Policy.Runs)
		}
	case KindStop:
		if f.State == containermanager.StateStopped {
			return true, "it stopped"
		}
	case KindBoot:
		if f.BootID != "" && f.BootID != m.BootID {
			return true, "the host rebooted"
		}
	case KindIdle:
		if since := idleSince(m); !since.IsZero() && f.Now.Sub(since) >= m.Policy.Idle {
			return true, "idle for " + FormatDuration(m.Policy.Idle)
		}
	}
	return false, ""
}

// unused reports whether a box is at rest with no session open: not
// paused (its sessions are still open), and not being started, stopped,
// copied or removed by another otter.
func unused(f Facts) bool {
	switch f.State {
	case containermanager.StateRunning, containermanager.StateStopped, containermanager.StateCreated:
		return f.Sessions == 0
	}
	return false
}

// NextDue is when the clock alone makes a box Decide keeps due: an idle
// box's deadline. It is zero when only an event can make the box due.
func NextDue(m State, f Facts) time.Time {
	if m.Policy.Kind != KindIdle || f.Locked || !unused(f) {
		return time.Time{}
	}
	return idleSince(m).Add(m.Policy.Idle)
}

func idleSince(m State) time.Time {
	if !m.LastSessionEnd.IsZero() {
		return m.LastSessionEnd
	}
	return m.Created
}

// Progress says how far a box is toward its removal: 2/5 runs, idle 3h of
// 2d, until reboot.
func Progress(m State, f Facts) string {
	if f.Locked {
		return "paused: locked"
	}
	if f.Sessions > 0 {
		if f.Sessions == 1 {
			return "1 open session"
		}
		return fmt.Sprintf("%d open sessions", f.Sessions)
	}
	switch m.Policy.Kind {
	case KindRuns:
		return fmt.Sprintf("%d/%d runs", m.Runs, m.Policy.Runs)
	case KindStop:
		return "until stopped"
	case KindBoot:
		return "until reboot"
	case KindIdle:
		idle := max(f.Now.Sub(idleSince(m)), 0).Truncate(time.Minute)
		return fmt.Sprintf("idle %s of %s", FormatDuration(idle), FormatDuration(m.Policy.Idle))
	}
	return "no open session"
}
