package ephemeral

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Marker keys.
const (
	keyPolicy         = "policy"
	keyCreated        = "created"
	keyBootID         = "boot-id"
	keyRuns           = "runs"
	keyLastSessionEnd = "last-session-end"
)

// State is what makes a box ephemeral: its policy and the counters the
// policy is judged on. The box's host record holds it.
type State struct {
	Policy         Policy    `json:"policy"`
	Created        time.Time `json:"created"`
	BootID         string    `json:"boot_id"`
	Runs           int       `json:"runs"`
	LastSessionEnd time.Time `json:"last_session_end,omitzero"`
	// extra keeps the lines of keys this otter doesn't know, in order.
	extra []string
}

// NewState makes a box ephemeral now.
func NewState(policy Policy, now time.Time, bootID string) State {
	return State{Policy: policy, Created: now, BootID: bootID}
}

// ParseMarker reads a marker. ok is false for an empty one, which means
// the box is not ephemeral. A marker that doesn't parse is an error: the
// box is then never removed.
func ParseMarker(data []byte) (State, bool, error) {
	var m State
	if len(bytes.TrimSpace(data)) == 0 {
		return m, false, nil
	}
	hasPolicy := false
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			return m, false, fmt.Errorf("ephemeral marker: %q is not key=value", line)
		}
		if err := setMarkerKey(&m, key, value); err != nil {
			return m, false, fmt.Errorf("ephemeral marker: %w", err)
		}
		hasPolicy = hasPolicy || key == keyPolicy
	}
	if !hasPolicy {
		return m, false, errors.New("ephemeral marker: no policy")
	}
	return m, true, nil
}

func setMarkerKey(m *State, key, value string) error {
	var err error
	switch key {
	case keyPolicy:
		m.Policy, err = ParsePolicy(value)
	case keyCreated:
		m.Created, err = time.Parse(time.RFC3339, value)
	case keyBootID:
		m.BootID = value
	case keyRuns:
		m.Runs, err = strconv.Atoi(value)
		if err == nil && m.Runs < 0 {
			err = errors.New("negative")
		}
	case keyLastSessionEnd:
		m.LastSessionEnd, err = time.Parse(time.RFC3339, value)
	default:
		m.extra = append(m.extra, key+"="+value)
	}
	if err != nil {
		return fmt.Errorf("%s=%s: %w", key, value, err)
	}
	return nil
}

// Bytes writes the marker, keeping the keys this otter doesn't know.
func (m State) Bytes() []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s=%s\n", keyPolicy, m.Policy)
	if !m.Created.IsZero() {
		fmt.Fprintf(&b, "%s=%s\n", keyCreated, m.Created.Format(time.RFC3339))
	}
	if m.BootID != "" {
		fmt.Fprintf(&b, "%s=%s\n", keyBootID, m.BootID)
	}
	fmt.Fprintf(&b, "%s=%d\n", keyRuns, m.Runs)
	if !m.LastSessionEnd.IsZero() {
		fmt.Fprintf(&b, "%s=%s\n", keyLastSessionEnd, m.LastSessionEnd.Format(time.RFC3339))
	}
	for _, line := range m.extra {
		b.WriteString(line + "\n")
	}
	return b.Bytes()
}
