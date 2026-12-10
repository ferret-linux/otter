package providers

import "time"

const (
	dockerBinary  = "docker"
	nerdctlBinary = "nerdctl"
	podmanBinary  = "podman"
)

// Arguments of the engines' listing commands.
const (
	formatFlag = "--format"
	// jsonFormat is the format of a JSON array, or podman's events a line.
	jsonFormat = "json"
	// jsonLines is docker's and nerdctl's template for one JSON object a line.
	jsonLines = "{{json .}}"
)

// Sleep durations used while waiting for a container's setup to complete.
const (
	// logsRetryInterval is the first delay before retrying when fetching
	// container logs fails transiently during setup waiting.
	logsRetryInterval = 100 * time.Millisecond
	// setupPollInterval is the cadence at which container setup logs are
	// polled while waiting for the setup-done marker.
	setupPollInterval = 500 * time.Millisecond
	// setupRetryBackoffMax caps log-fetch backoff at the normal poll cadence.
	setupRetryBackoffMax = setupPollInterval
	// logCursorOverlap is subtracted from the next --since cursor so that a
	// log line emitted while a fetch is in flight is still picked up by the
	// following poll instead of falling into a permanent gap.
	logCursorOverlap = 2 * time.Second
	// defaultSetupIdleTimeout bounds how long the setup watcher waits for a
	// new log line, so a stalled in-container helper fails with a clear
	// message instead of waiting until an outer CLI timeout cancels it.
	defaultSetupIdleTimeout = 5 * time.Minute
)
