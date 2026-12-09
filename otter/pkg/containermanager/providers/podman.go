//nolint:goconst // CLI flag strings are intentionally repeated per-provider; they may diverge independently
package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

type Podman struct {
	engine

	command podmanCommand
}

// podmanCommand represents the executable name for the Podman provider.
type podmanCommand string

var _ containermanager.ContainerManager = &Podman{}

func newPodman(command podmanCommand, root bool, sudoCommand string) *Podman {
	binary, err := exec.LookPath(string(command))
	if err != nil {
		binary = string(command)
	}
	return &Podman{
		command: command,
		engine:  engine{binary: binary, root: root, sudoCommand: sudoCommand},
	}
}

func NewPodman(root bool, sudoCommand string) *Podman {
	return newPodman(podmanCommandPodman, root, sudoCommand)
}

func (p *Podman) CloneAsRoot() containermanager.ContainerManager {
	cp := *p
	cp.root = true
	return &cp
}

func (p *Podman) Name() string {
	return string(p.command)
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
	args := []string{"ps", "-a", "--no-trunc", "--format", "json"}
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

func (p *Podman) Exists(ctx context.Context, containerName string) bool {
	args := []string{"inspect", "--type", "container", containerName}
	_, err := p.run(ctx, args, runOptions{})
	return err == nil
}

func (p *Podman) Enter(ctx context.Context, options containermanager.EnterOptions) error {
	return enterContainer(ctx, p, options)
}

func (p *Podman) ImageExists(ctx context.Context, imageName string) bool {
	args := []string{"inspect", "--type", "image", "--format", "json", imageName}
	output, err := p.run(ctx, args, runOptions{})
	if err != nil {
		return false
	}

	var inspects []inspectOutput
	if err := json.Unmarshal([]byte(output), &inspects); err != nil {
		return false
	}

	if len(inspects) == 0 {
		return false
	}

	return true
}

func (p *Podman) inspectImage(ctx context.Context, imageID string) (*InspectImageOutput, error) {
	out, err := p.run(ctx, []string{"image", "inspect", "--format", "json", imageID}, runOptions{})
	if err != nil {
		return nil, err
	}
	var images []InspectImageOutput
	if err := json.Unmarshal([]byte(out), &images); err != nil || len(images) == 0 {
		return nil, errors.New("failed to parse image inspect output")
	}
	return &images[0], nil
}

func (p *Podman) ImageLabel(ctx context.Context, imageName, key string) (string, bool) {
	info, err := p.inspectImage(ctx, imageName)
	if err != nil {
		return "", false
	}
	value, ok := info.Config.Labels[key]
	if !ok {
		return "", false
	}
	return value, true
}

func (p *Podman) ImageID(ctx context.Context, imageName string) (string, bool) {
	info, err := p.inspectImage(ctx, imageName)
	if err != nil || info.ID == "" {
		return "", false
	}
	return info.ID, true
}

func (p *Podman) InspectImage(ctx context.Context, imageName string) (containermanager.ImageInfo, bool) {
	image, err := p.inspectImage(ctx, imageName)
	if err != nil {
		return containermanager.ImageInfo{}, false
	}
	return containermanager.ImageInfo{ID: image.ID, Labels: image.Config.Labels}, true
}

func (p *Podman) ContainerImageID(ctx context.Context, containerName string) (string, bool) {
	args := []string{"inspect", "--type", "container", "--format", "json", containerName}
	output, err := p.run(ctx, args, runOptions{})
	if err != nil {
		return "", false
	}

	var inspects []inspectOutput
	if err := json.Unmarshal([]byte(output), &inspects); err != nil || len(inspects) == 0 {
		return "", false
	}

	if inspects[0].Image == "" {
		return "", false
	}
	return inspects[0].Image, true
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
	out, err := p.run(ctx, []string{"info", "--format", "{{.Host.OCIRuntime.Name}}"}, runOptions{})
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

func (p *Podman) SaveImage(ctx context.Context, imageName string, archivePath string) error {
	out, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer out.Close()
	// The default Docker archive includes layer symlinks that backup validation rejects.
	if err := runImageStream(ctx, p.binary, p.sudoCommand, p.root, []string{"save", "--format", "oci-archive", imageName}, nil, out); err != nil {
		return fmt.Errorf("save image: %w", err)
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("sync image archive: %w", err)
	}
	return nil
}

func (p *Podman) LoadImage(ctx context.Context, archivePath string, targetTag string) error {
	before, err := p.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images before load: %w", err)
	}
	in, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer in.Close()
	var output bytes.Buffer
	if err := runImageStream(ctx, p.binary, p.sudoCommand, p.root, []string{"load"}, in, &output); err != nil {
		return fmt.Errorf("load image: %w", err)
	}
	after, err := p.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images after load: %w", err)
	}
	id, err := loadedImageID(output.String(), before, after)
	if err != nil {
		return err
	}
	if _, err := p.run(ctx, []string{"tag", id, targetTag}, runOptions{}); err != nil {
		return fmt.Errorf("tag loaded image: %w", err)
	}
	return dropLoadedNames(ctx, id, targetTag, before, after, p.UntagImage)
}

func (p *Podman) InspectContainer(ctx context.Context, containerName string) (*containermanager.InspectResult, error) {
	config := containermanager.InspectResult{}
	args := []string{"inspect", "--type", "container", "--format", "json", containerName}
	output, err := p.run(ctx, args, runOptions{})
	if err != nil {
		return nil, inspectError(containerName, err)
	}

	var inspects []inspectOutput
	if err := json.Unmarshal([]byte(output), &inspects); err != nil {
		return nil, fmt.Errorf("error unmarshaling json into containerInspect: %w", err)
	}

	if len(inspects) == 0 {
		return nil, fmt.Errorf("container %q: %w", containerName, containermanager.ErrContainerNotFound)
	}

	inspect := inspects[0]
	config.ContainerID = inspect.ID
	config.ContainerStatus = inspect.State.Status
	config.ContainerExitCode = inspect.State.ExitCode
	config.ContainerCreated = inspect.Created
	config.ContainerImage = inspect.Config.Image
	config.ContainerHostname = inspect.Config.Hostname
	imageOut, err := p.inspectImage(ctx, inspect.Image)
	if err == nil {
		config.ContainerPlatform = imageOut.Os + "/" + imageOut.Architecture
	}

	if inspect.HostConfig.Memory > 0 {
		config.Memory = fmt.Sprintf("%dmb", inspect.HostConfig.Memory/1024/1024)
	}
	config.CPUThreads = cpuThreads(inspect.HostConfig.NanoCpus, inspect.HostConfig.CPUQuota, inspect.HostConfig.CPUPeriod)
	applyResourceLimits(&config, inspect.HostConfig.Memory, inspect.HostConfig.MemorySwap,
		inspect.HostConfig.CpusetCpus, inspect.HostConfig.PidsLimit)

	labels := inspect.Config.Labels
	config.UnshareGroups = labels["otter.unshare_groups"] == "1"
	config.UnshareIPC = labels["otter.unshare_ipc"] == "1"
	config.UnshareNetNS = labels["otter.unshare_netns"] == "1"
	config.UnshareProcess = labels["otter.unshare_process"] == "1"
	config.UnshareDevsys = labels["otter.unshare_devsys"] == "1"
	config.UnshareHostFs = labels["otter.unshare_host_fs"] == "1"
	config.UnshareTmpfs = labels["otter.unshare_tmpfs"] == "1"
	config.Init = labels["otter.init"] == "1"
	config.GPU = labels["otter.gpu"]
	config.PrivateImage = labels[containermanager.LabelPrivateImage]
	config.CreationToken = labels[containermanager.LabelCreationToken]
	if config.GPU == "" {
		config.GPU = "mesa"
	}
	config.Rootful = labels["otter.rootful"] == "1"
	config.UsernsNoLimit = labels["otter.userns_nolimit"] == "1"

	for _, env := range inspect.Config.Env {
		switch {
		case strings.HasPrefix(env, "HOME="):
			config.ContainerHome = strings.TrimPrefix(env, "HOME=")
		case strings.HasPrefix(env, "PATH="):
			config.ContainerPath = strings.TrimPrefix(env, "PATH=")
		case strings.HasPrefix(env, "SHELL="):
			config.ContainerShell = strings.TrimPrefix(env, "SHELL=")
		}
	}

	applyMounts(ctx, &config, inspect.Mounts)

	return &config, nil
}

// containerStatus inspects only the container's state, avoiding the extra
// image inspect performed by InspectContainer during setup polling.
func (p *Podman) containerStatus(ctx context.Context, containerName string) (string, error) {
	return inspectStatus(ctx, p.run, []string{
		"inspect", "--type", "container", "--format", "{{.State.Status}}", containerName,
	}, containerName)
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
