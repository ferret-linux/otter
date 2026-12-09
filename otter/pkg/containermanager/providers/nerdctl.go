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
	args := []string{"ps", "-a", "--no-trunc", "--format", "json"}
	out, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return nil, err
	}
	return parseContainerList(out)
}

func (n *Nerdctl) Create(ctx context.Context, opts containermanager.CreateOptions) error {
	return n.create(ctx, opts, n.Name(), dockerFlavor)
}

func (n *Nerdctl) Exists(ctx context.Context, containerName string) bool {
	args := []string{"container", "inspect", containerName}
	_, err := n.run(ctx, args, runOptions{})
	return err == nil
}

// decodeNerdctlImageInspect accepts nerdctl's literal json format. Depending
// on the version it emits either one object, a JSON array, or JSON lines.
func decodeNerdctlImageInspect[T any](output string) (*T, error) {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return nil, errors.New("empty image inspect output")
	}
	if strings.HasPrefix(trimmed, "[") {
		var entries []T
		if err := json.Unmarshal([]byte(trimmed), &entries); err != nil || len(entries) == 0 {
			return nil, errors.New("failed to parse image inspect output")
		}
		return &entries[0], nil
	}
	var single T
	if err := json.Unmarshal([]byte(trimmed), &single); err == nil {
		return &single, nil
	}
	for line := range strings.SplitSeq(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var candidate T
		if err := json.Unmarshal([]byte(line), &candidate); err == nil {
			return &candidate, nil
		}
	}
	return nil, errors.New("failed to parse image inspect output")
}

func (n *Nerdctl) ImageExists(ctx context.Context, imageName string) bool {
	args := []string{"image", "inspect", "--format", "json", imageName}
	output, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return false
	}
	_, err = decodeNerdctlImageInspect[inspectOutput](output)
	return err == nil
}

func (n *Nerdctl) inspectImage(ctx context.Context, imageID string) (*InspectImageOutput, error) {
	out, err := n.run(ctx, []string{"image", "inspect", "--format", "json", imageID}, runOptions{})
	if err != nil {
		return nil, err
	}
	return decodeNerdctlImageInspect[InspectImageOutput](out)
}

func (n *Nerdctl) ImageLabel(ctx context.Context, imageName, key string) (string, bool) {
	info, err := n.inspectImage(ctx, imageName)
	if err != nil {
		return "", false
	}
	value, ok := info.Config.Labels[key]
	if !ok {
		return "", false
	}
	return value, true
}

func (n *Nerdctl) ImageID(ctx context.Context, imageName string) (string, bool) {
	info, err := n.inspectImage(ctx, imageName)
	if err != nil || info.ID == "" {
		return "", false
	}
	return info.ID, true
}

func (n *Nerdctl) InspectImage(ctx context.Context, imageName string) (containermanager.ImageInfo, bool) {
	image, err := n.inspectImage(ctx, imageName)
	if err != nil {
		return containermanager.ImageInfo{}, false
	}
	return containermanager.ImageInfo{ID: image.ID, Labels: image.Config.Labels}, true
}

func (n *Nerdctl) ContainerImageID(ctx context.Context, containerName string) (string, bool) {
	args := []string{"container", "inspect", "--format", "json", containerName}
	output, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return "", false
	}

	var inspect inspectOutput
	// nerdctl container inspect returns a single object, not an array.
	if err := json.Unmarshal([]byte(output), &inspect); err != nil || inspect.Image == "" {
		return "", false
	}

	return inspect.Image, true
}

// UntagImage removes the reference with rmi --force. Nerdctl then drops only
// that name, or the image record, and leaves every container in place.
func (n *Nerdctl) UntagImage(ctx context.Context, imageRef string) error {
	return n.RemoveImage(ctx, imageRef, true)
}

func (n *Nerdctl) Stop(ctx context.Context, containerNames []string, force bool) error {
	return stopContainers(ctx, n, containerNames, force)
}

func (n *Nerdctl) SaveImage(ctx context.Context, imageName string, archivePath string) error {
	out, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer out.Close()
	if err := runImageStream(ctx, n.binary, n.sudoCommand, n.root, []string{"save", imageName}, nil, out); err != nil {
		return fmt.Errorf("save image: %w", err)
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("sync image archive: %w", err)
	}
	return nil
}

func (n *Nerdctl) LoadImage(ctx context.Context, archivePath string, targetTag string) error {
	before, err := n.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images before load: %w", err)
	}
	in, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer in.Close()
	var output bytes.Buffer
	if err := runImageStream(ctx, n.binary, n.sudoCommand, n.root, []string{"load"}, in, &output); err != nil {
		return fmt.Errorf("load image: %w", err)
	}
	after, err := n.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images after load: %w", err)
	}
	id, err := loadedImageID(output.String(), before, after)
	if err != nil {
		return err
	}
	// nerdctl lists manifest digests as IDs, but tag requires a named image.
	for _, image := range after {
		if image.ID == id && len(image.RepoTags) > 0 {
			if _, err := n.run(ctx, []string{"tag", "--", image.RepoTags[0], targetTag}, runOptions{}); err != nil {
				return fmt.Errorf("tag loaded image: %w", err)
			}
			return dropLoadedNames(ctx, id, targetTag, before, after, n.UntagImage)
		}
	}
	return errors.New("loaded image has no local tag")
}

func (n *Nerdctl) InspectContainer(ctx context.Context, containerName string) (*containermanager.InspectResult, error) {
	config := containermanager.InspectResult{}
	args := []string{"container", "inspect", "--format", "json", containerName}
	output, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return nil, inspectError(containerName, err)
	}

	var inspect inspectOutput
	// nerdctl container inspect returns a single object, not an array
	if err := json.Unmarshal([]byte(output), &inspect); err != nil {
		return nil, fmt.Errorf("error unmarshaling json into containerInspect: %w", err)
	}

	if inspect.ID == "" {
		return nil, fmt.Errorf("container %q: %w", containerName, containermanager.ErrContainerNotFound)
	}
	config.ContainerID = inspect.ID
	config.ContainerStatus = inspect.State.Status
	config.ContainerExitCode = inspect.State.ExitCode
	config.ContainerCreated = inspect.Created
	config.ContainerImage = inspect.Config.Image
	config.ContainerHostname = inspect.Config.Hostname
	imageOut, err := n.inspectImage(ctx, inspect.Image)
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

func (n *Nerdctl) Enter(ctx context.Context, options containermanager.EnterOptions) error {
	return enterContainer(ctx, n, options)
}

// containerStatus inspects only the container's state, avoiding the extra
// image inspect performed by InspectContainer during setup polling.
func (n *Nerdctl) containerStatus(ctx context.Context, containerName string) (string, error) {
	return inspectStatus(ctx, n.run, []string{
		"container", "inspect", "--format", "{{.State.Status}}", containerName,
	}, containerName)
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
