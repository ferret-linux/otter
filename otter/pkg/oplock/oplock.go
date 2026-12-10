// Package oplock records which otter operation is working on a container,
// so other otter processes can report it (the restarting and removing
// states). An operation holds an exclusive flock on a per-container file
// for as long as it runs; readers probe it with a non-blocking shared lock.
// The kernel drops the lock when the holder exits, even if it is killed, so
// a leftover file never reports a stale operation. The last release deletes
// the file, so the folder only holds locks of running operations.
package oplock

import (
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

	"github.com/ferret-linux/otter/pkg/containermanager"
)

// maxOpLength bounds how much of a lock file is read back.
const maxOpLength = 64

// validID accepts container IDs (and names) without path separators or
// leading dots, so an ID can never address a file outside the lock dir.
var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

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

func path(containerID string) (string, error) {
	if !validID.MatchString(containerID) {
		return "", fmt.Errorf("invalid container id %q for an operation lock", containerID)
	}
	lockDir, err := dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(lockDir, containerID), nil
}

// held tracks the locks this process holds, so a nested Hold on the same
// container (a copy inside a remove, say) does not wait on its own flock.
//
//nolint:gochecknoglobals // process-wide: a flock belongs to the process
var (
	heldMu sync.Mutex
	held   = map[string]*heldLock{}
)

type heldLock struct {
	file  *os.File
	path  string
	count int
}

// Hold marks op (for example "restarting") as running on containerID until
// release is called. It waits if another otter process holds the lock. In
// the process that already holds it, Hold returns at once and the operation
// recorded by the outermost Hold stays in place.
func Hold(containerID, op string) (func(), error) {
	lockPath, err := path(containerID)
	if err != nil {
		return nil, err
	}
	heldMu.Lock()
	defer heldMu.Unlock()
	if lock, ok := held[containerID]; ok {
		lock.count++
		return releaser(containerID), nil
	}
	lockDir := filepath.Dir(lockPath)
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to create operation lock directory: %w", err)
	}
	if info, err := os.Lstat(lockDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("refusing to use operation lock directory %s", lockDir)
	}
	file, err := lockFile(lockPath)
	if err != nil {
		return nil, err
	}
	// A holder that was killed leaves its file and text behind.
	if err := file.Truncate(0); err == nil {
		_, _ = file.WriteAt([]byte(op), 0)
	}
	held[containerID] = &heldLock{file: file, path: lockPath, count: 1}
	return releaser(containerID), nil
}

// lockFile opens lockPath and takes its exclusive flock. A holder deletes
// the file on release, so a process that was waiting may hold a deleted
// file; it opens the path again until the file it locked is the one there.
func lockFile(lockPath string) (*os.File, error) {
	for {
		file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, fmt.Errorf("failed to open operation lock: %w", err)
		}
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("failed to take operation lock: %w", err)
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

// releaser returns a release for one Hold; the last one unlocks.
func releaser(containerID string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			heldMu.Lock()
			defer heldMu.Unlock()
			lock, ok := held[containerID]
			if !ok {
				return
			}
			lock.count--
			if lock.count > 0 {
				return
			}
			delete(held, containerID)
			// Deleting before unlocking means no other process can lock
			// this file and still find it at the path.
			_ = os.Remove(lock.path)
			_ = lock.file.Close()
		})
	}
}

// Wait blocks until no other otter process holds containerID's lock. It
// returns at once when this process holds it, or nobody does.
func Wait(containerID string) error {
	lockPath, err := path(containerID)
	if err != nil {
		return err
	}
	heldMu.Lock()
	_, mine := held[containerID]
	heldMu.Unlock()
	if mine {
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
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH); err != nil {
		return fmt.Errorf("failed to wait for operation lock: %w", err)
	}
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	return nil
}

// Current reports the operation a live otter process is running on
// containerID. held is false when no process holds the lock.
func Current(containerID string) (string, bool) {
	lockPath, err := path(containerID)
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
