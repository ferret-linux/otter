package containermanager

import (
	"slices"
	"testing"
)

func TestBuildCommandArgsUnshareGroupsPTY(t *testing.T) {
	command := []string{"echo", "hi"}

	withTTY := BuildCommandArgs(command, "alice", true, true)
	if !slices.Contains(withTTY, "--pty") {
		t.Fatalf("su must get --pty when the exec has a terminal: %q", withTTY)
	}

	// Piped or redirected enter (and --background) has no terminal: su --pty
	// would turn the output's line endings into CRLF.
	withoutTTY := BuildCommandArgs(command, "alice", false, true)
	if slices.Contains(withoutTTY, "--pty") {
		t.Fatalf("su must not get --pty without a terminal: %q", withoutTTY)
	}
	if got := withoutTTY[len(withoutTTY)-3:]; !slices.Equal(got, []string{"alice", "echo", "hi"}) {
		t.Fatalf("su must run the command as the user: %q", withoutTTY)
	}
}

func TestBuildCommandArgsSharedGroups(t *testing.T) {
	command := []string{"echo", "hi"}
	for _, tty := range []bool{true, false} {
		if got := BuildCommandArgs(command, "alice", tty, false); !slices.Equal(got, command) {
			t.Fatalf("tty=%v: command must pass through unchanged, got %q", tty, got)
		}
	}
}
