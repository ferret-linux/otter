package registry

import (
	"context"
	"strconv"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// StalenessState describes how a locally pulled image compares to the
// latest known upstream build for the same registry entry.
type StalenessState int

// Staleness holds the result of comparing a local image against the latest
// known remote build for its registry entry.
type Staleness struct {
	State       StalenessState
	LocalBuild  int
	RemoteBuild int
	Diff        int // RemoteBuild - LocalBuild
}

// IndexByOfficialImage maps an official image ref to the first matching
// registry entry. This mirrors CheckStaleness's first-match scan so callers
// iterating many images do not rescan the whole registry each time.
func IndexByOfficialImage(props *ImagesProperties) map[string]*ImageEntry {
	index := make(map[string]*ImageEntry, len(props.Images))
	for i := range props.Images {
		ref := props.Images[i].OfficialImage
		if _, exists := index[ref]; !exists {
			index[ref] = &props.Images[i]
		}
	}
	return index
}

// CheckStaleness compares imageRef's locally installed otter.image_build
// label against the remote build_number recorded in props for the matching
// official_image entry.
func CheckStaleness(
	ctx context.Context,
	cm containermanager.ContainerManager,
	props *ImagesProperties,
	imageRef string,
) Staleness {
	var entry *ImageEntry
	for i := range props.Images {
		if props.Images[i].OfficialImage == imageRef {
			entry = &props.Images[i]
			break
		}
	}
	if entry == nil {
		return Staleness{State: StalenessNotOtterImage}
	}

	localValue, ok := cm.ImageLabel(ctx, imageRef, ImageBuildKey)
	return stalenessForEntry(entry, localValue, ok)
}

// StalenessFromInfo computes staleness from labels already returned by
// ContainerManager.InspectImage, without another engine call. A nil entry
// means the ref does not belong to any registry image.
func StalenessFromInfo(entry *ImageEntry, info containermanager.ImageInfo) Staleness {
	value, ok := info.Labels[ImageBuildKey]
	return stalenessForEntry(entry, value, ok)
}

func stalenessForEntry(entry *ImageEntry, localValue string, ok bool) Staleness {
	if entry == nil {
		return Staleness{State: StalenessNotOtterImage}
	}
	if !ok {
		return Staleness{State: StalenessUnknown, RemoteBuild: entry.BuildNumber}
	}

	localBuild, err := strconv.Atoi(localValue)
	if err != nil {
		return Staleness{State: StalenessUnknown, RemoteBuild: entry.BuildNumber}
	}

	diff := entry.BuildNumber - localBuild
	state := StalenessCurrent
	switch {
	case diff > 0:
		state = StalenessBehind
	case diff < 0:
		state = StalenessAhead
	}

	return Staleness{
		State:       state,
		LocalBuild:  localBuild,
		RemoteBuild: entry.BuildNumber,
		Diff:        diff,
	}
}
