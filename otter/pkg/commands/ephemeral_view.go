package commands

import (
	"context"
	"strconv"
	"time"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ephemeral"
	"github.com/ferret-linux/otter/pkg/hoststate"
)

// ephemeralSuffix follows an ephemeral box's name in list, before its
// policy.
const ephemeralSuffix = " ⧗ "

// ephemeralTimeLayout shows an ephemeral box's times in inspect.
const ephemeralTimeLayout = "2006-01-02 15:04:05"

// EphemeralInfo is an ephemeral box's state, as list --json and
// inspect --json show it.
type EphemeralInfo struct {
	Policy         string  `json:"policy"`
	Created        string  `json:"created"`
	Runs           int     `json:"runs"`
	LastSessionEnd *string `json:"last_session_end"`
	LockedPause    bool    `json:"locked_pause"`
}

func newEphemeralInfo(m ephemeral.State, locked bool) *EphemeralInfo {
	info := &EphemeralInfo{
		Policy:      m.Policy.String(),
		Created:     m.Created.Format(time.RFC3339),
		Runs:        m.Runs,
		LockedPause: locked,
	}
	if !m.LastSessionEnd.IsZero() {
		end := m.LastSessionEnd.Format(time.RFC3339)
		info.LastSessionEnd = &end
	}
	return info
}

// inspectEphemeralFacts reads what inspect needs to judge a box's policy;
// sessions are counted only for a running ephemeral box.
func inspectEphemeralFacts(
	ctx context.Context, cm containermanager.ContainerManager, name string,
	m *ephemeral.State, state string, locked bool,
) ephemeral.Facts {
	facts := ephemeral.Facts{State: state, Locked: locked, BootID: hoststate.BootID(), Now: time.Now()}
	if state == containermanager.StateRunning && m != nil {
		if sessions, err := cm.OpenSessions(ctx, name); err == nil {
			facts.Sessions = sessions
		}
	}
	return facts
}

// inspectEphemeral is a box's ephemeral state for inspect: nil for a
// normal box.
func inspectEphemeral(m *ephemeral.State, locked bool) *EphemeralInfo {
	if m == nil {
		return nil
	}
	return newEphemeralInfo(*m, locked)
}

// inspectEphemeralRows is inspect's Ephemeral section: none for a normal
// box.
func inspectEphemeralRows(m *ephemeral.State, facts ephemeral.Facts) []inspectRow {
	const section = "Ephemeral"
	if m == nil {
		return nil
	}
	lastEnd := "never"
	if !m.LastSessionEnd.IsZero() {
		lastEnd = m.LastSessionEnd.Format(ephemeralTimeLayout)
	}
	return []inspectRow{
		{section, "Policy", m.Policy.String()},
		{section, "Removed", m.Policy.Describe()},
		{section, "Progress", ephemeral.Progress(*m, facts)},
		{section, "Since", m.Created.Format(ephemeralTimeLayout)},
		{section, "Runs", strconv.Itoa(m.Runs)},
		{section, "Last Session End", lastEnd},
	}
}
