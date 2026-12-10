package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/ephemeral"
	"github.com/ferret-linux/otter/pkg/hoststate"
	"github.com/ferret-linux/otter/pkg/oplock"
)

// What a sweep did with an ephemeral box.
const (
	SweepKept        = "kept"
	SweepRemoved     = "removed"
	SweepWouldRemove = "would remove"
	SweepUnreadable  = "unreadable"
	SweepFailed      = "failed"
)

// SweepRow is one ephemeral box in a sweep.
type SweepRow struct {
	Name     string `json:"name"`
	Manager  string `json:"manager"`
	Rootful  bool   `json:"rootful"`
	State    string `json:"state,omitempty"`
	Policy   string `json:"policy,omitempty"`
	Progress string `json:"progress,omitempty"`
	Action   string `json:"action"`
	Reason   string `json:"reason,omitempty"`
	Error    string `json:"error,omitempty"`
	key      containermanager.BoxKey
	// stale is sweptBox.stale.
	stale bool
	// due is when the clock alone makes a kept box due, zero when only an
	// event can.
	due time.Time
}

// Sweeper applies ephemeral boxes' removal policies: in the user daemon's
// passes, and in otter ephemeral sweep --no-apply's report.
type Sweeper struct {
	// cm is the engine of a sweeper that runs it itself, nil for one that
	// reaches its boxes through the system daemon; engine is either.
	cm       containermanager.ContainerManager
	engine   sweepEngine
	now      func() time.Time
	bootID   func() string
	out      io.Writer
	userHome string
}

// sweepEngine is the engine side of a sweep: reading a box, and stopping
// and removing it.
type sweepEngine interface {
	boxEngine
	InspectContainer(ctx context.Context, name string) (*containermanager.InspectResult, error)
	// readyState is the inspected box's state as list resolves it, before
	// any operation lock counts.
	readyState(ctx context.Context, name string, inspect *containermanager.InspectResult) string
	// setUp reports whether the box finished its first-time setup.
	setUp(ctx context.Context, name string) (bool, error)
	stop(ctx context.Context, name string, inspect *containermanager.InspectResult) error
	// remove removes the stopped box, with its home when removeHome, and
	// what it leaves on the host.
	remove(ctx context.Context, name string, inspect *containermanager.InspectResult, removeHome bool, userHome string) error
}

// NewSweeper returns a sweeper over cm's boxes that reports removals on
// stderr.
func NewSweeper(cm containermanager.ContainerManager) *Sweeper {
	return &Sweeper{cm: cm, engine: localEngine{cm}, now: time.Now, bootID: hoststate.BootID, out: os.Stderr}
}

// localEngine is a sweep's engine side when otter runs the engine itself.
type localEngine struct {
	containermanager.ContainerManager
}

func (e localEngine) readyState(ctx context.Context, name string, inspect *containermanager.InspectResult) string {
	engineState, exitCode := containermanager.ParseEngineStatus(inspect.ContainerStatus)
	if engineState == containermanager.StateStopped {
		exitCode = inspect.ContainerExitCode
	}
	return ResolveState(engineState, exitCode, "", false, func() (bool, bool) { return readyCheck(ctx, e, name) })
}

// setUp reads the box's markers: reading a stopped box's costs a quick
// start on rootless nerdctl, so callers ask only when they must.
func (e localEngine) setUp(ctx context.Context, name string) (bool, error) {
	files, err := e.ReadMarkers(ctx, name)
	if err != nil {
		return false, fmt.Errorf("read its markers: %w", err)
	}
	_, ok := files[containermanager.MarkerBootstrapped]
	return ok, nil
}

func (e localEngine) stop(ctx context.Context, name string, _ *containermanager.InspectResult) error {
	return e.Stop(ctx, []string{name}, false) //nolint:wrapcheck // worded by the caller
}

func (e localEngine) remove(
	ctx context.Context, name string, inspect *containermanager.InspectResult, removeHome bool, userHome string,
) error {
	return NewRmCommand(e).removeContainer(ctx, containermanager.Container{ID: inspect.ContainerID, Name: name},
		RmOptions{Force: true, Prune: true, RemoveHome: removeHome, JSON: true}, userHome)
}

func (s *Sweeper) home(ctx context.Context) string {
	if s.userHome != "" {
		return s.userHome
	}
	return userenv.LoadTargetUserEnvironment(ctx).Home
}

// sweptBox is what a sweep read about one box.
type sweptBox struct {
	inspect *containermanager.InspectResult
	record  *hoststate.Record
	// ephemeral is the box's policy and counters, nil for a normal box.
	ephemeral *ephemeral.State
	facts     ephemeral.Facts
	// unreadable says why the host record or the markers could not be
	// read; such a box is never removed.
	unreadable error
	// stale is true when a session the box admitted long ago never
	// started: only a removal attempt, under the box's lock, revokes it.
	stale bool
}

// read reads a box's host record and, for an ephemeral box, the facts its
// policy is judged on. ownLock skips the op lock, which this process holds
// while it removes the box.
func (s *Sweeper) read(ctx context.Context, name string, ownLock bool) (sweptBox, error) {
	var box sweptBox
	inspect, err := s.engine.InspectContainer(ctx, name)
	if err != nil {
		return box, fmt.Errorf("inspect '%s': %w", name, err)
	}
	box.inspect = inspect
	record, err := readBoxRecord(ctx, s.engine, inspect)
	if err != nil {
		box.unreadable = err
		return box, nil //nolint:nilerr // reported in the box, which is then never removed
	}
	box.record = &record
	if record.Ephemeral == nil {
		return box, nil
	}
	op, held := "", false
	if !ownLock {
		op, held = oplock.Current(inspect.Key(s.engine.Name()))
	}
	state := op
	if !held || op == "" {
		state = s.engine.readyState(ctx, name, inspect)
	}
	// Whether the box finished its first setup is read only for the
	// decisions that turn on it: whether a broken box ever worked, and
	// whether a stopped one ever ran, as rootless nerdctl leaves a new box
	// exited after its setup.
	setUp := true
	if state == containermanager.StateBroken ||
		(state == containermanager.StateStopped && record.Ephemeral.Policy.Kind == ephemeral.KindStop) {
		if setUp, err = s.engine.setUp(ctx, name); err != nil {
			box.unreadable = err
			return box, nil //nolint:nilerr // reported in the box, which is then never removed
		}
	}
	if !setUp && state == containermanager.StateStopped {
		state = containermanager.StateCreated
	}
	now := s.now()
	box.facts = ephemeral.Facts{
		State:  state,
		SetUp:  setUp,
		Locked: record.Locked,
		BootID: s.bootID(),
		Now:    now,
	}
	// The receipts the box wrote since otter last settled its sessions
	// count now; the record keeps them until a command saves it.
	view := settledView(ctx, s.engine, inspect, record, now, true)
	box.ephemeral, box.stale = view.Ephemeral, hasStale(view, now)
	box.facts.Sessions = len(view.Sessions)
	return box, nil
}

// All sweeps every otter box. Without apply it only reports what it would
// remove.
func (s *Sweeper) All(ctx context.Context, apply bool) ([]SweepRow, error) {
	containers, err := s.cm.ListContainers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	return s.sweep(ctx, boxNames(containers), apply), nil
}

// boxNames are the names of the otter boxes among containers.
func boxNames(containers []containermanager.Container) []string {
	var names []string
	for _, c := range containers {
		if c.IsOtterContainer() {
			names = append(names, c.Name)
		}
	}
	return names
}

// sweep sweeps the boxes with these names.
func (s *Sweeper) sweep(ctx context.Context, names []string, apply bool) []SweepRow {
	rows := make([]*SweepRow, len(names))
	var group errgroup.Group
	group.SetLimit(readyConcurrency)
	for i, name := range names {
		group.Go(func() error {
			rows[i] = s.examine(ctx, name)
			return nil
		})
	}
	_ = group.Wait()

	var out []SweepRow
	for _, row := range rows {
		if row == nil {
			continue
		}
		if apply && (row.Action == SweepWouldRemove || row.stale) {
			removed, reason, err := s.remove(ctx, row.Name, row.key)
			switch {
			case err != nil:
				row.Action, row.Error = SweepFailed, err.Error()
			case removed:
				row.Action, row.Reason = SweepRemoved, reason
			default:
				row.Action, row.Reason = SweepKept, ""
			}
		}
		out = append(out, *row)
	}
	return out
}

// examine reads one box for a sweep: nil for a box that is not ephemeral.
func (s *Sweeper) examine(ctx context.Context, name string) *SweepRow {
	box, err := s.read(ctx, name, false)
	switch {
	case err != nil:
		return nil
	case box.unreadable != nil:
		key := box.inspect.Key(s.engine.Name())
		return &SweepRow{Name: name, Manager: key.Manager, Rootful: key.Rootful, Action: SweepUnreadable,
			Error: box.unreadable.Error()}
	case box.ephemeral == nil:
		return nil
	}
	key := box.inspect.Key(s.engine.Name())
	row := &SweepRow{
		Name:     name,
		Manager:  key.Manager,
		Rootful:  key.Rootful,
		State:    box.facts.State,
		Policy:   box.ephemeral.Policy.String(),
		Progress: ephemeral.Progress(*box.ephemeral, box.facts),
		Action:   SweepKept,
		key:      key,
		stale:    box.stale,
	}
	if due, reason := ephemeral.Decide(*box.ephemeral, box.facts); due {
		row.Action, row.Reason = SweepWouldRemove, reason
	} else {
		row.due = ephemeral.NextDue(*box.ephemeral, box.facts)
	}
	return row
}

// remove removes a due box under its op lock, after reading it again: a
// session may have opened, or another otter removed it, meanwhile.
func (s *Sweeper) remove(ctx context.Context, name string, key containermanager.BoxKey) (bool, string, error) {
	ctx, release, err := oplock.Hold(ctx, key, containermanager.StateRemoving)
	if err != nil {
		return false, "", fmt.Errorf("lock '%s' for removal: %w", name, err)
	}
	defer release()
	return s.removeLocked(ctx, name, key)
}

func (s *Sweeper) removeLocked(ctx context.Context, name string, key containermanager.BoxKey) (bool, string, error) {
	box, err := s.read(ctx, name, true)
	if errors.Is(err, containermanager.ErrContainerNotFound) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	if box.inspect.ContainerID != key.ID || box.unreadable != nil || box.ephemeral == nil {
		return false, "", nil //nolint:nilerr // an unreadable box is never removed
	}
	if box.stale {
		// Revoke what never started, then judge the box again.
		now := s.now()
		err := settleBoxSessions(ctx, s.engine, box.inspect, now, settle{revoke: stale(now), probe: true}, nil)
		if err != nil {
			return false, "", fmt.Errorf("settle the sessions of '%s': %w", name, err)
		}
		if box, err = s.read(ctx, name, true); err != nil || box.unreadable != nil || box.ephemeral == nil {
			return false, "", err
		}
	}
	due, reason := ephemeral.Decide(*box.ephemeral, box.facts)
	if !due {
		return false, "", nil
	}
	if engineState, _ := containermanager.ParseEngineStatus(box.inspect.ContainerStatus); engineState == containermanager.StateRunning {
		if err := s.engine.stop(ctx, name, box.inspect); err != nil {
			return false, "", fmt.Errorf("stop '%s': %w", name, err)
		}
	}
	userHome := s.home(ctx)
	home := box.inspect.ContainerCustomHomeSource
	policyHome := home != "" && ephemeral.PolicyHome(containermanager.OtterDataDir(userHome), home)
	if err := s.engine.remove(ctx, name, box.inspect, policyHome, userHome); err != nil {
		return false, "", fmt.Errorf("remove '%s': %w", name, err)
	}
	fmt.Fprintf(s.out, "%s removed: %s\n", name, reason)
	if home != "" && !policyHome {
		fmt.Fprintf(s.out, "%s's home is kept, as it is not an ephemeral home: %s\n", name, home)
	}
	return true, reason, nil
}

// SessionEnded settles the sessions of the box key names, once a session
// of its own (token) has returned, and reports whether the box is
// ephemeral, so its policy may now be due. foreground says the session's
// launch is over: a token that never started is revoked, and a helper
// that is gone is seen as ended.
func (s *Sweeper) SessionEnded(
	ctx context.Context, name string, key containermanager.BoxKey, token string, foreground bool,
) (bool, error) {
	inspect, err := s.cm.InspectContainer(ctx, name)
	if errors.Is(err, containermanager.ErrContainerNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inspect '%s' to count its session: %w", name, err)
	}
	if inspect.ContainerID != key.ID {
		return false, nil
	}
	now := s.now()
	opts := settle{revoke: stale(now)}
	if foreground {
		opts = settle{probe: true, revoke: func(t string, session hoststate.Session) bool {
			return t == token || stale(now)(t, session)
		}}
	}
	ephemeralBox := false
	err = settleBoxSessions(ctx, s.cm, inspect, now, opts, func(r *hoststate.Record) (bool, error) {
		ephemeralBox = r.Ephemeral != nil
		return false, nil
	})
	if err != nil {
		return ephemeralBox, fmt.Errorf("count the session in '%s': %w", name, err)
	}
	return ephemeralBox, nil
}
