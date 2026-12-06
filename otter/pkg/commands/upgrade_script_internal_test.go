package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runUpgradeScript runs upgradeScript with stub id/doas/sudo on PATH. Each
// privilege stub logs its arguments and exits with exitCode.
func runUpgradeScript(t *testing.T, tools []string, exitCode string) (string, error) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls")
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("id", "echo 1000")
	for _, tool := range tools {
		write(tool, `echo "`+tool+` $*" >> "`+logFile+`"; exit `+exitCode)
	}
	cmd := exec.Command("/bin/sh", "-c", upgradeScript)
	cmd.Env = []string{"PATH=" + bin}
	err := cmd.Run()
	calls, _ := os.ReadFile(logFile)
	return strings.TrimSpace(string(calls)), err
}

func TestUpgradeScriptUsesOneEscalationTool(t *testing.T) {
	const initUpgrade = "/usr/lib/otter/scripts/otter-init --upgrade"
	cases := []struct {
		name     string
		tools    []string
		exitCode string
		want     string
		wantErr  bool
	}{
		{"sudo only", []string{"sudo"}, "0", "sudo -S " + initUpgrade, false},
		{"doas preferred", []string{"doas", "sudo"}, "0", "doas " + initUpgrade, false},
		// A failed upgrade must fail, not run a second time under sudo.
		{"doas failure is final", []string{"doas", "sudo"}, "3", "doas " + initUpgrade, true},
		{"sudo failure is final", []string{"sudo"}, "3", "sudo -S " + initUpgrade, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			calls, err := runUpgradeScript(t, tc.tools, tc.exitCode)
			if calls != tc.want {
				t.Fatalf("calls = %q, want %q", calls, tc.want)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
