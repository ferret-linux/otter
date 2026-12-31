// Package daemon holds what the otter daemons share with their clients: the
// endpoint a daemon serves on, the build ID both ends compare, the line
// protocol, and the store of box rows a daemon streams.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/reynard-linux/otter/pkg/atomicfile"
)

const (
	lockFile    = "daemon.lock"
	socketFile  = "daemon.sock"
	addressFile = "daemon.json"
)

// SystemDir is the system daemon's folder: its lock, socket and address.
const SystemDir = "/run/otter"

// RunningError is returned when another daemon already serves the folder.
type RunningError struct {
	// PID is the running daemon's, 0 when it has not published one yet.
	PID int
}

func (e *RunningError) Error() string {
	if e.PID == 0 {
		return "a daemon is already running here"
	}
	return fmt.Sprintf("a daemon is already running here (PID %d)", e.PID)
}

// Address is what a running daemon publishes beside its lock.
type Address struct {
	PID     int    `json:"pid"`
	BuildID string `json:"build_id"`
}

// Endpoint is a daemon's claim on its folder: the lock, the listening
// socket and the published address.
type Endpoint struct {
	dir      string
	shared   bool
	lock     *os.File
	listener *net.UnixListener
}

// Listen claims dir for a daemon built as buildID: it takes the folder's
// lock, listens on its socket and publishes the daemon's address. Another
// daemon holding the lock gives a *RunningError. A shared endpoint, the
// system daemon's, is one every account can reach and check.
func Listen(dir, buildID string, shared bool) (*Endpoint, error) {
	dirMode, fileMode := os.FileMode(0o700), os.FileMode(0o600)
	if shared {
		dirMode, fileMode = 0o755, 0o644
	}
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return nil, fmt.Errorf("make the daemon folder: %w", err)
	}
	// A folder made before keeps its mode otherwise.
	if err := os.Chmod(dir, dirMode); err != nil {
		return nil, fmt.Errorf("make the daemon folder: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_RDWR|os.O_CREATE|syscall.O_CLOEXEC, fileMode)
	if err != nil {
		return nil, fmt.Errorf("open the daemon lock: %w", err)
	}
	if err := takeLock(lock); err != nil {
		_ = lock.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			running := &RunningError{}
			if address, err := Published(dir); err == nil {
				running.PID = address.PID
			}
			return nil, running
		}
		return nil, fmt.Errorf("take the daemon lock: %w", err)
	}
	e := &Endpoint{dir: dir, shared: shared, lock: lock}
	if err := e.listen(buildID); err != nil {
		_ = e.Close()
		return nil, err
	}
	return e, nil
}

// takeLock takes the daemon lock, trying a few times: a status check holds
// it shared for an instant.
func takeLock(lock *os.File) error {
	var err error
	for range 5 {
		if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); !errors.Is(err, unix.EWOULDBLOCK) {
			return err //nolint:wrapcheck // the caller words it
		}
		time.Sleep(20 * time.Millisecond)
	}
	return err //nolint:wrapcheck // the caller words it
}

// listen binds the socket, left behind by a daemon that died if need be,
// and publishes the address.
func (e *Endpoint) listen(buildID string) error {
	err := throughDir(e.dir, func(dir string) error {
		path := filepath.Join(dir, socketFile)
		// The lock is ours, so a socket here belongs to a daemon that died.
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clear the old socket: %w", err)
		}
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
		if err != nil {
			return fmt.Errorf("listen on the daemon socket: %w", err)
		}
		listener.SetUnlinkOnClose(false)
		e.listener = listener
		if e.shared {
			// Every account may connect: each request is checked against
			// the client's UID.
			if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // see above
				return fmt.Errorf("open the daemon socket to every account: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	data, err := json.Marshal(Address{PID: os.Getpid(), BuildID: buildID})
	if err != nil {
		return fmt.Errorf("encode the daemon address: %w", err)
	}
	mode := os.FileMode(0o600)
	if e.shared {
		mode = 0o644
	}
	if err := atomicfile.Write(filepath.Join(e.dir, addressFile), data, mode); err != nil {
		return fmt.Errorf("publish the daemon address: %w", err)
	}
	return nil
}

// Accept waits for the next client and returns it with its UID.
func (e *Endpoint) Accept() (*net.UnixConn, int, error) {
	conn, err := e.listener.AcceptUnix()
	if err != nil {
		return nil, 0, err //nolint:wrapcheck // net's own error, checked with net.ErrClosed
	}
	uid, err := PeerUID(conn)
	if err != nil {
		_ = conn.Close()
		return nil, 0, err
	}
	return conn, uid, nil
}

// Close stops accepting clients, clears the published address and the
// socket, and releases the lock.
func (e *Endpoint) Close() error {
	var errs []error
	if e.listener != nil {
		errs = append(errs, e.listener.Close())
		errs = append(errs, removeIfThere(filepath.Join(e.dir, addressFile)))
		errs = append(errs, removeIfThere(filepath.Join(e.dir, socketFile)))
	}
	errs = append(errs, e.lock.Close())
	return errors.Join(errs...)
}

func removeIfThere(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err //nolint:wrapcheck // the path is in the error
	}
	return nil
}

// Published is the address a daemon published in dir.
func Published(dir string) (Address, error) {
	var address Address
	data, err := os.ReadFile(filepath.Join(dir, addressFile))
	if err != nil {
		return address, err //nolint:wrapcheck // callers test for os.ErrNotExist
	}
	if err := json.Unmarshal(data, &address); err != nil {
		return address, fmt.Errorf("read the daemon address: %w", err)
	}
	return address, nil
}

// Dial connects to the daemon serving dir.
func Dial(ctx context.Context, dir string) (*net.UnixConn, error) {
	var conn *net.UnixConn
	err := throughDir(dir, func(dir string) error {
		var dialer net.Dialer
		c, err := dialer.DialContext(ctx, "unix", filepath.Join(dir, socketFile))
		if err != nil {
			return err //nolint:wrapcheck // worded by the caller
		}
		conn, _ = c.(*net.UnixConn)
		return nil
	})
	return conn, err
}

// throughDir runs use with a short path to dir, through an open descriptor
// of it: a socket's path is limited to 108 bytes, which a long home passes.
// The errors of use name dir, not the short path.
func throughDir(dir string, use func(string) error) error {
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer unix.Close(fd)
	short := "/proc/self/fd/" + strconv.Itoa(fd)
	err = use(short)
	// The descriptor's number differs from one call to the next, and names
	// nothing to the user.
	if opErr, ok := errors.AsType[*net.OpError](err); ok {
		if addr, ok := opErr.Addr.(*net.UnixAddr); ok && strings.HasPrefix(addr.Name, short) {
			opErr.Addr = &net.UnixAddr{Name: dir + strings.TrimPrefix(addr.Name, short), Net: addr.Net}
		}
	}
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok && strings.HasPrefix(pathErr.Path, short) {
		pathErr.Path = dir + strings.TrimPrefix(pathErr.Path, short)
	}
	return err
}

// PeerUID is the UID of the process at the other end of conn.
func PeerUID(conn *net.UnixConn) (int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, fmt.Errorf("read the client's credentials: %w", err)
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return 0, fmt.Errorf("read the client's credentials: %w", err)
	}
	if credErr != nil {
		return 0, fmt.Errorf("read the client's credentials: %w", credErr)
	}
	return int(cred.Uid), nil
}
