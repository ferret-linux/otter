package commands

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ferret-linux/otter/internal/userenv"
	"github.com/ferret-linux/otter/pkg/config"
	"github.com/ferret-linux/otter/pkg/containermanager"
	"github.com/ferret-linux/otter/pkg/registry"
	"github.com/ferret-linux/otter/pkg/ui"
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
	// ContainerClone name of the otter container to use as base for a new container
	ContainerClone string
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

//nolint:cyclop,gocognit,gocyclo,funlen // ignore complexity here, the function orchestrates multi-step container creation
func (c *CreateCommand) Execute(ctx context.Context, opts CreateOptions) (*CreateResult, error) {
	opts.ContainerShell = c.makeContainerShell(&opts)

	if err := validateShell(opts.ContainerShell); err != nil {
		return nil, fmt.Errorf("shell validation failed: %w", err)
	}

	opts.GPU = c.makeGpu(&opts)

	if err := validateGpu(opts.GPU); err != nil {
		return nil, fmt.Errorf("gpu validation failed: %w", err)
	}
	if opts.GPU == gpuNvidiaToolkit && !containermanager.NvidiaToolkitAvailable() {
		return nil, errors.New(
			"--gpu=nvidia-toolkit requires the NVIDIA Container Toolkit to be installed " +
				"and a CDI spec generated on the host (nvidia-ctk cdi generate); " +
				"neither nvidia-ctk nor a CDI spec file could be found",
		)
	}
	if err := validateMemory(opts.Memory); err != nil {
		return nil, fmt.Errorf("memory validation failed: %w", err)
	}
	if _, err := containermanager.SwapLimit(opts.Memory, opts.Swap); err != nil {
		return nil, fmt.Errorf("invalid swap: %w", err)
	}
	if err := validateCpuset(opts.Cpuset); err != nil {
		return nil, err
	}
	if opts.PidsLimit < 0 {
		return nil, fmt.Errorf("invalid --pids-limit %d, must be 0 or more", opts.PidsLimit)
	}
	if err := validateHomeMapping(opts, c.cfg); err != nil {
		return nil, err
	}
	if err := validateCPUThreads(opts.CPUThreads); err != nil {
		return nil, fmt.Errorf("cpu-threads validation failed: %w", err)
	}
	if err := validateUnshareHostFs(opts); err != nil {
		return nil, err
	}

	effectiveImage := opts.ContainerImage
	if opts.ContainerClone == "" && !opts.NoFetch && effectiveImage == "" {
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
	targetUserHome := userenv.LoadTargetUserEnvironment(ctx).Home

	imageResolution, err := c.makeContainerImage(ctx, &opts)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve container image: %w", err)
	}
	containerImage := imageResolution.Image

	// Prepare the clone early so validation failures cannot leave a commit
	// tag behind, but do not commit until every other check has passed.
	var cloneSourceID, cloneHomeMapping string
	ociImage := opts.OCIImage
	if opts.ContainerClone != "" {
		cloneImage, sourceID, err := c.prepareClone(ctx, opts.ContainerClone)
		if err != nil {
			return nil, fmt.Errorf("failed to clone container %s: %w", opts.ContainerClone, err)
		}
		source, err := c.readMarkers(ctx, opts.ContainerClone)
		if err != nil {
			return nil, fmt.Errorf("failed to clone container %s: %w", opts.ContainerClone, err)
		}
		ociImage = source.OCIImage
		cloneHomeMapping = source.HomeMapping
		cloneSourceID = sourceID
		containerImage = cloneImage
		// A clone deliberately overrides any inherited variant identity.
		imageResolution.Variant = registry.VariantGeneric
		imageResolution.Family = ""
		imageResolution.Ours = false
		imageResolution.Props = nil
	}

	homeMapping, err := c.homeMappingFor(ctx, opts, cloneHomeMapping)
	if err != nil {
		return nil, err
	}

	// A clone's image is produced locally by the deferred commit below, and a
	// restored image is loaded into a local scratch tag, so registry pulls and
	// staleness checks do not apply to either path.
	if opts.ContainerClone == "" && !opts.NoFetch {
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

	if opts.ContainerClone != "" {
		c.progress.Next("creating '%s' as a clone of '%s'", containerName, opts.ContainerClone)
	} else {
		c.progress.Next("creating '%s' using image '%s'", containerName, cmp.Or(opts.ContainerImage, c.cfg.DefaultContainerImage))
	}

	if opts.ContainerClone != "" {
		if err := c.containerManager.Commit(ctx, cloneSourceID, containerImage); err != nil {
			return nil, fmt.Errorf("failed to commit container '%s:%s': %w", cloneSourceID, containerImage, err)
		}
	}

	err = c.containerManager.Create(
		ctx,
		containermanager.CreateOptions{
			ContainerName:             containerName,
			ContainerImage:            containerImage,
			PrivateImage:              opts.PrivateImage,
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
		},
	)

	if err != nil {
		c.progress.Fail()
		if opts.ContainerClone != "" {
			// Nothing uses the clone's commit tag once create failed.
			if untagErr := c.containerManager.UntagImage(ctx, containerImage); untagErr != nil {
				ui.DefaultLogger.Warn("could not remove the clone's image tag", "image", containerImage, "error", untagErr)
			}
		}
		return nil, fmt.Errorf("failed to create container: %w", err)
	}

	if err := c.recordCreateOptions(ctx, containerName, opts, cmp.Or(ociImage, containerImage), homeMapping); err != nil {
		c.progress.Fail()
		c.discardUnrecorded(ctx, containerName, opts, containerImage)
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
	if opts.ContainerClone == "" && effective == "" {
		effective = c.cfg.DefaultContainerImage
	}

	if opts.ContainerClone != "" || opts.NoFetch || effective == "" {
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

// makeContainerHostname returns --hostname, else the configured default, both
// of which must be valid host names. Otherwise it uses the host's name, or
// with a private network namespace "<container>.<host>", shortened to the
// container part when that would be too long.
func (c *CreateCommand) makeContainerHostname(opts *CreateOptions) (string, error) {
	if hostname := cmp.Or(opts.ContainerHostname, c.cfg.DefaultHostname); hostname != "" {
		if !config.ValidHostname(hostname) {
			return "", fmt.Errorf(
				"invalid hostname %q: use dot-separated labels of letters, digits and '-', at most %d characters",
				hostname, config.MaxHostnameLength)
		}
		return hostname, nil
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("unable to get hostname: %w", err)
	}
	if !opts.UnshareNetNs {
		return hostname, nil
	}
	label := config.HostnameLabel(opts.ContainerName)
	if derived := label + "." + hostname; config.ValidHostname(derived) {
		return derived, nil
	}
	return label, nil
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

// prepareClone validates the clone source and returns its ID together with
// the tag that will hold the committed image. The commit is deliberately
// deferred by Execute until every other creation check has passed.
func (c *CreateCommand) prepareClone(ctx context.Context, containerName string) (string, string, error) {
	i, err := c.containerManager.InspectContainer(ctx, containerName)
	if err != nil {
		return "", "", fmt.Errorf("failed to inspect container status: %w", err)
	}

	if i.ContainerStatus == containermanager.RunningStatus {
		return "", "", errors.New("cannot clone running container, name: " + containerName)
	}

	commitTag := fmt.Sprintf("%s:%s", strings.ToLower(containerName), time.Now().UTC().Format("20060102T150405.000000000"))

	return commitTag, i.ContainerID, nil
}

// discardUnrecorded removes a container whose create options could not be
// recorded, since it can't be read back: the container, its home anchor and,
// for a clone, the commit tag it was created from.
func (c *CreateCommand) discardUnrecorded(ctx context.Context, name string, opts CreateOptions, image string) {
	if err := c.containerManager.Remove(ctx, name, containermanager.RmOptions{Force: true}); err != nil {
		ui.DefaultLogger.Warn("could not remove the container after a failed create", "container", name, "error", err)
	}
	anchor := containermanager.HomeAnchorPath(userenv.LoadTargetUserEnvironment(ctx).Home,
		containermanager.ContainerKey(c.containerManager.Name(), opts.Rootful, name))
	if err := containermanager.RemoveHomeAnchor(anchor); err != nil {
		ui.DefaultLogger.Warn("could not remove the home anchor after a failed create", "anchor", anchor, "error", err)
	}
	if opts.ContainerClone != "" {
		if err := c.containerManager.UntagImage(ctx, image); err != nil {
			ui.DefaultLogger.Warn("could not remove the clone's image tag", "image", image, "error", err)
		}
	}
}

// recordCreateOptions writes the marker files that keep the create options
// no label or engine value records.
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
	// Every container starts unlocked: a copied image may carry a lock.
	maps.Copy(files, containermanager.LockMarker(false))
	if err := c.containerManager.WriteMarkers(ctx, name, files); err != nil {
		return fmt.Errorf("write markers: %w", err)
	}
	return nil
}

// readMarkers reads and decodes a container's marker files.
func (c *CreateCommand) readMarkers(ctx context.Context, name string) (containermanager.Markers, error) {
	files, err := c.containerManager.ReadMarkers(ctx, name)
	if err != nil {
		return containermanager.Markers{}, fmt.Errorf("read markers: %w", err)
	}
	markers, err := containermanager.ParseMarkers(files)
	if err != nil {
		return containermanager.Markers{}, fmt.Errorf("read markers of %s: %w", name, err)
	}
	return markers, nil
}

var cpusetPattern = regexp.MustCompile(`^[0-9]+(-[0-9]+)?(,[0-9]+(-[0-9]+)?)*$`)

// validateCpuset checks --cpuset's list syntax ("0-3", "0,2", "0-1,4").
func validateCpuset(cpuset string) error {
	if cpuset != "" && !cpusetPattern.MatchString(cpuset) {
		return fmt.Errorf("invalid --cpuset %q, use CPU numbers and ranges (e.g. 0-3, 0,2)", cpuset)
	}
	return nil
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

// homeMappingFor returns the home mapping choice to record: the flag, else
// the clone source's, else the setting. It is empty where the engine maps
// the container user to you itself, which needs no choice.
func (c *CreateCommand) homeMappingFor(ctx context.Context, opts CreateOptions, cloneChoice string) (string, error) {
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
	return cmp.Or(opts.HomeMapping, cloneChoice, c.cfg.DefaultHomeMapping, containermanager.HomeMappingAuto), nil
}
