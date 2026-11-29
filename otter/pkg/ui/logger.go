package ui

import (
	"io"
	"os"

	"charm.land/log/v2"
)

// DefaultLogger writes to stderr.
//
//nolint:gochecknoglobals // singleton: process-wide logger instance
var DefaultLogger = log.New(os.Stderr)

// SilenceDefaultLogger redirects process-wide human logs for one JSON action.
// The returned function restores the normal stderr sink and must be deferred
// before the action returns so root-level error reporting stays visible.
func SilenceDefaultLogger() func() {
	DefaultLogger.SetOutput(io.Discard)
	return func() { DefaultLogger.SetOutput(os.Stderr) }
}
