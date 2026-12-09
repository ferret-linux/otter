package commands

import (
	"bytes"
	"context"
	"strconv"
	"time"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ephemeral"
)

// ephemeralSuffix follows an ephemeral box's name in list, before its
// policy.
const ephemeralSuffix = " ⧗ "

// ephemeralTimeLayout shows a marker's times in inspect.
const ephemeralTimeLayout = "2006-01-02 15:04:05"

// EphemeralInfo is an ephemeral box's marker, as list --json and
// inspect --json show it.
type EphemeralInfo struct {
	Policy         string  `json:"policy"`
	Created        string  `json:"created"`
	Runs           int     `json:"runs"`
	LastSessionEnd *string `json:"last_session_end"`
	LockedPause    bool    `json:"locked_pause"`
}

func newEphemeralInfo(m ephemeral.Marker, locked bool) *EphemeralInfo {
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
	files map[string][]byte, state string, locked bool,
) ephemeral.Facts {
	facts := ephemeral.Facts{State: state, Locked: locked, BootID: hostBootID(), Now: time.Now()}
	if state == containermanager.StateRunning && len(bytes.TrimSpace(files[containermanager.MarkerEphemeral])) > 0 {
		if sessions, err := cm.OpenSessions(ctx, name); err == nil {
			facts.Sessions = sessions
		}
	}
	return facts
}

// inspectEphemeral parses a box's ephemeral marker for inspect: nil for a
// normal box or one whose marker can't be read.
func inspectEphemeral(files map[string][]byte, locked bool) *EphemeralInfo {
	m, ok, err := ephemeral.ParseMarker(files[containermanager.MarkerEphemeral])
	if err != nil || !ok {
		return nil
	}
	return newEphemeralInfo(m, locked)
}

// inspectEphemeralRows is inspect's Ephemeral section: none for a normal
// box, one row for a marker that can't be read.
func inspectEphemeralRows(files map[string][]byte, facts ephemeral.Facts) []inspectRow {
	const section = "Ephemeral"
	m, ok, err := ephemeral.ParseMarker(files[containermanager.MarkerEphemeral])
	if err != nil {
		return []inspectRow{{section, "Marker", "unreadable: " + err.Error()}}
	}
	if !ok {
		return nil
	}
	lastEnd := "never"
	if !m.LastSessionEnd.IsZero() {
		lastEnd = m.LastSessionEnd.Format(ephemeralTimeLayout)
	}
	return []inspectRow{
		{section, "Policy", m.Policy.String()},
		{section, "Removed", m.Policy.Describe()},
		{section, "Progress", ephemeral.Progress(m, facts)},
		{section, "Since", m.Created.Format(ephemeralTimeLayout)},
		{section, "Runs", strconv.Itoa(m.Runs)},
		{section, "Last Session End", lastEnd},
	}
}
