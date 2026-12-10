package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"

	"github.com/ferret-linux/otter/pkg/daemon"
)

// SystemDaemonOptions is what otter daemon run --system needs.
type SystemDaemonOptions struct {
	// Dir is the daemon's folder, daemon.SystemDir.
	Dir string
	// Installed are the engines found on the host; Build makes a manager
	// for each.
	Installed []string
	Build     ManagerFactory
	// Log hears the daemon's diagnostics.
	Log io.Writer
}

// systemDaemon runs the rootful engines' work for each account on the
// account's own boxes. It writes in no home and reads no file a box
// writes.
type systemDaemon struct {
	daemonCore
}

// errSystemNeedsRoot is a system daemon started by an account.
var errSystemNeedsRoot = errors.New("the system daemon runs as root: sudo otter daemon run --system")

// RunSystemDaemon runs the host's system daemon until ctx ends or an
// upgrade replaces otter.
func RunSystemDaemon(ctx context.Context, opts SystemDaemonOptions) error {
	if os.Geteuid() != 0 {
		return errSystemNeedsRoot
	}
	d, err := newSystemDaemon(opts)
	if err != nil {
		return err
	}
	return d.serveScopes(ctx, opts.Dir, true, d.serve)
}

// newSystemDaemon is a system daemon with a rootful scope per engine.
func newSystemDaemon(opts SystemDaemonOptions) (*systemDaemon, error) {
	if len(opts.Installed) == 0 {
		return nil, errNoEngines
	}
	d := &systemDaemon{daemonCore: newDaemonCore(daemon.KindSystem, opts.Log)}
	for _, manager := range opts.Installed {
		cm, err := opts.Build(manager, true, "")
		if err != nil {
			return nil, fmt.Errorf("set up %s: %w", manager, err)
		}
		scope := newDaemonScope(daemon.ScopeKey{Manager: manager, Rootful: true}, cm, d.store, "", d.log)
		scope.system = true
		d.scopes = append(d.scopes, scope)
	}
	return d, nil
}

// serve answers one client's request, on the boxes the client owns.
func (d *systemDaemon) serve(ctx context.Context, raw *net.UnixConn, uid int) {
	c := daemon.NewConn(raw, daemon.MaxRequest)
	defer c.Close()
	if err := daemon.Greet(c, d.buildID, daemon.KindSystem); err != nil {
		return
	}
	line, err := c.Receive()
	if err != nil {
		return
	}
	switch daemon.TypeOf(line) {
	case daemon.RequestSubscribe:
		d.stream(ctx, c, ownedBy(uid))
	default:
		_ = c.Send(refusal("unknown request"))
	}
}

// ownedBy keeps the rows of the boxes uid owns; root owns every box.
func ownedBy(uid int) func(daemon.Row) bool {
	if uid == 0 {
		return nil
	}
	owner := strconv.Itoa(uid)
	return func(row daemon.Row) bool { return row.OwnerUID == owner }
}
