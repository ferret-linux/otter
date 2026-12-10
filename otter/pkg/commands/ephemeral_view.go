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

// inspectEphemeralState is a box's ephemeral state, with the sessions it
// has not had settled applied, and what inspect needs to judge its policy:
// nil for a normal box. The command's sweep has read both already.
func inspectEphemeralState(
	ctx context.Context, cm containermanager.ContainerManager, inspect *containermanager.InspectResult,
	name string, record hoststate.Record, state string,
) (*ephemeral.State, ephemeral.Facts) {
	if record.Ephemeral == nil {
		return nil, ephemeral.Facts{}
	}
	if result, ok := swept(ctx, name); ok && result.ephemeral != nil {
		facts := result.facts
		facts.State = state
		return result.ephemeral, facts
	}
	now := time.Now()
	view := settledView(ctx, cm, inspect, record, now)
	return view.Ephemeral, ephemeral.Facts{
		State: state, Locked: record.Locked, BootID: hoststate.BootID(), Now: now, Sessions: len(view.Sessions),
	}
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
