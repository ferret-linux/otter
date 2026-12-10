package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/daemon"
)

// Scope timing.
const (
	// eventSettle is how long a scope waits after an event for more, so a
	// burst of events costs one read.
	eventSettle = 200 * time.Millisecond
	// rereadEvery is how often a scope is read in full, for changes its
	// engine reported no event for.
	rereadEvery = 5 * time.Minute
	// retryFirst and retryMost bound the wait before a failed scope or a
	// lost event stream is tried again.
	retryFirst = time.Second
	retryMost  = time.Minute
	// firstTries is how many times a scope is read before the daemon calls
	// it failed at startup.
	firstTries = 3
)

// StatusCodeEngineNotRunning is a scope whose engine can't be reached.
const StatusCodeEngineNotRunning = "engine_not_running"

// daemonScope is one engine in one mode that a daemon covers.
type daemonScope struct {
	key   daemon.ScopeKey
	cm    containermanager.ContainerManager
	store *daemon.Store
	// recordDir is the machine folder of the box records.
	recordDir string
	// system is true for the system daemon's scopes: their rows carry each
	// box's owner and creation token instead of its ephemeral state, which
	// the owner's records hold, and they run no passes.
	system bool

	// sweeper applies the policies in the scope's passes, and after waits
	// for the next one.
	sweeper  *Sweeper
	after    func(time.Duration) <-chan time.Time
	passWake chan struct{}

	mu       sync.Mutex
	pending  map[string]bool
	wake     chan struct{}
	lastRead time.Time
	// state and scopeErr are the scope's state and failure, and
	// passWaiters the requests for its next pass.
	state       string
	scopeErr    *daemon.Error
	passWaiters []chan passResult
}

// newDaemonScope returns a scope that reports its removals on log.
func newDaemonScope(
	key daemon.ScopeKey, cm containermanager.ContainerManager, store *daemon.Store, recordDir string, log io.Writer,
) *daemonScope {
	sweeper := NewSweeper(cm)
	sweeper.out = log
	return &daemonScope{
		key: key, cm: cm, store: store, recordDir: recordDir,
		sweeper: sweeper, after: time.After, passWake: make(chan struct{}, 1),
		pending: map[string]bool{}, wake: make(chan struct{}, 1), state: daemon.ScopeStarting,
	}
}

// run keeps the scope's rows current until ctx ends. first hears once
// whether the scope's first reads succeeded.
func (s *daemonScope) run(ctx context.Context, first chan<- bool) {
	s.set(daemon.ScopeStarting, nil, nil)
	wait, tries := retryFirst, 0
	for ctx.Err() == nil {
		if err := s.reread(ctx); err != nil {
			tries++
			if tries == firstTries && first != nil {
				first <- false
				first = nil
			}
			if !sleep(ctx, wait) {
				return
			}
			wait = min(2*wait, retryMost)
			continue
		}
		if first != nil {
			first <- true
			first = nil
		}
		// A stream the engine drops is followed again after a reread, which
		// says whether the engine itself went; one dropped soon after it
		// started waits longer each time.
		began := time.Now()
		_ = s.follow(ctx)
		if time.Since(began) > retryMost {
			wait = retryFirst
		}
		if !sleep(ctx, wait) {
			return
		}
		wait = min(2*wait, retryMost)
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// follow follows the engine's events, rereading each box an event names,
// and the whole scope every rereadEvery, until the stream ends.
func (s *daemonScope) follow(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	streamErr := make(chan error, 1)
	go func() {
		streamErr <- s.cm.Events(ctx, func(id string) {
			s.mu.Lock()
			s.pending[id] = true
			s.mu.Unlock()
			select {
			case s.wake <- struct{}{}:
			default:
			}
		})
	}()
	ticker := time.NewTicker(rereadEvery)
	defer ticker.Stop()
	for {
		select {
		case err := <-streamErr:
			return err
		case <-ticker.C:
			if err := s.reread(ctx); err != nil {
				return err
			}
		case <-s.wake:
			if !sleep(ctx, eventSettle) {
				return ctx.Err() //nolint:wrapcheck // the daemon's own cancellation
			}
			s.mu.Lock()
			ids := make([]string, 0, len(s.pending))
			for id := range s.pending {
				ids = append(ids, id)
			}
			clear(s.pending)
			s.mu.Unlock()
			if err := s.refresh(ctx, ids); err != nil {
				return err
			}
		}
	}
}

// reread reads every box of the scope, replacing its rows.
func (s *daemonScope) reread(ctx context.Context) error {
	containers, err := s.cm.ListContainers(ctx)
	if err != nil {
		s.fail(err)
		return err //nolint:wrapcheck // worded by fail
	}
	rows := s.rows(ctx, otterContainers(containers))
	s.mu.Lock()
	s.lastRead = time.Now()
	s.mu.Unlock()
	s.set(daemon.ScopeReady, nil, rows)
	return nil
}

// refresh rereads the boxes with these IDs.
func (s *daemonScope) refresh(ctx context.Context, ids []string) error {
	containers, err := s.cm.ListByID(ctx, ids)
	if err != nil {
		s.fail(err)
		return err //nolint:wrapcheck // worded by fail
	}
	found, moved := map[string]bool{}, false
	for _, row := range s.rows(ctx, otterContainers(containers)) {
		found[row.ID] = true
		// An ephemeral box that appeared, stopped or started may be due.
		if old, ok := s.store.Row(row.Key()); row.IsEphemeral() && (!ok || old.State != row.State) {
			moved = true
		}
		s.store.SetRow(row)
	}
	if moved {
		s.nudgePass()
	}
	for _, id := range ids {
		if !found[id] {
			s.store.DeleteRow(daemon.Key{Manager: s.key.Manager, Rootful: s.key.Rootful, ID: id})
		}
	}
	return nil
}

// rows are the daemon's rows for boxes: list's states, and each ephemeral
// box's policy from its host record.
func (s *daemonScope) rows(ctx context.Context, boxes []containermanager.Container) []daemon.Row {
	states := ResolveListStates(ctx, s.cm, boxes)
	rows := make([]daemon.Row, 0, len(boxes))
	for _, c := range boxes {
		row := daemon.Row{
			ID: c.ID, Name: c.Name, State: states[c.ID], Image: c.Image,
			Manager: s.key.Manager, Rootful: s.key.Rootful, Ephemeral: json.RawMessage("null"),
		}
		if s.system {
			row.OwnerUID = c.Labels[containermanager.LabelOwnerUID]
			row.CreationToken = c.Labels[containermanager.LabelCreationToken]
		} else if info := listedEphemeral(s.recordDir, s.key.Manager, c); info != nil {
			if data, err := json.Marshal(info); err == nil {
				row.Ephemeral = data
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// fail marks the scope failed with err, keeping its last known rows.
func (s *daemonScope) fail(err error) {
	code := StatusCodeManagerError
	if engineNotRunning(err) {
		code = StatusCodeEngineNotRunning
	}
	rootful := s.key.Rootful
	s.set(daemon.ScopeFailed, &daemon.Error{
		Manager: s.key.Manager, Rootful: &rootful, StatusCode: code, Detail: SanitizeDetail(err.Error()),
	}, nil)
}

// engineNotRunning reports whether err is the engine CLI failing to reach
// its engine: docker's daemon, nerdctl's containerd.
func engineNotRunning(err error) bool {
	message := err.Error()
	for _, sign := range []string{
		"Cannot connect to the Docker daemon", "cannot access containerd socket", "connection refused",
		"no such file or directory", "rootlesskit",
	} {
		if strings.Contains(message, sign) {
			return true
		}
	}
	return false
}

// set records the scope's state, failure and rows. A scope that becomes
// ready runs a pass, for deadlines that passed while it couldn't; one that
// fails answers the requests for its next pass.
func (s *daemonScope) set(state string, scopeErr *daemon.Error, rows []daemon.Row) {
	s.mu.Lock()
	if state != s.state {
		s.nudgePass()
	}
	s.state, s.scopeErr = state, scopeErr
	var last *time.Time
	if !s.lastRead.IsZero() {
		read := s.lastRead.UTC()
		last = &read
	}
	s.mu.Unlock()
	scope := daemon.Scope{Manager: s.key.Manager, Rootful: s.key.Rootful, State: state, LastReconciledAt: last}
	s.store.SetScope(scope, scopeErr, rows)
}

// errNoEngines is a daemon with nothing to cover.
var errNoEngines = errors.New("no container engine is installed: install podman, docker or nerdctl")

// errEveryScopeFailed is a daemon none of whose engines could be read.
func errEveryScopeFailed(store *daemon.Store) error {
	_, errs := store.Scopes()
	details := make([]string, 0, len(errs))
	for _, e := range errs {
		details = append(details, fmt.Sprintf("%s: %s", e.Manager, e.Detail))
	}
	return fmt.Errorf("no engine could be read: %s", strings.Join(details, "; "))
}
