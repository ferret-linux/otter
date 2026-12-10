package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/daemon"
)

// StatusCodeSystemDaemonUnavailable fails the user daemon's rootful scopes
// while it can't follow the system daemon.
const StatusCodeSystemDaemonUnavailable = "system_daemon_unavailable"

// systemFeed keeps the user daemon's rootful scopes from the system
// daemon's stream of the account's boxes.
type systemFeed struct {
	dir     string
	buildID string
	// recordDir holds the account's box records, which give each rootful
	// box its ephemeral state.
	recordDir string
	store     *daemon.Store
	// scopes are the rootful scopes, by engine.
	scopes map[string]*daemonScope

	mu sync.Mutex
	// state is the system daemon's, as the feed last saw it.
	state string
}

// scope adds and returns the rootful scope of manager, whose passes reach
// its boxes through the system daemon.
func (f *systemFeed) scope(manager string, log io.Writer) *daemonScope {
	scope := newDaemonScope(daemon.ScopeKey{Manager: manager, Rootful: true}, nil, f.store, f.recordDir, log)
	scope.fed = true
	scope.sweeper.cm = nil
	scope.sweeper.engine = &systemEngine{feed: f, manager: manager, states: map[string]string{}}
	f.scopes[manager] = scope
	return scope
}

// daemonState is the system daemon's state for a status.
func (f *systemFeed) daemonState() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}

// follow keeps the rootful scopes current until ctx ends, connecting again
// with backoff while the system daemon can't be followed. first hears once
// for each scope whether its first read worked.
func (f *systemFeed) follow(ctx context.Context, first chan<- bool) {
	reported := false
	report := func(ok bool) {
		if !reported {
			for range f.scopes {
				first <- ok
			}
			reported = true
		}
	}
	wait, tries := retryFirst, 0
	for ctx.Err() == nil {
		began := time.Now()
		err := f.subscribe(ctx, func() {
			report(true)
			tries = 0
		})
		if ctx.Err() != nil {
			return
		}
		f.fail(err)
		if tries++; tries >= firstTries {
			report(false)
		}
		if time.Since(began) > retryMost {
			wait = retryFirst
		}
		if !sleep(ctx, wait) {
			return
		}
		wait = min(2*wait, retryMost)
	}
}

// subscribe follows the system daemon's stream until it ends, calling ready
// once each snapshot is applied.
func (f *systemFeed) subscribe(ctx context.Context, ready func()) error {
	c, err := daemon.Open(ctx, f.dir, f.buildID, daemon.KindSystem)
	if err != nil {
		return err //nolint:wrapcheck // a *daemon.Error, worded by daemon
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := c.Send(daemon.Request{Type: daemon.RequestSubscribe}); err != nil {
		return err //nolint:wrapcheck // worded by daemon
	}
	for {
		line, err := c.Receive()
		if err != nil {
			return fmt.Errorf("the system daemon's stream ended: %w", err)
		}
		if err := daemon.ReplyError(line); err != nil {
			return err //nolint:wrapcheck // a *daemon.Error from the system daemon
		}
		var update daemon.Update
		if err := json.Unmarshal(line, &update); err != nil {
			return fmt.Errorf("read the system daemon's stream: %w", err)
		}
		f.apply(update)
		if update.Type == daemon.TypeSnapshot {
			f.setState(daemon.ScopesState(update.Scopes))
			ready()
		}
	}
}

func (f *systemFeed) setState(state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = state
}

// apply applies one of the system daemon's updates to the rootful scopes.
func (f *systemFeed) apply(update daemon.Update) {
	errs := map[string]*daemon.Error{}
	for _, e := range update.Errors {
		errs[e.Manager] = &e
	}
	if update.Type == daemon.TypeSnapshot {
		f.applySnapshot(update, errs)
		return
	}
	for _, scope := range update.Scopes {
		if s, ok := f.scopes[scope.Manager]; ok {
			s.setFed(scope, errs[scope.Manager], nil)
		}
	}
	for _, row := range update.Results {
		if s, ok := f.scopes[row.Manager]; ok && s.storeRow(f.row(row)) {
			s.nudgePass()
		}
	}
	for _, key := range update.Removed {
		if s, ok := f.scopes[key.Manager]; ok {
			s.deleteRow(key.ID)
		}
	}
}

// applySnapshot replaces the rootful scopes and their rows. An engine the
// system daemon doesn't cover fails.
func (f *systemFeed) applySnapshot(update daemon.Update, errs map[string]*daemon.Error) {
	rows := map[string][]daemon.Row{}
	for manager, s := range f.scopes {
		rows[manager] = []daemon.Row{}
		s.mu.Lock()
		s.tokens = map[string]string{}
		s.mu.Unlock()
	}
	for _, row := range update.Results {
		if _, ok := f.scopes[row.Manager]; ok {
			rows[row.Manager] = append(rows[row.Manager], f.row(row))
		}
	}
	covered := map[string]bool{}
	for _, scope := range update.Scopes {
		if s, ok := f.scopes[scope.Manager]; ok {
			covered[scope.Manager] = true
			s.setFed(scope, errs[scope.Manager], rows[scope.Manager])
		}
	}
	for manager, s := range f.scopes {
		if !covered[manager] {
			s.set(daemon.ScopeFailed, rootfulError(manager, StatusCodeSystemDaemonUnavailable,
				"the system daemon does not cover "+manager), rows[manager])
		}
	}
}

// row is a system daemon row as the user daemon serves it: with its
// ephemeral state from the account's record, without its owner and token,
// which its scope keeps.
func (f *systemFeed) row(row daemon.Row) daemon.Row {
	f.scopes[row.Manager].setToken(row.ID, row.CreationToken)
	key := containermanager.BoxKey{Manager: row.Manager, Rootful: true, ID: row.ID}
	row.Ephemeral = ephemeralJSON(f.recordDir, key, row.CreationToken)
	row.OwnerUID, row.CreationToken = "", ""
	return row
}

// fail fails the rootful scopes with why the system daemon can't be
// followed, keeping their last known rows.
func (f *systemFeed) fail(err error) {
	code := StatusCodeSystemDaemonUnavailable
	if daemonErr, ok := errors.AsType[*daemon.Error](err); ok && daemonErr.StatusCode == daemon.CodeOutdated {
		code = daemon.CodeOutdated
	}
	state := daemon.StateStopped
	if running, _ := daemon.Running(f.dir); running {
		state = daemon.StateUnreachable
	}
	f.setState(state)
	for manager, s := range f.scopes {
		s.set(daemon.ScopeFailed, rootfulError(manager, code, SanitizeDetail(err.Error())), nil)
	}
}

func rootfulError(manager, code, detail string) *daemon.Error {
	rootful := true
	return &daemon.Error{Manager: manager, Rootful: &rootful, StatusCode: code, Detail: detail}
}

// setFed sets a fed scope from the system daemon's scope.
func (s *daemonScope) setFed(scope daemon.Scope, scopeErr *daemon.Error, rows []daemon.Row) {
	if scopeErr != nil {
		rootful := true
		scopeErr.Rootful = &rootful
	}
	s.mu.Lock()
	if scope.LastReconciledAt != nil {
		s.lastRead = *scope.LastReconciledAt
	}
	s.mu.Unlock()
	s.set(scope.State, scopeErr, rows)
}

// systemEngine is a rootful sweep's engine side: the system daemon's box
// requests, for the boxes the feed's rows name. The system daemon reads no
// file a box writes, so a rootful box's setup is taken as done: a broken
// one is kept, and a stopped one is stopped.
type systemEngine struct {
	feed    *systemFeed
	manager string

	mu sync.Mutex
	// states are the boxes' states from their last inspect, by ID.
	states map[string]string
}

func (e *systemEngine) Name() string { return e.manager }

// ask makes one request about a box of the engine.
func (e *systemEngine) ask(ctx context.Context, req daemon.Request) (daemon.BoxReply, error) {
	var reply daemon.BoxReply
	req.Manager = e.manager
	c, err := daemon.Open(ctx, e.feed.dir, e.feed.buildID, daemon.KindSystem)
	if err != nil {
		return reply, err //nolint:wrapcheck // a *daemon.Error, worded by daemon
	}
	defer c.Close()
	if err := c.Send(req); err != nil {
		return reply, err //nolint:wrapcheck // worded by daemon
	}
	line, err := c.Receive()
	if err != nil {
		return reply, fmt.Errorf("the system daemon did not answer: %w", err)
	}
	if err := daemon.ReplyError(line); err != nil {
		if daemonErr, ok := errors.AsType[*daemon.Error](err); ok && daemonErr.StatusCode == daemon.CodeRefused {
			// The system daemon refuses a box that is gone or another's,
			// which is none of the account's.
			return reply, fmt.Errorf("%w: %s", containermanager.ErrContainerNotFound, daemonErr.Detail)
		}
		return reply, err //nolint:wrapcheck // a *daemon.Error from the system daemon
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		return reply, fmt.Errorf("read the system daemon's reply: %w", err)
	}
	return reply, nil
}

// InspectContainer reads the box the feed's rows name name.
func (e *systemEngine) InspectContainer(ctx context.Context, name string) (*containermanager.InspectResult, error) {
	id := ""
	for _, row := range e.feed.store.Snapshot().Results {
		if row.Manager == e.manager && row.Rootful && row.Name == name {
			id = row.ID
		}
	}
	if id == "" {
		return nil, containermanager.ErrContainerNotFound
	}
	reply, err := e.ask(ctx, daemon.Request{Type: daemon.RequestInspect, ID: id})
	if err != nil {
		return nil, err
	}
	if reply.Box == nil {
		return nil, errors.New("the system daemon sent no box")
	}
	box := reply.Box
	e.mu.Lock()
	e.states[box.ID] = box.State
	e.mu.Unlock()
	return &containermanager.InspectResult{
		ContainerID: box.ID, ContainerStatus: box.Status, ContainerExitCode: box.ExitCode,
		CreationToken: box.CreationToken, ContainerCustomHomeSource: box.CustomHome, Rootful: true,
	}, nil
}

func (e *systemEngine) readyState(_ context.Context, _ string, inspect *containermanager.InspectResult) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.states[inspect.ContainerID]
}

func (e *systemEngine) setUp(context.Context, string) (bool, error) { return true, nil }

func (e *systemEngine) SessionProbe(ctx context.Context, containerID string, pids []int) (string, map[int]uint64, error) {
	reply, err := e.ask(ctx, daemon.Request{Type: daemon.RequestProbeSessions, ID: containerID, PIDs: pids})
	if err != nil {
		return "", nil, err
	}
	return reply.BootID, reply.Alive, nil
}

func (e *systemEngine) stop(ctx context.Context, _ string, inspect *containermanager.InspectResult) error {
	_, err := e.ask(ctx, daemon.Request{
		Type: daemon.RequestStop, ID: inspect.ContainerID, CreationToken: inspect.CreationToken,
	})
	return err
}

// remove has the system daemon remove the box, then cleans up on the host
// what a removal leaves: the home, exports, record, anchor and entry.
func (e *systemEngine) remove(
	ctx context.Context, name string, inspect *containermanager.InspectResult, removeHome bool, userHome string,
) error {
	owner := ExportOwner{Container: name, Manager: e.manager, Rootful: true}
	home := inspect.ContainerCustomHomeSource
	removeHome = removableHome(RmOptions{RemoveHome: removeHome, JSON: true}, home, owner, userHome)
	if _, err := e.ask(ctx, daemon.Request{
		Type: daemon.RequestRemove, ID: inspect.ContainerID, CreationToken: inspect.CreationToken,
	}); err != nil {
		return err
	}
	var homeErr error
	if removeHome {
		if err := os.RemoveAll(home); err != nil {
			homeErr = fmt.Errorf("remove home %s: %w", home, err)
		}
	}
	cleanupErr := cleanupRemovedBox(ctx, owner, inspect.Key(e.manager), inspect.CreationToken, true, true)
	return errors.Join(homeErr, cleanupErr)
}
