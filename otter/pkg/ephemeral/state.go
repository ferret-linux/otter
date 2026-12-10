package ephemeral

import "time"

// State is what makes a box ephemeral: its policy and the counters the
// policy is judged on. The box's host record holds it.
type State struct {
	Policy         Policy    `json:"policy"`
	Created        time.Time `json:"created"`
	BootID         string    `json:"boot_id"`
	Runs           int       `json:"runs"`
	LastSessionEnd time.Time `json:"last_session_end,omitzero"`
}

// NewState makes a box ephemeral now.
func NewState(policy Policy, now time.Time, bootID string) *State {
	return &State{Policy: policy, Created: now, BootID: bootID}
}
