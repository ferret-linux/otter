//nolint:goconst // CLI flag strings are intentionally repeated per-provider; they may diverge independently
package providers

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

type Docker struct {
	engine
}

var _ containermanager.ContainerManager = &Docker{}

func NewDocker(root bool, sudoCommand string) *Docker {
	binary, err := exec.LookPath(dockerBinary)
	if err != nil {
		binary = dockerBinary
	}
	return &Docker{
		engine: engine{binary: binary, root: root, sudoCommand: sudoCommand},
	}
}

func (d *Docker) CloneAsRoot() containermanager.ContainerManager {
	cp := *d
	cp.root = true
	return &cp
}

func (d *Docker) Name() string {
	return dockerBinary
}

// execDetachKeys reports whether exec accepts --detach-keys.
func (d *Docker) execDetachKeys() bool {
	return true
}

func (d *Docker) ListContainers(ctx context.Context) ([]containermanager.Container, error) {
	return d.list(ctx, nil)
}

func (d *Docker) ListByID(ctx context.Context, ids []string) ([]containermanager.Container, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return d.list(ctx, ids)
}

// list lists every box, or with ids those boxes.
func (d *Docker) list(ctx context.Context, ids []string) ([]containermanager.Container, error) {
	args := append([]string{"ps", "-a", "--no-trunc", formatFlag, jsonLines}, idFilters(ids)...)
	out, err := d.run(ctx, args, runOptions{})
	if err != nil {
		return nil, err
	}
	return parseContainerList(out)
}

func (d *Docker) Create(ctx context.Context, opts containermanager.CreateOptions) error {
	return d.create(ctx, opts, d.Name(), dockerFlavor)
}

func (d *Docker) Enter(ctx context.Context, options containermanager.EnterOptions) error {
	return enterContainer(ctx, d, options)
}

func (d *Docker) Stop(ctx context.Context, containerNames []string, force bool) error {
	return stopContainers(ctx, d, containerNames, force)
}

func (d *Docker) Start(ctx context.Context, containerName string) error {
	return startContainer(ctx, d, containerName)
}

func (d *Docker) WaitForSetup(ctx context.Context, containerName string) error {
	return waitForRunningSetup(ctx, d, containerName)
}

// NeedsHomeMapping is true when the daemon itself is rootless: it has no
// keep-id, so the container user is a host sub-UID. A rootless otter
// talking to a rootful daemon (the docker group) maps users like rootful.
func (d *Docker) NeedsHomeMapping(ctx context.Context) (bool, error) {
	if d.root {
		return false, nil
	}
	out, err := d.run(ctx, []string{"info", formatFlag, "{{range .SecurityOptions}}{{println .}}{{end}}"}, runOptions{})
	if err != nil {
		return false, fmt.Errorf("could not tell whether the docker daemon is rootless: %w", err)
	}
	for line := range strings.Lines(out) {
		if strings.TrimSpace(line) == "name=rootless" {
			return true, nil
		}
	}
	return false, nil
}

func (d *Docker) LoadImage(ctx context.Context, archivePath, targetTag string) error {
	return d.loadImage(ctx, archivePath, targetTag, d.UntagImage, false)
}
