package ephemeral

import (
	"crypto/rand"
	"time"
)

// State is what makes a box ephemeral: its policy and the counters the
// policy is judged on. The box's host record holds it.
type State struct {
	Policy Policy `json:"policy"`
	// Generation names this making of the box ephemeral: only sessions
	// admitted in it count toward its runs. A policy change keeps it.
	Generation     string    `json:"generation"`
	Created        time.Time `json:"created"`
	BootID         string    `json:"boot_id"`
	Runs           int       `json:"runs"`
	LastSessionEnd time.Time `json:"last_session_end,omitzero"`
}

// NewState makes a box ephemeral now, in a new generation.
func NewState(policy Policy, now time.Time, bootID string) *State {
	return &State{Policy: policy, Generation: rand.Text(), Created: now, BootID: bootID}
}
