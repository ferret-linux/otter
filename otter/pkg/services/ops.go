package services

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
)

// ops runs a target init's own tools on its services.
type ops struct {
	h Host
	t Target
}

// unit is the name the init's tools know the service by.
func (o ops) unit(service string) string {
	if o.t.Init == Systemd {
		return service + ".service"
	}
	return service
}

func (o ops) run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := o.h.Run(ctx, name, args...)
	if err != nil {
		if detail := strings.TrimSpace(string(out)); detail != "" {
			return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, detail)
		}
		return "", fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// enabled reports whether the service starts at boot.
func (o ops) enabled(ctx context.Context, service string) bool {
	switch o.t.Init {
	case Systemd:
		out, _ := o.run(ctx, "systemctl", "is-enabled", o.unit(service))
		return out == "enabled"
	case OpenRC:
		return exists(o.h.path(path.Join("/etc/runlevels/default", service)))
	case Runit:
		return exists(o.h.path(path.Join(o.t.RunsvDir, service)))
	case Dinit:
		dir := o.dinitBootDir()
		return dir != "" && exists(o.h.path(path.Join(dir, service)))
	}
	return false
}

// enablesWhere says where enable registers a service to start at boot.
func (o ops) enablesWhere() string {
	switch o.t.Init {
	case Systemd:
		return "wanted by multi-user.target"
	case OpenRC:
		return "in the default runlevel"
	case Runit:
		return "linked into " + o.t.RunsvDir
	case Dinit:
		return "waited for by boot"
	}
	return ""
}

// active reports whether the init runs the service now.
func (o ops) active(ctx context.Context, service string) bool {
	switch o.t.Init {
	case Systemd:
		out, _ := o.run(ctx, "systemctl", "is-active", o.unit(service))
		return out == "active"
	case OpenRC:
		_, err := o.run(ctx, "rc-service", service, "status")
		return err == nil
	case Runit:
		out, _ := o.run(ctx, "sv", "status", path.Join(o.t.RunsvDir, service))
		return strings.HasPrefix(out, "run:")
	case Dinit:
		_, err := o.run(ctx, "dinitctl", "is-started", service)
		return err == nil
	}
	return false
}

// enable makes the service start at boot. On runit and dinit that also
// starts it.
func (o ops) enable(ctx context.Context, service string) error {
	var err error
	switch o.t.Init {
	case Systemd:
		_, err = o.run(ctx, "systemctl", "enable", o.unit(service))
	case OpenRC:
		_, err = o.run(ctx, "rc-update", "add", service, "default")
	case Runit:
		err = os.Symlink(path.Join(o.t.ServiceDir, service), o.h.path(path.Join(o.t.RunsvDir, service)))
	case Dinit:
		_, err = o.run(ctx, "dinitctl", "enable", service)
	}
	return err
}

// start starts the service.
func (o ops) start(ctx context.Context, service string) error {
	var err error
	switch o.t.Init {
	case Systemd:
		_, err = o.run(ctx, "systemctl", "start", o.unit(service))
	case OpenRC:
		_, err = o.run(ctx, "rc-service", service, "start")
	case Runit:
		// sv up needs the runsv that runsvdir starts for a new link.
		o.awaitRunsv(ctx, service, true)
		_, err = o.run(ctx, "sv", "up", path.Join(o.t.RunsvDir, service))
	case Dinit:
		_, err = o.run(ctx, "dinitctl", "start", service)
	}
	return err
}

// restart runs the service again from its current files.
func (o ops) restart(ctx context.Context, service string) error {
	var err error
	switch o.t.Init {
	case Systemd:
		_, err = o.run(ctx, "systemctl", "restart", o.unit(service))
	case OpenRC:
		_, err = o.run(ctx, "rc-service", service, "restart")
	case Runit:
		_, err = o.run(ctx, "sv", "restart", path.Join(o.t.RunsvDir, service))
	case Dinit:
		// dinit keeps a loaded service's settings until it is reloaded,
		// which it does only while the service is stopped.
		if err = o.stop(ctx, service); err == nil {
			if _, err = o.run(ctx, "dinitctl", "reload", service); err == nil {
				err = o.start(ctx, service)
			}
		}
	}
	return err
}

// stop stops the service.
func (o ops) stop(ctx context.Context, service string) error {
	var err error
	switch o.t.Init {
	case Systemd:
		_, err = o.run(ctx, "systemctl", "stop", o.unit(service))
	case OpenRC:
		_, err = o.run(ctx, "rc-service", service, "stop")
	case Runit:
		_, err = o.run(ctx, "sv", "down", path.Join(o.t.RunsvDir, service))
	case Dinit:
		_, err = o.run(ctx, "dinitctl", "stop", service)
	}
	return err
}

// disable stops the service starting at boot.
func (o ops) disable(ctx context.Context, service string) error {
	var err error
	switch o.t.Init {
	case Systemd:
		_, err = o.run(ctx, "systemctl", "disable", o.unit(service))
	case OpenRC:
		_, err = o.run(ctx, "rc-update", "del", service, "default")
	case Runit:
		// runsvdir stops a service whose link is gone. Its runsv writes
		// the service's state until it exits, so uninstall waits for that.
		err = os.Remove(o.h.path(path.Join(o.t.RunsvDir, service)))
		if err == nil && !o.awaitRunsv(ctx, service, false) {
			err = cmp.Or(ctx.Err(), fmt.Errorf("runsv still supervises %s after its link was removed", service))
		}
	case Dinit:
		_, err = o.run(ctx, "dinitctl", "disable", service)
	}
	return err
}

// reload has the init read changed service files; only systemd needs it.
func (o ops) reload(ctx context.Context) error {
	if o.t.Init != Systemd {
		return nil
	}
	_, err := o.run(ctx, "systemctl", "daemon-reload")
	return err
}

// dinitBootDir is the folder dinit enable links services into: the boot
// service's waits-for.d.
func (o ops) dinitBootDir() string {
	for _, dir := range []string{"/etc/dinit.d", "/run/dinit.d", "/usr/local/lib/dinit.d", "/lib/dinit.d",
		"/usr/lib/dinit.d"} {
		data, err := os.ReadFile(o.h.path(path.Join(dir, "boot")))
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				key, value, ok = strings.Cut(line, ":")
			}
			if ok && strings.TrimSpace(key) == "waits-for.d" {
				value = strings.TrimSpace(value)
				if !path.IsAbs(value) {
					value = path.Join(dir, value)
				}
				return value
			}
		}
		return ""
	}
	return ""
}

// awaitRunsv waits up to 15 seconds, runsvdir rescanning every five, until
// a runsv supervises the service or none does, and reports whether that
// happened before then or ctx ended.
func (o ops) awaitRunsv(ctx context.Context, service string, supervised bool) bool {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for range 30 {
		if o.supervised(service) == supervised {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
		}
	}
	return false
}

// supervised reports whether a runsv supervises the service: one holds the
// read end of its supervise/ok pipe, which is what sv checks too.
func (o ops) supervised(service string) bool {
	ok, err := os.OpenFile(o.h.path(path.Join(o.t.ServiceDir, service, "supervise", "ok")),
		os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	_ = ok.Close()
	return true
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return !errors.Is(err, os.ErrNotExist)
}
