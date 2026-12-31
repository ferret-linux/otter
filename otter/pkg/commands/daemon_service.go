package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/services"
	"github.com/reynard-linux/otter/pkg/ui"
)

// DaemonServiceOptions are the options of otter daemon install and
// uninstall.
type DaemonServiceOptions struct {
	Account  string
	Init     string
	RunitDir string
	// Path is the user daemon's PATH, found by the account that asked; the
	// install finds it itself when empty.
	Path               string
	Replace, EnableNow bool
	NoApply, JSON      bool
}

// systemPath is the PATH after the engines' own folders.
const systemPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// ServiceAccount is the account a daemon service is for: the one named,
// else the one otter acts for.
func ServiceAccount(ctx context.Context, named string) (string, error) {
	u, err := serviceUser(ctx, named)
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

// serviceUser is ServiceAccount's account.
func serviceUser(ctx context.Context, named string) (*user.User, error) {
	account := cmp.Or(named, userenv.LoadTargetUserEnvironment(ctx).User)
	if err := services.CheckAccount(account); err != nil {
		return nil, err //nolint:wrapcheck // worded by services
	}
	u, err := user.Lookup(account)
	if err != nil {
		return nil, fmt.Errorf("find the account %s: %w", account, err)
	}
	if u.Uid == "0" {
		return nil, errors.New("root's boxes are the system daemon's: name the account whose user daemon to install " +
			"with --account")
	}
	return u, nil
}

// EnginePath is the user daemon's PATH: the folders of the installed
// engines, then the usual system folders.
func EnginePath() string {
	var dirs []string
	for _, name := range []string{"podman", "docker", "nerdctl"} {
		if p, err := exec.LookPath(name); err == nil {
			if abs, err := filepath.Abs(filepath.Dir(p)); err == nil && !slices.Contains(dirs, abs) {
				dirs = append(dirs, abs)
			}
		}
	}
	for _, dir := range filepath.SplitList(systemPath) {
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(filepath.ListSeparator))
}

// RunDaemonInstall installs the system daemon's service and the account's
// user daemon's, and with EnableNow registers and starts them.
func RunDaemonInstall(ctx context.Context, w io.Writer, opts DaemonServiceOptions) error {
	const command = "daemon install"
	host := serviceHost()
	target, units, err := serviceUnits(ctx, host, opts)
	if err != nil {
		return failServices(w, command, opts, err)
	}
	if !opts.JSON {
		warnLoginEngines(host, target.Init, units[1].Account)
	}
	steps, err := services.PlanInstall(ctx, host, services.InstallOptions{
		Target: target, System: units[0], User: units[1], Replace: opts.Replace, EnableNow: opts.EnableNow,
		Running: runningDaemon,
	})
	if err != nil {
		return failServices(w, command, opts, err)
	}
	return reportServices(ctx, w, command, target.Init, steps, opts)
}

// RunDaemonUninstall stops and removes the account's user daemon service,
// and the system daemon's with the last account's.
func RunDaemonUninstall(ctx context.Context, w io.Writer, opts DaemonServiceOptions) error {
	const command = "daemon uninstall"
	account, err := ServiceAccount(ctx, opts.Account)
	if err != nil {
		return failServices(w, command, opts, err)
	}
	steps, err := services.PlanUninstall(ctx, serviceHost(), account)
	if err != nil {
		return failServices(w, command, opts, err)
	}
	return reportServices(ctx, w, command, "", steps, opts)
}

func serviceHost() services.Host {
	return services.Host{Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}}
}

// serviceUnits resolves the init and the system and user daemons to
// install.
func serviceUnits(ctx context.Context, host services.Host, opts DaemonServiceOptions) (
	services.Target, [2]services.Unit, error,
) {
	var units [2]services.Unit
	u, err := serviceUser(ctx, opts.Account)
	if err != nil {
		return services.Target{}, units, err
	}
	target, err := services.Detect(host, services.Init(opts.Init), opts.RunitDir)
	if err != nil {
		return services.Target{}, units, err //nolint:wrapcheck // worded by services
	}
	exe, err := os.Executable()
	if err != nil {
		return services.Target{}, units, fmt.Errorf("find otter's executable: %w", err)
	}
	path := cmp.Or(opts.Path, EnginePath())
	units[0] = services.Unit{Executable: exe, Path: path}
	units[1] = services.Unit{Account: u.Username, Home: u.HomeDir, Executable: exe, Path: path}
	return target, units, nil
}

// runningDaemon is the PID of the unit's daemon, zero when none runs.
func runningDaemon(u services.Unit) int {
	dir := daemon.SystemDir
	if u.Account != "" {
		var err error
		if dir, err = hoststate.DirFor(u.Home); err != nil {
			return 0
		}
	}
	if running, err := daemon.Running(dir); err != nil || !running {
		return 0
	}
	address, err := daemon.Published(dir)
	if err != nil {
		return 0
	}
	return address.PID
}

// warnLoginEngines warns that a rootless docker or nerdctl starts only
// with the account's login, so the user daemon waits for it until then.
func warnLoginEngines(host services.Host, init services.Init, account string) {
	var engines []string
	for engine, script := range map[string]string{"docker": "dockerd-rootless.sh", "nerdctl": "containerd-rootless.sh"} {
		if _, err := exec.LookPath(script); err == nil {
			engines = append(engines, "rootless "+engine)
		}
	}
	if len(engines) == 0 {
		return
	}
	slices.Sort(engines)
	what, start, them := engines[0]+" starts", "it", "it"
	if len(engines) > 1 {
		what, them = strings.Join(engines, " and ")+" start", "them"
		start = them
	}
	if init != services.Systemd {
		ui.DefaultLogger.Warn(what + " with " + account + "'s login: until then the user daemon reports " +
			"engine_not_running for " + them)
		return
	}
	if _, err := os.Stat(filepath.Join(host.Root, "/var/lib/systemd/linger", account)); err != nil {
		ui.DefaultLogger.Warn(what + " with " + account + "'s login: 'loginctl enable-linger " + account +
			"' starts " + start + " at boot")
	}
}

// reportServices applies the steps unless only planning, and reports
// each.
func reportServices(ctx context.Context, w io.Writer, command string, init services.Init, steps []services.Step,
	opts DaemonServiceOptions,
) error {
	done, err := len(steps), error(nil)
	if !opts.NoApply {
		done, err = services.Apply(ctx, steps)
	}
	results := make([]ActionResult, 0, len(steps))
	for i, s := range steps {
		row := ActionResult{Name: cmp.Or(s.Path, s.Service, string(init)), Manager: managerHost, Rootful: true,
			Action: s.Kind, Status: ActionUnchanged, Detail: s.Detail}
		switch {
		case !s.Change:
		case opts.NoApply:
			row.Status = ActionWouldChange
		case i < done:
			row.Status = ActionChanged
		case i == done:
			row.Status, row.StatusCode, row.Detail = ActionFailed, StatusCodeManagerError, SanitizeDetail(err.Error())
		default:
			row.Status, row.Detail = ActionSkipped, "not reached: an earlier step failed"
		}
		results = append(results, row)
	}
	envelope := NewActionEnvelope(command, opts.NoApply, results, nil)
	if opts.JSON {
		return WriteActionEnvelopeResult(w, envelope, err, ActionEnvelopeScope{Manager: managerHost, Rootful: true},
			command+" failed")
	}
	for _, r := range envelope.Results {
		line := r.Action + " " + r.Name + ": " + strings.ReplaceAll(r.Status, "_", " ")
		if r.Detail != "" && r.Status != ActionFailed {
			line += " (" + r.Detail + ")"
		}
		fmt.Fprintln(w, line)
	}
	if err != nil {
		return fmt.Errorf("%s failed: %w", command, err)
	}
	return nil
}

// failServices reports an install or uninstall that couldn't be planned.
func failServices(w io.Writer, command string, opts DaemonServiceOptions, err error) error {
	if !opts.JSON {
		return err
	}
	envelope := NewActionEnvelope(command, opts.NoApply, nil, []ActionError{{
		Manager: managerHost, Rootful: true, StatusCode: StatusCodeInvalidState, Detail: SanitizeDetail(err.Error()),
	}})
	if writeErr := WriteActionEnvelope(w, envelope); writeErr != nil {
		return writeErr
	}
	return fmt.Errorf("%s failed: %w", command, err)
}
