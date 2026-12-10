package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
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
	// info is the marker of a box that is ephemeral, for list.
	info *EphemeralInfo
	key  containermanager.BoxKey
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
	// for the command that runs next; files is nil when the markers were
	// unreadable, record when the host record was.
	inspect *containermanager.InspectResult
	files   map[string][]byte
	record  *hoststate.Record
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
	return &Sweeper{cm: cm, now: time.Now, bootID: hostBootID, out: os.Stderr}
}

// hostBootID is the kernel's boot id, the same in and out of a box.
func hostBootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (s *Sweeper) home(ctx context.Context) string {
	if s.userHome != "" {
		return s.userHome
	}
	return userenv.LoadTargetUserEnvironment(ctx).Home
}

// sweptBox is what a sweep read about one box.
type sweptBox struct {
	inspect   *containermanager.InspectResult
	files     map[string][]byte
	record    *hoststate.Record
	marker    ephemeral.State
	ephemeral bool
	facts     ephemeral.Facts
	// unreadable says why the host record or the marker could not be read
	// or parsed; such a box is never removed.
	unreadable error
}

// read reads a box's marker and facts. ownLock skips the op lock, which
// this process holds while it removes the box.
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
	files, err := s.cm.ReadMarkers(ctx, name)
	if err != nil {
		box.unreadable = fmt.Errorf("read its markers: %w", err)
		return box, nil
	}
	box.files = files
	marker, ok, err := ephemeral.ParseMarker(files[containermanager.MarkerEphemeral])
	if err != nil {
		box.unreadable = err
		return box, nil //nolint:nilerr // reported in the box, which is then never removed
	}
	if !ok {
		return box, nil
	}
	box.marker, box.ephemeral = marker, true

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
	box.facts = ephemeral.Facts{
		State:  state,
		SetUp:  setUp,
		Locked: record.Locked,
		BootID: s.bootID(),
		Now:    s.now(),
	}
	if state == containermanager.StateRunning {
		sessions, err := s.cm.OpenSessions(ctx, name)
		if err != nil {
			// Unknown sessions might be open: never remove for it.
			sessions = 1
		}
		box.facts.Sessions = sessions
	}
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
	if box.unreadable != nil || !box.ephemeral {
		return result, nil //nolint:nilerr // unreadable markers veto removal
	}
	result.Ephemeral, result.Policy = true, box.marker.Policy.Kind
	if state, _ := containermanager.ParseEngineStatus(box.inspect.ContainerStatus); state == containermanager.StateRunning {
		result.Running = true
	}
	if due, _ := ephemeral.Decide(box.marker, box.facts); !due {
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
	files, err := s.cm.ReadMarkers(ctx, name)
	if err != nil {
		return false
	}
	m, ok, err := ephemeral.ParseMarker(files[containermanager.MarkerEphemeral])
	return err == nil && ok && m.Policy.Kind == ephemeral.KindStop
}

// All sweeps every otter box. Without apply it only reports what it would
// remove.
func (s *Sweeper) All(ctx context.Context, apply bool) ([]SweepRow, error) {
	containers, err := s.cm.ListContainers(ctx)
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	return s.sweep(ctx, containers, apply), nil
}

// sweep sweeps the otter boxes among containers, a listing the caller
// already has.
func (s *Sweeper) sweep(ctx context.Context, containers []containermanager.Container, apply bool) []SweepRow {
	rows := make([]*SweepRow, len(containers))
	var group errgroup.Group
	group.SetLimit(readyConcurrency)
	for i, c := range containers {
		if !c.IsOtterContainer() {
			continue
		}
		group.Go(func() error {
			rows[i] = s.examine(ctx, c.Name)
			return nil
		})
	}
	_ = group.Wait()

	var out []SweepRow
	for _, row := range rows {
		if row == nil {
			continue
		}
		if row.Action == SweepWouldRemove && apply {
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
	case !box.ephemeral:
		return nil
	}
	row := &SweepRow{
		Name:     name,
		State:    box.facts.State,
		Policy:   box.marker.Policy.String(),
		Progress: ephemeral.Progress(box.marker, box.facts),
		Action:   SweepKept,
		info:     newEphemeralInfo(box.marker, box.facts.Locked),
		key:      box.inspect.Key(s.cm.Name()),
	}
	if due, reason := ephemeral.Decide(box.marker, box.facts); due {
		row.Action, row.Reason = SweepWouldRemove, reason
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
	if box.inspect.ContainerID != key.ID || box.unreadable != nil || !box.ephemeral {
		return false, "", nil //nolint:nilerr // unreadable markers veto removal
	}
	due, reason := ephemeral.Decide(box.marker, box.facts)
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

// SessionEnded counts a finished session in the box it ran in, then
// applies its policy. The lock serializes concurrent marker updates.
func (s *Sweeper) SessionEnded(ctx context.Context, name string, key containermanager.BoxKey) (SweepResult, error) {
	ctx, release, err := oplock.Hold(ctx, key, containermanager.StateCopying)
	if err != nil {
		return SweepResult{}, fmt.Errorf("lock '%s' to count its session: %w", name, err)
	}
	defer release()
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
	files, err := s.cm.ReadMarkers(ctx, name)
	if err != nil {
		return SweepResult{}, fmt.Errorf("read the markers of '%s': %w", name, err)
	}
	marker, ok, err := ephemeral.ParseMarker(files[containermanager.MarkerEphemeral])
	if err != nil || !ok {
		return SweepResult{}, nil // an unreadable marker keeps the box as it is
	}
	marker.Runs++
	marker.LastSessionEnd = s.now()
	if err := s.cm.WriteMarkers(ctx, name, map[string][]byte{
		containermanager.MarkerEphemeral: marker.Bytes(),
	}); err != nil {
		return SweepResult{Ephemeral: true}, fmt.Errorf("count the session in '%s': %w", name, err)
	}
	removed, reason, err := s.removeLocked(ctx, name, key)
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
