package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// runImageStream runs an engine command with caller-owned stdin/stdout. It
// mirrors the root-escalation argv prefix used by each provider's run helper,
// but deliberately avoids buffered stdout so image tar streams stay streaming.
func runImageStream(
	ctx context.Context,
	binary string,
	sudoCommand string,
	escalate bool,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
) error {
	command := binary
	if escalate {
		args = append([]string{binary}, args...)
		command = sudoCommand
	}

	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(streamCtx, command, args...)
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open engine image stream: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start engine image stream: %w", err)
	}

	// Own the write so a full destination can interrupt an exporter that
	// would otherwise remain blocked after failing to write its stdout.
	_, copyErr := io.Copy(stdout, output)
	if copyErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if copyErr != nil {
		return fmt.Errorf("write engine image stream: %w", copyErr)
	}
	if waitErr != nil {
		captured := strings.TrimSpace(stderr.String())
		if captured != "" {
			return fmt.Errorf("command execution failed: %s", captured)
		}
		return fmt.Errorf("command execution failed: %w", waitErr)
	}
	return nil
}

// loadedImageID resolves the engine's load report to an installed image ID.
// Older engines that provide no usable report rely on the image list delta.
func loadedImageID(output string, before, after []containermanager.ImageSummary) (string, error) {
	reported := make(map[string]bool)
	for line := range strings.SplitSeq(output, "\n") {
		for _, prefix := range []string{"Loaded image: ", "Loaded image(s): ", "Loaded image ID: "} {
			if ref, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
				reported[ref] = true
				break
			}
		}
	}
	if len(reported) == 0 {
		return newImageID(before, after)
	}

	var id string
	for _, image := range after {
		if !imageInLoadReport(image, reported) {
			continue
		}
		if id != "" && id != image.ID {
			return "", errors.New("load reported more than one image")
		}
		id = image.ID
	}
	if id == "" {
		return "", errors.New("could not resolve the image reported by load")
	}
	return id, nil
}

func imageInLoadReport(image containermanager.ImageSummary, reported map[string]bool) bool {
	digest := strings.TrimPrefix(image.ID, "sha256:")
	return reported[image.ID] || reported["sha256:"+digest] || reported[digest] ||
		slices.ContainsFunc(image.RepoTags, func(tag string) bool {
			return reported[tag] ||
				(!strings.Contains(tag, "/") && reported["docker.io/library/"+tag])
		})
}

func newImageID(before, after []containermanager.ImageSummary) (string, error) {
	seen := make(map[string]bool, len(before))
	for _, image := range before {
		if image.ID != "" {
			seen[image.ID] = true
		}
	}
	var fresh []string
	for _, image := range after {
		if image.ID == "" || seen[image.ID] {
			continue
		}
		seen[image.ID] = true
		fresh = append(fresh, image.ID)
	}
	switch len(fresh) {
	case 0:
		return "", errors.New("load did not introduce a new image")
	case 1:
		return fresh[0], nil
	default:
		return "", fmt.Errorf("load introduced %d images; expected exactly one", len(fresh))
	}
}

// dropLoadedNames untags the references that load attached to image id and
// that did not exist before it. Restore owns only its scratch tag; names
// carried by the archive, such as backup's temporary tag, would otherwise
// outlive the restore. On failure it also untags targetTag, because the
// caller treats a failed load as never having created it.
func dropLoadedNames(
	ctx context.Context,
	id, targetTag string,
	before, after []containermanager.ImageSummary,
	untag func(context.Context, string) error,
) error {
	existing := make(map[string]bool)
	for _, image := range before {
		for _, tag := range image.RepoTags {
			existing[tag] = true
		}
	}
	for _, image := range after {
		if image.ID != id {
			continue
		}
		for _, tag := range image.RepoTags {
			if existing[tag] || tag == targetTag || strings.Contains(tag, "<none>") {
				continue
			}
			if err := untag(ctx, tag); err != nil {
				err = fmt.Errorf("untag archived image name %s: %w", tag, err)
				if releaseErr := untag(ctx, targetTag); releaseErr != nil {
					err = errors.Join(err, fmt.Errorf("release %s: %w", targetTag, releaseErr))
				}
				return err
			}
			existing[tag] = true
		}
	}
	return nil
}
