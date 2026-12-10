package hoststate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	// maxSessions bounds the sessions one box's record holds, so a box
	// whose sessions never finish can't grow its record without end.
	maxSessions = 256
	// maxReceiptSize bounds how much of a receipt file is read.
	maxReceiptSize = 4 << 10
)

// validToken matches the tokens otter issues (crypto/rand.Text): session
// tokens and creation tokens alike.
var validToken = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// ErrTooManySessions refuses a session in a box whose record already holds
// maxSessions.
var ErrTooManySessions = errors.New("the box has too many sessions that otter has not seen end")

// Session is an otter session admitted into a box: reserved before the
// engine launches it, started once its start receipt arrives.
type Session struct {
	// Generation is the box's policy generation when the session was
	// admitted, empty for a box that was not ephemeral then.
	Generation string    `json:"generation,omitempty"`
	Reserved   time.Time `json:"reserved"`
	Started    time.Time `json:"started,omitzero"`
	PID        int       `json:"pid,omitempty"`
	StartTicks uint64    `json:"start_ticks,omitempty"`
	BootID     string    `json:"boot_id,omitempty"`
}

// StartReceipt is what the in-box session helper writes as a session
// starts: the process and the boot it runs in. One the host wrote, Revoked,
// keeps a session that never started from starting.
type StartReceipt struct {
	Token      string    `json:"token"`
	PID        int       `json:"pid,omitempty"`
	StartTicks uint64    `json:"start_ticks,omitempty"`
	BootID     string    `json:"boot_id,omitempty"`
	Time       time.Time `json:"time,omitzero"`
	Revoked    bool      `json:"revoked,omitempty"`
}

// EndReceipt is what the helper writes when the session's command ends.
type EndReceipt struct {
	Token  string    `json:"token"`
	Status int       `json:"status"`
	Time   time.Time `json:"time"`
}

// Receipts are the receipts found in a box's receipt folder. Invalid holds
// the names of files that are not well-formed receipts.
type Receipts struct {
	Starts  map[string]StartReceipt
	Ends    map[string]EndReceipt
	Invalid []string
}

// ReceiptDir is the folder, in the machine folder dir, a box made with
// this creation token writes its receipts into.
func ReceiptDir(dir, creationToken string) (string, error) {
	if !validToken.MatchString(creationToken) {
		return "", fmt.Errorf("invalid creation token %q", creationToken)
	}
	return filepath.Join(dir, "receipts", creationToken), nil
}

// MakeReceiptDir creates the receipt folder of a box about to be made with
// this creation token, private to the user.
func MakeReceiptDir(dir, creationToken string) (string, error) {
	receipts, err := ReceiptDir(dir, creationToken)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(receipts, 0o700); err != nil {
		return "", fmt.Errorf("create the receipt folder: %w", err)
	}
	return receipts, nil
}

// RemoveReceiptDir deletes the receipt folder of a box that is gone.
func RemoveReceiptDir(dir, creationToken string) error {
	receipts, err := ReceiptDir(dir, creationToken)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(receipts); err != nil {
		return fmt.Errorf("remove the receipt folder: %w", err)
	}
	return nil
}

// Admit reserves a session for token, in the box's current policy
// generation.
func (r *Record) Admit(token string, now time.Time) error {
	if !validToken.MatchString(token) {
		return fmt.Errorf("invalid session token %q", token)
	}
	if _, ok := r.Sessions[token]; ok {
		return fmt.Errorf("session %s is already admitted", token)
	}
	if len(r.Sessions) >= maxSessions {
		return ErrTooManySessions
	}
	if r.Sessions == nil {
		r.Sessions = map[string]Session{}
	}
	session := Session{Reserved: now}
	if r.Ephemeral != nil {
		session.Generation = r.Ephemeral.Generation
	}
	r.Sessions[token] = session
	return nil
}

// Retire drops a session that never ran, counting nothing.
func (r *Record) Retire(token string) bool {
	if _, ok := r.Sessions[token]; !ok {
		return false
	}
	delete(r.Sessions, token)
	return true
}

// Complete ends a session at end, clamped to the time it was reserved and
// now: a session only counts toward the policy generation it was admitted
// in, and every session's end counts as activity. A session ends once.
func (r *Record) Complete(token string, end, now time.Time) bool {
	session, ok := r.Sessions[token]
	if !ok {
		return false
	}
	delete(r.Sessions, token)
	if r.Ephemeral == nil {
		return true
	}
	end = clamp(end, session.Reserved, now)
	if end.After(r.Ephemeral.LastSessionEnd) {
		r.Ephemeral.LastSessionEnd = end
	}
	if session.Generation != "" && session.Generation == r.Ephemeral.Generation {
		r.Ephemeral.Runs++
	}
	return true
}

// Reconcile applies a box's receipts to its record and reports whether it
// changed. Receipts for tokens the record doesn't hold are ignored.
func (r *Record) Reconcile(receipts Receipts, now time.Time) bool {
	changed := false
	for token, start := range receipts.Starts {
		session, ok := r.Sessions[token]
		if !ok || start.Revoked || !session.Started.IsZero() {
			continue
		}
		session.Started = clamp(start.Time, session.Reserved, now)
		session.PID, session.StartTicks, session.BootID = start.PID, start.StartTicks, start.BootID
		r.Sessions[token] = session
		changed = true
	}
	for token, end := range receipts.Ends {
		if r.Complete(token, end.Time, now) {
			changed = true
		}
	}
	return changed
}

// clamp bounds a time the box reported to what the host saw: not before
// the session was reserved and not after now.
func clamp(t, low, high time.Time) time.Time {
	switch {
	case t.Before(low):
		return low
	case t.After(high):
		return high
	}
	return t
}

// ReadReceipts reads the receipts in a box's receipt folder. A folder that
// doesn't exist holds none.
func ReadReceipts(dir string) (Receipts, error) {
	receipts := Receipts{Starts: map[string]StartReceipt{}, Ends: map[string]EndReceipt{}}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return receipts, nil
	}
	if err != nil {
		return receipts, fmt.Errorf("read receipts: %w", err)
	}
	for _, entry := range entries {
		// A name starting with a dot is a receipt the helper is still
		// writing.
		if name := entry.Name(); !strings.HasPrefix(name, ".") && !receipts.add(dir, name) {
			receipts.Invalid = append(receipts.Invalid, name)
		}
	}
	return receipts, nil
}

// add reads the receipt file name in dir into receipts and reports whether
// it is a well-formed receipt.
func (receipts Receipts) add(dir, name string) bool {
	token, kind, _ := strings.Cut(name, ".")
	if !validToken.MatchString(token) {
		return false
	}
	switch kind {
	case "start":
		var start StartReceipt
		if !readReceipt(filepath.Join(dir, name), &start) || start.Token != token || start.Revoked == (start.PID > 0) {
			return false
		}
		receipts.Starts[token] = start
	case "end":
		var end EndReceipt
		if !readReceipt(filepath.Join(dir, name), &end) || end.Token != token {
			return false
		}
		receipts.Ends[token] = end
	default:
		return false
	}
	return true
}

// readReceipt decodes one receipt into v: a regular file, never a link,
// small and strictly the expected fields.
func readReceipt(path string, v any) bool {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxReceiptSize+1))
	if err != nil || len(data) > maxReceiptSize {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(v) == nil
}

// RemoveReceipts deletes the named files from a receipt folder.
func RemoveReceipts(dir string, names []string) error {
	var errs []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("remove receipts: %w", err)
	}
	return nil
}
