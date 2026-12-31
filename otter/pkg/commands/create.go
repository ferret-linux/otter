package commands

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/registry"
	"github.com/reynard-linux/otter/pkg/ui"
)

type ContainerAlreadyExistsError struct {
	ContainerName string
}

func (e *ContainerAlreadyExistsError) Error() string {
	return fmt.Sprintf("container named '%s' already exists", e.ContainerName)
}

type CreateCommand struct {
	cfg              *config.Values
	containerManager containermanager.ContainerManager
	entryCmd         *EntryCommand
	progress         *ui.Progress
}

type CreateOptions struct {
	// creationToken lets clone identify the container during rollback;
	// create makes one when it is empty.
	creationToken string
	// Ephemeral is the ephemeral state the box starts with, written into
	// its host record; nil for a normal box.
	Ephemeral *ephemeral.State
	// ClonedFrom records what a clone was made from; zero for any other
	// container.
	ClonedFrom containermanager.CloneOrigin
	// PrivateImage is the otter-owned image ContainerImage names, for a
	// restored or cloned container; remove deletes it with the last
	// container that uses it.
	PrivateImage string
	// OCIImage is the registry image recorded in the oci-image marker when the
	// engine image is a local one (a restore's scratch tag). A clone records
	// its source's; otherwise the resolved image is recorded.
	OCIImage string
	// ContainerImage image to use for the container
	ContainerImage string
	// ContainerName name of the otter container
	ContainerName string
	// ContainerHostname hostname to set inside the container
	ContainerHostname string
	// ContainerPlatform platform to use for the container (e.g., linux/amd64, linux/arm64)
	ContainerPlatform string
	// ContainerShell custom shell to use inside the container instead of the host shell
	ContainerShell string
	Nopasswd       bool

	// UnshareNetNs if true, do not share host network namespace
	UnshareNetNs bool
	// UnshareDevsys if true, do not share host devices and sysfs dirs from host
	UnshareDevsys bool
	// UnshareGroups if true, do not forward user's additional groups into the container
	UnshareGroups bool
	// UnshareIpc if true, do not share host IPC namespace
	UnshareIpc bool
	// UnshareProcess if true, do not share host process namespace
	UnshareProcess bool
	// UnshareHostFs if true, do not mount the host root filesystem at
	// /run/host. This is an opt-out of otter's bridge, not a security
	// boundary: user volumes and additional flags can reintroduce access.
	UnshareHostFs bool
	// UnshareTmpfs if true, give the container a private /tmp instead of the
	// host's. Implied by Init: an init's boot cleans /tmp.
	UnshareTmpfs bool

	AdditionalFlags      []string
	AdditionalVolumes    []string
	AdditionalPackages   []string
	ContainerPreInitHook string
	ContainerInitHook    string

	ContainerUserCustomHome string
	ContainerHomePrefix     string
	Init                    bool

	GPU           string
	NoUsernsLimit bool
	Memory        string
	CPUThreads    int
	// Swap is swap on top of Memory ("0" for none); Cpuset the CPUs the
	// container may use; PidsLimit its process limit (0: the engine's).
	Swap      string
	Cpuset    string
	PidsLimit int
	// HomeMapping is how the home is shared where the engine can't map the
	// container user to you (rootless docker and nerdctl): auto, acl, fuse
	// or chown.
	HomeMapping string

	GenerateEntry bool
	Rootful       bool

	ContainerAlwaysPull bool
	// NoFetch marks a restore-created container whose image is already loaded
	// into a locally generated scratch tag. It bypasses registry resolution,
	// pulls, and staleness checks in the same way a clone does.
	NoFetch bool
	// JSON suppresses human progress/log output when assemble wraps create.
	JSON bool
}

type CreateResult struct {
	ContainerName     string
	ContainerImage    string
	ContainerHostname string
	AlreadyExisted    bool
}

func NewCreateCommand(cfg *config.Values, cm containermanager.ContainerManager, progress *ui.Progress) *CreateCommand {
	if progress == nil {
		progress = ui.NewProgress(os.Stderr)
	}
	return &CreateCommand{
		cfg:              cfg,
		containerManager: cm,
		entryCmd:         NewEntryCommand(NewListCommand(cm), cm),
		progress:         progress,
	}
}

//nolint:gocognit,funlen // ignore complexity here, the function orchestrates multi-step container creation
func (c *CreateCommand) Execute(ctx context.Context, opts CreateOptions) (*CreateResult, error) {
	opts.ContainerShell = c.makeContainerShell(&opts)
	opts.GPU = c.makeGpu(&opts)
	if err := c.validate(opts); err != nil {
		// Only a new box can be made rootful instead.
		if _, ok := errors.AsType[*undelegatedError](err); ok {
			return nil, fmt.Errorf("%w, or use --root", err)
		}
		return nil, err
	}

	effectiveImage := opts.ContainerImage
	if !opts.NoFetch && effectiveImage == "" {
		effectiveImage = c.cfg.DefaultContainerImage
		if effectiveImage == "" {
			return nil, errors.New("no image: pass --image or set images.default in otter.conf")
		}
	}
	containerName := c.makeContainerName(&opts, effectiveImage)
	if containerName == "" {
		return nil, errors.New("no container name: pass a name, --image, or set container.name in otter.conf")
	}
	if !validContainerName(containerName) {
		return nil, fmt.Errorf("invalid container name %q: use letters, digits, '_', '.' or '-', starting with a letter or digit", containerName)
	}
	opts.ContainerName = containerName

	if c.containerManager.Exists(ctx, containerName) {
		printContainerAlreadyExists(c.progress, containerName, opts.Rootful, opts.JSON)
		return &CreateResult{ContainerName: containerName, AlreadyExisted: true}, nil
	}

	containerHostname, err := c.makeContainerHostname(&opts)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve container hostname: %w", err)
	}
	// Capture whether --hostname (or its otter.conf default) was explicitly
	// set before any further defaulting happens, so providers can rely on
	// this instead of comparing the resolved hostname string against the
	// host's current hostname.
	containerHostnameExplicit := opts.ContainerHostname != "" || c.cfg.DefaultHostname != ""

	containerUserCustomHome := c.makeContainerUserCustomHome(&opts, containerName)
	if containerUserCustomHome != "" {
		if err := containermanager.CheckHomeDirectory(containerUserCustomHome); err != nil {
			return nil, fmt.Errorf("prepare custom home: %w", err)
		}
	}
	targetUserHome := userenv.LoadTargetUserEnvironment(ctx).Home

	imageResolution, err := c.makeContainerImage(ctx, &opts)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve container image: %w", err)
	}
	containerImage := imageResolution.Image

	ociImage := opts.OCIImage

	homeMapping, err := c.homeMappingFor(ctx, opts)
	if err != nil {
		return nil, err
	}

	// A cloned or restored container runs on an image otter made locally, so
	// registry pulls and staleness checks do not apply to it.
	if !opts.NoFetch {
		switch {
		case !c.containerManager.ImageExists(ctx, containerImage):
			// Missing image always auto-pulls unconditionally.
			if err := registry.Pull(ctx, c.containerManager, containerImage, opts.ContainerPlatform, c.progress); err != nil {
				return nil, fmt.Errorf("failed to pull image '%s': %w", containerImage, err)
			}
		case opts.ContainerAlwaysPull:
			if err := registry.Pull(ctx, c.containerManager, containerImage, opts.ContainerPlatform, c.progress); err != nil {
				return nil, fmt.Errorf("failed to pull image '%s': %w", containerImage, err)
			}
		case imageResolution.Props != nil:
			if err := c.checkImageStaleness(ctx, imageResolution.Props, containerImage, opts); err != nil {
				return nil, err
			}
		}
	}

	if source := opts.ClonedFrom.Source; source != "" {
		c.progress.Next("creating '%s' as a clone of '%s'", containerName, source)
	} else {
		c.progress.Next("creating '%s' using image '%s'", containerName, cmp.Or(opts.ContainerImage, c.cfg.DefaultContainerImage))
	}

	token := cmp.Or(opts.creationToken, rand.Text())
	receiptDir, err := makeReceiptDir(ctx, token)
	if err != nil {
		c.progress.Fail()
		return nil, err
	}
	err = c.containerManager.Create(
		ctx,
		containermanager.CreateOptions{
			ContainerName:             containerName,
			ContainerImage:            containerImage,
			PrivateImage:              opts.PrivateImage,
			CreationToken:             token,
			ContainerUserCustomHome:   containerUserCustomHome,
			TargetUserHome:            targetUserHome,
			ContainerHostname:         containerHostname,
			ContainerHostnameExplicit: containerHostnameExplicit,
			ContainerShell:            opts.ContainerShell,
			ContainerPlatform:         opts.ContainerPlatform,
			Nopasswd:                  opts.Nopasswd,
			UnshareDevsys:             opts.UnshareDevsys,
			UnshareGroups:             opts.UnshareGroups,
			UnshareIPC:                opts.UnshareIpc,
			UnshareNetNS:              opts.UnshareNetNs,
			UnshareProcess:            opts.UnshareProcess,
			UnshareHostFs:             opts.UnshareHostFs,
			UnshareTmpfs:              opts.UnshareTmpfs,
			AdditionalFlags:           opts.AdditionalFlags,
			AdditionalVolumes:         opts.AdditionalVolumes,
			Init:                      opts.Init,
			GPU:                       opts.GPU,
			NoUsernsLimit:             opts.NoUsernsLimit,
			Memory:                    opts.Memory,
			CPUThreads:                opts.CPUThreads,
			Swap:                      opts.Swap,
			Cpuset:                    opts.Cpuset,
			PidsLimit:                 opts.PidsLimit,
			ImageVariant:              imageResolution.Variant,
			ScriptsDir:                c.cfg.ScriptsDir,
			ReceiptDir:                receiptDir,
		},
	)

	if err != nil {
		c.progress.Fail()
		removeReceiptDir(ctx, token)
		return nil, fmt.Errorf("failed to create container: %w", err)
	}

	if err := c.recordCreateOptions(ctx, containerName, opts, cmp.Or(ociImage, containerImage), homeMapping); err != nil {
		c.progress.Fail()
		c.discardUnrecorded(ctx, containerName, opts)
		removeReceiptDir(ctx, token)
		return nil, fmt.Errorf("failed to record create options: %w", err)
	}

	c.progress.Done()

	if opts.GenerateEntry {
		_, err := c.entryCmd.Execute(
			ctx,
			&EntryOptions{
				ContainerNames: []string{containerName},
				Root:           opts.Rootful,
				JSON:           opts.JSON,
			},
		)
		if err != nil {
			return nil, fmt.Errorf("failed to generate entry for container %s: %w", containerName, err)
		}
	}

	result := &CreateResult{
		ContainerName:     containerName,
		ContainerImage:    containerImage,
		ContainerHostname: containerHostname,
	}

	printCreateCompleted(c.progress, result.ContainerName, opts.Rootful, opts.JSON)

	return result, nil
}

func printCreateCompleted(progress *ui.Progress, containerName string, rootful, jsonOutput bool) {
	rootFlag := ""
	if rootful {
		rootFlag = "--root "
	}

	progress.Finalize("'%s' successfully created", containerName)
	if !jsonOutput {
		ui.DefaultLogger.Info(fmt.Sprintf("to enter, run: otter enter %s%s", rootFlag, containerName))
	}
}

func printContainerAlreadyExists(progress *ui.Progress, containerName string, rootful, jsonOutput bool) {
	rootFlag := ""
	if rootful {
		rootFlag = "--root "
	}

	progress.Finalize("container named '%s' already exists", containerName)
	if !jsonOutput {
		ui.DefaultLogger.Info(fmt.Sprintf("to enter, run: otter enter %s%s", rootFlag, containerName))
	}
}

func validateShell(shell string) error {
	if shell == "" {
		return nil
	}
	switch shell {
	case shellBash, shellZsh, shellFish, shellNu:
		return nil
	default:
		return fmt.Errorf("invalid shell %q, must be one of: bash, zsh, fish, nu", shell)
	}
}

// validateUnshareHostFs rejects host-env tokens that would reintroduce the
// marker env, plus env files whose contents cannot be inspected. Rejection is
// deliberate: duplicate --env precedence is engine-specific, so an override
// cannot be safely appended after the user's flags.
func validateUnshareHostFs(opts CreateOptions) error {
	if !opts.UnshareHostFs {
		return nil
	}
	for i, flag := range opts.AdditionalFlags {
		key, value, hasValue := strings.Cut(flag, "=")
		switch key {
		case "--env", "-e":
			if hasValue && strings.HasPrefix(value, "OTTER_UNSHARE_HOST_FS=") {
				return errors.New(
					"--unshare-host-fs cannot be combined with an OTTER_UNSHARE_HOST_FS override in --additional-flags",
				)
			}
			if !hasValue && i+1 < len(opts.AdditionalFlags) &&
				strings.HasPrefix(opts.AdditionalFlags[i+1], "OTTER_UNSHARE_HOST_FS=") {
				return errors.New(
					"--unshare-host-fs cannot be combined with an OTTER_UNSHARE_HOST_FS override in --additional-flags",
				)
			}
		case "--env-file", "--envfile":
			return errors.New(
				"--unshare-host-fs cannot be combined with --env-file in --additional-flags",
			)
		}
	}
	return nil
}

func validateGpu(gpu string) error {
	switch gpu {
	case "", gpuMesa, gpuNvidia, gpuNvidiaToolkit:
		return nil
	default:
		return fmt.Errorf("invalid gpu %q, must be one of: mesa, nvidia, nvidia-toolkit", gpu)
	}
}

func validateMemory(memory string) error {
	if memory == "" {
		return nil
	}
	matched, _ := regexp.MatchString(`^[0-9]+(m|g)$`, memory)
	if !matched {
		return errors.New("invalid memory format, use m or g suffix (e.g. 512m, 2g)")
	}
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return fmt.Errorf("failed to read memory info: %w", err)
	}
	var totalKB uint64
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			if _, err := fmt.Sscanf(line, "MemTotal: %d kB", &totalKB); err != nil {
				return fmt.Errorf("failed to parse MemTotal: %w", err)
			}
			break
		}
	}
	value, err := strconv.ParseUint(memory[:len(memory)-1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid memory value %q: %w", memory, err)
	}
	const maxUint64 = ^uint64(0)
	suffix := memory[len(memory)-1]
	multiplier := uint64(1024)
	unit := "m"
	if suffix == 'g' {
		multiplier = 1024 * 1024
		unit = "g"
	}
	if value > maxUint64/multiplier {
		return fmt.Errorf("memory value %q is too large", memory)
	}
	valueKB := value * multiplier
	if valueKB > totalKB {
		if unit == "g" {
			return fmt.Errorf("not enough memory, host has %dg", totalKB/1024/1024)
		}
		return fmt.Errorf("not enough memory, host has %dm", totalKB/1024)
	}
	return nil
}

func validateCPUThreads(threads int) error {
	if threads == 0 {
		return nil
	}
	if threads < 0 {
		return errors.New("cpu-threads must be greater than 0")
	}
	data, err := os.ReadFile("/sys/devices/system/cpu/present")
	if err != nil {
		return fmt.Errorf("failed to read cpu info: %w", err)
	}
	hostThreads, err := countPresentCPUs(string(data))
	if err != nil {
		return err
	}
	if threads > hostThreads {
		return fmt.Errorf("not enough threads, host has max %d threads available", hostThreads)
	}
	return nil
}

// countPresentCPUs counts the CPUs listed in /sys/devices/system/cpu/present.
// The file is a comma-separated list of single CPUs and inclusive ranges
// (e.g. "0-1,4,8-11"), not necessarily one contiguous range.
func countPresentCPUs(data string) (int, error) {
	groups := strings.Split(strings.TrimSpace(data), ",")
	total := 0
	for _, group := range groups {
		parts := strings.SplitN(group, "-", 2) //nolint:mnd // range separator has two sides
		start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		if err != nil || start < 0 {
			return 0, errors.New("failed to parse cpu info")
		}
		end := start
		if len(parts) == 2 { //nolint:mnd // range separator has two sides
			end, err = strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil || end < start {
				return 0, errors.New("failed to parse cpu info")
			}
		}
		total += end - start + 1
	}
	return total, nil
}

func (c *CreateCommand) makeGpu(opts *CreateOptions) string {
	if opts.GPU != "" {
		return opts.GPU
	}
	return gpuMesa
}

func (c *CreateCommand) makeContainerShell(opts *CreateOptions) string {
	if opts.ContainerShell != "" {
		return opts.ContainerShell
	}
	if c.cfg.DefaultShell != "" {
		return c.cfg.DefaultShell
	}
	switch filepath.Base(os.Getenv("SHELL")) {
	case shellBash, shellZsh, shellFish, shellNu:
		return filepath.Base(os.Getenv("SHELL"))
	default:
		return shellBash
	}
}

// makeContainerImage resolves the effective image before deciding whether it
// is ours or generic. The default image goes through the same path as an
// explicit --image, so a full non-ours ref is correctly treated as generic.
func (c *CreateCommand) makeContainerImage(ctx context.Context, opts *CreateOptions) (*registry.ResolveResult, error) {
	effective := opts.ContainerImage
	if effective == "" {
		effective = c.cfg.DefaultContainerImage
	}

	if opts.NoFetch || effective == "" {
		return &registry.ResolveResult{
			Image:    effective,
			Variant:  registry.VariantGeneric,
			Reliable: true,
		}, nil
	}

	props, err := registry.Fetch(ctx)
	if err != nil {
		if strings.ContainsAny(effective, "/:") || c.containerManager.ImageExists(ctx, effective) {
			return &registry.ResolveResult{
				Image:    effective,
				Variant:  registry.VariantGeneric,
				Reliable: true,
			}, nil
		}
		return nil, fmt.Errorf("failed to fetch registry properties: %w", err)
	}
	res, err := registry.ResolveEntry(props, effective)
	if err != nil {
		if strings.ContainsAny(effective, "/:") || c.containerManager.ImageExists(ctx, effective) {
			return &registry.ResolveResult{
				Image:    effective,
				Variant:  registry.VariantGeneric,
				Reliable: true,
			}, nil
		}
		_ = reportUnknownImage(props, err)
		return nil, fmt.Errorf("failed to resolve image '%s': %w", effective, err)
	}
	return &res, nil
}

// checkImageStaleness compares the locally present image against the latest
// known remote build and warns or auto-pulls per the configured thresholds.
// Only called when the image already exists locally and ContainerAlwaysPull
// is not set.
func (c *CreateCommand) checkImageStaleness(
	ctx context.Context,
	props *registry.ImagesProperties,
	containerImage string,
	opts CreateOptions,
) error {
	st := registry.CheckStaleness(ctx, c.containerManager, props, containerImage)

	switch st.State {
	case registry.StalenessBehind:
		switch {
		case c.cfg.StalenessAutopullThreshold > 0 && st.Diff >= c.cfg.StalenessAutopullThreshold:
			if err := registry.Pull(ctx, c.containerManager, containerImage, opts.ContainerPlatform, c.progress); err != nil {
				return fmt.Errorf("failed to pull image '%s': %w", containerImage, err)
			}
		case c.cfg.StalenessWarnThreshold > 0 && st.Diff >= c.cfg.StalenessWarnThreshold && !opts.JSON:
			ui.DefaultLogger.Warn("image is behind upstream", "image", ui.TrimImageRef(containerImage), "local", st.LocalBuild, "latest", st.RemoteBuild)
		}
	case registry.StalenessAhead:
		if !opts.JSON {
			ui.DefaultLogger.Warn("image is ahead of upstream", "image", ui.TrimImageRef(containerImage), "local", st.LocalBuild, "latest", st.RemoteBuild)
		}
	case registry.StalenessUnknown:
		// Local build label missing or unreadable — treat like a missing
		// image and pull to heal, no special-casing for pre-feature images.
		if err := registry.Pull(ctx, c.containerManager, containerImage, opts.ContainerPlatform, c.progress); err != nil {
			return fmt.Errorf("failed to pull image '%s': %w", containerImage, err)
		}
	case registry.StalenessCurrent, registry.StalenessNotOtterImage:
		// nothing to do
	}

	return nil
}

// Determine right containerName to use
//
// If no name is specified and no image is specified, then let's
// set a default name for the container, that is distinguishable from the default
// toolbx one. This will avoid problems when using both toolbx and otter on
// the same system.
//
// If no container_name is declared, we build our container name starting from the
// container image specified. Short image names (no registry path or tag) get a
// "my-" prefix so multiple containers built from bare distro names remain
// distinguishable from the default toolbx naming; images with an explicit
// registry path or tag are derived directly from their last path segment.
// A digest is not part of the name. An empty configured name derives the
// name from the default image the same way.
//
// Examples:
//
//	alpine -> my-alpine
//	ubuntu:20.04 -> ubuntu-20.04
//	registry.fedoraproject.org/fedora-toolbox:39 -> fedora-toolbox-39
//	ghcr.io/void-linux/void-linux:latest-full-x86_64 -> void-linux-latest-full-x86_64
//	docker.io/library/alpine@sha256:... -> alpine
func (c *CreateCommand) makeContainerName(opts *CreateOptions, containerImage string) string {
	containerName := opts.ContainerName
	if containerName == "" && opts.ContainerImage == "" {
		containerName = c.cfg.DefaultContainerName
	}
	if containerName == "" && containerImage != "" {
		ref, _, _ := strings.Cut(containerImage, "@")
		if !strings.ContainsAny(ref, "/:") {
			containerName = "my-" + strings.ToLower(ref)
		} else {
			containerName = strings.ReplaceAll(path.Base(ref), ":", "-")
		}
	}

	return containerName
}

// cgroupControllers reports the cgroup controllers rootless containers can
// use; a probe replaces it.
//
//nolint:gochecknoglobals // a seam for probes
var cgroupControllers = containermanager.DelegatedControllers

// memoryController is the cgroup controller --memory and --swap need.
const memoryController = "memory"

// limitControllers are the limits a create or modify asks for.
type limitControllers struct {
	Memory, Swap, Cpuset  string
	CPUThreads, PidsLimit int
}

// checkDelegatedLimits refuses a rootless limit whose cgroup controller
// your user's systemd doesn't delegate: the engine would fail to start the
// box, and podman keeps a failed update's value, so a box would stop
// starting at all.
func checkDelegatedLimits(limits limitControllers, rootful bool) error {
	if rootful {
		return nil
	}
	have, ok := cgroupControllers()
	if !ok {
		return nil
	}
	needs := []struct {
		flag, controller string
		set              bool
	}{
		{"--memory", memoryController, limits.Memory != ""},
		{"--swap", memoryController, limits.Swap != ""},
		{"--cpu-threads", "cpu", limits.CPUThreads > 0},
		{"--cpuset", "cpuset", limits.Cpuset != ""},
		{"--pids-limit", "pids", limits.PidsLimit > 0},
	}
	for _, need := range needs {
		if need.set && !have[need.controller] {
			return &undelegatedError{flag: need.flag, controller: need.controller}
		}
	}
	return nil
}

// undelegatedError is a rootless limit whose cgroup controller systemd
// doesn't delegate.
type undelegatedError struct{ flag, controller string }

func (e *undelegatedError) Error() string {
	return fmt.Sprintf("%s needs the %s cgroup controller, which systemd doesn't delegate to your user "+
		"for rootless containers (see 'Applying Resource Limits' in the docs)", e.flag, e.controller)
}

// validate checks the option values before anything is made. clone runs it
// on the options it will create with, before it stops or copies anything.
func (c *CreateCommand) validate(opts CreateOptions) error {
	if opts.ContainerHomePrefix != "" && !filepath.IsAbs(opts.ContainerHomePrefix) {
		return errors.New("container.home-prefix must be an absolute path")
	}
	if err := validateShell(c.makeContainerShell(&opts)); err != nil {
		return fmt.Errorf("shell validation failed: %w", err)
	}
	gpu := c.makeGpu(&opts)
	if err := validateGpu(gpu); err != nil {
		return fmt.Errorf("gpu validation failed: %w", err)
	}
	if gpu == gpuNvidiaToolkit && !containermanager.NvidiaToolkitAvailable() {
		return errors.New(
			"--gpu=nvidia-toolkit requires the NVIDIA Container Toolkit to be installed " +
				"and a CDI spec generated on the host (nvidia-ctk cdi generate); " +
				"neither nvidia-ctk nor a CDI spec file could be found",
		)
	}
	if err := validateMemory(opts.Memory); err != nil {
		return fmt.Errorf("memory validation failed: %w", err)
	}
	if _, err := containermanager.SwapLimit(opts.Memory, opts.Swap); err != nil {
		return fmt.Errorf("invalid swap: %w", err)
	}
	if err := validateCpuset(opts.Cpuset); err != nil {
		return err
	}
	if opts.PidsLimit < 0 {
		return fmt.Errorf("invalid --pids-limit %d, must be 0 or more", opts.PidsLimit)
	}
	if err := validateHomeMapping(opts, c.cfg); err != nil {
		return err
	}
	if err := validateCPUThreads(opts.CPUThreads); err != nil {
		return fmt.Errorf("cpu-threads validation failed: %w", err)
	}
	if err := validateUnshareHostFs(opts); err != nil {
		return err
	}
	if err := checkDelegatedLimits(limitControllers{
		Memory: opts.Memory, Swap: opts.Swap, Cpuset: opts.Cpuset,
		CPUThreads: opts.CPUThreads, PidsLimit: opts.PidsLimit,
	}, opts.Rootful); err != nil {
		return err
	}
	if opts.ContainerHostname != "" && !config.ValidHostname(opts.ContainerHostname) {
		return fmt.Errorf(
			"invalid hostname %q: use dot-separated labels of letters, digits and '-', at most %d characters",
			opts.ContainerHostname, config.MaxHostnameLength)
	}
	return nil
}

// makeContainerHostname returns --hostname, else the configured default, both
// of which must be valid host names. Otherwise it uses the host's name, or
// with a private network namespace "<container>.<host>", shortened to the
// container part when that would be too long.
func (c *CreateCommand) makeContainerHostname(opts *CreateOptions) (string, error) {
	if opts.ContainerHostname == "" && c.cfg.DefaultHostname == "" {
		return defaultHostname(c.cfg, opts.ContainerName, opts.UnshareNetNs)
	}
	hostname := cmp.Or(opts.ContainerHostname, c.cfg.DefaultHostname)
	if !config.ValidHostname(hostname) {
		return "", fmt.Errorf(
			"invalid hostname %q: use dot-separated labels of letters, digits and '-', at most %d characters",
			hostname, config.MaxHostnameLength)
	}
	return hostname, nil
}

// Determine right containerUserCustomHome to use
//
// We check if the user has a custom home prefix to use for the container home.
// If we have a home prefix to use, and no custom home set, then we set
// the custom home to be PREFIX/CONTAINER_NAME
func (c *CreateCommand) makeContainerUserCustomHome(
	opts *CreateOptions,
	containerName string,
) string {
	containerUserCustomHome := strings.TrimRight(opts.ContainerUserCustomHome, "/")
	if opts.ContainerHomePrefix != "" && containerUserCustomHome == "" {
		containerUserCustomHome = filepath.Join(opts.ContainerHomePrefix, containerName)
	}
	return containerUserCustomHome
}

// discardUnrecorded removes a container whose create options could not be
// recorded, since it can't be read back: the container and its home anchor.
func (c *CreateCommand) discardUnrecorded(ctx context.Context, name string, opts CreateOptions) {
	if err := c.containerManager.Remove(ctx, name, containermanager.RmOptions{Force: true}); err != nil {
		ui.DefaultLogger.Warn("could not remove the container after a failed create", "container", name, "error", err)
	}
	anchor := containermanager.HomeAnchorPath(userenv.LoadTargetUserEnvironment(ctx).Home,
		containermanager.ContainerKey(c.containerManager.Name(), opts.Rootful, name))
	if err := containermanager.RemoveHomeAnchor(anchor); err != nil {
		ui.DefaultLogger.Warn("could not remove the home anchor after a failed create", "anchor", anchor, "error", err)
	}
}

// recordCreateOptions writes the marker files that keep the create options
// no label or engine value records, and an ephemeral box's host record.
func (c *CreateCommand) recordCreateOptions(
	ctx context.Context,
	name string,
	opts CreateOptions,
	ociImage, homeMapping string,
) error {
	var packages []string
	for _, entry := range opts.AdditionalPackages {
		packages = append(packages, strings.Fields(entry)...)
	}
	files, err := containermanager.Markers{
		Platform:        opts.ContainerPlatform,
		Volumes:         opts.AdditionalVolumes,
		OCIImage:        ociImage,
		ExtraPackages:   packages,
		PreInitHooks:    opts.ContainerPreInitHook,
		PostInitHooks:   opts.ContainerInitHook,
		AdditionalFlags: opts.AdditionalFlags,
		HomeMapping:     homeMapping,
		ClonedFrom:      opts.ClonedFrom,
	}.Files()
	if err != nil {
		return fmt.Errorf("encode markers: %w", err)
	}
	if err := c.containerManager.WriteMarkers(ctx, name, files); err != nil {
		return fmt.Errorf("write markers: %w", err)
	}
	if opts.Ephemeral == nil {
		return nil
	}
	inspect, err := c.containerManager.InspectContainer(ctx, name)
	if err != nil {
		return fmt.Errorf("inspect the new box: %w", err)
	}
	return updateBoxRecord(ctx, c.containerManager, inspect, func(r *hoststate.Record) bool {
		r.Ephemeral = opts.Ephemeral
		return true
	})
}

var cpusetPattern = regexp.MustCompile(`^[0-9]+(-[0-9]+)?(,[0-9]+(-[0-9]+)?)*$`)

// validateCpuset checks --cpuset's list syntax ("0-3", "0,2", "0-1,4"),
// and that the host has those CPUs online.
func validateCpuset(cpuset string) error {
	if cpuset == "" {
		return nil
	}
	if !cpusetPattern.MatchString(cpuset) {
		return fmt.Errorf("invalid --cpuset %q, use CPU numbers and ranges (e.g. 0-3, 0,2)", cpuset)
	}
	return checkCpusetOnline(cpuset)
}

// onlineCPUs reads the host's online CPU list; a probe replaces it.
//
//nolint:gochecknoglobals // a seam for probes
var onlineCPUs = func() (string, bool) {
	data, err := os.ReadFile("/sys/devices/system/cpu/online")
	return string(data), err == nil
}

// checkCpusetOnline refuses a cpuset naming a CPU the host doesn't have
// online: podman stores such a value without asking the runtime, and the
// box then never starts. An unreadable online list refuses nothing.
func checkCpusetOnline(cpuset string) error {
	list, ok := onlineCPUs()
	if !ok {
		return nil
	}
	online, ok := cpuRanges(strings.TrimSpace(list))
	if !ok || len(online) == 0 {
		return nil
	}
	isOnline := func(cpu int) bool {
		return slices.ContainsFunc(online, func(r [2]int) bool { return cpu >= r[0] && cpu <= r[1] })
	}
	wanted, ok := cpuRanges(cpuset)
	if !ok {
		return fmt.Errorf("invalid --cpuset %q", cpuset)
	}
	highest := online[len(online)-1][1]
	for _, r := range wanted {
		for cpu := r[0]; cpu <= r[1]; cpu++ {
			if cpu > highest || !isOnline(cpu) {
				return fmt.Errorf("invalid --cpuset %q: CPU %d is not online (online: %s)", cpuset, cpu, strings.TrimSpace(list))
			}
		}
	}
	return nil
}

// cpuRanges reads a CPU list ("0-3,6") as ranges, in order.
func cpuRanges(list string) ([][2]int, bool) {
	var out [][2]int
	for part := range strings.SplitSeq(list, ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil, false
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return nil, false
			}
		}
		out = append(out, [2]int{a, b})
	}
	slices.SortFunc(out, func(x, y [2]int) int { return x[1] - y[1] })
	return out, true
}

// validateHomeMapping checks --home-mapping and the home-mapping setting
// before any engine call.
func validateHomeMapping(opts CreateOptions, cfg *config.Values) error {
	if opts.HomeMapping != "" {
		if err := containermanager.ValidHomeMapping(opts.HomeMapping); err != nil {
			return fmt.Errorf("--home-mapping: %w", err)
		}
	}
	if cfg.DefaultHomeMapping != "" {
		if err := containermanager.ValidHomeMapping(cfg.DefaultHomeMapping); err != nil {
			return fmt.Errorf("settings.home-mapping: %w", err)
		}
	}
	return nil
}

// homeMappingFor returns the home mapping choice to record: the flag (a
// clone passes its source's), else the setting. It is empty where the engine maps
// the container user to you itself, which needs no choice.
func (c *CreateCommand) homeMappingFor(ctx context.Context, opts CreateOptions) (string, error) {
	needs, err := c.containerManager.NeedsHomeMapping(ctx)
	if err != nil {
		return "", fmt.Errorf("choose the home mapping: %w", err)
	}
	if !needs {
		if opts.HomeMapping != "" && !opts.JSON {
			ui.DefaultLogger.Info(fmt.Sprintf(
				"--home-mapping has no effect with %s: it maps the container user to you itself",
				c.containerManager.Name()))
		}
		return "", nil
	}
	return cmp.Or(opts.HomeMapping, c.cfg.DefaultHomeMapping, containermanager.HomeMappingAuto), nil
}
