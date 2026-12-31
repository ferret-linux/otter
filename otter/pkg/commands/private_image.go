package commands

import (
	"context"
	"errors"
	"fmt"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ui"
)

// privateImageInUse reports whether any container still runs on ref. An
// image that no longer exists is not in use.
func privateImageInUse(ctx context.Context, cm containermanager.ContainerManager, ref string) (bool, error) {
	imageID, ok := cm.ImageID(ctx, ref)
	if !ok {
		return false, nil
	}
	containers, err := cm.ListContainers(ctx)
	if err != nil {
		return false, fmt.Errorf("list containers: %w", err)
	}
	for _, container := range containers {
		id, ok := cm.ContainerImageID(ctx, container.Name)
		if !ok {
			// The container may have disappeared since the engine listed it.
			if _, err := cm.InspectContainer(ctx, container.Name); errors.Is(err, containermanager.ErrContainerNotFound) {
				continue
			}
			return false, fmt.Errorf("could not resolve the image of %s", container.Name)
		}
		if imageIDMatches(id, imageID) {
			return true, nil
		}
	}
	return false, nil
}

// removePrivateImage deletes a removed container's private image once no
// container uses it. It never fails the removal: a kept image is only a
// warning.
func removePrivateImage(ctx context.Context, cm containermanager.ContainerManager, ref string, quiet bool) {
	if ref == "" {
		return
	}
	warn := func(msg string, err error) {
		if !quiet {
			ui.DefaultLogger.Warn(msg, "image", ref, "error", err)
		}
	}
	used, err := privateImageInUse(ctx, cm, ref)
	if err != nil {
		warn("kept the private image: could not tell whether it is still used", err)
		return
	}
	if used {
		return
	}
	if err := cm.RemoveImage(ctx, ref, false); err != nil {
		warn("could not remove the private image", err)
	}
}
