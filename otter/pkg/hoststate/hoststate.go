// Package hoststate keeps what otter records about boxes on the host, per
// machine: a home shared by several machines (over NFS, say) holds one
// folder for each, so no machine reads another's boxes.
package hoststate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// machineIDFiles are where a machine ID is looked for, in order: systemd's,
// then D-Bus's, then the one otter writes on hosts with neither.
func machineIDFiles() []string {
	return []string{"/etc/machine-id", "/var/lib/dbus/machine-id", "/var/lib/otter/machine-id"}
}

// validMachineID is the machine-id(5) format: 32 lowercase hex digits.
var validMachineID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// MachineID returns this machine's ID.
func MachineID() (string, error) {
	return machineIDFrom(machineIDFiles())
}

// machineIDFrom returns the first valid machine ID among paths.
func machineIDFrom(paths []string) (string, error) {
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if id := strings.TrimSpace(string(data)); validMachineID.MatchString(id) {
			return id, nil
		}
	}
	return "", errors.New("no machine ID: none of " + strings.Join(paths, ", ") + " holds one")
}

// Dir is the folder in home that holds what otter records about this
// machine's boxes.
func Dir(home, machineID string) string {
	return filepath.Join(containermanager.OtterDataDir(home), "hosts", machineID)
}

// DirFor is Dir for this machine.
func DirFor(home string) (string, error) {
	id, err := MachineID()
	if err != nil {
		return "", fmt.Errorf("find the folder for this machine's boxes: %w", err)
	}
	return Dir(home, id), nil
}
