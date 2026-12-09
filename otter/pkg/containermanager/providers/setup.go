//nolint:goconst // CLI flag strings are intentionally repeated per-provider; they may diverge independently
package providers

import (
	"context"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const readyMarkerPath = "/usr/lib/otter/container.ready"

type containerRunner func(ctx context.Context, args []string, opts runOptions) (string, error)

// hasOtterManagedMarker reports whether the container carries otter's marker
// directory. Setup watchers use this to avoid replayed log lines from a
// previous boot being mistaken for completion of the current one.
func hasOtterManagedMarker(ctx context.Context, run containerRunner, containerName string) bool {
	_, err := run(ctx, []string{"exec", containerName, "test", "-d", "/usr/lib/otter"}, runOptions{})
	return err == nil
}

// readyMarkerWrittenSince reports whether otter-init wrote container.ready
// after bootStart, the host time taken just before the engine started the
// container. Containers share the host clock, so the marker's mtime is
// directly comparable. A marker left by an earlier boot is older than
// bootStart and is ignored until otter-init rewrites it.
//
// GNU and busybox stat print the mtime with -c %Y; BSD stat (Chimera's
// userland) has no -c and uses -f %m instead. Asking only GNU-style made
// `otter start` wait forever on Chimera.
//
// The mtime is compared at whole-second precision because busybox stat has
// no sub-second format. That only matters if an earlier boot finished setup
// in the same second this one started, before otter-init removed its marker.
//
// Comparing against /proc/1 does not work: procfs sets a pid directory's
// mtime when its inode is first created, which can come after the marker was
// written, and with --pid host /proc/1 is the host's init.
type readyMarkerTime struct {
	at     time.Time
	subsec bool
}

// readyBootTime reads CLOCK_REALTIME_COARSE on Linux (with time.Now fallback)
// so bootStart uses the same kernel clock tick that updates inode mtimes,
// avoiding false misses when time.Now leads coarse VFS timestamps by 1-4ms.
func readyBootTime() time.Time {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_REALTIME_COARSE, &ts); err == nil {
		return time.Unix(ts.Sec, ts.Nsec)
	}
	return time.Now()
}

// parseReadyMarkerTime parses container stat output. Subsecond formats
// (GNU/BusyBox `stat -c %y` and BSD `stat -f %Fm`) prevent same-second stale
// markers from counting as ready; whole-second `stat -f %m` is kept as a
// last-resort fallback for BSD implementations without %Fm.
func parseReadyMarkerTime(raw string) (readyMarkerTime, bool) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return readyMarkerTime{}, false
	}
	if parsed, err := time.Parse("2006-01-02 15:04:05.999999999 -0700", line); err == nil {
		return readyMarkerTime{at: parsed, subsec: true}, true
	}
	if secStr, fracStr, hasDot := strings.Cut(line, "."); hasDot {
		sec, err := strconv.ParseInt(secStr, 10, 64)
		if err != nil {
			return readyMarkerTime{}, false
		}
		if len(fracStr) > 9 {
			fracStr = fracStr[:9]
		}
		for len(fracStr) < 9 {
			fracStr += "0"
		}
		nsec, err := strconv.ParseInt(fracStr, 10, 64)
		if err != nil || nsec < 0 {
			return readyMarkerTime{}, false
		}
		return readyMarkerTime{at: time.Unix(sec, nsec), subsec: true}, true
	}
	sec, err := strconv.ParseInt(line, 10, 64)
	if err != nil {
		return readyMarkerTime{}, false
	}
	return readyMarkerTime{at: time.Unix(sec, 0), subsec: false}, true
}

func readyMarkerWrittenSince(ctx context.Context, run containerRunner, containerName string, bootStart time.Time) bool {
	out, err := run(ctx, []string{
		"exec", containerName, "sh", "-c",
		`LC_ALL=C stat -c %y "$1" 2> /dev/null || stat -f %Fm "$1" 2> /dev/null || stat -f %m "$1"`,
		"sh", readyMarkerPath,
	}, runOptions{})
	if err != nil {
		return false
	}
	mtime, ok := parseReadyMarkerTime(out)
	if !ok {
		return false
	}
	if mtime.subsec {
		return !mtime.at.Before(bootStart)
	}
	return mtime.at.Unix() >= bootStart.Unix()
}
