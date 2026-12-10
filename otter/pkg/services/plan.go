package services

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"

	"github.com/ferret-linux/otter/pkg/atomicfile"
)

// The kinds of step an install or uninstall takes.
const (
	StepWrite   = "write"
	StepRemove  = "remove"
	StepRecord  = "record"
	StepReload  = "reload"
	StepEnable  = "enable"
	StepStart   = "start"
	StepRestart = "restart"
	StepStop    = "stop"
	StepDisable = "disable"
)

// Step is one step of an install or uninstall: Change is false when the
// host is already as the step would leave it.
type Step struct {
	Service string
	Kind    string
	Path    string
	Change  bool
	Detail  string
	do      func(context.Context) error
}

// Apply takes the steps that change something, in order, and returns the
// steps it took and the first failure.
func Apply(ctx context.Context, steps []Step) (int, error) {
	for i, s := range steps {
		if !s.Change || s.do == nil {
			continue
		}
		if err := s.do(ctx); err != nil {
			return i, fmt.Errorf("%s %s: %w", s.Kind, cmp.Or(s.Path, s.Service), err)
		}
	}
	return len(steps), nil
}

// InstallOptions are what an install writes and starts.
type InstallOptions struct {
	Target Target
	System Unit
	User   Unit
	// Replace updates files an earlier install wrote; EnableNow registers
	// and starts the services.
	Replace, EnableNow bool
	// Running returns the PID of the unit's daemon, zero when none runs.
	Running func(Unit) int
}

// PlanInstall returns the steps that install the system daemon's service
// and the user daemon's.
func PlanInstall(ctx context.Context, h Host, o InstallOptions) ([]Step, error) {
	records, err := loadRecords(h)
	if err != nil {
		return nil, err
	}
	op := ops{h, o.Target}
	units := []Unit{o.System, o.User}
	var steps []Step
	changed := map[string]bool{}
	for _, u := range units {
		files, fileChange, err := planFiles(h, o, u, records)
		if err != nil {
			return nil, err
		}
		steps = append(steps, files...)
		changed[u.ServiceName(o.Target.Init)] = fileChange
	}
	if o.Target.Init == Systemd && (changed[o.System.ServiceName(Systemd)] || changed[o.User.ServiceName(Systemd)]) {
		steps = append(steps, Step{Kind: StepReload, Change: true, do: op.reload})
	}
	if !o.EnableNow {
		return steps, nil
	}
	for _, u := range units {
		service := u.ServiceName(o.Target.Init)
		active := op.active(ctx, service)
		if !active && o.Running != nil {
			if pid := o.Running(u); pid != 0 {
				return nil, fmt.Errorf("%s isn't running, but a daemon started by hand is (PID %d): "+
					"stop it, then install again", service, pid)
			}
		}
		steps = append(steps, Step{Service: service, Kind: StepEnable, Change: !op.enabled(ctx, service),
			Detail: op.enablesWhere(), do: func(ctx context.Context) error { return op.enable(ctx, service) }})
		start := Step{Service: service, Kind: StepStart, Change: !active,
			do: func(ctx context.Context) error { return op.start(ctx, service) }}
		if active && changed[service] {
			start = Step{Service: service, Kind: StepRestart, Change: true,
				do: func(ctx context.Context) error { return op.restart(ctx, service) }}
		}
		steps = append(steps, start)
	}
	return steps, nil
}

// planFiles returns the steps that write the unit's service files and its
// record, and whether a file changes.
func planFiles(h Host, o InstallOptions, u Unit, records map[string]*Record) ([]Step, bool, error) {
	t := o.Target
	files, err := Render(t.Init, t.ServiceDir, u)
	if err != nil {
		return nil, false, err
	}
	service := u.ServiceName(t.Init)
	old := records[u.Account]
	if old != nil && old.Init != t.Init {
		return nil, false, fmt.Errorf("%s is installed for %s: uninstall it first", service, old.Init)
	}
	record := Record{Init: t.Init, Service: service, Account: u.Account, Executable: u.Executable,
		Arguments: daemonArgs(u), ServiceDir: t.ServiceDir, RunsvDir: t.RunsvDir}
	var steps []Step
	changed := false
	for i, f := range files {
		record.Files = append(record.Files, RecordFile{Path: f.Path, SHA256: hash(f.Data)})
		step := Step{Service: service, Kind: StepWrite, Path: f.Path}
		if i == 0 {
			step.Detail = runs(u)
		}
		cur, err := os.ReadFile(h.path(f.Path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			step.Change = true
		case err != nil:
			return nil, false, fmt.Errorf("read %s: %w", f.Path, err)
		case bytes.Equal(cur, f.Data):
			step.Change = !hasMode(h.path(f.Path), f.Mode)
		case !ownedFile(records, f.Path, cur):
			return nil, false, fmt.Errorf("%s isn't as otter wrote it: move it away, then install again", f.Path)
		case !o.Replace:
			return nil, false, fmt.Errorf("%s is from an earlier install: --replace updates it", f.Path)
		default:
			step.Change = true
		}
		if step.Change {
			changed = true
			step.do = func(context.Context) error { return writeFile(h, f) }
		}
		steps = append(steps, step)
	}
	// A file the old record has that this install doesn't write.
	for _, f := range oldFiles(old, files) {
		cur, err := os.ReadFile(h.path(f.Path))
		if err != nil {
			continue
		}
		if !ownedFile(records, f.Path, cur) {
			steps = append(steps, Step{Service: service, Kind: StepRemove, Path: f.Path,
				Detail: "kept: changed since otter wrote it"})
			continue
		}
		if !o.Replace {
			return nil, false, fmt.Errorf("%s is from an earlier install: --replace removes it", f.Path)
		}
		changed = true
		p := f.Path
		steps = append(steps, Step{Service: service, Kind: StepRemove, Path: p, Change: true,
			do: func(context.Context) error { return os.Remove(h.path(p)) }})
	}
	steps = append(steps, Step{Service: service, Kind: StepRecord, Path: recordPath(u.Account),
		Change: old == nil || !reflect.DeepEqual(*old, record),
		do:     func(context.Context) error { return writeRecord(h, record) }})
	return steps, changed, nil
}

// PlanUninstall returns the steps that stop and remove the account's user
// daemon service, and the system daemon's with the last account's.
func PlanUninstall(ctx context.Context, h Host, account string) ([]Step, error) {
	records, err := loadRecords(h)
	if err != nil {
		return nil, err
	}
	user := records[account]
	if user == nil {
		return []Step{{Kind: StepRemove, Path: recordPath(account),
			Detail: "no user daemon service is installed for " + account}}, nil
	}
	going := []*Record{user}
	others := 0
	for name := range records {
		if name != "" && name != account {
			others++
		}
	}
	if others == 0 && records[""] != nil {
		going = append(going, records[""])
	}
	var steps []Step
	removed := false
	for _, r := range going {
		delete(records, r.Account)
	}
	for _, r := range going {
		s, gone := planRemove(ctx, h, r, records)
		steps = append(steps, s...)
		removed = removed || gone
	}
	if user.Init == Systemd && removed {
		op := ops{h, Target{Init: Systemd}}
		steps = append(steps, Step{Kind: StepReload, Change: true, do: op.reload})
	}
	return steps, nil
}

// planRemove returns the steps that stop, disable and remove one service;
// remaining are the records that stay. It reports whether a file goes.
func planRemove(ctx context.Context, h Host, r *Record, remaining map[string]*Record) ([]Step, bool) {
	op := ops{h, Target{Init: r.Init, ServiceDir: r.ServiceDir, RunsvDir: r.RunsvDir}}
	service := r.Service
	steps := []Step{
		{Service: service, Kind: StepStop, Change: op.active(ctx, service),
			do: func(ctx context.Context) error { return op.stop(ctx, service) }},
		{Service: service, Kind: StepDisable, Change: op.enabled(ctx, service),
			do: func(ctx context.Context) error { return op.disable(ctx, service) }},
	}
	removed := false
	for _, f := range r.Files {
		step := Step{Service: service, Kind: StepRemove, Path: f.Path}
		cur, err := os.ReadFile(h.path(f.Path))
		switch {
		case err != nil:
			step.Detail = "already gone"
		case listedFile(remaining, f.Path):
			step.Detail = "kept: another service uses it"
		case !ownedFile(map[string]*Record{"": r}, f.Path, cur) && !ownedFile(remaining, f.Path, cur):
			step.Detail = "kept: changed since otter wrote it"
		default:
			step.Change, removed = true, true
			p := f.Path
			step.do = func(context.Context) error { return os.Remove(h.path(p)) }
		}
		steps = append(steps, step)
	}
	if r.Init == Runit {
		// runsv leaves its state in the service folder.
		dir := path.Join(r.ServiceDir, service)
		steps = append(steps, Step{Service: service, Kind: StepRemove, Path: dir, Change: isDir(h.path(dir)),
			do: func(context.Context) error { return removeRunitDir(h.path(dir)) }})
	}
	steps = append(steps, Step{Service: service, Kind: StepRecord, Path: recordPath(r.Account), Change: true,
		do: func(context.Context) error { return os.Remove(h.path(recordPath(r.Account))) }})
	return steps, removed
}

// removeRunitDir removes runsv's state from a runit service folder, then
// the folder and its log folder if nothing else is left: a file kept
// because it was edited keeps its folder.
func removeRunitDir(dir string) error {
	for _, sub := range []string{"supervise", "log/supervise"} {
		if err := os.RemoveAll(path.Join(dir, sub)); err != nil {
			return fmt.Errorf("remove runsv's state: %w", err)
		}
	}
	for _, d := range []string{path.Join(dir, "log"), dir} {
		if entries, err := os.ReadDir(d); err == nil && len(entries) == 0 {
			if err := os.Remove(d); err != nil {
				return fmt.Errorf("remove %s: %w", d, err)
			}
		}
	}
	return nil
}

// loadRecords reads every service record, keyed by account; the system
// daemon's under "".
func loadRecords(h Host) (map[string]*Record, error) {
	accounts, err := userAccounts(h)
	if err != nil {
		return nil, err
	}
	records := map[string]*Record{}
	for _, account := range append([]string{""}, accounts...) {
		r, err := loadRecord(h, account)
		if err != nil {
			return nil, err
		}
		if r != nil {
			records[account] = r
		}
	}
	return records, nil
}

// ownedFile reports whether a record lists the file at p as holding data.
func ownedFile(records map[string]*Record, p string, data []byte) bool {
	for _, r := range records {
		if r.owns(p, data) {
			return true
		}
	}
	return false
}

// listedFile reports whether a record lists a file at p.
func listedFile(records map[string]*Record, p string) bool {
	for _, r := range records {
		if r.lists(p) {
			return true
		}
	}
	return false
}

// oldFiles are the files of an old record an install no longer writes.
func oldFiles(old *Record, files []File) []RecordFile {
	if old == nil {
		return nil
	}
	var gone []RecordFile
	for _, f := range old.Files {
		if !slices.ContainsFunc(files, func(n File) bool { return n.Path == f.Path }) {
			gone = append(gone, f)
		}
	}
	return gone
}

func writeFile(h Host, f File) error {
	p := h.path(f.Path)
	// Service folders are world-readable, as the init's own are.
	if err := os.MkdirAll(path.Dir(p), 0o755); err != nil { //nolint:gosec // see above
		return fmt.Errorf("make %s: %w", path.Dir(f.Path), err)
	}
	if err := atomicfile.Write(p, f.Data, fs.FileMode(f.Mode)); err != nil {
		return fmt.Errorf("write %s: %w", f.Path, err)
	}
	return nil
}

func writeRecord(h Host, r Record) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the service record: %w", err)
	}
	return writeFile(h, File{Path: recordPath(r.Account), Mode: 0o644, Data: append(data, '\n')})
}

func hasMode(p string, mode uint32) bool {
	info, err := os.Stat(p)
	return err == nil && uint32(info.Mode().Perm()) == mode
}
