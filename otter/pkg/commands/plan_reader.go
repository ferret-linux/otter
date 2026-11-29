package commands

import (
	"context"
	"fmt"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

// PlanReader is the deliberately narrow read-only surface available to plan
// mode. It contains no create, remove, write, copy, lock, hook, or config API.
type PlanReader interface {
	Name(rootful bool) string
	ListContainers(ctx context.Context, rootful bool) ([]containermanager.Container, error)
	ListImages(ctx context.Context, rootful bool) ([]containermanager.ImageSummary, error)
	Exists(ctx context.Context, rootful bool, name string) bool
	ImageExists(ctx context.Context, rootful bool, image string) bool
	InspectImage(ctx context.Context, rootful bool, image string) (containermanager.ImageInfo, bool)
	ContainerImageID(ctx context.Context, rootful bool, name string) (string, bool)
	InspectContainer(ctx context.Context, rootful bool, name string) (*containermanager.InspectResult, error)
	FileExistsInContainer(ctx context.Context, rootful bool, name string, path string) (bool, error)
}

// PlanReadManager adapts one rootless and one optional rootful provider to the
// narrow plan reader surface.
type PlanReadManager struct {
	rootless containermanager.ContainerManager
	rootful  containermanager.ContainerManager
}

// NewPlanReadManager binds the two managers a planner may read from. Rootful
// managers must already have a resolved escalator from rootcheck.Resolve.
func NewPlanReadManager(rootless, rootful containermanager.ContainerManager) *PlanReadManager {
	return &PlanReadManager{rootless: rootless, rootful: rootful}
}

func (r *PlanReadManager) manager(rootful bool) containermanager.ContainerManager {
	if rootful && r.rootful != nil {
		return r.rootful
	}
	return r.rootless
}

// Name returns the selected manager's engine name.
func (r *PlanReadManager) Name(rootful bool) string {
	cm := r.manager(rootful)
	if cm == nil {
		return ""
	}
	return cm.Name()
}

// ListContainers lists containers without mutating them.
func (r *PlanReadManager) ListContainers(ctx context.Context, rootful bool) ([]containermanager.Container, error) {
	containers, err := r.manager(rootful).ListContainers(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list containers: %w", err)
	}
	return containers, nil
}

// ListImages lists images without mutating the image store.
func (r *PlanReadManager) ListImages(ctx context.Context, rootful bool) ([]containermanager.ImageSummary, error) {
	images, err := r.manager(rootful).ListImages(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list images: %w", err)
	}
	return images, nil
}

// Exists reports whether a container exists.
func (r *PlanReadManager) Exists(ctx context.Context, rootful bool, name string) bool {
	return r.manager(rootful).Exists(ctx, name)
}

// ImageExists reports whether an image exists locally.
func (r *PlanReadManager) ImageExists(ctx context.Context, rootful bool, image string) bool {
	return r.manager(rootful).ImageExists(ctx, image)
}

// InspectImage returns local image metadata.
func (r *PlanReadManager) InspectImage(ctx context.Context, rootful bool, image string) (containermanager.ImageInfo, bool) {
	return r.manager(rootful).InspectImage(ctx, image)
}

// ContainerImageID returns the image ID used by a container.
func (r *PlanReadManager) ContainerImageID(ctx context.Context, rootful bool, name string) (string, bool) {
	return r.manager(rootful).ContainerImageID(ctx, name)
}

// InspectContainer returns container metadata.
func (r *PlanReadManager) InspectContainer(ctx context.Context, rootful bool, name string) (*containermanager.InspectResult, error) {
	inspect, err := r.manager(rootful).InspectContainer(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect container: %w", err)
	}
	return inspect, nil
}

// FileExistsInContainer probes a file with the read-only container primitive.
func (r *PlanReadManager) FileExistsInContainer(ctx context.Context, rootful bool, name string, path string) (bool, error) {
	exists, err := r.manager(rootful).FileExistsInContainer(ctx, name, path)
	if err != nil {
		return false, fmt.Errorf("failed to probe file in container: %w", err)
	}
	return exists, nil
}
