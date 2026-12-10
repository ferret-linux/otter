package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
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
	State    string `json:"state,omitempty"`
	Policy   string `json:"policy,omitempty"`
	Progress string `json:"progress,omitempty"`
	Action   string `json:"action"`
	Reason   string `json:"reason,omitempty"`
	Error    string `json:"error,omitempty"`
	// info is the state of a box that is ephemeral, for list.
	info *EphemeralInfo
	key  containermanager.BoxKey
	// stale is sweptBox.stale.
	stale bool
	// due is when the clock alone makes a kept box due, zero when only an
	// event can.
	due time.Time
}

// SweepResult is what a sweep found for one box.
type SweepResult struct {
	Ephemeral bool
	Removed   bool
	Reason    string
	// Policy is an ephemeral box's policy kind, and Running whether the
	// box ran when the sweep read it.
	Policy  string
	Running bool
	// inspect, files and record are what the sweep read of a box it kept,
	// for the command that runs next; record is nil when the host record
	// was unreadable, files when the sweep read no markers.
	inspect *containermanager.InspectResult
	files   map[string][]byte
	record  *hoststate.Record
	// ephemeral and facts are an ephemeral box's state, with its sessions
	// settled, and what its policy was judged on.
	ephemeral *ephemeral.State
	facts     ephemeral.Facts
}

// Sweeper applies ephemeral boxes' removal policies. There is no daemon:
// otter sweeps before it shows or touches boxes, and when a session ends.
type Sweeper struct {
	cm       containermanager.ContainerManager
	now      func() time.Time
	bootID   func() string
	out      io.Writer
	userHome string
}

// NewSweeper returns a sweeper over cm's boxes that reports removals on
// stderr.
func NewSweeper(cm containermanager.ContainerManager) *Sweeper {
	return &Sweeper{cm: cm, now: time.Now, bootID: hoststate.BootID, out: os.Stderr}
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
	files   map[string][]byte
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

// read reads a box's host record and, for an ephemeral box, its markers
// and facts. ownLock skips the op lock, which this process holds while it
// removes the box.
func (s *Sweeper) read(ctx context.Context, name string, ownLock bool) (sweptBox, error) {
	var box sweptBox
	inspect, err := s.cm.InspectContainer(ctx, name)
	if err != nil {
		return box, fmt.Errorf("inspect '%s': %w", name, err)
	}
	box.inspect = inspect
	record, err := readBoxRecord(ctx, s.cm, inspect)
	if err != nil {
		box.unreadable = err
		return box, nil //nolint:nilerr // reported in the box, which is then never removed
	}
	box.record = &record
	if record.Ephemeral == nil {
		return box, nil
	}
	// Only the markers say whether the box has finished its first setup.
	files, err := s.cm.ReadMarkers(ctx, name)
	if err != nil {
		box.unreadable = fmt.Errorf("read its markers: %w", err)
		return box, nil
	}
	box.files = files

	engineState, _ := containermanager.ParseEngineStatus(inspect.ContainerStatus)
	exitCode := -1
	if engineState == containermanager.StateStopped {
		exitCode = inspect.ContainerExitCode
	}
	op, held := "", false
	if !ownLock {
		op, held = oplock.Current(inspect.Key(s.cm.Name()))
	}
	state := ResolveState(engineState, exitCode, op, held, func() (bool, bool) { return readyCheck(ctx, s.cm, name) })
	// A box that never ran its first setup has not stopped: rootless
	// nerdctl leaves a new box exited after writing its markers.
	_, setUp := files[containermanager.MarkerBootstrapped]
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
	view := settledView(ctx, s.cm, inspect, record, now)
	box.ephemeral, box.stale = view.Ephemeral, hasStale(view, now)
	box.facts.Sessions = len(view.Sessions)
	return box, nil
}

// One applies a box's policy. A box that is gone, normal or unreadable is
// left alone.
func (s *Sweeper) One(ctx context.Context, name string) (SweepResult, error) {
	box, err := s.read(ctx, name, false)
	if err != nil {
		return SweepResult{}, nil //nolint:nilerr // a box that can't be read is never removed
	}
	return s.apply(ctx, name, box)
}

// Each is One for several boxes, keyed by name: it reads them in parallel,
// then applies their policies one at a time, as a sweep of every box does.
// A box that is gone has no entry; errs holds each box whose policy could
// not be applied.
func (s *Sweeper) Each(ctx context.Context, names []string) (map[string]SweepResult, map[string]error) {
	boxes := make([]*sweptBox, len(names))
	var group errgroup.Group
	group.SetLimit(readyConcurrency)
	for i, name := range names {
		group.Go(func() error {
			if box, err := s.read(ctx, name, false); err == nil {
				boxes[i] = &box
			}
			return nil
		})
	}
	_ = group.Wait()

	results, errs := map[string]SweepResult{}, map[string]error{}
	for i, box := range boxes {
		if box == nil {
			continue
		}
		result, err := s.apply(ctx, names[i], *box)
		if err != nil {
			errs[names[i]] = err
			continue
		}
		results[names[i]] = result
	}
	return results, errs
}

// apply applies the policy of a box just read. A normal or unreadable box
// is left alone.
func (s *Sweeper) apply(ctx context.Context, name string, box sweptBox) (SweepResult, error) {
	result := SweepResult{inspect: box.inspect, files: box.files, record: box.record}
	if box.unreadable != nil || box.ephemeral == nil {
		return result, nil //nolint:nilerr // an unreadable box is never removed
	}
	result.Ephemeral, result.Policy = true, box.ephemeral.Policy.Kind
	result.ephemeral, result.facts = box.ephemeral, box.facts
	if state, _ := containermanager.ParseEngineStatus(box.inspect.ContainerStatus); state == containermanager.StateRunning {
		result.Running = true
	}
	if due, _ := ephemeral.Decide(*box.ephemeral, box.facts); !due && !box.stale {
		return result, nil
	}
	var err error
	result.Removed, result.Reason, err = s.remove(ctx, name, box.inspect.Key(s.cm.Name()))
	return result, err
}

// hasStopPolicy reports whether a running box is ephemeral with the stop
// policy, from the command's sweep when it read the box.
func (s *Sweeper) hasStopPolicy(ctx context.Context, name string) bool {
	if result, ok := swept(ctx, name); ok {
		return result.Running && result.Policy == ephemeral.KindStop
	}
	inspect, err := s.cm.InspectContainer(ctx, name)
	if err != nil {
		return false
	}
	if state, _ := containermanager.ParseEngineStatus(inspect.ContainerStatus); state != containermanager.StateRunning {
		return false
	}
	record, err := readBoxRecord(ctx, s.cm, inspect)
	return err == nil && record.Ephemeral != nil && record.Ephemeral.Policy.Kind == ephemeral.KindStop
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
		return &SweepRow{Name: name, Action: SweepUnreadable, Error: box.unreadable.Error()}
	case box.ephemeral == nil:
		return nil
	}
	row := &SweepRow{
		Name:     name,
		State:    box.facts.State,
		Policy:   box.ephemeral.Policy.String(),
		Progress: ephemeral.Progress(*box.ephemeral, box.facts),
		Action:   SweepKept,
		info:     newEphemeralInfo(*box.ephemeral, box.facts.Locked),
		key:      box.inspect.Key(s.cm.Name()),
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
		err := settleBoxSessions(ctx, s.cm, box.inspect, now, settle{revoke: stale(now), probe: true}, nil)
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
		if err := s.cm.Stop(ctx, []string{name}, false); err != nil {
			return false, "", fmt.Errorf("stop '%s': %w", name, err)
		}
	}
	userHome := s.home(ctx)
	home := box.inspect.ContainerCustomHomeSource
	policyHome := home != "" && ephemeral.PolicyHome(containermanager.OtterDataDir(userHome), home)
	err = NewRmCommand(s.cm).removeContainer(ctx, containermanager.Container{ID: key.ID, Name: name},
		RmOptions{Force: true, Prune: true, RemoveHome: policyHome, JSON: true}, userHome)
	if err != nil {
		return false, "", fmt.Errorf("remove '%s': %w", name, err)
	}
	fmt.Fprintf(s.out, "%s removed: %s\n", name, reason)
	if home != "" && !policyHome {
		fmt.Fprintf(s.out, "%s's home is kept, as it is not an ephemeral home: %s\n", name, home)
	}
	return true, reason, nil
}

// SessionEnded settles the sessions of the box key names, once a session
// of its own (token) has returned, then applies its policy. foreground
// says the session's launch is over: a token that never started is
// revoked, and a helper that is gone is seen as ended.
func (s *Sweeper) SessionEnded(
	ctx context.Context, name string, key containermanager.BoxKey, token string, foreground bool,
) (SweepResult, error) {
	inspect, err := s.cm.InspectContainer(ctx, name)
	if errors.Is(err, containermanager.ErrContainerNotFound) {
		return SweepResult{}, nil
	}
	if err != nil {
		return SweepResult{}, fmt.Errorf("inspect '%s' to count its session: %w", name, err)
	}
	if inspect.ContainerID != key.ID {
		return SweepResult{}, nil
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
		return SweepResult{}, fmt.Errorf("count the session in '%s': %w", name, err)
	}
	if !ephemeralBox {
		return SweepResult{}, nil
	}
	removed, reason, err := s.remove(ctx, name, key)
	return SweepResult{Ephemeral: true, Removed: removed, Reason: reason}, err
}

// RemovedError is returned for a box a sweep removed before the command
// that named it could run.
type RemovedError struct {
	Name, Reason string
}

func (e *RemovedError) Error() string {
	return fmt.Sprintf("'%s' was removed: %s", e.Name, e.Reason)
}

// SweepNamed sweeps the box a command names, and reports a removal as an
// error so the command doesn't run on a box that is gone.
func SweepNamed(ctx context.Context, cm containermanager.ContainerManager, name string) error {
	_, err := SweepBefore(ctx, cm, name)
	return err
}

// SweepBefore is SweepNamed for a command about to run: the context it
// returns carries what the sweep read, so the command need not read the
// box again.
func SweepBefore(
	ctx context.Context, cm containermanager.ContainerManager, name string,
) (context.Context, error) {
	if name == "" {
		return ctx, nil
	}
	ctx, gone := NewSweeper(cm).Before(ctx, []string{name})
	return ctx, gone[name]
}

// Before sweeps the boxes a command is about to act on. The context it
// returns carries each kept box's read; gone holds each box the sweep
// removed, as a *RemovedError, or could not apply the policy of.
func (s *Sweeper) Before(ctx context.Context, names []string) (context.Context, map[string]error) {
	results, gone := s.Each(ctx, names)
	reads := maps.Clone(sweptReads(ctx))
	if reads == nil {
		reads = make(map[string]SweepResult, len(results))
	}
	for name, result := range results {
		if result.Removed {
			gone[name] = &RemovedError{Name: name, Reason: result.Reason}
			continue
		}
		reads[name] = result
	}
	return context.WithValue(ctx, sweptKey{}, reads), gone
}

// sweptKey keys, in a command's context, what its sweep read of each box.
type sweptKey struct{}

func sweptReads(ctx context.Context) map[string]SweepResult {
	reads, _ := ctx.Value(sweptKey{}).(map[string]SweepResult)
	return reads
}

// swept is the sweep's result for name, if this command's sweep read it.
func swept(ctx context.Context, name string) (SweepResult, bool) {
	result, ok := sweptReads(ctx)[name]
	return result, ok
}

// sweptRead is the inspect and markers this command's sweep read of name,
// nil for what it did not read. Only a command that reads the box without
// changing it may use them in place of its own read.
func sweptRead(ctx context.Context, name string) (*containermanager.InspectResult, map[string][]byte) {
	result, _ := swept(ctx, name)
	return result.inspect, result.files
}

// sweptExists reports whether name exists: a box the sweep has just read
// does.
func sweptExists(ctx context.Context, cm containermanager.ContainerManager, name string) bool {
	if inspect, _ := sweptRead(ctx, name); inspect != nil {
		return true
	}
	return cm.Exists(ctx, name)
}

// sweptInspect is the sweep's inspect of name, or a fresh one when the
// sweep did not read it. The same rule as sweptRead applies.
func sweptInspect(
	ctx context.Context, cm containermanager.ContainerManager, name string,
) (*containermanager.InspectResult, error) {
	if inspect, _ := sweptRead(ctx, name); inspect != nil {
		return inspect, nil
	}
	return cm.InspectContainer(ctx, name) //nolint:wrapcheck // callers word it
}
