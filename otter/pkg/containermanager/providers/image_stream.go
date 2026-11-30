package providers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/ferret-linux/otter/pkg/containermanager"
)

// runImageStream runs an engine command with caller-owned stdin/stdout. It
// mirrors the root-escalation argv prefix used by each provider's run helper,
// but deliberately avoids buffered stdout so image tar streams stay streaming.
func runImageStream(
	ctx context.Context,
	binary string,
	sudoCommand string,
	root bool,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
) error {
	command := binary
	if root {
		args = append([]string{binary}, args...)
		command = sudoCommand
	}

	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		captured := strings.TrimSpace(stderr.String())
		if captured != "" {
			return fmt.Errorf("command execution failed: %s", captured)
		}
		return fmt.Errorf("command execution failed: %w", err)
	}
	return nil
}

// loadedImageID identifies the single image introduced by a load. Archive
// metadata is never used as a tag: the newly observed ID is tagged with a
// caller-generated scratch name instead.
func loadedImageID(before, after []containermanager.ImageSummary) (string, error) {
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
