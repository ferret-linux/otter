package containermanager

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func execRefusedInactiveContainer(output string) bool {
	message := strings.ToLower(strings.TrimSpace(output))
	return strings.HasPrefix(message, "error: can only create exec sessions on running containers:") ||
		(strings.HasPrefix(message, "error response from daemon: container ") &&
			(strings.HasSuffix(message, " is not running") ||
				strings.HasSuffix(message, " is paused, unpause the container before exec"))) ||
		strings.HasSuffix(message, `msg="cannot exec in a stopped state"`) ||
		strings.HasSuffix(message, `msg="cannot exec in a paused state"`) ||
		// nerdctl, for a container that was created but never started.
		(strings.Contains(message, `msg="no running task found: task `) && strings.HasSuffix(message, ` not found"`))
}

func probeInactiveContainerFile(ctx context.Context, program string, prefix []string, containerName, path string) (bool, error) {
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	args := slices.Concat(prefix, []string{"cp", "--", containerName + ":" + path, "-"})
	cmd := exec.CommandContext(probeCtx, program, args...)
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, fmt.Errorf("open inactive container file probe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return false, fmt.Errorf("start inactive container file probe: %w", err)
	}

	const headerLimit = 1 << 20
	header, readErr := tar.NewReader(io.LimitReader(stdout, headerLimit)).Next()
	if !errors.Is(readErr, io.EOF) {
		// The header is enough to establish presence. Stop the copy without
		// transferring file contents or extracting anything to the host.
		cancel()
	}
	waitErr := cmd.Wait()
	if readErr == nil {
		if header.Name != filepath.Base(path) || header.Typeflag != tar.TypeReg {
			return false, errors.New("inactive container file probe did not return the requested regular file")
		}
		return true, nil
	}
	if errors.Is(readErr, io.EOF) && waitErr != nil && ctx.Err() == nil &&
		copyReportsMissingFile(stderr.String(), containerName, path) {
		return false, nil
	}
	if waitErr != nil && errors.Is(readErr, io.EOF) {
		return false, fmt.Errorf("inactive container file probe failed: %w; stderr: %q", waitErr, sanitizeProbeText(stderr.String()))
	}
	return false, fmt.Errorf("read inactive container file header: %w", readErr)
}

// MarkerDirMissing reports whether a failed copy of the markers folder
// failed only because the box has none, from the engine's output.
func MarkerDirMissing(output, containerName string) bool {
	return copyReportsMissingFile(strings.TrimPrefix(strings.TrimSpace(output), "command execution failed: "),
		containerName, MarkerDir)
}

func copyReportsMissingFile(output, containerName, path string) bool {
	message := strings.TrimSpace(output)
	switch message {
	case fmt.Sprintf("Error: %q could not be found on container %s: no such file or directory", path, containerName),
		"Error response from daemon: Could not find the file " + path + " in container " + containerName:
		return true
	default:
		return strings.HasSuffix(message, `msg="unable to copy: source does not exist"`)
	}
}
