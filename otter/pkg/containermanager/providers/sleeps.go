package providers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

// errSetupStalled is the cancellation cause waitForSetup records when setup
// printed nothing new for the whole idle timeout.
var errSetupStalled = errors.New("container setup stalled")

// setupIdleTimeout returns how long setup may go without a new log line. The
// OTTER_SETUP_TIMEOUT override (a Go duration such as 15m) helps diagnose slow
// images; invalid values are ignored.
func setupIdleTimeout() time.Duration {
	if raw := os.Getenv("OTTER_SETUP_TIMEOUT"); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			return parsed
		}
	}
	return defaultSetupIdleTimeout
}

// setupWaitError turns cancellation into a readable setup failure. The stall
// message is only correct when the idle timeout fired; a cancellation by the
// caller keeps its own wording.
func setupWaitError(parent, setup context.Context, err error, idle time.Duration, engine string) error {
	if parentErr := parent.Err(); parentErr != nil {
		return fmt.Errorf("%s: wait interrupted: %w", engine, parentErr)
	}
	if errors.Is(context.Cause(setup), errSetupStalled) {
		return fmt.Errorf("container setup made no progress for %s", idle)
	}
	if err == nil {
		err = setup.Err()
	}
	return fmt.Errorf("%s: %w", engine, err)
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
