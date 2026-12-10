//nolint:goconst // CLI flag strings are intentionally repeated per-provider; they may diverge independently
package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

type Podman struct {
	engine
}

var _ containermanager.ContainerManager = &Podman{}

func NewPodman(root bool, sudoCommand string) *Podman {
	binary, err := exec.LookPath(podmanBinary)
	if err != nil {
		binary = podmanBinary
	}
	return &Podman{
		engine: engine{binary: binary, root: root, sudoCommand: sudoCommand},
	}
}

func (p *Podman) CloneAsRoot() containermanager.ContainerManager {
	cp := *p
	cp.root = true
	return &cp
}

func (p *Podman) Name() string {
	return podmanBinary
}

// execDetachKeys reports whether exec accepts --detach-keys.
func (p *Podman) execDetachKeys() bool {
	return true
}

// podmanContainer represents the JSON output from `podman ps --format json`.
type podmanContainer struct {
	ID     string            `json:"ID"`
	Image  string            `json:"Image"`
	Names  []string          `json:"Names"`
	Status string            `json:"Status"`
	Labels map[string]string `json:"Labels"`
}

func (p *Podman) ListContainers(ctx context.Context) ([]containermanager.Container, error) {
	return p.list(ctx, nil)
}

func (p *Podman) ListByID(ctx context.Context, ids []string) ([]containermanager.Container, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return p.list(ctx, ids)
}

// list lists every box, or with ids those boxes.
func (p *Podman) list(ctx context.Context, ids []string) ([]containermanager.Container, error) {
	args := append([]string{"ps", "-a", "--no-trunc", formatFlag, jsonFormat}, idFilters(ids)...)
	out, err := p.run(ctx, args, runOptions{})
	if err != nil {
		return nil, err
	}
	return parsePodmanContainerList(out)
}

func (p *Podman) Create(ctx context.Context, opts containermanager.CreateOptions) error {
	return p.create(ctx, opts, p.Name(), p.createFlavor)
}

// createFlavor is podman's part of the create command.
func (p *Podman) createFlavor(ctx context.Context, opts containermanager.CreateOptions) createFlavor {
	flavor := createFlavor{
		// podman takes the toolkit's GPUs as a CDI device.
		gpuToolkit: []string{"--device", "nvidia.com/gpu=all"},
		labels:     []string{fmt.Sprintf("otter.userns_nolimit=%d", containermanager.Btoi(opts.NoUsernsLimit))},
	}
	// runc mounts read-only partitions under a whole / read-write (runc
	// commit d4b670fca6d0), so podman on runc binds each top-level directory
	// on its own. A directory added under / later, such as a drive mounted
	// at /data, needs the box made again to show at /run/host.
	if !opts.UnshareHostFs && p.usesRunc(ctx) {
		flavor.hostRoot = hostRootMountsForRunc(ctx)
	}
	// crun keeps the user's original groups, which rootless runc cannot.
	if commandExists("crun") {
		flavor.tail = append(flavor.tail, "--runtime=crun")
	}
	flavor.tail = append(flavor.tail, "--annotation", "run.oci.keep_original_groups=1", "--ulimit", "host")
	if opts.Init {
		flavor.tail = append(flavor.tail, "--systemd=always")
	}
	// A rootless box keeps the user's id.
	if !p.root {
		if !opts.NoUsernsLimit && p.supportsKeepIDSize(ctx, opts.ContainerImage) {
			flavor.tail = append(flavor.tail, "--userns", "keep-id:size=65536")
		} else {
			flavor.tail = append(flavor.tail, "--userns", "keep-id")
		}
	}
	return flavor
}

func (p *Podman) Enter(ctx context.Context, options containermanager.EnterOptions) error {
	return enterContainer(ctx, p, options)
}

// UntagImage uses podman untag because podman rmi --force also removes every
// container that uses the image once its last name is gone.
func (p *Podman) UntagImage(ctx context.Context, imageRef string) error {
	_, err := p.run(ctx, []string{"untag", imageRef, imageRef}, runOptions{})
	return err
}

func (p *Podman) Stop(ctx context.Context, containerNames []string, force bool) error {
	return stopContainers(ctx, p, containerNames, force)
}

func parsePodmanContainerList(output string) ([]containermanager.Container, error) {
	output = strings.TrimSpace(output)
	if output == "" {
		return nil, nil
	}

	var containers []containermanager.Container

	var pc []podmanContainer
	if err := json.Unmarshal([]byte(output), &pc); err != nil {
		return nil, fmt.Errorf("failed to parse container JSON: %w", err)
	}

	for _, c := range pc {
		name := ""
		if len(c.Names) > 0 {
			name = c.Names[0]
		}

		containers = append(containers, containermanager.Container{
			ID:     c.ID,
			Image:  c.Image,
			Name:   name,
			Status: c.Status,
			Labels: c.Labels,
		})
	}
	return containers, nil
}

func commandExists(cmd string) bool {
	_, err := exec.LookPath(cmd)
	return err == nil
}

// supportsKeepIDSize tests whether podman supports the keep-id:size= userns option
// by attempting a quick container run. Older podman versions do not support the size suboption.
func (p *Podman) supportsKeepIDSize(ctx context.Context, image string) bool {
	_, err := p.run(ctx, []string{"run", "--rm", "--userns=keep-id:size=65536", image, "/bin/true"}, runOptions{})
	if err == nil {
		return true
	}
	// If the error mentions "size" as unknown option, the feature is not supported.
	// Other errors (e.g., /bin/true not found exit 127) mean the option itself was accepted.
	return !strings.Contains(err.Error(), "unknown option specified: \"size\"")
}

// usesRunc detects whether podman is configured to use runc as the OCI runtime.
// Read the configured runtime name directly; grepping free-form `podman info`
// also matches unrelated fields such as runc checkpoint support on crun hosts.
func (p *Podman) usesRunc(ctx context.Context) bool {
	out, err := p.run(ctx, []string{"info", formatFlag, "{{.Host.OCIRuntime.Name}}"}, runOptions{})
	if err != nil {
		return false
	}

	return strings.TrimSpace(out) == "runc"
}

// hostRootMountsForRunc returns per-directory volume mounts for /run/host,
// working around a runc breaking change that prevents mounting / as a whole.
func hostRootMountsForRunc(ctx context.Context) []string {
	mounts := []string{}

	entries, err := os.ReadDir("/")
	if err != nil {
		return mounts
	}

	for _, entry := range entries {
		// Skip hidden directories (shell glob /* doesn't match dotfiles)
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}

		rootdir := "/" + entry.Name()

		// Skip symlinks
		info, err := os.Lstat(rootdir)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}

		target := fmt.Sprintf("%s:/run/host%s", rootdir, rootdir)
		if isMountReadOnly(ctx, rootdir) {
			mounts = append(mounts, "--volume", target+containermanager.ReadOnlyBindPropagation())
		} else {
			mounts = append(mounts, "--volume", target+containermanager.BindPropagation())
		}
	}

	return mounts
}

// isMountReadOnly checks if the given path resides on a read-only mount
// by parsing findmnt output. Equivalent to shell:
// findmnt --notruncate --noheadings --list --output OPTIONS --target "$path" | tr ',' '\n' | grep -q "^ro$".
func isMountReadOnly(ctx context.Context, path string) bool {
	out, err := exec.CommandContext(
		ctx,
		"findmnt", "--notruncate", "--noheadings", "--list",
		"--output", "OPTIONS", "--target", path,
	).Output()
	if err != nil {
		return false
	}

	for opt := range strings.SplitSeq(string(out), ",") {
		if strings.TrimSpace(opt) == "ro" {
			return true
		}
	}

	return false
}

// SaveImage writes an OCI archive: docker's default format includes layer
// symlinks that backup validation rejects.
func (p *Podman) SaveImage(ctx context.Context, imageName string, archivePath string) error {
	return p.saveImage(ctx, archivePath, []string{"save", formatFlag, "oci-archive", imageName})
}

func (p *Podman) Start(ctx context.Context, containerName string) error {
	return startContainer(ctx, p, containerName)
}

func (p *Podman) WaitForSetup(ctx context.Context, containerName string) error {
	return waitForRunningSetup(ctx, p, containerName)
}

// NeedsHomeMapping is false: podman maps the container user to you itself
// (keep-id when rootless).
func (p *Podman) NeedsHomeMapping(context.Context) (bool, error) {
	return false, nil
}

// CheckHomeLayer is nil: podman maps the user itself, so its containers
// never have a home layer.
func (p *Podman) CheckHomeLayer(context.Context, string) error {
	return nil
}

// RemoveHomeCopy deletes inside rootless podman's user namespace, where
// CopyHome copied.
func (p *Podman) RemoveHomeCopy(ctx context.Context, opts containermanager.RemoveHomeCopyOptions) error {
	if p.root || opts.Image != "" {
		return p.engine.RemoveHomeCopy(ctx, opts)
	}
	if _, err := p.run(ctx, []string{"unshare", "sh", "-c", emptyHomeScript, "sh", opts.Path}, runOptions{}); err != nil {
		return fmt.Errorf("empty %s: %w", opts.Path, err)
	}
	return removeHomeCopyFolder(opts)
}

// CopyHome copies a rootless home inside podman's user namespace, so files
// the container user's other IDs own copy with their owners.
func (p *Podman) CopyHome(ctx context.Context, opts containermanager.CopyHomeOptions) error {
	if p.root || opts.Image != "" {
		return p.engine.CopyHome(ctx, opts)
	}
	if _, err := p.run(ctx, []string{"unshare", "sh", "-c", copyHomeScript, "sh", opts.From, opts.To}, runOptions{}); err != nil {
		return fmt.Errorf("copy home %s: %w", opts.From, err)
	}
	return nil
}

func (p *Podman) LoadImage(ctx context.Context, archivePath, targetTag string) error {
	return p.loadImage(ctx, archivePath, targetTag, p.UntagImage, false)
}
