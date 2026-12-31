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
	"syscall"

	"github.com/reynard-linux/otter/pkg/atomicfile"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
)

// maxRecordSize bounds how much of a record file is read: a record holding
// maxSessions sessions, at about 350 bytes each, still fits.
const maxRecordSize = 256 << 10

// Record is what otter keeps about one box on the host. A box without a
// record is unlocked, not ephemeral and has no sessions. Callers hold the
// box's operation lock from a Load to the Save that follows it.
type Record struct {
	// CreationToken is the box's otter.creation_token label when the
	// record was made; a box whose label differs is another box.
	CreationToken string           `json:"creation_token"`
	Locked        bool             `json:"locked"`
	Ephemeral     *ephemeral.State `json:"ephemeral,omitempty"`
	// Sessions are the box's sessions otter has not seen end, by token.
	Sessions map[string]Session `json:"sessions,omitempty"`
}

// Empty reports whether the record holds nothing a box without one lacks.
func (r *Record) Empty() bool {
	return !r.Locked && r.Ephemeral == nil && len(r.Sessions) == 0
}

func recordPath(dir string, key containermanager.BoxKey) (string, error) {
	name, err := key.FileName()
	if err != nil {
		return "", fmt.Errorf("box record: %w", err)
	}
	return filepath.Join(dir, "boxes", name+".json"), nil
}

// Load reads the box's record from dir, the machine folder. ok is false
// when the box has none. A record that can't be read or decoded is an
// error.
func Load(dir string, key containermanager.BoxKey) (Record, bool, error) {
	var record Record
	path, err := recordPath(dir, key)
	if err != nil {
		return record, false, err
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return record, false, nil
	}
	if err != nil {
		return record, false, fmt.Errorf("read box record %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxRecordSize+1))
	if err != nil {
		return record, false, fmt.Errorf("read box record %s: %w", path, err)
	}
	if len(data) > maxRecordSize {
		return record, false, fmt.Errorf("box record %s is larger than %d bytes", path, maxRecordSize)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil {
		return Record{}, false, fmt.Errorf("decode box record %s: %w", path, err)
	}
	if record.Ephemeral != nil && record.Ephemeral.Runs < 0 {
		return Record{}, false, fmt.Errorf("box record %s counts %d sessions", path, record.Ephemeral.Runs)
	}
	return record, true, nil
}

// Save writes the box's record into dir, replacing the old one at once.
func Save(dir string, key containermanager.BoxKey, record Record) error {
	path, err := recordPath(dir, key)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("encode box record: %w", err)
	}
	if err := atomicfile.Write(path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write box record %s: %w", path, err)
	}
	return nil
}

// Delete removes the box's record from dir; a missing one is no error.
func Delete(dir string, key containermanager.BoxKey) error {
	path, err := recordPath(dir, key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("delete box record %s: %w", path, err)
	}
	return nil
}
