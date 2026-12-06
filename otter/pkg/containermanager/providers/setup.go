//nolint:goconst // CLI flag strings are intentionally repeated per-provider; they may diverge independently
package providers

import (
	"context"
	"strconv"
	"strings"
	"time"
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
func readyMarkerWrittenSince(ctx context.Context, run containerRunner, containerName string, bootStart time.Time) bool {
	out, err := run(ctx, []string{
		"exec", containerName, "sh", "-c", `stat -c %Y "$1" 2> /dev/null || stat -f %m "$1"`, "sh", readyMarkerPath,
	}, runOptions{})
	if err != nil {
		return false
	}
	mtime, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	return err == nil && mtime >= bootStart.Unix()
}
