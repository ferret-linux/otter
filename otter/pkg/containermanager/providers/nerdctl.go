//nolint:goconst // CLI flag strings are intentionally repeated per-provider; they may diverge independently
package providers

import (
	"context"
	"os/exec"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

type Nerdctl struct {
	engine
}

var _ containermanager.ContainerManager = &Nerdctl{}

func NewNerdctl(root bool, sudoCommand string) *Nerdctl {
	binary, err := exec.LookPath(nerdctlBinary)
	if err != nil {
		binary = nerdctlBinary
	}
	return &Nerdctl{
		engine: engine{binary: binary, root: root, sudoCommand: sudoCommand},
	}
}

func (n *Nerdctl) CloneAsRoot() containermanager.ContainerManager {
	cp := *n
	cp.root = true
	return &cp
}

func (n *Nerdctl) Name() string {
	return nerdctlBinary
}

// execDetachKeys reports whether exec accepts --detach-keys. nerdctl does
// not: "Unimplemented docker exec flags: --detach-keys".
func (n *Nerdctl) execDetachKeys() bool {
	return false
}

func (n *Nerdctl) ListContainers(ctx context.Context) ([]containermanager.Container, error) {
	return n.list(ctx, nil)
}

func (n *Nerdctl) ListByID(ctx context.Context, ids []string) ([]containermanager.Container, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return n.list(ctx, ids)
}

// list lists every box, or with ids those boxes.
func (n *Nerdctl) list(ctx context.Context, ids []string) ([]containermanager.Container, error) {
	args := append([]string{"ps", "-a", "--no-trunc", formatFlag, jsonFormat}, idFilters(ids)...)
	out, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return nil, err
	}
	return parseContainerList(out)
}

func (n *Nerdctl) Create(ctx context.Context, opts containermanager.CreateOptions) error {
	return n.create(ctx, opts, n.Name(), dockerFlavor)
}

func (n *Nerdctl) Stop(ctx context.Context, containerNames []string, force bool) error {
	return stopContainers(ctx, n, containerNames, force)
}

func (n *Nerdctl) Enter(ctx context.Context, options containermanager.EnterOptions) error {
	return enterContainer(ctx, n, options)
}

func (n *Nerdctl) Start(ctx context.Context, containerName string) error {
	return startContainer(ctx, n, containerName)
}

func (n *Nerdctl) WaitForSetup(ctx context.Context, containerName string) error {
	return waitForRunningSetup(ctx, n, containerName)
}

// NeedsHomeMapping is true when rootless: nerdctl has no keep-id, so the
// container user is a host sub-UID.
func (n *Nerdctl) NeedsHomeMapping(context.Context) (bool, error) {
	return !n.root, nil
}

func (n *Nerdctl) LoadImage(ctx context.Context, archivePath, targetTag string) error {
	return n.loadImage(ctx, archivePath, targetTag, n.UntagImage, true)
}
