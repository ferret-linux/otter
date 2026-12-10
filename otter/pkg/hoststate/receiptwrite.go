package hoststate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ferret-linux/otter/pkg/atomicfile"
)

// ErrRevoked is a session start refused because the host revoked its token.
var ErrRevoked = errors.New("otter cancelled this session before it started")

// receiptMode lets the host read a receipt whoever in the box wrote it.
const receiptMode = 0o644

// WriteStart claims a session's token in the receipt folder dir. Only the
// first of the session and a host revocation claims it: a revoked token
// gets ErrRevoked.
func WriteStart(dir string, start StartReceipt) error {
	created, err := claim(dir, start)
	if err != nil {
		return err
	}
	if !created {
		return ErrRevoked
	}
	return nil
}

// Revoke claims a session's token for the host, so a session that has not
// started never will, and reports whether it did; false means the session
// started first.
func Revoke(dir, token string) (bool, error) {
	return claim(dir, StartReceipt{Token: token, Revoked: true})
}

// claim creates start's receipt and reports whether this call created it.
func claim(dir string, start StartReceipt) (bool, error) {
	if !validToken.MatchString(start.Token) {
		return false, fmt.Errorf("invalid session token %q", start.Token)
	}
	data, err := json.Marshal(start)
	if err != nil {
		return false, fmt.Errorf("encode the start receipt: %w", err)
	}
	err = atomicfile.Create(filepath.Join(dir, start.Token+".start"), data, receiptMode)
	switch {
	case errors.Is(err, fs.ErrExist):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("write the start receipt: %w", err)
	}
	return true, nil
}

// WriteEnd records in the receipt folder dir that a session ended.
func WriteEnd(dir string, end EndReceipt) error {
	if !validToken.MatchString(end.Token) {
		return fmt.Errorf("invalid session token %q", end.Token)
	}
	data, err := json.Marshal(end)
	if err != nil {
		return fmt.Errorf("encode the end receipt: %w", err)
	}
	if err := atomicfile.Write(filepath.Join(dir, end.Token+".end"), data, receiptMode); err != nil {
		return fmt.Errorf("write the end receipt: %w", err)
	}
	return nil
}

// ProcessStart is the start time, in clock ticks since boot, of the process
// whose /proc/<pid>/stat is stat: with the boot ID, it tells a process from
// a later one with the same PID.
func ProcessStart(stat string) (uint64, error) {
	// The command name, in parentheses, may hold spaces and parentheses;
	// the fields after it are plain. starttime is the 22nd field, the 20th
	// after the name.
	name := strings.LastIndexByte(stat, ')')
	if name < 0 {
		return 0, fmt.Errorf("unexpected process stat %q", stat)
	}
	fields := strings.Fields(stat[name+1:])
	if len(fields) < 20 {
		return 0, fmt.Errorf("unexpected process stat %q", stat)
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("unexpected process start %q: %w", fields[19], err)
	}
	return ticks, nil
}

// BootID is the kernel's boot ID, the same in and out of a box; empty when
// it can't be read.
func BootID() string {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// SelfStart is ProcessStart for this process.
func SelfStart() (uint64, error) {
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0, fmt.Errorf("read the process start: %w", err)
	}
	return ProcessStart(string(stat))
}
