package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// dockerSetupTimeout returns the bounded setup deadline. The environment
// override is useful for diagnosing slow images; invalid values are ignored.
func dockerSetupTimeout() time.Duration {
	if raw := os.Getenv("OTTER_DOCKER_SETUP_TIMEOUT"); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			return parsed
		}
	}
	return defaultDockerSetupTimeout
}

// setupWaitError turns cancellation into a readable setup failure. The
// dedicated setup-timeout message is only correct when the independent setup
// deadline expired; an outer caller cancellation must keep its own wording.
func setupWaitError(parent context.Context, setup context.Context, err error, timeout time.Duration) error {
	if errors.Is(setup.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		if parentErr := parent.Err(); parentErr != nil {
			return fmt.Errorf("docker: wait interrupted: %w", parentErr)
		}
		return fmt.Errorf("container setup did not finish within %s", timeout)
	}
	if err == nil {
		err = setup.Err()
	}
	return fmt.Errorf("docker: %w", err)
}

// sleepContext waits for d, or returns ctx.Err() if the context is cancelled
// first, so setup watchers stay responsive to cancellation.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("wait interrupted: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}
