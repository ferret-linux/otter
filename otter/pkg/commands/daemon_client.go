package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/ui"
)

// ErrDaemonRequestFailed is returned after a daemon request's failure was
// written as JSON.
var ErrDaemonRequestFailed = errors.New("the daemon request failed")

// systemDaemonDir is where commands look for the system daemon.
//
//nolint:gochecknoglobals // probes point it at a scratch folder: the real one is root's
var systemDaemonDir = daemon.SystemDir

// openUserDaemon connects to the account's user daemon and asks it for
// request.
func openUserDaemon(ctx context.Context, request string) (*daemon.Conn, error) {
	dir, err := machineDir(ctx)
	if err != nil {
		return nil, err
	}
	buildID, err := daemon.BuildID()
	if err != nil {
		return nil, err //nolint:wrapcheck // worded by daemon
	}
	c, err := daemon.Open(ctx, dir, buildID, daemon.KindUser)
	if err != nil {
		return nil, withDaemonHint(err)
	}
	if err := c.Send(daemon.Request{Type: request}); err != nil {
		_ = c.Close()
		return nil, &daemon.Error{StatusCode: daemon.CodeUnavailable, Detail: err.Error()}
	}
	return c, nil
}

// withDaemonHint adds what to do to a daemon error.
func withDaemonHint(err error) error {
	daemonErr, ok := errors.AsType[*daemon.Error](err)
	if !ok {
		return err
	}
	hinted := *daemonErr
	switch daemonErr.StatusCode {
	case daemon.CodeUnavailable:
		hinted.Detail += "; start it with 'otter daemon run'"
	case daemon.CodeOutdated:
		hinted.Detail = "the user daemon runs another build of otter: stop it and run 'otter daemon run' again"
	}
	return &hinted
}

// RunDaemonStatus prints the daemons' status. A user daemon that is
// confirmed stopped is a status, not an error.
func RunDaemonStatus(ctx context.Context, w io.Writer, jsonOutput bool) error {
	status, err := daemonStatus(ctx)
	if err != nil {
		return failRequest(w, jsonOutput, err)
	}
	if jsonOutput {
		return writeJSONLine(w, status)
	}
	for _, instance := range status.Daemons {
		fmt.Fprintf(w, "%s daemon: %s\n", instance.Kind, instance.State)
	}
	if len(status.Scopes) == 0 {
		return nil
	}
	errs := map[daemon.ScopeKey]string{}
	for _, e := range status.Errors {
		errs[daemon.ScopeKey{Manager: e.Manager, Rootful: e.Rootful != nil && *e.Rootful}] = e.Detail
	}
	t := ui.NewTable(w, "MANAGER", "MODE", "STATE", "LAST READ")
	for _, scope := range status.Scopes {
		last := "-"
		if scope.LastReconciledAt != nil {
			last = scope.LastReconciledAt.Local().Format("15:04:05")
		}
		state := scope.State
		if detail := errs[scope.Key()]; detail != "" {
			state += ": " + detail
		}
		t.AddRow([]string{scope.Manager, scopeMode(scope.Rootful), state, last}, nil)
	}
	t.Render()
	return nil
}

func scopeMode(rootful bool) string {
	if rootful {
		return "rootful"
	}
	return "rootless"
}

func daemonStatus(ctx context.Context) (daemon.Status, error) {
	c, err := openUserDaemon(ctx, daemon.RequestStatus)
	if err != nil {
		if daemonErr, ok := errors.AsType[*daemon.Error](err); ok && daemonErr.StatusCode == daemon.CodeUnavailable {
			if stopped, _ := userDaemonStopped(ctx); stopped {
				return daemon.Status{
					State: daemon.StateStopped,
					Daemons: []daemon.Instance{
						{Kind: daemon.KindUser, State: daemon.StateStopped},
						{Kind: daemon.KindSystem, State: systemDaemonState(ctx)},
					},
					Scopes: []daemon.Scope{},
					Errors: []daemon.Error{},
				}, nil
			}
		}
		return daemon.Status{}, err
	}
	defer c.Close()
	var status daemon.Status
	if err := c.ReceiveInto(&status); err != nil {
		return daemon.Status{}, userDaemonFailed(err)
	}
	status.Type = ""
	return status, nil
}

// userDaemonFailed is a failed reply of the user daemon as a daemon error:
// its own, or daemon_unavailable.
func userDaemonFailed(err error) error {
	if _, ok := errors.AsType[*daemon.Error](err); ok {
		return err
	}
	return &daemon.Error{StatusCode: daemon.CodeUnavailable, Detail: "the user daemon: " + err.Error()}
}

// systemDaemonState is the system daemon's state as a client of it sees it:
// stopped, ready when it answers, unreachable when it doesn't.
func systemDaemonState(ctx context.Context) string {
	if running, err := daemon.Running(systemDaemonDir); err == nil && !running {
		return daemon.StateStopped
	}
	buildID, err := daemon.BuildID()
	if err != nil {
		return daemon.StateUnreachable
	}
	c, err := daemon.Open(ctx, systemDaemonDir, buildID, daemon.KindSystem)
	if err != nil {
		return daemon.StateUnreachable
	}
	_ = c.Close()
	return daemon.StateReady
}

// userDaemonStopped reports whether no user daemon holds the account's
// folder: it is stopped, not unreachable.
func userDaemonStopped(ctx context.Context) (bool, error) {
	dir, err := machineDir(ctx)
	if err != nil {
		return false, err
	}
	running, err := daemon.Running(dir)
	return !running && err == nil, err //nolint:wrapcheck // worded by daemon
}

// failRequest reports a request the daemon couldn't serve: in JSON, one
// envelope with no results and the typed error.
func failRequest(w io.Writer, jsonOutput bool, err error) error {
	if !jsonOutput {
		return err
	}
	daemonErr, ok := errors.AsType[*daemon.Error](err)
	if !ok {
		daemonErr = &daemon.Error{StatusCode: daemon.CodeUnavailable, Detail: err.Error()}
	}
	_ = writeJSONLine(w, struct {
		Results []daemon.Row   `json:"results"`
		Errors  []daemon.Error `json:"errors"`
		Scopes  []daemon.Scope `json:"scopes"`
	}{[]daemon.Row{}, []daemon.Error{*daemonErr}, []daemon.Scope{}})
	return ErrDaemonRequestFailed
}

func writeJSONLine(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode the output: %w", err)
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write the output: %w", err)
	}
	return nil
}

// RunDaemonWatch streams the account's boxes until ctx ends or the daemon
// goes: in JSON the daemon's lines as they come, otherwise the list, drawn
// again after each change. redraw clears the terminal before each drawing.
func RunDaemonWatch(ctx context.Context, w io.Writer, jsonOutput, redraw bool) error {
	ctx, cancel := untilReaderGone(ctx, w)
	defer cancel()
	c, err := openUserDaemon(ctx, daemon.RequestSubscribe)
	if err != nil {
		return failRequest(w, jsonOutput, err)
	}
	defer c.Close()
	go func() {
		<-ctx.Done()
		_ = c.Close()
	}()
	rows := map[daemon.Key]daemon.Row{}
	failures := map[daemon.ScopeKey]string{}
	for {
		line, err := c.Receive()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lost the user daemon: %w", err)
		}
		if err := daemon.ReplyError(line); err != nil {
			return failRequest(w, jsonOutput, err)
		}
		if jsonOutput {
			if _, err := w.Write(append(line, '\n')); err != nil {
				return fmt.Errorf("write the output: %w", err)
			}
			continue
		}
		var update daemon.Update
		if err := json.Unmarshal(line, &update); err != nil {
			return fmt.Errorf("read the user daemon's update: %w", err)
		}
		rows = applyUpdate(rows, update)
		failures = applyFailures(failures, update)
		if redraw {
			fmt.Fprint(w, "\033[H\033[2J")
		} else {
			fmt.Fprintln(w)
		}
		printWatchRows(w, rows, failures)
	}
}

// readerCheck is how often a watch looks for a reader gone from its output.
const readerCheck = time.Second

// untilReaderGone returns a context that also ends once nothing reads w, a
// pipe or terminal: a watch writes only on a change, so it would otherwise
// outlive the program reading it until the next one.
func untilReaderGone(ctx context.Context, w io.Writer) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	file, ok := w.(*os.File)
	if !ok {
		return ctx, cancel
	}
	go func() {
		// A pipe whose reader closed, or a terminal hung up, polls as an
		// error or hang-up with no events asked for.
		fds := []unix.PollFd{{Fd: int32(file.Fd())}} //nolint:gosec // a descriptor fits an int32
		for ctx.Err() == nil {
			n, err := unix.Poll(fds, int(readerCheck.Milliseconds()))
			if err != nil && !errors.Is(err, unix.EINTR) {
				return
			}
			if n > 0 && fds[0].Revents&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
				cancel()
				return
			}
		}
	}()
	return ctx, cancel
}

// applyUpdate applies an update to a client's rows.
func applyUpdate(rows map[daemon.Key]daemon.Row, update daemon.Update) map[daemon.Key]daemon.Row {
	if update.Type == daemon.TypeSnapshot {
		rows = map[daemon.Key]daemon.Row{}
	}
	for _, row := range update.Results {
		rows[row.Key()] = row
	}
	for _, key := range update.Removed {
		delete(rows, key)
	}
	return rows
}

// applyFailures applies an update to the failures of a client's scopes.
func applyFailures(failures map[daemon.ScopeKey]string, update daemon.Update) map[daemon.ScopeKey]string {
	if update.Type == daemon.TypeSnapshot {
		failures = map[daemon.ScopeKey]string{}
	}
	for _, scope := range update.Scopes {
		delete(failures, scope.Key())
	}
	for _, e := range update.Errors {
		if e.Rootful != nil {
			failures[daemon.ScopeKey{Manager: e.Manager, Rootful: *e.Rootful}] = e.Detail
		}
	}
	return failures
}

// printWatchRows draws rows as otter list does, then each failed scope.
func printWatchRows(w io.Writer, rows map[daemon.Key]daemon.Row, failures map[daemon.ScopeKey]string) {
	sorted := slices.SortedFunc(maps.Values(rows), func(a, b daemon.Row) int {
		return strings.Compare(a.Manager+"\x00"+a.Name, b.Manager+"\x00"+b.Name)
	})
	t := ui.NewTable(w, "ID", "NAME", "STATE", "IMAGE", "MANAGER")
	for _, row := range sorted {
		var info EphemeralInfo
		_ = json.Unmarshal(row.Ephemeral, &info)
		name, nameColor := listName(row.Name, info.Policy)
		state, stateColor := formatState(row.State)
		manager := row.Manager
		if row.Rootful {
			manager += " (rootful)"
		}
		t.AddRow([]string{shortID(row.ID), name, state, ui.TrimImageRef(row.Image), manager},
			[]func(string) string{ui.Dim, nameColor, stateColor, ui.Dim, ui.Dim})
	}
	t.Render()
	for _, key := range slices.SortedFunc(maps.Keys(failures), func(a, b daemon.ScopeKey) int {
		return strings.Compare(a.Manager, b.Manager)
	}) {
		fmt.Fprintf(w, "%s (%s): %s\n", key.Manager, scopeMode(key.Rootful), failures[key])
	}
}

// requireDaemons fails unless the daemons that remove an ephemeral box once
// it is made are running: the account's user daemon, and for a rootful box
// the system daemon too.
func requireDaemons(ctx context.Context, rootful bool) error {
	stopped, err := userDaemonStopped(ctx)
	if err != nil {
		return fmt.Errorf("find the user daemon: %w", err)
	}
	if stopped {
		return errors.New("ephemeral boxes need the user daemon, which removes them: start it with 'otter daemon run'")
	}
	if !rootful {
		return nil
	}
	running, err := daemon.Running(systemDaemonDir)
	if err != nil {
		return fmt.Errorf("find the system daemon: %w", err)
	}
	if !running {
		return errors.New("rootful ephemeral boxes also need the system daemon, which removes them for the user daemon: " +
			"start it with 'sudo otter daemon run --system'")
	}
	return nil
}

// requestUserPass asks the user daemon to apply every ephemeral box's
// policy now, and returns what it did.
func requestUserPass(ctx context.Context) (passReply, error) {
	c, err := openUserDaemon(ctx, daemon.RequestRunPass)
	if err != nil {
		return passReply{}, err
	}
	defer c.Close()
	var reply passReply
	if err := c.ReceiveInto(&reply); err != nil {
		return passReply{}, userDaemonFailed(err)
	}
	return reply, nil
}
