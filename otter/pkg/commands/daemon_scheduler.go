package commands

import (
	"bytes"
	"context"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
)

// passEvery bounds the wait between a scope's passes: a session whose
// client is gone ends with no one to ask for one.
const passEvery = time.Minute

// passResult is what one pass over a scope did, or why the scope could
// not run one.
type passResult struct {
	rows []SweepRow
	err  *daemon.Error
}

// passReply answers run_pass: what the passes removed and kept, and each
// scope that could not run one.
type passReply struct {
	Type    string         `json:"type"`
	Results []SweepRow     `json:"results"`
	Errors  []daemon.Error `json:"errors"`
}

// requestPass asks for a pass that starts after now and returns where its
// result arrives. Requests made while a pass waits to start share it.
func (s *daemonScope) requestPass() <-chan passResult {
	result := make(chan passResult, 1)
	s.mu.Lock()
	s.passWaiters = append(s.passWaiters, result)
	s.mu.Unlock()
	s.nudgePass()
	return result
}

// nudgePass asks for a pass without waiting for it.
func (s *daemonScope) nudgePass() {
	select {
	case s.passWake <- struct{}{}:
	default:
	}
}

// schedule runs the scope's passes until ctx ends: when asked, every
// passEvery, and when the next box falls due by the clock. A scope still
// starting keeps its requests for its first pass; a failed one answers
// them with its error.
func (s *daemonScope) schedule(ctx context.Context) {
	wait := passEvery
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.passWake:
		case <-s.after(wait):
		}
		s.mu.Lock()
		state, scopeErr := s.state, s.scopeErr
		if state == daemon.ScopeStarting {
			s.mu.Unlock()
			continue
		}
		waiters := s.passWaiters
		s.passWaiters = nil
		s.mu.Unlock()

		var result passResult
		wait = passEvery
		if state == daemon.ScopeReady {
			var next time.Time
			result.rows, next = s.pass(ctx)
			if !next.IsZero() {
				// A box kept past its deadline, as when its removal failed,
				// is tried again soon, not at once.
				wait = min(wait, max(next.Sub(s.sweeper.now()), retryFirst))
			}
		} else {
			result.err = scopeErr
		}
		for _, waiter := range waiters {
			waiter <- result
		}
	}
}

// pass applies the policies of the scope's ephemeral boxes. It returns
// what it did and when the next box falls due by the clock, zero when
// none will.
func (s *daemonScope) pass(ctx context.Context) ([]SweepRow, time.Time) {
	var names []string
	inScope := func(row daemon.Row) bool { return row.Manager == s.key.Manager && row.Rootful == s.key.Rootful }
	for _, row := range s.store.Rows(inScope) {
		// A record may have changed since the row was read, with no engine
		// event to say so: a policy set, changed or cleared, a lock taken.
		key := containermanager.BoxKey{Manager: row.Manager, Rootful: row.Rootful, ID: row.ID}
		if current := ephemeralJSON(s.recordDir, key, s.token(row.ID)); !bytes.Equal(current, row.Ephemeral) {
			row.Ephemeral = current
			s.store.SetRow(row)
		}
		if row.IsEphemeral() {
			names = append(names, row.Name)
		}
	}
	rows := s.sweeper.sweep(ctx, names, true)
	var next time.Time
	for _, row := range rows {
		if row.Action == SweepRemoved {
			s.deleteRow(row.key.ID)
		}
		if !row.due.IsZero() && (next.IsZero() || row.due.Before(next)) {
			next = row.due
		}
	}
	return rows, next
}

// runPass runs a pass in every scope and gathers what they did.
func (d *userDaemon) runPass(ctx context.Context) any {
	results := make([]<-chan passResult, len(d.scopes))
	for i, scope := range d.scopes {
		results[i] = scope.requestPass()
	}
	reply := passReply{Type: daemon.TypeOK, Results: []SweepRow{}, Errors: []daemon.Error{}}
	for _, result := range results {
		select {
		case <-ctx.Done():
			return daemon.Reply{Type: daemon.TypeError, Errors: []daemon.Error{{
				StatusCode: daemon.CodeUnavailable, Detail: "the user daemon is stopping",
			}}}
		case r := <-result:
			reply.Results = append(reply.Results, r.rows...)
			if r.err != nil {
				reply.Errors = append(reply.Errors, *r.err)
			}
		}
	}
	return reply
}
