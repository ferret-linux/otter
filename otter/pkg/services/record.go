package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// RecordDir holds a record of each installed service.
const RecordDir = "/var/lib/otter/services"

// Record describes an installed service: what otter wrote, so it can
// tell its own files from edited ones and take them away again.
type Record struct {
	Init    Init   `json:"init"`
	Service string `json:"service"`
	// Account owns the user daemon; empty for the system daemon.
	Account    string   `json:"account,omitempty"`
	Executable string   `json:"executable"`
	Arguments  []string `json:"arguments"`
	ServiceDir string   `json:"service_dir"`
	// RunsvDir is where a runit service is linked to run.
	RunsvDir string       `json:"runsv_dir,omitempty"`
	Files    []RecordFile `json:"files"`
}

// RecordFile is a file a service is made of, with the sha256 otter wrote.
type RecordFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// validAccount matches an account name that is safe in a file name, a
// service name and a systemd instance.
var validAccount = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]*$`)

// CheckAccount refuses an account name otter can't name a service after.
func CheckAccount(account string) error {
	if !validAccount.MatchString(account) {
		return fmt.Errorf("account name %q can't name a service", account)
	}
	return nil
}

// recordPath is the record of the account's user daemon, or of the system
// daemon for an empty account.
func recordPath(account string) string {
	if account == "" {
		return filepath.Join(RecordDir, "system.json")
	}
	return filepath.Join(RecordDir, "user-"+account+".json")
}

// loadRecord reads a service's record; nil when there is none.
func loadRecord(h Host, account string) (*Record, error) {
	data, err := os.ReadFile(h.path(recordPath(account)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil //nolint:nilnil // no record is not an error
	}
	if err != nil {
		return nil, fmt.Errorf("read the service record: %w", err)
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("read the service record %s: %w", recordPath(account), err)
	}
	return &r, nil
}

// userAccounts are the accounts with a user daemon service recorded.
func userAccounts(h Host) ([]string, error) {
	entries, err := os.ReadDir(h.path(RecordDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the service records: %w", err)
	}
	var accounts []string
	for _, e := range entries {
		name := e.Name()
		if account, ok := strings.CutPrefix(name, "user-"); ok && strings.HasSuffix(account, ".json") {
			accounts = append(accounts, strings.TrimSuffix(account, ".json"))
		}
	}
	slices.Sort(accounts)
	return accounts, nil
}

// owns reports whether the record lists the file at p with this content's
// hash: the file is as otter wrote it.
func (r *Record) owns(p string, data []byte) bool {
	if r == nil {
		return false
	}
	sum := hash(data)
	return slices.ContainsFunc(r.Files, func(f RecordFile) bool { return f.Path == p && f.SHA256 == sum })
}

// lists reports whether the record lists a file at p.
func (r *Record) lists(p string) bool {
	return r != nil && slices.ContainsFunc(r.Files, func(f RecordFile) bool { return f.Path == p })
}

func hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
