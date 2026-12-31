package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

// createHome is where a new container's home and hold directory live on the
// host.
type createHome struct {
	// anchor is the link mounted as the container's home.
	anchor string
	// holdDir is mounted read-only at containermanager.HoldMountPath.
	holdDir string
	// key is the container's hold key (and the anchor's name).
	key string
}

// prepareCreateHome readies a new container's home on the host: the custom
// home (marked as otter's), the anchor link pointing at it, or at the
// user's home for a shared home, and the hold directory.
func prepareCreateHome(
	ctx context.Context,
	opts containermanager.CreateOptions,
	manager string,
	root bool,
) (createHome, error) {
	userHome := opts.TargetUserHome
	if userHome == "" {
		userHome = userenv.LoadTargetUserEnvironment(ctx).Home
	}
	if err := containermanager.EnsureCustomHome(opts.ContainerUserCustomHome, opts.ContainerName, userHome); err != nil {
		return createHome{}, fmt.Errorf("prepare custom home: %w", err)
	}
	target := userHome
	if opts.ContainerUserCustomHome != "" {
		target = opts.ContainerUserCustomHome
	}
	key := containermanager.ContainerKey(manager, root, opts.ContainerName)
	home := createHome{
		anchor:  containermanager.HomeAnchorPath(userHome, key),
		holdDir: containermanager.HoldDir(userHome),
		key:     key,
	}
	if err := containermanager.EnsureHomeAnchor(home.anchor, target); err != nil {
		return createHome{}, fmt.Errorf("prepare home: %w", err)
	}
	//nolint:gosec // 0755: the directory is mounted read-only into containers
	if err := os.MkdirAll(home.holdDir, 0o755); err != nil {
		return createHome{}, fmt.Errorf("create hold directory: %w", err)
	}
	return home, nil
}

// discard removes the anchor of a container the engine failed to create, so
// none is left for a container that doesn't exist. A custom home is kept: it
// may hold the user's files.
func (h createHome) discard(createErr error) error {
	if err := containermanager.RemoveHomeAnchor(h.anchor); err != nil {
		return errors.Join(createErr, err)
	}
	return createErr
}

// applyMounts reads what a container's mounts record: the home anchor and
// the nopasswd flag.
func applyMounts(ctx context.Context, config *containermanager.InspectResult, mounts []inspectMount) {
	for _, mount := range mounts {
		if mount.Destination == containermanager.NopasswdMountPath {
			config.Nopasswd = true
		}
	}
	applyHomeAnchor(ctx, config, mounts)
}

// applyHomeAnchor finds the anchor among a container's mounts, the one
// mounted at its home, and records it and the custom home it points at. A
// shared home (the anchor points at the user's home) leaves
// ContainerCustomHomeSource empty, as does a missing anchor: start and enter
// report that one.
func applyHomeAnchor(ctx context.Context, config *containermanager.InspectResult, mounts []inspectMount) {
	for _, mount := range mounts {
		if mount.Destination != config.ContainerHome {
			continue
		}
		config.HomeAnchor = mount.Source
		target, err := containermanager.ResolveHomeAnchor(mount.Source)
		if err != nil {
			return
		}
		config.HomeTarget = target
		userHome := userenv.LoadTargetUserEnvironment(ctx).Home
		if realHome, err := filepath.EvalSymlinks(userHome); err == nil {
			userHome = realHome
		}
		if target != userHome {
			config.ContainerCustomHomeSource = target
		}
		return
	}
}
