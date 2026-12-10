package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Host is the machine services are installed on. Root prefixes every path
// otter reads or writes, empty on the real host; Run runs an init's tool
// and returns what it printed.
type Host struct {
	Root string
	Run  func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// path is the host path p under the host's root.
func (h Host) path(p string) string { return filepath.Join(h.Root, p) }

// Target is where services go: the init, its service folder and, for
// runit, the folder its runsvdir supervises.
type Target struct {
	Init       Init
	ServiceDir string
	RunsvDir   string
}

// ErrUnsupportedInit is returned for an init otter has no services for.
var ErrUnsupportedInit = errors.New("otter installs services for systemd, OpenRC, runit and dinit only: " +
	"supervise 'otter daemon run --system' as root and 'otter daemon run' as each account yourself")

// Detect resolves the host's active init, or init when it is named, and
// its folders. runsvDir names runit's supervised folder when it can't be
// told.
func Detect(h Host, init Init, runsvDir string) (Target, error) {
	if init == "" || string(init) == Auto {
		var err error
		if init, err = activeInit(h); err != nil {
			return Target{}, err
		}
	}
	switch init {
	case Systemd:
		return Target{Init: init, ServiceDir: "/etc/systemd/system"}, nil
	case OpenRC:
		return Target{Init: init, ServiceDir: "/etc/init.d"}, nil
	case Dinit:
		return Target{Init: init, ServiceDir: "/etc/dinit.d"}, nil
	case Runit:
		t := Target{Init: init, ServiceDir: "/etc/sv"}
		if isDir(h.path("/etc/runit/sv")) {
			t.ServiceDir = "/etc/runit/sv"
		}
		var err error
		t.RunsvDir, err = runitDir(h, runsvDir)
		return t, err
	}
	return Target{}, fmt.Errorf("unknown init %q: use one of systemd, openrc, runit or dinit", init)
}

// activeInit is the init running as PID 1.
func activeInit(h Host) (Init, error) {
	comm, err := os.ReadFile(h.path("/proc/1/comm"))
	if err != nil {
		return "", fmt.Errorf("find the host's init: %w", err)
	}
	name := strings.TrimSpace(string(comm))
	switch {
	case name == "systemd" || isDir(h.path("/run/systemd/system")):
		return Systemd, nil
	case name == "dinit":
		return Dinit, nil
	case name == "runit" || name == "runit-init":
		return Runit, nil
	case name == "openrc-init" || isDir(h.path("/run/openrc")):
		return OpenRC, nil
	}
	return "", fmt.Errorf("the host's init is %s: %w", name, ErrUnsupportedInit)
}

// runitDir is the folder runit's runsvdir supervises, where a service is
// linked to run it: the one named, else the one runsvdir runs on, which
// must be kept across boots.
func runitDir(h Host, named string) (string, error) {
	if named != "" {
		if !isDir(h.path(named)) {
			return "", fmt.Errorf("--runit-dir %s is not a folder", named)
		}
		return named, nil
	}
	dirs := runsvdirFolders(h)
	switch len(dirs) {
	case 0:
		return "", errors.New("runit's runsvdir isn't running: name the folder it supervises with --runit-dir")
	case 1:
	default:
		return "", fmt.Errorf("runsvdir supervises %s: name the one to use with --runit-dir",
			strings.Join(dirs, " and "))
	}
	// A link made under /run, a tmpfs, would be gone after a reboot.
	resolved, err := filepath.EvalSymlinks(h.path(dirs[0]))
	if err != nil {
		return "", fmt.Errorf("read runit's folder %s: %w", dirs[0], err)
	}
	resolved = "/" + strings.TrimPrefix(strings.TrimPrefix(resolved, h.Root), "/")
	if resolved == "/run" || strings.HasPrefix(resolved, "/run/") {
		return "", fmt.Errorf("runsvdir supervises %s, which is not kept across boots: "+
			"name the folder linked there at boot with --runit-dir", dirs[0])
	}
	return resolved, nil
}

// runsvdirFolders are the folders running runsvdir processes supervise.
func runsvdirFolders(h Host) []string {
	procs, _ := filepath.Glob(h.path("/proc/[0-9]*/cmdline"))
	var dirs []string
	for _, proc := range procs {
		data, err := os.ReadFile(proc)
		if err != nil {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		if filepath.Base(args[0]) != "runsvdir" {
			continue
		}
		// runsvdir [-P] dir [log]
		for _, arg := range args[1:] {
			if arg != "-P" {
				if !slices.Contains(dirs, arg) {
					dirs = append(dirs, arg)
				}
				break
			}
		}
	}
	slices.Sort(dirs)
	return dirs
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
