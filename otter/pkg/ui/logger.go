package ui

import (
	"io"
	"os"

	"charm.land/log/v2"
	"github.com/charmbracelet/colorprofile"
)

// DefaultLogger writes to stderr.
//
//nolint:gochecknoglobals // singleton: process-wide logger instance
var DefaultLogger = newDefaultLogger()

// newDefaultLogger honors NO_COLOR and TERM=dumb from the start, so messages
// logged before the CLI's own color setup runs (for example a config load
// failure) carry no escape sequences either. The detected profile for those
// variables is Ascii, which still emits bold; NoTTY emits none.
func newDefaultLogger() *log.Logger {
	logger := log.New(os.Stderr)
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		logger.SetColorProfile(colorprofile.NoTTY)
	}
	return logger
}

// SilenceDefaultLogger redirects process-wide human logs for one JSON action.
// The returned function restores the normal stderr sink and must be deferred
// before the action returns so root-level error reporting stays visible.
func SilenceDefaultLogger() func() {
	DefaultLogger.SetOutput(io.Discard)
	return func() { DefaultLogger.SetOutput(os.Stderr) }
}
