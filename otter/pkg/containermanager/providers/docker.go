//nolint:goconst // CLI flag strings are intentionally repeated per-provider; they may diverge independently
package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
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

// dockerContainer represents the JSON output from `docker ps --format '{{json .}}'`.
type dockerContainer struct {
	ID     string `json:"ID"`
	Image  string `json:"Image"`
	Names  string `json:"Names"`
	Status string `json:"Status"`
	Labels string `json:"Labels"`
}

type runOptions struct {
	Interactive bool
	// Stdin feeds the command's standard input (non-interactive runs).
	Stdin io.Reader
}

type inspectOutput struct {
	ID      string `json:"Id"`
	Created string `json:"Created"`
	Image   string `json:"Image"`
	State   struct {
		Status   string `json:"Status"`
		ExitCode int    `json:"ExitCode"`
	} `json:"State"`
	Config struct {
		Image    string            `json:"Image"`
		Hostname string            `json:"Hostname"`
		Labels   map[string]string `json:"Labels"`
		Env      []string          `json:"Env"`
	} `json:"Config"`
	HostConfig struct {
		Memory     int64  `json:"Memory"`
		MemorySwap int64  `json:"MemorySwap"`
		NanoCpus   int64  `json:"NanoCpus"`
		CPUQuota   int64  `json:"CpuQuota"`
		CPUPeriod  int64  `json:"CpuPeriod"`
		CpusetCpus string `json:"CpusetCpus"`
		PidsLimit  *int64 `json:"PidsLimit"`
	} `json:"HostConfig"`
	Mounts []inspectMount `json:"Mounts"`
}

type inspectMount struct {
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

type InspectImageOutput struct {
	ID           string `json:"ID"`
	Os           string `json:"Os"`
	Architecture string `json:"Architecture"`
	Config       struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
}

func (d *Docker) ListContainers(ctx context.Context) ([]containermanager.Container, error) {
	args := []string{"ps", "-a", "--no-trunc", "--format", "{{json .}}"}
	out, err := d.run(ctx, args, runOptions{})
	if err != nil {
		return nil, err
	}
	return parseContainerList(out)
}

func (d *Docker) Create(ctx context.Context, opts containermanager.CreateOptions) error {
	return d.create(ctx, opts, d.Name(), dockerFlavor)
}

func (d *Docker) Exists(ctx context.Context, containerName string) bool {
	args := []string{"inspect", "--type", "container", containerName}
	_, err := d.run(ctx, args, runOptions{})
	return err == nil
}

func (d *Docker) Enter(ctx context.Context, options containermanager.EnterOptions) error {
	return enterContainer(ctx, d, options)
}

// UntagImage removes the reference with rmi --force. Docker then drops only
// that name, or the image record, and leaves every container in place.
func (d *Docker) UntagImage(ctx context.Context, imageRef string) error {
	return d.RemoveImage(ctx, imageRef, true)
}

func (d *Docker) Stop(ctx context.Context, containerNames []string, force bool) error {
	return stopContainers(ctx, d, containerNames, force)
}

func (d *Docker) SaveImage(ctx context.Context, imageName string, archivePath string) error {
	out, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer out.Close()
	if err := runImageStream(ctx, d.binary, d.sudoCommand, d.root, []string{"save", imageName}, nil, out); err != nil {
		return fmt.Errorf("save image: %w", err)
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("sync image archive: %w", err)
	}
	return nil
}

func (d *Docker) LoadImage(ctx context.Context, archivePath string, targetTag string) error {
	before, err := d.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images before load: %w", err)
	}
	in, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer in.Close()
	var output bytes.Buffer
	if err := runImageStream(ctx, d.binary, d.sudoCommand, d.root, []string{"load"}, in, &output); err != nil {
		return fmt.Errorf("load image: %w", err)
	}
	after, err := d.ListImages(ctx)
	if err != nil {
		return fmt.Errorf("list images after load: %w", err)
	}
	id, err := loadedImageID(output.String(), before, after)
	if err != nil {
		return err
	}
	if _, err := d.run(ctx, []string{"tag", id, targetTag}, runOptions{}); err != nil {
		return fmt.Errorf("tag loaded image: %w", err)
	}
	return dropLoadedNames(ctx, id, targetTag, before, after, d.UntagImage)
}

func parseContainerList(output string) ([]containermanager.Container, error) {
	var containers []containermanager.Container

	for line := range strings.SplitSeq(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}

		var dc dockerContainer
		if err := json.Unmarshal([]byte(line), &dc); err != nil {
			return nil, fmt.Errorf("failed to parse container JSON: %w", err)
		}

		containers = append(containers, containermanager.Container{
			ID:     dc.ID,
			Image:  dc.Image,
			Name:   dc.Names,
			Status: dc.Status,
			Labels: parseLabels(dc.Labels),
		})
	}

	return containers, nil
}

func parseLabels(labels string) map[string]string {
	result := make(map[string]string)
	if labels == "" {
		return result
	}

	for label := range strings.SplitSeq(labels, ",") {
		key, value, found := strings.Cut(label, "=")
		if found {
			result[key] = value
		}
	}
	return result
}

// engineImage is the common subset of `image ls --format json` output across
// podman, docker and nerdctl. Engines differ in how they spell the ID, expose
// tags (RepoTags, Names or Repository/Tag) and attach labels (top-level Labels
// vs Config.Labels), so all variants are accepted here.
type engineImage struct {
	ID         string          `json:"ID"`
	IDAlt      string          `json:"Id"`
	RepoTags   []string        `json:"RepoTags"`
	Names      json.RawMessage `json:"Names"`
	Repository string          `json:"Repository"`
	Tag        string          `json:"Tag"`
	Labels     json.RawMessage `json:"Labels"`
	Config     struct {
		Labels json.RawMessage `json:"Labels"`
	} `json:"Config"`
}

// parseImageList accepts both a JSON array of objects and newline-delimited
// JSON objects. Any malformed or unusable row is a hard error: a partial image
// list must never be treated as complete for cleanup's tag protections. Rows
// that describe the same image are merged so one-row-per-tag engines cannot
// bypass the multiple-tag guard.
func parseImageList(output string) ([]containermanager.ImageSummary, error) {
	output = strings.TrimSpace(output)
	if output == "" {
		return nil, nil
	}

	var entries []engineImage
	if strings.HasPrefix(output, "[") {
		if err := json.Unmarshal([]byte(output), &entries); err != nil {
			return nil, fmt.Errorf("failed to parse image list JSON: %w", err)
		}
	} else {
		for line := range strings.SplitSeq(output, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var entry engineImage
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				return nil, fmt.Errorf("failed to parse image list JSON line: %w", err)
			}
			entries = append(entries, entry)
		}
	}

	byID := make(map[string]int)
	var images []containermanager.ImageSummary
	for _, entry := range entries {
		image, ok := normalizeEngineImage(entry)
		if !ok {
			return nil, errors.New("failed to parse image list JSON: no usable image entries")
		}
		key := imageListID(image.ID)
		if index, exists := byID[key]; exists {
			images[index].RepoTags = mergeImageTags(images[index].RepoTags, image.RepoTags)
			images[index].Labels = mergeImageLabels(images[index].Labels, image.Labels)
			continue
		}
		byID[key] = len(images)
		images = append(images, image)
	}
	return images, nil
}

func imageListID(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "sha256:")
	return strings.ToLower(id)
}

func decodeImageNames(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err == nil {
		return names
	}
	var name string
	if err := json.Unmarshal(raw, &name); err == nil && name != "" {
		return []string{name}
	}
	return nil
}

func mergeImageTags(existing, incoming []string) []string {
	seen := make(map[string]struct{}, len(existing))
	for _, tag := range existing {
		if tag != "" {
			seen[tag] = struct{}{}
		}
	}
	for _, tag := range incoming {
		if tag == "" {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		existing = append(existing, tag)
	}
	return existing
}

func mergeImageLabels(existing, incoming map[string]string) map[string]string {
	if len(incoming) == 0 {
		return existing
	}
	if existing == nil {
		existing = make(map[string]string, len(incoming))
	}
	maps.Copy(existing, incoming)
	return existing
}

func normalizeEngineImage(entry engineImage) (containermanager.ImageSummary, bool) {
	id := entry.ID
	if id == "" {
		id = entry.IDAlt
	}
	if id == "" {
		return containermanager.ImageSummary{}, false
	}

	tags := mergeImageTags(nil, entry.RepoTags)
	tags = mergeImageTags(tags, decodeImageNames(entry.Names))
	if entry.Repository != "" {
		if entry.Tag == "" || entry.Tag == "<none>" {
			tags = mergeImageTags(tags, []string{entry.Repository})
		} else {
			tags = mergeImageTags(tags, []string{entry.Repository + ":" + entry.Tag})
		}
	} else if len(tags) == 0 && strings.ContainsAny(entry.Tag, "/:") {
		// Some engines emit a complete ref in Tag with no Repository field.
		tags = []string{entry.Tag}
	}

	return containermanager.ImageSummary{
		ID:       id,
		RepoTags: tags,
		Labels:   engineImageLabels(entry),
	}, true
}

func engineImageLabels(entry engineImage) map[string]string {
	var labels map[string]string
	for _, raw := range []json.RawMessage{entry.Labels, entry.Config.Labels} {
		labels = mergeImageLabels(labels, decodeImageLabelSet(raw))
	}
	if len(labels) == 0 {
		return nil
	}
	return labels
}

func decodeImageLabelSet(raw json.RawMessage) map[string]string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var labels map[string]string
	if err := json.Unmarshal(raw, &labels); err == nil {
		return labels
	}
	var joined string
	if err := json.Unmarshal(raw, &joined); err == nil {
		return parseLabels(joined)
	}
	return nil
}

func (d *Docker) InspectContainer(ctx context.Context, containerName string) (*containermanager.InspectResult, error) {
	config := containermanager.InspectResult{}
	args := []string{"inspect", "--type", "container", containerName}
	output, err := d.run(ctx, args, runOptions{})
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
	imageOut, err := d.inspectImage(ctx, inspect.Image)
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

func (d *Docker) ImageExists(ctx context.Context, imageName string) bool {
	args := []string{"inspect", "--type", "image", imageName}
	output, err := d.run(ctx, args, runOptions{})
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

func (d *Docker) inspectImage(ctx context.Context, imageID string) (*InspectImageOutput, error) {
	out, err := d.run(ctx, []string{"image", "inspect", "--format", "json", imageID}, runOptions{})
	if err != nil {
		return nil, err
	}
	var images []InspectImageOutput
	if err := json.Unmarshal([]byte(out), &images); err != nil || len(images) == 0 {
		return nil, errors.New("failed to parse image inspect output")
	}
	return &images[0], nil
}

func (d *Docker) ImageLabel(ctx context.Context, imageName, key string) (string, bool) {
	info, err := d.inspectImage(ctx, imageName)
	if err != nil {
		return "", false
	}
	value, ok := info.Config.Labels[key]
	if !ok {
		return "", false
	}
	return value, true
}

func (d *Docker) ImageID(ctx context.Context, imageName string) (string, bool) {
	info, err := d.inspectImage(ctx, imageName)
	if err != nil || info.ID == "" {
		return "", false
	}
	return info.ID, true
}

func (d *Docker) InspectImage(ctx context.Context, imageName string) (containermanager.ImageInfo, bool) {
	image, err := d.inspectImage(ctx, imageName)
	if err != nil {
		return containermanager.ImageInfo{}, false
	}
	return containermanager.ImageInfo{ID: image.ID, Labels: image.Config.Labels}, true
}

func (d *Docker) ContainerImageID(ctx context.Context, containerName string) (string, bool) {
	args := []string{"inspect", "--type", "container", containerName}
	output, err := d.run(ctx, args, runOptions{})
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

// containerStatus inspects only the container's state, avoiding the extra
// image inspect performed by InspectContainer during setup polling.
func (d *Docker) containerStatus(ctx context.Context, containerName string) (string, error) {
	return inspectStatus(ctx, d.run, []string{
		"inspect", "--type", "container", "--format", "{{.State.Status}}", containerName,
	}, containerName)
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
	out, err := d.run(ctx, []string{"info", "--format", "{{range .SecurityOptions}}{{println .}}{{end}}"}, runOptions{})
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
