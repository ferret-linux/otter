package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"

	"github.com/ferret-linux/otter/pkg/containermanager"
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
	case daemon.RequestInspect, daemon.RequestProbeSessions, daemon.RequestStop, daemon.RequestRemove:
		var req daemon.Request
		if err := json.Unmarshal(line, &req); err != nil {
			_ = c.Send(refusal("unreadable request"))
			return
		}
		_ = c.Send(d.boxRequest(ctx, req, uid))
	default:
		_ = c.Send(refusal("unknown request"))
	}
}

// boxRequest serves a request on one box. The box is read again by its
// full ID and must be the client's; stop and remove also need its creation
// token, so a box replaced since the client read it is never touched.
func (d *systemDaemon) boxRequest(ctx context.Context, req daemon.Request, uid int) daemon.BoxReply {
	cm, inspect, refusal := d.clientBox(ctx, req, uid)
	if refusal != nil {
		return boxReply(refusal)
	}
	switch req.Type {
	case daemon.RequestInspect:
		engineState, exitCode := containermanager.ParseEngineStatus(inspect.ContainerStatus)
		state := ResolveState(engineState, exitCode, "", false, func() (bool, bool) { return readyCheck(ctx, cm, req.ID) })
		reply := boxReply(nil)
		reply.Box = &daemon.Box{
			ID: inspect.ContainerID, Status: inspect.ContainerStatus, ExitCode: inspect.ContainerExitCode,
			State: state, CreationToken: inspect.CreationToken, CustomHome: inspect.ContainerCustomHomeSource,
		}
		return reply
	case daemon.RequestProbeSessions:
		bootID, alive, err := cm.SessionProbe(ctx, req.ID, req.PIDs)
		if err != nil {
			return boxReply(managerError(err))
		}
		reply := boxReply(nil)
		reply.BootID, reply.Alive = bootID, alive
		return reply
	}
	if req.CreationToken == "" || req.CreationToken != inspect.CreationToken {
		return boxReply(refused("the box's creation token differs: it is not the box you read"))
	}
	verb := verbRemoved
	var err error
	if req.Type == daemon.RequestStop {
		verb = verbStopped
		err = cm.Stop(ctx, []string{req.ID}, false)
	} else if err = cm.Remove(ctx, req.ID, containermanager.RmOptions{Force: true}); err == nil {
		removePrivateImage(ctx, cm, inspect.PrivateImage, true)
	}
	if err != nil {
		return boxReply(managerError(err))
	}
	name := req.ID
	if row, ok := d.store.Row(daemon.Key{Manager: req.Manager, Rootful: true, ID: req.ID}); ok {
		name = row.Name
	}
	fmt.Fprintf(d.log, "%s %s (%s) for UID %d\n", verb, name, req.Manager, uid)
	return boxReply(nil)
}

// clientBox reads the box req names, on its engine, and refuses it unless
// it is there under that full ID and is the client's.
func (d *systemDaemon) clientBox(
	ctx context.Context, req daemon.Request, uid int,
) (containermanager.ContainerManager, *containermanager.InspectResult, *daemon.Error) {
	var cm containermanager.ContainerManager
	for _, scope := range d.scopes {
		if scope.key.Manager == req.Manager {
			cm = scope.cm
		}
	}
	if cm == nil {
		return nil, nil, refused("no engine named " + strconv.Quote(req.Manager))
	}
	inspect, err := cm.InspectContainer(ctx, req.ID)
	switch {
	case errors.Is(err, containermanager.ErrContainerNotFound) || (err == nil && (req.ID == "" || inspect.ContainerID != req.ID)):
		return nil, nil, refused("no box has the ID " + strconv.Quote(req.ID))
	case err != nil:
		return nil, nil, managerError(err)
	case uid != 0 && inspect.OwnerUID != strconv.Itoa(uid):
		return nil, nil, refused("the box is another account's")
	}
	return cm, inspect, nil
}

// boxReply is a box request's reply: ok, or failed with err.
func boxReply(err *daemon.Error) daemon.BoxReply {
	if err != nil {
		return daemon.BoxReply{Type: daemon.TypeError, Errors: []daemon.Error{*err}}
	}
	return daemon.BoxReply{Type: daemon.TypeOK, Errors: []daemon.Error{}}
}

func refused(detail string) *daemon.Error {
	return &daemon.Error{StatusCode: daemon.CodeRefused, Detail: detail}
}

func managerError(err error) *daemon.Error {
	return &daemon.Error{StatusCode: StatusCodeManagerError, Detail: SanitizeDetail(err.Error())}
}

// ownedBy keeps the rows of the boxes uid owns; root owns every box.
func ownedBy(uid int) func(daemon.Row) bool {
	if uid == 0 {
		return nil
	}
	owner := strconv.Itoa(uid)
	return func(row daemon.Row) bool { return row.OwnerUID == owner }
}
