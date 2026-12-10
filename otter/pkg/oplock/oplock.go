// Package oplock records which otter operation is working on a box, so
// other otter processes and flows can report it (the restarting and
// removing states) and wait for it. An operation holds an exclusive flock
// on a per-box file for as long as it runs; readers probe it with a
// non-blocking shared lock. The kernel drops the lock when the holder
// exits, even if it is killed, so a leftover file never reports a stale
// operation. The release deletes the file, so the folder only holds locks
// of running operations.
//
// A flock belongs to an open file, so two flows in one process that each
// open the file exclude each other as two processes do. A flow that
// already holds a box's lock passes the context Hold returned to the
// operations it runs, and their Hold and Wait on that box return at once.
package oplock

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

// maxOpLength bounds how much of a lock file is read back.
const maxOpLength = 64

// pollInterval is how often a waiting Hold or Wait tries the lock again;
// polling, unlike a blocking flock, stops when the context ends.
const pollInterval = 20 * time.Millisecond

// validName accepts lock file names without path separators or leading
// dots, so a key can never address a file outside the lock dir.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// dir returns the ops folder in otter's data dir. The runtime dir differs
// between a desktop session, an ssh login and a service (or is unset), so
// locks kept there would not exclude each other; the home is the same.
func dir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		u, uerr := user.Current()
		if uerr != nil || u.HomeDir == "" {
			return "", fmt.Errorf("failed to find the home directory for operation locks: %w", err)
		}
		home = u.HomeDir
	}
	return filepath.Join(containermanager.OtterDataDir(home), "ops"), nil
}

func path(key containermanager.BoxKey) (string, error) {
	name := key.String()
	if key.ID == "" || !validName.MatchString(name) {
		return "", fmt.Errorf("invalid box id %q for an operation lock", key.ID)
	}
	lockDir, err := dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(lockDir, name), nil
}

// heldKey is the context key for the locks a flow holds.
type heldKey struct{}

// heldLocks is one lock a flow holds, linked to the ones it held before.
type heldLocks struct {
	key    containermanager.BoxKey
	parent *heldLocks
}

// holds reports whether ctx carries key's lock.
func holds(ctx context.Context, key containermanager.BoxKey) bool {
	for h, _ := ctx.Value(heldKey{}).(*heldLocks); h != nil; h = h.parent {
		if h.key == key {
			return true
		}
	}
	return false
}

// Hold marks op (for example "restarting") as running on the box until
// release is called, and returns a context that carries the lock. It
// waits while another flow holds the lock, until ctx ends. On a context
// that already carries the lock it returns at once, and the operation
// recorded by the outer Hold stays in place.
func Hold(ctx context.Context, key containermanager.BoxKey, op string) (context.Context, func(), error) {
	lockPath, err := path(key)
	if err != nil {
		return ctx, nil, err
	}
	if holds(ctx, key) {
		return ctx, func() {}, nil
	}
	lockDir := filepath.Dir(lockPath)
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return ctx, nil, fmt.Errorf("failed to create operation lock directory: %w", err)
	}
	if info, err := os.Lstat(lockDir); err != nil || !info.IsDir() {
		return ctx, nil, fmt.Errorf("refusing to use operation lock directory %s", lockDir)
	}
	file, err := lockFile(ctx, lockPath)
	if err != nil {
		return ctx, nil, err
	}
	// A holder that was killed leaves its file and text behind.
	if err := file.Truncate(0); err == nil {
		_, _ = file.WriteAt([]byte(op), 0)
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			// Deleting before unlocking means no other flow can lock this
			// file and still find it at the path.
			_ = os.Remove(lockPath)
			_ = file.Close()
		})
	}
	parent, _ := ctx.Value(heldKey{}).(*heldLocks)
	return context.WithValue(ctx, heldKey{}, &heldLocks{key: key, parent: parent}), release, nil
}

// lockFile opens lockPath and takes its exclusive flock. A holder deletes
// the file on release, so a flow that was waiting may hold a deleted file;
// it opens the path again until the file it locked is the one there.
func lockFile(ctx context.Context, lockPath string) (*os.File, error) {
	for {
		file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, fmt.Errorf("failed to open operation lock: %w", err)
		}
		if err := flockWait(ctx, file, syscall.LOCK_EX); err != nil {
			_ = file.Close()
			return nil, err
		}
		locked, lerr := file.Stat()
		current, cerr := os.Lstat(lockPath)
		if lerr == nil && cerr == nil && os.SameFile(locked, current) {
			return file, nil
		}
		_ = file.Close()
		if lerr != nil {
			return nil, fmt.Errorf("failed to check operation lock: %w", lerr)
		}
		if cerr != nil && !errors.Is(cerr, fs.ErrNotExist) {
			return nil, fmt.Errorf("failed to check operation lock: %w", cerr)
		}
	}
}

// flockWait takes how (LOCK_EX or LOCK_SH) on file, trying again every
// pollInterval until it succeeds or ctx ends.
func flockWait(ctx context.Context, file *os.File, how int) error {
	for {
		err := syscall.Flock(int(file.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("failed to take operation lock: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for operation lock: %w", ctx.Err())
		case <-time.After(pollInterval):
		}
	}
}

// Wait blocks until no other flow holds the box's lock, or ctx ends. It
// returns at once on a context that carries the lock, or when nobody
// holds it.
func Wait(ctx context.Context, key containermanager.BoxKey) error {
	lockPath, err := path(key)
	if err != nil {
		return err
	}
	if holds(ctx, key) {
		return nil
	}
	file, err := os.OpenFile(lockPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to open operation lock: %w", err)
	}
	defer func() { _ = file.Close() }()
	return flockWait(ctx, file, syscall.LOCK_SH)
}

// Current reports the operation a live flow is running on the box. held
// is false when nobody holds the lock.
func Current(key containermanager.BoxKey) (string, bool) {
	lockPath, err := path(key)
	if err != nil {
		return "", false
	}
	file, err := os.OpenFile(lockPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		return "", false
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		return "", false
	}
	buf := make([]byte, maxOpLength)
	n, err := file.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, fs.ErrClosed) {
		return "", false
	}
	if n == 0 {
		// Locked but not written yet: the holder is between flock and write.
		return "", false
	}
	return string(buf[:n]), true
}
