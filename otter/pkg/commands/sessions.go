package commands

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/hoststate"
)

// admissionTimeout is how long an admitted session may take to start
// before otter revokes its token: an engine slow to launch it still gets
// it started, and one that never will stops protecting its box.
const admissionTimeout = 5 * time.Minute

// receiptDirOf is the inspected box's receipt folder.
func receiptDirOf(ctx context.Context, inspect *containermanager.InspectResult) (string, error) {
	dir, err := boxRecordDir(ctx)
	if err != nil {
		return "", err
	}
	receipts, err := hoststate.ReceiptDir(dir, inspect.CreationToken)
	if err != nil {
		return "", fmt.Errorf("find the box's receipts: %w", err)
	}
	return receipts, nil
}

// boxEngine is what reading and settling a box's record asks of its
// engine: its name, which keys the record, and the session probe.
type boxEngine interface {
	Name() string
	SessionProbe(ctx context.Context, containerID string, pids []int) (string, map[int]uint64, error)
}

// settle says how settleSessions treats a box's sessions.
type settle struct {
	// revoke retires the sessions that have not started and it picks:
	// otter revokes their tokens, so they never will. Nil revokes none.
	revoke func(token string, session hoststate.Session) bool
	// probe completes the started sessions whose helper is gone.
	probe bool
}

// stale picks the sessions admitted longer than admissionTimeout ago.
func stale(now time.Time) func(string, hoststate.Session) bool {
	return func(_ string, session hoststate.Session) bool {
		return now.Sub(session.Reserved) > admissionTimeout
	}
}

// settleSessions brings record's sessions up to date with the box: it
// applies the receipts in dir, retires the sessions opts.revoke picks, and
// with opts.probe completes started sessions whose helper is gone. It
// returns whether the record changed and the receipt files it is done with.
func settleSessions(
	ctx context.Context, cm boxEngine, inspect *containermanager.InspectResult,
	record *hoststate.Record, dir string, now time.Time, opts settle,
) (bool, []string, error) {
	receipts, err := hoststate.ReadReceipts(dir)
	if err != nil {
		return false, nil, fmt.Errorf("read the box's receipts: %w", err)
	}
	changed := record.Reconcile(receipts, now)
	if opts.revoke != nil {
		revoked, raced, err := revokeUnstarted(record, dir, opts.revoke)
		if err != nil {
			return changed, nil, err
		}
		changed = revoked || changed
		if raced {
			// A session started before otter could revoke it.
			if receipts, err = hoststate.ReadReceipts(dir); err != nil {
				return changed, nil, fmt.Errorf("read the box's receipts: %w", err)
			}
			changed = record.Reconcile(receipts, now) || changed
		}
	}
	if opts.probe {
		gone, err := completeGone(ctx, cm, inspect, record, now)
		if err != nil {
			return changed, nil, err
		}
		changed = gone || changed
	}
	return changed, doneReceipts(record, receipts), nil
}

// revokeUnstarted retires the sessions in record that have not started and
// pick chooses, revoking their tokens in dir. raced reports a session that
// started first, whose start receipt is now there to read.
func revokeUnstarted(
	record *hoststate.Record, dir string, pick func(string, hoststate.Session) bool,
) (bool, bool, error) {
	changed, raced := false, false
	for token, session := range record.Sessions {
		if !session.Started.IsZero() || !pick(token, session) {
			continue
		}
		revoked, err := hoststate.Revoke(dir, token)
		if err != nil {
			return changed, raced, fmt.Errorf("revoke a session: %w", err)
		}
		if revoked {
			changed = record.Retire(token) || changed
		} else {
			raced = true
		}
	}
	return changed, raced, nil
}

// completeGone completes the started sessions whose helper is no longer
// running in the box, as of now, and reports whether it completed any. A
// box that is not running has none running; a paused one can't say.
func completeGone(
	ctx context.Context, cm boxEngine, inspect *containermanager.InspectResult,
	record *hoststate.Record, now time.Time,
) (bool, error) {
	var started []string
	for token, session := range record.Sessions {
		if !session.Started.IsZero() {
			started = append(started, token)
		}
	}
	if len(started) == 0 {
		return false, nil
	}
	state, _ := containermanager.ParseEngineStatus(inspect.ContainerStatus)
	var bootID string
	alive := map[int]uint64{}
	switch state {
	case containermanager.StateRunning:
		pids := make([]int, 0, len(started))
		for _, token := range started {
			pids = append(pids, record.Sessions[token].PID)
		}
		var err error
		if bootID, alive, err = cm.SessionProbe(ctx, inspect.ContainerID, pids); err != nil {
			return false, err //nolint:wrapcheck // worded by the engine
		}
	case containermanager.StateStopped, containermanager.StateCreated:
	default:
		return false, nil
	}
	completed := false
	for _, token := range started {
		session := record.Sessions[token]
		if ticks, ok := alive[session.PID]; ok && ticks == session.StartTicks && bootID == session.BootID {
			continue
		}
		completed = record.Complete(token, now, now) || completed
	}
	return completed, nil
}

// doneReceipts are the receipt files a settled record no longer needs: those
// of sessions it doesn't hold, and malformed ones. A revocation stays, so
// its session never starts.
func doneReceipts(record *hoststate.Record, receipts hoststate.Receipts) []string {
	done := append([]string(nil), receipts.Invalid...)
	for token := range receipts.Ends {
		if _, open := record.Sessions[token]; !open {
			done = append(done, token+".end")
		}
	}
	for token, start := range receipts.Starts {
		if _, open := record.Sessions[token]; !open && !start.Revoked {
			done = append(done, token+".start")
		}
	}
	return done
}

// settleBoxSessions settles the inspected box's sessions in its host
// record as of now, under the box's operation lock, then runs then on the
// settled record (nil for none). It deletes the receipts the record no
// longer needs once the record is saved.
func settleBoxSessions(
	ctx context.Context, cm boxEngine, inspect *containermanager.InspectResult,
	now time.Time, opts settle, then func(*hoststate.Record) (bool, error),
) error {
	dir, err := receiptDirOf(ctx, inspect)
	if err != nil {
		return err
	}
	var done []string
	var changeErr error
	err = updateBoxRecord(ctx, cm, inspect, func(r *hoststate.Record) bool {
		var changed bool
		changed, done, changeErr = settleSessions(ctx, cm, inspect, r, dir, now, opts)
		if changeErr == nil && then != nil {
			var thenChanged bool
			thenChanged, changeErr = then(r)
			changed = changed || thenChanged
		}
		return changed
	})
	if err = errors.Join(err, changeErr); err != nil {
		return err
	}
	if len(done) > 0 {
		if err := hoststate.RemoveReceipts(dir, done); err != nil {
			return fmt.Errorf("tidy the box's receipts: %w", err)
		}
	}
	return nil
}

// settledView is record with its sessions settled in memory: receipts
// applied and, with probe, a running box's gone helpers completed;
// nothing is revoked or written. Every session is admitted into the record before it
// runs, so when the box's sessions can't be read, record itself errs only
// toward keeping the box.
func settledView(
	ctx context.Context, cm boxEngine, inspect *containermanager.InspectResult,
	record hoststate.Record, now time.Time, probe bool,
) hoststate.Record {
	view := record
	view.Sessions = maps.Clone(record.Sessions)
	if view.Ephemeral != nil {
		state := *view.Ephemeral
		view.Ephemeral = &state
	}
	dir, err := receiptDirOf(ctx, inspect)
	if err != nil {
		return record
	}
	if _, _, err := settleSessions(ctx, cm, inspect, &view, dir, now, settle{probe: probe}); err != nil {
		return record
	}
	return view
}

// hasStale reports whether record holds a session that was admitted
// longer than admissionTimeout ago and never started.
func hasStale(record hoststate.Record, now time.Time) bool {
	for token, session := range record.Sessions {
		if session.Started.IsZero() && stale(now)(token, session) {
			return true
		}
	}
	return false
}
