package providers

import (
	"errors"
	"fmt"
	"os/exec"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// ErrNoContainerManager is returned when no supported container runtime is found.
var ErrNoContainerManager = errors.New("no container manager found")

// NewByType builds a container manager for an explicit runtime type. Unlike
// NewAutoDetect it never falls back to another runtime, so commands that work
// with exports recorded by a specific manager don't silently query the wrong
// one. The sudo command must already be resolved by the caller when root is
// true.
func NewByType(managerType string, root bool, sudoCommand string) (containermanager.ContainerManager, error) {
	switch managerType {
	case podmanBinary:
		return NewPodman(root, sudoCommand), nil
	case dockerBinary:
		return NewDocker(root, sudoCommand), nil
	case nerdctlBinary:
		return NewNerdctl(root, sudoCommand), nil
	default:
		return nil, fmt.Errorf("unsupported container manager %q", managerType)
	}
}

// InstalledTypes returns the supported manager types available on PATH in the
// canonical autodetect order: podman > nerdctl > docker. It is the single
// source of truth for engine discovery and ordering.
func InstalledTypes() []string {
	var installed []string
	for _, binary := range []string{podmanBinary, nerdctlBinary, dockerBinary} {
		if _, err := exec.LookPath(binary); err == nil {
			installed = append(installed, binary)
		}
	}
	return installed
}

// NewAutoDetect returns a ContainerManager for the first available container runtime.
// Priority order: podman > nerdctl > docker.
func NewAutoDetect(root bool, sudoCommand string) (containermanager.ContainerManager, error) {
	if managerTypes := InstalledTypes(); len(managerTypes) > 0 {
		return NewByType(managerTypes[0], root, sudoCommand)
	}
	return nil, ErrNoContainerManager
}
