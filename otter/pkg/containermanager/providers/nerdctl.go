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
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ferret-linux/otter/internal/insidecontainer"
	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/registry"
	"github.com/ferret-linux/otter/pkg/ttyutil"
	"github.com/ferret-linux/otter/pkg/ui"
)

type Nerdctl struct {
	binary      string
	root        bool
	sudoCommand string
}

var _ containermanager.ContainerManager = &Nerdctl{}

func NewNerdctl(root bool, sudoCommand string) *Nerdctl {
	binary, err := exec.LookPath(nerdctlBinary)
	if err != nil {
		binary = nerdctlBinary
	}
	return &Nerdctl{
		binary:      binary,
		sudoCommand: sudoCommand,
		root:        root,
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

func (n *Nerdctl) ListContainers(ctx context.Context) ([]containermanager.Container, error) {
	args := []string{"ps", "-a", "--no-trunc", "--format", "json"}
	out, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return nil, err
	}
	return parseContainerList(out)
}

func (n *Nerdctl) ListImages(ctx context.Context) ([]containermanager.ImageSummary, error) {
	out, err := n.run(ctx, []string{"image", "ls", "--no-trunc", "--format", "json"}, runOptions{})
	if err != nil {
		return nil, err
	}
	return parseImageList(out)
}

func (n *Nerdctl) Create(
	ctx context.Context,
	opts containermanager.CreateOptions,
) error {
	userEnv := userenv.LoadUserEnvironment(ctx)

	scriptsDir, _, err := insidecontainer.ProvisionScripts(opts.ScriptsDir)
	if err != nil {
		return fmt.Errorf("failed to provision scripts: %w", err)
	}

	markerHome := opts.TargetUserHome
	if markerHome == "" {
		markerHome = userenv.LoadTargetUserEnvironment(ctx).Home
	}
	if err := containermanager.EnsureCustomHome(opts.ContainerUserCustomHome, opts.ContainerName, markerHome); err != nil {
		return fmt.Errorf("prepare custom home: %w", err)
	}

	userEnv.Shell = opts.ContainerShell

	cmd := n.makeCreateCommand(
		opts,
		userEnv,
		filepath.Join(scriptsDir, "otter-init"),
		filepath.Join(scriptsDir, "otter-export"),
		filepath.Join(scriptsDir, "otter-host-exec"),
		filepath.Join(scriptsDir, "otter"),
		filepath.Join(scriptsDir, "otter-subreaper"),
		filepath.Join(scriptsDir, "otter-doctor"),
		filepath.Join(scriptsDir, "otter-redirect"),
		filepath.Join(scriptsDir, "otter-service"),
		filepath.Join(scriptsDir, "initialization-scripts"),
	)

	_, err = n.run(ctx, cmd, runOptions{})
	if err != nil {
		return fmt.Errorf("failed to create container: %w", err)
	}
	return nil
}

//nolint:gocognit,funlen,gocyclo,cyclop // ignore cognitive complexity here, the function is mostly imperative option appending
func (n *Nerdctl) makeCreateCommand(
	opts containermanager.CreateOptions,
	userEnv *userenv.UserEnvironment,
	otterInitPath string,
	otterExportPath string,
	otterHostexecPath string,
	otterPath string,
	otterSubreaperPath string,
	otterDoctorPath string,
	otterRedirectPath string,
	otterServicePath string,
	initScriptsPath string,
) []string {
	containerName := opts.ContainerName
	containerImage := opts.ContainerImage
	containerAdditionalFlags := opts.AdditionalFlags
	containerHostname := opts.ContainerHostname
	hostnameExplicit := opts.ContainerHostnameExplicit
	containerAdditionalPackages := opts.AdditionalPackages
	containerAdditionalVolumes := opts.AdditionalVolumes
	customHome := opts.ContainerUserCustomHome
	containerPlatform := opts.ContainerPlatform
	nopasswd := opts.Nopasswd
	init := opts.Init
	containerPreInitHook := opts.ContainerPreInitHook
	containerInitHook := opts.ContainerInitHook
	gpu := opts.GPU
	memory := opts.Memory
	cpuThreads := opts.CPUThreads
	imageVariant := opts.ImageVariant
	if imageVariant == "" {
		imageVariant = registry.VariantGeneric
	}
	unshareDevsys := opts.UnshareDevsys
	unshareGroups := opts.UnshareGroups
	unshareIPC := opts.UnshareIPC
	unshareNetNS := opts.UnshareNetNS
	unshareProcess := opts.UnshareProcess
	unshareHostFs := opts.UnshareHostFs
	// An init's boot cleans /tmp: never hand it the host's, whatever the
	// caller asked for (restores and clones of old init containers included).
	unshareTmpfs := opts.UnshareTmpfs || opts.Init

	containerUserName := userEnv.User
	containerUserUID := userEnv.UserID
	containerUserGID := userEnv.GroupID
	shellFilepath := filepath.Base(userEnv.Shell)

	// hostHome is the real host home directory (e.g. /home/alice, or
	// /var/home/alice on ostree-based systems).
	//
	// customHome is an optional host-side override path for this
	// container's home (empty string means "no override, use hostHome").
	//
	// effectiveHome is what $HOME actually resolves to for THIS container:
	// the canonical /home/<user> path when a custom home is mounted there,
	// otherwise hostHome unchanged. It's computed once here and reused
	// everywhere HOME is needed (the --env HOME= below, the custom-home
	// mount target, and the otter-init --home arg) so it's never
	// set/computed more than once.
	hostHome := userEnv.Home
	effectiveHome := hostHome
	if customHome != "" {
		effectiveHome = fmt.Sprintf("/home/%s", containerUserName)
	}

	var options []string

	if containerPlatform != "" {
		options = append(options, "--platform="+containerPlatform)
	}
	if memory != "" {
		options = append(options, "--memory", memory)
	}
	if cpuThreads > 0 {
		options = append(options, "--cpus", strconv.Itoa(cpuThreads))
	}
	options = append(options, "--hostname", containerHostname)
	options = append(options, "--name", containerName)
	options = append(options, "--privileged")
	options = append(options, "--security-opt", "label=disable")
	options = append(options, "--security-opt", "apparmor=unconfined")
	options = append(options, "--pids-limit=-1")
	options = append(options, "--user", "root:root")

	if !unshareIPC {
		options = append(options, "--ipc", "host")
	}

	if !unshareNetNS {
		options = append(options, "--network", "host")
	}

	if !unshareProcess {
		options = append(options, "--pid", "host")
	}

	// --gpu=nvidia-toolkit delegates GPU access to the NVIDIA Container
	// Toolkit's CDI injection instead of otter's own driver-mirroring
	// (setup_nvidia_gpu.sh, which only runs when --gpu=nvidia is set). No
	// /run/host involvement here.
	if gpu == "nvidia-toolkit" {
		options = append(options, "--gpus", "all")
	}

	options = append(options, "--label", "otter.managed_container=1")
	options = append(options, "--label", fmt.Sprintf("otter.unshare_groups=%d", containermanager.Btoi(unshareGroups)))
	options = append(options, "--label", fmt.Sprintf("otter.unshare_ipc=%d", containermanager.Btoi(unshareIPC)))
	options = append(options, "--label", fmt.Sprintf("otter.unshare_netns=%d", containermanager.Btoi(unshareNetNS)))
	options = append(options, "--label", fmt.Sprintf("otter.unshare_process=%d", containermanager.Btoi(unshareProcess)))
	options = append(options, "--label", fmt.Sprintf("otter.unshare_devsys=%d", containermanager.Btoi(unshareDevsys)))
	options = append(options, "--label", fmt.Sprintf("otter.unshare_host_fs=%d", containermanager.Btoi(unshareHostFs)))
	options = append(options, "--label", fmt.Sprintf("otter.unshare_tmpfs=%d", containermanager.Btoi(unshareTmpfs)))
	options = append(options, "--label", fmt.Sprintf("otter.init=%d", containermanager.Btoi(init)))
	options = append(options, "--label", "otter.gpu="+gpu)
	options = append(options, "--label", fmt.Sprintf("otter.rootful=%d", containermanager.Btoi(n.root)))
	options = append(options, "--env", fmt.Sprintf("SHELL=%s", shellFilepath))
	options = append(options, "--env", fmt.Sprintf("HOME=%s", effectiveHome))
	options = append(options, "--env", fmt.Sprintf("OTTER_HOST_HOME=%s", hostHome))
	options = append(options, "--env", fmt.Sprintf("OTTER_HOST_PATH=%s", os.Getenv("PATH")))
	options = append(options, "--env", "container=nerdctl")
	terminfoDirs := "/usr/share/terminfo:/run/host/usr/share/terminfo"
	if unshareHostFs {
		terminfoDirs = "/usr/share/terminfo"
		options = append(options, "--env", "OTTER_UNSHARE_HOST_FS=1")
	}
	options = append(options, "--env", "TERMINFO_DIRS="+terminfoDirs)
	options = append(options, "--env", fmt.Sprintf("CONTAINER_ID=%s", containerName))
	options = append(options, "--env", fmt.Sprintf("OTTER_HOST_UID=%s", containerUserUID))
	options = append(options, "--env", fmt.Sprintf("OTTER_IMAGE_VARIANT=%s", imageVariant))
	// Only an explicitly requested hostname must survive the host-file
	// watcher. nerdctl does not expose its generated /etc/hostname as a
	// container-owned bind mount, so the watcher would otherwise replace it
	// with the host's hostname.
	if hostnameExplicit {
		options = append(options, "--env", "OTTER_HOSTNAME_EXPLICIT=1")
	}
	options = append(options, containermanager.TmpMountOptions(unshareTmpfs)...)
	options = append(options, "--volume", fmt.Sprintf("%s:%s", otterExportPath, "/usr/lib/otter/scripts/otter-export:ro"))
	options = append(
		options,
		"--volume",
		fmt.Sprintf("%s:%s", otterHostexecPath, "/usr/lib/otter/scripts/otter-host-exec:ro"),
	)
	options = append(
		options,
		"--volume",
		fmt.Sprintf("%s:%s", otterSubreaperPath, "/usr/lib/otter/scripts/otter-subreaper:ro"),
	)
	options = append(
		options,
		"--volume",
		fmt.Sprintf("%s:%s", otterDoctorPath, "/usr/lib/otter/scripts/otter-doctor:ro"),
	)
	options = append(
		options,
		"--volume",
		fmt.Sprintf("%s:%s", otterRedirectPath, "/usr/lib/otter/scripts/otter-redirect:ro"),
	)
	options = append(
		options,
		"--volume",
		fmt.Sprintf("%s:%s", otterServicePath, "/usr/lib/otter/scripts/otter-service:ro"),
	)
	options = append(options, "--volume", fmt.Sprintf("%s:%s", otterPath, "/usr/bin/otter:ro"))
	if customHome == "" {
		options = append(options, "--volume", fmt.Sprintf("%s:%s%s", hostHome, hostHome, containermanager.BindPropagation()))
	}
	if !unshareHostFs {
		options = append(options, "--volume", "/:/run/host/"+containermanager.BindPropagation())
	}

	if !unshareDevsys {
		options = append(options, "--volume", "/dev:/dev"+containermanager.BindPropagation())
		options = append(options, "--volume", "/sys:/sys"+containermanager.BindPropagation())
	}

	if init {
		options = append(options, "--cgroupns", "host")
		options = append(options, "--stop-signal", "SIGRTMIN+3")
		options = append(options, "--mount", "type=tmpfs,destination=/run")
		options = append(options, "--mount", "type=tmpfs,destination=/run/lock")
		options = append(options, "--mount", "type=tmpfs,destination=/var/lib/journal")
	}

	if !unshareDevsys {
		options = append(options, "--volume", "/dev/pts")
		options = append(options, "--volume", "/dev/null:/dev/ptmx")
	}

	if containermanager.PathExists("/sys/fs/selinux") {
		options = append(options, "--volume", "/sys/fs/selinux")
	}

	options = append(options, "--volume", "/var/log/journal")

	if containermanager.IsSymlink("/dev/shm") && !unshareIPC {
		realPath, err := filepath.EvalSymlinks("/dev/shm")
		if err == nil {
			options = append(options, "--volume", fmt.Sprintf("%s:%s", realPath, realPath))
		}
	}

	rhelSubscriptionFiles := []string{
		"/etc/pki/entitlement/:/run/secrets/etc-pki-entitlement:ro",
		"/etc/rhsm/:/run/secrets/rhsm:ro",
		"/etc/yum.repos.d/redhat.repo:/run/secrets/redhat.repo:ro",
	}
	for _, rhelFile := range rhelSubscriptionFiles {
		parts := strings.Split(rhelFile, ":")
		if containermanager.PathExists(parts[0]) {
			options = append(options, "--volume", rhelFile)
		}
	}

	// If we have a custom home to use,
	//	1- export OTTER_CUSTOM_HOME pointing to the real host source of the custom
	//	   home, so that `otter rm --rm-home` can find the correct host path later
	//	2- mount the custom home's host directory at effectiveHome (the canonical
	//	   in-container path)
	// HOME itself was already set to effectiveHome above, and OTTER_HOST_HOME
	// always points at the real (non-custom) host home, so neither needs to be
	// set again here.
	if customHome != "" {
		options = append(options, "--env", fmt.Sprintf("OTTER_CUSTOM_HOME=%s", customHome))
		options = append(
			options,
			"--volume",
			fmt.Sprintf("%s:%s%s", customHome, effectiveHome, containermanager.BindPropagation()),
		)
	}

	// Mount also the /var/home dir on ostree based systems
	// do this only if $HOME was not already set to /var/home/username, and only
	// when not using a custom home, since a custom home should stay isolated
	// from the real host home entirely.
	if customHome == "" {
		homePath := fmt.Sprintf("/var/home/%s", containerUserName)
		if hostHome != homePath && containermanager.PathExists(homePath) {
			options = append(options, "--volume", fmt.Sprintf("%s:%s%s", homePath, homePath, containermanager.BindPropagation()))
		}
	}

	xdgRuntimeDir := fmt.Sprintf("/run/user/%s", containerUserUID)
	if containermanager.PathExists(xdgRuntimeDir) && !init {
		options = append(options, "--volume", fmt.Sprintf("%s:%s%s", xdgRuntimeDir, xdgRuntimeDir, containermanager.BindPropagation()))
	}

	if !unshareNetNS {
		netFiles := []string{
			"/etc/hosts",
			"/etc/resolv.conf",
		}

		// If the user explicitly passed --hostname, treat it as a fixed,
		// intentional choice and never bind-mount /etc/hostname over it —
		// otherwise the container's hostname would silently start tracking
		// the host's hostname if it's ever renamed. Only sync /etc/hostname
		// when the container's hostname was left at its computed default.
		//
		// Previously this was decided by comparing containerHostname against
		// the host's current hostname, which broke when an explicit
		// --hostname happened to coincide with the host's hostname at
		// creation time.
		if !hostnameExplicit {
			hostnameFile := "/etc/hostname"
			if resolved, err := filepath.EvalSymlinks(hostnameFile); err == nil {
				hostnameFile = resolved
			}
			options = append(options, "--volume", fmt.Sprintf("%s:/etc/hostname:ro", hostnameFile))
		}

		for _, netFile := range netFiles {
			if containermanager.PathExists(netFile) {
				options = append(options, "--volume", fmt.Sprintf("%s:%s:ro", netFile, netFile))
			}
		}
	}

	if nopasswd {
		options = append(options, "--volume", "/dev/null:/run/.nopasswd:ro")
	}

	// nerdctl's default runtime (runc) has no run.oci.keep_original_groups
	// equivalent (that's a crun-specific annotation), so device-node access
	// via supplementary groups needs the same explicit forwarding as docker.
	if groups, err := os.Getgroups(); err == nil {
		for _, gid := range groups {
			options = append(options, "--group-add", strconv.Itoa(gid))
		}
	}

	options = append(options, containerAdditionalFlags...)

	for _, vol := range containerAdditionalVolumes {
		options = append(options, "--volume", vol)
	}

	options = append(options, "--volume", fmt.Sprintf("%s:%s", otterInitPath, "/usr/lib/otter/scripts/otter-init:ro"))
	options = append(
		options,
		"--volume",
		fmt.Sprintf("%s:%s", initScriptsPath, "/usr/lib/otter/scripts/initialization-scripts:ro"),
	)
	options = append(options, "--entrypoint", "/usr/lib/otter/scripts/otter-init")

	args := []string{
		"--verbose",
		"--name", containerUserName,
		"--user", containerUserUID,
		"--group", containerUserGID,
		"--home", effectiveHome,
		"--init", strconv.Itoa(containermanager.Btoi(init)),
		"--nvidia", strconv.Itoa(containermanager.Btoi(gpu == "nvidia")),
		"--pre-init-hooks", containerPreInitHook,
		"--additional-packages", strings.Join(containerAdditionalPackages, " "),
	}
	if n.root {
		args = append(args, "--rootful")
	}
	args = append(args, "--", containerInitHook)

	//nolint:mnd // 2 is fine here, it's "create" and image
	cmd := make([]string, 0, len(options)+len(args)+2)
	cmd = append(cmd, "create")
	cmd = append(cmd, options...)
	cmd = append(cmd, containerImage)
	cmd = append(cmd, args...)

	return cmd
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
	for _, line := range strings.Split(trimmed, "\n") {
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

func (n *Nerdctl) PullImage(ctx context.Context, imageName string, platform string, interactive bool) (*exec.Cmd, error) {
	var args []string
	if platform != "" {
		args = []string{"pull", "--platform", platform, imageName}
	} else {
		args = []string{"pull", imageName}
	}

	if !interactive {
		_, err := n.run(ctx, args, runOptions{})
		return nil, err
	}

	command := n.binary
	if n.root {
		args = append([]string{command}, args...)
		command = n.sudoCommand
	}
	return exec.CommandContext(ctx, command, args...), nil
}

// UntagImage removes the reference with rmi --force. Nerdctl then drops only
// that name, or the image record, and leaves every container in place.
func (n *Nerdctl) UntagImage(ctx context.Context, imageRef string) error {
	return n.RemoveImage(ctx, imageRef, true)
}

func (n *Nerdctl) RemoveImage(ctx context.Context, imageName string, force bool) error {
	args := []string{"rmi", imageName}
	if force {
		args = []string{"rmi", "--force", imageName}
	}
	_, err := n.run(ctx, args, runOptions{})
	return err
}

func (n *Nerdctl) Remove(
	ctx context.Context,
	containerName string,
	options containermanager.RmOptions,
) error {
	args := []string{"rm"}
	if options.Force {
		args = append(args, "--force")
	}

	args = append(args, []string{"--volumes", containerName}...)

	_, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return fmt.Errorf("error removing the container: %w", err)
	}

	if options.RemoveHome {
		err = os.RemoveAll(options.ContainerHome)
		if err != nil {
			return fmt.Errorf("error removing home directory %s: %w", options.ContainerHome, err)
		}
	}

	return nil
}

func (n *Nerdctl) Stop(ctx context.Context, containerNames []string, force bool) error {
	var inits []string
	for _, name := range containerNames {
		inspectResult, err := n.InspectContainer(ctx, name)
		if err != nil {
			if errors.Is(err, containermanager.ErrContainerNotFound) {
				return fmt.Errorf("container '%s' not found", name)
			}
			return fmt.Errorf("failed to inspect container '%s': %w", name, err)
		}
		if inspectResult.ContainerStatus == containermanager.PausedStatus {
			if err := n.Unpause(ctx, name); err != nil {
				return err
			}
		}
		if !force && inspectResult.Init && (inspectResult.ContainerStatus == containermanager.RunningStatus ||
			inspectResult.ContainerStatus == containermanager.PausedStatus) {
			inits = append(inits, name)
		}
	}

	if len(inits) > 0 {
		containermanager.ShutdownInits(ctx, inits,
			func(ctx context.Context, name string) error {
				args := append([]string{"exec", "--user", "root", name}, containermanager.InitShutdownCommand...)
				_, err := n.run(ctx, args, runOptions{})
				return err
			},
			func(ctx context.Context, name string) bool {
				result, err := n.InspectContainer(ctx, name)
				return err == nil && result.ContainerStatus == containermanager.RunningStatus
			},
			containermanager.InitShutdownTimeout,
		)
	}

	args := []string{"stop"}
	if force {
		args = append(args, "-t", "0")
	}
	args = append(args, containerNames...)

	_, err := n.run(ctx, args, runOptions{})
	if err != nil {
		return fmt.Errorf("error stopping containers: %w", err)
	}
	return nil
}

func (n *Nerdctl) Commit(ctx context.Context, containerID string, tag string) error {
	_, err := n.run(ctx, []string{"container", "commit", containerID, tag}, runOptions{})
	return err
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

func (n *Nerdctl) CopyFromContainer(ctx context.Context, containerName string, srcPath string, destPath string) error {
	_, err := n.run(ctx, []string{"cp", "--", containerName + ":" + srcPath, destPath}, runOptions{})
	return err
}

func (n *Nerdctl) WriteToContainer(ctx context.Context, containerName string, srcPath string, destPath string) error {
	idx := strings.LastIndex(destPath, "/")
	if idx == -1 {
		return fmt.Errorf("invalid destPath %q: must be an absolute path", destPath)
	}
	dir := destPath[:idx]
	if _, err := n.run(ctx, []string{"exec", containerName, "mkdir", "-p", dir}, runOptions{}); err != nil {
		return fmt.Errorf("failed to create directory %s: %w", dir, err)
	}
	_, err := n.run(ctx, []string{"cp", "--", srcPath, containerName + ":" + destPath}, runOptions{})
	return err
}

func (n *Nerdctl) DeleteFromContainer(ctx context.Context, containerName string, filePath string) error {
	_, err := n.run(ctx, []string{"exec", containerName, "rm", "-rf", "--", filePath}, runOptions{})
	return err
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
	if inspect.HostConfig.NanoCpus > 0 {
		config.CPUThreads = int(inspect.HostConfig.NanoCpus / 1e9)
	}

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
	if config.GPU == "" {
		config.GPU = "mesa"
	}
	config.Rootful = labels["otter.rootful"] == "1"

	for _, env := range inspect.Config.Env {
		switch {
		case strings.HasPrefix(env, "HOME="):
			config.ContainerHome = strings.TrimPrefix(env, "HOME=")
		case strings.HasPrefix(env, "OTTER_CUSTOM_HOME="):
			config.ContainerCustomHomeSource = strings.TrimPrefix(env, "OTTER_CUSTOM_HOME=")
		case strings.HasPrefix(env, "PATH="):
			config.ContainerPath = strings.TrimPrefix(env, "PATH=")
		case strings.HasPrefix(env, "SHELL="):
			config.ContainerShell = strings.TrimPrefix(env, "SHELL=")
		}
	}

	return &config, nil
}

func (n *Nerdctl) ListContainersByName(ctx context.Context) ([]containermanager.Container, error) {
	return n.ListContainers(ctx)
}

func (n *Nerdctl) Enter(
	ctx context.Context,
	options containermanager.EnterOptions,
) error {
	userEnv := userenv.LoadUserEnvironment(ctx)
	user := userEnv.User

	inspectResult, err := resolveInspectResult(
		ctx, options.ContainerName, options.InspectResult, n.InspectContainer,
	)
	if err != nil {
		return err
	}

	command, err := n.generateEnterCommand(
		ctx,
		options.ContainerName,
		inspectResult,
		options.AdditionalFlags,
		options.Background,
		options.NoWorkDir,
		options.CleanPath,
		options.EmptyEnv,
		options.AddEnv,
	)
	if err != nil {
		return err
	}

	commandArgs := containermanager.BuildCommandArgs(options.CustomCommand, user, !options.Background && ttyutil.IsTTY(), inspectResult.UnshareGroups)

	if inspectResult.ContainerStatus != containermanager.RunningStatus {
		return fmt.Errorf("container '%s' is not running, use 'otter start' first", options.ContainerName)
	}

	runOpt := runOptions{Interactive: true}
	if options.Background {
		runOpt = runOptions{}
	}
	if _, err := n.run(ctx, append(command, commandArgs...), runOpt); err != nil {
		return err
	}

	return nil
}

func (n *Nerdctl) run(ctx context.Context, args []string, opts runOptions) (string, error) {
	command := n.binary
	if n.root {
		args = append([]string{command}, args...)
		command = n.sudoCommand
	}

	cmd := exec.CommandContext(ctx, command, args...)

	if opts.Interactive {
		cmd.Stdout = os.Stdout
		cmd.Stdin = os.Stdin
		cmd.Stderr = os.Stderr

		err := cmd.Run()
		if err != nil {
			return "", fmt.Errorf("error running the interactive command :%w", err)
		}
		return "", nil
	}

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		captured := strings.TrimSpace(stderr.String())
		if captured != "" {
			return "", fmt.Errorf("command execution failed: %s", captured)
		}
		return "", fmt.Errorf("command execution failed: %w", err)
	}
	return stdout.String(), nil
}

// containerStatus inspects only the container's state, avoiding the extra
// image inspect performed by InspectContainer during setup polling.
func (n *Nerdctl) containerStatus(ctx context.Context, containerName string) (string, error) {
	return inspectStatus(ctx, n.run, []string{
		"container", "inspect", "--format", "{{.State.Status}}", containerName,
	}, containerName)
}

func (n *Nerdctl) generateEnterCommand(
	ctx context.Context,
	containerName string,
	containerConfig *containermanager.InspectResult,
	additionalFlags []string,
	background bool,
	noWorkDir bool,
	cleanPath bool,
	emptyEnv bool,
	addEnv []string,
) ([]string, error) {
	cmd := []string{}

	cmd = append(cmd, "exec")
	if background {
		cmd = append(cmd, "--detach")
	} else {
		cmd = append(cmd, "--interactive")
		// nerdctl exec has no --detach-keys equivalent (unlike docker/podman);
		// see nerdctl's own docs: "Unimplemented docker exec flags: --detach-keys".
	}

	if containerConfig.UnshareGroups {
		cmd = append(cmd, "--user=root")
	} else {
		userEnv := userenv.LoadUserEnvironment(ctx)
		cmd = append(cmd, fmt.Sprintf("--user=%s", userEnv.User))
	}

	if !background && ttyutil.IsTTY() {
		cmd = append(cmd, "--tty")
	}

	hostHome := containerConfig.ContainerHome
	if containerConfig.ContainerCustomHomeSource != "" {
		hostHome = containerConfig.ContainerCustomHomeSource
	}
	workdir, err := containermanager.GetWorkDir(hostHome, containerConfig.ContainerHome, noWorkDir, containerConfig.UnshareHostFs)
	if err != nil {
		return nil, fmt.Errorf("error getting the workdir: %w", err)
	}

	cmd = append(cmd, fmt.Sprintf("--workdir=%s", workdir))
	cmd = append(cmd, fmt.Sprintf("--env=PWD=%s", workdir))

	executablePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("error getting the executable path: %w", err)
	}

	cmd = append(cmd, fmt.Sprintf("--env=CONTAINER_ID=%s", containerName))
	cmd = append(cmd, fmt.Sprintf("--env=OTTER_PATH=%s", executablePath))
	hostEnv := userenv.LoadTargetUserEnvironment(ctx)
	if hostEnv != nil && hostEnv.Home != "" {
		cmd = append(cmd, fmt.Sprintf("--env=OTTER_HOST_HOME=%s", hostEnv.Home))
	}
	cmd = append(cmd, fmt.Sprintf("--env=OTTER_HOST_PATH=%s", os.Getenv("PATH")))

	if !emptyEnv {
		for _, env := range containermanager.FilterEnvVars() {
			cmd = append(cmd, fmt.Sprintf("--env=%s", env))
		}
	}

	// PATH is deliberately left unset here so the exec inherits the
	// container's own native PATH (needed by BuildCommandArgs's
	// getent/cut shell resolution below, which only exists under the
	// image's own package-manager-specific paths on some images, e.g.
	// Nix). The host's PATH is passed separately as HOST_PATH and merged
	// in by posix_integration.sh/fish_integration.fish once an interactive shell
	// actually starts, so host CLI tools stay reachable without
	// clobbering the container's own PATH first. --clean-path means "no
	// host paths added", so HOST_PATH is omitted entirely in that case.
	if !cleanPath {
		cmd = append(cmd, fmt.Sprintf("--env=HOST_PATH=%s", os.Getenv("PATH")))
	}

	xdgDataDirs := containermanager.BuildXDGPaths([]string{"/usr/local/share", "/usr/share"})
	cmd = append(cmd, fmt.Sprintf("--env=XDG_DATA_DIRS=%s", xdgDataDirs))

	xdgConfigDirs := containermanager.BuildXDGPaths([]string{"/etc/xdg"})
	cmd = append(cmd, fmt.Sprintf("--env=XDG_CONFIG_DIRS=%s", xdgConfigDirs))

	cmd = append(cmd, fmt.Sprintf("--env=XDG_CACHE_HOME=%s/.cache", containerConfig.ContainerHome))
	cmd = append(cmd, fmt.Sprintf("--env=XDG_CONFIG_HOME=%s/.config", containerConfig.ContainerHome))
	cmd = append(cmd, fmt.Sprintf("--env=XDG_DATA_HOME=%s/.local/share", containerConfig.ContainerHome))
	cmd = append(cmd, fmt.Sprintf("--env=XDG_STATE_HOME=%s/.local/state", containerConfig.ContainerHome))

	// Explicit --add-env values are applied last so they take precedence
	// over otter's own auto-computed PATH/XDG_* values above.
	for _, env := range addEnv {
		if strings.Contains(env, "=") {
			cmd = append(cmd, fmt.Sprintf("--env=%s", env))
		} else if val, ok := os.LookupEnv(env); ok {
			cmd = append(cmd, fmt.Sprintf("--env=%s=%s", env, val))
		} else {
			ui.DefaultLogger.Warn("env-var not found on host, skipping", "env", env)
		}
	}

	cmd = append(cmd, additionalFlags...)

	cmd = append(cmd, containerName)

	return cmd, nil
}

func (n *Nerdctl) Pause(ctx context.Context, containerName string) error {
	_, err := n.run(ctx, []string{"pause", containerName}, runOptions{})
	if err != nil {
		return fmt.Errorf("error pausing container '%s': %w", containerName, err)
	}
	return nil
}

func (n *Nerdctl) Unpause(ctx context.Context, containerName string) error {
	_, err := n.run(ctx, []string{"unpause", containerName}, runOptions{})
	if err != nil {
		return fmt.Errorf("error unpausing container '%s': %w", containerName, err)
	}
	return nil
}

func (n *Nerdctl) Start(ctx context.Context, containerName string) error {
	inspectResult, err := n.InspectContainer(ctx, containerName)
	if err != nil {
		if errors.Is(err, containermanager.ErrContainerNotFound) {
			return fmt.Errorf("container '%s' not found", containerName)
		}
		return fmt.Errorf("failed to inspect container '%s': %w", containerName, err)
	}
	if inspectResult.ContainerStatus == containermanager.RunningStatus {
		ui.DefaultLogger.Info("container is already running", "container", containerName)
		return nil
	}
	if inspectResult.ContainerStatus == containermanager.PausedStatus {
		return n.Unpause(ctx, containerName)
	}

	progress := ui.NewProgress(os.Stderr)
	bootStart := time.Now()
	logTimestamp := bootStart.UTC().Format(time.RFC3339Nano)

	_, err = n.run(ctx, []string{"start", containerName}, runOptions{})
	if err != nil {
		return err
	}

	inspectResult, err = n.InspectContainer(ctx, containerName)
	if err != nil || inspectResult.ContainerStatus != containermanager.RunningStatus {
		logs, err := n.run(ctx, []string{"logs", containerName}, runOptions{})
		if err != nil {
			return fmt.Errorf("could not inspect container logs: %w", err)
		}
		return fmt.Errorf("could not start entrypoint.\n%s", logs)
	}

	progress.Next("starting container...")

	if err := n.waitForSetup(ctx, containerName, bootStart, logTimestamp, progress); err != nil {
		return err
	}

	progress.Finalize("container setup complete!")
	return nil
}

//nolint:gocognit // setup watcher: explicit per-line branches with marker fast path
func (n *Nerdctl) waitForSetup(
	ctx context.Context,
	containerName string,
	bootStart time.Time,
	since string,
	progress *ui.Progress,
) error {
	seen := make(map[string]struct{})
	logRetryDelay := logsRetryInterval

	// Otter-managed containers always write container.ready before their
	// setup is complete. The log cursor deliberately overlaps by a couple of
	// seconds, so a restart can re-read the previous boot's
	// "container_setup_done" line. Only use that line as a completion signal
	// for images that do not carry the otter marker directory.
	otterManaged := hasOtterManagedMarker(ctx, n.run, containerName)

	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("nerdctl: %w", err)
		}

		// Status-only inspect: one runtime call instead of InspectContainer's
		// container-inspect + image-inspect pair.
		status, err := n.containerStatus(ctx, containerName)
		if err != nil {
			return fmt.Errorf("container stopped during setup: %w", err)
		}
		if status != containermanager.RunningStatus {
			return fmt.Errorf("container stopped during setup: status=%s", status)
		}

		// A container.ready marker written during this boot is the
		// authoritative setup-complete signal. The log-line check below
		// remains as a fallback for images that do not write the marker.
		if readyMarkerWrittenSince(ctx, n.run, containerName, bootStart) {
			return nil
		}

		// Advance the cursor with a small overlap: compute the next cursor
		// before fetching so a line emitted mid-fetch is still picked up by
		// the following poll. The seen set prevents processing it twice.
		nextSince := time.Now().UTC().Add(-logCursorOverlap).Format(time.RFC3339Nano)
		output, err := n.run(ctx, []string{"logs", "--since", since, containerName}, runOptions{})
		if err != nil {
			if err := sleepContext(ctx, logRetryDelay); err != nil {
				return fmt.Errorf("nerdctl: %w", err)
			}
			logRetryDelay *= 2
			if logRetryDelay > setupRetryBackoffMax {
				logRetryDelay = setupRetryBackoffMax
			}
			continue
		}
		logRetryDelay = logsRetryInterval
		since = nextSince

		lines := strings.Split(output, "\n")
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if _, ok := seen[line]; ok {
				continue
			}
			seen[line] = struct{}{}

			switch {
			case strings.HasPrefix(line, "+"):
				continue

			case isFatalSetupError(line):
				progress.Fail()
				return fmt.Errorf("container setup error: %s", line)

			case strings.HasPrefix(line, "Error:"):
				ui.DefaultLogger.Warn("ignoring non-fatal setup log line", "line", line)

			case strings.HasPrefix(line, "Warning:"):
				ui.DefaultLogger.Warn(line)

			case strings.HasPrefix(line, "otter:"):
				parts := strings.SplitN(line, " ", 2)
				if len(parts) > 1 {
					progress.Done()
					progress.Next("%s", parts[1])
				}

			case strings.HasPrefix(line, "container_setup_done"):
				if !otterManaged {
					return nil
				}
			}
		}

		if err := sleepContext(ctx, setupPollInterval); err != nil {
			return fmt.Errorf("nerdctl: %w", err)
		}
	}
}

func (n *Nerdctl) FileExistsInContainer(ctx context.Context, containerName string, path string) (bool, error) {
	exists, err := containermanager.ProbeFileExistsInContainer(ctx, n.binary, n.root, n.sudoCommand, containerName, path)
	if err != nil {
		return false, fmt.Errorf("nerdctl file probe: %w", err)
	}
	return exists, nil
}

func (n *Nerdctl) IsSetupDone(ctx context.Context, containerName string) bool {
	// A borked container must never be reported as ready, even if a stale
	// ready marker survived a failed marker removal during init.
	_, err := n.run(ctx, []string{"exec", containerName, "sh", "-c",
		"test -f /usr/lib/otter/container.ready && [ ! -f /usr/lib/otter/container.borked ]"}, runOptions{})
	return err == nil
}

func (n *Nerdctl) Journal(ctx context.Context, containerName string, opts containermanager.JournalOptions) error {
	args := []string{"logs"}
	if opts.Follow {
		args = append(args, "--follow")
	}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	if opts.Until != "" {
		args = append(args, "--until", opts.Until)
	}
	if opts.Timestamps {
		args = append(args, "--timestamps")
	}
	if opts.Tail >= 0 {
		args = append(args, "--tail", strconv.Itoa(opts.Tail))
	}
	args = append(args, containerName)
	_, err := n.run(ctx, args, runOptions{Interactive: true})
	return err
}
