package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/reynard-linux/otter/internal/userenv"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/oplock"
)

// ReadMarkers reads a container's marker files. Rootless nerdctl can only
// copy from a running container, so a stopped one is quick-started.
func (n *Nerdctl) ReadMarkers(ctx context.Context, containerName string) (map[string][]byte, error) {
	var files map[string][]byte
	err := n.withQuickStart(ctx, containerName, func() error {
		var err error
		files, err = n.engine.ReadMarkers(ctx, containerName)
		return err
	})
	return files, err
}

// WriteMarkers writes a container's marker files, quick-starting a stopped
// container on rootless nerdctl.
func (n *Nerdctl) WriteMarkers(ctx context.Context, containerName string, files map[string][]byte) error {
	return n.withQuickStart(ctx, containerName, func() error {
		return n.engine.WriteMarkers(ctx, containerName, files)
	})
}

// CopyFromContainer copies a file out of a container, quick-starting a
// stopped one on rootless nerdctl.
func (n *Nerdctl) CopyFromContainer(ctx context.Context, containerName, srcPath, destPath string) error {
	return n.withQuickStart(ctx, containerName, func() error {
		return n.engine.CopyFromContainer(ctx, containerName, srcPath, destPath)
	})
}

// WriteToContainer copies a file into a container, quick-starting a stopped
// one on rootless nerdctl.
func (n *Nerdctl) WriteToContainer(ctx context.Context, containerName, srcPath, destPath string) error {
	return n.withQuickStart(ctx, containerName, func() error {
		return n.engine.WriteToContainer(ctx, containerName, srcPath, destPath)
	})
}

// FileExistsInContainer reports whether a file exists in a container,
// quick-starting a stopped one on rootless nerdctl, where a stopped
// container can be neither exec'd into nor copied from.
func (n *Nerdctl) FileExistsInContainer(ctx context.Context, containerName, path string) (bool, error) {
	var exists bool
	err := n.withQuickStart(ctx, containerName, func() error {
		var err error
		exists, err = n.engine.FileExistsInContainer(ctx, containerName, path)
		return err
	})
	return exists, err
}

// withQuickStart runs copy directly, unless the engine is rootless nerdctl
// and the container is stopped (or never started). Then it holds the
// container's operation lock, writes a hold file carrying the container's
// exit code, starts it (otter-init sees the hold file and only waits), runs
// copy, and stops it again: otter-init exits with the same code, so a broken
// container stays broken.
func (n *Nerdctl) withQuickStart(ctx context.Context, containerName string, copyFiles func() error) error {
	if n.root {
		return copyFiles()
	}
	inspect, err := n.InspectContainer(ctx, containerName)
	if err != nil {
		return err
	}
	state, _ := containermanager.ParseEngineStatus(inspect.ContainerStatus)
	if state != containermanager.StateStopped && state != containermanager.StateCreated {
		return copyFiles()
	}

	if err := containermanager.CheckHomeAnchor(inspect); err != nil {
		return fmt.Errorf("cannot start %s for copying: %w", containerName, err)
	}

	_, release, err := oplock.Hold(ctx, inspect.Key(n.Name()), containermanager.StateCopying)
	if err != nil {
		return fmt.Errorf("lock %s for copying: %w", containerName, err)
	}
	defer release()

	holdDir := containermanager.HoldDir(userenv.LoadTargetUserEnvironment(ctx).Home)
	//nolint:gosec // 0755: the directory is mounted read-only into containers
	if err := os.MkdirAll(holdDir, 0o755); err != nil {
		return fmt.Errorf("create hold directory: %w", err)
	}
	holdFile := filepath.Join(holdDir, containermanager.ContainerKey(n.Name(), n.root, containerName))
	//nolint:gosec // 0644: otter-init reads it inside the container
	if err := os.WriteFile(holdFile, []byte(strconv.Itoa(inspect.ContainerExitCode)+"\n"), 0o644); err != nil {
		return fmt.Errorf("write hold file: %w", err)
	}
	defer func() { _ = os.Remove(holdFile) }()

	if _, err := n.run(ctx, []string{"start", containerName}, runOptions{}); err != nil {
		return fmt.Errorf("start %s for copying: %w", containerName, err)
	}
	copyErr := copyFiles()
	// The hold boot must end even when the caller cancelled the copy.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), containermanager.InitShutdownTimeout)
	defer cancel()
	_, stopErr := n.run(stopCtx, []string{"stop", containerName}, runOptions{})
	if stopErr != nil {
		return errors.Join(copyErr, fmt.Errorf("stop %s after copying: %w", containerName, stopErr))
	}
	return copyErr
}
