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

// daemonCore is what the two daemons share: their kind and build, the
// rows they serve and the scopes that keep them.
type daemonCore struct {
	kind    string
	buildID string
	store   *daemon.Store
	log     io.Writer
	scopes  []*daemonScope
}

func newDaemonCore(kind string, log io.Writer) daemonCore {
	return daemonCore{kind: kind, store: daemon.NewStore(), log: log}
}

// userDaemon serves an account's boxes from the account's machine folder.
type userDaemon struct {
	daemonCore

	uid int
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
	d := &userDaemon{daemonCore: newDaemonCore(daemon.KindUser, opts.Log), uid: os.Getuid()}
	ensureRuntimeDir()
	for _, manager := range opts.Installed {
		cm, err := opts.Build(manager, false, "")
		if err != nil {
			return fmt.Errorf("set up %s: %w", manager, err)
		}
		d.scopes = append(d.scopes, newDaemonScope(daemon.ScopeKey{Manager: manager}, cm, d.store, dir, d.log))
	}
	return d.serveScopes(ctx, dir, false, d.serve)
}

// serveScopes runs the daemon on its endpoint in dir until ctx ends or an
// upgrade replaces otter: it keeps its scopes current, runs their passes
// when they have a record folder, and answers each client with serve.
func (d *daemonCore) serveScopes(
	ctx context.Context, dir string, shared bool, serve func(context.Context, *net.UnixConn, int),
) error {
	buildID, err := daemon.BuildID()
	if err != nil {
		return err //nolint:wrapcheck // worded by daemon
	}
	d.buildID = buildID
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find otter's executable: %w", err)
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return fmt.Errorf("find otter's executable: %w", err)
	}
	endpoint, err := daemon.Listen(dir, buildID, shared)
	if running, ok := errors.AsType[*daemon.RunningError](err); ok {
		return fmt.Errorf("the %s daemon is already running (PID %d)", d.kind, running.PID)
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

	first := make(chan bool, len(d.scopes))
	var scopes sync.WaitGroup
	for _, scope := range d.scopes {
		scopes.Go(func() { scope.run(ctx, first) })
		if !scope.system {
			scopes.Go(func() { scope.schedule(ctx) })
		}
	}
	// Scopes stop before the daemon returns, which needs ctx cancelled first.
	defer func() {
		cancel()
		scopes.Wait()
	}()
	go d.accept(ctx, endpoint, serve)
	fmt.Fprintf(d.log, "otter %s daemon serving %s\n", d.kind, dir)
	return d.wait(ctx, first, replaced)
}

// wait waits for the scopes' first reads, then for the daemon to be
// stopped or its executable replaced. A daemon none of whose scopes could
// be read gives up.
func (d *daemonCore) wait(ctx context.Context, first <-chan bool, replaced <-chan struct{}) error {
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
		fmt.Fprintf(d.log, "otter %s daemon stopping\n", d.kind)
		return nil
	case <-replaced:
		fmt.Fprintf(d.log, "otter %s daemon stopping: an upgrade replaced otter\n", d.kind)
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

// accept serves clients with serve until ctx ends.
func (d *daemonCore) accept(
	ctx context.Context, endpoint *daemon.Endpoint, serve func(context.Context, *net.UnixConn, int),
) {
	for {
		conn, uid, err := endpoint.Accept()
		if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
			return
		}
		if err != nil {
			fmt.Fprintf(d.log, "accept a client: %v\n", err)
			continue
		}
		go serve(ctx, conn, uid)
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
		d.stream(ctx, c, nil)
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

// stream sends the client a snapshot, then each change, of the rows keep
// keeps (nil: every row), until either end goes.
func (d *daemonCore) stream(ctx context.Context, c *daemon.Conn, keep func(daemon.Row) bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		// A client says nothing more: its leaving ends the stream.
		_, _ = c.Receive()
		cancel()
	}()
	sub := d.store.Subscribe(keep)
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
