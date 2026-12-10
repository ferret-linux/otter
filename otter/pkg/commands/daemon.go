package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/daemon"
	"github.com/ferret-linux/otter/pkg/hoststate"
)

// executableCheck is how often a daemon looks for an upgrade replacing its
// executable.
const executableCheck = 2 * time.Second

// UserDaemonOptions is what otter daemon run needs.
type UserDaemonOptions struct {
	// Installed are the engines found on the host; Build makes a manager
	// for each.
	Installed []string
	Build     ManagerFactory
	// Log hears the daemon's diagnostics.
	Log io.Writer
}

// userDaemon serves an account's boxes from the account's machine folder.
type userDaemon struct {
	dir     string
	buildID string
	uid     int
	store   *daemon.Store
	log     io.Writer
	scopes  []*daemonScope
}

// RunUserDaemon runs the account's user daemon until ctx ends or an
// upgrade replaces otter.
func RunUserDaemon(ctx context.Context, opts UserDaemonOptions) error {
	if len(opts.Installed) == 0 {
		return errNoEngines
	}
	dir, err := hoststate.DirFor(userenv.LoadTargetUserEnvironment(ctx).Home)
	if err != nil {
		return err //nolint:wrapcheck // worded by hoststate
	}
	buildID, err := daemon.BuildID()
	if err != nil {
		return err //nolint:wrapcheck // worded by daemon
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find otter's executable: %w", err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return fmt.Errorf("find otter's executable: %w", err)
	}
	endpoint, err := daemon.Listen(dir, buildID)
	if running, ok := errors.AsType[*daemon.RunningError](err); ok {
		return fmt.Errorf("the user daemon is already running (PID %d)", running.PID)
	}
	if err != nil {
		return err //nolint:wrapcheck // worded by daemon
	}
	defer endpoint.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	replaced, err := daemon.WatchExecutable(ctx, exe, executableCheck)
	if err != nil {
		return err //nolint:wrapcheck // worded by daemon
	}

	d := &userDaemon{dir: dir, buildID: buildID, uid: os.Getuid(), store: daemon.NewStore(), log: opts.Log}
	ensureRuntimeDir()
	first := make(chan bool, len(opts.Installed))
	var scopes sync.WaitGroup
	for _, manager := range opts.Installed {
		cm, err := opts.Build(manager, false, "")
		if err != nil {
			return fmt.Errorf("set up %s: %w", manager, err)
		}
		scope := newDaemonScope(daemon.ScopeKey{Manager: manager}, cm, d.store, dir, d.log)
		d.scopes = append(d.scopes, scope)
		scopes.Go(func() { scope.run(ctx, first) })
		scopes.Go(func() { scope.schedule(ctx) })
	}
	// Scopes stop before the daemon returns, which needs ctx cancelled first.
	defer func() {
		cancel()
		scopes.Wait()
	}()
	go d.accept(ctx, endpoint)
	fmt.Fprintf(d.log, "otter user daemon serving %s\n", dir)
	return d.wait(ctx, first, replaced)
}

// wait waits for the scopes' first reads, then for the daemon to be
// stopped or its executable replaced. A daemon none of whose scopes could
// be read gives up.
func (d *userDaemon) wait(ctx context.Context, first <-chan bool, replaced <-chan struct{}) error {
	failed := 0
	for range d.scopes {
		select {
		case ok := <-first:
			if !ok {
				failed++
			}
		case <-ctx.Done():
			return nil
		}
	}
	if failed == len(d.scopes) {
		return errEveryScopeFailed(d.store)
	}
	select {
	case <-ctx.Done():
		fmt.Fprintln(d.log, "otter user daemon stopping")
		return nil
	case <-replaced:
		fmt.Fprintln(d.log, "otter user daemon stopping: an upgrade replaced otter")
		return nil
	}
}

// ensureRuntimeDir gives the engines the account's runtime folder when it
// exists and the daemon started without one: rootless docker and nerdctl
// find their engine through it.
func ensureRuntimeDir() {
	if os.Getenv("XDG_RUNTIME_DIR") != "" {
		return
	}
	dir := "/run/user/" + strconv.Itoa(os.Getuid())
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		_ = os.Setenv("XDG_RUNTIME_DIR", dir)
	}
}

// accept serves clients until ctx ends.
func (d *userDaemon) accept(ctx context.Context, endpoint *daemon.Endpoint) {
	for {
		conn, uid, err := endpoint.Accept()
		if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
			return
		}
		if err != nil {
			fmt.Fprintf(d.log, "accept a client: %v\n", err)
			continue
		}
		go d.serve(ctx, conn, uid)
	}
}

// serve answers one client's request.
func (d *userDaemon) serve(ctx context.Context, raw *net.UnixConn, uid int) {
	c := daemon.NewConn(raw, daemon.MaxRequest)
	defer c.Close()
	if uid != d.uid {
		_ = c.Send(refusal("the user daemon serves only its own account"))
		return
	}
	if err := daemon.Greet(c, d.buildID, daemon.KindUser); err != nil {
		return
	}
	line, err := c.Receive()
	if err != nil {
		return
	}
	switch daemon.TypeOf(line) {
	case daemon.RequestStatus:
		_ = c.Send(d.status())
	case daemon.RequestSubscribe:
		d.stream(ctx, c)
	case daemon.RequestRunPass:
		_ = c.Send(d.runPass(ctx))
	default:
		_ = c.Send(refusal("unknown request"))
	}
}

func refusal(detail string) daemon.Reply {
	return daemon.Reply{Type: daemon.TypeError, Errors: []daemon.Error{{StatusCode: daemon.CodeRefused, Detail: detail}}}
}

// status is the daemon's status.
func (d *userDaemon) status() daemon.Status {
	scopes, errs := d.store.Scopes()
	state := daemon.ScopesState(scopes)
	return daemon.Status{
		Type:    daemon.TypeStatus,
		State:   state,
		Daemons: []daemon.Instance{{Kind: daemon.KindUser, State: state}},
		Scopes:  scopes,
		Errors:  errs,
	}
}

// stream sends the client a snapshot, then each change, until either end
// goes.
func (d *userDaemon) stream(ctx context.Context, c *daemon.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		// A client says nothing more: its leaving ends the stream.
		_, _ = c.Receive()
		cancel()
	}()
	sub := d.store.Subscribe()
	defer sub.Close()
	for {
		update, err := sub.Next(ctx)
		if err != nil {
			return
		}
		if err := c.Send(update); err != nil {
			return
		}
	}
}
