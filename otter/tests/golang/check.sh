#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: bash tests/golang/check.sh
# Static Go checks that need no container manager, root access or network.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

pass() { printf 'ok   %s\n' "$1"; }
fail() { printf 'FAIL %s\n' "$1" >&2; }
skip() { printf 'SKIP %s\n' "$1"; }

run() {
    local name="$1"
    shift
    printf '  $ %s\n' "$*"
    if "$@"; then
        pass "$name"
    else
        fail "$name"
        return 1
    fi
}

printf '==> Go checks (%s)\n' "$ROOT_DIR"

run 'go build' go build ./...
run 'go vet' go vet ./...
run 'go mod verify' go mod verify

if command -v golangci-lint >/dev/null 2>&1; then
    run 'golangci-lint' golangci-lint run
else
    skip 'golangci-lint is not installed; install it with: go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest'
fi

if command -v staticcheck >/dev/null 2>&1; then
    run 'staticcheck' staticcheck ./...
else
    skip 'standalone staticcheck is not installed; the golangci-lint config enables its analyzers'
fi

# Behavioral probe for custom homes. Keep the Go file out of the repository:
# the go overlay injects it into the package only for this test process.
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
# Probes write otter's host files (operation locks, anchors) under $HOME;
# point it at scratch, keeping Go's caches where they are.
GOENV="$(go env GOENV)" GOCACHE="$(go env GOCACHE)" GOMODCACHE="$(go env GOMODCACHE)" GOPATH="$(go env GOPATH)"
export GOENV GOCACHE GOMODCACHE GOPATH
export HOME="$tmp/home"
mkdir -p "$HOME"
cat > "$tmp/zz_custom_home_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureCustomHomeProbe(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside", "boxhome")
	nested := filepath.Join(home, "containers", "nested", "boxhome")
	for _, path := range []string{outside, nested} {
		if err := EnsureCustomHome(path, "box", home); err != nil {
			t.Fatalf("EnsureCustomHome(%s): %v", path, err)
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			t.Fatalf("custom home %s was not created: %v", path, err)
		}
	}
	if CustomHomeRemovalAllowed(outside, "box", home) {
		t.Fatal("outside-home path must not be removable")
	}
	if !CustomHomeRemovalAllowed(nested, "box", home) {
		t.Fatal("in-home path must be removable")
	}
}
EOF
python3 - "$ROOT_DIR/pkg/containermanager/zz_probe_test.go" "$tmp/zz_custom_home_probe_test.go" > "$tmp/overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'custom home creation probe' go test -overlay="$tmp/overlay.json" ./pkg/containermanager -run TestEnsureCustomHomeProbe -count=1

cat > "$tmp/zz_marker_symlink_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCustomHomeMarkerRefusesSymlink(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	custom := filepath.Join(home, "box")
	sentinel := filepath.Join(base, "sentinel")
	if err := os.MkdirAll(custom, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sentinel, filepath.Join(custom, customHomeMarkerName)); err != nil {
		t.Fatal(err)
	}
	_ = EnsureCustomHome(custom, "box", home)
	data, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original\n" {
		t.Fatalf("marker write followed symlink: %q", data)
	}
}
EOF
python3 - "$ROOT_DIR/pkg/containermanager/zz_marker_symlink_probe_test.go" "$tmp/zz_marker_symlink_probe_test.go" > "$tmp/marker-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'custom home marker symlink probe' go test -overlay="$tmp/marker-overlay.json" ./pkg/containermanager -run TestCustomHomeMarkerRefusesSymlink -count=1

cat > "$tmp/zz_home_root_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHomeRootIsNotOtterManaged(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCustomHome(home, "box", home); err != nil {
		t.Fatalf("EnsureCustomHome(home): %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".otter-custom-home")); err == nil {
		t.Error("home root was marked as an otter-managed custom home")
	}
	if CustomHomeRemovalAllowed(home, "box", home) {
		t.Error("home root is eligible for --rm-home")
	}
}
EOF

cat > "$tmp/zz_provider_marker_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestProviderMarkerUsesTargetHome(t *testing.T) {
	base := t.TempDir()
	createHome := filepath.Join(base, "create-home")
	targetHome := filepath.Join(base, "target-home")
	for _, dir := range []string{createHome, targetHome, filepath.Join(base, "bin")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	custom := filepath.Join(targetHome, "box")
	t.Setenv("HOME", createHome)
	t.Setenv("USER", "tester")

	stub := filepath.Join(base, "bin", "docker")
	if err := os.WriteFile(stub, []byte("#!/usr/bin/env bash\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := containermanager.CreateOptions{
		ContainerName:           "box",
		ContainerImage:          "example/image",
		ContainerUserCustomHome: custom,
		ContainerShell:          "/bin/bash",
		ScriptsDir:              filepath.Join(base, "scripts"),
	}
	// Compile against both the old and new option structs: the field did not
	// exist before the fix, so the pre-fix provider ignores the target home.
	if field := reflect.ValueOf(&opts).Elem().FieldByName("TargetUserHome"); field.IsValid() && field.CanSet() {
		field.SetString(targetHome)
	}

	manager := &Docker{engine: engine{binary: stub}}
	if err := manager.Create(context.Background(), opts); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !containermanager.CustomHomeRemovalAllowed(custom, "box", targetHome) {
		t.Error("custom home was not marked for the target user's home")
	}
}

// readyStub fakes a podman whose container finished otter-init before the
// first readiness poll: the marker exists with the given mtime offset, and
// "test -nt /proc/1" fails as it does when procfs instantiates the /proc/1
// inode after the marker was written.
func readyStub(t *testing.T, mtimeOffset string) *Podman {
	t.Helper()
	base := t.TempDir()
	state := filepath.Join(base, "state")
	if err := os.WriteFile(state, []byte("exited"), 0o600); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(base, "podman")
	script := `#!/usr/bin/env bash
state="` + state + `"
case "$1" in
container)
    if [[ "$4" == json ]]; then
        printf '[{"Id":"id","State":{"Status":"%s"}}]\n' "$(cat "$state")"
    else
        cat "$state"
    fi ;;
start) echo running > "$state" ;;
logs) ;;
exec)
    case "$3 $4" in
    "test -d") exit 0 ;;
    "test /usr/lib/otter/container.ready") exit 1 ;;
    "sh -c")
        # The marker's mtime, read through a GNU-or-BSD stat fallback.
        [[ "$5" == *'stat -c %y'*'stat -f %m'* ]] || exit 1
        if [ ` + mtimeOffset + ` -eq 0 ]; then
            date '+%Y-%m-%d %H:%M:%S.%N %z'
        else
            date -d "@$(( $(date +%s) + ` + mtimeOffset + ` ))" '+%Y-%m-%d %H:%M:%S.%N %z'
        fi ;;
    *) exit 1 ;;
    esac ;;
*) exit 1 ;;
esac
`
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Podman{engine: engine{binary: stub}}
}

func TestPodmanStartSeesReadyMarkerWrittenBeforeFirstPoll(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := readyStub(t, "0").Start(ctx, "box"); err != nil {
		t.Fatalf("Start did not accept a marker written during this boot: %v", err)
	}
}

// setupLogStub fakes a podman whose container never writes container.ready
// and whose image lacks the otter marker directory, so the setup watcher can
// only finish on a "container_setup_done" log line. Each logs call prints the
// next of lines, one per call, then nothing.
func setupLogStub(t *testing.T, lines []string) *Podman {
	t.Helper()
	base := t.TempDir()
	state := filepath.Join(base, "state")
	counter := filepath.Join(base, "counter")
	if err := os.WriteFile(state, []byte("exited"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(counter, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env bash
state="` + state + `"
counter="` + counter + `"
lines=(` + strings.Join(lines, " ") + `)
case "$1" in
container)
    if [[ "$4" == json ]]; then
        printf '[{"Id":"id","State":{"Status":"%s"}}]\n' "$(cat "$state")"
    else
        cat "$state"
    fi ;;
start) echo running > "$state" ;;
logs)
    n="$(cat "$counter")"
    echo $((n + 1)) > "$counter"
    if (( n < ${#lines[@]} )); then printf '%s\n' "${lines[$n]}"; fi ;;
*) exit 1 ;;
esac
`
	stub := filepath.Join(base, "podman")
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Podman{engine: engine{binary: stub}}
}

func TestPodmanStartGivesUpWhenSetupStalls(t *testing.T) {
	t.Setenv("OTTER_SETUP_TIMEOUT", "1s")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err := setupLogStub(t, []string{"'+ step one'"}).Start(ctx, "box")
	if err == nil || !strings.Contains(err.Error(), "container setup made no progress for 1s") {
		t.Fatalf("Start on a stalled setup returned %v, want the idle-timeout error", err)
	}
}

func TestPodmanStartWaitsForSetupThatKeepsLogging(t *testing.T) {
	t.Setenv("OTTER_SETUP_TIMEOUT", "1500ms")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Seven half-second polls of new output: longer than the idle timeout in
	// total, but never idle for that long.
	lines := []string{"'+ a'", "'+ b'", "'+ c'", "'+ d'", "'+ e'", "'+ f'", "'+ g'", "container_setup_done"}
	if err := setupLogStub(t, lines).Start(ctx, "box"); err != nil {
		t.Fatalf("Start stopped a setup that was still logging: %v", err)
	}
}

func TestEnterDetachKeysPerEngine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		manager interface{ execDetachKeys() bool }
		want    bool
	}{
		{&Podman{}, true},
		{&Docker{}, true},
		{&Nerdctl{}, false},
	} {
		args, err := enterCommand(context.Background(),
			&containermanager.InspectResult{ContainerHome: "/home/u", UnshareGroups: true},
			containermanager.EnterOptions{ContainerName: "box", NoWorkDir: true}, tc.manager.execDetachKeys(), false)
		if err != nil {
			t.Fatal(err)
		}
		joined := strings.Join(args, " ")
		if got := strings.Contains(joined, "--detach-keys="); got != tc.want {
			t.Errorf("%T: --detach-keys= present = %v, want %v (%s)", tc.manager, got, tc.want, joined)
		}
		if !strings.HasPrefix(joined, "exec --interactive") || args[len(args)-1] != "box" {
			t.Errorf("%T: unexpected exec arguments %q", tc.manager, joined)
		}
	}
}

func TestPodmanStartIgnoresReadyMarkerFromEarlierBoot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := readyStub(t, "-60").Start(ctx, "box"); err == nil {
		t.Fatal("Start accepted a container.ready marker left by an earlier boot")
	}
}
EOF

python3 - \
    "$ROOT_DIR/pkg/containermanager/zz_home_root_probe_test.go" "$tmp/zz_home_root_probe_test.go" \
    "$ROOT_DIR/pkg/containermanager/providers/zz_provider_marker_probe_test.go" "$tmp/zz_provider_marker_probe_test.go" \
    > "$tmp/go-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2], sys.argv[3]: sys.argv[4]}}))
EOF
run 'home root custom-home probe' go test -overlay="$tmp/go-overlay.json" ./pkg/containermanager -run TestHomeRootIsNotOtterManaged -count=1
run 'provider target-home marker probe' go test -overlay="$tmp/go-overlay.json" ./pkg/containermanager/providers -run 'TestProviderMarkerUsesTargetHome|TestPodmanStart|TestEnterDetachKeysPerEngine' -count=1

cat > "$tmp/zz_dangling_probe_test.go" <<'EOF'
package registry

import (
	"context"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

type danglingProbeManager struct {
	containermanager.ContainerManager
	images  []containermanager.ImageSummary
	info    containermanager.ImageInfo
	removed []string
}

func (m *danglingProbeManager) ListImages(context.Context) ([]containermanager.ImageSummary, error) {
	return m.images, nil
}

func (m *danglingProbeManager) InspectImage(context.Context, string) (containermanager.ImageInfo, bool) {
	return m.info, true
}

func (m *danglingProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	return nil, nil
}

func (m *danglingProbeManager) RemoveImage(_ context.Context, id string, _ bool) error {
	m.removed = append(m.removed, id)
	return nil
}

func TestCleanupRemovesUntaggedOtterImage(t *testing.T) {
	const oldID = "sha256:aaaaaaaaaaaaaaaa"
	manager := &danglingProbeManager{
		images: []containermanager.ImageSummary{{
			ID:       oldID,
			RepoTags: []string{"<none>"},
		}},
		info: containermanager.ImageInfo{
			ID:     oldID,
			Labels: map[string]string{ImageBuildKey: "true"},
		},
	}
	cleanupDanglingImage(context.Background(), manager, oldID, "ghcr.io/reynard-linux/alpine-otr:latest")
	if len(manager.removed) != 1 || manager.removed[0] != oldID {
		t.Fatalf("untagged otter image was not removed: %v", manager.removed)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/registry/zz_dangling_probe_test.go" "$tmp/zz_dangling_probe_test.go" > "$tmp/dangling-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'dangling image cleanup probe' go test -overlay="$tmp/dangling-overlay.json" ./pkg/registry -run TestCleanupRemovesUntaggedOtterImage -count=1

cat > "$tmp/zz_hostname_probe_test.go" <<'EOF'
package config

import (
	"strings"
	"testing"
)

func TestHostnameRules(t *testing.T) {
	for name, want := range map[string]bool{
		"box":                     true,
		"my-box.example":          true,
		strings.Repeat("a", 63):   true,
		"":                        false,
		"bad_host":                false,
		"-box":                    false,
		"box-":                    false,
		"a..b":                    false,
		strings.Repeat("a", 64):   false,
		strings.Repeat("a.", 32)+"b": false,
	} {
		if got := ValidHostname(name); got != want {
			t.Errorf("ValidHostname(%q) = %v, want %v", name, got, want)
		}
	}
	for name, want := range map[string]string{
		"My_Box.dev": "my-box-dev",
		"__":         "otter",
		strings.Repeat("x", 70): strings.Repeat("x", 63),
	} {
		if got := HostnameLabel(name); got != want || !ValidHostname(got) {
			t.Errorf("HostnameLabel(%q) = %q, want valid %q", name, got, want)
		}
	}
}
EOF
python3 - "$ROOT_DIR/pkg/config/zz_hostname_probe_test.go" "$tmp/zz_hostname_probe_test.go" > "$tmp/hostname-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'hostname rules probe' go test -overlay="$tmp/hostname-overlay.json" ./pkg/config -run TestHostnameRules -count=1

cat > "$tmp/zz_unknown_json_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/registry"
)

func TestUnknownShortNameKeepsJSONStdoutClean(t *testing.T) {
	dir := t.TempDir()
	stdoutPath := filepath.Join(dir, "stdout")
	stderrPath := filepath.Join(dir, "stderr")
	stdout, err := os.Create(stdoutPath)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.Create(stderrPath)
	if err != nil {
		t.Fatal(err)
	}
	oldStdout, oldStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdout, stderr
	defer func() {
		os.Stdout, os.Stderr = oldStdout, oldStderr
	}()

	err = reportUnknownImage(&registry.ImagesProperties{Images: []registry.ImageEntry{{
		Name:               "alpine",
		Family:             "Alpine",
		IsReliableFallback: true,
		Enabled:            true,
	}}}, &registry.UnknownShortNameError{Name: "bogus"})
	if err == nil || !strings.Contains(err.Error(), `unknown image "bogus"`) {
		t.Errorf("unexpected error: %v", err)
	}
	if closeErr := stdout.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if closeErr := stderr.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	out, err := os.ReadFile(stdoutPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Errorf("table leaked to stdout: %q", out)
	}
	errOut, err := os.ReadFile(stderrPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(errOut), "FAMILY") || !strings.Contains(string(errOut), "IMAGES") {
		t.Errorf("choices missing from stderr: %q", errOut)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_unknown_json_probe_test.go" "$tmp/zz_unknown_json_probe_test.go" > "$tmp/unknown-json-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'unknown image JSON stdout probe' go test -overlay="$tmp/unknown-json-overlay.json" ./pkg/commands -run TestUnknownShortNameKeepsJSONStdoutClean -count=1

cat > "$tmp/zz_file_probe_test.go" <<'EOF'
package containermanager

import (
	"archive/tar"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeProbeEngine(t *testing.T, path string, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestFileExistsInContainerProbeContract(t *testing.T) {
	dir := t.TempDir()
	engine := filepath.Join(dir, "fake-podman")
	engineLog := filepath.Join(dir, "engine-argv")
	writeProbeEngine(t, engine, `printf '%s\n' "$@" > "$PROBE_ENGINE_LOG"
printf 'OTTER_FILE_PRESENT\n'
`)
	t.Setenv("PROBE_ENGINE_LOG", engineLog)

	ok, err := ProbeFileExistsInContainer(context.Background(), engine, false, "", "demo", "/usr/lib/otter/container.borked")
	if err != nil || !ok {
		t.Fatalf("probe failed: ok=%v err=%v", ok, err)
	}
	raw, err := os.ReadFile(engineLog)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	want := []string{"exec", "demo", "sh", "-c", containerFileExistsScript, "sh", "/usr/lib/otter/container.borked"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestFileExistsInContainerProbeRootPrefix(t *testing.T) {
	dir := t.TempDir()
	engine := filepath.Join(dir, "fake-podman")
	engineLog := filepath.Join(dir, "engine-argv")
	sudo := filepath.Join(dir, "fake-sudo")
	sudoLog := filepath.Join(dir, "sudo-argv")
	writeProbeEngine(t, engine, `printf '%s\n' "$@" > "$PROBE_ENGINE_LOG"
printf 'OTTER_FILE_ABSENT\n'
`)
	writeProbeEngine(t, sudo, `printf '%s\n' "$@" > "$PROBE_SUDO_LOG"
exec "$@"
`)
	t.Setenv("PROBE_ENGINE_LOG", engineLog)
	t.Setenv("PROBE_SUDO_LOG", sudoLog)

	ok, err := ProbeFileExistsInContainer(context.Background(), engine, true, sudo, "demo", "/usr/lib/otter/container.borked")
	if err != nil || ok {
		t.Fatalf("probe failed: ok=%v err=%v", ok, err)
	}
	engineRaw, err := os.ReadFile(engineLog)
	if err != nil {
		t.Fatal(err)
	}
	gotEngine := strings.Split(strings.TrimSuffix(string(engineRaw), "\n"), "\n")
	wantEngine := []string{"exec", "demo", "sh", "-c", containerFileExistsScript, "sh", "/usr/lib/otter/container.borked"}
	if !reflect.DeepEqual(gotEngine, wantEngine) {
		t.Fatalf("stripped argv mismatch:\ngot:  %q\nwant: %q", gotEngine, wantEngine)
	}
	sudoRaw, err := os.ReadFile(sudoLog)
	if err != nil {
		t.Fatal(err)
	}
	gotSudo := strings.Split(strings.TrimSuffix(string(sudoRaw), "\n"), "\n")
	if gotSudo[0] != engine || gotSudo[1] != "exec" {
		t.Fatalf("escalator prefix mismatch: %q", gotSudo)
	}
}

func TestFileExistsInContainerProbeNonzeroOverridesSentinel(t *testing.T) {
	dir := t.TempDir()
	engine := filepath.Join(dir, "fake-podman")
	writeProbeEngine(t, engine, `printf 'OTTER_FILE_PRESENT\n'
exit 7
`)
	ok, err := ProbeFileExistsInContainer(context.Background(), engine, false, "", "demo", "/usr/lib/otter/container.borked")
	if err == nil || ok {
		t.Fatalf("nonzero exit must override sentinel: ok=%v err=%v", ok, err)
	}
}

func TestFileExistsInContainerProbeStopped(t *testing.T) {
	const path = "/usr/lib/otter/container.borked"
	dir := t.TempDir()
	archive := filepath.Join(dir, "lock.tar")
	var contents bytes.Buffer
	writer := tar.NewWriter(&contents)
	if err := writer.WriteHeader(&tar.Header{Name: filepath.Base(path), Mode: 0o600, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, contents.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROBE_ARCHIVE", archive)
	engine := filepath.Join(dir, "engine")
	writeProbeEngine(t, engine, `case "$1" in
exec)
    printf '%s\n' "$PROBE_STOPPED" >&2
    exit 1
    ;;
cp)
    [ "$#" -eq 4 ] && [ "$2" = -- ] && [ "$3" = "demo:/usr/lib/otter/container.borked" ] && [ "$4" = - ] || exit 2
    if [ -z "$PROBE_COPY_ERROR" ]; then
        cat "$PROBE_ARCHIVE"
    else
        printf '%s\n' "$PROBE_COPY_ERROR" >&2
        exit 1
    fi
    ;;
*) exit 2 ;;
esac`)
	cases := []struct{ name, stopped, missing string }{
		{"podman", "Error: can only create exec sessions on running containers: container state improper",
			`Error: "/usr/lib/otter/container.borked" could not be found on container demo: no such file or directory`},
		{"docker", "Error response from daemon: container abc is not running",
			"Error response from daemon: Could not find the file /usr/lib/otter/container.borked in container demo"},
		{"nerdctl", `time="2026-12-06T00:00:00Z" level=fatal msg="cannot exec in a stopped state"`,
			`level=fatal msg="unable to copy: source does not exist"`},
		// nerdctl reports a never-started (created) container differently.
		{"nerdctl-created", `time="2026-12-06T00:00:00Z" level=fatal msg="no running task found: task abc not found"`,
			`level=fatal msg="unable to copy: source does not exist"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PROBE_STOPPED", tc.stopped)
			for _, result := range []struct {
				output string
				exists bool
				fail bool
			}{
				{exists: true},
				{output: tc.missing},
				{output: "Error: inspecting container: permission denied", fail: true},
			} {
				t.Setenv("PROBE_COPY_ERROR", result.output)
				ok, err := ProbeFileExistsInContainer(context.Background(), engine, false, "", "demo", path)
				if ok != result.exists || (err != nil) != result.fail {
					t.Fatalf("copy result %q: exists=%v, err=%v", result.output, ok, err)
				}
			}
		})
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/zz_file_probe_test.go" "$tmp/zz_file_probe_test.go" > "$tmp/file-probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'file probe contract probe' go test -overlay="$tmp/file-probe-overlay.json" ./pkg/containermanager -run TestFileExistsInContainerProbe -count=1

cat > "$tmp/zz_action_result_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestActionResultEnvelopeContract(t *testing.T) {
	results := []ActionResult{
		{Name: "dev", Manager: "podman", Status: ActionWouldChange, Action: "remove", RemoveHome: true, PruneExports: true},
		{Name: "locked-box", Manager: "podman", Status: ActionSkipped, StatusCode: StatusCodeLockStateUnknown, Detail: "lock state could not be verified with read-only queries", Action: "remove"},
		{Name: "rootful-box", Manager: "podman", Rootful: true, Status: ActionFailed, StatusCode: StatusCodeRootfulUnverified, Detail: "rootful query failed or escalator could not be resolved", Action: "remove"},
		{Name: "broken-box", Manager: "podman", Status: ActionFailed, StatusCode: StatusCodeManagerError, Detail: "failed to inspect target", Action: "remove"},
	}
	envelope := NewActionEnvelope("remove", true, results, nil)
	if envelope.OK {
		t.Fatal("canonical failure envelope must not be ok")
	}
	if envelope.Summary != (ActionSummary{Targets: 4, WouldChange: 1, Skipped: 1, Failed: 2}) {
		t.Fatalf("unexpected summary: %+v", envelope.Summary)
	}
	if got := SanitizeDetail(" first\r\nsecond "); got != "first  second" {
		t.Fatalf("sanitized detail mismatch: %q", got)
	}

	var buf bytes.Buffer
	if err := WriteActionEnvelope(&buf, envelope); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.HasSuffix(raw, "\n") || strings.HasSuffix(raw, "\n\n") {
		t.Fatal("envelope must end with exactly one newline")
	}
	if !strings.Contains(raw, `"rootful": false`) || !strings.Contains(raw, `"errors": []`) {
		t.Fatal("envelope omitted mandatory fields")
	}

	var decoded ActionEnvelope
	if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Errors == nil || len(decoded.Results) != 4 {
		t.Fatal("envelope slices decoded incorrectly")
	}
}

func TestSettingsActionResultShape(t *testing.T) {
	results := []ActionResult{
		{Name: "shell", Status: ActionChanged, Action: "settings set"},
		{Name: "init-system", Status: ActionUnchanged, Action: "settings set"},
	}
	envelope := NewActionEnvelope("settings set", false, results, nil)
	var buf bytes.Buffer
	if err := WriteActionEnvelope(&buf, envelope); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if strings.Contains(raw, `"manager"`) || strings.Contains(raw, `"rootful"`) {
		t.Fatal("field-scoped settings rows must omit manager and rootful:\n" + raw)
	}
	if !strings.Contains(raw, `"name": "shell"`) || !strings.Contains(raw, `"action": "settings set"`) {
		t.Fatal("settings rows lost their required fields:\n" + raw)
	}
	if envelope.Summary != (ActionSummary{Targets: 2, Changed: 1, Unchanged: 1}) {
		t.Fatalf("unexpected settings summary: %+v", envelope.Summary)
	}
}

func TestActionResultEnvelopeRejectsMalformedRows(t *testing.T) {
	envelope := NewActionEnvelope("remove", true, []ActionResult{
		{Name: "dev", Manager: "podman", Status: ActionWouldChange, StatusCode: StatusCodeLocked, Action: "remove"},
	}, nil)
	if err := envelope.Validate(); err == nil {
		t.Fatal("status code on a would_change row must be rejected")
	}

	envelope = NewActionEnvelope("remove", true, []ActionResult{
		{Name: "dev", Manager: "podman", Status: ActionSkipped, StatusCode: "unknown_code", Action: "remove"},
	}, nil)
	if err := envelope.Validate(); err == nil {
		t.Fatal("unknown status code must be rejected")
	}
}

func TestPlanIndexPruneReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")
	t.Setenv("SUDO_UID", "")
	t.Setenv("PKEXEC_UID", "")
	t.Setenv("DOAS_USER", "")

	binDir := filepath.Join(home, ".local", "bin")
	iconsDir := filepath.Join(home, ".local", "share", "otter", "icons", "apps")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(iconsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	paths, err := newExportPaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(binDir, "stale-export")
	record := ExportRecord{
		Version: 1,
		Kind:    exportKindBinary,
		Owner:   ExportOwner{Container: "probe", Manager: "podman", Rootful: false},
		Path:    stalePath,
		Source:  "/usr/bin/true",
	}
	if err := paths.writeRecord(record); err != nil {
		t.Fatal(err)
	}

	orphanPath := filepath.Join(binDir, "orphan-export")
	marker := "# otter_binary\n# otter-container: probe\n# otter-manager: podman\n# otter-rootful: false\n# otter-source: /usr/bin/true\n"
	if err := os.WriteFile(orphanPath, []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		orphanPath + ".otter.tmp.123.abcdef12",
		filepath.Join(binDir, "rootful-orphan.otter.tmp.456.abcdef"),
		filepath.Join(iconsDir, "orphan.desktop"),
	} {
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	before := snapshotHome(t, home)
	envelope, err := PlanIndexPrune(context.Background(), IndexPruneOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !envelope.OK || envelope.DryRun != true || envelope.Command != "index prune" {
		t.Fatalf("unexpected prune envelope: %+v", envelope)
	}
	if len(envelope.Results) != 1 {
		t.Fatalf("expected one host-scope row, got %d", len(envelope.Results))
	}
	want := "stale_records=1 orphan_files=1 orphan_icons=1 temp_artifacts=1 empty_dirs=3"
	if got := envelope.Results[0].Detail; got != want {
		t.Fatalf("prune detail mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if after := snapshotHome(t, home); !reflect.DeepEqual(before, after) {
		t.Fatalf("planner changed the filesystem:\nbefore: %q\nafter:  %q", before, after)
	}
	lockPath := filepath.Join(home, ".local", "share", "otter", "exports", ".lock")
	if _, err := os.Lstat(lockPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("planner created export lock: %v", err)
	}

	result, err := NewIndexPruneCommand().Execute(context.Background(), IndexPruneOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := result.Envelope().Results[0].Detail; got != want {
		t.Fatalf("prune apply detail mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}

func snapshotHome(t *testing.T, root string) []string {
	t.Helper()
	var entries []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		entries = append(entries, fmt.Sprintf("%s %s %d %d", rel, info.Mode(), info.Size(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestPlanReaderSurfaceIsNarrow(t *testing.T) {
	typ := reflect.TypeOf((*PlanReader)(nil)).Elem()
	got := make([]string, 0, typ.NumMethod())
	for i := range typ.NumMethod() {
		got = append(got, typ.Method(i).Name)
	}
	want := []string{
		"ContainerImageID",
		"Exists",
		"ImageExists",
		"InspectContainer",
		"InspectImage",
		"ListContainers",
		"ListImages",
		"Locked",
		"Name",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PlanReader surface mismatch:\ngot:  %q\nwant: %q", got, want)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_action_result_probe_test.go" "$tmp/zz_action_result_probe_test.go" > "$tmp/action-result-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'action result probe' go test -overlay="$tmp/action-result-overlay.json" ./pkg/commands -run 'TestActionResult|TestSettingsActionResultShape|TestPlanIndexPrune|TestPlanReaderSurface' -count=1

# Instrument config lock/save calls through the overlay so the settings CLI
# foundation probe can assert one critical section and one whole-file write.
python3 - "$ROOT_DIR/pkg/config/writer.go" "$tmp/writer-instrumented.go" \
    "$ROOT_DIR/pkg/config/lock.go" "$tmp/lock-instrumented.go" <<'EOF'
import sys

writer_src, writer_dst, lock_src, lock_dst = sys.argv[1:]
writer = open(writer_src, encoding="utf-8").read()
writer = writer.replace(
    "func SaveFileConfig(cfg *FileConfig) error {\n",
    "func SaveFileConfig(cfg *FileConfig) error {\n\tprobeSaveCalls++\n",
    1,
)
writer += "\nvar probeSaveCalls int\n\nfunc ProbeSaveCalls() int { return probeSaveCalls }\n"
open(writer_dst, "w", encoding="utf-8").write(writer)

lock = open(lock_src, encoding="utf-8").read()
lock = lock.replace(
    "func WithConfigLock(fn func() error) error {\n",
    "func WithConfigLock(fn func() error) error {\n\tprobeLockCalls++\n",
    1,
)
lock += "\nvar probeLockCalls int\n\nfunc ProbeLockCalls() int { return probeLockCalls }\n"
open(lock_dst, "w", encoding="utf-8").write(lock)
EOF

cat > "$tmp/zz_settings_cli_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/config"
)

func TestSettingsValidatorMatrix(t *testing.T) {
	for _, value := range []string{"true", "false"} {
		if _, err := parseSettingsToggle(value); err != nil {
			t.Fatalf("parseSettingsToggle(%q): %v", value, err)
		}
	}
	for _, value := range []string{"True", "TRUE", "1", "0", "yes", ""} {
		if _, err := parseSettingsToggle(value); err == nil {
			t.Fatalf("parseSettingsToggle(%q) unexpectedly succeeded", value)
		}
	}

	cases := []struct {
		field string
		value string
		valid bool
	}{
		{"hostname", "", true},
		{"shell", "", false},
		{"shell", "zsh", true},
		{"container-manager", "bogus", false},
		{"staleness-warn-threshold", "", false},
		{"staleness-warn-threshold", "7", true},
		{"staleness-warn-threshold", "x", false},
		{"init-system", "true", true},
		{"init-system", "True", false},
	}
	byField := make(map[string]settingsEntry)
	for _, entry := range buildSettingsEntries() {
		if !entry.isSection {
			byField[entry.field] = entry
		}
	}
	for _, tc := range cases {
		entry, ok := byField[tc.field]
		if !ok {
			t.Fatalf("unknown probe field %q", tc.field)
		}
		err := validateSettingsValue(entry, tc.value)
		if tc.valid && err != nil {
			t.Fatalf("%s=%q should be valid: %v", tc.field, tc.value, err)
		}
		if !tc.valid && err == nil {
			t.Fatalf("%s=%q should be invalid", tc.field, tc.value)
		}
	}
}

func TestSettingsSetOneLockOneSave(t *testing.T) {
	configHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configHome)
	t.Setenv("HOME", t.TempDir())

	configPath := filepath.Join(configHome, "otter", "otter.conf")
	if err := os.MkdirAll(filepath.Dir(configPath), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte("# preserved comment\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	lockBefore, saveBefore := config.ProbeLockCalls(), config.ProbeSaveCalls()
	results, err := SettingsSet([]SettingsPair{
		{Field: "hostname", Value: "probe-host"},
		{Field: "init-system", Value: "true"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := config.ProbeLockCalls() - lockBefore; got != 1 {
		t.Fatalf("expected one config lock, got %d", got)
	}
	if got := config.ProbeSaveCalls() - saveBefore; got != 1 {
		t.Fatalf("expected one config save, got %d", got)
	}
	if len(results) != 2 || results[0].Status != "changed" || results[1].Status != "changed" {
		t.Fatalf("unexpected set results: %+v", results)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if strings.Contains(text, "preserved comment") {
		t.Fatal("settings set must persist the effective config, not patch the user file")
	}
	if !strings.Contains(text, `hostname = "probe-host"`) || !strings.Contains(text, "init-system = true") {
		t.Fatalf("written config is missing the applied pairs:\n%s", text)
	}

	for _, tc := range []struct {
		name  string
		pairs []SettingsPair
	}{
		{"duplicate", []SettingsPair{{Field: "hostname", Value: "a"}, {Field: "hostname", Value: "b"}}},
		{"unknown", []SettingsPair{{Field: "hostname", Value: "a"}, {Field: "nope", Value: "b"}}},
		{"invalid", []SettingsPair{{Field: "hostname", Value: "a"}, {Field: "shell", Value: "bogus"}}},
	} {
		saveBefore := config.ProbeSaveCalls()
		if _, err := SettingsSet(tc.pairs); err == nil {
			t.Fatalf("%s pairs should be rejected", tc.name)
		}
		if got := config.ProbeSaveCalls() - saveBefore; got != 0 {
			t.Fatalf("%s pairs triggered %d saves", tc.name, got)
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `hostname = "probe-host"`) {
			t.Fatalf("%s pairs mutated the config before rejection", tc.name)
		}
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_settings_cli_probe_test.go" "$tmp/zz_settings_cli_probe_test.go" \
    "$ROOT_DIR/pkg/config/writer.go" "$tmp/writer-instrumented.go" \
    "$ROOT_DIR/pkg/config/lock.go" "$tmp/lock-instrumented.go" > "$tmp/settings-overlay.json" <<'EOF'
import json
import sys

source, probe, writer, writer_probe, lock, lock_probe = sys.argv[1:]
print(json.dumps({"Replace": {
    source: probe,
    writer: writer_probe,
    lock: lock_probe,
}}))
EOF
run 'settings CLI foundation probe' go test -overlay="$tmp/settings-overlay.json" ./pkg/commands \
    -run 'TestSettingsValidatorMatrix|TestSettingsSetOneLockOneSave' -count=1

cat > "$tmp/zz_all_managers_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

type allManagersProbeManager struct {
	containermanager.ContainerManager
	containers []containermanager.Container
	err        error
}

func (m *allManagersProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	return m.containers, m.err
}

func (m *allManagersProbeManager) Name() string { return "podman" }

func (m *allManagersProbeManager) IsSetupDone(context.Context, string) bool {
	return true
}

func TestListAllManagersProbe(t *testing.T) {
	type call struct {
		manager string
		root    bool
		sudo    string
	}
	var calls []call
	factory := func(manager string, root bool, sudo string) (containermanager.ContainerManager, error) {
		calls = append(calls, call{manager, root, sudo})
		switch {
		case manager == "docker":
			return nil, errors.New("engine unavailable")
		case manager == "podman" && root:
			return nil, errors.New("root scope unavailable")
		case manager == "podman":
			return &allManagersProbeManager{containers: []containermanager.Container{
				{
					ID:     "podman-id",
					Name:   "zeta",
					Status: "Up 2 minutes",
					Image:  "alpine",
					Labels: map[string]string{"otter.managed_container": "1"},
				},
				{
					ID:     "foreign-id",
					Name:   "foreign",
					Status: "Up now",
					Image:  "busybox",
					Labels: map[string]string{},
				},
			}}, nil
		default:
			return &allManagersProbeManager{containers: []containermanager.Container{
				{
					ID:     "nerdctl-id-" + map[bool]string{false: "r", true: "w"}[root],
					Name:   "alpha",
					Status: "Up 1 minute",
					Image:  "ubuntu",
					Labels: map[string]string{"otter.managed_container": "1"},
				},
			}}, nil
		}
	}

	envelope := ListAllManagers(context.Background(), ListAllManagersOptions{
		Root:      true,
		Escalator: "probe-escalator",
	}, []string{"podman", "nerdctl", "docker"}, factory)

	if envelope.OK {
		t.Fatal("scope failures must set ok=false")
	}
	if envelope.DryRun || envelope.Command != "list" {
		t.Fatalf("unexpected envelope header: %+v", envelope)
	}
	if len(envelope.Results) != 3 {
		t.Fatalf("expected three otter rows, got %+v", envelope.Results)
	}
	wantRows := []string{
		"nerdctl-id-r|alpha|nerdctl|false|running|ubuntu",
		"nerdctl-id-w|alpha|nerdctl|true|running|ubuntu",
		"podman-id|zeta|podman|false|running|alpine",
	}
	for i, want := range wantRows {
		row := envelope.Results[i]
		got := strings.Join([]string{row.ID, row.Name, row.Manager, map[bool]string{false: "false", true: "true"}[row.Rootful], row.State, row.Image}, "|")
		if got != want {
			t.Fatalf("row %d mismatch:\ngot:  %s\nwant: %s", i, got, want)
		}
	}
	if len(envelope.Errors) != 3 {
		t.Fatalf("expected three scope errors, got %+v", envelope.Errors)
	}
	wantErrors := []string{
		"podman|true|manager_error|failed while listing containers: root scope unavailable",
		"docker|false|manager_error|failed while listing containers: engine unavailable",
		"docker|true|manager_error|failed while listing containers: engine unavailable",
	}
	for i, want := range wantErrors {
		scopeErr := envelope.Errors[i]
		got := strings.Join([]string{scopeErr.Manager, map[bool]string{false: "false", true: "true"}[scopeErr.Rootful], scopeErr.StatusCode, scopeErr.Detail}, "|")
		if got != want {
			t.Fatalf("error %d mismatch:\ngot:  %s\nwant: %s", i, got, want)
		}
	}

	wantCalls := []string{
		"podman|false|",
		"podman|true|probe-escalator",
		"nerdctl|false|",
		"nerdctl|true|probe-escalator",
		"docker|false|",
		"docker|true|probe-escalator",
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("unexpected factory calls: %+v", calls)
	}
	for i, want := range wantCalls {
		got := strings.Join([]string{calls[i].manager, map[bool]string{false: "false", true: "true"}[calls[i].root], calls[i].sudo}, "|")
		if got != want {
			t.Fatalf("call %d mismatch:\ngot:  %s\nwant: %s", i, got, want)
		}
	}

	var buf bytes.Buffer
	if err := WriteAllManagersListJSON(&buf, envelope); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.HasSuffix(raw, "\n") || strings.HasSuffix(raw, "\n\n") {
		t.Fatalf("JSON must end with exactly one newline: %q", raw)
	}
	headerOrder := []string{`"ok"`, `"dry_run"`, `"command"`, `"results"`, `"errors"`}
	offset := 0
	for _, key := range headerOrder {
		index := strings.Index(raw[offset:], key)
		if index < 0 {
			t.Fatalf("missing envelope key %s in %s", key, raw)
		}
		offset += index + len(key)
	}
	var decoded AllManagersListEnvelope
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Results) != 3 || len(decoded.Errors) != 3 {
		t.Fatal("round trip lost rows or errors")
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_all_managers_probe_test.go" "$tmp/zz_all_managers_probe_test.go" > "$tmp/all-managers-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'all-managers listing probe' go test -overlay="$tmp/all-managers-overlay.json" ./pkg/commands -run TestListAllManagersProbe -count=1

cat > "$tmp/zz_index_list_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeIndexListProbeRecord(t *testing.T, index, home, container, file, path string) {
	t.Helper()
	dir := filepath.Join(index, "podman", rootlessValue, container)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	record := ExportRecord{
		Version: exportIndexVersion,
		Kind:    exportKindBinary,
		Owner:   ExportOwner{Container: container, Manager: "podman"},
		Path:    path,
		Source:  "/usr/bin/true",
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, file+".json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIndexListJSONProbe(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, "index")
	if err := os.MkdirAll(index, 0o755); err != nil {
		t.Fatal(err)
	}

	writeIndexListProbeRecord(t, index, home, "zeta", "a", filepath.Join(home, "bin", "a"))
	writeIndexListProbeRecord(t, index, home, "alpha", "b", filepath.Join(home, "bin", "z"))
	writeIndexListProbeRecord(t, index, home, "alpha", "c", filepath.Join(home, "bin", "b"))

	paths := exportPaths{home: home, indexRoot: index}
	records := paths.loadAllRecords()
	got := make([]string, 0, len(records))
	for _, record := range records {
		got = append(got, record.Owner.Container+"|"+record.Path)
	}
	want := []string{
		"alpha|" + filepath.Join(home, "bin", "b"),
		"alpha|" + filepath.Join(home, "bin", "z"),
		"zeta|" + filepath.Join(home, "bin", "a"),
	}
	if len(got) != len(want) {
		t.Fatalf("unexpected records: %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d mismatch: got %q, want %q", i, got[i], want[i])
		}
	}

	var buf bytes.Buffer
	if err := WriteIndexListJSON(&buf, records); err != nil {
		t.Fatal(err)
	}
	raw := buf.String()
	if !strings.HasSuffix(raw, "\n") || strings.HasSuffix(raw, "\n\n") {
		t.Fatalf("JSON must end with exactly one newline: %q", raw)
	}
	keyOrder := []string{
		`"version"`, `"path"`, `"source"`, `"kind"`, `"owner"`,
		`"container"`, `"manager"`, `"rootful"`,
	}
	offset := 0
	for _, key := range keyOrder {
		index := strings.Index(raw[offset:], key)
		if index < 0 {
			t.Fatalf("missing or out-of-order key %s in %s", key, raw)
		}
		offset += index + len(key)
	}
	var decoded []IndexListJSONRecord
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 3 {
		t.Fatalf("round trip lost records: %+v", decoded)
	}

	buf.Reset()
	if err := WriteIndexListJSON(&buf, nil); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "[]\n" {
		t.Fatalf("empty list JSON mismatch: %q", buf.String())
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_index_list_probe_test.go" "$tmp/zz_index_list_probe_test.go" > "$tmp/index-list-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'index list JSON probe' go test -overlay="$tmp/index-list-overlay.json" ./pkg/commands -run TestIndexListJSONProbe -count=1

cat > "$tmp/zz_host_fs_helpers_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostFsWorkDirProbe(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	nested := filepath.Join(home, "nested")
	for _, dir := range []string{home, outside, nested} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chdir(old); err != nil {
			t.Error(err)
		}
	}()

	if err := os.Chdir(outside); err != nil {
		t.Fatal(err)
	}
	got, err := GetWorkDir(home, "/home/box", false, true)
	if err != nil || got != "/home/box" {
		t.Fatalf("unshared outside-home workdir = %q, %v", got, err)
	}
	got, err = GetWorkDir(home, "/home/box", false, false)
	if err != nil || got != "/run/host"+outside {
		t.Fatalf("shared outside-home workdir = %q, %v", got, err)
	}

	if err := os.Chdir(nested); err != nil {
		t.Fatal(err)
	}
	got, err = GetWorkDir(home, "/home/box", false, true)
	if err != nil || got != "/home/box/nested" {
		t.Fatalf("unshared in-home workdir = %q, %v", got, err)
	}
	got, err = GetWorkDir(home, "/home/box", true, true)
	if err != nil || got != "/home/box" {
		t.Fatalf("no-workdir mapping changed: %q, %v", got, err)
	}
}

func TestHostFsEnvFilterProbe(t *testing.T) {
	t.Setenv("OTTER_UNSHARE_HOST_FS", "0")
	for _, env := range FilterEnvVars() {
		if strings.HasPrefix(env, "OTTER_UNSHARE_HOST_FS=") {
			t.Fatalf("host env leaked through FilterEnvVars: %q", env)
		}
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/zz_host_fs_helpers_probe_test.go" "$tmp/zz_host_fs_helpers_probe_test.go" > "$tmp/host-fs-helpers-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'host-fs workdir and env filter probe' go test -overlay="$tmp/host-fs-helpers-overlay.json" ./pkg/containermanager \
    -run 'TestHostFs(WorkDir|EnvFilter)Probe' -count=1

cat > "$tmp/zz_provider_host_fs_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestProviderHostFsCreateArgvProbe(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	scripts := filepath.Join(base, "scripts")
	bin := filepath.Join(base, "bin")
	for _, dir := range []string{home, scripts, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")

	cases := []struct {
		name    string
		binary  string
		manager containermanager.ContainerManager
	}{
		{name: "podman", binary: filepath.Join(bin, "podman")},
		{name: "docker", binary: filepath.Join(bin, "docker")},
		{name: "nerdctl", binary: filepath.Join(bin, "nerdctl")},
	}
	for i := range cases {
		log := filepath.Join(base, cases[i].name+".argv")
		if err := os.WriteFile(cases[i].binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$PROBE_ENGINE_LOG\"\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PROBE_ENGINE_LOG", log)
		switch cases[i].name {
		case "podman":
			cases[i].manager = &Podman{engine: engine{binary: cases[i].binary}}
		case "docker":
			cases[i].manager = &Docker{engine: engine{binary: cases[i].binary}}
		case "nerdctl":
			cases[i].manager = &Nerdctl{engine: engine{binary: cases[i].binary}}
		}

		opts := containermanager.CreateOptions{
			ContainerName:    "box",
			ContainerImage:   "example/image",
			ContainerShell:   "/bin/bash",
			ImageVariant:     "generic",
			UnshareHostFs:    true,
			ScriptsDir:       scripts,
			TargetUserHome:   home,
		}
		if err := cases[i].manager.Create(context.Background(), opts); err != nil {
			t.Fatalf("%s Create: %v", cases[i].name, err)
		}
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		var createLine string
		for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
			if strings.HasPrefix(line, "create ") {
				createLine = line
				break
			}
		}
		if createLine == "" {
			t.Fatalf("%s did not log a create call: %q", cases[i].name, raw)
		}
		for _, want := range []string{
			"--label otter.unshare_host_fs=1",
			"--env OTTER_UNSHARE_HOST_FS=1",
			"--env TERMINFO_DIRS=/usr/share/terminfo",
		} {
			if !strings.Contains(createLine, want) {
				t.Errorf("%s create argv missing %s: %s", cases[i].name, want, createLine)
			}
		}
		if strings.Contains(createLine, ":/run/host") {
			t.Errorf("%s create argv still contains /run/host: %s", cases[i].name, createLine)
		}
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/providers/zz_provider_host_fs_probe_test.go" "$tmp/zz_provider_host_fs_probe_test.go" > "$tmp/host-fs-provider-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'provider host-fs create argv probe' go test -overlay="$tmp/host-fs-provider-overlay.json" ./pkg/containermanager/providers \
    -run TestProviderHostFsCreateArgvProbe -count=1

cat > "$tmp/zz_manifest_host_fs_probe_test.go" <<'EOF'
package manifest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestManifestHostFsKeyProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.toml")
	body := `[[container]]
name = "base"
image = "alpine"
isolation.unshare-host-fs = true

[[container]]
name = "inherits"
image = "alpine"
include = "base"

[[container]]
name = "opt-out"
image = "alpine"
include = "base"
isolation.unshare-host-fs = false
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	items, err := Parse(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*bool{}
	for _, item := range items {
		if item.Isolation.HostFs == nil {
			t.Fatalf("%s: isolation.unshare-host-fs was not finalized", item.Name)
		}
		got[item.Name] = item.Isolation.HostFs
	}
	if got["base"] == nil || !*got["base"] {
		t.Fatalf("base host-fs flag was not parsed: %v", got["base"])
	}
	if got["inherits"] == nil || !*got["inherits"] {
		t.Fatalf("include did not inherit host-fs flag: %v", got["inherits"])
	}
	if got["opt-out"] == nil || *got["opt-out"] {
		t.Fatalf("item-level false did not override include: %v", got["opt-out"])
	}
}

func TestMergeItemsHostFsProbe(t *testing.T) {
	on := true
	base := Item{Isolation: Isolation{HostFs: &on}}
	item := mergeItems(base, Item{})
	if item.Isolation.HostFs == nil || !*item.Isolation.HostFs {
		t.Fatalf("mergeItems lost base host-fs flag: %v", item.Isolation.HostFs)
	}
	item = mergeItems(base, Item{Isolation: Isolation{HostFs: new(bool)}})
	if item.Isolation.HostFs == nil || *item.Isolation.HostFs {
		t.Fatalf("mergeItems ignored explicit item override: %v", item.Isolation.HostFs)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/manifest/zz_host_fs_probe_test.go" "$tmp/zz_manifest_host_fs_probe_test.go" > "$tmp/manifest-host-fs-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'manifest host-fs key probe' go test -overlay="$tmp/manifest-host-fs-overlay.json" ./pkg/manifest \
    -run 'TestManifestHostFsKeyProbe|TestMergeItemsHostFsProbe' -count=1

PAX_SPARSE_DIR="$tmp/pax-sparse"
mkdir -p "$PAX_SPARSE_DIR"
truncate -s 8M "$PAX_SPARSE_DIR/sparse.bin"
printf 'x' | dd of="$PAX_SPARSE_DIR/sparse.bin" bs=1 seek=4M conv=notrunc status=none
tar --format=pax --sparse -cf "$PAX_SPARSE_DIR/sparse.tar" -C "$PAX_SPARSE_DIR" sparse.bin
PAX_SPARSE_B64="$(base64 -w0 "$PAX_SPARSE_DIR/sparse.tar")"

# Read is the probes' in-memory archive reader, shared by the ocb and
# profile probes.
cat > "$tmp/zz_read_test.go" <<'EOF'
package backupfmt

import (
	"errors"
	"fmt"
	"io"
)

// Read validates an archive held in memory, for the probes; otter itself
// only opens archive files. compressedLimit also supplies the size of a
// reader that cannot seek.
func Read(reader io.Reader, compressedLimit int64) (*Archive, error) {
	source, ok := reader.(io.ReaderAt)
	if !ok {
		return nil, errors.New("backupfmt.Read requires an io.ReaderAt; use Open for file paths")
	}
	size := compressedLimit
	if seeker, ok := reader.(io.Seeker); ok {
		end, err := seeker.Seek(0, io.SeekEnd)
		if err != nil {
			return nil, fmt.Errorf("failed to size archive: %w", err)
		}
		size = end
	}
	if size <= 0 {
		return nil, errors.New("archive size is required")
	}
	if compressedLimit > 0 && size > compressedLimit {
		return nil, fmt.Errorf("%w: archive size is out of bounds", ErrLimitExceeded)
	}
	archive := &Archive{
		source:      source,
		closeSource: func() error { return nil },
		size:        size,
	}
	if err := archive.loadHeaders(); err != nil {
		return nil, err
	}
	return archive, nil
}
EOF

cat > "$tmp/zz_ocb_probe_test.go" <<'EOF'
package backupfmt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type ocbProbeMember struct {
	name string
	data []byte
	typ  byte
	link string
	mode int64
	size int64
	pax  map[string]string
}

func ocbProbeManifest(reason string, included bool, home string) Manifest {
	return Manifest{
		Kind:      Kind,
		Profile:   ProfileOCB,
		Version:   Version,
		CreatedAt: "2026-11-29T16:00:00Z",
		Source: Source{
			Name:               "dev",
			Image:              "example/image:latest",
			Manager:            "podman",
			Rootful:            false,
			Hostname:           "otter-host",
			Shell:              "bash",
			GPU:                "mesa",
			Unshare:            Unshare{},
			Home:               home,
			HomeIncluded:       included,
			HomeIncludedReason: reason,
			Memory:             "2g",
			CPUThreads:         4,
			GenerateEntry:      true,
			PostInitHooks:      "informational only",
			PreInitHooks:       "informational only",
		},
		Locked:  false,
		Exports: []ExportRecord{},
	}
}

func ocbProbeWriteTar(t *testing.T, tw *tar.Writer, members []ocbProbeMember) {
	t.Helper()
	for _, member := range members {
		typ := member.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		mode := member.mode
		if mode == 0 {
			mode = 0o600
		}
		size := member.size
		if size == 0 {
			size = int64(len(member.data))
		}
		header := &tar.Header{
			Name:     member.name,
			Mode:     mode,
			Size:       size,
			Typeflag:   typ,
			Linkname:   member.link,
			PAXRecords: member.pax,
			Format:     tar.FormatPAX,
		}
		if typ == tar.TypeDir {
			header.Size = 0
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if len(member.data) > 0 {
			if _, err := tw.Write(member.data); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func ocbProbePlainTar(t *testing.T, members []ocbProbeMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	ocbProbeWriteTar(t, tw, members)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func ocbProbeRawHeader(t *testing.T, name string, size int64, typ byte) []byte {
	t.Helper()
	var block [512]byte
	copy(block[0:100], name)
	copy(block[100:108], []byte(fmt.Sprintf("%07o\x00", 0o600)))
	copy(block[108:116], []byte(fmt.Sprintf("%07o\x00", 0)))
	copy(block[116:124], []byte(fmt.Sprintf("%07o\x00", 0)))
	copy(block[124:136], []byte(fmt.Sprintf("%011o\x00", size)))
	copy(block[136:148], []byte(fmt.Sprintf("%011o\x00", 0)))
	copy(block[148:156], []byte("        "))
	block[156] = typ
	copy(block[257:263], []byte("ustar\x00"))
	copy(block[263:265], []byte("00"))
	var sum int64
	for _, b := range block {
		sum += int64(b)
	}
	copy(block[148:156], []byte(fmt.Sprintf("%06o\x00 ", sum)))
	return block[:]
}

func ocbProbeBuild(t *testing.T, members []ocbProbeMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz, err := newGzipWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	ocbProbeWriteTar(t, tw, members)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return ocbProbeWithFooter(t, buf.Bytes())
}

func ocbProbeWithFooter(t *testing.T, payload []byte) []byte {
	t.Helper()
	meta := footerMetadata{
		Kind:      Kind,
		Version:   Version,
		Profile:   ProfileOCB,
		CreatedAt: "2026-11-29T16:00:00Z",
		Generator: "otter",
		Preview: footerPreview{
			Container:   "dev",
			Image:       "example/image:latest",
			Manager:     "podman",
			ExportKinds: []string{},
		},
	}
	digest := sha256.Sum256(payload)
	var out bytes.Buffer
	out.Write(payload)
	if err := writeFooter(&out, meta, digest[:]); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func ocbProbeGzip(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz, err := newGzipWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gz.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func ocbProbeRechecksum(members []ocbProbeMember) []ocbProbeMember {
	var lines strings.Builder
	for _, member := range members {
		if member.name == memberChecksums {
			continue
		}
		digest := sha256.Sum256(member.data)
		fmt.Fprintf(&lines, "%s  %s\n", hex.EncodeToString(digest[:]), member.name)
	}
	for i := range members {
		if members[i].name == memberChecksums {
			members[i].data = []byte(lines.String())
		}
	}
	return members
}

func ocbProbeMembers(manifestJSON, image, home, exports []byte) []ocbProbeMember {
	members := []ocbProbeMember{
		{name: memberVersion, data: []byte(VersionToken)},
		{name: memberManifest, data: manifestJSON},
	}
	if exports != nil {
		members = append(members, ocbProbeMember{name: memberExports, data: exports})
	}
	members = append(members, ocbProbeMember{name: memberImage, data: image})
	if home != nil {
		members = append(members, ocbProbeMember{name: memberHome, data: home})
	}
	return ocbProbeRechecksum(append(members, ocbProbeMember{name: memberChecksums}))
}

func ocbProbeManifestJSON(t *testing.T, reason string, included bool, home string) []byte {
	t.Helper()
	data, err := json.Marshal(ocbProbeManifest(reason, included, home))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func ocbProbeRead(t *testing.T, data []byte) *Archive {
	t.Helper()
	archive, err := Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

func TestOCBRoundTripProbe(t *testing.T) {
	base := t.TempDir()
	imageTar := ocbProbePlainTar(t, []ocbProbeMember{{name: "image-marker", data: []byte("image")}})
	imagePath := filepath.Join(base, "image.tar")
	if err := os.WriteFile(imagePath, imageTar, 0o600); err != nil {
		t.Fatal(err)
	}
	homeDir := filepath.Join(base, "home")
	if err := os.MkdirAll(filepath.Join(homeDir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, "nested", "file"), []byte("home"), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	spec := WriteSpec{
		Manifest:     ocbProbeManifest("custom-home", true, homeDir),
		ImageTarPath: imagePath,
		HomeDir:      homeDir,
	}
	if err := Write(&buf, spec); err != nil {
		t.Fatal(err)
	}
	archive := ocbProbeRead(t, buf.Bytes())
	info, err := archive.Probe()
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "dev" || info.Manager != "podman" || info.Rootful || !info.HomeIncluded ||
		info.Exports != 0 {
		t.Fatalf("unexpected probe info: %+v", info)
	}

	quarantine := filepath.Join(base, "quarantine")
	if err := os.MkdirAll(quarantine, 0o700); err != nil {
		t.Fatal(err)
	}
	imageOut := filepath.Join(base, "restored.tar")
	if err := archive.Extract(quarantine, imageOut); err != nil {
		t.Fatal(err)
	}
	gotImage, err := os.ReadFile(imageOut)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimRight(gotImage, "\x00"), bytes.TrimRight(imageTar, "\x00")) {
		t.Fatal("restored image tar differs from the written image")
	}
	gotHome, err := os.ReadFile(filepath.Join(quarantine, "nested", "file"))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotHome) != "home" {
		t.Fatalf("restored home content mismatch: %q", gotHome)
	}
}

// An archive whose source lacks a field otter writes is refused.
func TestOCBMissingSourceFieldsProbe(t *testing.T) {
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(ocbProbeManifestJSON(t, "none", false, ""), &manifest); err != nil {
		t.Fatal(err)
	}
	var source map[string]json.RawMessage
	if err := json.Unmarshal(manifest["source"], &source); err != nil {
		t.Fatal(err)
	}
	delete(source, "home_mapping")
	delete(source, "cloned_from")
	sourceJSON, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	manifest["source"] = sourceJSON
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	imageTar := ocbProbePlainTar(t, []ocbProbeMember{{name: "image-marker", data: []byte("image")}})
	members := ocbProbeMembers(manifestJSON, ocbProbeGzip(t, imageTar), nil, nil)
	data := ocbProbeBuild(t, members)
	if _, err := Read(bytes.NewReader(data), int64(len(data))); err == nil || !strings.Contains(err.Error(), "home_mapping") {
		t.Fatalf("an archive without home_mapping and cloned_from: %v", err)
	}
}

func TestOCBOuterDuplicateRejectionProbe(t *testing.T) {
	image := []byte("image")
	members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), image, nil, nil)
	duplicate := members[2]
	checksums := members[len(members)-1]
	members = append(members[:len(members)-1], duplicate, checksums)
	data := ocbProbeBuild(t, members)
	archive := ocbProbeRead(t, data)
	err := archive.Verify()
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate outer member was not rejected: %v", err)
	}
}

func TestOCBDuplicateJSONKeyProbe(t *testing.T) {
	manifest := string(ocbProbeManifestJSON(t, "none", false, ""))
	bad := strings.Replace(manifest, `"kind":`, `"kind":"otter-image-backup","kind":`, 1)
	data := ocbProbeBuild(t, ocbProbeMembers([]byte(bad), []byte("image"), nil, nil))
	_, err := Read(bytes.NewReader(data), int64(len(data)))
	if err == nil || !strings.Contains(err.Error(), "duplicate JSON key") {
		t.Fatalf("duplicate JSON key was not rejected: %v", err)
	}
}

func TestOCBUnknownJSONFieldProbe(t *testing.T) {
	manifest := string(ocbProbeManifestJSON(t, "none", false, ""))
	bad := `{"probe_unknown":1,` + strings.TrimPrefix(manifest, "{")
	data := ocbProbeBuild(t, ocbProbeMembers([]byte(bad), []byte("image"), nil, nil))
	_, err := Read(bytes.NewReader(data), int64(len(data)))
	if err == nil || (!strings.Contains(err.Error(), "unknown field") && !strings.Contains(err.Error(), "wrong JSON key set")) {
		t.Fatalf("unknown JSON field was not rejected: %v", err)
	}
}

func TestOCBChecksumCorruptionProbe(t *testing.T) {
	members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), []byte("image"), nil, nil)
	for i := range members {
		if members[i].name != memberChecksums {
			continue
		}
		lines := strings.Split(strings.TrimSuffix(string(members[i].data), "\n"), "\n")
		for j, line := range lines {
			if !strings.HasSuffix(line, "  "+memberImage) {
				continue
			}
			raw := []byte(line)
			if raw[63] == '0' {
				raw[63] = '1'
			} else {
				raw[63] = '0'
			}
			lines[j] = string(raw)
		}
		members[i].data = []byte(strings.Join(lines, "\n") + "\n")
	}
	data := ocbProbeBuild(t, members)
	archive := ocbProbeRead(t, data)
	err := archive.Verify()
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("checksum corruption was not rejected: %v", err)
	}
}

func TestOCBNonCanonicalTarPathProbe(t *testing.T) {
	members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), []byte("image"), nil, nil)
	members[2].name = "./" + memberImage
	members = ocbProbeRechecksum(members)
	data := ocbProbeBuild(t, members)
	_, err := Read(bytes.NewReader(data), int64(len(data)))
	if err == nil || !strings.Contains(err.Error(), "non-canonical") {
		t.Fatalf("non-canonical tar path was not rejected: %v", err)
	}
}

func TestOCBSymlinkProbe(t *testing.T) {
	members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), nil, nil, nil)
	members[2].typ = tar.TypeSymlink
	members[2].link = "outside"
	members = ocbProbeRechecksum(members)
	data := ocbProbeBuild(t, members)
	_, err := Read(bytes.NewReader(data), int64(len(data)))
	if err == nil || !strings.Contains(err.Error(), "unsupported tar entry type") {
		t.Fatalf("symlink member was not rejected: %v", err)
	}
}

func TestOCBHomeSymlinkWriteProbe(t *testing.T) {
	base := t.TempDir()
	imagePath := filepath.Join(base, "image.tar")
	imageTar := ocbProbePlainTar(t, []ocbProbeMember{{name: "image-marker", data: []byte("image")}})
	if err := os.WriteFile(imagePath, imageTar, 0o600); err != nil {
		t.Fatal(err)
	}
	homeDir := filepath.Join(base, "home")
	if err := os.MkdirAll(filepath.Join(homeDir, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../target", filepath.Join(homeDir, "dir", "link")); err != nil {
		t.Fatal(err)
	}
	err := Write(io.Discard, WriteSpec{
		Manifest:     ocbProbeManifest("custom-home", true, homeDir),
		ImageTarPath: imagePath,
		HomeDir:      homeDir,
	})
	if err == nil || !strings.Contains(err.Error(), "dir/link is a symlink") ||
		!strings.Contains(err.Error(), "only regular files and directories") {
		t.Fatalf("home symlink was not reported clearly: %v", err)
	}
}

func TestOCBProbeDoesNotDecompressInnerPayloadProbe(t *testing.T) {
	sentinel := []byte("not-a-gzip-stream")
	data := ocbProbeBuild(t, ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), sentinel, nil, nil))
	archive := ocbProbeRead(t, data)
	info, err := archive.Probe()
	if err != nil {
		t.Fatal(err)
	}
	if info.Exports != 0 || info.Name != "dev" {
		t.Fatalf("probe failed on sentinel payload: %+v", info)
	}
}

func TestOCBAggregateEntryCapProbe(t *testing.T) {
	old := maxEntries
	maxEntries = 5
	defer func() { maxEntries = old }()

	// Inner payloads are plain gzip streams: only the outer archive carries
	// the metadata footer.
	inner := ocbProbeGzip(t, ocbProbePlainTar(t, []ocbProbeMember{
		{name: "a", data: []byte("a")},
		{name: "b", data: []byte("b")},
		{name: "c", data: []byte("c")},
	}))
	data := ocbProbeBuild(t, ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), inner, nil, nil))
	archive := ocbProbeRead(t, data)

	base := t.TempDir()
	quarantine := filepath.Join(base, "quarantine")
	if err := os.MkdirAll(quarantine, 0o700); err != nil {
		t.Fatal(err)
	}
	err := archive.Extract(quarantine, filepath.Join(base, "restored.tar"))
	if err == nil || !strings.Contains(err.Error(), "entry limit") {
		t.Fatalf("aggregate entry cap was not enforced: %v", err)
	}
}

func TestOCBPinnedMemberOrderProbe(t *testing.T) {
	cases := []struct {
		name  string
		home  []byte
		exports []byte
		want  string
	}{
		{name: "required only", want: "archive-version,manifest.json,image.tar.gz,checksums.sha256"},
		{name: "with home", home: []byte("inner"), want: "archive-version,manifest.json,image.tar.gz,home.tar.gz,checksums.sha256"},
		{name: "with exports", exports: []byte("[]"), want: "archive-version,manifest.json,exports.json,image.tar.gz,checksums.sha256"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason := "none"
			if tc.home != nil {
				reason = "custom-home"
			}
			manifestJSON := ocbProbeManifestJSON(t, reason, tc.home != nil, "")
			data := ocbProbeBuild(t, ocbProbeMembers(manifestJSON, []byte("image"), tc.home, tc.exports))
			gz, err := gzip.NewReader(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			defer gz.Close()
			tr := tar.NewReader(gz)
			var got []string
			for {
				header, err := tr.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, header.Name)
			}
			if joined := strings.Join(got, ","); joined != tc.want {
				t.Fatalf("member order = %q, want %q", joined, tc.want)
			}
		})
	}
}

func TestOCBStrictOuterRejectionProbe(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ocbProbeMember)
		want   string
	}{
		{name: "symlink", mutate: func(m *ocbProbeMember) { m.typ = tar.TypeSymlink; m.link = "outside"; m.data = nil }, want: "unsupported tar entry type"},
		{name: "hardlink", mutate: func(m *ocbProbeMember) { m.typ = tar.TypeLink; m.link = "outside"; m.data = nil }, want: "unsupported tar entry type"},
		{name: "character device", mutate: func(m *ocbProbeMember) { m.typ = tar.TypeChar; m.data = nil }, want: "unsupported tar entry type"},
		{name: "block device", mutate: func(m *ocbProbeMember) { m.typ = tar.TypeBlock; m.data = nil }, want: "unsupported tar entry type"},
		{name: "fifo", mutate: func(m *ocbProbeMember) { m.typ = tar.TypeFifo; m.data = nil }, want: "unsupported tar entry type"},
		{name: "whiteout", mutate: func(m *ocbProbeMember) { m.typ = 'D'; m.data = nil }, want: "unsupported tar entry type"},
		{name: "unknown type", mutate: func(m *ocbProbeMember) { m.typ = 'z'; m.data = nil }, want: "unsupported tar entry type"},
		{name: "absolute path", mutate: func(m *ocbProbeMember) { m.name = "/image" }, want: "absolute tar path"},
		{name: "parent path", mutate: func(m *ocbProbeMember) { m.name = "../image" }, want: "non-canonical tar path"},
		{name: "empty path", mutate: func(m *ocbProbeMember) { m.name = "" }, want: "empty tar path"},
		{name: "dot path", mutate: func(m *ocbProbeMember) { m.name = "." }, want: "invalid tar path"},
		{name: "backslash path", mutate: func(m *ocbProbeMember) { m.name = `image\bad` }, want: "backslash"},
		{name: "noncanonical path", mutate: func(m *ocbProbeMember) { m.name = "image//tar" }, want: "non-canonical tar path"},
		{name: "long path", mutate: func(m *ocbProbeMember) { m.name = strings.Repeat("a", 257) }, want: "tar path exceeds"},
		{name: "unsafe mode", mutate: func(m *ocbProbeMember) { m.mode = 0o4777 }, want: "unsafe mode"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), []byte("image"), nil, nil)
			tc.mutate(&members[2])
			members = ocbProbeRechecksum(members)
			data := ocbProbeBuild(t, members)
			_, err := Read(bytes.NewReader(data), int64(len(data)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s was not rejected with %q: %v", tc.name, tc.want, err)
			}
		})
	}
}

func TestOCBPaxGlobalHeaderProbe(t *testing.T) {
	members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), []byte("image"), nil, nil)
	var buf bytes.Buffer
	gz, err := newGzipWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	header := &tar.Header{
		Name:       "pax_global_header",
		Typeflag:   tar.TypeXGlobalHeader,
		Format:     tar.FormatPAX,
		PAXRecords: map[string]string{"comment": "forbidden"},
	}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	ocbProbeWriteTar(t, tw, members)
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	data := ocbProbeWithFooter(t, buf.Bytes())
	_, err = Read(bytes.NewReader(data), int64(len(data)))
	if err == nil || !strings.Contains(err.Error(), "PAX global") {
		t.Fatalf("PAX global header was not rejected: %v", err)
	}
}

func TestOCBChecksumGrammarProbe(t *testing.T) {
	cases := []struct {
		name   string
		mutate func([]byte) []byte
		want   string
	}{
		{name: "uppercase hex", mutate: func(data []byte) []byte {
			if data[0] == 'A' {
				data[0] = 'B'
			} else {
				data[0] = 'A'
			}
			return data
		}, want: "lowercase hex"},
		{name: "missing final newline", mutate: func(data []byte) []byte { return bytes.TrimSuffix(data, []byte("\n")) }, want: "missing final newline"},
		{name: "self cover", mutate: func(data []byte) []byte {
			return append(data, []byte(strings.Repeat("0", 64)+"  "+memberChecksums+"\n")...)
		}, want: "must not cover itself"},
		{name: "duplicate path", mutate: func(data []byte) []byte {
			first := data[:strings.Index(string(data), "\n")+1]
			return append(append([]byte{}, data...), first...)
		}, want: "duplicate checksum path"},
		{name: "extra path", mutate: func(data []byte) []byte {
			return append(data, []byte(strings.Repeat("0", 64)+"  bogus\n")...)
		}, want: "unexpected checksum path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), []byte("image"), nil, nil)
			for i := range members {
				if members[i].name == memberChecksums {
					members[i].data = tc.mutate(members[i].data)
				}
			}
			data := ocbProbeBuild(t, members)
			archive := ocbProbeRead(t, data)
			err := archive.Verify()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s was not rejected with %q: %v", tc.name, tc.want, err)
			}
		})
	}
}

func TestOCBTruncatedLayerProbe(t *testing.T) {
	newArchive := func(t *testing.T, image []byte) *Archive {
		t.Helper()
		members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), image, nil, nil)
		return ocbProbeRead(t, ocbProbeBuild(t, members))
	}
	extract := func(t *testing.T, archive *Archive) error {
		t.Helper()
		base := t.TempDir()
		quarantine := filepath.Join(base, "quarantine")
		if err := os.MkdirAll(quarantine, 0o700); err != nil {
			t.Fatal(err)
		}
		return archive.Extract(quarantine, filepath.Join(base, "restored.tar"))
	}

	for _, size := range []int64{513 << 20, 21 << 30} {
		t.Run(fmt.Sprintf("truncated %d byte layer", size), func(t *testing.T) {
			var inner bytes.Buffer
			writer := tar.NewWriter(&inner)
			if err := writer.WriteHeader(&tar.Header{Name: "layer.tar", Mode: 0o600, Size: size, Format: tar.FormatGNU}); err != nil {
				t.Fatal(err)
			}
			err := extract(t, newArchive(t, ocbProbeGzip(t, inner.Bytes())))
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("truncated image layer was not rejected: %v", err)
			}
		})
	}
}

func TestOCBPaxSparseProbe(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(ocbProbePaxSparseTar)
	if err != nil {
		t.Fatal(err)
	}
	members := ocbProbeMembers(ocbProbeManifestJSON(t, "none", false, ""), ocbProbeGzip(t, raw), nil, nil)
	archive := ocbProbeRead(t, ocbProbeBuild(t, members))
	base := t.TempDir()
	quarantine := filepath.Join(base, "quarantine")
	if err := os.MkdirAll(quarantine, 0o700); err != nil {
		t.Fatal(err)
	}
	err = archive.Extract(quarantine, filepath.Join(base, "restored.tar"))
	if err == nil || !strings.Contains(err.Error(), "sparse") {
		t.Fatalf("PAX sparse entry was not rejected: %v", err)
	}
}

func ocbProbeHomeTar(t *testing.T, dirMode int64, modTime time.Time) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz, err := newGzipWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "readonly/",
		Mode:     dirMode,
		ModTime:  modTime,
		Typeflag: tar.TypeDir,
		Format:   tar.FormatPAX,
	}); err != nil {
		t.Fatal(err)
	}
	payload := []byte("payload")
	if err := tw.WriteHeader(&tar.Header{
		Name:     "readonly/file",
		Mode:     0o644,
		ModTime:  modTime,
		Size:     int64(len(payload)),
		Typeflag: tar.TypeReg,
		Format:   tar.FormatPAX,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOCBReadOnlyHomeDirProbe(t *testing.T) {
	for _, mode := range []int64{0o500, 0o555} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			modTime := time.Unix(1_300_000_000, 123456789)
			members := ocbProbeMembers(
				ocbProbeManifestJSON(t, "custom-home", true, "/home/tester"),
				ocbProbeGzip(t, ocbProbePlainTar(t, []ocbProbeMember{{name: "image-marker", data: []byte("image")}})),
				ocbProbeHomeTar(t, mode, modTime),
				nil,
			)
			archive := ocbProbeRead(t, ocbProbeBuild(t, members))
			base := t.TempDir()
			quarantine := filepath.Join(base, "quarantine")
			if err := os.MkdirAll(quarantine, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := archive.Extract(quarantine, filepath.Join(base, "restored.tar")); err != nil {
				t.Fatalf("read-only directory round trip failed: %v", err)
			}
			dir := filepath.Join(quarantine, "readonly")
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != os.FileMode(mode) {
				t.Errorf("directory mode = %04o, want %04o", got, mode)
			}
			if !info.ModTime().Equal(modTime) {
				t.Errorf("directory mtime = %v, want %v", info.ModTime(), modTime)
			}
			fileInfo, err := os.Stat(filepath.Join(dir, "file"))
			if err != nil {
				t.Fatal(err)
			}
			if !fileInfo.ModTime().Equal(modTime) {
				t.Errorf("file mtime = %v, want %v", fileInfo.ModTime(), modTime)
			}
			data, err := os.ReadFile(filepath.Join(dir, "file"))
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != "payload" {
				t.Errorf("nested file = %q, want payload", data)
			}
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		})
	}
}
EOF
python3 - "$PAX_SPARSE_B64" >> "$tmp/zz_ocb_probe_test.go" <<'PY'
import json
import sys

print("var ocbProbePaxSparseTar = " + json.dumps(sys.argv[1]))
PY

python3 - "$ROOT_DIR/pkg/backupfmt" "$tmp/zz_ocb_probe_test.go" "$tmp/zz_read_test.go" > "$tmp/ocb-overlay.json" <<'EOF'
import json
import sys

root = sys.argv[1]
print(json.dumps({"Replace": {root + "/zz_probe_test.go": sys.argv[2], root + "/zz_read_test.go": sys.argv[3]}}))
EOF
run 'ocb archive probes' go test -overlay="$tmp/ocb-overlay.json" ./pkg/backupfmt \
    -run 'TestOCBRoundTripProbe|TestOCBMissingSourceFieldsProbe|TestOCBOuterDuplicate|TestOCBDuplicateJSONKeyProbe|TestOCBUnknownJSONFieldProbe|TestOCBChecksumCorruptionProbe|TestOCBNonCanonicalTarPathProbe|TestOCBSymlinkProbe|TestOCBHomeSymlinkWriteProbe|TestOCBProbeDoesNotDecompressInnerPayloadProbe|TestOCBAggregateEntryCapProbe|TestOCBPinnedMemberOrderProbe|TestOCBStrictOuterRejectionProbe|TestOCBPaxGlobalHeaderProbe|TestOCBChecksumGrammarProbe|TestOCBTruncatedLayerProbe|TestOCBPaxSparseProbe|TestOCBReadOnlyHomeDirProbe' -count=1

cat > "$tmp/zz_profile_probe_test.go" <<'EOF'
package backupfmt

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type profileProbeResult struct {
	data     []byte
	imageTar []byte
	homeDir  string
	exports  []ExportRecord
}

func profileProbeExportRecord() ExportRecord {
	return ExportRecord{
		Version:      Version,
		Kind:         "app",
		Path:         "/home/dev/.local/share/applications/probe.desktop",
		Source:       "probe",
		Requested:    "probe",
		OriginalName: "probe",
		ExportLabel:  "probe",
		ExportPath:   "/home/dev/.local/share/applications/probe.desktop",
		ExportedAs:   "probe",
		CreatedAt:    "2026-11-29T16:00:00Z",
		UpdatedAt:    "2026-11-29T16:00:00Z",
		Owner:        ExportOwner{Container: "dev", Manager: "podman"},
	}
}

func profileProbeManifest(profile, homeDir string, exports []ExportRecord) Manifest {
	included := homeDir != ""
	reason := "none"
	if included {
		reason = "custom-home"
	}
	return Manifest{
		Kind:      Kind,
		Profile:   profile,
		Version:   Version,
		CreatedAt: "2026-11-29T16:00:00Z",
		Source: Source{
			Name:               "dev",
			Image:              "example/image:latest",
			Manager:            "podman",
			Rootful:            false,
			Hostname:           "otter-host",
			Shell:              "bash",
			GPU:                "mesa",
			Unshare:            Unshare{},
			Home:               homeDir,
			HomeIncluded:       included,
			HomeIncludedReason: reason,
			Memory:             "2g",
			CPUThreads:         4,
			GenerateEntry:      true,
			PostInitHooks:      "informational only",
			PreInitHooks:       "informational only",
		},
		Exports: exports,
	}
}

func profileProbeWrite(t *testing.T, profile string, withHome, withExports bool) profileProbeResult {
	t.Helper()
	base := t.TempDir()

	var imageBuf bytes.Buffer
	imageWriter := tar.NewWriter(&imageBuf)
	imagePayload := []byte("image")
	if err := imageWriter.WriteHeader(&tar.Header{
		Name:     "image-marker",
		Mode:     0o600,
		Size:     int64(len(imagePayload)),
		Typeflag: tar.TypeReg,
		Format:   tar.FormatPAX,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := imageWriter.Write(imagePayload); err != nil {
		t.Fatal(err)
	}
	if err := imageWriter.Close(); err != nil {
		t.Fatal(err)
	}
	imageTar := imageBuf.Bytes()
	imagePath := filepath.Join(base, "image.tar")
	if err := os.WriteFile(imagePath, imageTar, 0o600); err != nil {
		t.Fatal(err)
	}

	homeDir := ""
	if withHome {
		homeDir = filepath.Join(base, "home")
		if err := os.MkdirAll(filepath.Join(homeDir, "nested"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(homeDir, "nested", "file"), []byte("home"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var exports []ExportRecord
	if withExports {
		exports = []ExportRecord{profileProbeExportRecord()}
	}

	var buf bytes.Buffer
	spec := WriteSpec{
		Manifest:     profileProbeManifest(profile, homeDir, exports),
		ImageTarPath: imagePath,
		HomeDir:      homeDir,
		Exports:      exports,
	}
	if err := Write(&buf, spec); err != nil {
		t.Fatalf("write %s: %v", profile, err)
	}
	return profileProbeResult{data: buf.Bytes(), imageTar: imageTar, homeDir: homeDir, exports: exports}
}

func profileProbeExpectedMembers(profile string, withHome, withExports bool) []string {
	names := []string{memberVersion, memberManifest}
	if withExports {
		names = append(names, memberExports)
	}
	names = append(names, imageMember(profile))
	if withHome {
		names = append(names, homeMember(profile))
	}
	return append(names, memberChecksums)
}

func profileProbeOuterMembers(t *testing.T, data []byte, profile string) []string {
	t.Helper()
	footer, err := readFooter(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	section := io.NewSectionReader(bytes.NewReader(data), 0, footer.payloadEnd)
	decoder, err := newPayloadReader(profile, bufio.NewReaderSize(section, streamBufferSize))
	if err != nil {
		t.Fatal(err)
	}
	defer decoder.Close()
	tarReader := tar.NewReader(decoder)
	var names []string
	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read outer member: %v", err)
		}
		names = append(names, header.Name)
	}
	return names
}

func TestProfileRoundTripProbe(t *testing.T) {
	for _, profile := range []string{ProfileOCL, ProfileOCB, ProfileOCX} {
		for _, withHome := range []bool{false, true} {
			for _, withExports := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/home=%t/exports=%t", profile, withHome, withExports), func(t *testing.T) {
					result := profileProbeWrite(t, profile, withHome, withExports)
					archive, err := Read(bytes.NewReader(result.data), int64(len(result.data)))
					if err != nil {
						t.Fatal(err)
					}
					if archive.Profile() != profile {
						t.Fatalf("profile = %q, want %q", archive.Profile(), profile)
					}
					if err := archive.Verify(); err != nil {
						t.Fatal(err)
					}
					info, err := archive.Probe()
					if err != nil {
						t.Fatal(err)
					}
					if info.Name != "dev" || info.Manager != "podman" || info.Rootful ||
						info.HomeIncluded != withHome || info.Exports != len(result.exports) {
						t.Fatalf("unexpected probe info: %+v", info)
					}
					got := strings.Join(profileProbeOuterMembers(t, result.data, profile), ",")
					want := strings.Join(profileProbeExpectedMembers(profile, withHome, withExports), ",")
					if got != want {
						t.Fatalf("member order = %q, want %q", got, want)
					}

					quarantine := t.TempDir()
					imageOut := filepath.Join(t.TempDir(), "image.tar")
					if err := archive.Extract(quarantine, imageOut); err != nil {
						t.Fatal(err)
					}
					gotImage, err := os.ReadFile(imageOut)
					if err != nil {
						t.Fatal(err)
					}
					if !bytes.Equal(gotImage, result.imageTar) {
						t.Fatal("restored image tar differs from the written image")
					}
					if withHome {
						gotHome, err := os.ReadFile(filepath.Join(quarantine, "nested", "file"))
						if err != nil {
							t.Fatal(err)
						}
						if string(gotHome) != "home" {
							t.Fatalf("restored home content mismatch: %q", gotHome)
						}
					}
				})
			}
		}
	}
}

// profileProbeGitArchive returns an uncompressed tar that starts with a PAX
// global header, as "git archive" writes. It is ordinary file data when it
// is stored inside a custom home or an engine image layer.
func profileProbeGitArchive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name:       "pax_global_header",
		Typeflag:   tar.TypeXGlobalHeader,
		Format:     tar.FormatPAX,
		PAXRecords: map[string]string{"comment": "0123456789abcdef0123456789abcdef01234567"},
	}); err != nil {
		t.Fatal(err)
	}
	body := []byte("nested\n")
	if err := tw.WriteHeader(&tar.Header{Name: "src/README", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProfileNestedTarDataProbe(t *testing.T) {
	nested := profileProbeGitArchive(t)
	for _, profile := range []string{ProfileOCL, ProfileOCB, ProfileOCX} {
		t.Run(profile, func(t *testing.T) {
			staging := t.TempDir()
			homeDir := filepath.Join(staging, "home")
			if err := os.MkdirAll(homeDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(homeDir, "source.tar"), nested, 0o644); err != nil {
				t.Fatal(err)
			}
			var image bytes.Buffer
			tw := tar.NewWriter(&image)
			if err := tw.WriteHeader(&tar.Header{Name: "blobs/sha256/layer", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(nested))}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(nested); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			imagePath := filepath.Join(staging, "image.tar")
			if err := os.WriteFile(imagePath, image.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := Write(&buf, WriteSpec{
				Manifest:     profileProbeManifest(profile, homeDir, nil),
				ImageTarPath: imagePath,
				HomeDir:      homeDir,
				TempDir:      staging,
			}); err != nil {
				t.Fatalf("write archive holding a nested tar: %v", err)
			}
			archive, err := Read(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
			if err != nil {
				t.Fatal(err)
			}
			if err := archive.Verify(); err != nil {
				t.Fatalf("verify archive holding a nested tar: %v", err)
			}
			quarantine := t.TempDir()
			imageOut := filepath.Join(t.TempDir(), "image.tar")
			if err := archive.Extract(quarantine, imageOut); err != nil {
				t.Fatalf("extract archive holding a nested tar: %v", err)
			}
			if got, err := os.ReadFile(filepath.Join(quarantine, "source.tar")); err != nil || !bytes.Equal(got, nested) {
				t.Fatalf("nested tar in home was not restored verbatim: %v", err)
			}
			if got, err := os.ReadFile(imageOut); err != nil || !bytes.Equal(got, image.Bytes()) {
				t.Fatalf("image tar was not restored verbatim: %v", err)
			}

			// A global header in the engine's own tar stream is still refused.
			if err := os.WriteFile(imagePath, nested, 0o600); err != nil {
				t.Fatal(err)
			}
			err = Write(&bytes.Buffer{}, WriteSpec{
				Manifest:     profileProbeManifest(profile, "", nil),
				ImageTarPath: imagePath,
				TempDir:      staging,
			})
			if err == nil || !strings.Contains(err.Error(), "PAX global") {
				t.Fatalf("image tar global header was not rejected: %v", err)
			}
		})
	}
}

func TestProfileWriteTempDirProbe(t *testing.T) {
	// Encoded payloads must be staged in spec.TempDir, never in TMPDIR, and
	// removed once the archive is assembled.
	source := profileProbeWrite(t, ProfileOCB, true, false)
	staging := t.TempDir()
	imagePath := filepath.Join(staging, "image.tar")
	if err := os.WriteFile(imagePath, source.imageTar, 0o600); err != nil {
		t.Fatal(err)
	}
	payloads := filepath.Join(staging, "payloads")
	if err := os.Mkdir(payloads, 0o700); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(staging, "blocked")
	if err := os.Mkdir(blocked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", blocked)
	var buf bytes.Buffer
	if err := Write(&buf, WriteSpec{
		Manifest:     profileProbeManifest(ProfileOCB, source.homeDir, nil),
		ImageTarPath: imagePath,
		HomeDir:      source.homeDir,
		TempDir:      payloads,
	}); err != nil {
		t.Fatalf("write with TempDir: %v", err)
	}
	if entries, err := os.ReadDir(payloads); err != nil || len(entries) != 0 {
		t.Fatalf("payload temp files were not removed: %v %v", entries, err)
	}
	missing := filepath.Join(staging, "missing")
	err := Write(&bytes.Buffer{}, WriteSpec{
		Manifest:     profileProbeManifest(ProfileOCB, "", nil),
		ImageTarPath: imagePath,
		TempDir:      missing,
	})
	if err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("write did not stage in TempDir: %v", err)
	}
}

func TestProfileHighlyCompressibleHomeProbe(t *testing.T) {
	for _, profile := range []string{ProfileOCL, ProfileOCB, ProfileOCX} {
		t.Run(profile, func(t *testing.T) {
			result := profileProbeWrite(t, profile, true, false)
			payload := make([]byte, 2 << 20)
			if err := os.WriteFile(filepath.Join(result.homeDir, "compressible"), payload, 0o600); err != nil {
				t.Fatal(err)
			}
			imagePath := filepath.Join(t.TempDir(), "source.tar")
			if err := os.WriteFile(imagePath, result.imageTar, 0o600); err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			if err := Write(&buf, WriteSpec{
				Manifest: profileProbeManifest(profile, result.homeDir, nil),
				ImageTarPath: imagePath,
				HomeDir: result.homeDir,
			}); err != nil {
				t.Fatal(err)
			}
			archive, err := Read(bytes.NewReader(buf.Bytes()), 0)
			if err != nil {
				t.Fatal(err)
			}
			out := t.TempDir()
			imageOut := filepath.Join(t.TempDir(), "image.tar")
			if err := archive.Extract(out, imageOut); err != nil {
				t.Fatal(err)
			}
			actual, err := os.ReadFile(filepath.Join(out, "compressible"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(actual, payload) {
				t.Fatal("restored highly compressible file differs from the original")
			}
			sizes := archive.RestoreStagingSizes()
			if sizes.ImageTarBytes != int64(len(result.imageTar)) || sizes.HomeFileBytes != int64(len(actual)+len("home")) {
				t.Fatalf("incorrect decoded sizes: %+v", sizes)
			}
		})
	}
}

func TestProfileMagicDetectionProbe(t *testing.T) {
	for _, profile := range []string{ProfileOCL, ProfileOCB, ProfileOCX} {
		t.Run(profile, func(t *testing.T) {
			result := profileProbeWrite(t, profile, false, false)
			footer, err := readFooter(bytes.NewReader(result.data), int64(len(result.data)))
			if err != nil {
				t.Fatal(err)
			}
			got, err := sniffProfile(bytes.NewReader(result.data), footer.payloadEnd)
			if err != nil {
				t.Fatal(err)
			}
			if got != profile {
				t.Fatalf("sniffed %q, want %q", got, profile)
			}
		})
	}

	t.Run("non-pinned gzip header", func(t *testing.T) {
		payload := profileProbeGzip(t, []byte("x"), 3)
		if _, err := sniffProfile(bytes.NewReader(payload), int64(len(payload))); !errors.Is(err, ErrMagic) {
			t.Fatalf("non-pinned gzip header was not rejected: %v", err)
		}
	})
	t.Run("pinned gzip header", func(t *testing.T) {
		payload := profileProbeGzip(t, []byte("x"), 255)
		got, err := sniffProfile(bytes.NewReader(payload), int64(len(payload)))
		if err != nil {
			t.Fatal(err)
		}
		if got != ProfileOCB {
			t.Fatalf("sniffed %q, want %q", got, ProfileOCB)
		}
	})
}

func profileProbeGzip(t *testing.T, data []byte, osByte byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	writer.Header = gzip.Header{OS: osByte}
	if _, err := writer.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func profileProbeZstdHead(descriptor byte, tail []byte) []byte {
	head := make([]byte, 0, 4+1+len(tail))
	head = append(head, 0x28, 0xb5, 0x2f, 0xfd, descriptor)
	head = append(head, tail...)
	for len(head) < zstdMaxFrameHeader {
		head = append(head, 0)
	}
	return head
}

func TestProfileZstdHeaderRejectionProbe(t *testing.T) {
	bigFCS := make([]byte, 8)
	binary.LittleEndian.PutUint64(bigFCS, 1<<63)
	cases := []struct {
		name string
		head []byte
		want string
	}{
		{name: "window above pinned maximum", head: profileProbeZstdHead(0x04, []byte{0x98}), want: "window"},
		{name: "missing checksum", head: profileProbeZstdHead(0x00, []byte{0x00}), want: "checksum"},
		{name: "reserved bit", head: profileProbeZstdHead(0x14, []byte{0x00}), want: "reserved"},
		{name: "dictionary", head: profileProbeZstdHead(0x05, []byte{0x00}), want: "dictionaries"},
		{name: "huge content size", head: profileProbeZstdHead(0xC4, append([]byte{0x00}, bigFCS...)), want: "content size"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := inspectZstdFrameHeader(tc.head); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s was not rejected with %q: %v", tc.name, tc.want, err)
			}
		})
	}
}

func TestProfileZstdRLERoundTripProbe(t *testing.T) {
	payload := bytes.Repeat([]byte{'a'}, 8<<20)
	var encoded bytes.Buffer
	writer, err := newZstdWriter(&encoded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	header, err := inspectZstdFrameHeader(encoded.Bytes()[:zstdMaxFrameHeader])
	if err != nil {
		t.Fatal(err)
	}
	position := header.length
	sawRLE := false
	for {
		block := uint32(encoded.Bytes()[position]) | uint32(encoded.Bytes()[position+1])<<8 | uint32(encoded.Bytes()[position+2])<<16
		last := block&1 != 0
		blockType := (block >> 1) & 3
		size := int(block >> 3)
		switch blockType {
		case 0, 2:
			position += 3 + size
		case 1:
			sawRLE = true
			position += 3 + 1
		default:
			t.Fatal("reserved block type in encoder output")
		}
		if last {
			break
		}
	}
	if !sawRLE {
		t.Fatal("encoder did not produce an RLE block to exercise")
	}

	buffered := bufio.NewReader(bytes.NewReader(encoded.Bytes()))
	decoder, err := newPayloadReader(ProfileOCX, buffered)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(decoder)
	if err != nil {
		t.Fatal(err)
	}
	if err := decoder.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(decoded, payload) {
		t.Fatalf("decoded %d bytes, want %d", len(decoded), len(payload))
	}
	if _, err := buffered.Peek(1); !errors.Is(err, io.EOF) {
		t.Fatalf("zstd reader left trailing bytes: %v", err)
	}
}

func TestProfileStreamTrailingProbe(t *testing.T) {
	payload := []byte("stream payload")
	t.Run("zstd", func(t *testing.T) {
		var encoded bytes.Buffer
		writer, err := newZstdWriter(&encoded)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(payload); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		trailing := append(append([]byte{}, encoded.Bytes()...), 'x')
		buffered := bufio.NewReader(bytes.NewReader(trailing))
		decoder, err := newPayloadReader(ProfileOCX, buffered)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(decoder)
		if err != nil {
			t.Fatal(err)
		}
		if err := decoder.Close(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(decoded, payload) {
			t.Fatalf("decoded %q", decoded)
		}
		if n, _ := buffered.Peek(1); len(n) != 1 {
			t.Fatal("zstd concatenated/trailing bytes were not left detectable")
		}
	})
	t.Run("gzip", func(t *testing.T) {
		trailing := append(profileProbeGzip(t, payload, 255), 'x')
		buffered := bufio.NewReader(bytes.NewReader(trailing))
		decoder, err := newPayloadReader(ProfileOCB, buffered)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := io.ReadAll(decoder)
		if err != nil {
			t.Fatal(err)
		}
		if err := decoder.Close(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(decoded, payload) {
			t.Fatalf("decoded %q", decoded)
		}
		if n, _ := buffered.Peek(1); len(n) != 1 {
			t.Fatal("gzip multistream/trailing bytes were not left detectable")
		}
	})
}

func profileProbeRewriteFooter(t *testing.T, payload []byte, meta footerMetadata) []byte {
	t.Helper()
	digest := sha256.Sum256(payload)
	var out bytes.Buffer
	out.Write(payload)
	if err := writeFooter(&out, meta, digest[:]); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestProfileArchiveTrailingProbe(t *testing.T) {
	for _, profile := range []string{ProfileOCL, ProfileOCB, ProfileOCX} {
		t.Run(profile, func(t *testing.T) {
			result := profileProbeWrite(t, profile, false, false)
			footer, err := readFooter(bytes.NewReader(result.data), int64(len(result.data)))
			if err != nil {
				t.Fatal(err)
			}
			payload := append(append([]byte{}, result.data[:footer.payloadEnd]...), bytes.Repeat([]byte{'x'}, tarBlockSize)...)
			data := profileProbeRewriteFooter(t, payload, footer.meta)
			archive, err := Read(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatalf("header pass should stop before trailing payload bytes: %v", err)
			}
			if err := archive.Verify(); err == nil || !strings.Contains(err.Error(), "trailing") {
				t.Fatalf("trailing payload bytes were not rejected: %v", err)
			}
		})
	}
}

func TestProfilePayloadCorruptionProbe(t *testing.T) {
	for _, profile := range []string{ProfileOCL, ProfileOCB, ProfileOCX} {
		t.Run(profile+"/footer digest", func(t *testing.T) {
			result := profileProbeWrite(t, profile, false, false)
			corrupt := append([]byte{}, result.data...)
			digestAt := len(corrupt) - footerTrailerLen + footerDigestLen
			corrupt[digestAt] ^= 0xff
			archive, err := Read(bytes.NewReader(corrupt), int64(len(corrupt)))
			if err != nil {
				t.Fatalf("header pass must not enforce the payload digest: %v", err)
			}
			if err := archive.Verify(); !errors.Is(err, ErrPayloadDigest) {
				t.Fatalf("footer payload digest corruption was not rejected: %v", err)
			}
		})
		t.Run(profile+"/encoded byte", func(t *testing.T) {
			result := profileProbeWrite(t, profile, false, false)
			footer, err := readFooter(bytes.NewReader(result.data), int64(len(result.data)))
			if err != nil {
				t.Fatal(err)
			}
			corrupt := append([]byte{}, result.data...)
			corrupt[footer.payloadEnd-1] ^= 0xff
			archive, err := Read(bytes.NewReader(corrupt), int64(len(corrupt)))
			if err == nil {
				err = archive.Verify()
			}
			if err == nil {
				t.Fatal("encoded payload corruption was not detected")
			}
		})
	}
}

func profileProbeTarOctal(field []byte) int64 {
	text := strings.TrimRight(string(field), "\x00 ")
	if text == "" {
		return 0
	}
	var value int64
	for _, c := range []byte(text) {
		if c < '0' || c > '7' {
			return -1
		}
		value = value*8 + int64(c-'0')
	}
	return value
}

func profileProbeFindOuterMember(t *testing.T, payload []byte, name string) (int, int64) {
	t.Helper()
	offset := 0
	for offset+tarBlockSize <= len(payload) {
		block := payload[offset : offset+tarBlockSize]
		empty := true
		for _, value := range block {
			if value != 0 {
				empty = false
				break
			}
		}
		if empty {
			break
		}
		memberName := string(bytes.TrimRight(block[0:100], "\x00"))
		size := profileProbeTarOctal(block[124:136])
		if size < 0 {
			t.Fatalf("invalid tar size for %q", memberName)
		}
		dataStart := offset + tarBlockSize
		if memberName == name {
			return dataStart, size
		}
		offset = dataStart + int((size+tarBlockSize-1)/tarBlockSize)*tarBlockSize
	}
	t.Fatalf("outer member %q not found", name)
	return 0, 0
}

func profileProbeReplaceOuterMember(t *testing.T, payload []byte, name string, old, replacement []byte) {
	t.Helper()
	if len(old) != len(replacement) {
		t.Fatal("probe replacement must preserve length")
	}
	start, size := profileProbeFindOuterMember(t, payload, name)
	data := payload[start : start+int(size)]
	index := bytes.Index(data, old)
	if index < 0 {
		t.Fatalf("probe text not found in %s", name)
	}
	copy(data[index:], replacement)
}

func TestProfileRawMemberChecksumProbe(t *testing.T) {
	result := profileProbeWrite(t, ProfileOCL, false, false)
	footer, err := readFooter(bytes.NewReader(result.data), int64(len(result.data)))
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte{}, result.data[:footer.payloadEnd]...)
	start, size := profileProbeFindOuterMember(t, payload, imageMember(ProfileOCL))
	if size == 0 {
		t.Fatal("image member is empty")
	}
	payload[start] ^= 0xff
	data := profileProbeRewriteFooter(t, payload, footer.meta)
	archive, err := Read(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("header pass should not read image payload bytes: %v", err)
	}
	if err := archive.Verify(); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("raw member corruption was not rejected as a checksum mismatch: %v", err)
	}
}

func profileProbeRewriteFooterJSON(t *testing.T, data []byte, mutate func([]byte) []byte) []byte {
	t.Helper()
	footer, err := readFooter(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	metaStart := footer.payloadEnd
	metaEnd := int64(len(data) - footerTrailerLen)
	original := data[metaStart:metaEnd]
	metaJSON := mutate(append([]byte{}, original...))
	if bytes.Equal(metaJSON, original) {
		t.Fatal("footer mutation changed nothing")
	}
	metaDigest := sha256.Sum256(metaJSON)
	var out bytes.Buffer
	out.Write(data[:footer.payloadEnd])
	out.Write(metaJSON)
	out.Write(metaDigest[:])
	out.Write(footer.payloadSHA[:])
	var length [footerLenLen]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(metaJSON))) //nolint:gosec // footer metadata is bounded
	out.Write(length[:])
	out.WriteString(footerMagic)
	return out.Bytes()
}

func TestProfileAgreementProbe(t *testing.T) {
	profiles := []string{ProfileOCL, ProfileOCB, ProfileOCX}
	for i, profile := range profiles {
		t.Run("footer/"+profile, func(t *testing.T) {
			result := profileProbeWrite(t, profile, false, false)
			footer, err := readFooter(bytes.NewReader(result.data), int64(len(result.data)))
			if err != nil {
				t.Fatal(err)
			}
			meta := footer.meta
			meta.Profile = profiles[(i+1)%len(profiles)]
			data := profileProbeRewriteFooter(t, result.data[:footer.payloadEnd], meta)
			if _, err := Read(bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrProfileDisagreement) {
				t.Fatalf("footer profile disagreement was not rejected: %v", err)
			}
		})
	}

	t.Run("manifest/ocl", func(t *testing.T) {
		result := profileProbeWrite(t, ProfileOCL, false, false)
		footer, err := readFooter(bytes.NewReader(result.data), int64(len(result.data)))
		if err != nil {
			t.Fatal(err)
		}
		payload := append([]byte{}, result.data[:footer.payloadEnd]...)
		profileProbeReplaceOuterMember(t, payload, memberManifest, []byte(`"profile":"ocl"`), []byte(`"profile":"ocb"`))
		data := profileProbeRewriteFooter(t, payload, footer.meta)
		if _, err := Read(bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrProfileDisagreement) {
			t.Fatalf("manifest profile disagreement was not rejected: %v", err)
		}
	})
}

func TestProfileFooterAuthorityProbe(t *testing.T) {
	result := profileProbeWrite(t, ProfileOCB, false, false)

	t.Run("kind", func(t *testing.T) {
		data := profileProbeRewriteFooterJSON(t, result.data, func(meta []byte) []byte {
			return bytes.Replace(meta, []byte("otter-image-backup"), []byte("other-image-backup"), 1)
		})
		if _, err := Read(bytes.NewReader(data), int64(len(data))); err == nil || !strings.Contains(err.Error(), "invalid kind") {
			t.Fatalf("footer kind mismatch was not rejected: %v", err)
		}
	})
	t.Run("version", func(t *testing.T) {
		data := profileProbeRewriteFooterJSON(t, result.data, func(meta []byte) []byte {
			return bytes.Replace(meta, []byte(`"version":1`), []byte(`"version":2`), 1)
		})
		if _, err := Read(bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrVersion) {
			t.Fatalf("footer version mismatch was not rejected: %v", err)
		}
	})
}
EOF

python3 - "$ROOT_DIR/pkg/backupfmt" "$tmp/zz_profile_probe_test.go" "$tmp/zz_read_test.go" > "$tmp/profile-overlay.json" <<'EOF'
import json
import sys

root = sys.argv[1]
print(json.dumps({"Replace": {root + "/zz_probe_test.go": sys.argv[2], root + "/zz_read_test.go": sys.argv[3]}}))
EOF
run 'profile archive probes' go test -overlay="$tmp/profile-overlay.json" ./pkg/backupfmt \
    -run '^TestProfile' -count=1

cat > "$tmp/zz_image_stream_probe_test.go" <<'EOF'
package providers_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"syscall"
	"time"

	"github.com/reynard-linux/otter/pkg/commands"
	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/containermanager/providers"
	"github.com/reynard-linux/otter/pkg/ui"
)

func unsetRegistryPropertiesFile(t *testing.T) {
	t.Helper()
	const key = "OTTER_REGISTRY_PROPERTIES_FILE"
	previous, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, previous)
			return
		}
		_ = os.Unsetenv(key)
	})
}

func TestImageStreamAndNoFetchProbe(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	scripts := filepath.Join(base, "scripts")
	bin := filepath.Join(base, "bin")
	for _, dir := range []string{home, scripts, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")
	unsetRegistryPropertiesFile(t)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	engine := `#!/bin/sh
printf '%s\n' "$*" >> "$PROBE_ENGINE_LOG"
case "$1" in
  container)
    exit 1
    ;;
  image)
    case "$2" in
      ls)
        n=0
        if [ -f "$PROBE_LS_STATE" ]; then
          n=$(cat "$PROBE_LS_STATE")
        fi
        n=$((n + 1))
        printf '%s' "$n" > "$PROBE_LS_STATE"
        if [ "$n" -ge 2 ]; then
          printf '[{"ID":"newid","RepoTags":["otter-backup:image"],"Labels":{}}]\n'
        else
          printf '[]\n'
        fi
        ;;
      *)
        printf 'unexpected image call: %s\n' "$*" >&2
        exit 1
        ;;
    esac
    ;;
  save)
    printf 'TARSTREAM'
    case "$*" in
      *full-destination*) exec sleep 30 ;;
    esac
    ;;
  load)
    cat > "$PROBE_LOAD_STDIN"
    if [ "$(cat "$PROBE_LS_STATE")" -ge 3 ]; then
      printf 'Loaded image: docker.io/library/otter-backup:image\n'
    fi
    ;;
  tag|create)
    ;;
  pull)
    printf 'unexpected pull: %s\n' "$*" >&2
    exit 1
    ;;
  *)
    ;;
esac
exit 0
`
	sudo := `#!/bin/sh
printf 'sudo %s\n' "$*" >> "$PROBE_ENGINE_LOG"
exec "$@"
`
	for _, name := range []string{"podman", "docker", "nerdctl"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(engine), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sudoPath := filepath.Join(bin, "probe-sudo")
	if err := os.WriteFile(sudoPath, []byte(sudo), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		manager containermanager.ContainerManager
	}{
		{name: "podman", manager: providers.NewPodman(true, sudoPath)},
		{name: "docker", manager: providers.NewDocker(true, sudoPath)},
		{name: "nerdctl", manager: providers.NewNerdctl(true, sudoPath)},
	}
	for _, tc := range cases {
		log := filepath.Join(base, tc.name+".argv")
		state := filepath.Join(base, tc.name+".ls-state")
		stdin := filepath.Join(base, tc.name+".stdin")
		t.Setenv("PROBE_ENGINE_LOG", log)
		t.Setenv("PROBE_LS_STATE", state)
		t.Setenv("PROBE_LOAD_STDIN", stdin)

		archive := filepath.Join(base, tc.name+".tar")
		if err := tc.manager.SaveImage(context.Background(), "otter-backup:image", archive); err != nil {
			t.Fatalf("%s SaveImage: %v", tc.name, err)
		}
		data, err := os.ReadFile(archive)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "TARSTREAM" {
			t.Errorf("%s saved %q", tc.name, data)
		}
		if err := tc.manager.LoadImage(context.Background(), archive, "scratch:1"); err != nil {
			t.Fatalf("%s LoadImage: %v", tc.name, err)
		}
		if err := tc.manager.LoadImage(context.Background(), archive, "scratch:2"); err != nil {
			t.Fatalf("%s repeated LoadImage: %v", tc.name, err)
		}
		loaded, err := os.ReadFile(stdin)
		if err != nil {
			t.Fatal(err)
		}
		if string(loaded) != "TARSTREAM" {
			t.Errorf("%s loaded %q", tc.name, loaded)
		}
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		saveArgs := "save otter-backup:image"
		if tc.name == "podman" {
			saveArgs = "save --format oci-archive otter-backup:image"
		}
		tagArgs := "tag newid"
		if tc.name == "nerdctl" {
			tagArgs = "tag -- otter-backup:image"
		}
		for _, want := range []string{
			"sudo " + filepath.Join(bin, tc.name) + " " + saveArgs,
			"sudo " + filepath.Join(bin, tc.name) + " load",
			"sudo " + filepath.Join(bin, tc.name) + " " + tagArgs + " scratch:1",
			"sudo " + filepath.Join(bin, tc.name) + " " + tagArgs + " scratch:2",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s log missing %q: %s", tc.name, want, text)
			}
		}
		if tc.name != "nerdctl" && strings.Contains(text, " tag otter-backup:image") {
			t.Errorf("%s used an archive reference instead of the loaded ID: %s", tc.name, text)
		}
		// The first load introduces the archived name and must drop it; the
		// second finds it already present and must leave it alone. Podman
		// must untag: its rmi --force also deletes containers using the image.
		untag := "rmi --force otter-backup:image"
		if tc.name == "podman" {
			untag = "untag otter-backup:image otter-backup:image"
		}
		dropName := "sudo " + filepath.Join(bin, tc.name) + " " + untag
		if got := strings.Count(text, dropName+"\n"); got != 1 {
			t.Errorf("%s dropped the archived image name %d times, want 1: %s", tc.name, got, text)
		}
		if strings.Contains(text, "rmi --force scratch:") || strings.Contains(text, "untag scratch:") {
			t.Errorf("%s released the scratch tag after a successful load: %s", tc.name, text)
		}
	}

	saveCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	manager := providers.NewPodman(true, sudoPath)
	if err := manager.SaveImage(saveCtx, "full-destination", "/dev/full"); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("save to full destination should cancel the engine and preserve ENOSPC: %v", err)
	}

	createLog := filepath.Join(base, "create.argv")
	t.Setenv("PROBE_ENGINE_LOG", createLog)
	cfg := &config.Values{ScriptsDir: scripts}
	createManager := providers.NewPodman(false, "")
	cmd := commands.NewCreateCommand(cfg, createManager, ui.NewDevNullProgress())
	if _, err := cmd.Execute(context.Background(), commands.CreateOptions{
		ContainerName:  "restored",
		ContainerImage: "scratch:1",
		ContainerShell: "bash",
		GPU:            "mesa",
		NoFetch:        true,
		JSON:           true,
	}); err != nil {
		t.Fatalf("no-fetch create: %v", err)
	}
	raw, err := os.ReadFile(createLog)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "pull") || strings.Contains(text, "image inspect") {
		t.Errorf("no-fetch create queried registry: %s", text)
	}
	createCalled := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "create ") {
			createCalled = true
			break
		}
	}
	if !createCalled {
		t.Errorf("no-fetch create did not call create: %s", text)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/providers/zz_image_stream_probe_test.go" "$tmp/zz_image_stream_probe_test.go" > "$tmp/image-stream-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'image stream and no-fetch create probe' go test -overlay="$tmp/image-stream-overlay.json" ./pkg/containermanager/providers \
    -run TestImageStreamAndNoFetchProbe -count=1

cat > "$tmp/zz_restore_plan_probe_test.go" <<'EOF'
package commands_test

import (
	"archive/tar"
	"bytes"
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/reynard-linux/otter/pkg/backupfmt"
	"github.com/reynard-linux/otter/pkg/commands"
)

func unsetRegistryPropertiesFile(t *testing.T) {
	t.Helper()
	const key = "OTTER_REGISTRY_PROPERTIES_FILE"
	previous, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, previous)
			return
		}
		_ = os.Unsetenv(key)
	})
}

func TestRestorePlanDoesNoPayloadWorkProbe(t *testing.T) {
	base := t.TempDir()
	manifest := backupfmt.Manifest{
		Kind:      backupfmt.Kind,
		Profile:   backupfmt.ProfileOCB,
		Version:   backupfmt.Version,
		CreatedAt: "2026-11-29T16:00:00Z",
		Source: backupfmt.Source{
			Name: "dev", Image: "example/image:latest", Manager: "podman",
			Hostname: "host", Shell: "bash", Memory: "2g", CPUThreads: 1,
			HomeIncludedReason: "none",
		},
		Locked:  false,
		Exports: []backupfmt.ExportRecord{},
	}

	imagePath := filepath.Join(base, "image.tar")
	imageFile, err := os.Create(imagePath)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(imageFile)
	payload := make([]byte, 1<<20)
	rand.New(rand.NewSource(1)).Read(payload) //nolint:errcheck // deterministic probe data
	header := &tar.Header{Name: "marker", Mode: 0o600, Size: int64(len(payload)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := imageFile.Close(); err != nil {
		t.Fatal(err)
	}

	var raw bytes.Buffer
	if err := backupfmt.Write(&raw, backupfmt.WriteSpec{Manifest: manifest, ImageTarPath: imagePath}); err != nil {
		t.Fatal(err)
	}
	// Corrupt a payload byte well past the header region. A plan must never read
	// it, so the plan still succeeds and leaves the host untouched.
	damaged := append([]byte{}, raw.Bytes()...)
	damaged[len(damaged)*3/5] ^= 0xff
	archivePath := filepath.Join(base, "plan.ocb")
	if err := os.WriteFile(archivePath, damaged, 0o600); err != nil {
		t.Fatal(err)
	}

	planDir := filepath.Join(base, "tmp")
	if err := os.MkdirAll(planDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", planDir)
	envelope, err := commands.PlanRestore(context.Background(), commands.RestoreOptions{
		Archive: archivePath,
		Manager: "autodetect",
	})
	if err != nil {
		t.Fatalf("plan restore: %v", err)
	}
	if !envelope.OK || len(envelope.Results) != 1 || envelope.Results[0].Status != commands.ActionWouldChange {
		t.Fatalf("unexpected restore plan: %+v", envelope)
	}

	result, err := commands.NewRestoreCommand(nil, nil).Execute(context.Background(), commands.RestoreOptions{
		Archive: archivePath,
		Manager: "autodetect",
		NoApply: true,
	})
	if err != nil {
		t.Fatalf("execute restore plan: %v", err)
	}
	executed := result.Envelope()
	if !executed.DryRun || !executed.OK || len(executed.Results) != 1 ||
		executed.Results[0].Status != commands.ActionWouldChange {
		t.Fatalf("unexpected restore command plan: %+v", executed)
	}

	mismatch, err := commands.PlanRestore(context.Background(), commands.RestoreOptions{
		Archive: archivePath,
		Manager: "docker",
	})
	if err != nil {
		t.Fatalf("plan restore mismatch: %v", err)
	}
	if mismatch.OK || len(mismatch.Results) != 1 ||
		mismatch.Results[0].Status != commands.ActionFailed ||
		mismatch.Results[0].StatusCode != commands.StatusCodeUnsupportedArchive {
		t.Fatalf("concrete manager mismatch was not rejected: %+v", mismatch)
	}
	entries, err := os.ReadDir(planDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("plan created temp files: %v", entries)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_restore_plan_probe_test.go" "$tmp/zz_restore_plan_probe_test.go" > "$tmp/restore-plan-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'restore plan payload-scope probe' go test -overlay="$tmp/restore-plan-overlay.json" ./pkg/commands \
    -run TestRestorePlanDoesNoPayloadWorkProbe -count=1

cat > "$tmp/zz_restore_behavior_probe_test.go" <<'EOF'
package commands

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/backupfmt"
	"github.com/reynard-linux/otter/pkg/hoststate"
)

func unsetRegistryPropertiesFile(t *testing.T) {
	t.Helper()
	const key = "OTTER_REGISTRY_PROPERTIES_FILE"
	previous, existed := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv(key, previous)
			return
		}
		_ = os.Unsetenv(key)
	})
}

const (
	restoreProbeArchivedBytes   = "ARCHIVED-BYTES"
	restoreProbeRegeneratedText = "REGENERATED-BYTES"
)

func restoreProbeEnv(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	configDir := filepath.Join(base, "config")
	for _, dir := range []string{home, configDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")
	t.Setenv("XDG_CONFIG_HOME", configDir)
	unsetRegistryPropertiesFile(t)
	return base, home
}

func restoreProbeManifest() backupfmt.Manifest {
	return backupfmt.Manifest{
		Kind:      backupfmt.Kind,
		Profile:   backupfmt.ProfileOCB,
		Version:   backupfmt.Version,
		CreatedAt: "2026-11-29T16:00:00Z",
		Source: backupfmt.Source{
			Name:               "dev",
			Image:              "example/image:latest",
			Manager:            "podman",
			Hostname:           "probe-host",
			Shell:              "bash",
			Memory:             "2g",
			CPUThreads:         2,
			HomeIncludedReason: "none",
		},
		Exports: []backupfmt.ExportRecord{},
	}
}

func restoreProbeImageTar(t *testing.T, base string) string {
	t.Helper()
	dir, err := os.MkdirTemp(base, "image-tar-*")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "image.tar")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(file)
	payload := []byte("image")
	header := &tar.Header{Name: "marker", Mode: 0o600, Size: int64(len(payload)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
	if err := tw.WriteHeader(header); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func restoreProbeArchive(
	t *testing.T,
	base string,
	mutate func(*backupfmt.Manifest),
	homeDir string,
	exports []backupfmt.ExportRecord,
) string {
	t.Helper()
	dir, err := os.MkdirTemp(base, "archive-*")
	if err != nil {
		t.Fatal(err)
	}
	manifest := restoreProbeManifest()
	if mutate != nil {
		mutate(&manifest)
	}
	var archive bytes.Buffer
	if err := backupfmt.Write(&archive, backupfmt.WriteSpec{
		Manifest:     manifest,
		ImageTarPath: restoreProbeImageTar(t, dir),
		HomeDir:      homeDir,
		Exports:      exports,
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "backup.ocb")
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func restoreProbeAppExport(path string) backupfmt.ExportRecord {
	return backupfmt.ExportRecord{
		Version:     backupfmt.Version,
		Kind:        "app",
		Path:        filepath.ToSlash(path),
		Source:      "/usr/bin/probe",
		Requested:   "probe.desktop",
		ExportLabel: "probe",
		ExportPath:  filepath.ToSlash(filepath.Dir(path)),
		ExportedAs:  "probe",
		CreatedAt:   "2026-11-29T16:00:00Z",
		UpdatedAt:   "2026-11-29T16:00:00Z",
		Owner:       backupfmt.ExportOwner{Container: "dev", Manager: "podman"},
	}
}

func restoreProbeBinaryExport(path, source string) backupfmt.ExportRecord {
	return backupfmt.ExportRecord{
		Version:     backupfmt.Version,
		Kind:        "binary",
		Path:        filepath.ToSlash(path),
		Source:      filepath.ToSlash(source),
		Requested:   "probe",
		ExportPath:  filepath.ToSlash(filepath.Dir(path)),
		ExportedAs:  "probe",
		CreatedAt:   "2026-11-29T16:00:00Z",
		UpdatedAt:   "2026-11-29T16:00:00Z",
		Owner:       backupfmt.ExportOwner{Container: "dev", Manager: "podman"},
	}
}

type restoreProbeLoad struct {
	archivePath string
	targetTag   string
}

type restoreProbeCopy struct {
	source string
	dest   string
}

type restoreProbeManager struct {
	containermanager.ContainerManager

	name       string
	exists     map[string]bool
	inspect    *containermanager.InspectResult
	inspectErr error
	failEnter     bool
	writeBytes    bool
	failRemoveImage bool
	untagged        []string
	// cancelOnStart simulates Ctrl-C while the restored container starts.
	cancelOnStart context.CancelFunc

	created      []containermanager.CreateOptions
	removed      []string
	started      []string
	stopped      [][]string
	loaded       []restoreProbeLoad
	rmis         []string
	written      []restoreProbeCopy
	deleted      []string
	entered      []containermanager.EnterOptions
	// markers holds the marker files create wrote, by container.
	markers map[string]map[string][]byte
	// refs maps image names to image IDs; images holds the containers' IDs.
	refs   map[string]string
	images map[string]string
	tags   []string
}

func (m *restoreProbeManager) Name() string { return m.name }

func (m *restoreProbeManager) NeedsHomeMapping(context.Context) (bool, error) { return false, nil }

func (m *restoreProbeManager) CheckHomeLayer(context.Context, string) error { return nil }

// WriteMarkers merges, as an engine's cp into the container does.
func (m *restoreProbeManager) WriteMarkers(_ context.Context, name string, files map[string][]byte) error {
	if m.markers == nil {
		m.markers = map[string]map[string][]byte{}
	}
	if m.markers[name] == nil {
		m.markers[name] = map[string][]byte{}
	}
	for file, data := range files {
		m.markers[name][file] = data
	}
	return nil
}

func (m *restoreProbeManager) ReadMarkers(_ context.Context, name string) (map[string][]byte, error) {
	if files, ok := m.markers[name]; ok {
		return files, nil
	}
	files, err := containermanager.Markers{OCIImage: "original/image:tag"}.Files()
	if err != nil {
		return nil, err
	}
	files["bootstrapped"] = nil
	return files, nil
}

func (m *restoreProbeManager) CloneAsRoot() containermanager.ContainerManager { return m }

func (m *restoreProbeManager) Exists(_ context.Context, name string) bool {
	return m.exists[name]
}

func (m *restoreProbeManager) InspectContainer(_ context.Context, name string) (*containermanager.InspectResult, error) {
	if m.inspectErr != nil {
		return nil, m.inspectErr
	}
	if m.inspect == nil {
		return &containermanager.InspectResult{ContainerID: name + "-id", ContainerStatus: "exited"}, nil
	}
	return m.inspect, nil
}

func (m *restoreProbeManager) FileExistsInContainer(_ context.Context, _, _ string) (bool, error) {
	return false, nil
}

func (m *restoreProbeManager) LoadImage(_ context.Context, archivePath, targetTag string) error {
	m.loaded = append(m.loaded, restoreProbeLoad{archivePath: archivePath, targetTag: targetTag})
	m.ref()[targetTag] = "restored-image-id"
	return nil
}

func (m *restoreProbeManager) ref() map[string]string {
	if m.refs == nil {
		m.refs = map[string]string{}
	}
	return m.refs
}

func (m *restoreProbeManager) TagImage(_ context.Context, src, dst string) error {
	m.tags = append(m.tags, src+" "+dst)
	id, ok := m.ref()[src]
	if !ok {
		id = src
	}
	m.ref()[dst] = id
	return nil
}

func (m *restoreProbeManager) ImageID(_ context.Context, ref string) (string, bool) {
	id, ok := m.ref()[ref]
	return id, ok
}

func (m *restoreProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	var out []containermanager.Container
	for name, exists := range m.exists {
		if exists {
			out = append(out, containermanager.Container{Name: name})
		}
	}
	return out, nil
}

func (m *restoreProbeManager) Remove(ctx context.Context, name string, _ containermanager.RmOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.removed = append(m.removed, name)
	m.exists[name] = false
	return nil
}

func (m *restoreProbeManager) Create(_ context.Context, opts containermanager.CreateOptions) error {
	m.created = append(m.created, opts)
	m.exists[opts.ContainerName] = true
	if m.images == nil {
		m.images = map[string]string{}
	}
	m.images[opts.ContainerName] = m.ref()[opts.ContainerImage]
	return nil
}

func (m *restoreProbeManager) Start(ctx context.Context, name string) error {
	m.started = append(m.started, name)
	if m.cancelOnStart != nil {
		m.cancelOnStart()
		return ctx.Err()
	}
	return nil
}

func (m *restoreProbeManager) Stop(ctx context.Context, names []string, _ bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.stopped = append(m.stopped, append([]string{}, names...))
	return nil
}

func (m *restoreProbeManager) DeleteFromContainer(_ context.Context, _, path string) error {
	m.deleted = append(m.deleted, path)
	return nil
}

func (m *restoreProbeManager) WriteToContainer(_ context.Context, _, source, dest string) error {
	m.written = append(m.written, restoreProbeCopy{source: source, dest: dest})
	return nil
}

func (m *restoreProbeManager) RemoveImage(ctx context.Context, name string, _ bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.rmis = append(m.rmis, name)
	if m.failRemoveImage {
		return errors.New("probe scratch image failure")
	}
	return nil
}

func (m *restoreProbeManager) UntagImage(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.untagged = append(m.untagged, name)
	if m.failRemoveImage {
		return errors.New("probe scratch image failure")
	}
	return nil
}

func (m *restoreProbeManager) IsSetupDone(_ context.Context, _ string) bool { return true }

func (m *restoreProbeManager) ContainerImageID(_ context.Context, name string) (string, bool) {
	if id, ok := m.images[name]; ok {
		return id, true
	}
	return "probe-image-id", true
}

func (m *restoreProbeManager) CopyFromContainer(_ context.Context, _, _, dest string) error {
	return os.WriteFile(dest, []byte("ID=probe\n"), 0o644)
}

func (m *restoreProbeManager) Enter(_ context.Context, opts containermanager.EnterOptions) error {
	m.entered = append(m.entered, opts)
	if m.writeBytes {
		dir, name := "", ""
		for _, arg := range opts.CustomCommand {
			if strings.HasPrefix(arg, "--export-path=") {
				dir = strings.TrimPrefix(arg, "--export-path=")
			}
			if strings.HasPrefix(arg, "--as=") {
				name = strings.TrimPrefix(arg, "--as=")
			}
		}
		if dir != "" && name != "" {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(restoreProbeRegeneratedText), 0o755); err != nil {
				return err
			}
		}
	}
	if m.failEnter {
		return errors.New("probe export failure")
	}
	return nil
}

func restoreProbeStoppedInspect() *containermanager.InspectResult {
	return &containermanager.InspectResult{
		ContainerID:     "probe-container-id",
		ContainerStatus: "exited",
		ContainerImage:  "original/image:tag",
		ContainerHome:   "/home/tester",
	}
}

func restoreProbeWriteLiveRecord(t *testing.T, record ExportRecord) {
	t.Helper()
	paths, err := newExportPaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.writeRecord(record); err != nil {
		t.Fatal(err)
	}
}

func restoreProbeOwnerRecords(t *testing.T, owner ExportOwner) []ExportRecord {
	t.Helper()
	paths, err := newExportPaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return paths.loadOwnerRecords(owner)
}

func TestRestoreReplaceRollbackProbe(t *testing.T) {
	base, home := restoreProbeEnv(t)
	originalHome := filepath.Join(base, "original-home")
	if err := os.MkdirAll(originalHome, 0o755); err != nil {
		t.Fatal(err)
	}
	exportPath := filepath.Join(home, ".local/share/applications/dev-probe.desktop")
	owner := ExportOwner{Container: "dev", Manager: "podman"}
	restoreProbeWriteLiveRecord(t, ExportRecord{
		Version:   1,
		Kind:      "app",
		Owner:     owner,
		Path:      exportPath,
		Source:    "/usr/bin/probe",
		CreatedAt: "2026-11-29T16:00:00Z",
		UpdatedAt: "2026-11-29T16:00:00Z",
	})

	archive := restoreProbeArchive(t, base, func(m *backupfmt.Manifest) {
		m.Source.PostInitHooks = "SENTINEL"
		m.Source.PreInitHooks = "SENTINEL"
	}, "", []backupfmt.ExportRecord{restoreProbeAppExport(exportPath)})

	inspect := restoreProbeStoppedInspect()
	inspect.ContainerHostname = "original-host"
	inspect.ContainerCustomHomeSource = originalHome
	inspect.GPU = "mesa"
	inspect.Memory = "1g"
	inspect.CPUThreads = 3
	inspect.UnshareHostFs = true
	mgr := &restoreProbeManager{
		name:      "podman",
		exists:    map[string]bool{"dev": true},
		inspect:   inspect,
		failEnter: true,
	}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", Replace: true, JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].Status != ActionFailed ||
		result.Results[0].StatusCode != StatusCodeManagerError {
		t.Fatalf("rollback restore result = %+v", result.Results)
	}
	if len(mgr.created) != 2 {
		t.Fatalf("created %d containers, want restored + original: %+v", len(mgr.created), mgr.created)
	}
	restored, original := mgr.created[0], mgr.created[1]
	if restored.ContainerImage != "localhost/otter/podman-dev:latest" {
		t.Errorf("restored image = %q, want the private image", restored.ContainerImage)
	}
	if original.ContainerImage != "original/image:tag" ||
		original.ContainerUserCustomHome != originalHome ||
		original.GPU != "mesa" || original.Memory != "1g" || original.CPUThreads != 3 ||
		!original.UnshareHostFs {
		t.Errorf("rollback did not recreate the live identity: %+v", original)
	}
	if len(mgr.removed) == 0 || mgr.removed[len(mgr.removed)-1] != "dev" {
		t.Errorf("rollback did not remove the restored container: %v", mgr.removed)
	}
	if len(mgr.rmis) == 0 {
		t.Error("rollback did not remove the scratch image")
	}
	records := restoreProbeOwnerRecords(t, owner)
	if len(records) != 1 || records[0].Path != exportPath {
		t.Errorf("replaced export record was not restored: %+v", records)
	}
	if len(mgr.entered) != 1 {
		t.Fatalf("entered %d times, want 1", len(mgr.entered))
	}
	command := strings.Join(mgr.entered[0].CustomCommand, " ")
	if !strings.Contains(command, "--app=probe.desktop") || strings.Contains(command, "SENTINEL") {
		t.Errorf("regeneration command = %q", command)
	}
}

// A restored box takes the archive's lock in its host record without being
// started, and a locked box is never replaced.
func TestRestoreLockProbe(t *testing.T) {
	base, _ := restoreProbeEnv(t)
	archive := restoreProbeArchive(t, base, func(m *backupfmt.Manifest) { m.Locked = true }, "", nil)
	mgr := &restoreProbeManager{name: "podman", exists: map[string]bool{}}
	cfg := &config.Values{ScriptsDir: filepath.Join(base, "scripts")}
	result, err := NewRestoreCommand(cfg, mgr).Execute(context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", JSON: true})
	if err != nil || result.Results[0].Status != ActionChanged {
		t.Fatalf("locked restore: %+v, %v", result, err)
	}
	if locked, err := readLockState(context.Background(), mgr, "dev"); err != nil || !locked {
		t.Errorf("restored box locked=%v (%v), want locked", locked, err)
	}
	if len(mgr.started) != 0 {
		t.Errorf("a restore without exports started the box: %v", mgr.started)
	}

	mgr = &restoreProbeManager{name: "podman", exists: map[string]bool{"dev": true}, inspect: restoreProbeStoppedInspect()}
	dir, err := machineDir(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := hoststate.Save(dir, mgr.inspect.Key("podman"), hoststate.Record{Locked: true}); err != nil {
		t.Fatal(err)
	}
	result, _ = NewRestoreCommand(cfg, mgr).Execute(context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", Replace: true, JSON: true})
	if result == nil || result.Results[0].StatusCode != StatusCodeLocked || len(mgr.removed) != 0 {
		t.Errorf("replacing a locked box: %+v, removed %v", result, mgr.removed)
	}
}

// A restore with exports starts the box to regenerate them; Ctrl-C there
// rolls the whole restore back.
func TestRestoreCancelledApplyRollbackProbe(t *testing.T) {
	base, home := restoreProbeEnv(t)
	exportPath := filepath.Join(home, ".local/bin/probe")
	sourcePath := filepath.Join(base, "archived-source")
	if err := os.WriteFile(sourcePath, []byte(restoreProbeArchivedBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := restoreProbeArchive(t, base, nil, "", []backupfmt.ExportRecord{
		restoreProbeBinaryExport(exportPath, sourcePath),
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := &restoreProbeManager{name: "podman", exists: map[string]bool{}, cancelOnStart: cancel}
	result, _ := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		ctx,
		RestoreOptions{Archive: archive, Name: "dev", JSON: true},
	)
	if result == nil || len(result.Results) != 1 || result.Results[0].Status != ActionFailed {
		t.Fatalf("cancelled restore result = %+v", result)
	}
	if code := result.Results[0].StatusCode; code == StatusCodeCleanupError {
		t.Fatalf("rollback failed after cancellation: %s", result.Results[0].Detail)
	}
	if len(mgr.removed) != 1 || mgr.removed[0] != "dev" || mgr.exists["dev"] {
		t.Errorf("cancelled restore left the restored container behind: removed=%v", mgr.removed)
	}
	if len(mgr.rmis) != 1 || !strings.HasPrefix(mgr.rmis[0], "otter-restore-") {
		t.Errorf("cancelled restore left the scratch image behind: %v", mgr.rmis)
	}
}

// backupCancelProbeManager cancels the backup while the image is saved.
type backupCancelProbeManager struct {
	*restoreProbeManager
	cancel    context.CancelFunc
	committed []string
}

func (m *backupCancelProbeManager) Commit(ctx context.Context, _ string, tag string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.committed = append(m.committed, tag)
	return nil
}

func (m *backupCancelProbeManager) SaveImage(ctx context.Context, _ string, _ string) error {
	m.cancel()
	return ctx.Err()
}

func TestBackupCancelledRemovesTemporaryTagProbe(t *testing.T) {
	base, _ := restoreProbeEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := &backupCancelProbeManager{
		restoreProbeManager: &restoreProbeManager{
			name:    "podman",
			exists:  map[string]bool{"dev": true},
			inspect: restoreProbeStoppedInspect(),
		},
		cancel: cancel,
	}
	output := filepath.Join(base, "out", "dev.ocb")
	result, err := NewBackupCommand(&config.Values{}, mgr).Execute(
		ctx,
		BackupOptions{Name: "dev", Output: output, NoHome: true, JSON: true},
	)
	if err == nil || result == nil || result.Results[0].Status != ActionFailed {
		t.Fatalf("cancelled backup result = %+v, %v", result, err)
	}
	if strings.Contains(result.Results[0].Detail, "cleanup failed") {
		t.Fatalf("backup cleanup failed after cancellation: %s", result.Results[0].Detail)
	}
	if len(mgr.committed) != 1 || len(mgr.rmis) != 1 || mgr.rmis[0] != mgr.committed[0] {
		t.Errorf("temporary tag not removed: committed=%v removed=%v", mgr.committed, mgr.rmis)
	}
	entries, _ := os.ReadDir(filepath.Dir(output))
	if len(entries) != 0 {
		t.Errorf("cancelled backup left files in the output directory: %v", entries)
	}
}

func TestBackupRefusesOutputInsideIncludedHomeProbe(t *testing.T) {
	base, _ := restoreProbeEnv(t)
	inspect := restoreProbeStoppedInspect()
	inspect.ContainerCustomHomeSource = base
	mgr := &backupCancelProbeManager{
		restoreProbeManager: &restoreProbeManager{name: "podman", exists: map[string]bool{"dev": true}, inspect: inspect},
		cancel: func() {},
	}
	outputDir := filepath.Join(base, "absent-output-dir")
	result, err := NewBackupCommand(&config.Values{}, mgr).Execute(
		context.Background(),
		BackupOptions{Name: "dev", Output: filepath.Join(outputDir, "dev.ocb"), JSON: true},
	)
	if err == nil || result == nil || result.Results[0].StatusCode != StatusCodeInvalidInput ||
		!strings.Contains(result.Results[0].Detail, "inside the custom home") {
		t.Fatalf("backup result = %+v, %v", result, err)
	}
	if len(mgr.committed) != 0 {
		t.Fatalf("container was committed: %v", mgr.committed)
	}
	if _, err := os.Stat(outputDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup touched the output directory: %v", err)
	}
}

func TestBackupRefusesNeverStartedContainerProbe(t *testing.T) {
	// The marker decides, not the status: a rootless nerdctl container
	// quick-started before its first boot reports "exited".
	for _, status := range []string{"created", "exited"} {
		base, _ := restoreProbeEnv(t)
		inspect := restoreProbeStoppedInspect()
		inspect.ContainerStatus = status
		files, err := containermanager.Markers{OCIImage: "original/image:tag"}.Files()
		if err != nil {
			t.Fatal(err)
		}
		mgr := &backupCancelProbeManager{
			restoreProbeManager: &restoreProbeManager{
				name: "podman", exists: map[string]bool{"dev": true}, inspect: inspect,
				markers: map[string]map[string][]byte{"dev": files},
			},
			cancel: func() {},
		}
		result, err := NewBackupCommand(&config.Values{}, mgr).Execute(
			context.Background(),
			BackupOptions{Name: "dev", Output: filepath.Join(base, "dev.ocb"), NoHome: true, JSON: true},
		)
		if err == nil || result == nil || result.Results[0].StatusCode != StatusCodeInvalidState ||
			!strings.Contains(result.Results[0].Detail, "never been started") {
			t.Fatalf("%s: never-started backup result = %+v, %v", status, result, err)
		}
		if len(mgr.committed) != 0 {
			t.Fatalf("%s: never-started container was committed: %v", status, mgr.committed)
		}
	}
}

func TestRestoreReplaceHomeSuccessProbe(t *testing.T) {
	base, _ := restoreProbeEnv(t)
	finalHome := filepath.Join(base, "restored-home")
	sourceHome := filepath.Join(base, "home-source")
	for _, dir := range []string{finalHome, sourceHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldMarker := filepath.Join(finalHome, "old.txt")
	if err := os.WriteFile(oldMarker, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceHome, "restored.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}

	archive := restoreProbeArchive(t, base, func(m *backupfmt.Manifest) {
		m.Source.Home = finalHome
		m.Source.HomeIncluded = true
		m.Source.HomeIncludedReason = "custom-home"
	}, sourceHome, nil)
	mgr := &restoreProbeManager{
		name:    "podman",
		exists:  map[string]bool{},
		inspect: restoreProbeStoppedInspect(),
	}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", ReplaceHome: true, JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].Status != ActionChanged {
		t.Fatalf("replace-home restore result = %+v", result.Results)
	}
	// The restored container uses the scratch image, so success may only drop
	// the name; a forced removal would take the container with it.
	if len(mgr.rmis) != 0 || len(mgr.untagged) != 1 || !strings.HasPrefix(mgr.untagged[0], "otter-restore-") {
		t.Errorf("scratch release removed %v and untagged %v, want one scratch untag", mgr.rmis, mgr.untagged)
	}
	if _, err := os.Stat(oldMarker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old home survived success: %v", err)
	}
	if _, err := os.Stat(filepath.Join(finalHome, "restored.txt")); err != nil {
		t.Errorf("restored home was not staged: %v", err)
	}
	if len(mgr.created) != 1 || mgr.created[0].ContainerUserCustomHome != finalHome {
		t.Errorf("create did not use the final home path: %+v", mgr.created)
	}
	if locked, err := readLockState(context.Background(), mgr, "dev"); err != nil || locked {
		t.Errorf("restored box locked=%v (%v), want unlocked", locked, err)
	}
}

func TestRestoreReplaceHomeScratchCleanupRollbackProbe(t *testing.T) {
	base, _ := restoreProbeEnv(t)
	finalHome := filepath.Join(base, "restored-home")
	sourceHome := filepath.Join(base, "home-source")
	for _, dir := range []string{finalHome, sourceHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldMarker := filepath.Join(finalHome, "old.txt")
	if err := os.WriteFile(oldMarker, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceHome, "restored.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	stagedMarker := filepath.Join(finalHome, "restored.txt")

	archive := restoreProbeArchive(t, base, func(m *backupfmt.Manifest) {
		m.Source.Home = finalHome
		m.Source.HomeIncluded = true
		m.Source.HomeIncludedReason = "custom-home"
	}, sourceHome, nil)
	mgr := &restoreProbeManager{
		name:            "podman",
		exists:          map[string]bool{},
		inspect:         restoreProbeStoppedInspect(),
		failRemoveImage: true,
	}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", ReplaceHome: true, JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].Status != ActionFailed {
		t.Fatalf("scratch cleanup failure result = %+v", result.Results)
	}
	imageAttempted := false
	for _, image := range mgr.untagged {
		if strings.HasPrefix(image, "otter-restore-") {
			imageAttempted = true
		}
	}
	if !imageAttempted {
		t.Errorf("scratch cleanup was not attempted: %v", mgr.untagged)
	}
	if _, err := os.Stat(oldMarker); err != nil {
		t.Errorf("rollback lost the original home: %v", err)
	}
	if _, err := os.Stat(stagedMarker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rollback kept the staged home: %v", err)
	}
}

func TestRestoreGenerateEntryAndHookProbe(t *testing.T) {
	base, home := restoreProbeEnv(t)
	archive := restoreProbeArchive(t, base, func(m *backupfmt.Manifest) {
		m.Source.GenerateEntry = true
		m.Source.PostInitHooks = "SENTINEL"
		m.Source.PreInitHooks = "SENTINEL"
	}, "", nil)
	mgr := &restoreProbeManager{
		name:    "podman",
		exists:  map[string]bool{},
		inspect: restoreProbeStoppedInspect(),
	}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].Status != ActionChanged {
		t.Fatalf("entry restore result = %+v", result.Results)
	}
	if len(mgr.created) != 1 {
		t.Fatalf("created %d containers", len(mgr.created))
	}
	entries, err := filepath.Glob(filepath.Join(home, ".local/share/applications/*.desktop"))
	if err != nil || len(entries) == 0 {
		t.Fatalf("no desktop entry generated: %v %v", entries, err)
	}
	data, err := os.ReadFile(entries[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "dev") || strings.Contains(string(data), "SENTINEL") {
		t.Errorf("unexpected desktop entry: %s", data)
	}
}

func TestRestoreHomeValidationProbe(t *testing.T) {
	base, home := restoreProbeEnv(t)
	outside := filepath.Join(base, "outside-home")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := restoreValidateHomePath(outside, home, false); err != nil {
		t.Errorf("outside-home path was refused: %v", err)
	}
	link := filepath.Join(base, "home-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outside, "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := restoreValidateHomePath(filepath.Join(link, "child"), home, false)
	if err == nil || !strings.Contains(err.Error(), "refusing symlink component") {
		t.Errorf("symlink traversal was not refused: %v", err)
	}
	err = restoreValidateHomePath("/etc", home, false)
	if err == nil || !strings.Contains(err.Error(), "system path") {
		t.Errorf("system home path was not refused: %v", err)
	}
	err = restoreValidateHomePath(home, home, false)
	if err == nil || !strings.Contains(err.Error(), "target user's home") {
		t.Errorf("target user home was not refused: %v", err)
	}
}

func TestRestoreMultiOwnerExportCollisionProbe(t *testing.T) {
	base, home := restoreProbeEnv(t)
	exportPath := filepath.Join(home, ".local/share/applications/dev-probe.desktop")
	restoreProbeWriteLiveRecord(t, ExportRecord{
		Version:   1,
		Kind:      "app",
		Owner:     ExportOwner{Container: "other", Manager: "podman"},
		Path:      exportPath,
		Source:    "/usr/bin/other",
		CreatedAt: "2026-11-29T16:00:00Z",
		UpdatedAt: "2026-11-29T16:00:00Z",
	})
	archive := restoreProbeArchive(t, base, nil, "", []backupfmt.ExportRecord{restoreProbeAppExport(exportPath)})
	mgr := &restoreProbeManager{name: "podman", exists: map[string]bool{}}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].StatusCode != StatusCodeExportConflict {
		t.Fatalf("collision restore result = %+v", result.Results)
	}
	if len(mgr.loaded) != 0 || len(mgr.created) != 0 {
		t.Errorf("collision check mutated the manager: loaded=%v created=%v", mgr.loaded, mgr.created)
	}
}

func TestRestoreBinaryExportRegenerationProbe(t *testing.T) {
	base, home := restoreProbeEnv(t)
	exportPath := filepath.Join(home, ".local/bin/probe")
	if err := os.MkdirAll(filepath.Dir(exportPath), 0o755); err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(base, "archived-source")
	if err := os.WriteFile(sourcePath, []byte(restoreProbeArchivedBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := restoreProbeArchive(t, base, nil, "", []backupfmt.ExportRecord{
		restoreProbeBinaryExport(exportPath, sourcePath),
	})
	mgr := &restoreProbeManager{
		name:       "podman",
		exists:     map[string]bool{},
		inspect:    restoreProbeStoppedInspect(),
		writeBytes: true,
	}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].Status != ActionChanged {
		t.Fatalf("regeneration restore result = %+v", result.Results)
	}
	data, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != restoreProbeRegeneratedText {
		t.Errorf("export bytes = %q, want generator output", data)
	}
	if len(mgr.entered) != 1 {
		t.Fatalf("entered %d times, want 1", len(mgr.entered))
	}
	command := strings.Join(mgr.entered[0].CustomCommand, " ")
	if !strings.Contains(command, fmt.Sprintf("--bin=%s", sourcePath)) ||
		!strings.Contains(command, fmt.Sprintf("--export-path=%s", filepath.Dir(exportPath))) ||
		!strings.Contains(command, "--as=probe") {
		t.Errorf("regeneration command = %q", command)
	}
}

func TestRestoreRejectsExportPathMismatchProbe(t *testing.T) {
	base, home := restoreProbeEnv(t)
	claimed := filepath.Join(home, ".local", "bin", "probe")
	other := filepath.Join(base, "other", "target")
	record := restoreProbeBinaryExport(claimed, "/usr/bin/probe")
	record.ExportPath = filepath.ToSlash(filepath.Dir(other))
	record.ExportedAs = "target"
	archive := restoreProbeArchive(t, base, nil, "", []backupfmt.ExportRecord{record})
	mgr := &restoreProbeManager{name: "podman", exists: map[string]bool{}}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].StatusCode != StatusCodeUnsupportedArchive {
		t.Fatalf("mismatch restore result = %+v", result.Results)
	}
	if len(mgr.loaded) != 0 || len(mgr.created) != 0 || len(mgr.entered) != 0 {
		t.Errorf("mismatch archive mutated the manager: loaded=%v created=%v entered=%v", mgr.loaded, mgr.created, mgr.entered)
	}
}

func TestRestoreRejectsOutsideHomeExportProbe(t *testing.T) {
	base, _ := restoreProbeEnv(t)
	outside := filepath.Join(base, "outside", "escape")
	archive := restoreProbeArchive(t, base, nil, "", []backupfmt.ExportRecord{
		restoreProbeBinaryExport(outside, "/usr/bin/probe"),
	})
	mgr := &restoreProbeManager{name: "podman", exists: map[string]bool{}}
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(),
		RestoreOptions{Archive: archive, Name: "dev", JSON: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].StatusCode != StatusCodeUnsupportedArchive {
		t.Fatalf("outside-home restore result = %+v", result.Results)
	}
	if len(mgr.loaded) != 0 || len(mgr.created) != 0 || len(mgr.entered) != 0 {
		t.Errorf("outside-home archive mutated the manager: loaded=%v created=%v entered=%v", mgr.loaded, mgr.created, mgr.entered)
	}
}

func TestExportOwnerValidationProbe(t *testing.T) {
	cases := []struct {
		name  string
		owner ExportOwner
		want  bool
	}{
		{name: "valid", owner: ExportOwner{Container: "dev", Manager: "podman"}, want: true},
		{name: "leading dash", owner: ExportOwner{Container: "-dev", Manager: "podman"}},
		{name: "too long", owner: ExportOwner{Container: strings.Repeat("x", 256), Manager: "podman"}},
		{name: "path separator", owner: ExportOwner{Container: "a/b", Manager: "podman"}},
		{name: "bad manager", owner: ExportOwner{Container: "dev", Manager: "lxd"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.owner.valid(); got != tc.want {
				t.Errorf("valid() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBackupMissingDirsProbe(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "existing")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(existing, "a", "b")
	got := backupMissingDirs(nested)
	want := []string{nested, filepath.Join(existing, "a")}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("backupMissingDirs = %v, want %v", got, want)
	}
	if err := os.MkdirAll(nested, 0o750); err != nil {
		t.Fatal(err)
	}
	if got := backupMissingDirs(nested); len(got) != 0 {
		t.Errorf("backupMissingDirs after creation = %v, want none", got)
	}
}

func TestBackupTagProbe(t *testing.T) {
	tag := backupTag("My-Box")
	if tag != strings.ToLower(tag) {
		t.Errorf("backupTag = %q, want a lowercase image reference", tag)
	}
	if !strings.HasPrefix(tag, backupTagPrefix+"my-box-") {
		t.Errorf("backupTag = %q, want prefix %q", tag, backupTagPrefix+"my-box-")
	}
}

func TestBackupFormatAndOutputProbe(t *testing.T) {
	formats := []struct {
		input         string
		wantProfile   string
		wantExtension string
	}{
		{input: "", wantProfile: backupfmt.ProfileOCB, wantExtension: ".ocb"},
		{input: "ocb", wantProfile: backupfmt.ProfileOCB, wantExtension: ".ocb"},
		{input: " OCL ", wantProfile: backupfmt.ProfileOCL, wantExtension: ".ocl"},
		{input: "OcX", wantProfile: backupfmt.ProfileOCX, wantExtension: ".ocx"},
	}
	for _, tc := range formats {
		profile, extension, err := backupResolveFormat(tc.input)
		if err != nil {
			t.Fatalf("backupResolveFormat(%q): %v", tc.input, err)
		}
		if profile != tc.wantProfile || extension != tc.wantExtension {
			t.Errorf("backupResolveFormat(%q) = %q, %q; want %q, %q", tc.input, profile, extension, tc.wantProfile, tc.wantExtension)
		}
	}
	for _, input := range []string{"zip", "ocb2", "o", "gzip"} {
		if _, _, err := backupResolveFormat(input); err == nil {
			t.Errorf("backupResolveFormat(%q) accepted an invalid profile", input)
		} else if !errors.Is(err, backupfmt.ErrProfile) {
			t.Errorf("backupResolveFormat(%q) error = %v, want ErrProfile", input, err)
		}
	}

	outputs := []struct {
		output string
		ext    string
		want   string
	}{
		{output: "fef", ext: ".ocl", want: "fef.ocl"},
		{output: "fef.ocb", ext: ".ocx", want: "fef.ocb.ocx"},
		{output: "fef.OCX", ext: ".ocx", want: "fef.OCX"},
	}
	for _, tc := range outputs {
		got, err := backupResolveOutput(tc.output, "box", tc.ext)
		if err != nil {
			t.Fatalf("backupResolveOutput(%q): %v", tc.output, err)
		}
		abs, err := filepath.Abs(tc.want)
		if err != nil {
			t.Fatal(err)
		}
		if got != filepath.Clean(abs) {
			t.Errorf("backupResolveOutput(%q, %s) = %q, want %q", tc.output, tc.ext, got, filepath.Clean(abs))
		}
	}

	got, err := backupResolveOutput("", "box", ".ocx")
	if err != nil {
		t.Fatalf("default backupResolveOutput: %v", err)
	}
	base := strings.TrimSuffix(filepath.Base(got), ".ocx")
	if !strings.HasPrefix(base, "box-") || !strings.HasSuffix(got, ".ocx") {
		t.Errorf("default output = %q, want box-<timestamp>.ocx", got)
	}
	if _, err := backupResolveOutput("   ", "box", ".ocb"); err == nil {
		t.Error("backupResolveOutput accepted an empty output path")
	}
}

func TestRestorePrivateImageProbe(t *testing.T) {
	const private = "localhost/otter/podman-dev:latest"
	run := func(mgr *restoreProbeManager, replace bool) *RestoreResult {
		t.Helper()
		base, _ := restoreProbeEnv(t)
		archive := restoreProbeArchive(t, base, nil, "", nil)
		result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
			context.Background(), RestoreOptions{Archive: archive, Name: "dev", Replace: replace, JSON: true})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}

	// A new container runs on its private image, tagged from the scratch
	// image before create, and the scratch name is released after.
	mgr := &restoreProbeManager{name: "podman", exists: map[string]bool{}, inspect: restoreProbeStoppedInspect()}
	if result := run(mgr, false); result.Results[0].Status != ActionChanged {
		t.Fatalf("restore = %+v", result.Results)
	}
	scratch := mgr.loaded[0].targetTag
	if len(mgr.tags) != 1 || mgr.tags[0] != scratch+" "+private {
		t.Errorf("tags = %v, want %q", mgr.tags, scratch+" "+private)
	}
	if c := mgr.created[0]; c.ContainerImage != private || c.PrivateImage != private {
		t.Errorf("created on %q with private image %q, want %q", c.ContainerImage, c.PrivateImage, private)
	}
	if len(mgr.untagged) != 1 || mgr.untagged[0] != scratch {
		t.Errorf("untagged %v, want the scratch name", mgr.untagged)
	}

	// Replacing a container on its own private image frees the old image.
	inspect := restoreProbeStoppedInspect()
	inspect.ContainerImage, inspect.PrivateImage = private, private
	mgr = &restoreProbeManager{
		name: "podman", exists: map[string]bool{"dev": true}, inspect: inspect,
		refs: map[string]string{private: "old-image-id", "old-image-id": "old-image-id"},
		images: map[string]string{"dev": "old-image-id"},
	}
	if result := run(mgr, true); result.Results[0].Status != ActionChanged {
		t.Fatalf("replace restore = %+v", result.Results)
	}
	if len(mgr.rmis) != 1 || mgr.rmis[0] != "old-image-id" {
		t.Errorf("replace removed images %v, want the old private image", mgr.rmis)
	}

	// A failed replace puts the private name back on the old image and
	// recreates the original on it.
	mgr = &restoreProbeManager{
		name: "podman", exists: map[string]bool{"dev": true}, inspect: inspect, failEnter: true,
		refs: map[string]string{private: "old-image-id", "old-image-id": "old-image-id"},
		images: map[string]string{"dev": "old-image-id"},
	}
	base, home := restoreProbeEnv(t)
	exportPath := filepath.Join(home, ".local/share/applications/dev-probe.desktop")
	archive := restoreProbeArchive(t, base, nil, "", []backupfmt.ExportRecord{restoreProbeAppExport(exportPath)})
	result, err := NewRestoreCommand(&config.Values{ScriptsDir: filepath.Join(base, "scripts")}, mgr).Execute(
		context.Background(), RestoreOptions{Archive: archive, Name: "dev", Replace: true, JSON: true})
	if err != nil || result.Results[0].Status != ActionFailed {
		t.Fatalf("failing replace = %+v, %v", result, err)
	}
	if mgr.refs[private] != "old-image-id" {
		t.Errorf("rollback left %s on %q, want old-image-id (tags %v)", private, mgr.refs[private], mgr.tags)
	}
	if original := mgr.created[len(mgr.created)-1]; original.ContainerImage != private || original.PrivateImage != private {
		t.Errorf("original recreated on %q / %q", original.ContainerImage, original.PrivateImage)
	}
	if mgr.images["dev"] != "old-image-id" {
		t.Errorf("original runs on %q, want old-image-id", mgr.images["dev"])
	}

	// The private name used by another container stops restore before load.
	mgr = &restoreProbeManager{
		name: "podman", exists: map[string]bool{"other": true}, inspect: restoreProbeStoppedInspect(),
		refs: map[string]string{private: "other-image-id"}, images: map[string]string{"other": "other-image-id"},
	}
	result = run(mgr, false)
	if result.Results[0].Status != ActionFailed || result.Results[0].StatusCode != StatusCodeImageInUse || len(mgr.loaded) != 0 {
		t.Errorf("private name in use: %+v, loaded %v", result.Results, mgr.loaded)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_restore_behavior_probe_test.go" "$tmp/zz_restore_behavior_probe_test.go" > "$tmp/restore-behavior-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'restore behavior probes' go test -overlay="$tmp/restore-behavior-overlay.json" ./pkg/commands \
    -run 'TestRestoreReplaceRollbackProbe|TestRestoreReplaceHomeSuccessProbe|TestRestoreReplaceHomeScratchCleanupRollbackProbe|TestRestoreGenerateEntryAndHookProbe|TestRestoreHomeValidationProbe|TestRestoreMultiOwnerExportCollisionProbe|TestRestoreBinaryExportRegenerationProbe|TestRestoreRejectsExportPathMismatchProbe|TestRestoreRejectsOutsideHomeExportProbe|TestExportOwnerValidationProbe|TestBackupMissingDirsProbe|TestBackupFormatAndOutputProbe|TestBackupTagProbe|TestRestoreCancelledApplyRollbackProbe|TestBackupCancelledRemovesTemporaryTagProbe|TestBackupRefusesNeverStartedContainerProbe|TestBackupRefusesOutputInsideIncludedHomeProbe|TestRestorePrivateImageProbe|TestRestoreLockProbe' -count=1

cat > "$tmp/zz_command_args_probe_test.go" <<'EOF'
package containermanager

import (
	"slices"
	"testing"
)

func TestBuildCommandArgsUnshareGroupsPTYProbe(t *testing.T) {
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

func TestBuildCommandArgsSharedGroupsProbe(t *testing.T) {
	command := []string{"echo", "hi"}
	for _, tty := range []bool{true, false} {
		// Only the session's helper comes before it.
		got := BuildCommandArgs(command, "alice", tty, false)
		if len(got) != 5 || !slices.Equal(got[:3], []string{HelperPath, SessionCommand, "--"}) || !slices.Equal(got[3:], command) {
			t.Fatalf("tty=%v: command must pass through unchanged, got %q", tty, got)
		}
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/zz_command_args_probe_test.go" "$tmp/zz_command_args_probe_test.go" > "$tmp/zz_command_args_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'enter command args probes' go test -overlay="$tmp/zz_command_args_probe-overlay.json" ./pkg/containermanager \
    -run 'TestBuildCommandArgs(UnshareGroupsPTY|SharedGroups)Probe' -count=1

cat > "$tmp/zz_upgrade_script_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// upgradeScriptProbeRun runs upgradeScript with stub id/doas/sudo on PATH. Each
// privilege stub logs its arguments and exits with exitCode.
func upgradeScriptProbeRun(t *testing.T, tools []string, exitCode string) (string, error) {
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

func TestUpgradeScriptUsesOneEscalationToolProbe(t *testing.T) {
	// doas and sudo reset the environment, so container is passed on.
	const initUpgrade = "env container= /usr/lib/otter/scripts/otter-init --upgrade"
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
			calls, err := upgradeScriptProbeRun(t, tc.tools, tc.exitCode)
			if calls != tc.want {
				t.Fatalf("calls = %q, want %q", calls, tc.want)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}
EOF

python3 - "$ROOT_DIR/pkg/commands/zz_upgrade_script_probe_test.go" "$tmp/zz_upgrade_script_probe_test.go" > "$tmp/zz_upgrade_script_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'upgrade script probes' go test -overlay="$tmp/zz_upgrade_script_probe-overlay.json" ./pkg/commands \
    -run 'TestUpgradeScriptUsesOneEscalationToolProbe' -count=1

cat > "$tmp/zz_tmpfs_mount_probe_test.go" <<'EOF'
package containermanager

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestTmpMountOptionsProbe(t *testing.T) {
	shared := strings.Join(TmpMountOptions(false), " ")
	if !strings.Contains(shared, "--volume /tmp:/tmp") || strings.Contains(shared, "--tmpfs") {
		t.Fatalf("a shared /tmp must bind the host's: %q", shared)
	}

	x11 := t.TempDir()
	x11SocketDir = x11
	t.Cleanup(func() { x11SocketDir = "/tmp/.X11-unix" })

	private := strings.Join(TmpMountOptions(true), " ")
	if strings.Contains(private, "/tmp:/tmp") {
		t.Fatalf("a private /tmp must not bind the host's: %q", private)
	}
	if !strings.Contains(private, "--tmpfs /tmp:rw,exec,nosuid,nodev,mode=1777") {
		t.Fatalf("a private /tmp must be an exec tmpfs: %q", private)
	}
	if !strings.Contains(private, "--volume "+x11+":/tmp/.X11-unix:ro") {
		t.Fatalf("the X11 socket dir must be bound back read-only: %q", private)
	}

	x11SocketDir = filepath.Join(x11, "missing")
	if noX11 := strings.Join(TmpMountOptions(true), " "); strings.Contains(noX11, ".X11-unix") {
		t.Fatalf("a missing X11 socket dir must not be bound: %q", noX11)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/zz_tmpfs_mount_probe_test.go" "$tmp/zz_tmpfs_mount_probe_test.go" > "$tmp/zz_tmpfs_mount_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'private /tmp mount probe' go test -overlay="$tmp/zz_tmpfs_mount_probe-overlay.json" ./pkg/containermanager \
    -run 'TestTmpMountOptionsProbe' -count=1

cat > "$tmp/zz_unshare_tmpfs_probe_test.go" <<'EOF'
package backupfmt

import (
	"strings"
	"testing"
)

const unshareWithoutTmpfs = `{"devsys":false,"groups":false,"ipc":false,"netns":false,"process":true,"host_fs":false}`

func TestUnshareTmpfsIsRequiredProbe(t *testing.T) {
	keys := map[string][]string{".source.unshare": manifestKeys[".source.unshare"]}
	if err := checkJSONKeys([]byte(`{"source":{"unshare":`+unshareWithoutTmpfs+`}}`), keys); err == nil {
		t.Fatal("an unshare object without tmpfs was accepted")
	}
	withTmpfs := strings.Replace(unshareWithoutTmpfs, `}`, `,"tmpfs":true}`, 1)
	if err := checkJSONKeys([]byte(`{"source":{"unshare":`+withTmpfs+`}}`), keys); err != nil {
		t.Fatalf("an archive with tmpfs was rejected: %v", err)
	}
	var decoded Unshare
	if err := decodeStrictJSON([]byte(withTmpfs), &decoded, nil); err != nil || !decoded.Tmpfs {
		t.Fatalf("tmpfs did not decode: %+v, %v", decoded, err)
	}
	unknown := strings.Replace(withTmpfs, `}`, `,"probe":true}`, 1)
	if err := checkJSONKeys([]byte(`{"source":{"unshare":`+unknown+`}}`), keys); err == nil {
		t.Fatal("an unknown unshare key was accepted")
	}
}

func TestUnshareTmpfsAlwaysWrittenProbe(t *testing.T) {
	data, err := marshalStrictJSON(Unshare{Process: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"tmpfs":false`) {
		t.Fatalf("tmpfs=false was not written: %s", data)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/backupfmt/zz_unshare_tmpfs_probe_test.go" "$tmp/zz_unshare_tmpfs_probe_test.go" > "$tmp/zz_unshare_tmpfs_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'backup unshare tmpfs probes' go test -overlay="$tmp/zz_unshare_tmpfs_probe-overlay.json" ./pkg/backupfmt \
    -run 'TestUnshareTmpfs(IsRequired|AlwaysWritten)Probe' -count=1

cat > "$tmp/zz_provider_tmpfs_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// An init's boot cleans /tmp, so an init container gets a private /tmp even
// when the caller did not ask for one.
func TestProviderInitTmpfsCreateArgvProbe(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	scripts := filepath.Join(base, "scripts")
	bin := filepath.Join(base, "bin")
	for _, dir := range []string{home, scripts, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")

	for _, name := range []string{"podman", "docker", "nerdctl"} {
		for _, init := range []bool{false, true} {
			binary := filepath.Join(bin, name)
			log := filepath.Join(base, name+".argv")
			_ = os.Remove(log)
			if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$PROBE_ENGINE_LOG\"\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PROBE_ENGINE_LOG", log)
			var manager containermanager.ContainerManager
			switch name {
			case "podman":
				manager = &Podman{engine: engine{binary: binary}}
			case "docker":
				manager = &Docker{engine: engine{binary: binary}}
			case "nerdctl":
				manager = &Nerdctl{engine: engine{binary: binary}}
			}
			opts := containermanager.CreateOptions{
				ContainerName:  "box",
				ContainerImage: "example/image",
				ContainerShell: "/bin/bash",
				ImageVariant:   "generic",
				Init:           init,
				UnshareProcess: init,
				ScriptsDir:     scripts,
				TargetUserHome: home,
			}
			if err := manager.Create(context.Background(), opts); err != nil {
				t.Fatalf("%s Create: %v", name, err)
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			var createLine string
			for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
				if strings.HasPrefix(line, "create ") {
					createLine = line
					break
				}
			}
			hostTmp := strings.Contains(createLine, "--volume /tmp:/tmp")
			privateTmp := strings.Contains(createLine, "--tmpfs /tmp:rw,exec,nosuid,nodev,mode=1777")
			switch {
			case init && (hostTmp || !privateTmp || !strings.Contains(createLine, "--label otter.unshare_tmpfs=1")):
				t.Errorf("%s init container must get a private /tmp: %s", name, createLine)
			case !init && (!hostTmp || privateTmp || !strings.Contains(createLine, "--label otter.unshare_tmpfs=0")):
				t.Errorf("%s initless container must share the host /tmp by default: %s", name, createLine)
			}
		}
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/providers/zz_provider_tmpfs_probe_test.go" "$tmp/zz_provider_tmpfs_probe_test.go" > "$tmp/zz_provider_tmpfs_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'provider init tmpfs probe' go test -overlay="$tmp/zz_provider_tmpfs_probe-overlay.json" ./pkg/containermanager/providers \
    -run 'TestProviderInitTmpfsCreateArgvProbe' -count=1

cat > "$tmp/zz_ready_marker_stat_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// readyMarkerWrittenSince must read the marker's mtime with GNU/busybox stat
// (-c %y), modern BSD stat (-f %Fm, Chimera), and legacy BSD stat (-f %m), and
// distinguish stale markers from new ones written within the same second.
func TestReadyMarkerStatFlavoursProbe(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "container.ready")
	if err := os.WriteFile(marker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	markerTime := time.Unix(1796808541, 100_000_000)
	if err := os.Chtimes(marker, markerTime, markerTime); err != nil {
		t.Fatal(err)
	}
	bsdBin := t.TempDir()
	bsdStat := `#!/bin/sh
[ "$1" = -f ] && [ "$2" = %m ] || { echo "stat: unrecognized option: ${1#-}" >&2; exit 1; }
exec ` + mustLookPath(t, "stat") + ` -c %Y "$3"
`
	if err := os.WriteFile(filepath.Join(bsdBin, "stat"), []byte(bsdStat), 0o755); err != nil {
		t.Fatal(err)
	}
	bsdFmBin := t.TempDir()
	bsdFmStat := `#!/bin/sh
[ "$1" = -f ] && [ "$2" = %Fm ] || { echo "stat: unrecognized option: ${1#-}" >&2; exit 1; }
exec ` + mustLookPath(t, "stat") + ` -c %.9Y "$3"
`
	if err := os.WriteFile(filepath.Join(bsdFmBin, "stat"), []byte(bsdFmStat), 0o755); err != nil {
		t.Fatal(err)
	}

	subsecCases := map[string]string{
		"gnu":    os.Getenv("PATH"),
		"bsd-fm": bsdFmBin + ":" + os.Getenv("PATH"),
	}
	for name, path := range subsecCases {
		t.Setenv("PATH", path)
		run := func(ctx context.Context, args []string, _ runOptions) (string, error) {
			if len(args) < 3 || args[0] != "exec" || args[1] != "box" {
				t.Fatalf("unexpected call %q", args)
			}
			cmd := exec.CommandContext(ctx, args[2], args[3:]...)
			cmd.Args[len(cmd.Args)-1] = marker
			out, err := cmd.Output()
			return string(out), err
		}
		if !readyMarkerWrittenSince(context.Background(), run, "box", markerTime.Add(-10*time.Millisecond)) {
			t.Errorf("%s stat: a fresh marker was not seen", name)
		}
		if readyMarkerWrittenSince(context.Background(), run, "box", markerTime.Add(10*time.Millisecond)) {
			t.Errorf("%s stat: a same-second stale marker counted as ready", name)
		}
	}

	// Coarse boot clock must not trail VFS inode mtimes within the same kernel tick.
	liveMarker := filepath.Join(t.TempDir(), "container.ready")
	boot := readyBootTime()
	if err := os.WriteFile(liveMarker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	runLive := func(ctx context.Context, args []string, _ runOptions) (string, error) {
		cmd := exec.CommandContext(ctx, args[2], args[3:]...)
		cmd.Args[len(cmd.Args)-1] = liveMarker
		out, err := cmd.Output()
		return string(out), err
	}
	if !readyMarkerWrittenSince(context.Background(), runLive, "box", boot) {
		t.Errorf("coarse readyBootTime %v was ahead of fresh VFS marker", boot)
	}

	t.Setenv("PATH", bsdBin+":"+os.Getenv("PATH"))
	runLegacy := func(ctx context.Context, args []string, _ runOptions) (string, error) {
		cmd := exec.CommandContext(ctx, args[2], args[3:]...)
		cmd.Args[len(cmd.Args)-1] = marker
		out, err := cmd.Output()
		return string(out), err
	}
	if !readyMarkerWrittenSince(context.Background(), runLegacy, "box", markerTime.Add(-time.Minute)) {
		t.Errorf("bsd -f %%m stat: a fresh marker was not seen")
	}
	if readyMarkerWrittenSince(context.Background(), runLegacy, "box", markerTime.Add(time.Hour)) {
		t.Errorf("bsd -f %%m stat: a marker from an earlier boot counted as ready")
	}
}

func mustLookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s not found", name)
	}
	return p
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/providers/zz_ready_marker_stat_probe_test.go" "$tmp/zz_ready_marker_stat_probe_test.go" > "$tmp/zz_ready_marker_stat_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'ready marker stat flavours probe' go test -overlay="$tmp/zz_ready_marker_stat_probe-overlay.json" ./pkg/containermanager/providers \
    -run 'TestReadyMarkerStatFlavoursProbe' -count=1

cat > "$tmp/zz_init_shutdown_probe_test.go" <<'EOF'
package containermanager

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestShutdownInitsProbe(t *testing.T) {
	initShutdownPoll = time.Millisecond
	t.Cleanup(func() { initShutdownPoll = 250 * time.Millisecond })

	// "openrc" exits a few polls after its native shutdown; "systemd" has no
	// native command (exit 3) and must be left to the manager's stop at once;
	// "stuck" was asked but never exits, so the wait ends at the timeout.
	polls := map[string]int{}
	asked := map[string]bool{}
	shutdown := func(_ context.Context, name string) error {
		asked[name] = true
		if name == "systemd" {
			return errors.New("exit status 3")
		}
		return nil
	}
	running := func(_ context.Context, name string) bool {
		polls[name]++
		switch name {
		case "openrc":
			return polls[name] < 3
		default:
			return true
		}
	}

	start := time.Now()
	ShutdownInits(context.Background(), []string{"openrc", "systemd"}, shutdown, running, time.Second)
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("waited %v: a systemd container must not hold up stop", took)
	}
	if !asked["openrc"] || !asked["systemd"] {
		t.Fatalf("every init must be asked to shut down: %v", asked)
	}
	if polls["openrc"] < 3 {
		t.Fatalf("stop did not wait for the init to exit: %v polls", polls["openrc"])
	}

	start = time.Now()
	ShutdownInits(context.Background(), []string{"stuck"}, shutdown, running, 50*time.Millisecond)
	if took := time.Since(start); took < 50*time.Millisecond || took > time.Second {
		t.Fatalf("a stuck init must be waited for until the timeout, waited %v", took)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/zz_init_shutdown_probe_test.go" "$tmp/zz_init_shutdown_probe_test.go" > "$tmp/zz_init_shutdown_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'init shutdown wait probe' go test -overlay="$tmp/zz_init_shutdown_probe-overlay.json" ./pkg/containermanager \
    -run 'TestShutdownInitsProbe' -count=1

cat > "$tmp/zz_provider_init_stop_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// A fake engine: inspect reports a running init container until the
// in-container shutdown has been exec'd, then an exited one.
const initStopProbeEngine = `#!/bin/sh
printf '%s\n' "$*" >> "$PROBE_ENGINE_LOG"
case "$1" in
	exec) case "$*" in *shutdown_initsystem*) : > "$PROBE_STOPPED" ;; esac ;;
	inspect|container)
		status=running
		[ -e "$PROBE_STOPPED" ] && status=exited
		open='[' close=']'
		# nerdctl's container inspect prints one object, not an array
		[ "$PROBE_OBJECT" = 1 ] && open='' close=''
		printf '%s{"Id":"cid","Name":"box","Created":"2026-01-01T00:00:00Z","Image":"img","State":{"Status":"%s","Running":%s},"Config":{"Image":"example/image","Hostname":"box","Labels":{"otter.managed_container":"1","otter.init":"%s"},"Env":["HOME=/home/tester"]},"HostConfig":{}}%s\n' \
			"$open" "$status" "$([ "$status" = running ] && echo true || echo false)" "$PROBE_INIT" "$close"
		;;
esac
exit 0
`

func TestProviderInitStopProbe(t *testing.T) {
	base := t.TempDir()
	binary := filepath.Join(base, "engine")
	if err := os.WriteFile(binary, []byte(initStopProbeEngine), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"podman", "docker", "nerdctl"} {
		for _, init := range []string{"1", "0"} {
			log := filepath.Join(base, name+init+".argv")
			t.Setenv("PROBE_ENGINE_LOG", log)
			t.Setenv("PROBE_STOPPED", filepath.Join(base, name+init+".stopped"))
			t.Setenv("PROBE_INIT", init)
			t.Setenv("PROBE_OBJECT", map[bool]string{true: "1", false: "0"}[name == "nerdctl"])
			var manager containermanager.ContainerManager
			switch name {
			case "podman":
				manager = &Podman{engine: engine{binary: binary}}
			case "docker":
				manager = &Docker{engine: engine{binary: binary}}
			case "nerdctl":
				manager = &Nerdctl{engine: engine{binary: binary}}
			}
			if err := manager.Stop(context.Background(), []string{"box"}, false); err != nil {
				t.Fatalf("%s Stop: %v", name, err)
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			calls := string(raw)
			shutdownAt := strings.Index(calls, "exec --user root box sh -c")
			stopAt := strings.Index(calls, "stop box")
			switch {
			case stopAt < 0:
				t.Errorf("%s init=%s: the manager's stop must still run: %s", name, init, calls)
			case init == "1" && (shutdownAt < 0 || shutdownAt > stopAt):
				t.Errorf("%s: an init container must get its init's shutdown before the stop: %s", name, calls)
			case init == "0" && shutdownAt >= 0:
				t.Errorf("%s: an initless container must not get an init shutdown: %s", name, calls)
			}
		}
	}
}

func TestProviderInitForceStopProbe(t *testing.T) {
	base := t.TempDir()
	binary := filepath.Join(base, "engine")
	if err := os.WriteFile(binary, []byte(initStopProbeEngine), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(base, "argv")
	t.Setenv("PROBE_ENGINE_LOG", log)
	t.Setenv("PROBE_STOPPED", filepath.Join(base, "stopped"))
	t.Setenv("PROBE_INIT", "1")
	t.Setenv("PROBE_OBJECT", "0")
	manager := &Podman{engine: engine{binary: binary}}
	if err := manager.Stop(context.Background(), []string{"box"}, true); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(log)
	if strings.Contains(string(raw), "shutdown_initsystem") || !strings.Contains(string(raw), "stop -t 0 box") {
		t.Fatalf("--force must stop at once, without the init's shutdown: %s", raw)
	}
}
EOF

python3 - "$ROOT_DIR/pkg/containermanager/providers/zz_provider_init_stop_probe_test.go" "$tmp/zz_provider_init_stop_probe_test.go" > "$tmp/zz_provider_init_stop_probe-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'provider init stop probes' go test -overlay="$tmp/zz_provider_init_stop_probe-overlay.json" ./pkg/containermanager/providers \
    -run 'TestProviderInit(Force)?StopProbe' -count=1


# A manifest's settings.entry must stay nil when unset, so assemble can fall
# back to preferences.no-entry, while an explicit value (own or included)
# overrides that preference.
cat > "$tmp/zz_manifest_entry_probe_test.go" <<'EOF'
package manifest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestManifestEntryNilSentinelProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.toml")
	data := `
[[container]]
name  = "unset"
image = "alpine"

[[container]]
name  = "on"
image = "alpine"
settings.entry = true
isolation.userns-nolimit = false

[[container]]
name    = "child"
include = "on"
`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	items, err := Parse(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Item{}
	for _, item := range items {
		byName[item.Name] = item
	}
	if byName["unset"].Settings.Entry != nil {
		t.Fatal("unset settings.entry must stay nil so preferences.no-entry applies")
	}
	if byName["unset"].Isolation.UsernsNoLimit != nil {
		t.Fatal("unset isolation.userns-nolimit must stay nil so settings.userns-nolimit applies")
	}
	for _, name := range []string{"on", "child"} {
		if e := byName[name].Settings.Entry; e == nil || !*e {
			t.Fatalf("%s: explicit settings.entry = true was lost", name)
		}
		if u := byName[name].Isolation.UsernsNoLimit; u == nil || *u {
			t.Fatalf("%s: explicit isolation.userns-nolimit = false was lost (%v)", name, u)
		}
	}
}
EOF
python3 - "$ROOT_DIR/pkg/manifest/zz_manifest_entry_probe_test.go" "$tmp/zz_manifest_entry_probe_test.go" > "$tmp/manifest-entry-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'manifest entry nil sentinel probe' go test -overlay="$tmp/manifest-entry-overlay.json" ./pkg/manifest -run TestManifestEntryNilSentinelProbe -count=1

# inspect --json reports whether the container's pinned desktop entry
# exists, under its owner-qualified file name only.
cat > "$tmp/zz_desktop_entry_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopEntryExistsProbe(t *testing.T) {
	base := t.TempDir()
	apps := filepath.Join(base, "applications")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	if desktopEntryExists(base, "podman", "box", false) {
		t.Fatal("empty applications dir reported an entry")
	}
	if err := os.WriteFile(filepath.Join(apps, "podman-box.desktop"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !desktopEntryExists(base, "podman", "box", false) {
		t.Fatal("owner-qualified entry not found")
	}
	if desktopEntryExists(base, "podman", "box", true) {
		t.Fatal("rootless entry reported for the rootful container")
	}
	if err := os.WriteFile(filepath.Join(apps, "legacy.desktop"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if desktopEntryExists(base, "podman", "legacy", false) {
		t.Fatal("a bare <name>.desktop was taken for the container's entry")
	}
}
EOF
python3 - "$ROOT_DIR/pkg/commands/zz_desktop_entry_probe_test.go" "$tmp/zz_desktop_entry_probe_test.go" > "$tmp/desktop-entry-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'desktop entry exists probe' go test -overlay="$tmp/desktop-entry-overlay.json" ./pkg/commands -run TestDesktopEntryExistsProbe -count=1

# Nine-state probes: engine status parsing, operation locks, and the
# resolver's precedence rules.
overlay_probe() {
    local name="$1" pkg="$2" file="$3" run_regex="$4"
    python3 - "$ROOT_DIR/$pkg/$file" "$tmp/$file" > "$tmp/$file.overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
    run "$name" go test -overlay="$tmp/$file.overlay.json" "./$pkg" -run "$run_regex" -count=1
}

cat > "$tmp/zz_engine_status_probe_test.go" <<'EOF'
package containermanager

import "testing"

func TestParseEngineStatusProbe(t *testing.T) {
	cases := map[string]struct {
		state string
		code  int
	}{
		"Up 2 hours":                   {"running", -1},
		"running":                      {"running", -1},
		"Up 5 minutes (Paused)":        {"paused", -1},
		"paused":                       {"paused", -1},
		"Exited (0) 3 hours ago":       {"stopped", 0},
		"Exited (70) 1 minute ago":     {"stopped", 70},
		"Exited (143) 9 minutes ago":   {"stopped", 143},
		"exited":                       {"stopped", -1},
		"Created":                      {"created", -1},
		"configured":                   {"created", -1},
		"initialized":                  {"created", -1},
		"Stopping":                     {"stopping", -1},
		"Restarting (1) 5 seconds ago": {"restarting", -1},
		"Removal In Progress":          {"removing", -1},
		"Removing":                     {"removing", -1},
		"Dead":                         {"stopped", -1},
		"Paused":                       {"paused", -1},
		"Exited 1 hour ago":            {"stopped", -1},
		"stopped":                      {"stopped", -1},
		"Upgrading":                    {"stopped", -1},
		"":                             {"stopped", -1},
	}
	for in, want := range cases {
		if s, c := ParseEngineStatus(in); s != want.state || c != want.code {
			t.Errorf("%q: got %s/%d want %s/%d", in, s, c, want.state, want.code)
		}
	}
}
EOF
overlay_probe 'engine status parsing probe' pkg/containermanager zz_engine_status_probe_test.go TestParseEngineStatusProbe

cat > "$tmp/zz_oplock_probe_test.go" <<'EOF'
package oplock

import (
	"context"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestOplockProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	key := containermanager.BoxKey{Manager: "podman", ID: "abc"}
	if _, held := Current(key); held {
		t.Fatal("held before Hold")
	}
	_, release, err := Hold(context.Background(), key, "removing")
	if err != nil {
		t.Fatal(err)
	}
	if op, held := Current(key); !held || op != "removing" {
		t.Fatalf("got %q %v", op, held)
	}
	if _, held := Current(containermanager.BoxKey{Manager: "podman", Rootful: true, ID: "abc"}); held {
		t.Fatal("the rootful box with the same ID shares the rootless box's lock")
	}
	release()
	if _, held := Current(key); held {
		t.Fatal("held after release")
	}
	if _, held := Current(containermanager.BoxKey{Manager: "podman", ID: "../escape"}); held {
		t.Fatal("path-like id accepted")
	}
	if _, _, err := Hold(context.Background(), containermanager.BoxKey{Manager: "podman", ID: "../escape"}, "removing"); err == nil {
		t.Fatal("Hold accepted a path-like id")
	}
}
EOF
overlay_probe 'operation lock probe' pkg/oplock zz_oplock_probe_test.go TestOplockProbe

cat > "$tmp/zz_oplock_dir_probe_test.go" <<'EOF'
package oplock

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// Two otter processes for one user can start with different runtime dirs (a
// desktop session, an ssh login, a service); they must still share a lock.
func TestOplockDirProbe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run-a"))
	key := containermanager.BoxKey{Manager: "podman", ID: "abc"}
	_, release, err := Hold(context.Background(), key, "removing")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, runtime := range []string{filepath.Join(home, "run-b"), ""} {
		t.Setenv("XDG_RUNTIME_DIR", runtime)
		if op, held := Current(key); !held || op != "removing" {
			t.Fatalf("XDG_RUNTIME_DIR=%q: got %q %v, want the held lock", runtime, op, held)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "share", "otter", "ops", "podman-abc")); err != nil {
		t.Fatalf("lock not in otter's data dir: %v", err)
	}
}
EOF
overlay_probe 'operation lock dir probe' pkg/oplock zz_oplock_dir_probe_test.go TestOplockDirProbe

cat > "$tmp/zz_oplock_unlink_probe_test.go" <<'EOF'
package oplock

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// The release deletes the lock file, so the ops folder holds nothing once
// no operation runs. A process that was waiting on the deleted file must
// take the lock on a live one, or the next process would not see it.
func TestOplockUnlinkProbe(t *testing.T) {
	key := containermanager.BoxKey{Manager: "podman", ID: "abc"}
	if os.Getenv("OPLOCK_PROBE_CHILD") == "1" {
		_, release, err := Hold(context.Background(), key, "removing")
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout.WriteString("held\n")
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		release()
		return
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	lockPath := filepath.Join(home, ".local", "share", "otter", "ops", "podman-abc")

	ctx, outer, err := Hold(context.Background(), key, "removing")
	if err != nil {
		t.Fatal(err)
	}
	_, inner, err := Hold(ctx, key, "copying")
	if err != nil {
		t.Fatal(err)
	}
	inner()
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("nested release removed the lock file: %v", err)
	}
	outer()
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("lock file left after the release: %v", err)
	}

	child := exec.Command(os.Args[0], "-test.run=^TestOplockUnlinkProbe$")
	child.Env = append(os.Environ(), "OPLOCK_PROBE_CHILD=1")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "held\n" {
		t.Fatalf("child did not take the lock: %q %v", line, err)
	}
	if op, held := Current(key); !held || op != "removing" {
		t.Fatalf("child's lock not seen: %q %v", op, held)
	}
	got := make(chan func(), 1)
	go func() {
		_, release, err := Hold(context.Background(), key, "copying")
		if err != nil {
			t.Error(err)
			release = func() {}
		}
		got <- release
	}()
	time.Sleep(200 * time.Millisecond)
	_ = stdin.Close()
	var release func()
	select {
	case release = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("Hold did not return after the child released")
	}
	_ = child.Wait()
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("waiter holds a deleted lock file: %v", err)
	}
	release()
	entries, err := os.ReadDir(filepath.Dir(lockPath))
	if err != nil || len(entries) != 0 {
		t.Fatalf("ops folder not empty: %v %v", entries, err)
	}
}
EOF
overlay_probe 'operation lock unlink probe' pkg/oplock zz_oplock_unlink_probe_test.go TestOplockUnlinkProbe

cat > "$tmp/zz_resolve_state_probe_test.go" <<'EOF'
package commands

import "testing"

func TestResolveStateProbe(t *testing.T) {
	never := func() (bool, bool) { t.Fatal("ready check on a non-running container"); return false, false }
	check := func(got, want string) {
		t.Helper()
		if got != want {
			t.Fatalf("got %s want %s", got, want)
		}
	}
	check(ResolveState("stopped", 70, "", false, never), "broken")
	check(ResolveState("stopped", 143, "", false, never), "stopped")
	check(ResolveState("stopped", 137, "", false, never), "stopped")
	check(ResolveState("running", -1, "restarting", true, never), "restarting")
	check(ResolveState("stopped", -1, "removing", false, never), "stopped")
	check(ResolveState("paused", -1, "", false, never), "paused")
	check(ResolveState("running", -1, "", false, func() (bool, bool) { return false, false }), "starting")
	check(ResolveState("running", -1, "", false, func() (bool, bool) { return true, false }), "running")
	check(ResolveState("running", -1, "", false, func() (bool, bool) { return false, true }), "broken")
}
EOF
overlay_probe 'state resolver probe' pkg/commands zz_resolve_state_probe_test.go TestResolveStateProbe

cat > "$tmp/zz_broken_error_probe_test.go" <<'EOF'
package commands

import (
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestBrokenErrorProbe(t *testing.T) {
	want := "container 'box' is broken: its first-time setup failed; remove and recreate it (see 'otter journal box')"
	if got := BrokenError("box").Error(); got != want {
		t.Fatalf("got %q", got)
	}
	stopped := &containermanager.InspectResult{ContainerStatus: "exited", ContainerExitCode: 70}
	if !brokenByExit(stopped) {
		t.Fatal("exit 70 not broken")
	}
	stopped.ContainerExitCode = 143
	if brokenByExit(stopped) {
		t.Fatal("exit 143 reported broken")
	}
	running := &containermanager.InspectResult{ContainerStatus: "running", ContainerExitCode: 70}
	if brokenByExit(running) {
		t.Fatal("a running container is never broken by its last exit code")
	}
}
EOF
overlay_probe 'broken error probe' pkg/commands zz_broken_error_probe_test.go TestBrokenErrorProbe

cat > "$tmp/zz_resolve_list_states_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

type readyProbeManager struct {
	containermanager.ContainerManager
	readyCalls atomic.Int32
	notReady   string
}

func (m *readyProbeManager) IsSetupDone(_ context.Context, name string) bool {
	m.readyCalls.Add(1)
	return name != m.notReady
}

func (m *readyProbeManager) FileExistsInContainer(context.Context, string, string) (bool, error) {
	return false, nil
}

func (m *readyProbeManager) Name() string { return "podman" }

func TestResolveListStatesProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cm := &readyProbeManager{notReady: "booting"}
	containers := []containermanager.Container{
		{ID: "a1", Name: "up", Status: "Up 1 hour"},
		{ID: "b2", Name: "off", Status: "Exited (0) 2 hours ago"},
		{ID: "c3", Name: "bad", Status: "Exited (70) 1 minute ago"},
		{ID: "d4", Name: "booting", Status: "Up 2 seconds"},
		{ID: "e5", Name: "new", Status: "Created"},
	}
	got := ResolveListStates(context.Background(), cm, containers)
	want := map[string]string{"a1": "running", "b2": "stopped", "c3": "broken", "d4": "starting", "e5": "created"}
	for id, state := range want {
		if got[id] != state {
			t.Errorf("%s: got %q want %q", id, got[id], state)
		}
	}
	if calls := cm.readyCalls.Load(); calls != 2 {
		t.Fatalf("ready checks: got %d want 2 (running containers only)", calls)
	}
	idle := &readyProbeManager{}
	ResolveListStates(context.Background(), idle, containers[1:3])
	if calls := idle.readyCalls.Load(); calls != 0 {
		t.Fatalf("ready checks with nothing running: got %d want 0", calls)
	}
}
EOF
overlay_probe 'list state resolver probe' pkg/commands zz_resolve_list_states_probe_test.go TestResolveListStatesProbe

cat > "$tmp/zz_marker_codec_probe_test.go" <<'EOF'
package containermanager

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// engineCopy stands in for the engine: the written stream is extracted into
// /usr/lib, then /usr/lib/otter/markers is copied back out, so its entries
// come back rooted at "markers/".
func engineCopy(t *testing.T, written *bytes.Buffer) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	tr, tw := tar.NewReader(written), tar.NewWriter(&out)
	var dirs []string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeDir {
			dirs = append(dirs, hdr.Name)
			continue
		}
		if !strings.HasPrefix(hdr.Name, "otter/markers/") {
			t.Fatalf("marker %q is not written under otter/markers", hdr.Name)
		}
		hdr.Name = strings.TrimPrefix(hdr.Name, "otter/")
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(tw, tr); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(dirs, []string{"otter/", "otter/markers/"}) {
		t.Fatalf("marker stream directories = %v, want otter/ and otter/markers/", dirs)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &out
}

func TestMarkerCodecProbe(t *testing.T) {
	roundTrip := func(t *testing.T, in Markers) Markers {
		t.Helper()
		files, err := in.Files()
		if err != nil {
			t.Fatalf("Files: %v", err)
		}
		var buf bytes.Buffer
		if err := WriteMarkerTar(&buf, files); err != nil {
			t.Fatalf("WriteMarkerTar: %v", err)
		}
		read, err := ReadMarkerTar(engineCopy(t, &buf))
		if err != nil {
			t.Fatalf("ReadMarkerTar: %v", err)
		}
		out, err := ParseMarkers(read)
		if err != nil {
			t.Fatalf("ParseMarkers: %v", err)
		}
		return out
	}

	full := Markers{
		Platform:        "linux/arm64",
		Volumes:         []string{"/data/my dir:/mnt/x:ro", "vol:/v"},
		OCIImage:        "ghcr.io/reynard-linux/ubuntu-otr:lts",
		ExtraPackages:   []string{"git", "vim-enhanced", "ñandú"},
		PreInitHooks:    "echo 'a b'\nprintf \"%s\" x",
		PostInitHooks:   "echo post",
		AdditionalFlags: []string{"--env=A=b c", "--label", "x=y"},
		ClonedFrom:      CloneOrigin{Source: "dev", From: "box"},
	}
	if files, _ := full.Files(); string(files[MarkerClonedFrom]) != "dev\nbox\n" {
		t.Fatalf("cloned-from marker = %q, want %q", files[MarkerClonedFrom], "dev\nbox\n")
	}
	if got := roundTrip(t, full); !reflect.DeepEqual(got, full) {
		t.Fatalf("round trip:\n got %#v\nwant %#v", got, full)
	}

	empty := Markers{}
	files, err := empty.Files()
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 8 {
		t.Fatalf("empty markers: %d files, want 8", len(files))
	}
	for name, data := range files {
		if len(data) != 0 {
			t.Fatalf("empty marker %s has %d bytes", name, len(data))
		}
	}
	if got := roundTrip(t, empty); !reflect.DeepEqual(got, empty) {
		t.Fatalf("empty round trip: %#v", got)
	}

	if _, err := (Markers{Volumes: []string{"a\nb"}}).Files(); err == nil {
		t.Fatal("a volume containing a newline must be refused")
	}
	if _, err := (Markers{ExtraPackages: []string{""}}).Files(); err == nil {
		t.Fatal("an empty package name must be refused")
	}

	missing, _ := full.Files()
	delete(missing, MarkerVolumes)
	if _, err := ParseMarkers(missing); err == nil || !strings.Contains(err.Error(), "volumes") {
		t.Fatalf("missing volumes marker: err = %v", err)
	}
	missing, _ = full.Files()
	delete(missing, MarkerClonedFrom)
	if _, err := ParseMarkers(missing); err == nil || !strings.Contains(err.Error(), "cloned-from") {
		t.Fatalf("missing cloned-from marker: err = %v", err)
	}
	if _, err := (Markers{ClonedFrom: CloneOrigin{Source: "a\nb", From: "box"}}).Files(); err == nil {
		t.Fatal("a clone source containing a newline must be refused")
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range []string{"markers/nested/platform", "other/platform", "markers/platform"} {
		data := []byte("x\n")
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	read, err := ReadMarkerTar(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 1 || string(read["platform"]) != "x\n" {
		t.Fatalf("nested entries must be skipped: %v", read)
	}
}
EOF
overlay_probe 'marker codec probe' pkg/containermanager zz_marker_codec_probe_test.go TestMarkerCodecProbe

cat > "$tmp/zz_home_anchor_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHomeAnchorProbe(t *testing.T) {
	if got := ContainerKey("podman", false, "dev"); got != "podman-dev" {
		t.Fatalf("ContainerKey rootless = %q", got)
	}
	if got := ContainerKey("docker", true, "dev"); got != "rootful-docker-dev" {
		t.Fatalf("ContainerKey rootful = %q", got)
	}
	if got := HomeAnchorPath("/h", "podman-dev"); got != "/h/.local/share/otter/containers/podman-dev" {
		t.Fatalf("HomeAnchorPath = %q", got)
	}
	if got := HoldDir("/h"); got != "/h/.local/share/otter/hold" {
		t.Fatalf("HoldDir = %q", got)
	}
	if HoldMountPath != "/usr/lib/otter/hold" {
		t.Fatalf("HoldMountPath = %q", HoldMountPath)
	}

	base := t.TempDir()
	home := filepath.Join(base, "home")
	first := filepath.Join(base, "first")
	second := filepath.Join(base, "second")
	for _, dir := range []string{home, first, second} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	anchor := HomeAnchorPath(home, "podman-dev")
	if err := EnsureHomeAnchor(anchor, first); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if got, err := ResolveHomeAnchor(anchor); err != nil || got != first {
		t.Fatalf("resolve = %q, %v; want %q", got, err, first)
	}
	if err := EnsureHomeAnchor(anchor, second); err != nil {
		t.Fatalf("re-point: %v", err)
	}
	if got, err := ResolveHomeAnchor(anchor); err != nil || got != second {
		t.Fatalf("resolve after re-point = %q, %v; want %q", got, err, second)
	}
	if err := EnsureHomeAnchor(anchor, "relative/dir"); err == nil {
		t.Fatal("a relative target must be refused")
	}
	if err := EnsureHomeAnchor(anchor, filepath.Join(base, "missing")); err == nil {
		t.Fatal("a missing target must be refused")
	}

	plain := HomeAnchorPath(home, "podman-plain")
	if err := os.WriteFile(plain, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := EnsureHomeAnchor(plain, first); err == nil {
		t.Fatal("ensure over a regular file must fail")
	}
	if data, err := os.ReadFile(plain); err != nil || string(data) != "keep" {
		t.Fatalf("regular file was changed: %q, %v", data, err)
	}
	if err := RemoveHomeAnchor(plain); err == nil {
		t.Fatal("removing a regular file must fail")
	}

	dangling := HomeAnchorPath(home, "podman-dangling")
	if err := os.Symlink(filepath.Join(base, "gone"), dangling); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveHomeAnchor(dangling); err == nil || !strings.Contains(err.Error(), "home anchor") {
		t.Fatalf("dangling resolve err = %v", err)
	}
	if _, err := ResolveHomeAnchor(HomeAnchorPath(home, "podman-none")); err == nil || !strings.Contains(err.Error(), "home anchor") {
		t.Fatalf("missing resolve err = %v", err)
	}

	// A shared anchor points at the real home; removing it must never
	// touch what it points at.
	realHome := filepath.Join(base, "realhome")
	if err := os.MkdirAll(realHome, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(realHome, "keep.txt")
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	shared := HomeAnchorPath(home, "podman-shared")
	if err := EnsureHomeAnchor(shared, realHome); err != nil {
		t.Fatal(err)
	}
	if err := RemoveHomeAnchor(shared); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Lstat(shared); !os.IsNotExist(err) {
		t.Fatalf("anchor still present: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("target content was touched: %v", err)
	}
	if err := RemoveHomeAnchor(shared); err != nil {
		t.Fatalf("removing a missing anchor must succeed: %v", err)
	}
}
EOF
overlay_probe 'home anchor probe' pkg/containermanager zz_home_anchor_probe_test.go TestHomeAnchorProbe

cat > "$tmp/zz_oplock_guard_probe_test.go" <<'EOF'
package oplock

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// Nesting comes from the context a Hold returns. Two flows in one process
// that don't share it exclude each other, as two processes do.
func TestOplockGuardProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	key := containermanager.BoxKey{Manager: "nerdctl", ID: "abc"}
	ctx, outer, err := Hold(context.Background(), key, "removing")
	if err != nil {
		t.Fatal(err)
	}

	nested := make(chan error, 1)
	go func() {
		_, inner, err := Hold(ctx, key, "copying")
		if err == nil {
			inner()
		}
		nested <- err
	}()
	select {
	case err := <-nested:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("a Hold on the holder's context blocked")
	}
	if op, held := Current(key); !held || op != "removing" {
		t.Fatalf("the nested release changed the lock: %q %v", op, held)
	}
	if err := Wait(ctx, key); err != nil {
		t.Fatal(err)
	}

	other := make(chan func(), 1)
	go func() {
		_, release, err := Hold(context.Background(), key, "copying")
		if err != nil {
			t.Error(err)
			release = func() {}
		}
		other <- release
	}()
	waited := make(chan error, 1)
	go func() { waited <- Wait(context.Background(), key) }()
	select {
	case <-other:
		t.Fatal("a Hold on another context in this process did not wait")
	case <-waited:
		t.Fatal("a Wait on another context in this process did not wait")
	case <-time.After(300 * time.Millisecond):
	}

	// Another box is not held up by this one.
	unrelated, unrelatedCancel := context.WithTimeout(context.Background(), time.Second)
	defer unrelatedCancel()
	if _, release, err := Hold(unrelated, containermanager.BoxKey{Manager: "nerdctl", ID: "def"}, "copying"); err != nil {
		t.Fatalf("another box waited for this one's lock: %v", err)
	} else {
		release()
	}

	cancelled, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if _, _, err := Hold(cancelled, key, "copying"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled Hold returned %v, want context.Canceled", err)
	}

	outer()
	select {
	case release := <-other:
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("the waiting Hold did not get the lock after the release")
	}
	select {
	case err := <-waited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after the release")
	}
}
EOF
overlay_probe 'operation lock guard probe' pkg/oplock zz_oplock_guard_probe_test.go TestOplockGuardProbe

cat > "$tmp/zz_machine_id_probe_test.go" <<'EOF'
package hoststate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMachineIDProbe(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const id = "0123456789abcdef0123456789abcdef"
	missing := filepath.Join(dir, "missing")
	empty := write("empty", "")
	invalid := write("invalid", "not-an-id\n")
	upper := write("upper", strings.ToUpper(id)+"\n")
	valid := write("valid", id+"\n")
	other := write("other", "fedcba9876543210fedcba9876543210\n")

	got, err := machineIDFrom([]string{missing, empty, invalid, upper, valid, other})
	if err != nil || got != id {
		t.Fatalf("got %q %v, want the first valid ID %q", got, err, id)
	}
	if _, err := machineIDFrom([]string{missing, empty, invalid}); err == nil ||
		!strings.Contains(err.Error(), missing) || !strings.Contains(err.Error(), invalid) {
		t.Fatalf("no valid ID: err = %v, want one naming every file tried", err)
	}

	home := t.TempDir()
	a, b := Dir(home, id), Dir(home, "fedcba9876543210fedcba9876543210")
	if a == b {
		t.Fatal("two machines share a folder")
	}
	if want := filepath.Join(home, ".local", "share", "otter", "hosts", id); a != want {
		t.Fatalf("Dir = %q, want %q", a, want)
	}
}
EOF
overlay_probe 'machine id probe' pkg/hoststate zz_machine_id_probe_test.go TestMachineIDProbe

cat > "$tmp/zz_atomicfile_probe_test.go" <<'EOF'
package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicFileProbe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "made", "here")
	path := filepath.Join(dir, "record.json")
	if err := Write(path, []byte("one\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "two\n" {
		t.Fatalf("got %q %v", data, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info.Mode(), err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o750 {
		t.Fatalf("folder mode: %v %v", info.Mode(), err)
	}

	blocked := filepath.Join(dir, "blocked")
	if err := os.MkdirAll(filepath.Join(blocked, "child"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := Write(blocked, []byte("x"), 0o600); err == nil {
		t.Fatal("replacing a folder succeeded")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "record.json" && e.Name() != "blocked" {
			t.Fatalf("left behind %s", e.Name())
		}
	}
}
EOF
overlay_probe 'atomic file probe' pkg/atomicfile zz_atomicfile_probe_test.go TestAtomicFileProbe

cat > "$tmp/zz_box_record_probe_test.go" <<'EOF'
package hoststate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
)

func TestBoxRecordProbe(t *testing.T) {
	dir := t.TempDir()
	key := containermanager.BoxKey{Manager: "podman", ID: "abc123"}
	if r, ok, err := Load(dir, key); err != nil || ok || !r.Empty() || r.CreationToken != "" {
		t.Fatalf("missing record: %+v %v %v", r, ok, err)
	}

	policy, err := ephemeral.ParsePolicy("idle:2h")
	if err != nil {
		t.Fatal(err)
	}
	created := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	want := Record{
		CreationToken: "tok",
		Locked:        true,
		Ephemeral:     &ephemeral.State{Policy: policy, Created: created, BootID: "boot", Runs: 2},
	}
	if err := Save(dir, key, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := Load(dir, key)
	if err != nil || !ok || got.CreationToken != "tok" || !got.Locked || got.Ephemeral == nil ||
		got.Ephemeral.Policy != policy || !got.Ephemeral.Created.Equal(created) || got.Ephemeral.Runs != 2 {
		t.Fatalf("round trip: %+v %v %v", got, ok, err)
	}
	if _, ok, _ := Load(dir, containermanager.BoxKey{Manager: "podman", Rootful: true, ID: "abc123"}); ok {
		t.Fatal("the rootful box with the same ID reads the rootless box's record")
	}

	path := filepath.Join(dir, "boxes", "podman-abc123.json")
	for name, content := range map[string]string{
		"malformed":      "{",
		"unknown key":    `{"creation_token":"tok","locked":false,"extra":1}`,
		"invalid policy": `{"creation_token":"tok","locked":false,"ephemeral":{"policy":"never","created":"2026-12-10T08:00:00Z","boot_id":"b","runs":0}}`,
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := Load(dir, key); err == nil {
			t.Fatalf("%s record loaded", name)
		}
	}

	target := filepath.Join(dir, "elsewhere.json")
	if err := os.WriteFile(target, []byte(`{"creation_token":"tok","locked":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(dir, key); err == nil {
		t.Fatal("a symlinked record loaded")
	}

	if err := Delete(dir, key); err != nil {
		t.Fatal(err)
	}
	if err := Delete(dir, key); err != nil {
		t.Fatalf("deleting a missing record: %v", err)
	}
	if err := Save(dir, containermanager.BoxKey{Manager: "podman", ID: "../x"}, Record{}); err == nil {
		t.Fatal("a path-like ID was saved")
	}
}
EOF
overlay_probe 'box record probe' pkg/hoststate zz_box_record_probe_test.go TestBoxRecordProbe

cat > "$tmp/zz_box_sessions_probe_test.go" <<'EOF'
package hoststate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/ephemeral"
)

func TestBoxSessionsProbe(t *testing.T) {
	const (
		tokenA = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
		tokenB = "BBBBBBBBBBBBBBBBBBBBBBBBBB"
		tokenC = "CCCCCCCCCCCCCCCCCCCCCCCCCC"
		stray  = "DDDDDDDDDDDDDDDDDDDDDDDDDD"
	)
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	state := ephemeral.NewState(ephemeral.Policy{}, base, "boot")
	if state.Generation == "" || ephemeral.NewState(ephemeral.Policy{}, base, "boot").Generation == state.Generation {
		t.Fatalf("NewState did not start a new generation: %q", state.Generation)
	}
	record := Record{CreationToken: tokenA, Ephemeral: state}
	for _, token := range []string{tokenA, tokenB} {
		if err := record.Admit(token, base); err != nil {
			t.Fatal(err)
		}
	}
	if err := record.Admit(tokenA, base); err == nil {
		t.Fatal("a token was admitted twice")
	}
	if err := record.Admit("../escape", base); err == nil {
		t.Fatal("a path-like token was admitted")
	}

	// A session admitted before the policy changed blocks nothing new but
	// must not count toward the new generation.
	record.Sessions[tokenC] = Session{Generation: "an-older-generation", Reserved: base}

	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(tokenA+".start", `{"token":"`+tokenA+`","pid":42,"start_ticks":7,"boot_id":"b","time":"2026-12-10T09:00:00Z"}`)
	write(tokenA+".end", `{"token":"`+tokenA+`","status":0,"time":"2026-12-10T10:05:00Z"}`)
	write(tokenB+".end", `{"token":"`+tokenB+`","status":1,"time":"2999-01-01T00:00:00Z"}`)
	write(tokenC+".end", `{"token":"`+tokenC+`","status":0,"time":"2026-12-10T10:01:00Z"}`)
	write(stray+".end", `{"token":"`+stray+`","status":0,"time":"2026-12-10T10:01:00Z"}`)
	write(tokenA+".start.bad", `{}`)
	write("."+tokenB+".tmp", `partial`)
	write(stray+".start", `{"token":"`+tokenA+`","pid":1,"start_ticks":1,"boot_id":"b","time":"2026-12-10T10:00:00Z"}`)
	write("EEEEEEEEEEEEEEEEEEEEEEEEEE.end", `{"token":"EEEEEEEEEEEEEEEEEEEEEEEEEE","status":0,"time":"2026-12-10T10:00:00Z","extra":1}`)
	big := make([]byte, maxReceiptSize+10)
	for i := range big {
		big[i] = ' '
	}
	write("FFFFFFFFFFFFFFFFFFFFFFFFFF.end", string(big))
	if err := os.Symlink(filepath.Join(dir, tokenA+".end"), filepath.Join(dir, "GGGGGGGGGGGGGGGGGGGGGGGGGG.end")); err != nil {
		t.Fatal(err)
	}

	receipts, err := ReadReceipts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipts.Starts) != 1 || len(receipts.Ends) != 4 {
		t.Fatalf("read %d starts and %d ends, want 1 and 4: %+v", len(receipts.Starts), len(receipts.Ends), receipts)
	}
	if len(receipts.Invalid) != 5 {
		t.Fatalf("invalid receipts %v, want the mismatched, extra-field, oversized, linked and misnamed ones", receipts.Invalid)
	}

	now := base.Add(10 * time.Minute)
	if !record.Reconcile(receipts, now) {
		t.Fatal("Reconcile changed nothing")
	}
	if len(record.Sessions) != 0 {
		t.Fatalf("sessions left open: %+v", record.Sessions)
	}
	// Two ends seen at once both count; the older generation's doesn't.
	if record.Ephemeral.Runs != 2 {
		t.Fatalf("runs %d, want 2", record.Ephemeral.Runs)
	}
	// A guest time in the future is clamped to now.
	if !record.Ephemeral.LastSessionEnd.Equal(now) {
		t.Fatalf("last session end %v, want %v", record.Ephemeral.LastSessionEnd, now)
	}
	// The same receipts again count nothing.
	if record.Reconcile(receipts, now.Add(time.Minute)) || record.Ephemeral.Runs != 2 {
		t.Fatalf("a duplicate receipt counted: runs %d", record.Ephemeral.Runs)
	}

	// A start receipt clamps an early guest time to the reservation.
	if err := record.Admit(tokenA, now); err != nil {
		t.Fatal(err)
	}
	only := Receipts{Starts: map[string]StartReceipt{tokenA: receipts.Starts[tokenA]}}
	if !record.Reconcile(only, now) {
		t.Fatal("a start receipt changed nothing")
	}
	if got := record.Sessions[tokenA]; !got.Started.Equal(now) || got.PID != 42 || got.StartTicks != 7 {
		t.Fatalf("started session %+v", got)
	}
	if !record.Retire(tokenA) || record.Retire(tokenA) || record.Ephemeral.Runs != 2 {
		t.Fatal("Retire counted the session or retired it twice")
	}

	// A box that is not ephemeral still tracks its sessions.
	plain := Record{CreationToken: tokenA}
	if err := plain.Admit(tokenB, base); err != nil || plain.Empty() || plain.Sessions[tokenB].Generation != "" {
		t.Fatalf("plain admission: %v %+v", err, plain)
	}
	if !plain.Complete(tokenB, base, now) || !plain.Empty() {
		t.Fatalf("plain completion left %+v", plain)
	}

	for i := range maxSessions {
		token := []byte("AAAAAAAAAAAAAAAAAAAAAAAAAA")
		token[0], token[1] = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"[i%26], "ABCDEFGHIJKLMNOPQRSTUVWXYZ"[i/26]
		if err := plain.Admit(string(token), base); err != nil {
			t.Fatal(err)
		}
	}
	if err := plain.Admit("ZZZZZZZZZZZZZZZZZZZZZZZZZZ", base); err != ErrTooManySessions {
		t.Fatalf("admission past the limit returned %v", err)
	}
	// A record full of started sessions, every field at its longest, can
	// still be saved and read back.
	full := Record{CreationToken: tokenA, Sessions: map[string]Session{}}
	for token := range plain.Sessions {
		full.Sessions[token] = Session{
			Generation: state.Generation, Reserved: base.Add(time.Nanosecond), Started: base.Add(time.Nanosecond),
			PID: 4194304, StartTicks: 1 << 62, BootID: "0f5d5e6c-6a53-4f6e-9d9b-8a1f4f1f2c3e",
		}
	}
	fullDir := t.TempDir()
	fullKey := containermanager.BoxKey{Manager: "docker", Rootful: true, ID: strings.Repeat("f", 64)}
	if err := Save(fullDir, fullKey, full); err != nil {
		t.Fatal(err)
	}
	if loaded, _, err := Load(fullDir, fullKey); err != nil || len(loaded.Sessions) != maxSessions {
		t.Fatalf("a full record read back %d sessions: %v", len(loaded.Sessions), err)
	}

	// Sessions survive a save and load.
	machine := t.TempDir()
	key := containermanager.BoxKey{Manager: "docker", ID: "abc123"}
	saved := Record{CreationToken: tokenA}
	if err := saved.Admit(tokenB, base); err != nil {
		t.Fatal(err)
	}
	if err := Save(machine, key, saved); err != nil {
		t.Fatal(err)
	}
	loaded, ok, err := Load(machine, key)
	if err != nil || !ok || !loaded.Sessions[tokenB].Reserved.Equal(base) {
		t.Fatalf("loaded %+v, %v", loaded, err)
	}

	if _, err := ReceiptDir(machine, "../x"); err == nil {
		t.Fatal("ReceiptDir accepted a path-like token")
	}
	if got, err := ReceiptDir(machine, tokenA); err != nil || got != filepath.Join(machine, "receipts", tokenA) {
		t.Fatalf("ReceiptDir = %q, %v", got, err)
	}
	if err := RemoveReceipts(dir, []string{tokenA + ".end", "missing"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, tokenA+".end")); !os.IsNotExist(err) {
		t.Fatal("RemoveReceipts kept the receipt")
	}
}
EOF
overlay_probe 'box sessions probe' pkg/hoststate zz_box_sessions_probe_test.go TestBoxSessionsProbe

cat > "$tmp/zz_receipt_claim_probe_test.go" <<'EOF'
package hoststate

import (
	"errors"
	"testing"
	"time"
)

// A token is claimed once: by the session that starts, or by the host that
// revokes it. A revoked token never starts its session.
func TestReceiptClaimProbe(t *testing.T) {
	const started, revoked = "AAAAAAAAAAAAAAAAAAAAAAAAAA", "BBBBBBBBBBBBBBBBBBBBBBBBBB"
	dir := t.TempDir()
	start := StartReceipt{Token: started, PID: 42, StartTicks: 7, BootID: "b", Time: time.Now()}
	if err := WriteStart(dir, start); err != nil {
		t.Fatal(err)
	}
	if ok, err := Revoke(dir, started); ok || err != nil {
		t.Fatalf("revoking a started session: %v %v", ok, err)
	}
	if err := WriteStart(dir, start); !errors.Is(err, ErrRevoked) {
		t.Fatalf("a second start of one token: %v", err)
	}
	if ok, err := Revoke(dir, revoked); !ok || err != nil {
		t.Fatalf("Revoke: %v %v", ok, err)
	}
	if err := WriteStart(dir, StartReceipt{Token: revoked, PID: 43, Time: time.Now()}); !errors.Is(err, ErrRevoked) {
		t.Fatalf("a revoked session started: %v", err)
	}
	if _, err := Revoke(dir, "../x"); err == nil {
		t.Fatal("Revoke accepted a path-like token")
	}

	receipts, err := ReadReceipts(dir)
	if err != nil || len(receipts.Invalid) != 0 || !receipts.Starts[revoked].Revoked || receipts.Starts[started].PID != 42 {
		t.Fatalf("receipts %+v, %v", receipts, err)
	}
	now := time.Now()
	record := Record{}
	for _, token := range []string{started, revoked} {
		if err := record.Admit(token, now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	record.Reconcile(receipts, now)
	if record.Sessions[started].Started.IsZero() || !record.Sessions[revoked].Started.IsZero() {
		t.Fatalf("sessions after reconcile: %+v", record.Sessions)
	}

	if ticks, err := SelfStart(); err != nil || ticks == 0 {
		t.Errorf("SelfStart: %d %v", ticks, err)
	}
}
EOF
overlay_probe 'receipt claim probe' pkg/hoststate zz_receipt_claim_probe_test.go TestReceiptClaimProbe

cat > "$tmp/zz_owner_labels_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// Every box carries its owner's UID and its creation token, which a
// daemon checks before it removes the box.
func TestOwnerLabelsProbe(t *testing.T) {
	base := t.TempDir()
	home, scripts, bin := filepath.Join(base, "home"), filepath.Join(base, "scripts"), filepath.Join(base, "bin")
	for _, dir := range []string{home, scripts, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")
	log := filepath.Join(base, "argv")
	t.Setenv("PROBE_ENGINE_LOG", log)
	binary := filepath.Join(bin, "podman")
	inspect := `[{"Id":"cid","Created":"2026-01-01T00:00:00Z","Image":"img","State":{"Status":"exited"},` +
		`"Config":{"Image":"example/image","Hostname":"box","Labels":{"otter.managed_container":"1",` +
		`"otter.owner_uid":"1234","otter.creation_token":"tok"},"Env":["HOME=/home/tester"]},"HostConfig":{}}]`
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$PROBE_ENGINE_LOG\"\n" +
		"case \"$1 $2\" in *inspect*) printf '%s\\n' '" + inspect + "' ;; esac\nexit 0\n"
	if err := os.WriteFile(binary, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	manager := &Podman{engine: engine{binary: binary}}
	opts := containermanager.CreateOptions{
		ContainerName: "box", ContainerImage: "example/image", ContainerShell: "/bin/bash",
		ImageVariant: "generic", ScriptsDir: scripts, TargetUserHome: home, CreationToken: "tok",
	}
	if err := manager.Create(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--label otter.owner_uid=" + strconv.Itoa(os.Getuid()),
		"--label otter.creation_token=tok",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("create argv missing %s: %s", want, raw)
		}
	}
	got, err := manager.InspectContainer(context.Background(), "box")
	if err != nil {
		t.Fatal(err)
	}
	if got.OwnerUID != "1234" || got.CreationToken != "tok" {
		t.Errorf("inspect read owner %q token %q, want 1234 and tok", got.OwnerUID, got.CreationToken)
	}
}
EOF
overlay_probe 'owner labels probe' pkg/containermanager/providers zz_owner_labels_probe_test.go TestOwnerLabelsProbe

cat > "$tmp/zz_create_home_anchor_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestCreateCommandHomeAnchorProbe(t *testing.T) {
	for _, engineName := range []string{"podman", "docker", "nerdctl"} {
		for _, custom := range []bool{false, true} {
			name := engineName
			if custom {
				name += "/custom"
			}
			t.Run(name, func(t *testing.T) {
				base := t.TempDir()
				home := filepath.Join(base, "home")
				bin := filepath.Join(base, "bin")
				for _, dir := range []string{home, bin} {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				t.Setenv("HOME", home)
				t.Setenv("USER", "tester")
				log := filepath.Join(base, "create.args")
				stub := filepath.Join(bin, engineName)
				script := "#!/usr/bin/env bash\nif [[ \"$1\" == create ]]; then printf '%s\\n' \"$@\" > " + log + "; fi\nexit 0\n"
				if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				opts := containermanager.CreateOptions{
					ContainerName:  "box",
					ContainerImage: "example/image",
					ContainerShell: "/bin/bash",
					TargetUserHome: home,
					ScriptsDir:     filepath.Join(base, "scripts"),
					ReceiptDir:     filepath.Join(base, "receipts"),
				}
				wantTarget := home
				if custom {
					opts.ContainerUserCustomHome = filepath.Join(home, "boxhome")
					wantTarget = opts.ContainerUserCustomHome
				}
				var err error
				switch engineName {
				case "podman":
					err = (&Podman{engine: engine{binary: stub}}).Create(context.Background(), opts)
				case "docker":
					err = (&Docker{engine: engine{binary: stub}}).Create(context.Background(), opts)
				case "nerdctl":
					err = (&Nerdctl{engine: engine{binary: stub}}).Create(context.Background(), opts)
				}
				if err != nil {
					t.Fatalf("Create: %v", err)
				}
				data, err := os.ReadFile(log)
				if err != nil {
					t.Fatalf("create was not run: %v", err)
				}
				args := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")

				key := containermanager.ContainerKey(engineName, false, "box")
				anchor := containermanager.HomeAnchorPath(home, key)
				if got, err := containermanager.ResolveHomeAnchor(anchor); err != nil || got != wantTarget {
					t.Fatalf("anchor resolves to %q (%v), want %q", got, err, wantTarget)
				}
				userHome := "/home/" + os.Getenv("USER")
				hasPair := func(flag, value string) bool {
					for i := 0; i+1 < len(args); i++ {
						if args[i] == flag && args[i+1] == value {
							return true
						}
					}
					return false
				}
				if !hasPair("--volume", anchor+":"+userHome+containermanager.BindPropagation()) {
					t.Errorf("no anchor mount at %s in %v", userHome, args)
				}
				if !hasPair("--volume", containermanager.HoldDir(home)+":"+containermanager.HoldMountPath+":ro") {
					t.Errorf("no hold mount in %v", args)
				}
				if !hasPair("--volume", opts.ReceiptDir+":"+containermanager.ReceiptMountPath) {
					t.Errorf("no writable receipt mount in %v", args)
				}
				if !hasPair("--hold-key", key) {
					t.Errorf("no --hold-key %s in %v", key, args)
				}
				if !hasPair("--volume", filepath.Dir(anchor)+":"+containermanager.AnchorMountPath+":ro") {
					t.Errorf("anchors directory not mounted at %s in %v", containermanager.AnchorMountPath, args)
				}
				if !hasPair("--env", "HOME="+userHome) {
					t.Errorf("HOME is not %s in %v", userHome, args)
				}
				if !hasPair("--home", userHome) {
					t.Errorf("otter-init --home is not %s in %v", userHome, args)
				}
				for _, arg := range args {
					for _, banned := range []string{"OTTER_CUSTOM_HOME", "OTTER_HOME_ANCHOR", "--pre-init-hooks", "--additional-packages", "/var/home"} {
						if strings.Contains(arg, banned) {
							t.Errorf("create still passes %q (%q)", banned, arg)
						}
					}
				}
				if slices.Contains(args, "--") {
					t.Errorf("create still passes a post-init hook after --: %v", args)
				}
				if info, err := os.Stat(containermanager.HoldDir(home)); err != nil || !info.IsDir() {
					t.Errorf("hold dir not created: %v", err)
				}
			})
		}
	}

	// A shell started under the host home's ostree path lands at the same
	// place under the container home.
	base := t.TempDir()
	hostHome := filepath.Join(base, "var", "home", "u")
	proj := filepath.Join(hostHome, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)
	if got, err := containermanager.GetWorkDir(hostHome, "/home/u", false, false); err != nil || got != "/home/u/proj" {
		t.Fatalf("GetWorkDir = %q, %v", got, err)
	}
}
EOF
overlay_probe 'create command home anchor probe' pkg/containermanager/providers zz_create_home_anchor_probe_test.go TestCreateCommandHomeAnchorProbe

cat > "$tmp/zz_nerdctl_quick_start_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestNerdctlQuickStartProbe(t *testing.T) {
	setup := func(t *testing.T, root, failCopy bool) (*Nerdctl, string, string) {
		t.Helper()
		base := t.TempDir()
		home := filepath.Join(base, "home")
		bin := filepath.Join(base, "bin")
		for _, dir := range []string{home, bin} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("HOME", home)
		t.Setenv("USER", "tester")
		log := filepath.Join(base, "calls.log")
		key := containermanager.ContainerKey("nerdctl", root, "box")
		hold := filepath.Join(containermanager.HoldDir(home), key)
		fail := ""
		if failCopy {
			fail = "exit 1"
		}
		script := `#!/usr/bin/env bash
printf '%s\n' "$*" >> ` + log + `
case "$1" in
container) [[ "$4" == json ]] && printf '{"Id":"cid","State":{"Status":"exited","ExitCode":70},"Config":{}}' ;;
image) exit 1 ;;
cp)
    if [[ -f ` + hold + ` ]]; then printf 'hold=%s\n' "$(cat ` + hold + `)" >> ` + log + `; else echo hold=none >> ` + log + `; fi
    ` + fail + `
    [[ "$3" == - ]] && cat > /dev/null
    ;;
esac
exit 0
`
		stub := filepath.Join(bin, "nerdctl")
		if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		sudo := filepath.Join(bin, "fakesudo")
		if err := os.WriteFile(sudo, []byte("#!/bin/sh\nexec \"$@\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return &Nerdctl{engine: engine{binary: stub, root: root, sudoCommand: sudo}}, log, hold
	}
	calls := func(t *testing.T, log string) []string {
		t.Helper()
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			switch fields := strings.Fields(line); {
			case strings.HasPrefix(line, "hold="):
				out = append(out, line)
			case len(fields) > 0 && (fields[0] == "start" || fields[0] == "stop" || fields[0] == "cp"):
				out = append(out, fields[0])
			}
		}
		return out
	}
	files := map[string][]byte{containermanager.MarkerPlatform: []byte("linux/amd64\n")}

	t.Run("rootless", func(t *testing.T) {
		n, log, hold := setup(t, false, false)
		if err := n.WriteMarkers(context.Background(), "box", files); err != nil {
			t.Fatalf("WriteMarkers: %v", err)
		}
		if got, want := strings.Join(calls(t, log), ","), "start,cp,hold=70,stop"; got != want {
			t.Fatalf("calls %q, want %q", got, want)
		}
		if _, err := os.Stat(hold); !os.IsNotExist(err) {
			t.Fatalf("hold file left behind: %v", err)
		}
	})
	t.Run("rootful", func(t *testing.T) {
		n, log, _ := setup(t, true, false)
		if err := n.WriteMarkers(context.Background(), "box", files); err != nil {
			t.Fatalf("WriteMarkers: %v", err)
		}
		if got, want := strings.Join(calls(t, log), ","), "cp,hold=none"; got != want {
			t.Fatalf("calls %q, want %q", got, want)
		}
	})
	t.Run("copy fails", func(t *testing.T) {
		n, log, hold := setup(t, false, true)
		if err := n.WriteMarkers(context.Background(), "box", files); err == nil {
			t.Fatal("a failed copy must be reported")
		}
		if got, want := strings.Join(calls(t, log), ","), "start,cp,hold=70,stop"; got != want {
			t.Fatalf("calls %q, want %q", got, want)
		}
		if _, err := os.Stat(hold); !os.IsNotExist(err) {
			t.Fatalf("hold file left behind: %v", err)
		}
	})
	t.Run("copy cancelled", func(t *testing.T) {
		n, log, hold := setup(t, false, false)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		err := n.withQuickStart(ctx, "box", func() error {
			cancel()
			return ctx.Err()
		})
		if err == nil {
			t.Fatal("a cancelled copy must be reported")
		}
		if got, want := strings.Join(calls(t, log), ","), "start,stop"; got != want {
			t.Fatalf("calls %q, want %q", got, want)
		}
		if _, err := os.Stat(hold); !os.IsNotExist(err) {
			t.Fatalf("hold file left behind: %v", err)
		}
	})
}
EOF
overlay_probe 'nerdctl quick start probe' pkg/containermanager/providers zz_nerdctl_quick_start_probe_test.go TestNerdctlQuickStartProbe

cat > "$tmp/zz_read_create_record_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

type recordProbeManager struct {
	containermanager.ContainerManager
	inspect *containermanager.InspectResult
	files   map[string][]byte
}

func (m *recordProbeManager) Name() string { return "podman" }

func (m *recordProbeManager) InspectContainer(context.Context, string) (*containermanager.InspectResult, error) {
	return m.inspect, nil
}

func (m *recordProbeManager) ReadMarkers(context.Context, string) (map[string][]byte, error) {
	return m.files, nil
}

// probeReadCreateRecord reads box's record as otter does after its inspect.
func probeReadCreateRecord(mgr containermanager.ContainerManager, desktop string) (*CreateRecord, error) {
	inspect, err := mgr.InspectContainer(context.Background(), "box")
	if err != nil {
		return nil, err
	}
	record, _, err := readCreateRecord(context.Background(), mgr, inspect, "podman", "box", false, desktop)
	return record, err
}

func TestReadCreateRecordProbe(t *testing.T) {
	markers := containermanager.Markers{
		Platform:        "linux/arm64",
		Volumes:         []string{"/data/my dir:/mnt/x:ro", "vol:/v"},
		OCIImage:        "ghcr.io/reynard-linux/ubuntu-otr:lts",
		ExtraPackages:   []string{"git", "vim"},
		PreInitHooks:    "echo pre\necho 'two'",
		PostInitHooks:   "echo post",
		AdditionalFlags: []string{"--env=A=b c"},
	}
	files, err := markers.Files()
	if err != nil {
		t.Fatal(err)
	}
	inspect := &containermanager.InspectResult{
		ContainerImage:            "localhost/box:20261208T000000.000000000",
		ContainerHostname:         "boxhost",
		ContainerShell:            "/usr/bin/zsh",
		ContainerCustomHomeSource: "/data/boxhome",
		Memory:                    "512mb",
		CPUThreads:                2,
		Swap:                      "1024mb",
		Cpuset:                    "0-1",
		PidsLimit:                 256,
		GPU:                       "nvidia",
		Init:                      true,
		UsernsNoLimit:             true,
		Nopasswd:                  true,
		UnshareIPC:                true,
		UnshareTmpfs:              true,
	}
	desktop := t.TempDir()
	if err := os.MkdirAll(filepath.Join(desktop, "applications"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(desktop, "applications", "podman-box.desktop"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := &recordProbeManager{inspect: inspect, files: files}

	got, err := probeReadCreateRecord(mgr, desktop)
	if err != nil {
		t.Fatalf("read the record: %v", err)
	}
	want := &CreateRecord{
		Image:           "ghcr.io/reynard-linux/ubuntu-otr:lts",
		Hostname:        "boxhost",
		Platform:        "linux/arm64",
		Shell:           "zsh",
		GPU:             "nvidia",
		Home:            "/data/boxhome",
		Volumes:         []string{"/data/my dir:/mnt/x:ro", "vol:/v"},
		AdditionalFlags: []string{"--env=A=b c"},
		ExtraPackages:   []string{"git", "vim"},
		PreInitHooks:    "echo pre\necho 'two'",
		PostInitHooks:   "echo post",
		Memory:          "512m",
		Swap:            "1024m",
		Cpuset:          "0-1",
		CPUThreads:      2,
		PidsLimit:       256,
		Init:            true,
		UsernsNoLimit:   true,
		Nopasswd:        true,
		Entry:           true,
		Unshare:         RecordUnshare{IPC: true, Tmpfs: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("record:\n got %+v\nwant %+v", got, want)
	}

	if err := os.Remove(filepath.Join(desktop, "applications", "podman-box.desktop")); err != nil {
		t.Fatal(err)
	}
	if got, err := probeReadCreateRecord(mgr, desktop); err != nil || got.Entry {
		t.Fatalf("no desktop entry: entry=%v err=%v", got != nil && got.Entry, err)
	}

	delete(mgr.files, containermanager.MarkerPlatform)
	if _, err := probeReadCreateRecord(mgr, desktop); err == nil ||
		!strings.Contains(err.Error(), "platform") {
		t.Fatalf("missing marker: err = %v", err)
	}
}
EOF
overlay_probe 'read create record probe' pkg/commands zz_read_create_record_probe_test.go TestReadCreateRecordProbe

cat > "$tmp/zz_swap_limit_probe_test.go" <<'EOF'
package containermanager

import (
	"strings"
	"testing"
)

func TestSwapLimitProbe(t *testing.T) {
	for _, tc := range []struct{ memory, swap, want string }{
		{"512m", "1g", "1610612736"},
		{"2g", "0", "2147483648"},
		{"1g", "256m", "1342177280"},
	} {
		got, err := SwapLimit(tc.memory, tc.swap)
		if err != nil || got != tc.want {
			t.Errorf("SwapLimit(%q, %q) = %q, %v; want %q", tc.memory, tc.swap, got, err, tc.want)
		}
	}
	if _, err := SwapLimit("", "1g"); err == nil || !strings.Contains(err.Error(), "--swap needs --memory") {
		t.Errorf("swap without memory: %v", err)
	}
	for _, bad := range []string{"1x", "-1g", "g", "1.5g", "8589934591g", "17179869183g"} {
		if _, err := SwapLimit("1g", bad); err == nil {
			t.Errorf("swap %q was accepted", bad)
		}
	}
	if got, err := SwapLimit("1g", ""); err != nil || got != "" {
		t.Errorf("no swap: %q, %v", got, err)
	}
}
EOF
overlay_probe 'swap limit probe' pkg/containermanager zz_swap_limit_probe_test.go TestSwapLimitProbe

cat > "$tmp/zz_manifest_limits_probe_test.go" <<'EOF'
package manifest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestManifestResourceLimitsProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manifest.toml")
	body := `[[container]]
name = "base"
image = "alpine"
hardware.memory = "1g"
hardware.swap = "512m"
hardware.cpuset = "0-1"
hardware.pids-limit = 128

[[container]]
name = "inherits"
image = "alpine"
include = "base"

[[container]]
name = "own"
image = "alpine"
include = "base"
hardware.swap = "0"
hardware.cpuset = "2"
hardware.pids-limit = 64
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	items, err := Parse(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Hardware{}
	for _, item := range items {
		got[item.Name] = item.Hardware
	}
	for name, want := range map[string][3]any{
		"base":     {"512m", "0-1", 128},
		"inherits": {"512m", "0-1", 128},
		"own":      {"0", "2", 64},
	} {
		h := got[name]
		if h.Swap != want[0] || h.Cpuset != want[1] || h.PidsLimit != want[2] {
			t.Errorf("%s: swap %q cpuset %q pids-limit %d, want %v", name, h.Swap, h.Cpuset, h.PidsLimit, want)
		}
	}
}
EOF
overlay_probe 'manifest resource limits probe' pkg/manifest zz_manifest_limits_probe_test.go TestManifestResourceLimitsProbe

cat > "$tmp/zz_create_failure_anchor_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// A failed engine create leaves no home anchor behind.
func TestCreateFailureRemovesAnchorProbe(t *testing.T) {
	for _, engineName := range []string{"podman", "docker", "nerdctl"} {
		t.Run(engineName, func(t *testing.T) {
			base := t.TempDir()
			home := filepath.Join(base, "home")
			bin := filepath.Join(base, "bin")
			for _, dir := range []string{home, bin} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("HOME", home)
			t.Setenv("USER", "tester")
			stub := filepath.Join(bin, engineName)
			script := "#!/usr/bin/env bash\nif [[ \"$1\" == create ]]; then echo 'unknown flag' >&2; exit 1; fi\nexit 0\n"
			if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			opts := containermanager.CreateOptions{
				ContainerName:           "box",
				ContainerImage:          "example/image",
				ContainerShell:          "/bin/bash",
				TargetUserHome:          home,
				ContainerUserCustomHome: filepath.Join(home, "boxhome"),
				ScriptsDir:              filepath.Join(base, "scripts"),
			}
			var err error
			switch engineName {
			case "podman":
				err = (&Podman{engine: engine{binary: stub}}).Create(context.Background(), opts)
			case "docker":
				err = (&Docker{engine: engine{binary: stub}}).Create(context.Background(), opts)
			case "nerdctl":
				err = (&Nerdctl{engine: engine{binary: stub}}).Create(context.Background(), opts)
			}
			if err == nil {
				t.Fatal("Create succeeded with a failing engine")
			}
			anchor := containermanager.HomeAnchorPath(home, containermanager.ContainerKey(engineName, false, "box"))
			if _, err := os.Lstat(anchor); !os.IsNotExist(err) {
				t.Fatalf("anchor %s survived a failed create (%v)", anchor, err)
			}
			if _, err := os.Stat(opts.ContainerUserCustomHome); err != nil {
				t.Fatalf("custom home was removed: %v", err)
			}
		})
	}
}
EOF
overlay_probe 'create failure removes anchor probe' pkg/containermanager/providers zz_create_failure_anchor_probe_test.go TestCreateFailureRemovesAnchorProbe

cat > "$tmp/zz_never_started_status_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// nerdctl reports no status for a box that has never started. otter reads
// it as created, in the status-only and the full inspect alike, and the box
// exists: start must not refuse it as uninspectable.
func TestNeverStartedStatusProbe(t *testing.T) {
	stub := filepath.Join(t.TempDir(), "nerdctl")
	script := `#!/usr/bin/env bash
[[ "$1 $2" == "container inspect" ]] || exit 1
if [[ "$4" == json ]]; then
    printf '[{"Id":"id","Name":"box","State":{"Status":""},"Config":{"Labels":{}}}]\n'
else
    printf '\n'
fi
`
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	n := &Nerdctl{engine: engine{binary: stub}}
	ctx := context.Background()
	if status, err := n.containerStatus(ctx, "box"); err != nil || status != containermanager.CreatedStatus {
		t.Errorf("containerStatus = %q, %v; want %q", status, err, containermanager.CreatedStatus)
	}
	if !n.Exists(ctx, "box") {
		t.Error("a never-started box does not exist")
	}
	result, err := n.InspectContainer(ctx, "box")
	if err != nil || result.ContainerStatus != containermanager.CreatedStatus {
		t.Errorf("InspectContainer = %+v, %v; want status %q", result, err, containermanager.CreatedStatus)
	}
}
EOF
overlay_probe 'never-started status probe' pkg/containermanager/providers zz_never_started_status_probe_test.go TestNeverStartedStatusProbe

cat > "$tmp/zz_nerdctl_quick_start_copies_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every copy from or into a stopped rootless-nerdctl container goes through
// the quick start, not only the marker copies: the lock probe and the
// os-release copy too.
func TestNerdctlQuickStartCopiesProbe(t *testing.T) {
	cases := map[string]func(*Nerdctl, string) error{
		"copy from": func(n *Nerdctl, dir string) error {
			return n.CopyFromContainer(context.Background(), "box", "/etc/os-release", filepath.Join(dir, "os-release"))
		},
		"copy to": func(n *Nerdctl, dir string) error {
			return n.WriteToContainer(context.Background(), "box", filepath.Join(dir, "lock"), "/usr/lib/otter/container.borked")
		},
		"file exists": func(n *Nerdctl, _ string) error {
			exists, err := n.FileExistsInContainer(context.Background(), "box", "/usr/lib/otter/container.borked")
			if err == nil && !exists {
				t.Error("FileExistsInContainer reported the file absent")
			}
			return err
		},
	}
	for name, call := range cases {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			home := filepath.Join(base, "home")
			bin := filepath.Join(base, "bin")
			for _, dir := range []string{home, bin} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("HOME", home)
			t.Setenv("USER", "tester")
			log := filepath.Join(base, "calls.log")
			running := filepath.Join(base, "running")
			script := `#!/usr/bin/env bash
case "$1" in
container) [[ "$4" == json ]] && printf '{"Id":"cid","State":{"Status":"exited","ExitCode":0},"Config":{}}'; exit 0 ;;
image) exit 1 ;;
start) touch ` + running + ` ;;
stop) rm -f ` + running + ` ;;
cp|exec)
    if [[ ! -f ` + running + ` ]]; then
        echo "$1 on a stopped container" >> ` + log + `
        echo 'time="x" level=fatal msg="unable to copy: cannot use cp with stopped containers in rootless mode"' >&2
        exit 1
    fi
    [[ "$1" == exec ]] && echo OTTER_FILE_PRESENT
    [[ "$1" == cp && "$3" == - ]] && cat > /dev/null
    ;;
esac
echo "$1" >> ` + log + `
exit 0
`
			stub := filepath.Join(bin, "nerdctl")
			if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(base, "lock"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			n := &Nerdctl{engine: engine{binary: stub}}
			if err := call(n, base); err != nil {
				t.Fatalf("call failed: %v", err)
			}
			data, _ := os.ReadFile(log)
			got := strings.Join(strings.Fields(string(data)), ",")
			if !strings.HasPrefix(got, "start,") || !strings.HasSuffix(got, ",stop") || strings.Contains(got, "stopped") {
				t.Fatalf("calls %q: the copy did not run inside a quick start", got)
			}
		})
	}
}
EOF
overlay_probe 'nerdctl quick start covers every copy probe' pkg/containermanager/providers zz_nerdctl_quick_start_copies_probe_test.go TestNerdctlQuickStartCopiesProbe

cat > "$tmp/zz_home_mapping_marker_probe_test.go" <<'EOF'
package containermanager

import (
	"strings"
	"testing"
)

func TestHomeMappingMarkerProbe(t *testing.T) {
	files, err := Markers{HomeMapping: "fuse"}.Files()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(files[MarkerHomeMapping]); got != "fuse\n" {
		t.Fatalf("home-mapping marker = %q, want %q", got, "fuse\n")
	}
	files, err = Markers{}.Files()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files[MarkerHomeMapping]; ok {
		t.Fatal("an empty choice still wrote the home-mapping marker")
	}
	parsed, err := ParseMarkers(files)
	if err != nil {
		t.Fatalf("the seven markers alone: %v", err)
	}
	if parsed.HomeMapping != "" {
		t.Fatalf("absent home-mapping parsed as %q", parsed.HomeMapping)
	}
	files[MarkerHomeMapping] = []byte("acl\n")
	if parsed, err = ParseMarkers(files); err != nil || parsed.HomeMapping != HomeMappingACL {
		t.Fatalf("home-mapping parsed as %q (%v)", parsed.HomeMapping, err)
	}
	for _, v := range []string{HomeMappingAuto, HomeMappingACL, HomeMappingFUSE, HomeMappingChown} {
		if err := ValidHomeMapping(v); err != nil {
			t.Fatalf("ValidHomeMapping(%q): %v", v, err)
		}
	}
	for _, v := range []string{"bindfs", "", "ACL"} {
		err := ValidHomeMapping(v)
		if err == nil || !strings.Contains(err.Error(), "auto, acl, fuse, chown") {
			t.Fatalf("ValidHomeMapping(%q) = %v", v, err)
		}
	}
	if _, err := (Markers{HomeMapping: "a\nb"}).Files(); err == nil {
		t.Fatal("a multi-line home-mapping was accepted")
	}
}
EOF
overlay_probe 'home mapping marker probe' pkg/containermanager zz_home_mapping_marker_probe_test.go TestHomeMappingMarkerProbe

cat > "$tmp/zz_home_mapping_record_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

type homeMappingRecordManager struct {
	containermanager.ContainerManager
	files map[string][]byte
}

func (m *homeMappingRecordManager) ReadMarkers(context.Context, string) (map[string][]byte, error) {
	return m.files, nil
}

func TestHomeMappingRecordProbe(t *testing.T) {
	files, err := containermanager.Markers{HomeMapping: "acl"}.Files()
	if err != nil {
		t.Fatal(err)
	}
	files[containermanager.MarkerHomeMapped] = []byte("fuse\n")
	files[containermanager.MarkerHomeFallback] = []byte("acl: the filesystem has no POSIX ACLs\n")
	mgr := &homeMappingRecordManager{files: files}
	inspect := &containermanager.InspectResult{}
	record, got, err := readCreateRecord(context.Background(), mgr, inspect, "nerdctl", "box", false, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if record.HomeMapping != "acl" {
		t.Fatalf("record.HomeMapping = %q", record.HomeMapping)
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"home_mapping":"acl"`) {
		t.Fatalf("record JSON lacks home_mapping: %s", data)
	}

	status := readHomeMappingStatus(got)
	if status.InUse != "fuse" || status.Fallback != "acl: the filesystem has no POSIX ACLs" {
		t.Fatalf("status = %+v", status)
	}
	rows := inspectRows(inspect, record, status, InspectOptions{ContainerName: "box"}, "running", false)
	want := map[string]string{
		"Home Mapping":        "acl",
		"Home Mapping In Use": "fuse (acl: the filesystem has no POSIX ACLs)",
	}
	for _, row := range rows {
		if value, ok := want[row.key]; ok {
			if row.value != value {
				t.Fatalf("row %s = %q, want %q", row.key, row.value, value)
			}
			delete(want, row.key)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing rows: %v", want)
	}

	// No choice recorded: the engine maps users itself, and inspect says nothing.
	plain, err := containermanager.Markers{}.Files()
	if err != nil {
		t.Fatal(err)
	}
	mgr.files = plain
	record, got, err = readCreateRecord(context.Background(), mgr, inspect, "podman", "box", false, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	status = readHomeMappingStatus(got)
	for _, row := range inspectRows(inspect, record, status, InspectOptions{ContainerName: "box"}, "running", false) {
		if strings.HasPrefix(row.key, "Home Mapping") {
			t.Fatalf("unexpected row %s = %q without a choice", row.key, row.value)
		}
	}
}
EOF
overlay_probe 'home mapping record probe' pkg/commands zz_home_mapping_record_probe_test.go TestHomeMappingRecordProbe

cat > "$tmp/zz_home_mapping_backup_probe_test.go" <<'EOF'
package backupfmt

import (
	"bytes"
	"strings"
	"testing"
)

func TestHomeMappingBackupProbe(t *testing.T) {
	m := Manifest{
		Kind: Kind, Profile: ProfileOCL, Version: Version, CreatedAt: "2026-11-29T16:00:00Z",
		Source: Source{
			Name: "dev", Image: "example/image:latest", Manager: "nerdctl", Hostname: "h",
			Shell: "bash", HomeIncludedReason: "none", Volumes: []string{}, AdditionalFlags: []string{},
			ExtraPackages: []string{}, HomeMapping: "fuse",
		},
		Exports: []ExportRecord{},
	}
	data, err := marshalStrictJSON(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseManifestJSON(data)
	if err != nil {
		t.Fatalf("valid manifest rejected: %v\n%s", err, data)
	}
	if got.Source.HomeMapping != "fuse" {
		t.Fatalf("home_mapping read as %q", got.Source.HomeMapping)
	}
	for _, v := range []string{"", "auto", "acl", "chown"} {
		m.Source.HomeMapping = v
		if data, err = marshalStrictJSON(m); err != nil {
			t.Fatal(err)
		}
		if _, err := parseManifestJSON(data); err != nil {
			t.Fatalf("home_mapping %q rejected: %v", v, err)
		}
	}
	m.Source.HomeMapping = "bindfs"
	if data, err = marshalStrictJSON(m); err != nil {
		t.Fatal(err)
	}
	if _, err := parseManifestJSON(data); err == nil || !strings.Contains(err.Error(), "home_mapping") {
		t.Fatalf("home_mapping bindfs: err = %v", err)
	}
	m.Source.HomeMapping = "acl"
	if data, err = marshalStrictJSON(m); err != nil {
		t.Fatal(err)
	}
	stripped := bytes.Replace(data, []byte(`"home_mapping":"acl",`), nil, 1)
	stripped = bytes.Replace(stripped, []byte(`,"home_mapping":"acl"`), nil, 1)
	if bytes.Equal(stripped, data) {
		t.Fatalf("could not strip home_mapping from %s", data)
	}
	if _, err := parseManifestJSON(stripped); err == nil {
		t.Fatal("a source without home_mapping was accepted")
	}
}
EOF
overlay_probe 'home mapping backup probe' pkg/backupfmt zz_home_mapping_backup_probe_test.go TestHomeMappingBackupProbe

cat > "$tmp/zz_needs_home_mapping_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNeedsHomeMappingProbe(t *testing.T) {
	stub := func(t *testing.T, name, info string, status int) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		script := "#!/usr/bin/env bash\nif [[ \"$1\" == info ]]; then printf '" + info + "'; exit " +
			string(rune('0'+status)) + "; fi\nexit 0\n"
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ctx := context.Background()
	check := func(t *testing.T, label string, got bool, err error, want bool) {
		t.Helper()
		if err != nil || got != want {
			t.Fatalf("%s: NeedsHomeMapping = %v, %v; want %v", label, got, err, want)
		}
	}

	got, err := (&Podman{engine: engine{binary: stub(t, "podman", "", 0)}}).NeedsHomeMapping(ctx)
	check(t, "podman", got, err, false)

	got, err = (&Nerdctl{engine: engine{binary: stub(t, "nerdctl", "", 0)}}).NeedsHomeMapping(ctx)
	check(t, "rootless nerdctl", got, err, true)
	got, err = (&Nerdctl{engine: engine{binary: stub(t, "nerdctl", "", 0), root: true, sudoCommand: "sudo"}}).NeedsHomeMapping(ctx)
	check(t, "rootful nerdctl", got, err, false)

	rootless := stub(t, "docker", `name=seccomp,profile=builtin\nname=rootless\nname=cgroupns\n`, 0)
	got, err = (&Docker{engine: engine{binary: rootless}}).NeedsHomeMapping(ctx)
	check(t, "rootless docker daemon", got, err, true)

	rootfulDaemon := stub(t, "docker", `name=seccomp,profile=builtin\nname=cgroupns\n`, 0)
	got, err = (&Docker{engine: engine{binary: rootfulDaemon}}).NeedsHomeMapping(ctx)
	check(t, "rootful docker daemon", got, err, false)

	got, err = (&Docker{engine: engine{binary: rootless, root: true, sudoCommand: "sudo"}}).NeedsHomeMapping(ctx)
	check(t, "docker --root", got, err, false)

	broken := stub(t, "docker", "", 1)
	if _, err := (&Docker{engine: engine{binary: broken}}).NeedsHomeMapping(ctx); err == nil {
		t.Fatal("a failing docker info gave no error")
	}
}
EOF
overlay_probe 'needs home mapping probe' pkg/containermanager/providers zz_needs_home_mapping_probe_test.go TestNeedsHomeMappingProbe

cat > "$tmp/zz_create_home_mapping_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
)

type homeMappingCreateManager struct {
	containermanager.ContainerManager
	needs bool
	err   error
	calls int
}

func (m *homeMappingCreateManager) Name() string { return "nerdctl" }

func (m *homeMappingCreateManager) NeedsHomeMapping(context.Context) (bool, error) {
	m.calls++
	return m.needs, m.err
}

func TestCreateHomeMappingProbe(t *testing.T) {
	ctx := context.Background()
	choose := func(t *testing.T, needs bool, flag, setting string) string {
		t.Helper()
		mgr := &homeMappingCreateManager{needs: needs}
		c := &CreateCommand{cfg: &config.Values{DefaultHomeMapping: setting}, containerManager: mgr}
		got, err := c.homeMappingFor(ctx, CreateOptions{HomeMapping: flag, JSON: true})
		if err != nil {
			t.Fatalf("homeMappingFor: %v", err)
		}
		return got
	}
	for _, tc := range []struct {
		needs         bool
		flag, setting string
		want          string
	}{
		{true, "acl", "auto", "acl"},
		{true, "chown", "fuse", "chown"},
		{true, "", "fuse", "fuse"},
		{true, "", "", "auto"},
		{false, "acl", "auto", ""},
	} {
		if got := choose(t, tc.needs, tc.flag, tc.setting); got != tc.want {
			t.Fatalf("needs=%v flag=%q setting=%q: got %q, want %q",
				tc.needs, tc.flag, tc.setting, got, tc.want)
		}
	}

	mgr := &homeMappingCreateManager{err: errors.New("daemon down")}
	c := &CreateCommand{cfg: &config.Values{DefaultHomeMapping: "auto"}, containerManager: mgr}
	if _, err := c.homeMappingFor(ctx, CreateOptions{}); err == nil || !strings.Contains(err.Error(), "daemon down") {
		t.Fatalf("a failing engine query: err = %v", err)
	}

	for _, tc := range []struct{ flag, setting string }{{"bogus", "auto"}, {"", "bogus"}} {
		err := validateHomeMapping(CreateOptions{HomeMapping: tc.flag}, &config.Values{DefaultHomeMapping: tc.setting})
		if err == nil || !strings.Contains(err.Error(), "auto, acl, fuse, chown") {
			t.Fatalf("flag=%q setting=%q: err = %v", tc.flag, tc.setting, err)
		}
	}
	if err := validateHomeMapping(CreateOptions{}, &config.Values{}); err != nil {
		t.Fatalf("no flag, no setting: %v", err)
	}
}
EOF
overlay_probe 'create home mapping probe' pkg/commands zz_create_home_mapping_probe_test.go TestCreateHomeMappingProbe

cat > "$tmp/zz_home_mapping_setting_probe_test.go" <<'EOF'
package config

import "testing"

func TestHomeMappingSettingProbe(t *testing.T) {
	if got := toValues(FileConfig{}).DefaultHomeMapping; got != "auto" {
		t.Fatalf("empty setting resolves to %q, want auto", got)
	}
	cfg := FileConfig{}
	cfg.Settings.HomeMapping = "fuse"
	if got := toValues(cfg).DefaultHomeMapping; got != "fuse" {
		t.Fatalf("setting fuse resolves to %q", got)
	}
}
EOF
overlay_probe 'home mapping setting probe' pkg/config zz_home_mapping_setting_probe_test.go TestHomeMappingSettingProbe

cat > "$tmp/zz_grant_acl_probe_test.go" <<'EOF'
package homemap

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func getfacl(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("getfacl", "-n", "-p", path).CombinedOutput()
	if err != nil {
		t.Fatalf("getfacl %s: %v\n%s", path, err, out)
	}
	return string(out)
}

func wantEntries(t *testing.T, path string, entries ...string) {
	t.Helper()
	acl := getfacl(t, path)
	for _, e := range entries {
		if !strings.Contains(acl, "\n"+e+"\n") {
			t.Fatalf("%s lacks %q:\n%s", path, e, acl)
		}
	}
}

func TestGrantACLProbe(t *testing.T) {
	if os.Getenv("HOMEMAP_PROBE_CHILD") == "1" {
		grantACLChild(t)
		return
	}
	if _, err := exec.LookPath("getfacl"); err != nil {
		t.Skip("getfacl is not installed")
	}
	dir := t.TempDir()
	if skipped, err := GrantACL(dir, 4242, 4343, false); err != nil || skipped != 0 {
		t.Fatalf("GrantACL: skipped=%d err=%v", skipped, err)
	}
	wantEntries(t, dir, "user:4242:rwx", "group:4343:rwx", "mask::rwx",
		"default:user:4242:rwx", "default:group:4343:rwx", "default:user:0:rwx",
		"default:group:0:rwx", "default:mask::rwx")

	// The recursive pass runs on a tree made before any grant, so nothing
	// in it inherits default entries.
	dir = t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"a/f": 0o644, "a/x": 0o755} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, "l")); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("setfacl", "-m", "u:4444:r", filepath.Join(dir, "a/f")).CombinedOutput(); err != nil {
		t.Fatalf("setfacl: %v %s", err, out)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "hidden"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	skipped, err := GrantACL(dir, 4242, 4343, true)
	if err != nil {
		t.Fatalf("recursive GrantACL: %v", err)
	}
	if skipped != 1 {
		t.Fatalf("recursive GrantACL skipped %d, want 1 (the unreadable folder)", skipped)
	}
	wantEntries(t, filepath.Join(dir, "a/f"), "user:4242:rw-", "group:4343:rw-", "user:4444:r--")
	wantEntries(t, filepath.Join(dir, "a/x"), "user:4242:rwx", "group:4343:rwx")
	wantEntries(t, filepath.Join(dir, "a"), "user:4242:rwx", "default:user:4242:rwx", "default:user:0:rwx", "default:mask::rwx")
	if acl := getfacl(t, outside); strings.Contains(acl, "4242") {
		t.Fatalf("the walk followed a link out of the home:\n%s", acl)
	}
	// A second pass changes nothing and keeps the other entry.
	if _, err := GrantACL(dir, 4242, 4343, true); err != nil {
		t.Fatal(err)
	}
	if acl := getfacl(t, filepath.Join(dir, "a/f")); strings.Count(acl, "user:4242:") != 1 {
		t.Fatalf("a second pass duplicated entries:\n%s", acl)
	}
	wantEntries(t, filepath.Join(dir, "a/f"), "user:4444:r--")

	// A file or a link given as the path: otter-init grants each entry it
	// seeds. A file gets access entries; a link is left alone.
	seeded := filepath.Join(t.TempDir(), "bashrc")
	if err := os.WriteFile(seeded, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := GrantACL(seeded, 4242, 4343, true); err != nil {
		t.Fatalf("GrantACL on a file: %v", err)
	}
	wantEntries(t, seeded, "user:4242:rw-", "group:4343:rw-", "mask::rw-")
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := GrantACL(link, 4242, 4343, true); err != nil {
		t.Fatalf("GrantACL on a link: %v", err)
	}
	if acl := getfacl(t, target); strings.Contains(acl, "4242") {
		t.Fatalf("GrantACL followed a link given as the path:\n%s", acl)
	}

	// Files otter can't change, and filesystems without ACLs, need a mount
	// namespace: run those cases as a child under unshare.
	if err := exec.Command("unshare", "-Urm", "true").Run(); err != nil {
		t.Skipf("unshare -Urm is unavailable: %v", err)
	}
	child := exec.Command("unshare", "-Urm", os.Args[0], "-test.run=^TestGrantACLProbe$", "-test.v")
	child.Env = append(os.Environ(), "HOMEMAP_PROBE_CHILD=1")
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
}

func grantACLChild(t *testing.T) {
	dir := t.TempDir()
	foreign := filepath.Join(dir, "foreign")
	if err := os.WriteFile(foreign, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mount", "--bind", "/etc/hostname", foreign).CombinedOutput(); err != nil {
		t.Skipf("bind mount: %v %s", err, out)
	}
	defer exec.Command("umount", foreign).Run()
	if err := os.WriteFile(filepath.Join(dir, "mine"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	skipped, err := GrantACL(dir, 0, 0, true)
	if err != nil || skipped != 1 {
		t.Fatalf("a file owned by an unmapped ID: skipped=%d err=%v, want 1 and nil", skipped, err)
	}
	wantEntries(t, filepath.Join(dir, "mine"), "user:0:rw-")

	ramfs := filepath.Join(dir, "ramfs")
	if err := os.Mkdir(ramfs, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("mount", "-t", "ramfs", "none", ramfs).CombinedOutput(); err != nil {
		t.Skipf("ramfs: %v %s", err, out)
	}
	defer exec.Command("umount", ramfs).Run()
	if _, err := GrantACL(ramfs, 0, 0, false); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("a filesystem without ACLs: err = %v, want ErrUnsupported", err)
	}
}
EOF
overlay_probe 'grant acl probe' pkg/homemap zz_grant_acl_probe_test.go TestGrantACLProbe

cat > "$tmp/zz_home_map_fuse_probe_test.go" <<'EOF'
package homemap

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
)

func TestHomeMapIDsProbe(t *testing.T) {
	for _, tc := range []struct{ id, view uint32 }{{0, 1000}, {1000, 0}, {65534, 65534}, {5, 5}} {
		if got := ToView(tc.id, 1000); got != tc.view {
			t.Fatalf("ToView(%d) = %d, want %d", tc.id, got, tc.view)
		}
		if got := ToDisk(tc.view, 1000); got != tc.id {
			t.Fatalf("ToDisk(%d) = %d, want %d", tc.view, got, tc.id)
		}
	}
	in := &fuse.SetAttrIn{}
	in.Valid = fuse.FATTR_UID | fuse.FATTR_GID
	in.Uid, in.Gid = 1000, 1001
	uid, gid, setUID, setGID := DiskOwner(in, 1000, 1001)
	if uid != 0 || gid != 0 || !setUID || !setGID {
		t.Fatalf("DiskOwner(1000:1001) = %d:%d %v %v", uid, gid, setUID, setGID)
	}
	in.Valid = fuse.FATTR_GID
	in.Gid = 0
	if _, gid, setUID, setGID := DiskOwner(in, 1000, 1001); setUID || !setGID || gid != 1001 {
		t.Fatalf("DiskOwner(gid 0 only) = gid %d %v %v", gid, setUID, setGID)
	}
	dir := t.TempDir()
	lbRoot, err := fs.NewLoopbackRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	mn := &mapNode{LoopbackNode: lbRoot.(*fs.LoopbackNode), uid: 1000, gid: 1000}
	_ = fs.NewNodeFS(mn, &fs.Options{})
	var statxOut fuse.StatxOut
	if errno := mn.Statx(context.Background(), nil, 0, unix.STATX_BASIC_STATS, &statxOut); errno != 0 {
		t.Fatalf("mapNode.Statx: %v", errno)
	}
	wantUID := ToView(uint32(os.Getuid()), 1000)
	wantGID := ToView(uint32(os.Getgid()), 1000)
	if statxOut.Uid != wantUID || statxOut.Gid != wantGID {
		t.Fatalf("mapNode.Statx = %d:%d, want %d:%d", statxOut.Uid, statxOut.Gid, wantUID, wantGID)
	}
	partial := fuse.Statx{Mask: unix.STATX_UID, Uid: 0, Gid: 0}
	mn.viewStatx(&partial)
	if partial.Uid != 1000 || partial.Gid != 0 {
		t.Fatalf("viewStatx(UID only) = %d:%d, want 1000:0", partial.Uid, partial.Gid)
	}
}

// The layer itself, mounted for real as root of a user namespace that also
// maps a container user (1000), as in a rootless docker or nerdctl container.
func TestHomeMapServeProbe(t *testing.T) {
	if os.Getenv("HOMEMAP_SERVE_CHILD") == "1" {
		serveChild(t)
		return
	}
	if err := exec.Command("unshare", "--map-root-user", "--map-auto", "-m", "true").Run(); err != nil {
		t.Skipf("unshare --map-auto is unavailable: %v", err)
	}
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("no /dev/fuse")
	}
	child := exec.Command("unshare", "--map-root-user", "--map-auto", "-m", os.Args[0],
		"-test.run=^TestHomeMapServeProbe$", "-test.v")
	child.Env = append(os.Environ(), "HOMEMAP_SERVE_CHILD=1")
	out, err := child.CombinedOutput()
	if err != nil || bytes.Contains(out, []byte("--- SKIP")) {
		t.Fatalf("child: %v\n%s", err, out)
	}
}

func serveChild(t *testing.T) {
	base := t.TempDir()
	if err := os.Chmod(filepath.Dir(base), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, mnt := filepath.Join(base, "raw"), filepath.Join(base, "home")
	for _, dir := range []string{raw, mnt} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raw, "mine"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raw, "other"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Lchown(filepath.Join(raw, "other"), 5, 5); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, raw, mnt, 1000, 1000) }()
	waited := false
	t.Cleanup(func() {
		cancel()
		if !waited {
			<-done
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		info, _ := os.ReadFile("/proc/self/mountinfo")
		if strings.Contains(string(info), " "+mnt+" ") {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("Serve returned before mounting: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the layer never mounted")
		}
		time.Sleep(20 * time.Millisecond)
	}

	owner := func(path string) (uint32, uint32) {
		t.Helper()
		var st syscall.Stat_t
		if err := syscall.Lstat(path, &st); err != nil {
			t.Fatal(err)
		}
		return st.Uid, st.Gid
	}
	asUser := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 1000, Gid: 1000}}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v as the container user: %v %s", name, args, err, out)
		}
	}

	if uid, gid := owner(filepath.Join(mnt, "mine")); uid != 1000 || gid != 1000 {
		t.Fatalf("your file shows as %d:%d, want 1000:1000", uid, gid)
	}
	if uid, _ := owner(filepath.Join(mnt, "other")); uid != 5 {
		t.Fatalf("another ID shows as %d, want 5", uid)
	}
	asUser("sh", "-c", "echo y >> "+filepath.Join(mnt, "mine"))
	asUser("touch", filepath.Join(mnt, "new"))
	asUser("mkdir", filepath.Join(mnt, "dir"))
	asUser("ln", "-s", "mine", filepath.Join(mnt, "link"))
	for _, name := range []string{"new", "dir", "link"} {
		if uid, gid := owner(filepath.Join(raw, name)); uid != 0 || gid != 0 {
			t.Fatalf("%s the user made is %d:%d on disk, want 0:0 (you)", name, uid, gid)
		}
		if uid, _ := owner(filepath.Join(mnt, name)); uid != 1000 {
			t.Fatalf("%s shows as %d, want 1000", name, uid)
		}
	}
	// Container root setting an owner: root (0) is stored as the user's ID.
	if err := os.Lchown(filepath.Join(mnt, "new"), 0, 0); err != nil {
		t.Fatal(err)
	}
	if uid, _ := owner(filepath.Join(raw, "new")); uid != 1000 {
		t.Fatalf("chown to root stored %d on disk, want 1000", uid)
	}
	// statx(2) must translate UID/GID the same way stat/lstat does.
	var stx unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, filepath.Join(mnt, "mine"), 0, unix.STATX_BASIC_STATS, &stx); err != nil {
		t.Fatalf("statx mine: %v", err)
	}
	if stx.Uid != 1000 || stx.Gid != 1000 {
		t.Fatalf("statx mine = %d:%d, want 1000:1000", stx.Uid, stx.Gid)
	}
	if err := unix.Statx(unix.AT_FDCWD, filepath.Join(mnt, "other"), 0, unix.STATX_BASIC_STATS, &stx); err != nil {
		t.Fatalf("statx other: %v", err)
	}
	if stx.Uid != 5 || stx.Gid != 5 {
		t.Fatalf("statx other = %d:%d, want 5:5", stx.Uid, stx.Gid)
	}
	// fchown on an open file must translate and succeed.
	openFD, err := unix.Open(filepath.Join(mnt, "openchown"), unix.O_CREAT|unix.O_RDWR|unix.O_TRUNC, 0o600)
	if err != nil {
		t.Fatalf("open test file: %v", err)
	}
	if err := syscall.Fchown(openFD, 1000, 1000); err != nil {
		_ = unix.Close(openFD)
		t.Fatalf("fchown open fd: %v", err)
	}
	if err := unix.Statx(openFD, "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS, &stx); err != nil {
		_ = unix.Close(openFD)
		t.Fatalf("statx open fd: %v", err)
	}
	_ = unix.Close(openFD)
	if stx.Uid != 1000 || stx.Gid != 1000 {
		t.Fatalf("statx open fd = %d:%d, want 1000:1000", stx.Uid, stx.Gid)
	}
	if uid, gid := owner(filepath.Join(raw, "openchown")); uid != 0 || gid != 0 {
		t.Fatalf("fchown open fd disk = %d:%d, want 0:0", uid, gid)
	}
	// O_TMPFILE created by root inside the FUSE layer must map to the user's
	// host ID (1000) on disk and appear as 0:0 in view.
	if probeFD, err := unix.Open(raw, unix.O_TMPFILE|unix.O_RDWR, 0o600); err == nil {
		_ = unix.Close(probeFD)
		tmpfileCheck(t, raw, mnt, owner)
	}

	cancel()
	select {
	case err := <-done:
		waited = true
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
	if info, _ := os.ReadFile("/proc/self/mountinfo"); strings.Contains(string(info), " "+mnt+" ") {
		t.Fatal("the layer is still mounted after cancel")
	}
}

func tmpfileCheck(t *testing.T, raw, mnt string, owner func(string) (uint32, uint32)) {
	t.Helper()
	fd, err := unix.Open(mnt, unix.O_TMPFILE|unix.O_RDWR, 0o600)
	if err != nil {
		if err == syscall.EOPNOTSUPP || err == syscall.ENOSYS {
			return
		}
		t.Fatalf("open O_TMPFILE: %v", err)
	}
	defer func() { _ = unix.Close(fd) }()
	var stx unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS, &stx); err != nil {
		t.Fatalf("statx O_TMPFILE: %v", err)
	}
	if stx.Uid != 0 || stx.Gid != 0 {
		t.Fatalf("statx O_TMPFILE = %d:%d, want 0:0", stx.Uid, stx.Gid)
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		t.Fatalf("fstat O_TMPFILE: %v", err)
	}
	if st.Uid != 0 || st.Gid != 0 {
		t.Fatalf("fstat O_TMPFILE = %d:%d, want 0:0", st.Uid, st.Gid)
	}
}
EOF
overlay_probe 'home map ids probe' pkg/homemap zz_home_map_fuse_probe_test.go TestHomeMapIDsProbe
overlay_probe 'home map serve probe' pkg/homemap zz_home_map_fuse_probe_test.go TestHomeMapServeProbe

cat > "$tmp/zz_check_home_layer_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCheckHomeLayerProbe(t *testing.T) {
	stub := func(t *testing.T, body string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		log := filepath.Join(dir, "args")
		path := filepath.Join(dir, "nerdctl")
		script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > " + log + "\n" + body + "\n"
		if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return path, log
	}
	ctx := context.Background()

	bin, log := stub(t, "echo stopped")
	err := (&Nerdctl{engine: engine{binary: bin}}).CheckHomeLayer(ctx, "box")
	if err == nil || err.Error() != "the home layer stopped; restart the container" {
		t.Fatalf("a dead layer: err = %v", err)
	}
	args, _ := os.ReadFile(log)
	if !strings.HasPrefix(string(args), "exec\nbox\nsh\n-c\n") || !strings.Contains(string(args), "/usr/lib/otter/markers/home-layer") {
		t.Fatalf("unexpected exec: %q", args)
	}

	// A layer that is alive but stuck never answers: the check gives up.
	bin, _ = stub(t, "exec sleep 30")
	start := time.Now()
	err = (&Nerdctl{engine: engine{binary: bin, homeLayerTimeout: 300 * time.Millisecond}}).CheckHomeLayer(ctx, "box")
	if err == nil || err.Error() != "the home layer is not responding; restart the container" {
		t.Fatalf("a stuck layer: err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the check waited %v for a stuck layer", time.Since(start))
	}

	bin, _ = stub(t, "exit 0")
	if err := (&Nerdctl{engine: engine{binary: bin}}).CheckHomeLayer(ctx, "box"); err != nil {
		t.Fatalf("a live layer or none: %v", err)
	}
	bin, _ = stub(t, "echo 'no such container' >&2; exit 125")
	if err := (&Docker{engine: engine{binary: bin}}).CheckHomeLayer(ctx, "box"); err != nil {
		t.Fatalf("a failed exec must not block enter: %v", err)
	}
	bin, log = stub(t, "echo stopped")
	if err := (&Podman{engine: engine{binary: bin}}).CheckHomeLayer(ctx, "box"); err != nil {
		t.Fatalf("podman: %v", err)
	}
	if _, err := os.Stat(log); err == nil {
		t.Fatal("podman ran the engine to check a layer it never has")
	}
}
EOF
overlay_probe 'check home layer probe' pkg/containermanager/providers zz_check_home_layer_probe_test.go TestCheckHomeLayerProbe

cat > "$tmp/zz_enter_home_layer_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

type homeLayerEnterManager struct {
	containermanager.ContainerManager
	layerErr error
	entered  bool
}

func (m *homeLayerEnterManager) InspectContainer(context.Context, string) (*containermanager.InspectResult, error) {
	return &containermanager.InspectResult{ContainerID: "box-id", ContainerStatus: containermanager.RunningStatus}, nil
}
func (m *homeLayerEnterManager) FileExistsInContainer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *homeLayerEnterManager) IsSetupDone(context.Context, string) bool { return true }
// A normal box: no ephemeral marker.
func (m *homeLayerEnterManager) ReadMarkers(context.Context, string) (map[string][]byte, error) {
	return map[string][]byte{}, nil
}
func (m *homeLayerEnterManager) CheckHomeLayer(context.Context, string) error {
	return m.layerErr
}
func (m *homeLayerEnterManager) Name() string { return "podman" }
func (m *homeLayerEnterManager) Enter(context.Context, containermanager.EnterOptions) error {
	m.entered = true
	return nil
}

func TestEnterHomeLayerProbe(t *testing.T) {
	mgr := &homeLayerEnterManager{layerErr: errors.New("the home layer stopped; restart the container")}
	_, err := NewEnterCommand(mgr).Execute(context.Background(), EnterOptions{ContainerName: "box", JSON: true})
	if err == nil || !strings.Contains(err.Error(), "cannot enter 'box': the home layer stopped; restart the container") {
		t.Fatalf("enter with a stopped layer: err = %v", err)
	}
	if mgr.entered {
		t.Fatal("enter ran with a stopped home layer")
	}
	mgr = &homeLayerEnterManager{}
	if _, err := NewEnterCommand(mgr).Execute(context.Background(), EnterOptions{ContainerName: "box", JSON: true}); err != nil || !mgr.entered {
		t.Fatalf("enter with a live layer: err = %v entered = %v", err, mgr.entered)
	}
}

// A box another otter is removing (a sweep elsewhere found it due) is
// refused by name, not entered as it goes.
func TestEnterBeingRemovedProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	mgr := &homeLayerEnterManager{}
	_, release := holdOperation(context.Background(), containermanager.BoxKey{Manager: mgr.Name(), ID: "box-id"}, containermanager.StateRemoving)
	defer release()
	_, err := NewEnterCommand(mgr).Execute(context.Background(), EnterOptions{ContainerName: "box", JSON: true})
	if err == nil || !strings.Contains(err.Error(), "another otter is removing 'box'") || mgr.entered {
		t.Fatalf("enter during a removal: err = %v entered = %v", err, mgr.entered)
	}
}
EOF
overlay_probe 'enter home layer probe' pkg/commands zz_enter_home_layer_probe_test.go 'TestEnterHomeLayerProbe|TestEnterBeingRemovedProbe'

cat > "$tmp/zz_remove_home_engine_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestRemoveHomeThroughEngineProbe(t *testing.T) {
	for _, withImage := range []bool{true, false} {
		base := t.TempDir()
		log := filepath.Join(base, "calls")
		stub := filepath.Join(base, "nerdctl")
		script := "#!/usr/bin/env bash\nprintf '%s\\n' \"$*\" >> " + log + "\nexit 0\n"
		if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		home := filepath.Join(base, "box home")
		if err := os.MkdirAll(filepath.Join(home, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		opts := containermanager.RmOptions{Force: true, RemoveHome: true, ContainerHome: home}
		if withImage {
			opts.HomeCleanupImage = "sha256:abc"
		}
		if err := (&Nerdctl{engine: engine{binary: stub}}).Remove(context.Background(), "box", opts); err != nil {
			t.Fatalf("Remove: %v", err)
		}
		data, _ := os.ReadFile(log)
		calls := strings.Split(strings.TrimSpace(string(data)), "\n")
		want := "run --rm --net none --user 0:0 --entrypoint /bin/sh -v " + home +
			":/otter-home sha256:abc -c find /otter-home -xdev -mindepth 1 -delete"
		if withImage {
			if len(calls) != 2 || !strings.HasPrefix(calls[0], "rm ") || calls[1] != want {
				t.Fatalf("calls = %q, want rm then %q", calls, want)
			}
		} else if len(calls) != 1 || !strings.HasPrefix(calls[0], "rm ") {
			t.Fatalf("without an image: calls = %q", calls)
		}
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Fatalf("the home survived (%v)", err)
		}
	}
}
EOF
overlay_probe 'remove home through engine probe' pkg/containermanager/providers zz_remove_home_engine_probe_test.go TestRemoveHomeThroughEngineProbe

cat > "$tmp/zz_root_engine_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A rootful engine in a process that is already root runs the engine
// itself: the system daemon must not need sudo. Otherwise it escalates.
func TestRootEngineProbe(t *testing.T) {
	base := t.TempDir()
	log := filepath.Join(base, "calls")
	for _, name := range []string{"podman", "sudo"} {
		script := "#!/bin/sh\nprintf '%s %s\\n' " + name + " \"$*\" >> " + log + "\nexit 0\n"
		if err := os.WriteFile(filepath.Join(base, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	podman, sudo := filepath.Join(base, "podman"), filepath.Join(base, "sudo")
	for _, tc := range []struct {
		asRoot bool
		want   string
	}{
		{true, "podman stop box"},
		{false, "sudo " + podman + " stop box"},
	} {
		_ = os.Remove(log)
		e := &Podman{engine: engine{binary: podman, root: true, sudoCommand: sudo, asRoot: tc.asRoot}}
		if _, err := e.run(context.Background(), []string{"stop", "box"}, runOptions{}); err != nil {
			t.Fatal(err)
		}
		_ = e.events(context.Background(), nil, func(string) {})
		data, _ := os.ReadFile(log)
		calls := strings.Split(strings.TrimSpace(string(data)), "\n")
		if calls[0] != tc.want {
			t.Errorf("as root %v: ran %q, want %q", tc.asRoot, calls[0], tc.want)
		}
		wantEvents := strings.Replace(tc.want, "stop box", "events", 1)
		if len(calls) < 2 || calls[1] != wantEvents {
			t.Errorf("as root %v: events ran %q, want %q", tc.asRoot, calls, wantEvents)
		}
	}
}
EOF
overlay_probe 'root engine probe' pkg/containermanager/providers zz_root_engine_probe_test.go TestRootEngineProbe

cat > "$tmp/zz_home_cleanup_image_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"errors"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

type homeCleanupManager struct {
	containermanager.ContainerManager
	needs    bool
	needsErr error
	image    string
}

func (m *homeCleanupManager) NeedsHomeMapping(context.Context) (bool, error) { return m.needs, m.needsErr }
func (m *homeCleanupManager) ContainerImageID(context.Context, string) (string, bool) {
	return m.image, m.image != ""
}

func TestHomeCleanupImageProbe(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		mgr  *homeCleanupManager
		want string
	}{
		{&homeCleanupManager{needs: true, image: "sha256:abc"}, "sha256:abc"},
		{&homeCleanupManager{needs: false, image: "sha256:abc"}, ""},
		{&homeCleanupManager{needsErr: errors.New("down"), image: "sha256:abc"}, ""},
		{&homeCleanupManager{needs: true}, ""},
	} {
		if got := homeCleanupImage(ctx, tc.mgr, "box"); got != tc.want {
			t.Fatalf("%+v: got %q, want %q", *tc.mgr, got, tc.want)
		}
	}
}
EOF
overlay_probe 'home cleanup image probe' pkg/commands zz_home_cleanup_image_probe_test.go TestHomeCleanupImageProbe

cat > "$tmp/zz_provision_helper_binary_probe_test.go" <<'EOF'
package insidecontainer

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestProvisionHelperBinaryProbe(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := ProvisionScripts(dir); err != nil {
		t.Fatalf("ProvisionScripts: %v", err)
	}
	dest := filepath.Join(dir, HelperBinary)
	if _, err := os.Stat(dest); err == nil {
		t.Fatal("ProvisionScripts copied the otter binary; only docker and nerdctl mount it")
	}
	if updated, err := ProvisionHelperBinary(dir); err != nil || !updated {
		t.Fatalf("ProvisionHelperBinary: updated=%v err=%v", updated, err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("the otter binary was not provisioned: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v, want 0755", info.Mode().Perm())
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("provisioned binary differs from the running one (%d vs %d bytes)", len(got), len(want))
	}
	if updated, err := ProvisionHelperBinary(dir); err != nil || updated {
		t.Fatalf("second provision: updated=%v err=%v, want no update", updated, err)
	}
	if err := os.WriteFile(dest, []byte("stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if updated, err := ProvisionHelperBinary(dir); err != nil || !updated {
		t.Fatalf("stale binary: updated=%v err=%v, want an update", updated, err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, want) {
		t.Fatal("stale binary was not replaced")
	}
}
EOF
overlay_probe 'provision helper binary' internal/insidecontainer zz_provision_helper_binary_probe_test.go TestProvisionHelperBinaryProbe

cat > "$tmp/zz_run_session_probe_test.go" <<'EOF'
package insidecontainer

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/hoststate"
)

// A session's helper passes its command's status on, records its start and
// end, refuses a revoked token, and still runs the command when it can't
// write receipts.
func TestRunSessionProbe(t *testing.T) {
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	receipts := t.TempDir()
	run := func(dir, token string, args ...string) int {
		t.Helper()
		t.Setenv("OTTER_SESSION_TOKEN", token)
		return runSession(append([]string{"--"}, args...), dir)
	}

	if got := run(receipts, token, "sh", "-c", `[ -z "${OTTER_SESSION_TOKEN:-}" ] && exit 7`); got != 7 {
		t.Fatalf("status %d, want the command's 7 (and no token in its environment)", got)
	}
	read, err := hoststate.ReadReceipts(receipts)
	if err != nil || len(read.Invalid) != 0 {
		t.Fatalf("receipts %+v, %v", read, err)
	}
	start, end := read.Starts[token], read.Ends[token]
	if start.PID != os.Getpid() || start.StartTicks == 0 || start.BootID != hoststate.BootID() || end.Status != 7 {
		t.Fatalf("start %+v end %+v", start, end)
	}

	second := "BBBBBBBBBBBBBBBBBBBBBBBBBB"
	if got := run(receipts, second, "sh", "-c", "kill -TERM $$"); got != 128+int(syscall.SIGTERM) {
		t.Fatalf("a command killed by SIGTERM returned %d", got)
	}

	// The host's hangup reaches the command; the helper outlives it.
	third := "CCCCCCCCCCCCCCCCCCCCCCCCCC"
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
	}()
	if got := run(receipts, third, "sh", "-c", `trap 'exit 9' HUP; i=0; while [ $i -lt 50 ]; do sleep 0.1; i=$((i+1)); done`); got != 9 {
		t.Fatalf("a hangup to the helper gave %d, want the command's trap", got)
	}

	// A command that ignores termination is killed after termGrace.
	go func() {
		time.Sleep(500 * time.Millisecond)
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	}()
	began := time.Now()
	if got := run(receipts, "GGGGGGGGGGGGGGGGGGGGGGGGGG", "sh", "-c", `trap '' TERM; sleep 20`); got != 128+int(syscall.SIGKILL) {
		t.Fatalf("a command ignoring termination gave %d, want a kill", got)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("the kill took %v", took)
	}

	revoked := "DDDDDDDDDDDDDDDDDDDDDDDDDD"
	if ok, err := hoststate.Revoke(receipts, revoked); !ok || err != nil {
		t.Fatalf("Revoke: %v %v", ok, err)
	}
	marker := filepath.Join(t.TempDir(), "ran")
	if got := run(receipts, revoked, "touch", marker); got != sessionCancelled {
		t.Fatalf("a revoked session returned %d", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a revoked session ran its command")
	}

	if got := run(filepath.Join(receipts, "missing"), "EEEEEEEEEEEEEEEEEEEEEEEEEE", "sh", "-c", "exit 3"); got != 3 {
		t.Fatalf("without a receipt folder the session returned %d, want 3", got)
	}
	if got := run(receipts, "FFFFFFFFFFFFFFFFFFFFFFFFFF", "otter-no-such-command"); got != commandNotFound {
		t.Fatalf("a missing command returned %d", got)
	}
	if names, _ := os.ReadDir(receipts); strings.Contains(fmtNames(names), ".otter.write") {
		t.Fatalf("temporary files were left: %s", fmtNames(names))
	}
}

func fmtNames(entries []os.DirEntry) string {
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}
EOF
overlay_probe 'run session probe' internal/insidecontainer zz_run_session_probe_test.go TestRunSessionProbe

cat > "$tmp/zz_create_home_map_binary_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestCreateCommandHelperBinaryProbe(t *testing.T) {
	for _, engineName := range []string{"podman", "docker", "nerdctl"} {
		t.Run(engineName, func(t *testing.T) {
			base := t.TempDir()
			home := filepath.Join(base, "home")
			bin := filepath.Join(base, "bin")
			for _, dir := range []string{home, bin} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("HOME", home)
			t.Setenv("USER", "tester")
			log := filepath.Join(base, "create.args")
			stub := filepath.Join(bin, engineName)
			script := "#!/usr/bin/env bash\nif [[ \"$1\" == create ]]; then printf '%s\\n' \"$@\" > " + log + "; fi\nexit 0\n"
			if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			scripts := filepath.Join(base, "scripts")
			opts := containermanager.CreateOptions{
				ContainerName:  "box",
				ContainerImage: "example/image",
				ContainerShell: "/bin/bash",
				TargetUserHome: home,
				ScriptsDir:     scripts,
			}
			var err error
			switch engineName {
			case "podman":
				err = (&Podman{engine: engine{binary: stub}}).Create(context.Background(), opts)
			case "docker":
				err = (&Docker{engine: engine{binary: stub}}).Create(context.Background(), opts)
			case "nerdctl":
				err = (&Nerdctl{engine: engine{binary: stub}}).Create(context.Background(), opts)
			}
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("create was not run: %v", err)
			}
			args := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			want := filepath.Join(scripts, "otter-helper") + ":/usr/libexec/otter-helper:ro"
			found := false
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "--volume" && args[i+1] == want {
					found = true
				}
			}
			_, statErr := os.Stat(filepath.Join(scripts, "otter-helper"))
			if statErr != nil {
				t.Fatalf("create mounts the otter binary but did not provision it: %v", statErr)
			}
			if !found {
				t.Fatalf("create does not mount the helper binary (%q) in %q", want, args)
			}
		})
	}
}
EOF
overlay_probe 'create mounts the helper binary' pkg/containermanager/providers zz_create_home_map_binary_probe_test.go TestCreateCommandHelperBinaryProbe

cat > "$tmp/zz_home_map_peer_probe_test.go" <<'EOF'
package homemap

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// In a container the home is a shared mount, so home-raw, bound from it, is
// its peer: the layer mounted on the home must not appear on home-raw too,
// or the layer serves itself and every access hangs.
func TestHomeMapServePeerProbe(t *testing.T) {
	if os.Getenv("HOMEMAP_PEER_CHILD") == "1" {
		peerChild(t)
		return
	}
	if err := exec.Command("unshare", "--map-root-user", "--map-auto", "-m", "true").Run(); err != nil {
		t.Skipf("unshare --map-auto is unavailable: %v", err)
	}
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("no /dev/fuse")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, "unshare", "--map-root-user", "--map-auto", "-m", os.Args[0],
		"-test.run=^TestHomeMapServePeerProbe$", "-test.v")
	child.Env = append(os.Environ(), "HOMEMAP_PEER_CHILD=1")
	out, err := child.CombinedOutput()
	if err != nil || bytes.Contains(out, []byte("--- SKIP")) {
		t.Fatalf("child: %v\n%s", err, out)
	}
}

func peerChild(t *testing.T) {
	base := t.TempDir()
	home, raw := filepath.Join(base, "home"), filepath.Join(base, "raw")
	for _, dir := range []string{home, raw} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The home as the engine mounts it: a shared bind mount.
	if err := unix.Mount(home, home, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mount("", home, "", unix.MS_SHARED, ""); err != nil {
		t.Fatal(err)
	}
	// otter-init's home-raw: a bind of the home, so a peer of it.
	if err := unix.Mount(home, raw, "", unix.MS_BIND, ""); err != nil {
		t.Fatal(err)
	}
	// Runs before t.TempDir's removal: a wedged layer must not be walked.
	t.Cleanup(func() {
		_ = unix.Unmount(home, unix.MNT_DETACH)
		_ = unix.Unmount(home, unix.MNT_DETACH)
		_ = unix.Unmount(raw, unix.MNT_DETACH)
		_ = unix.Unmount(raw, unix.MNT_DETACH)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = Serve(ctx, raw, home, 1000, 1000) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		info, _ := os.ReadFile("/proc/self/mountinfo")
		if strings.Contains(string(info), " "+home+" ") && strings.Contains(string(info), "otter-home") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the layer never mounted")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, line := range strings.Split(mustRead(t, "/proc/self/mountinfo"), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 4 && fields[4] == raw && strings.Contains(line, "otter-home") {
			t.Fatalf("the layer propagated onto home-raw: %s", line)
		}
	}
	stat := make(chan error, 1)
	go func() {
		_, err := os.Stat(filepath.Join(home, "keep"))
		stat <- err
	}()
	select {
	case err := <-stat:
		if err != nil {
			t.Fatalf("stat through the layer: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stat through the layer hangs")
	}
	cancel()
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
EOF
overlay_probe 'home map layer on a shared home' pkg/homemap zz_home_map_peer_probe_test.go TestHomeMapServePeerProbe

cat > "$tmp/zz_upgrade_keeps_container_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// nerdctl containers have neither /.dockerenv nor /run/.containerenv:
// otter-init knows it is in a container only from $container, which doas and
// sudo drop.
func TestUpgradeKeepsContainerProbe(t *testing.T) {
	for _, tool := range []string{"doas", "sudo"} {
		t.Run(tool, func(t *testing.T) {
			bin := t.TempDir()
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("id", "echo 1000\n")
			write(tool, "printf '%s\\n' \"$@\"\n")
			if tool == "sudo" {
				// No doas, so the script falls through to sudo.
				if err := os.WriteFile(filepath.Join(bin, "doas"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("/bin/sh", "-c", upgradeScript)
			cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "container=nerdctl"}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("upgrade script: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "container=nerdctl\n/usr/lib/otter/scripts/otter-init\n--upgrade") {
				t.Fatalf("%s does not pass container to otter-init:\n%s", tool, out)
			}
		})
	}
}
EOF
overlay_probe 'upgrade keeps container through doas and sudo' pkg/commands zz_upgrade_keeps_container_probe_test.go TestUpgradeKeepsContainerProbe

cat > "$tmp/zz_upgrade_provision_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"path/filepath"
	"testing"
)

// Upgrade refreshes what every box mounts: the scripts and the helper
// binary.
func TestUpgradeProvisionProbe(t *testing.T) {
	dir := t.TempDir()
	updated, err := provisionForUpgrade(dir)
	if err != nil || !updated {
		t.Fatalf("provisionForUpgrade: updated=%v err=%v", updated, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "otter-init")); err != nil {
		t.Fatalf("scripts were not provisioned: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "otter-helper")); err != nil {
		t.Fatalf("the helper binary was not provisioned: %v", err)
	}
	if updated, err := provisionForUpgrade(dir); err != nil || updated {
		t.Fatalf("second run: updated=%v err=%v, want no update", updated, err)
	}
}
EOF
overlay_probe 'upgrade provisions what the engine mounts' pkg/commands zz_upgrade_provision_probe_test.go TestUpgradeProvisionProbe

cat > "$tmp/zz_lock_command_record_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"errors"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/hoststate"
)

type lockRecordProbeManager struct {
	containermanager.ContainerManager
}

func (m *lockRecordProbeManager) Name() string { return "nerdctl" }

func (m *lockRecordProbeManager) InspectContainer(context.Context, string) (*containermanager.InspectResult, error) {
	return &containermanager.InspectResult{ContainerID: "dev-id", CreationToken: "tok", ContainerStatus: "exited"}, nil
}

// Lock and unlock change the host record and never touch the box, so they
// work on a stopped rootless nerdctl box without starting it.
func TestLockCommandWritesRecordProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	m := &lockRecordProbeManager{}
	dir, err := machineDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	key := containermanager.BoxKey{Manager: "nerdctl", ID: "dev-id"}
	// An unlocked box that is not ephemeral keeps no record.
	locked := func() bool {
		t.Helper()
		record, ok, err := hoststate.Load(dir, key)
		if err != nil || ok != record.Locked || (ok && record.CreationToken != "tok") {
			t.Fatalf("record = %+v, %v, %v", record, ok, err)
		}
		return record.Locked
	}
	if err := (&LockCommand{containerManager: m}).lockOne(ctx, "dev", true); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if !locked() {
		t.Fatal("lock did not lock the record")
	}
	if err := (&LockCommand{containerManager: m}).lockOne(ctx, "dev", true); !errors.Is(err, ErrAlreadyLocked) {
		t.Fatalf("locking a locked box: %v, want ErrAlreadyLocked", err)
	}
	if err := (&UnlockCommand{containerManager: m}).unlockOne(ctx, "dev", true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if locked() {
		t.Fatal("unlock left the record locked")
	}

	// A record made for an earlier box with this ID is never trusted.
	if err := hoststate.Save(dir, key, hoststate.Record{CreationToken: "old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := readLockState(ctx, m, "dev"); !errors.Is(err, errRecordOfAnotherBox) {
		t.Fatalf("lock state with another box's record: %v", err)
	}
	if err := (&LockCommand{containerManager: m}).lockOne(ctx, "dev", true); err == nil {
		t.Fatal("lock wrote over another box's record")
	}
}
EOF
overlay_probe 'lock and unlock write the host record' pkg/commands zz_lock_command_record_probe_test.go TestLockCommandWritesRecordProbe

cat > "$tmp/zz_private_image_ref_probe_test.go" <<'EOF'
package containermanager

import "testing"

func TestPrivateImageRefProbe(t *testing.T) {
	for key, want := range map[string]string{
		"podman-dev":             "localhost/otter/podman-dev:latest",
		"rootful-docker-Dev..Box": "localhost/otter/rootful-docker-dev-box:latest",
		"podman-a_b.c":           "localhost/otter/podman-a_b.c:latest",
		"podman-x.":              "localhost/otter/podman-x:latest",
		"nerdctl-a__b":           "localhost/otter/nerdctl-a__b:latest",
		"podman-a._b":            "localhost/otter/podman-a-b:latest",
	} {
		got, err := PrivateImageRef(key)
		if err != nil || got != want {
			t.Errorf("PrivateImageRef(%q) = %q, %v; want %q", key, got, err, want)
		}
	}
	for _, key := range []string{"---", "", "..", "@@"} {
		if got, err := PrivateImageRef(key); err == nil {
			t.Errorf("PrivateImageRef(%q) = %q, want an error", key, got)
		}
	}
	if LabelPrivateImage != "otter.private_image" {
		t.Errorf("LabelPrivateImage = %q", LabelPrivateImage)
	}
}
EOF
overlay_probe 'private image refs' pkg/containermanager zz_private_image_ref_probe_test.go TestPrivateImageRefProbe

cat > "$tmp/zz_private_image_label_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// The fake engine logs every call and answers inspect with a container that
// carries the private image label.
const privateImageProbeEngine = `#!/bin/sh
printf '%s\n' "$*" >> "$PROBE_ENGINE_LOG"
case "$1" in
	inspect|container)
		open='[' close=']'
		[ "$PROBE_OBJECT" = 1 ] && open='' close=''
		printf '%s{"Id":"cid","Name":"box","Image":"img","State":{"Status":"exited"},"Config":{"Image":"example/image","Labels":{"otter.managed_container":"1","otter.private_image":"localhost/otter/podman-box:latest"}},"HostConfig":{}}%s\n' "$open" "$close"
		;;
esac
exit 0
`

func TestCreateLabelsPrivateImageProbe(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	scripts := filepath.Join(base, "scripts")
	for _, dir := range []string{home, scripts} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")
	binary := filepath.Join(base, "engine")
	if err := os.WriteFile(binary, []byte(privateImageProbeEngine), 0o755); err != nil {
		t.Fatal(err)
	}
	const ref = "localhost/otter/podman-box:latest"
	for _, name := range []string{"podman", "docker", "nerdctl"} {
		for _, private := range []string{ref, ""} {
			log := filepath.Join(base, name+".argv")
			_ = os.Remove(log)
			t.Setenv("PROBE_ENGINE_LOG", log)
			t.Setenv("PROBE_OBJECT", map[bool]string{true: "1", false: "0"}[name == "nerdctl"])
			var manager containermanager.ContainerManager
			switch name {
			case "podman":
				manager = &Podman{engine: engine{binary: binary}}
			case "docker":
				manager = &Docker{engine: engine{binary: binary}}
			case "nerdctl":
				manager = &Nerdctl{engine: engine{binary: binary}}
			}
			opts := containermanager.CreateOptions{
				ContainerName:  "box",
				ContainerImage: "example/image",
				ContainerShell: "/bin/bash",
				ImageVariant:   "generic",
				ScriptsDir:     scripts,
				TargetUserHome: home,
				PrivateImage:   private,
			}
			if err := manager.Create(context.Background(), opts); err != nil {
				t.Fatalf("%s Create: %v", name, err)
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			labelled := strings.Contains(string(raw), "--label otter.private_image="+ref)
			if (private != "") != labelled || strings.Contains(string(raw), "--label otter.private_image= ") {
				t.Errorf("%s create with PrivateImage %q: labelled=%v\n%s", name, private, labelled, raw)
			}
		}
		inspect, err := map[string]containermanager.ContainerManager{
			"podman":  &Podman{engine: engine{binary: binary}},
			"docker":  &Docker{engine: engine{binary: binary}},
			"nerdctl": &Nerdctl{engine: engine{binary: binary}},
		}[name].InspectContainer(context.Background(), "box")
		if err != nil || inspect.PrivateImage != ref {
			t.Errorf("%s inspect PrivateImage = %+v, %v; want %q", name, inspect, err, ref)
		}
	}
}
EOF
overlay_probe 'create labels the private image' pkg/containermanager/providers zz_private_image_label_probe_test.go TestCreateLabelsPrivateImageProbe

cat > "$tmp/zz_remove_private_image_probe_test.go" <<'EOF'
package commands

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/hoststate"
)

type privateImageProbeManager struct {
	containermanager.ContainerManager
	// containers maps every container to its image ID.
	containers map[string]string
	images     map[string]string
	removeErr  error
	calls      []string
	// staleName appeared in the engine list, but its image can't be read.
	staleName string
	inspectErr error
}

func (m *privateImageProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	var out []containermanager.Container
	for name := range m.containers {
		out = append(out, containermanager.Container{Name: name})
	}
	if m.staleName != "" {
		out = append(out, containermanager.Container{Name: m.staleName})
	}
	return out, nil
}

func (m *privateImageProbeManager) InspectContainer(context.Context, string) (*containermanager.InspectResult, error) {
	return nil, m.inspectErr
}

func (m *privateImageProbeManager) ContainerImageID(_ context.Context, name string) (string, bool) {
	id, ok := m.containers[name]
	return id, ok
}

func (m *privateImageProbeManager) ImageID(_ context.Context, ref string) (string, bool) {
	id, ok := m.images[ref]
	return id, ok
}

func (m *privateImageProbeManager) RemoveImage(_ context.Context, ref string, force bool) error {
	if force {
		return errors.New("a private image is never force-removed")
	}
	m.calls = append(m.calls, "rmi "+ref)
	return m.removeErr
}

func TestImageInUseProbe(t *testing.T) {
	const ref = "localhost/otter/podman-dev:latest"
	m := &privateImageProbeManager{
		containers: map[string]string{"a": "sha256:1111111111111111", "b": "2222222222222222"},
		images:     map[string]string{ref: "sha256:2222222222222222"},
	}
	if used, err := privateImageInUse(context.Background(), m, ref); err != nil || !used {
		t.Errorf("image used by b: used=%v err=%v", used, err)
	}
	m.images[ref] = "sha256:3333333333333333"
	if used, err := privateImageInUse(context.Background(), m, ref); err != nil || used {
		t.Errorf("image used by nobody: used=%v err=%v", used, err)
	}
	m.containers = map[string]string{}
	if used, err := privateImageInUse(context.Background(), m, ref); err != nil || used {
		t.Errorf("no containers: used=%v err=%v", used, err)
	}
	m.staleName = "disappeared"
	m.inspectErr = containermanager.ErrContainerNotFound
	if used, err := privateImageInUse(context.Background(), m, ref); err != nil || used {
		t.Errorf("an already removed container: used=%v err=%v", used, err)
	}
	m.inspectErr = errors.New("engine unavailable")
	if _, err := privateImageInUse(context.Background(), m, ref); err == nil {
		t.Error("an unreadable container must prevent image cleanup")
	}
	delete(m.images, ref)
	if used, err := privateImageInUse(context.Background(), m, ref); err != nil || used {
		t.Errorf("a gone image is not in use: used=%v err=%v", used, err)
	}
}

func TestRemoveDeletesPrivateImageProbe(t *testing.T) {
	const ref = "localhost/otter/podman-dev:latest"
	m := &privateImageProbeManager{
		containers: map[string]string{},
		images:     map[string]string{ref: "sha256:2222222222222222"},
	}
	removePrivateImage(context.Background(), m, ref, true)
	if len(m.calls) != 1 || m.calls[0] != "rmi "+ref {
		t.Fatalf("unused private image: calls %v, want one rmi", m.calls)
	}
	m.calls = nil
	m.containers["other"] = "sha256:2222222222222222"
	removePrivateImage(context.Background(), m, ref, true)
	if len(m.calls) != 0 {
		t.Fatalf("private image still used: calls %v, want none", m.calls)
	}
	delete(m.containers, "other")
	m.removeErr = errors.New("image is busy")
	removePrivateImage(context.Background(), m, ref, true) // a warning only, never a panic or failure
	removePrivateImage(context.Background(), m, "", true)
	if len(m.calls) != 1 {
		t.Fatalf("an empty ref must not remove anything: %v", m.calls)
	}
}

// rmFailureProbeManager removes a box whose export cleanup then fails (its
// engine name is no engine's), or whose removal fails.
type rmFailureProbeManager struct {
	containermanager.ContainerManager
	gone      bool
	removeErr error
	// goneOnError: the box is gone even though removal failed.
	goneOnError bool
	calls       []string
}

func (m *rmFailureProbeManager) Name() string { return "probe-engine" }

func (m *rmFailureProbeManager) InspectContainer(context.Context, string) (*containermanager.InspectResult, error) {
	if m.gone {
		return nil, containermanager.ErrContainerNotFound
	}
	return &containermanager.InspectResult{ContainerID: "dev-id", PrivateImage: "localhost/otter/podman-dev:latest"}, nil
}

func (m *rmFailureProbeManager) Remove(context.Context, string, containermanager.RmOptions) error {
	if m.removeErr == nil || m.goneOnError {
		m.gone = true
	}
	return m.removeErr
}

func (m *rmFailureProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	return nil, nil
}

func (m *rmFailureProbeManager) ImageID(_ context.Context, ref string) (string, bool) {
	return "sha256:2222222222222222", ref == "localhost/otter/podman-dev:latest"
}

func (m *rmFailureProbeManager) RemoveImage(_ context.Context, ref string, _ bool) error {
	m.calls = append(m.calls, "rmi "+ref)
	return nil
}

// A box that is gone has its private image and host record freed, even
// when cleaning up after it failed; one still there keeps them.
func TestRemoveFailureFreesPrivateImageProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	box := containermanager.Container{ID: "dev-id", Name: "dev"}
	dir, err := machineDir(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	key := containermanager.BoxKey{Manager: "probe-engine", ID: "dev-id"}
	for name, tc := range map[string]struct {
		m       *rmFailureProbeManager
		wantRmi bool
	}{
		"export cleanup failed":        {&rmFailureProbeManager{}, true},
		"gone, then removal failed":    {&rmFailureProbeManager{removeErr: errors.New("home busy"), goneOnError: true}, true},
		"still there, removal failed":  {&rmFailureProbeManager{removeErr: errors.New("running")}, false},
	} {
		if err := hoststate.Save(dir, key, hoststate.Record{Locked: true}); err != nil {
			t.Fatal(err)
		}
		err := NewRmCommand(tc.m).removeContainer(context.Background(), box, RmOptions{Force: true, JSON: true}, t.TempDir())
		if err == nil {
			t.Errorf("%s: no error", name)
		}
		if got := slices.Contains(tc.m.calls, "rmi localhost/otter/podman-dev:latest"); got != tc.wantRmi {
			t.Errorf("%s: freed the image = %v, want %v (%v)", name, got, tc.wantRmi, err)
		}
		if _, kept, loadErr := hoststate.Load(dir, key); loadErr != nil || kept == tc.wantRmi {
			t.Errorf("%s: host record kept = %v (%v), want %v", name, kept, loadErr, !tc.wantRmi)
		}
	}
}
EOF
overlay_probe 'remove deletes a private image' pkg/commands zz_remove_private_image_probe_test.go 'TestImageInUseProbe|TestRemoveDeletesPrivateImageProbe|TestRemoveFailureFreesPrivateImageProbe'

cat > "$tmp/zz_home_users_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestHomeUsersProbe(t *testing.T) {
	user := t.TempDir()
	x, y := filepath.Join(user, "h", "x"), filepath.Join(user, "h", "y")
	nested := filepath.Join(x, "nested")
	for _, dir := range []string{nested, y} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	anchors := filepath.Join(OtterDataDir(user), "containers")
	if err := os.MkdirAll(anchors, 0o755); err != nil {
		t.Fatal(err)
	}
	for key, target := range map[string]string{
		"podman-a": x, "podman-b": x + "/", "docker-c": y, "nerdctl-nested": nested,
		"nerdctl-gone": filepath.Join(user, "missing"),
	} {
		if err := os.Symlink(target, filepath.Join(anchors, key)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(anchors, "podman-file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := HomeUsers(user, x, "podman-a")
	if err != nil || !reflect.DeepEqual(got, []string{"nerdctl-nested", "podman-b"}) {
		t.Errorf("HomeUsers(x, except podman-a) = %v, %v; want [nerdctl-nested podman-b]", got, err)
	}
	got, err = HomeUsers(user, y+"/", "")
	if err != nil || !reflect.DeepEqual(got, []string{"docker-c"}) {
		t.Errorf("HomeUsers(y/) = %v, %v; want [docker-c]", got, err)
	}
	got, err = HomeUsers(t.TempDir(), x, "")
	if err != nil || len(got) != 0 {
		t.Errorf("no anchors directory: %v, %v; want none", got, err)
	}
}
EOF
overlay_probe 'home users' pkg/containermanager zz_home_users_probe_test.go TestHomeUsersProbe

cat > "$tmp/zz_clone_options_probe_test.go" <<'EOF'
package commands

import (
	"reflect"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestCloneOptionsProbe(t *testing.T) {
	record := &CreateRecord{
		Image: "ghcr.io/x/y:1", Hostname: "box.host", Platform: "linux/arm64", Shell: "zsh", GPU: "nvidia",
		Home: "/home/u/boxes/dev", Volumes: []string{"/a:/a", "/b:/b"}, AdditionalFlags: []string{"--env=A=1"},
		ExtraPackages: []string{"git"}, PreInitHooks: "pre", PostInitHooks: "post", Memory: "2g", Swap: "1g",
		Cpuset: "0-1", CPUThreads: 2, PidsLimit: 99, Init: true, Rootful: true, UsernsNoLimit: true,
		Nopasswd: true, Entry: true, HomeMapping: "acl",
		Unshare:    RecordUnshare{Devsys: true, Groups: true, IPC: true, Netns: true, Process: true, HostFS: true, Tmpfs: true},
		ClonedFrom: &containermanager.CloneOrigin{Source: "older", From: "box"},
	}
	want := CreateOptions{
		ContainerImage: "ghcr.io/x/y:1", OCIImage: "ghcr.io/x/y:1", ContainerHostname: "box.host",
		ContainerPlatform: "linux/arm64", ContainerShell: "zsh", GPU: "nvidia",
		ContainerUserCustomHome: "/home/u/boxes/dev", AdditionalVolumes: []string{"/a:/a", "/b:/b"},
		AdditionalFlags: []string{"--env=A=1"}, AdditionalPackages: []string{"git"},
		ContainerPreInitHook: "pre", ContainerInitHook: "post", Memory: "2g", Swap: "1g", Cpuset: "0-1",
		CPUThreads: 2, PidsLimit: 99, Init: true, Rootful: true, NoUsernsLimit: true, Nopasswd: true,
		GenerateEntry: true, HomeMapping: "acl", UnshareDevsys: true, UnshareGroups: true, UnshareIpc: true,
		UnshareNetNs: true, UnshareProcess: true, UnshareHostFs: true, UnshareTmpfs: true,
	}
	base := createOptionsFromRecord(record)
	if !reflect.DeepEqual(base, want) {
		t.Fatalf("createOptionsFromRecord:\n got %+v\nwant %+v", base, want)
	}

	got, err := applyCloneOverrides(base, CloneOverrides{
		Options: CreateOptions{Memory: "8g", CPUThreads: 7},
		Set:     map[string]bool{"memory": true},
	}, "box")
	if err != nil || got.Memory != "8g" || got.CPUThreads != 2 {
		t.Errorf("memory override: %+v, %v", got, err)
	}
	got, err = applyCloneOverrides(base, CloneOverrides{
		Options: CreateOptions{AdditionalVolumes: []string{"/c:/c"}},
		Set:     map[string]bool{"volume": true},
	}, "box")
	if err != nil || !reflect.DeepEqual(got.AdditionalVolumes, []string{"/c:/c"}) {
		t.Errorf("volume override must replace: %v, %v", got.AdditionalVolumes, err)
	}
	got, err = applyCloneOverrides(base, CloneOverrides{
		Options: CreateOptions{UnshareNetNs: false, GenerateEntry: false, Nopasswd: false},
		Set:     map[string]bool{"unshare-netns": true, "no-entry": true},
	}, "box")
	if err != nil || got.UnshareNetNs || got.GenerateEntry || !got.Nopasswd {
		t.Errorf("bool overrides: %+v, %v", got, err)
	}

	over := CloneOverrides{
		Options: CreateOptions{AdditionalPackages: []string{"vim"}},
		Set:     map[string]bool{"additional-packages": true},
	}
	if _, err := applyCloneOverrides(base, over, "box"); err == nil ||
		!strings.Contains(err.Error(), "--additional-packages") || !strings.Contains(err.Error(), "--from image") {
		t.Errorf("box must refuse --additional-packages: %v", err)
	}
	if got, err := applyCloneOverrides(base, over, "image"); err != nil || !reflect.DeepEqual(got.AdditionalPackages, []string{"vim"}) {
		t.Errorf("image must allow --additional-packages: %v, %v", got.AdditionalPackages, err)
	}
	shellOver := CloneOverrides{
		Options: CreateOptions{ContainerShell: "zsh"},
		Set:     map[string]bool{"shell": true},
	}
	if _, err := applyCloneOverrides(base, shellOver, "box"); err == nil ||
		!strings.Contains(err.Error(), "--shell") || !strings.Contains(err.Error(), "--from image") {
		t.Errorf("box must refuse --shell: %v", err)
	}
	if got, err := applyCloneOverrides(base, shellOver, "image"); err != nil || got.ContainerShell != "zsh" {
		t.Errorf("image must allow --shell: %q, %v", got.ContainerShell, err)
	}
	for _, flag := range []string{"image", "platform", "shell", "initsystem", "pre-init-hooks",
		"post-init-hooks", "additional-packages", "always-pull"} {
		found := false
		for _, refused := range boxRefusedFlags() {
			found = found || refused == flag
		}
		if !found {
			t.Errorf("boxRefusedFlags lacks %s", flag)
		}
	}
	if _, err := applyCloneOverrides(base, CloneOverrides{Set: map[string]bool{"no-such-flag": true}}, "image"); err == nil {
		t.Error("an unknown override key must be an error")
	}

	if got := cloneHostname("host", "host"); got != "" {
		t.Errorf("cloneHostname(default) = %q, want empty", got)
	}
	if got := cloneHostname("mine", "host"); got != "mine" {
		t.Errorf("cloneHostname(custom) = %q, want mine", got)
	}
	taken := map[string]bool{"dev-clone": true, "dev-clone-2": true}
	if got := nextCloneName("dev", func(name string) bool { return taken[name] }); got != "dev-clone-3" {
		t.Errorf("nextCloneName = %q, want dev-clone-3", got)
	}
	if got := nextCloneName("dev", func(string) bool { return false }); got != "dev-clone" {
		t.Errorf("nextCloneName free = %q, want dev-clone", got)
	}
}
EOF
overlay_probe 'clone options' pkg/commands zz_clone_options_probe_test.go TestCloneOptionsProbe

cat > "$tmp/zz_plan_clone_home_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanCloneHomeProbe(t *testing.T) {
	b := t.TempDir()
	dev := filepath.Join(b, "dev")
	clone := filepath.Join(b, "dev-clone")
	x := filepath.Join(b, "x")
	if err := os.MkdirAll(dev, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		source  string
		choice  CloneHomeChoice
		setup   func()
		want    cloneHomePlan
		wantErr string
	}{
		{name: "custom default", source: dev, want: cloneHomePlan{Path: clone, Action: "new", Create: true}},
		{name: "custom default exists empty", source: dev,
			setup: func() { _ = os.MkdirAll(clone, 0o755) },
			want:  cloneHomePlan{Path: clone, Action: "new", Create: false}},
		{name: "custom default exists with content", source: dev,
			setup:   func() { _ = os.WriteFile(filepath.Join(clone, "f"), nil, 0o644) },
			wantErr: "--home"},
		{name: "reuse", source: dev, choice: CloneHomeChoice{Reuse: true},
			want: cloneHomePlan{Path: dev, Action: "reused"}},
		{name: "duplicate", source: dev, choice: CloneHomeChoice{Duplicate: true},
			setup: func() { _ = os.RemoveAll(clone) },
			want:  cloneHomePlan{Path: clone, Action: "duplicated", Create: true, CopyFrom: dev}},
		{name: "shared", source: dev, choice: CloneHomeChoice{Shared: true},
			want: cloneHomePlan{Path: "", Action: "shared"}},
		{name: "given", source: dev, choice: CloneHomeChoice{Path: x},
			want: cloneHomePlan{Path: x, Action: "given"}},
		{name: "relative path", source: dev, choice: CloneHomeChoice{Path: "relative"},
			wantErr: "absolute"},
		{name: "given duplicate non-empty", source: dev, choice: CloneHomeChoice{Path: x, Duplicate: true},
			setup:   func() { _ = os.MkdirAll(x, 0o755); _ = os.WriteFile(filepath.Join(x, "f"), nil, 0o644) },
			wantErr: "empty"},
		{name: "shared source duplicate", source: "", choice: CloneHomeChoice{Duplicate: true},
			wantErr: "--duplicate-home"},
		{name: "shared source default", source: "", want: cloneHomePlan{Path: "", Action: "shared"}},
		{name: "shared source reuse", source: "", choice: CloneHomeChoice{Reuse: true},
			want: cloneHomePlan{Path: "", Action: "shared"}},
		{name: "reuse and shared", source: dev, choice: CloneHomeChoice{Reuse: true, Shared: true},
			wantErr: "can't be combined"},
		{name: "reuse and home", source: dev, choice: CloneHomeChoice{Reuse: true, Path: x},
			wantErr: "can't be combined"},
		{name: "duplicate and reuse", source: dev, choice: CloneHomeChoice{Reuse: true, Duplicate: true},
			wantErr: "can't be combined"},
	}
	for _, c := range cases {
		if c.setup != nil {
			c.setup()
		}
		got, err := planCloneHome(c.source, "dev-clone", c.choice)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: err = %v, want one mentioning %q", c.name, err, c.wantErr)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
}
EOF
overlay_probe 'clone home plans' pkg/commands zz_plan_clone_home_probe_test.go TestPlanCloneHomeProbe

cat > "$tmp/zz_copy_home_probe_test.go" <<'EOF'
package providers

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestCopyHomeProbe(t *testing.T) {
	base := t.TempDir()
	log := filepath.Join(base, "argv")
	t.Setenv("PROBE_ENGINE_LOG", log)
	fake := filepath.Join(base, "engine")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$PROBE_ENGINE_LOG\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	opts := containermanager.CopyHomeOptions{From: "/b/dev", To: "/b/dev-clone"}
	lastLine := func() string {
		t.Helper()
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(log)
		return strings.TrimSpace(string(raw))
	}

	withImage := opts
	withImage.Image = "sha256:abc"
	for name, manager := range map[string]containermanager.ContainerManager{
		"docker":  &Docker{engine: engine{binary: fake}},
		"nerdctl": &Nerdctl{engine: engine{binary: fake}},
	} {
		if err := manager.CopyHome(context.Background(), withImage); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		line := lastLine()
		want := "run --rm --net none --user 0:0 --entrypoint /bin/sh -v /b/dev:/from:ro -v /b/dev-clone:/to sha256:abc -c "
		if !strings.HasPrefix(line, want) || !strings.HasSuffix(line, " sh /from /to") {
			t.Errorf("%s copy through the engine = %q", name, line)
		}
	}

	podman := &Podman{engine: engine{binary: fake}}
	if err := podman.CopyHome(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if line := lastLine(); !strings.HasPrefix(line, "unshare sh -c ") || !strings.HasSuffix(line, " sh /b/dev /b/dev-clone") {
		t.Errorf("rootless podman copy = %q", line)
	}

	rootful := &Docker{engine: engine{binary: "docker", root: true, sudoCommand: fake}}
	if err := rootful.CopyHome(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if line := lastLine(); !strings.HasPrefix(line, "sh -c ") || !strings.HasSuffix(line, " sh /b/dev /b/dev-clone") {
		t.Errorf("rootful copy = %q", line)
	}
}

// A path with a colon, which -v would split, is mounted through a link of
// a safe name, as homes are through their anchors.
func TestCopyHomeColonProbe(t *testing.T) {
	base := t.TempDir()
	log := filepath.Join(base, "argv")
	t.Setenv("PROBE_ENGINE_LOG", log)
	fake := filepath.Join(base, "engine")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$PROBE_ENGINE_LOG\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	from, to := filepath.Join(base, "dev:1"), filepath.Join(base, "dev:1-clone")
	d := &Docker{engine: engine{binary: fake}}
	if err := d.CopyHome(context.Background(), containermanager.CopyHomeOptions{From: from, To: to, Image: "sha256:abc"}); err != nil {
		t.Fatal(err)
	}
	if err := d.RemoveHomeCopy(context.Background(), containermanager.RemoveHomeCopyOptions{Path: to, Image: "sha256:abc", Keep: true}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	runs := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if !strings.HasPrefix(line, "run ") {
			continue
		}
		runs++
		if strings.Contains(line, "dev:1") {
			t.Errorf("a path with a colon reached -v: %s", line)
		}
		if !strings.Contains(line, ":/from:ro") && !strings.Contains(line, ":/otter-home") {
			t.Errorf("no mount: %s", line)
		}
	}
	if runs != 2 {
		t.Errorf("%d engine runs, want 2: %s", runs, raw)
	}
}

// The copy script itself, run on the host: owners, modes and links are
// kept, links are never followed.
func TestCopyHomeScriptProbe(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(from, ".config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, ".config", "a"), []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hostname", filepath.Join(from, "link")); err != nil {
		t.Fatal(err)
	}
	// The source's owner marker stays the source's: the copy is the clone's.
	if err := os.WriteFile(filepath.Join(from, ".otter-custom-home"), []byte("dev\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", copyHomeScript, "sh", from, to).CombinedOutput(); err != nil {
		t.Fatalf("copy script: %v: %s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(to, ".config", "a"))
	info, statErr := os.Stat(filepath.Join(to, ".config", "a"))
	if err != nil || string(data) != "A" || statErr != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("copied file: %q %v %v", data, err, info)
	}
	if target, err := os.Readlink(filepath.Join(to, "link")); err != nil || target != "/etc/hostname" {
		t.Errorf("link not kept as a link: %q %v", target, err)
	}
	if _, err := os.Lstat(filepath.Join(to, ".otter-custom-home")); !os.IsNotExist(err) {
		t.Errorf("the source's owner marker was copied: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(from, ".otter-custom-home")); err != nil {
		t.Errorf("the source lost its owner marker: %v", err)
	}
}
EOF
overlay_probe 'home copies' pkg/containermanager/providers zz_copy_home_probe_test.go 'TestCopyHome(Colon)?Probe|TestCopyHomeScriptProbe'

cat > "$tmp/zz_export_regen_probe_test.go" <<'EOF'
package commands

import (
	"reflect"
	"testing"

	"github.com/reynard-linux/otter/pkg/backupfmt"
)

func TestExportRegenProbe(t *testing.T) {
	app := backupfmt.ExportRecord{Kind: exportKindApp, Source: "/usr/share/applications/probe.desktop",
		Requested: "probe.desktop", ExportLabel: "Probe", Sudo: true, ExtraFlags: "--x", EnterFlags: "--e"}
	got, err := exportCommand(app, "")
	want := []string{otterExportCommand, "--app=probe.desktop", "--skip-ask", "--export-label=Probe",
		"--sudo", "--extra-flags=--x", "--enter-flags=--e"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("app command = %q, %v; want %q", got, err, want)
	}
	app.Requested, app.ExportLabel, app.Sudo, app.ExtraFlags, app.EnterFlags = "", "", false, "", ""
	if got, _ := exportCommand(app, ""); !reflect.DeepEqual(got,
		[]string{otterExportCommand, "--app=/usr/share/applications/probe.desktop", "--skip-ask"}) {
		t.Errorf("app without requested = %q", got)
	}

	bin := backupfmt.ExportRecord{Kind: exportKindBinary, Source: "/usr/bin/rg"}
	got, err = exportCommand(bin, "/home/u/.local/bin/rg-work")
	want = []string{otterExportCommand, "--bin=/usr/bin/rg", "--export-path=/home/u/.local/bin", "--as=rg-work"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("binary command = %q, %v; want %q", got, err, want)
	}
	if _, err := exportCommand(backupfmt.ExportRecord{Kind: "other"}, ""); err == nil {
		t.Error("an unknown export kind must be an error")
	}

	// A binary's export_path is the folder backup writes; nothing else is
	// taken.
	record := backupfmt.ExportRecord{Kind: exportKindBinary, Path: "/home/u/.local/bin/rg",
		ExportPath: "/home/u/.local/bin", ExportedAs: "rg"}
	if dest, err := restoreExportDestination(record, nil, "/home/u"); err != nil || dest != "/home/u/.local/bin/rg" {
		t.Errorf("binary destination = %q, %v", dest, err)
	}
	for _, bad := range []backupfmt.ExportRecord{
		{Kind: exportKindBinary, Path: "/home/u/.local/bin/rg", ExportPath: "/home/u/.local/bin/rg", ExportedAs: "rg"},
		{Kind: exportKindBinary, Path: "/home/u/.local/bin/rg", ExportedAs: "rg"},
		{Kind: exportKindBinary, Path: "/home/u/.local/bin/rg", ExportPath: "/home/u/.local/bin"},
	} {
		if _, err := restoreExportDestination(bad, nil, "/home/u"); err == nil {
			t.Errorf("accepted export_path %q, exported_as %q", bad.ExportPath, bad.ExportedAs)
		}
	}

	owner := ExportOwner{Container: "dev", Manager: "podman"}
	binRecord := ExportRecord{Kind: exportKindBinary, Owner: owner, Path: "/home/u/.local/bin/rg"}
	if got := cloneExportDest(binRecord, "work"); got != "/home/u/.local/bin/rg-work" {
		t.Errorf("binary clone dest = %q", got)
	}
	// otter-export's default name is <binary>-<box>: the clone's swaps the
	// box's name for its own.
	binRecord.Path = "/home/u/.local/bin/rg-dev"
	if got := cloneExportDest(binRecord, "work"); got != "/home/u/.local/bin/rg-work" {
		t.Errorf("default-named binary clone dest = %q", got)
	}
	binRecord.Owner.Rootful = true
	binRecord.Path = "/home/u/.local/bin/rg-rootful-dev"
	if got := cloneExportDest(binRecord, "work"); got != "/home/u/.local/bin/rg-rootful-work" {
		t.Errorf("rootful default-named binary clone dest = %q", got)
	}
	binRecord.Owner.Rootful = false
	appRecord := ExportRecord{Kind: exportKindApp, Owner: owner,
		Path: "/home/u/.local/share/applications/podman-dev-probe-1234abcd.desktop"}
	if got := cloneExportDest(appRecord, "work"); got != "/home/u/.local/share/applications/podman-work-probe-1234abcd.desktop" {
		t.Errorf("app clone dest = %q", got)
	}
	appRecord.Owner.Rootful = true
	appRecord.Path = "/home/u/.local/share/applications/rootful-podman-dev-probe-1234abcd.desktop"
	if got := cloneExportDest(appRecord, "work"); got != "/home/u/.local/share/applications/rootful-podman-work-probe-1234abcd.desktop" {
		t.Errorf("rootful app clone dest = %q", got)
	}
}
EOF
overlay_probe 'export regeneration' pkg/commands zz_export_regen_probe_test.go TestExportRegenProbe

cat > "$tmp/zz_clone_command_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/ui"
)

type cloneProbeBox struct {
	id, status, image, private, home, creationToken, receiptDir string
	exit                                            int
	markers                          map[string][]byte
}

type cloneProbeManager struct {
	containermanager.ContainerManager
	// removed holds each removal's options.
	removed    map[string]containermanager.RmOptions
	calls      []string
	boxes      map[string]*cloneProbeBox
	images     map[string]string
	failCreate bool
	// failMarkers fails writing a box's markers.
	failMarkers bool
	// createThenFail makes the container, then fails, as a create that
	// fails after the engine call does.
	createThenFail bool
	// raceCreate supplies a competing container after the name checks.
	raceCreate bool
	// failStart fails a start of the named box.
	failStart string
	// onCommit runs after the commit, as another process might.
	onCommit func()
	// cancel runs right after the source is stopped.
	cancel context.CancelFunc
	// stopErr fails the stop; stopKeepsRunning fails it before the box
	// stopped, else after (an engine call killed as it finished).
	stopErr          error
	stopKeepsRunning bool
}

func (m *cloneProbeManager) call(format string) { m.calls = append(m.calls, format) }

func (m *cloneProbeManager) Name() string                                  { return "podman" }
func (m *cloneProbeManager) NeedsHomeMapping(context.Context) (bool, error) { return false, nil }
func (m *cloneProbeManager) Exists(_ context.Context, name string) bool    { return m.boxes[name] != nil }
func (m *cloneProbeManager) ImageExists(context.Context, string) bool      { return true }
func (m *cloneProbeManager) IsSetupDone(context.Context, string) bool      { return true }

func (m *cloneProbeManager) FileExistsInContainer(context.Context, string, string) (bool, error) {
	return false, nil
}

func (m *cloneProbeManager) InspectContainer(_ context.Context, name string) (*containermanager.InspectResult, error) {
	box := m.boxes[name]
	if box == nil {
		return nil, containermanager.ErrContainerNotFound
	}
	hostname, _ := os.Hostname()
	return &containermanager.InspectResult{
		ContainerID: box.id, ContainerStatus: box.status, ContainerExitCode: box.exit,
		ContainerImage: box.image, PrivateImage: box.private, ContainerHostname: hostname,
		CreationToken: box.creationToken,
		ContainerCustomHomeSource: box.home,
	}, nil
}

func (m *cloneProbeManager) ReadMarkers(_ context.Context, name string) (map[string][]byte, error) {
	return m.boxes[name].markers, nil
}

func (m *cloneProbeManager) WriteMarkers(_ context.Context, name string, files map[string][]byte) error {
	m.call("markers " + name)
	if m.failMarkers {
		return errors.New("probe marker failure")
	}
	for file, data := range files {
		m.boxes[name].markers[file] = data
	}
	return nil
}

func (m *cloneProbeManager) Stop(_ context.Context, names []string, _ bool) error {
	m.call("stop " + strings.Join(names, " "))
	if m.stopErr != nil && m.stopKeepsRunning {
		return m.stopErr
	}
	for _, name := range names {
		m.boxes[name].status = "exited"
	}
	if m.cancel != nil {
		m.cancel()
	}
	return m.stopErr
}

func (m *cloneProbeManager) Pause(_ context.Context, name string) error {
	m.call("pause " + name)
	m.boxes[name].status = "paused"
	return nil
}

func (m *cloneProbeManager) Start(_ context.Context, name string) error {
	m.call("start " + name)
	if name == m.failStart {
		return errors.New("probe start failure")
	}
	m.boxes[name].status = "running"
	return nil
}

func (m *cloneProbeManager) RemoveHomeCopy(_ context.Context, opts containermanager.RemoveHomeCopyOptions) error {
	m.call(fmt.Sprintf("rmhomecopy %s image=%s keep=%t", opts.Path, opts.Image, opts.Keep))
	entries, _ := os.ReadDir(opts.Path)
	for _, entry := range entries {
		_ = os.RemoveAll(filepath.Join(opts.Path, entry.Name()))
	}
	if !opts.Keep {
		return os.Remove(opts.Path)
	}
	return nil
}

func (m *cloneProbeManager) Commit(_ context.Context, id, tag string) error {
	m.call("commit " + id + " " + tag)
	m.images[tag] = "committed-image-id"
	if m.onCommit != nil {
		m.onCommit()
	}
	return nil
}

func (m *cloneProbeManager) TagImage(_ context.Context, src, dst string) error {
	m.call("tag " + src + " " + dst)
	m.images[dst] = src
	return nil
}

func (m *cloneProbeManager) ImageID(_ context.Context, ref string) (string, bool) {
	id, ok := m.images[ref]
	return id, ok
}

func (m *cloneProbeManager) Create(_ context.Context, opts containermanager.CreateOptions) error {
	m.call("create " + opts.ContainerName + " " + opts.ContainerImage + " private=" + opts.PrivateImage)
	if m.raceCreate {
		m.boxes[opts.ContainerName] = &cloneProbeBox{id: "other-id", status: "exited", markers: map[string][]byte{}}
		return errors.New("name is already in use")
	}
	if m.failCreate {
		return errors.New("probe create failure")
	}
	if err := containermanager.EnsureCustomHome(opts.ContainerUserCustomHome, opts.ContainerName, opts.TargetUserHome); err != nil {
		return err
	}
	m.boxes[opts.ContainerName] = &cloneProbeBox{
		id: opts.ContainerName + "-id", status: "created", image: opts.ContainerImage,
		private: opts.PrivateImage, home: opts.ContainerUserCustomHome, markers: map[string][]byte{},
		creationToken: opts.CreationToken, receiptDir: opts.ReceiptDir,
	}
	if m.createThenFail {
		return errors.New("probe failure after the container was made")
	}
	return nil
}

func (m *cloneProbeManager) Remove(_ context.Context, name string, opts containermanager.RmOptions) error {
	if m.boxes[name] == nil {
		for key, box := range m.boxes {
			if box.id == name {
				name = key
				break
			}
		}
	}
	m.call("rm " + name)
	if m.removed == nil {
		m.removed = map[string]containermanager.RmOptions{}
	}
	m.removed[name] = opts
	delete(m.boxes, name)
	return nil
}

func (m *cloneProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	var out []containermanager.Container
	for name := range m.boxes {
		out = append(out, containermanager.Container{Name: name, Labels: map[string]string{"otter.managed_container": "1"}})
	}
	return out, nil
}

func (m *cloneProbeManager) ContainerImageID(_ context.Context, name string) (string, bool) {
	if box := m.boxes[name]; box != nil {
		if id, ok := m.images[box.image]; ok {
			return id, true
		}
		return box.image, true
	}
	return "", false
}

func (m *cloneProbeManager) RemoveImage(_ context.Context, ref string, _ bool) error {
	m.call("rmi " + ref)
	delete(m.images, ref)
	return nil
}

func (m *cloneProbeManager) CopyHome(_ context.Context, opts containermanager.CopyHomeOptions) error {
	m.call("copyhome " + opts.From + " " + opts.To)
	return nil
}

func cloneProbeSetup(t *testing.T, status string) (*cloneProbeManager, string) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	for _, dir := range []string{home, filepath.Join(base, "config"), filepath.Join(base, "run"), filepath.Join(home, "boxes", "dev")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("OTTER_REGISTRY_PROPERTIES_FILE", filepath.Join(base, "no-registry.json"))
	restoreControllers := cgroupControllers
	t.Cleanup(func() { cgroupControllers = restoreControllers })
	cgroupControllers = func() (map[string]bool, bool) {
		return map[string]bool{"cpu": true, "cpuset": true, "memory": true, "pids": true}, true
	}
	markers, err := containermanager.Markers{OCIImage: "docker.io/x:1"}.Files()
	if err != nil {
		t.Fatal(err)
	}
	markers[containermanager.MarkerBootstrapped] = nil
	return &cloneProbeManager{
		boxes: map[string]*cloneProbeBox{"dev": {
			id: "dev-id", status: status, image: "docker.io/x:1", home: filepath.Join(home, "boxes", "dev"), markers: markers,
		}},
		images: map[string]string{"docker.io/x:1": "registry-image-id"},
	}, home
}

func cloneProbeRun(m *cloneProbeManager, opts CloneOptions) (*CloneResult, error) {
	return cloneProbeRunCtx(context.Background(), m, opts)
}

func cloneProbeRunCtx(ctx context.Context, m *cloneProbeManager, opts CloneOptions) (*CloneResult, error) {
	opts.JSON = true
	return NewCloneCommand(&config.Values{}, m, ui.NewDevNullProgress()).Execute(ctx, opts)
}

func cloneProbeIndex(calls []string, prefix string) int {
	return slices.IndexFunc(calls, func(call string) bool { return strings.HasPrefix(call, prefix) })
}

func cloneProbeMutated(calls []string) []string {
	var out []string
	for _, call := range calls {
		for _, verb := range []string{"stop ", "start ", "commit ", "create ", "rm ", "rmi ", "copyhome ", "markers "} {
			if strings.HasPrefix(call, verb) {
				out = append(out, call)
			}
		}
	}
	return out
}

func TestCloneBoxProbe(t *testing.T) {
	const private = "localhost/otter/podman-dev-clone:latest"
	m, home := cloneProbeSetup(t, "exited")
	result, err := cloneProbeRun(m, CloneOptions{Source: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	commit, create := cloneProbeIndex(m.calls, "commit dev-id "+private), cloneProbeIndex(m.calls, "create dev-clone "+private+" private="+private)
	if commit < 0 || create < 0 || commit > create {
		t.Fatalf("calls = %v, want the commit to the private image, then create from it", m.calls)
	}
	markers := m.boxes["dev-clone"].markers
	if string(markers[containermanager.MarkerOCIImage]) != "docker.io/x:1\n" ||
		string(markers[containermanager.MarkerClonedFrom]) != "dev\nbox\n" {
		t.Errorf("clone markers: oci-image %q, cloned-from %q", markers[containermanager.MarkerOCIImage], markers[containermanager.MarkerClonedFrom])
	}
	wantHome := filepath.Join(home, "boxes", "dev-clone")
	if result.Name != "dev-clone" || result.From != "box" || result.Image != private ||
		result.Home != wantHome || result.HomeAction != "new" || result.RestartedSource {
		t.Errorf("result = %+v", result)
	}
	if m.boxes["dev-clone"].home != wantHome {
		t.Errorf("clone home = %q, want %q", m.boxes["dev-clone"].home, wantHome)
	}
	if info, err := os.Stat(wantHome); err != nil || !info.IsDir() {
		t.Errorf("clone home folder not made: %v", err)
	}
}

func TestCloneImageOfCloneProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "running")
	m.boxes["dev"].private = "localhost/otter/podman-dev:latest"
	m.boxes["dev"].image = "localhost/otter/podman-dev:latest"
	result, err := cloneProbeRun(m, CloneOptions{Source: "dev", As: "fresh", From: "image"})
	if err != nil {
		t.Fatal(err)
	}
	if cloneProbeIndex(m.calls, "commit ") >= 0 || cloneProbeIndex(m.calls, "stop ") >= 0 {
		t.Errorf("an image clone committed or stopped: %v", m.calls)
	}
	if cloneProbeIndex(m.calls, "create fresh docker.io/x:1 private=") < 0 {
		t.Errorf("calls = %v, want create from the registry image", m.calls)
	}
	if string(m.boxes["fresh"].markers[containermanager.MarkerClonedFrom]) != "dev\nimage\n" || result.Image != "docker.io/x:1" {
		t.Errorf("image clone: marker %q, result %+v", m.boxes["fresh"].markers[containermanager.MarkerClonedFrom], result)
	}
}

func TestCloneRunningSourceProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "running")
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev"}); err == nil || !strings.Contains(err.Error(), "--stop") {
		t.Fatalf("a running source without --stop: %v", err)
	}
	if mutated := cloneProbeMutated(m.calls); len(mutated) != 0 {
		t.Fatalf("refused clone changed things: %v", mutated)
	}
	result, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true})
	if err != nil {
		t.Fatal(err)
	}
	if m.calls[0] != "stop dev" || m.calls[len(m.calls)-1] != "start dev" || !result.RestartedSource {
		t.Errorf("calls = %v, result %+v; want stop dev first and start dev last", m.calls, result)
	}
}

func TestCloneRollbackProbe(t *testing.T) {
	const private = "localhost/otter/podman-dev-clone:latest"
	m, home := cloneProbeSetup(t, "running")
	m.failCreate = true
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err == nil {
		t.Fatal("a failed create must fail the clone")
	}
	rmi, start := cloneProbeIndex(m.calls, "rmi "+private), cloneProbeIndex(m.calls, "start dev")
	if rmi < 0 || start < rmi || start != len(m.calls)-1 {
		t.Errorf("calls = %v; want the private image removed, then the source started last", m.calls)
	}
	if _, err := os.Stat(filepath.Join(home, "boxes", "dev-clone")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the clone's new home survived the rollback: %v", err)
	}
	if _, ok := m.images[private]; ok {
		t.Error("the private image survived the rollback")
	}

	m, home = cloneProbeSetup(t, "running")
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	if _, err := cloneProbeRunCtx(ctx, m, CloneOptions{Source: "dev", Stop: true}); err == nil {
		t.Fatal("a cancelled clone must fail")
	}
	if last := m.calls[len(m.calls)-1]; last != "start dev" || m.boxes["dev-clone"] != nil {
		t.Errorf("cancelled clone: calls %v", m.calls)
	}
	if _, err := os.Stat(filepath.Join(home, "boxes", "dev-clone")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the cancelled clone's home survived: %v", err)
	}
}

// A stop that fails once the source has stopped (Ctrl-C killing the
// engine call) still starts it again; one that fails before doesn't.
func TestCloneFailedStopProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "running")
	m.stopErr = errors.New("signal: interrupt")
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err == nil {
		t.Fatal("a failed stop must fail the clone")
	}
	if last := m.calls[len(m.calls)-1]; last != "start dev" || m.boxes["dev"].status == "exited" {
		t.Errorf("stopped, then failed: calls %v", m.calls)
	}
	m, _ = cloneProbeSetup(t, "running")
	m.stopErr, m.stopKeepsRunning = errors.New("engine refused"), true
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err == nil {
		t.Fatal("a failed stop must fail the clone")
	}
	if slices.Contains(m.calls, "start dev") {
		t.Errorf("failed while running: calls %v", m.calls)
	}
}

// A paused source is left paused, as it was found, after the clone and
// after a failed one.
func TestClonePausedSourceProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "paused")
	var out bytes.Buffer
	if err := NewCloneCommand(&config.Values{}, m, ui.NewDevNullProgress()).Run(context.Background(), &out,
		CloneOptions{Source: "dev", Stop: true, NoApply: true}); err != nil || !strings.Contains(out.String(), "pause it again") {
		t.Errorf("plan = %q, %v", out.String(), err)
	}
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err != nil {
		t.Fatal(err)
	}
	if got := m.calls[len(m.calls)-2:]; !slices.Equal(got, []string{"start dev", "pause dev"}) || m.boxes["dev"].status != "paused" {
		t.Errorf("after the clone: calls %v, status %s", m.calls, m.boxes["dev"].status)
	}
	m, _ = cloneProbeSetup(t, "paused")
	m.failCreate = true
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err == nil {
		t.Fatal("the clone must fail")
	}
	if m.boxes["dev"].status != "paused" {
		t.Errorf("after a failed clone: calls %v, status %s", m.calls, m.boxes["dev"].status)
	}
}

// An image left under the clone's image name that no box uses is taken
// over, as restore does: freed once the clone is made, put back if it
// fails.
func TestCloneLeftoverImageProbe(t *testing.T) {
	const ref = "localhost/otter/podman-dev-clone:latest"
	m, _ := cloneProbeSetup(t, "running")
	m.images[ref] = "leftover-id"
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err != nil {
		t.Fatal(err)
	}
	if m.images[ref] != "committed-image-id" || !slices.Contains(m.calls, "rmi leftover-id") {
		t.Errorf("after the clone: images %v, calls %v", m.images, m.calls)
	}
	m, _ = cloneProbeSetup(t, "running")
	m.images[ref] = "leftover-id"
	m.failCreate = true
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err == nil {
		t.Fatal("the clone must fail")
	}
	if m.images[ref] != "leftover-id" || slices.Contains(m.calls, "rmi leftover-id") {
		t.Errorf("after a failed clone: images %v, calls %v", m.images, m.calls)
	}
}

func TestCloneRefusalsProbe(t *testing.T) {
	cases := map[string]func(m *cloneProbeManager, home string) CloneOptions{
		"existing --as": func(m *cloneProbeManager, _ string) CloneOptions {
			m.boxes["taken"] = &cloneProbeBox{id: "taken-id", status: "exited", markers: map[string][]byte{}}
			return CloneOptions{Source: "dev", As: "taken", Stop: true}
		},
		"non-empty adjacent folder": func(_ *cloneProbeManager, home string) CloneOptions {
			dir := filepath.Join(home, "boxes", "dev-clone")
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, "f"), nil, 0o644)
			return CloneOptions{Source: "dev", Stop: true}
		},
		"refused override": func(*cloneProbeManager, string) CloneOptions {
			return CloneOptions{Source: "dev", Stop: true, Overrides: CloneOverrides{
				Options: CreateOptions{AdditionalPackages: []string{"vim"}},
				Set:     map[string]bool{"additional-packages": true},
			}}
		},
		"private image used by another box": func(m *cloneProbeManager, _ string) CloneOptions {
			m.images["localhost/otter/podman-dev-clone:latest"] = "leftover-id"
			m.boxes["other"] = &cloneProbeBox{id: "other-id", status: "exited", image: "localhost/otter/podman-dev-clone:latest",
				markers: map[string][]byte{}}
			return CloneOptions{Source: "dev", Stop: true}
		},
		"--stop with --from image": func(*cloneProbeManager, string) CloneOptions {
			return CloneOptions{Source: "dev", From: "image", Stop: true}
		},
		"broken source": func(m *cloneProbeManager, _ string) CloneOptions {
			m.boxes["dev"].status, m.boxes["dev"].exit = "exited", containermanager.BrokenExitCode
			return CloneOptions{Source: "dev"}
		},
	}
	for name, setup := range cases {
		m, home := cloneProbeSetup(t, "running")
		if _, err := cloneProbeRun(m, setup(m, home)); err == nil {
			t.Errorf("%s: clone succeeded", name)
		}
		if mutated := cloneProbeMutated(m.calls); len(mutated) != 0 {
			t.Errorf("%s: refused clone changed things: %v", name, mutated)
		}
	}
}

func TestCloneRootfulValidationProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "exited")
	cgroupControllers = func() (map[string]bool, bool) {
		return map[string]bool{"cpu": true, "cpuset": false, "memory": true, "pids": true}, true
	}
	res, err := cloneProbeRun(m, CloneOptions{
		Source:  "dev",
		Rootful: true,
		Overrides: CloneOverrides{
			Options: CreateOptions{Cpuset: "0"},
			Set:     map[string]bool{"cpuset": true},
		},
	})
	if err != nil || !strings.Contains(res.Image, "rootful-podman-dev-clone") {
		t.Fatalf("rootful clone with cpuset failed: res=%+v err=%v", res, err)
	}
}

func TestClonePlanProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "running")
	plan, err := NewCloneCommand(&config.Values{}, m, ui.NewDevNullProgress()).Plan(context.Background(), CloneOptions{
		Source: "dev", Stop: true, NoApply: true,
		// --unshare-ipc=false is what the box already has: not a change.
		Overrides: CloneOverrides{Options: CreateOptions{Memory: "8g"},
			Set: map[string]bool{"memory": true, "unshare-ipc": true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if mutated := cloneProbeMutated(m.calls); len(mutated) != 0 {
		t.Fatalf("plan changed things: %v", mutated)
	}
	if plan.ChangedOptions["memory"] != "8g" || len(plan.ChangedOptions) != 1 || !plan.SourceRunning || !plan.WouldStop ||
		plan.Image != "localhost/otter/podman-dev-clone:latest" || plan.HomeAction != "new" || plan.Name != "dev-clone" {
		t.Errorf("plan = %+v", plan)
	}
}

// A clone made before the source fails to start again is kept, and the
// error says so.
func TestCloneRestartFailureKeepsCloneProbe(t *testing.T) {
	m, home := cloneProbeSetup(t, "running")
	m.failStart = "dev"
	result, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true})
	if err == nil || !strings.Contains(err.Error(), "could not start 'dev' again") {
		t.Fatalf("err = %v", err)
	}
	if result == nil || result.Name != "dev-clone" || result.RestartedSource {
		t.Errorf("result = %+v", result)
	}
	if m.boxes["dev-clone"] == nil || cloneProbeIndex(m.calls, "rmi ") >= 0 || cloneProbeIndex(m.calls, "rm ") >= 0 {
		t.Errorf("the clone was undone: calls %v", m.calls)
	}
	if _, err := os.Stat(filepath.Join(home, "boxes", "dev-clone")); err != nil {
		t.Errorf("the clone's home went: %v", err)
	}
}

// A container create made before failing is removed; a box someone else
// made under the clone's name meanwhile is not.
func TestCloneCreateLeftoversProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "exited")
	m.createThenFail = true
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev"}); err == nil {
		t.Fatal("a failed create must fail the clone")
	}
	if m.boxes["dev-clone"] != nil || cloneProbeIndex(m.calls, "rm dev-clone") < 0 {
		t.Errorf("the half-made clone was left: calls %v", m.calls)
	}

	m, _ = cloneProbeSetup(t, "exited")
	m.onCommit = func() {
		m.boxes["dev-clone"] = &cloneProbeBox{id: "other-id", status: "exited", markers: map[string][]byte{}}
	}
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("a name taken meanwhile: err = %v", err)
	}
	if m.boxes["dev-clone"] == nil || m.boxes["dev-clone"].id != "other-id" || cloneProbeIndex(m.calls, "rm dev-clone") >= 0 {
		t.Errorf("the other box was removed: calls %v", m.calls)
	}

	for _, from := range []string{"box", "image"} {
		m, _ = cloneProbeSetup(t, "exited")
		m.raceCreate = true
		if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", From: from}); err == nil {
			t.Fatalf("%s: clone succeeded despite the engine's name conflict", from)
		}
		if box := m.boxes["dev-clone"]; box == nil || box.id != "other-id" {
			t.Errorf("%s: rollback removed the competing container: %v", from, m.calls)
		}
	}

	m, home := cloneProbeSetup(t, "running")
	folder := filepath.Join(home, "boxes", "dev-clone")
	m.cancel = func() {
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "work"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Stop: true}); err == nil {
		t.Fatal("clone adopted a home created after planning")
	}
	if data, err := os.ReadFile(filepath.Join(folder, "work")); err != nil || string(data) != "keep" {
		t.Errorf("clone modified the competing home: %q, %v", data, err)
	}
}

// Values create would refuse are refused before the source is stopped,
// its home copied or the box committed.
func TestCloneValidatesFirstProbe(t *testing.T) {
	cases := map[string]CloneOptions{
		"memory":       {Overrides: CloneOverrides{Options: CreateOptions{Memory: "999999g"}, Set: map[string]bool{"memory": true}}},
		"cpuset":       {Overrides: CloneOverrides{Options: CreateOptions{Cpuset: "x"}, Set: map[string]bool{"cpuset": true}}},
		"hostname":     {Overrides: CloneOverrides{Options: CreateOptions{ContainerHostname: "bad_host"}, Set: map[string]bool{"hostname": true}}},
		"name":         {As: "bad name"},
		"escaping name": {As: "../x"},
		"relative home": {Home: CloneHomeChoice{Path: "relative"}},
	}
	for name, opts := range cases {
		m, home := cloneProbeSetup(t, "running")
		opts.Source, opts.Stop = "dev", true
		opts.Home.Duplicate = true
		if _, err := cloneProbeRun(m, opts); err == nil {
			t.Errorf("%s: clone succeeded", name)
		}
		if mutated := cloneProbeMutated(m.calls); len(mutated) != 0 {
			t.Errorf("%s: refused clone changed things: %v", name, mutated)
		}
		if _, err := os.Stat(filepath.Join(home, "x")); err == nil {
			t.Errorf("%s: a home was made outside boxes", name)
		}
	}
}

// Undoing a copied home deletes it with the reach the copy had.
func TestCloneHomeCopyRollbackProbe(t *testing.T) {
	m, home := cloneProbeSetup(t, "exited")
	m.failCreate = true
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev", Home: CloneHomeChoice{Duplicate: true}}); err == nil {
		t.Fatal("a failed create must fail the clone")
	}
	path := filepath.Join(home, "boxes", "dev-clone")
	if cloneProbeIndex(m.calls, "rmhomecopy "+path+" image= keep=true") < 0 {
		t.Errorf("the copied home was not removed through the engine: %v", m.calls)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the copied home survived: %v", err)
	}
}

// The plan and result list every exported path, renamed for the clone.
func TestCloneExportPathsProbe(t *testing.T) {
	owner := ExportOwner{Container: "dev", Manager: "podman"}
	records := []ExportRecord{
		{Kind: exportKindBinary, Owner: owner, Path: "/h/.local/bin/rg-dev"},
		{Kind: exportKindApp, Owner: owner, Path: "/h/.local/share/applications/podman-dev-rg-1234abcd.desktop"},
	}
	want := []string{"/h/.local/bin/rg-work", "/h/.local/share/applications/podman-work-rg-1234abcd.desktop"}
	if got := cloneExportPaths(records, "work"); !slices.Equal(got, want) {
		t.Errorf("cloneExportPaths = %q, want %q", got, want)
	}
	m, _ := cloneProbeSetup(t, "exited")
	plan, err := NewCloneCommand(&config.Values{}, m, ui.NewDevNullProgress()).Plan(context.Background(), CloneOptions{Source: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(plan)
	if !strings.Contains(string(data), `"exports":[]`) {
		t.Errorf("plan JSON = %s, want an empty list of export paths", data)
	}
	result, err := cloneProbeRun(m, CloneOptions{Source: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(result); !strings.Contains(string(data), `"exports":[]`) {
		t.Errorf("result JSON = %s, want an empty list of export paths", data)
	}
}

// cloneProbeState is a box's ephemeral state, from its host record.
func cloneProbeState(t *testing.T, m *cloneProbeManager, name string) *ephemeral.State {
	t.Helper()
	inspect, err := m.InspectContainer(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	record, err := readBoxRecord(context.Background(), m, inspect)
	if err != nil {
		t.Fatal(err)
	}
	return record.Ephemeral
}

// A clone of an ephemeral box is not ephemeral. A box made ephemeral gets
// the state it was given in its host record.
func TestCreateEphemeralStateProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "exited")
	exit, _ := ephemeral.ParsePolicy("exit")
	source, err := m.InspectContainer(context.Background(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	if err := updateBoxRecord(context.Background(), m, source, func(r *hoststate.Record) bool {
		r.Ephemeral = ephemeral.NewState(exit, time.Now(), "boot")
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := cloneProbeRun(m, CloneOptions{Source: "dev"}); err != nil {
		t.Fatal(err)
	}
	if state := cloneProbeState(t, m, "dev-clone"); state != nil {
		t.Errorf("a clone's ephemeral state = %+v, want none", state)
	}
	runs, _ := ephemeral.ParsePolicy("runs:2")
	created, err := NewCreateCommand(&config.Values{}, m, ui.NewDevNullProgress()).Execute(context.Background(), CreateOptions{
		ContainerName: "eph", ContainerImage: "docker.io/x:1",
		Ephemeral: ephemeral.NewState(runs, time.Now(), "boot"),
	})
	if err != nil || created == nil {
		t.Fatalf("create: %v", err)
	}
	if state := cloneProbeState(t, m, "eph"); state == nil || state.Policy != runs {
		t.Errorf("an ephemeral box's state = %+v", state)
	}
	if m.boxes["eph"].creationToken == "" {
		t.Error("create made a box without a creation token")
	}
	inspect, err := m.InspectContainer(context.Background(), "eph")
	if err != nil {
		t.Fatal(err)
	}
	if record, err := readBoxRecord(context.Background(), m, inspect); err != nil || record.Locked {
		t.Errorf("a new box's record = %+v (%v), want unlocked", record, err)
	}
}

// A box gets its own receipt folder, named by its creation token, which a
// failed create and the box's removal take away.
func TestReceiptDirLifecycleProbe(t *testing.T) {
	m, home := cloneProbeSetup(t, "exited")
	ctx := context.Background()
	machine, err := machineDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) error {
		_, err := NewCreateCommand(&config.Values{}, m, ui.NewDevNullProgress()).Execute(ctx, CreateOptions{
			ContainerName: name, ContainerImage: "docker.io/x:1",
		})
		return err
	}
	if err := create("rcpt"); err != nil {
		t.Fatal(err)
	}
	box := m.boxes["rcpt"]
	dir, err := hoststate.ReceiptDir(machine, box.creationToken)
	if err != nil || box.receiptDir != dir {
		t.Fatalf("the engine got receipt folder %q, want %q (%v)", box.receiptDir, dir, err)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("receipt folder %s: %v %v", dir, info, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "receipt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err = NewRmCommand(m).removeContainer(ctx, containermanager.Container{Name: "rcpt"}, RmOptions{Force: true, JSON: true}, home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the removed box's receipt folder survived: %v", err)
	}

	for i, fail := range []*bool{&m.failCreate, &m.createThenFail, &m.failMarkers} {
		*fail = true
		if err := create(fmt.Sprintf("bad%d", i)); err == nil {
			t.Fatalf("case %d: create succeeded", i)
		}
		*fail = false
		if entries, _ := os.ReadDir(filepath.Join(machine, "receipts")); len(entries) != 0 {
			t.Errorf("case %d: a receipt folder was left: %v", i, entries)
		}
	}
}

// holdUserDaemon holds the user daemon's folder until the test ends, as
// a running daemon does.
func holdUserDaemon(t *testing.T) {
	t.Helper()
	dir, err := machineDir(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if running, _ := daemon.Running(dir); running {
		return
	}
	endpoint, err := daemon.Listen(dir, "probe", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
}

func dipProbeRun(t *testing.T, m *cloneProbeManager, cfg *config.Values, opts DipOptions,
	enterErr error) (int, error, []EnterOptions) {
	t.Helper()
	holdUserDaemon(t)
	var entered []EnterOptions
	cmd := NewDipCommand(cfg, m, ui.NewDevNullProgress())
	cmd.enter = func(_ context.Context, o EnterOptions) error {
		entered = append(entered, o)
		return enterErr
	}
	code, err := cmd.Execute(context.Background(), opts)
	return code, err, entered
}

// otter dip makes an ephemeral box with its own home and no entry, enters
// it, and passes the session's exit code on.
// A home left in ephemeral/<name> by an earlier box is never taken over:
// --name refuses it, a generated name passes it by.
func TestDipLeftoverHomeProbe(t *testing.T) {
	m, home := cloneProbeSetup(t, "exited")
	left := filepath.Join(home, ".local", "share", "otter", "ephemeral", "proj")
	if err := os.MkdirAll(left, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(left, "work"), []byte("months of it"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err, entered := dipProbeRun(t, m, &config.Values{}, DipOptions{Name: "proj", Create: CreateOptions{ContainerImage: "docker.io/x:1"}}, nil)
	if err == nil || !strings.Contains(err.Error(), left) || len(entered) != 0 || len(cloneProbeMutated(m.calls)) != 0 {
		t.Errorf("--name onto a leftover home: %v, entered %v, calls %q", err, entered, m.calls)
	}
	// With a home of its own, the name is free, and the leftover is left.
	elsewhere := filepath.Join(home, "elsewhere")
	if _, err, _ := dipProbeRun(t, m, &config.Values{}, DipOptions{Name: "proj",
		Create: CreateOptions{ContainerImage: "docker.io/x:1", ContainerUserCustomHome: elsewhere}}, nil); err != nil {
		t.Errorf("--name with --home: %v", err)
	}
	if box := m.boxes["proj"]; box == nil || box.home != elsewhere {
		t.Errorf("--name with --home made %+v", box)
	}
	if data, err := os.ReadFile(filepath.Join(left, "work")); err != nil || string(data) != "months of it" {
		t.Errorf("the leftover home changed: %q, %v", data, err)
	}

	m, home = cloneProbeSetup(t, "exited")
	holdUserDaemon(t)
	cmd := NewDipCommand(&config.Values{}, m, ui.NewDevNullProgress())
	cmd.enter = func(context.Context, EnterOptions) error { return nil }
	calls := 0
	cmd.intn = func(int) int { calls++; return 0 }
	first := ephemeral.GenerateName(func(string) bool { return false }, func(int) int { return 0 })
	if err := os.MkdirAll(filepath.Join(home, ".local", "share", "otter", "ephemeral", first), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Execute(context.Background(), DipOptions{Create: CreateOptions{ContainerImage: "docker.io/x:1"}}); err != nil {
		t.Fatal(err)
	}
	if m.boxes[first] != nil {
		t.Errorf("a generated name took over %s's leftover home", first)
	}
}

// A dip that fails before its session ever ran (interrupted, a stalled
// setup) is removed with its home: no policy would ever remove it.
func TestDipInterruptedProbe(t *testing.T) {
	m, home := cloneProbeSetup(t, "exited")
	_, err, _ := dipProbeRun(t, m, &config.Values{}, DipOptions{Name: "cut", Create: CreateOptions{ContainerImage: "docker.io/x:1"}},
		errors.New("setup stalled"))
	if err == nil || !strings.Contains(err.Error(), "setup stalled") || !strings.Contains(err.Error(), "removed the box and its home") {
		t.Errorf("err = %v", err)
	}
	if m.boxes["cut"] != nil {
		t.Error("the box was left behind")
	}
	if rm := m.removed["cut"]; !rm.RemoveHome || rm.ContainerHome != filepath.Join(home, ".local", "share", "otter", "ephemeral", "cut") {
		t.Errorf("its home was not removed with it: %+v", rm)
	}

	// A session that outlived its lost host client is still open: the box
	// is left to its policy.
	m, _ = cloneProbeSetup(t, "exited")
	holdUserDaemon(t)
	cmd := NewDipCommand(&config.Values{}, m, ui.NewDevNullProgress())
	cmd.enter = func(ctx context.Context, o EnterOptions) error {
		inspect, err := m.InspectContainer(ctx, o.ContainerName)
		if err != nil {
			t.Fatal(err)
		}
		if err := updateBoxRecord(ctx, m, inspect, func(r *hoststate.Record) bool {
			return r.Admit("OPENOPENOPENOPENOPENOPENOP", time.Now()) == nil
		}); err != nil {
			t.Fatal(err)
		}
		return errors.New("connection lost")
	}
	if _, err := cmd.Execute(context.Background(), DipOptions{Name: "open",
		Create: CreateOptions{ContainerImage: "docker.io/x:1"}}); err == nil || strings.Contains(err.Error(), "removed") {
		t.Errorf("a box with its session open: %v", err)
	}
	if m.boxes["open"] == nil {
		t.Error("a box with its session open was removed")
	}
}

func TestDipInvalidCreateProbe(t *testing.T) {
	m, home := cloneProbeSetup(t, "exited")
	opts := DipOptions{Name: "invalid", Create: CreateOptions{ContainerImage: "docker.io/x:1", Memory: "invalid"}}
	_, err, entered := dipProbeRun(t, m, &config.Values{}, opts, nil)
	if err == nil || len(entered) != 0 {
		t.Fatalf("an invalid create returned %v after %d sessions", err, len(entered))
	}
	path := ephemeral.HomeDir(containermanager.OtterDataDir(home), opts.Name)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an invalid create left its home at %s: %v", path, err)
	}
}

// A rootful dip also needs the system daemon, which removes the box for
// the user daemon.
func TestDipRootfulDaemonsProbe(t *testing.T) {
	m, _ := cloneProbeSetup(t, "exited")
	systemDaemonDir = t.TempDir()
	t.Cleanup(func() { systemDaemonDir = daemon.SystemDir })
	holdUserDaemon(t)
	before := len(m.boxes)
	_, err := NewDipCommand(&config.Values{}, m, ui.NewDevNullProgress()).Execute(context.Background(), DipOptions{
		Create: CreateOptions{ContainerImage: "docker.io/x:1", Rootful: true},
	})
	if err == nil || !strings.Contains(err.Error(), "start it with 'sudo otter daemon run --system'") || len(m.boxes) != before {
		t.Fatalf("a rootful dip without the system daemon: %v, boxes %v", err, m.boxes)
	}
	endpoint, err := daemon.Listen(systemDaemonDir, "probe", true)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	if err := requireDaemons(context.Background(), true); err != nil {
		t.Fatalf("with both daemons: %v", err)
	}
}

func TestDipProbe(t *testing.T) {
	m, home := cloneProbeSetup(t, "exited")
	// Only the user daemon removes the box once its session is over.
	before := len(m.boxes)
	_, err := NewDipCommand(&config.Values{}, m, ui.NewDevNullProgress()).Execute(context.Background(), DipOptions{
		Create: CreateOptions{ContainerImage: "docker.io/x:1"},
	})
	if err == nil || !strings.Contains(err.Error(), "start it with 'otter daemon run'") || len(m.boxes) != before {
		t.Fatalf("dip without the user daemon: %v, boxes %v", err, m.boxes)
	}
	code, err, entered := dipProbeRun(t, m, &config.Values{}, DipOptions{
		Create: CreateOptions{ContainerImage: "docker.io/x:1", GenerateEntry: true}, Command: []string{"make", "test"},
	}, &EnterCommandExitError{Code: 3})
	if err != nil || code != 3 {
		t.Fatalf("dip = %d, %v", code, err)
	}
	if len(entered) != 1 || !entered[0].Wait || !slices.Equal(entered[0].CustomCommand, []string{"make", "test"}) {
		t.Fatalf("entered %+v", entered)
	}
	name := entered[0].ContainerName
	if !regexp.MustCompile(`^[a-z]+-[a-z]+$`).MatchString(name) {
		t.Errorf("generated name %q", name)
	}
	box := m.boxes[name]
	wantHome := filepath.Join(home, ".local", "share", "otter", "ephemeral", name)
	if box == nil || box.home != wantHome {
		t.Fatalf("box %+v, want home %s", box, wantHome)
	}
	if owner, err := os.ReadFile(filepath.Join(wantHome, ".otter-custom-home")); err != nil || !strings.Contains(string(owner), name) {
		t.Errorf("home owner marker = %q, %v", owner, err)
	}
	if state := cloneProbeState(t, m, name); state == nil || state.Policy.String() != "exit" {
		t.Errorf("state = %+v", state)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "share", "applications", "podman-"+name+".desktop")); err == nil {
		t.Error("dip made a desktop entry")
	}

	// The setting's policy, a given name, a given home.
	m, home = cloneProbeSetup(t, "exited")
	own := filepath.Join(home, "scratch")
	code, err, _ = dipProbeRun(t, m, &config.Values{DefaultEphemeralPolicy: "idle:2d"}, DipOptions{
		Name: "quiet-reed", Create: CreateOptions{ContainerImage: "docker.io/x:1", ContainerUserCustomHome: own},
	}, nil)
	if err != nil || code != 0 {
		t.Fatalf("dip = %d, %v", code, err)
	}
	if box := m.boxes["quiet-reed"]; box == nil || box.home != own ||
		cloneProbeState(t, m, "quiet-reed").Policy.String() != "idle:2d" {
		t.Errorf("box %+v", box)
	}

	// Refused before anything is made.
	for name, opts := range map[string]DipOptions{
		"bad policy": {Policy: "idle:5s"},
		"taken name": {Name: "dev"},
		"bad name":   {Name: "../x"},
	} {
		m, _ = cloneProbeSetup(t, "exited")
		opts.Create.ContainerImage = "docker.io/x:1"
		if _, err, entered := dipProbeRun(t, m, &config.Values{}, opts, nil); err == nil || len(entered) != 0 ||
			len(cloneProbeMutated(m.calls)) != 0 {
			t.Errorf("%s: %v, entered %v, calls %q", name, err, entered, m.calls)
		}
	}

	// A box whose first-time setup fails is removed, with its home.
	m, home = cloneProbeSetup(t, "exited")
	_, err, entered = dipProbeRun(t, m, &config.Values{}, DipOptions{
		Name: "broken-box", Create: CreateOptions{ContainerImage: "docker.io/x:1"},
	}, BrokenError("broken-box"))
	if err == nil || !strings.Contains(err.Error(), "broken-box") || m.boxes["broken-box"] != nil {
		t.Errorf("setup failure: %v, box %+v", err, m.boxes["broken-box"])
	}
	// The box is gone: the error doesn't send you to it.
	if err != nil && (strings.Contains(err.Error(), "otter journal") || strings.Contains(err.Error(), "remove and recreate") ||
		!strings.Contains(err.Error(), "removed the box and its home")) {
		t.Errorf("setup failure message: %v", err)
	}
	_ = home

	// --clone makes an ephemeral copy with its own home and no entry.
	m, home = cloneProbeSetup(t, "exited")
	_, err, entered = dipProbeRun(t, m, &config.Values{}, DipOptions{Name: "copy", Clone: "dev"}, nil)
	if err != nil || len(entered) != 1 {
		t.Fatalf("dip --clone: %v", err)
	}
	if box := m.boxes["copy"]; box == nil || box.home != filepath.Join(home, ".local", "share", "otter", "ephemeral", "copy") ||
		cloneProbeState(t, m, "copy").Policy.String() != "exit" || box.private == "" {
		t.Errorf("clone box %+v", box)
	}
	// A running box is refused without --stop.
	m, _ = cloneProbeSetup(t, "running")
	if _, err, entered := dipProbeRun(t, m, &config.Values{}, DipOptions{Name: "copy", Clone: "dev"}, nil); err == nil || len(entered) != 0 {
		t.Errorf("dip --clone of a running box: %v", err)
	}
}
EOF
overlay_probe 'clone command' pkg/commands zz_clone_command_probe_test.go \
    'TestClone(Box|ImageOfClone|RunningSource|Rollback|FailedStop|PausedSource|LeftoverImage|Refusals|RootfulValidation|Plan|RestartFailureKeepsClone|CreateLeftovers|ValidatesFirst|HomeCopyRollback|ExportPaths)Probe|TestCreateEphemeralStateProbe|TestReceiptDirLifecycleProbe|TestDip(LeftoverHome|Interrupted|InvalidCreate|RootfulDaemons)?Probe'

cat > "$tmp/zz_manifest_clone_probe_test.go" <<'EOF'
package manifest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func manifestCloneParse(t *testing.T, body string) ([]Item, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "otter.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Parse(context.Background(), path)
}

func TestManifestCloneProbe(t *testing.T) {
	items, err := manifestCloneParse(t, `[[container]]
name = "copy"
clone = "dev"
hardware.memory = "8g"
duplicate-home = true
`)
	if err != nil {
		t.Fatal(err)
	}
	item := items[0]
	if item.Isolation.Netns != nil || item.Hardware.GPU != nil || item.ForcePull != nil || item.Settings.Lock == nil {
		t.Errorf("a clone item's unset create fields must stay nil: %+v", item)
	}
	if item.DuplicateHome == nil || !*item.DuplicateHome || item.ReuseHome != nil {
		t.Errorf("home choices: duplicate %v, reuse %v", item.DuplicateHome, item.ReuseHome)
	}

	_, err = manifestCloneParse(t, `[[container]]
name = "copy"
clone = "dev"
image = "alpine"
`)
	if err == nil || !strings.Contains(err.Error(), `clone-from = "image"`) {
		t.Errorf("clone + image without clone-from = image: %v", err)
	}
	if _, err := manifestCloneParse(t, `[[container]]
name = "copy"
clone = "dev"
clone-from = "image"
image = "alpine"
`); err != nil {
		t.Errorf("clone-from = image with an image: %v", err)
	}
	if _, err := manifestCloneParse(t, `[[container]]
name = "plain"
image = "alpine"
reuse-home = true
`); err == nil || !strings.Contains(err.Error(), "clone") {
		t.Errorf("a clone option without clone: %v", err)
	}
}

// ephemeral is an item key inherited through include; a bad policy is
// refused when the manifest is read.
func TestManifestEphemeralProbe(t *testing.T) {
	items, err := manifestCloneParse(t, `[[container]]
name = "base"
image = "fedora"
ephemeral = "idle:2d"

[[container]]
name = "child"
include = "base"

[[container]]
name = "own"
include = "base"
ephemeral = "exit"
`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, item := range items {
		got[item.Name] = item.Ephemeral
	}
	if got["base"] != "idle:2d" || got["child"] != "idle:2d" || got["own"] != "exit" {
		t.Errorf("ephemeral = %v", got)
	}
	_, err = manifestCloneParse(t, `[[container]]
name = "bad"
image = "fedora"
ephemeral = "idle:5s"
`)
	if err == nil || !strings.Contains(err.Error(), "container 'bad'") || !strings.Contains(err.Error(), "ephemeral") {
		t.Errorf("a bad policy: %v", err)
	}
}
EOF
overlay_probe 'manifest clone probe' pkg/manifest zz_manifest_clone_probe_test.go 'TestManifest(Clone|Ephemeral)Probe'

cat > "$tmp/zz_assemble_clone_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/manifest"
)

// A manifest's ephemeral items need the user daemon, and the rootful ones
// the system daemon too; a rootful item that isn't ephemeral needs neither.
func TestAssembleDaemonsProbe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	systemDaemonDir = t.TempDir()
	t.Cleanup(func() { systemDaemonDir = daemon.SystemDir })
	dir, err := machineDir(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := daemon.Listen(dir, "probe", false)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	on := true
	items := []manifest.Item{
		{Name: "root", Settings: manifest.Settings{Rootful: &on}},
		{Name: "rootless", Ephemeral: "exit"},
		{Name: "rootful", Ephemeral: "exit", Settings: manifest.Settings{Rootful: &on}},
	}
	byName := map[string]manifest.Item{}
	for _, item := range items {
		byName[item.Name] = item
	}
	const needsSystem = "sudo otter daemon run --system"
	for _, tc := range []struct {
		names          []string
		defaultRootful bool
		system         bool
	}{
		{[]string{"root", "rootless"}, false, false},
		{[]string{"rootful"}, false, true},
		{[]string{"root", "rootless"}, true, true},
	} {
		ac := &AssembleCommand{cfg: &config.Values{DefaultRootful: tc.defaultRootful}}
		err := ac.requireDaemons(t.Context(), items, tc.names, byName)
		if tc.system != (err != nil && strings.Contains(err.Error(), needsSystem)) || !tc.system && err != nil {
			t.Errorf("%v with default rootful %v: %v", tc.names, tc.defaultRootful, err)
		}
	}
}

func TestAssembleCloneOverridesProbe(t *testing.T) {
	item := manifest.Item{Name: "copy", Clone: "dev", Hardware: manifest.Hardware{Memory: "8g"}}
	over := cloneOverridesFromItem(item)
	if !reflect.DeepEqual(over.Set, map[string]bool{"memory": true}) || over.Options.Memory != "8g" {
		t.Errorf("a clone item with only hardware.memory: set %v, memory %q", over.Set, over.Options.Memory)
	}

	all, on := true, true
	item = manifest.Item{
		Name: "copy", Clone: "dev",
		Isolation: manifest.Isolation{All: &all},
		Settings:  manifest.Settings{Entry: &on, Hostname: "h"},
		Hooks:     manifest.Hooks{PostInit: []string{"a", "b"}},
	}
	over = cloneOverridesFromItem(item)
	for _, flag := range []string{
		"unshare-devsys", "unshare-groups", "unshare-ipc", "unshare-netns",
		"unshare-process", "unshare-host-fs", "unshare-tmpfs", flagNoEntry, "hostname", "post-init-hooks",
	} {
		if !over.Set[flag] {
			t.Errorf("%s not set: %v", flag, over.Set)
		}
	}
	if !over.Options.GenerateEntry || over.Options.ContainerInitHook != "a && b" || !over.Options.UnshareIpc {
		t.Errorf("options = %+v", over.Options)
	}
}

// An ephemeral item gets a state, no entry, and its own home under
// ephemeral/ unless it names a home or, as a clone, reuses or shares one.
func TestAssembleEphemeralProbe(t *testing.T) {
	home := t.TempDir()
	data := containermanager.OtterDataDir(home)
	on := true
	for _, tc := range []struct {
		item manifest.Item
		home string
	}{
		{manifest.Item{Name: "scratch", Ephemeral: "exit"}, filepath.Join(data, "ephemeral", "scratch")},
		{manifest.Item{Name: "mine", Ephemeral: "exit", Home: "/srv/mine"}, "/srv/mine"},
		{manifest.Item{Name: "copy", Clone: "dev", Ephemeral: "exit"}, filepath.Join(data, "ephemeral", "copy")},
		{manifest.Item{Name: "shared", Clone: "dev", Ephemeral: "exit", SharedHome: &on}, ""},
		{manifest.Item{Name: "reused", Clone: "dev", Ephemeral: "exit", ReuseHome: &on}, ""},
	} {
		state, got, err := assembleEphemeral(tc.item, home, "")
		if err != nil {
			t.Fatalf("%s: %v", tc.item.Name, err)
		}
		if state == nil || state.Policy.String() != "exit" || state.Created.IsZero() {
			t.Errorf("%s: state %+v", tc.item.Name, state)
		}
		if got != tc.home {
			t.Errorf("%s: home = %q, want %q", tc.item.Name, got, tc.home)
		}
	}
	// A home an earlier box left in ephemeral/ is never taken over.
	if err := os.MkdirAll(filepath.Join(data, "ephemeral", "left"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := assembleEphemeral(manifest.Item{Name: "left", Ephemeral: "exit"}, home, ""); err == nil ||
		!strings.Contains(err.Error(), filepath.Join(data, "ephemeral", "left")) {
		t.Errorf("a leftover home: %v", err)
	}
	// --replace can reuse the home only when the old box pointed at it.
	left := filepath.Join(data, "ephemeral", "left")
	if err := containermanager.EnsureCustomHome(left, "left", home); err != nil {
		t.Fatal(err)
	}
	if _, _, err := assembleEphemeral(manifest.Item{Name: "left", Ephemeral: "exit"}, home, "/some/other/home"); err == nil {
		t.Error("a home marked with the same name was reused even though the old box pointed elsewhere")
	}
	if _, got, err := assembleEphemeral(manifest.Item{Name: "left", Ephemeral: "exit"}, home, left); err != nil ||
		got != left {
		t.Errorf("replacing onto its own home: %q, %v", got, err)
	}
	if state, got, err := assembleEphemeral(manifest.Item{Name: "plain", Home: "/srv/plain"}, home, ""); state != nil || got != "/srv/plain" || err != nil {
		t.Errorf("a normal item: %+v, %q, %v", state, got, err)
	}

	over := cloneOverridesFromItem(manifest.Item{Name: "copy", Clone: "dev", Ephemeral: "exit", Settings: manifest.Settings{Entry: &on}})
	if !over.Set[flagNoEntry] || over.Options.GenerateEntry {
		t.Errorf("an ephemeral clone item gets an entry: %v, %+v", over.Set, over.Options.GenerateEntry)
	}
}
EOF
overlay_probe 'assemble clone overrides probe' pkg/commands zz_assemble_clone_probe_test.go 'TestAssemble(CloneOverrides|Ephemeral|Daemons)Probe'

cat > "$tmp/zz_export_path_probe_test.go" <<'EOF'
package commands

import (
	"testing"

	"github.com/reynard-linux/otter/pkg/backupfmt"
)

// otter-export is not on a box's PATH (`otter export` reaches it), so otter
// runs it by its path inside the box.
func TestExportCommandPathProbe(t *testing.T) {
	for _, kind := range []string{exportKindApp, exportKindBinary} {
		command, err := exportCommand(backupfmt.ExportRecord{Kind: kind, Source: "/bin/busybox", Requested: "app"}, "/h/.local/bin/x")
		if err != nil {
			t.Fatal(err)
		}
		if command[0] != "/usr/lib/otter/scripts/otter-export" {
			t.Errorf("%s export runs %q, not otter-export's path in the box", kind, command[0])
		}
	}
}
EOF
overlay_probe 'export command path probe' pkg/commands zz_export_path_probe_test.go TestExportCommandPathProbe

cat > "$tmp/zz_update_args_probe_test.go" <<'EOF'
package providers

import (
	"slices"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

// modify changes limits through the engine's update; the flags match the
// ones create passes, and memory with swap gives the memory-plus-swap total.
func TestUpdateArgsProbe(t *testing.T) {
	cases := []struct {
		opts containermanager.UpdateOptions
		want []string
	}{
		{containermanager.UpdateOptions{Memory: "2g", Swap: "1g"},
			[]string{"update", "--memory", "2g", "--memory-swap", "3221225472", "box"}},
		{containermanager.UpdateOptions{Memory: "512m", Swap: "0"},
			[]string{"update", "--memory", "512m", "--memory-swap", "536870912", "box"}},
		{containermanager.UpdateOptions{Memory: "1g"}, []string{"update", "--memory", "1g", "box"}},
		{containermanager.UpdateOptions{CPUThreads: 4}, []string{"update", "--cpus", "4", "box"}},
		{containermanager.UpdateOptions{Cpuset: "0-1"}, []string{"update", "--cpuset-cpus", "0-1", "box"}},
		{containermanager.UpdateOptions{PidsLimit: 64}, []string{"update", "--pids-limit", "64", "box"}},
	}
	for _, c := range cases {
		got, err := updateArgs("box", c.opts)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("updateArgs(%+v) = %q, %v; want %q", c.opts, got, err, c.want)
		}
	}
	for _, bad := range []containermanager.UpdateOptions{{}, {Swap: "1g"}} {
		if got, err := updateArgs("box", bad); err == nil {
			t.Errorf("updateArgs(%+v) = %q, want an error", bad, got)
		}
	}
}

// nerdctl records --cpus as a CFS quota and period, never NanoCpus; podman
// and docker record NanoCpus.
func TestCPUThreadsProbe(t *testing.T) {
	cases := []struct {
		nano, quota, period int64
		want                int
	}{
		{2e9, 0, 0, 2},
		{0, 100000, 100000, 1},
		{0, 300000, 100000, 3},
		{0, 0, 0, 0},
		{0, -1, 100000, 0},
		{0, 100000, 0, 0},
	}
	for _, c := range cases {
		if got := cpuThreads(c.nano, c.quota, c.period); got != c.want {
			t.Errorf("cpuThreads(%d, %d, %d) = %d, want %d", c.nano, c.quota, c.period, got, c.want)
		}
	}
}
EOF
overlay_probe 'engine update arguments' pkg/containermanager/providers zz_update_args_probe_test.go 'TestUpdateArgsProbe|TestCPUThreadsProbe'

cat > "$tmp/zz_modify_command_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/oplock"
)

// holdUserDaemon holds the user daemon's folder until the test ends, as
// a running daemon does.
func holdUserDaemon(t *testing.T) {
	t.Helper()
	dir, err := machineDir(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := daemon.Listen(dir, "probe", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
}

type modifyProbeManager struct {
	containermanager.ContainerManager
	inspect  containermanager.InspectResult
	markers  map[string][]byte
	mapping  bool
	calls    []string
	updates  []containermanager.UpdateOptions
	missing  bool
	// engine is the engine's name, docker unless set; updateErr fails
	// the limits update.
	engine    string
	updateErr error
}

func (m *modifyProbeManager) Name() string                             { return cmp.Or(m.engine, "docker") }
func (m *modifyProbeManager) IsSetupDone(context.Context, string) bool { return true }
func (m *modifyProbeManager) Exists(context.Context, string) bool      { return !m.missing }
func (m *modifyProbeManager) NeedsHomeMapping(context.Context) (bool, error) {
	return m.mapping, nil
}
func (m *modifyProbeManager) FileExistsInContainer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *modifyProbeManager) InspectContainer(context.Context, string) (*containermanager.InspectResult, error) {
	if m.missing {
		return nil, containermanager.ErrContainerNotFound
	}
	result := m.inspect
	if target, err := containermanager.ResolveHomeAnchor(result.HomeAnchor); err == nil {
		result.HomeTarget = target
	}
	return &result, nil
}
func (m *modifyProbeManager) ReadMarkers(context.Context, string) (map[string][]byte, error) {
	return m.markers, nil
}
func (m *modifyProbeManager) WriteMarkers(_ context.Context, _ string, files map[string][]byte) error {
	for name, data := range files {
		m.calls = append(m.calls, "marker "+name+"="+strings.TrimSpace(string(data)))
		m.markers[name] = data
	}
	return nil
}
func (m *modifyProbeManager) Update(_ context.Context, name string, opts containermanager.UpdateOptions) error {
	m.calls = append(m.calls, "update "+name)
	m.updates = append(m.updates, opts)
	return m.updateErr
}
func (m *modifyProbeManager) Stop(_ context.Context, names []string, _ bool) error {
	m.calls = append(m.calls, "stop "+strings.Join(names, " "))
	m.inspect.ContainerStatus = containermanager.StateStopped
	return nil
}
func (m *modifyProbeManager) Start(_ context.Context, name string) error {
	m.calls = append(m.calls, "start "+name)
	m.inspect.ContainerStatus = containermanager.StateRunning
	return nil
}

// modifyProbeSetup is a stopped box "dev" with 2g memory, 1g swap and a
// custom home under the user's home, whose anchor points at it.
func modifyProbeSetup(t *testing.T) (*ModifyCommand, *modifyProbeManager, string) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	oldHome := filepath.Join(home, "boxes", "dev")
	for _, dir := range []string{oldHome, filepath.Join(base, "run")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USER", "tester")
	restoreControllers := cgroupControllers
	t.Cleanup(func() { cgroupControllers = restoreControllers })
	cgroupControllers = func() (map[string]bool, bool) {
		return map[string]bool{"cpu": true, "cpuset": true, "memory": true, "pids": true}, true
	}
	anchor := containermanager.HomeAnchorPath(home, containermanager.ContainerKey("docker", false, "dev"))
	if err := containermanager.EnsureHomeAnchor(anchor, oldHome); err != nil {
		t.Fatal(err)
	}
	cm := &modifyProbeManager{
		inspect: containermanager.InspectResult{
			ContainerID: "dev-id", ContainerStatus: containermanager.StateStopped,
			Memory: "2048mb", Swap: "1024mb", HomeAnchor: anchor,
		},
		markers: map[string][]byte{},
	}
	return NewModifyCommand(&config.Values{}, cm), cm, home
}

func modifyProbeChanges(result *ModifyResult) []string {
	var out []string
	for _, c := range result.Changes {
		out = append(out, c.Option+" "+c.From+" -> "+c.To+" "+c.Applies)
	}
	return out
}

func TestModifyLimitsProbe(t *testing.T) {
	cmd, cm, _ := modifyProbeSetup(t)
	result, err := cmd.Execute(context.Background(), ModifyOptions{Name: "dev", Memory: "4g"})
	if err != nil {
		t.Fatal(err)
	}
	if got := modifyProbeChanges(result); !slices.Equal(got, []string{"memory 2g -> 4g now"}) {
		t.Errorf("memory changes = %q", got)
	}
	// The engine takes memory plus swap: the box's swap is kept.
	if len(cm.updates) != 1 || cm.updates[0] != (containermanager.UpdateOptions{Memory: "4g", Swap: "1024m"}) {
		t.Errorf("memory update = %+v", cm.updates)
	}

	cmd, cm, _ = modifyProbeSetup(t)
	result, err = cmd.Execute(context.Background(), ModifyOptions{Name: "dev", Swap: "512m", PidsLimit: 64, CPUThreads: 1})
	if err != nil {
		t.Fatal(err)
	}
	if got := modifyProbeChanges(result); !slices.Equal(got,
		[]string{"swap 1g -> 512m now", "cpu-threads none -> 1 now", "pids-limit none -> 64 now"}) {
		t.Errorf("swap changes = %q", got)
	}
	want := containermanager.UpdateOptions{Memory: "2048m", Swap: "512m", CPUThreads: 1, PidsLimit: 64}
	if len(cm.updates) != 1 || cm.updates[0] != want {
		t.Errorf("swap update = %+v, want %+v", cm.updates, want)
	}
}

func TestModifyRefusalsProbe(t *testing.T) {
	cases := []struct {
		name  string
		opts  ModifyOptions
		setup func(*modifyProbeManager)
		want  string
	}{
		{"nothing asked", ModifyOptions{}, nil, "nothing to change"},
		{"same memory", ModifyOptions{Memory: "2g"}, nil, "nothing to change"},
		{"bad memory", ModifyOptions{Memory: "2x"}, nil, "memory"},
		{"bad cpuset", ModifyOptions{Cpuset: "a"}, nil, "--cpuset"},
		{"negative pids", ModifyOptions{PidsLimit: -1}, nil, "--pids-limit"},
		{"swap without memory", ModifyOptions{Swap: "1g"},
			func(m *modifyProbeManager) { m.inspect.Memory, m.inspect.Swap = "", "" }, "--swap needs a memory limit"},
		{"two homes", ModifyOptions{Home: "/x", SharedHome: true}, nil, "--home or --shared-home"},
		{"relative home", ModifyOptions{Home: "x"}, nil, "absolute"},
		{"mapping not needed", ModifyOptions{HomeMapping: "fuse"}, nil, "maps the box user to you itself"},
		{"bad mapping", ModifyOptions{HomeMapping: "nope"},
			func(m *modifyProbeManager) { m.mapping = true }, "--home-mapping"},
		{"restart with limits only", ModifyOptions{Memory: "4g", Restart: true}, nil, "--restart"},
		{"broken", ModifyOptions{Memory: "4g"},
			func(m *modifyProbeManager) { m.inspect.ContainerExitCode = containermanager.BrokenExitCode }, "broken"},
		{"missing", ModifyOptions{Memory: "4g"}, func(m *modifyProbeManager) { m.missing = true }, "no box named 'dev'"},
		{"busy", ModifyOptions{Memory: "4g"}, func(m *modifyProbeManager) {
			_, release, err := oplock.Hold(context.Background(), containermanager.BoxKey{Manager: m.Name(), ID: "dev-id"}, containermanager.StateRemoving)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}, "'dev' is removing"},
	}
	for _, c := range cases {
		cmd, cm, _ := modifyProbeSetup(t)
		if c.setup != nil {
			c.setup(cm)
		}
		c.opts.Name = "dev"
		before, _ := os.Readlink(cm.inspect.HomeAnchor)
		_, err := cmd.Execute(context.Background(), c.opts)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
		after, _ := os.Readlink(cm.inspect.HomeAnchor)
		if len(cm.calls) != 0 || before != after {
			t.Errorf("%s: a refused modify made changes: %q, anchor %s -> %s", c.name, cm.calls, before, after)
		}
	}
}

func TestModifyInvalidHomeProbe(t *testing.T) {
	cmd, cm, home := modifyProbeSetup(t)
	file := filepath.Join(home, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, filepath.Join(file, "child")} {
		for _, preview := range []bool{true, false} {
			opts := ModifyOptions{Name: "dev", Memory: "4g", Home: path, NoApply: preview}
			if _, err := cmd.Execute(t.Context(), opts); err == nil {
				t.Errorf("modify accepted %q (preview=%t)", path, preview)
			}
		}
	}
	if len(cm.calls) != 0 {
		t.Errorf("invalid home changed the box: %q", cm.calls)
	}
}

func TestModifyHomeProbe(t *testing.T) {
	cmd, cm, home := modifyProbeSetup(t)
	oldHome := filepath.Join(home, "boxes", "dev")
	newHome := filepath.Join(home, "boxes", "dev-b")
	result, err := cmd.Execute(context.Background(), ModifyOptions{Name: "dev", Home: newHome + "/"})
	if err != nil {
		t.Fatal(err)
	}
	if got := modifyProbeChanges(result); !slices.Equal(got, []string{"home " + oldHome + " -> " + newHome + " next_start"}) {
		t.Errorf("home changes = %q", got)
	}
	if target, _ := os.Readlink(cm.inspect.HomeAnchor); target != newHome {
		t.Errorf("anchor points at %q, want %q", target, newHome)
	}
	if owner, _ := os.ReadFile(filepath.Join(newHome, ".otter-custom-home")); string(owner) != "dev\n" {
		t.Errorf("new home ownership marker = %q", owner)
	}
	if len(cm.calls) != 0 {
		t.Errorf("a home change called the engine: %q", cm.calls)
	}
	if _, err := os.Stat(oldHome); err != nil {
		t.Errorf("the old home was touched: %v", err)
	}

	if _, err := cmd.Execute(context.Background(), ModifyOptions{Name: "dev", Home: newHome}); err == nil ||
		!strings.Contains(err.Error(), "nothing to change") {
		t.Errorf("the same home again: err = %v", err)
	}

	result, err = cmd.Execute(context.Background(), ModifyOptions{Name: "dev", SharedHome: true})
	if err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(cm.inspect.HomeAnchor); target != home {
		t.Errorf("shared home: anchor points at %q, want %q", target, home)
	}
	if got := modifyProbeChanges(result); !slices.Equal(got, []string{"home " + newHome + " -> " + home + " next_start"}) {
		t.Errorf("shared home changes = %q", got)
	}
}

func TestModifyRestartAndMappingProbe(t *testing.T) {
	cmd, cm, home := modifyProbeSetup(t)
	cm.mapping = true
	cm.markers[containermanager.MarkerHomeMapping] = []byte("auto\n")
	cm.inspect.ContainerStatus = containermanager.StateRunning
	newHome := filepath.Join(home, "elsewhere")
	result, err := cmd.Execute(context.Background(),
		ModifyOptions{Name: "dev", Home: newHome, HomeMapping: "fuse", Restart: true})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Restarted {
		t.Error("a running box was not restarted")
	}
	want := []string{"home " + filepath.Join(home, "boxes", "dev") + " -> " + newHome + " now", "home-mapping auto -> fuse now"}
	if got := modifyProbeChanges(result); !slices.Equal(got, want) {
		t.Errorf("restart changes = %q, want %q", got, want)
	}
	if !slices.Equal(cm.calls, []string{"marker home-mapping=fuse", "stop dev", "start dev"}) {
		t.Errorf("restart calls = %q", cm.calls)
	}
	// The start is otter's own: the hold folder every box mounts is made
	// again if it went missing.
	if _, err := os.Stat(containermanager.HoldDir(home)); err != nil {
		t.Errorf("the restart did not make the hold folder: %v", err)
	}

	// Without --restart a running box keeps its home until it starts again.
	cmd, cm, home = modifyProbeSetup(t)
	cm.inspect.ContainerStatus = containermanager.StateRunning
	result, err = cmd.Execute(context.Background(), ModifyOptions{Name: "dev", SharedHome: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Restarted || len(cm.calls) != 0 || result.Changes[0].Applies != "next_start" {
		t.Errorf("an unasked restart: %+v %q", result, cm.calls)
	}
}

func TestModifyNoApplyProbe(t *testing.T) {
	cmd, cm, home := modifyProbeSetup(t)
	var out bytes.Buffer
	err := cmd.Run(context.Background(), &out,
		ModifyOptions{Name: "dev", Memory: "4g", Home: filepath.Join(home, "b"), NoApply: true, JSON: true})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"name":"dev","dry_run":true,"changes":[{"option":"memory","from":"2g","to":"4g","applies":"now"},` +
		`{"option":"home","from":"` + filepath.Join(home, "boxes", "dev") + `","to":"` + filepath.Join(home, "b") +
		`","applies":"next_start"}],"restarted":false}` + "\n"
	if out.String() != want {
		t.Errorf("--no-apply --json =\n%s\nwant\n%s", out.String(), want)
	}
	if len(cm.calls) != 0 {
		t.Errorf("--no-apply called the engine: %q", cm.calls)
	}
	if _, err := os.Stat(filepath.Join(home, "b")); err == nil {
		t.Error("--no-apply made the new home")
	}

	out.Reset()
	if err := cmd.Run(context.Background(), &out, ModifyOptions{Name: "dev", Memory: "4g"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "memory: 2g → 4g (now)\n" {
		t.Errorf("human output = %q", out.String())
	}
}

// A rootless limit whose cgroup controller isn't delegated is refused
// before the engine is asked: podman keeps a failed update's value, and the
// box then never starts.
// A paused box is called paused, not running, when its home change waits.
func TestModifyPausedHintProbe(t *testing.T) {
	cmd, cm, home := modifyProbeSetup(t)
	cm.inspect.ContainerStatus = containermanager.StatePaused
	var out bytes.Buffer
	if err := cmd.Run(t.Context(), &out, ModifyOptions{Name: "dev", Home: filepath.Join(home, "elsewhere")}); err != nil ||
		!strings.Contains(out.String(), "'dev' is paused:") {
		t.Errorf("out = %q, %v", out.String(), err)
	}
}

// podman can keep a limit whose update it refused: a failed update there
// says so, and how to check.
func TestModifyFailedUpdateProbe(t *testing.T) {
	for engine, warns := range map[string]bool{"podman": true, "docker": false} {
		cmd, cm, _ := modifyProbeSetup(t)
		cm.engine, cm.updateErr = engine, errors.New("cgroup refused")
		_, err := cmd.Execute(t.Context(), ModifyOptions{Name: "dev", Memory: "4g"})
		if err == nil || strings.Contains(err.Error(), "otter inspect dev") != warns {
			t.Errorf("%s: %v", engine, err)
		}
	}
}

func TestModifyRootlessLimitsProbe(t *testing.T) {
	restore := cgroupControllers
	t.Cleanup(func() { cgroupControllers = restore })
	cgroupControllers = func() (map[string]bool, bool) {
		return map[string]bool{"cpu": true, "memory": true, "pids": true}, true
	}
	err := checkDelegatedLimits(limitControllers{Cpuset: "0"}, false)
	if err == nil || !strings.Contains(err.Error(), "--cpuset needs the cpuset cgroup controller") {
		t.Errorf("rootless --cpuset: %v", err)
	}
	if err := checkDelegatedLimits(limitControllers{Cpuset: "0"}, true); err != nil {
		t.Errorf("rootful --cpuset: %v", err)
	}
	if err := checkDelegatedLimits(limitControllers{Memory: "1g", CPUThreads: 1, PidsLimit: 9}, false); err != nil {
		t.Errorf("delegated limits: %v", err)
	}
	cgroupControllers = func() (map[string]bool, bool) { return nil, false }
	if err := checkDelegatedLimits(limitControllers{Cpuset: "0"}, false); err != nil {
		t.Errorf("unknown delegation must not refuse: %v", err)
	}

	// Only create (and dip) can make a rootful box instead: modify and
	// clone don't suggest --root, which names another box there.
	cmd, cm, _ := modifyProbeSetup(t)
	cgroupControllers = func() (map[string]bool, bool) { return map[string]bool{"memory": true}, true }
	if _, err := cmd.Execute(t.Context(), ModifyOptions{Name: "dev", Cpuset: "0"}); err == nil ||
		!strings.Contains(err.Error(), "cpuset") || strings.Contains(err.Error(), "--root") || len(cm.calls) != 0 {
		t.Errorf("modify --cpuset: %v, calls %q", err, cm.calls)
	}
	create := NewCreateCommand(cmd.cfg, cm, nil)
	if err := create.validate(CreateOptions{CPUThreads: 1}); err == nil ||
		!strings.Contains(err.Error(), "--cpu-threads needs the cpu cgroup controller") || strings.Contains(err.Error(), "--root") {
		t.Errorf("validate --cpu-threads (clone's check): %v", err)
	}
	if _, err := create.Execute(t.Context(), CreateOptions{ContainerName: "x", ContainerImage: "docker.io/x:1", CPUThreads: 1}); err == nil ||
		!strings.Contains(err.Error(), "or use --root") || len(cm.calls) != 0 {
		t.Errorf("create --cpu-threads: %v", err)
	}
}

// A cpuset naming CPUs the host doesn't have online is refused before the
// engine is asked: podman stores it anyway, and the box never starts.
func TestModifyCpusetOnlineProbe(t *testing.T) {
	cmd, cm, _ := modifyProbeSetup(t)
	restore := onlineCPUs
	t.Cleanup(func() { onlineCPUs = restore })
	onlineCPUs = func() (string, bool) { return "0-3,6-7\n", true }
	for _, bad := range []string{"0-15", "8", "4", "3-5", "0,2,5"} {
		cm.calls = nil
		_, err := cmd.Execute(t.Context(), ModifyOptions{Name: "dev", Cpuset: bad})
		if err == nil || !strings.Contains(err.Error(), "not online") || len(cm.calls) != 0 {
			t.Errorf("--cpuset %s: %v, calls %q", bad, err, cm.calls)
		}
		if err := checkCpusetOnline(bad); err == nil {
			t.Errorf("checkCpusetOnline(%s) passed", bad)
		}
	}
	for _, good := range []string{"0", "0-3", "0,2,6-7", "7"} {
		if err := checkCpusetOnline(good); err != nil {
			t.Errorf("checkCpusetOnline(%s): %v", good, err)
		}
	}
	if err := NewCreateCommand(cmd.cfg, cm, nil).validate(CreateOptions{Cpuset: "9"}); err == nil || !strings.Contains(err.Error(), "not online") {
		t.Errorf("create --cpuset 9: %v", err)
	}
	onlineCPUs = func() (string, bool) { return "", false }
	if err := checkCpusetOnline("0-99"); err != nil {
		t.Errorf("unknown online CPUs must not refuse: %v", err)
	}
}

// --ephemeral makes a box ephemeral or changes its policy, keeping its
// counters; --no-ephemeral makes it normal. Both apply now.
// Made normal, a box whose home is under ephemeral/ is told it stays
// there, where cleanup deletes homes once their box is gone.
func TestModifyNoEphemeralHomeProbe(t *testing.T) {
	cmd, cm, home := modifyProbeSetup(t)
	holdUserDaemon(t)
	ctx := t.Context()
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "exit"}); err != nil {
		t.Fatal(err)
	}
	cm.inspect.ContainerCustomHomeSource = filepath.Join(home, ".local", "share", "otter", "ephemeral", "dev")
	res, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", NoEphemeral: true})
	if err != nil || len(res.Notes) != 1 || !strings.Contains(res.Notes[0], cm.inspect.ContainerCustomHomeSource) ||
		!strings.Contains(res.Notes[0], "--home") {
		t.Fatalf("notes = %+v, %v", res, err)
	}
	var out bytes.Buffer
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "exit"}); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(ctx, &out, ModifyOptions{Name: "dev", NoEphemeral: true}); err != nil || !strings.Contains(out.String(), "otter cleanup") {
		t.Errorf("Run printed %q, %v", out.String(), err)
	}

	// A home elsewhere needs no note.
	cm.inspect.ContainerCustomHomeSource = filepath.Join(home, "boxes", "dev")
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "exit"}); err != nil {
		t.Fatal(err)
	}
	if res, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", NoEphemeral: true}); err != nil || len(res.Notes) != 0 {
		t.Errorf("a home elsewhere: %+v, %v", res, err)
	}
}

func TestModifyEphemeralProbe(t *testing.T) {
	cmd, cm, _ := modifyProbeSetup(t)
	cm.inspect.ContainerStatus = containermanager.StateRunning
	ctx := t.Context()
	dir, err := machineDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	key := containermanager.BoxKey{Manager: "docker", ID: "dev-id"}
	state := func() *ephemeral.State {
		t.Helper()
		record, _, err := hoststate.Load(dir, key)
		if err != nil {
			t.Fatal(err)
		}
		return record.Ephemeral
	}
	// Only the user daemon would remove it; --no-ephemeral and a preview
	// need none.
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "idle:2d"}); err == nil ||
		!strings.Contains(err.Error(), "start it with 'otter daemon run'") || state() != nil {
		t.Fatalf("--ephemeral without the user daemon: %v", err)
	}
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "idle:2d", NoApply: true}); err != nil {
		t.Fatalf("a preview without the user daemon: %v", err)
	}
	holdUserDaemon(t)
	systemDaemonDir = t.TempDir()
	t.Cleanup(func() { systemDaemonDir = daemon.SystemDir })
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "idle:2d", Rootful: true}); err == nil ||
		!strings.Contains(err.Error(), "sudo otter daemon run --system") {
		t.Fatalf("a rootful --ephemeral without the system daemon: %v", err)
	}
	res, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "idle:2d"})
	if err != nil || len(res.Changes) != 1 ||
		res.Changes[0] != (ModifyChange{Option: "ephemeral", From: "none", To: "idle:2d", Applies: "now"}) {
		t.Fatalf("--ephemeral on a normal box: %+v, %v", res, err)
	}
	m := state()
	if m == nil || m.Policy.String() != "idle:2d" || m.Created.IsZero() || m.Runs != 0 {
		t.Fatalf("state = %+v", m)
	}
	if len(cm.calls) != 0 {
		t.Errorf("--ephemeral touched the box: %q", cm.calls)
	}

	// A session open in the box keeps it while its policy is edited.
	open := map[string]hoststate.Session{"OPENOPENOPENOPENOPENOPENOP": {Reserved: m.Created}}
	if err := hoststate.Save(dir, key, hoststate.Record{Sessions: open, Ephemeral: &ephemeral.State{
		Policy: m.Policy, Created: m.Created, BootID: m.BootID, Runs: 3,
	}}); err != nil {
		t.Fatal(err)
	}
	res, err = cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "exit"})
	if err != nil || res.Changes[0].From != "idle:2d" || res.Changes[0].To != "exit" {
		t.Fatalf("a policy change: %+v, %v", res, err)
	}
	if again := state(); again == nil || again.Runs != 3 || !again.Created.Equal(m.Created) || again.Policy.String() != "exit" {
		t.Errorf("a policy change lost the counters: %+v", again)
	}
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", Ephemeral: "exit"}); err == nil ||
		!strings.Contains(err.Error(), "nothing to change") {
		t.Errorf("the same policy: %v", err)
	}

	cm.calls = nil
	if res, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", NoEphemeral: true, NoApply: true}); err != nil ||
		res.Changes[0].To != "none" || len(cm.calls) != 0 {
		t.Errorf("--no-ephemeral --no-apply: %+v, %v, %q", res, err, cm.calls)
	}
	if res, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", NoEphemeral: true}); err != nil || res.Changes[0].From != "exit" {
		t.Errorf("--no-ephemeral: %+v, %v", res, err)
	}
	// The record keeps the open session, so it still protects the box if
	// the box is made ephemeral again.
	if record, _, err := hoststate.Load(dir, key); err != nil || record.Ephemeral != nil || len(record.Sessions) != 1 {
		t.Errorf("--no-ephemeral left %+v (%v)", record, err)
	}
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", NoEphemeral: true}); err == nil ||
		!strings.Contains(err.Error(), "nothing to change") {
		t.Errorf("--no-ephemeral on a normal box: %v", err)
	}

	// A record made for another box with this ID is never changed.
	if err := hoststate.Save(dir, key, hoststate.Record{CreationToken: "old", Ephemeral: m}); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Execute(ctx, ModifyOptions{Name: "dev", NoEphemeral: true}); !errors.Is(err, errRecordOfAnotherBox) {
		t.Errorf("--no-ephemeral on another box's record: %v", err)
	}
	if state() == nil {
		t.Error("another box's record was changed")
	}

	cm.calls = nil
	for _, bad := range []ModifyOptions{
		{Name: "dev", Ephemeral: "idle:5s"},
		{Name: "dev", Ephemeral: "exit", NoEphemeral: true},
	} {
		if _, err := cmd.Execute(ctx, bad); err == nil {
			t.Errorf("%+v was not refused", bad)
		}
	}
	if len(cm.calls) != 0 {
		t.Errorf("refusals changed things: %q", cm.calls)
	}
}
EOF
overlay_probe 'modify command' pkg/commands zz_modify_command_probe_test.go 'TestModify'

cat > "$tmp/zz_custom_home_owner_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"testing"
)

// A home another box owns keeps its owner when a second box uses it (a
// clone's --reuse-home), so the owner can still remove it with --rm-home.
func TestEnsureCustomHomeKeepsOwnerProbe(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "boxes", "dev")
	if err := EnsureCustomHome(dir, "dev", home); err != nil {
		t.Fatal(err)
	}
	if err := EnsureCustomHome(dir, "w", home); err != nil {
		t.Fatal(err)
	}
	if owner, _ := os.ReadFile(filepath.Join(dir, customHomeMarkerName)); string(owner) != "dev\n" {
		t.Errorf("owner marker = %q, want dev", owner)
	}
	if !CustomHomeRemovalAllowed(dir, "dev", home) || CustomHomeRemovalAllowed(dir, "w", home) {
		t.Error("only the owner may remove the home")
	}
}
EOF
overlay_probe 'custom home owner' pkg/containermanager zz_custom_home_owner_probe_test.go TestEnsureCustomHomeKeepsOwnerProbe

cat > "$tmp/zz_delegated_controllers_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"path/filepath"
	"testing"
)

// Rootless limits need their cgroup controller delegated to your user's
// systemd service; otter reads which are.
func TestDelegatedControllersProbe(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "user.slice", "user-1000.slice", "user@1000.service")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, ok := delegatedControllers(root, 1000)
	if !ok || !got["cpu"] || !got["memory"] || !got["pids"] || got["cpuset"] {
		t.Errorf("delegatedControllers = %v, %v", got, ok)
	}
	if _, ok := delegatedControllers(root, 1001); ok {
		t.Error("an unreadable delegation must be unknown, not empty")
	}
}
EOF
overlay_probe 'delegated cgroup controllers' pkg/containermanager zz_delegated_controllers_probe_test.go TestDelegatedControllersProbe

cat > "$tmp/zz_ephemeral_probe_test.go" <<'EOF'
package ephemeral

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
)

func TestEphemeralPolicyProbe(t *testing.T) {
	good := map[string]Policy{
		"exit":       {Kind: KindExit},
		"stop":       {Kind: KindStop},
		"boot":       {Kind: KindBoot},
		"runs:1":     {Kind: KindRuns, Runs: 1},
		"runs:5":     {Kind: KindRuns, Runs: 5},
		"idle:1m":    {Kind: KindIdle, Idle: time.Minute},
		"idle:30m":   {Kind: KindIdle, Idle: 30 * time.Minute},
		"idle:2d":    {Kind: KindIdle, Idle: 48 * time.Hour},
		"idle:1d12h": {Kind: KindIdle, Idle: 36 * time.Hour},
		"idle:12h":   {Kind: KindIdle, Idle: 12 * time.Hour},
	}
	for in, want := range good {
		got, err := ParsePolicy(in)
		if err != nil || got != want {
			t.Errorf("ParsePolicy(%q) = %+v, %v; want %+v", in, got, err, want)
			continue
		}
		if again, err := ParsePolicy(got.String()); err != nil || again != got {
			t.Errorf("%q: String() %q does not parse back: %+v, %v", in, got.String(), again, err)
		}
	}
	for in, want := range map[string]string{"idle:2d": "idle:2d", "idle:1d12h": "idle:1d12h", "idle:90m": "idle:1h30m", "runs:3": "runs:3"} {
		p, _ := ParsePolicy(in)
		if p.String() != want {
			t.Errorf("ParsePolicy(%q).String() = %q, want %q", in, p.String(), want)
		}
	}
	for _, bad := range []string{"", "exitx", "Exit", "runs", "runs:", "runs:0", "runs:-1", "runs:x", "idle", "idle:", "idle:59s", "idle:-1h", "idle:2x", "boot:1", "stop:2d"} {
		if p, err := ParsePolicy(bad); err == nil {
			t.Errorf("ParsePolicy(%q) = %+v, want an error", bad, p)
		}
	}
}

// A box's ephemeral state is stored as JSON in its host record.
func TestEphemeralStateProbe(t *testing.T) {
	created := time.Date(2026, 12, 8, 1, 20, 0, 0, time.FixedZone("", 19800))
	fresh := NewState(Policy{Kind: KindIdle, Idle: 48 * time.Hour}, created, "boot-1")
	data, err := json.Marshal(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(data); !strings.Contains(s, `"policy":"idle:2d"`) || !strings.Contains(s, `"runs":0`) ||
		strings.Contains(s, "last_session_end") {
		t.Errorf("a new state: %s", s)
	}
	fresh.Runs, fresh.LastSessionEnd = 2, created.Add(2*time.Hour)
	data, _ = json.Marshal(fresh)
	var again State
	if err := json.Unmarshal(data, &again); err != nil || again.Policy != fresh.Policy || again.Runs != 2 ||
		!again.Created.Equal(created) || !again.LastSessionEnd.Equal(fresh.LastSessionEnd) || again.BootID != "boot-1" {
		t.Errorf("round trip: %+v, %v", again, err)
	}
	for _, bad := range []string{`{"policy":"bogus"}`, `{"policy":3}`, `{"policy":"exit","created":"yesterday"}`} {
		if err := json.Unmarshal([]byte(bad), &again); err == nil {
			t.Errorf("%s wants an error", bad)
		}
	}
}

func TestEphemeralDecideProbe(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	mk := func(policy string, runs int, lastEnd time.Time) State {
		p, err := ParsePolicy(policy)
		if err != nil {
			t.Fatal(err)
		}
		m := NewState(p, now.Add(-72*time.Hour), "boot-1")
		m.Runs, m.LastSessionEnd = runs, lastEnd
		return *m
	}
	running := Facts{State: containermanager.StateRunning, SetUp: true, BootID: "boot-1", Now: now}
	stopped := Facts{State: containermanager.StateStopped, SetUp: true, BootID: "boot-1", Now: now}
	with := func(f Facts, change func(*Facts)) Facts { change(&f); return f }
	cases := []struct {
		name   string
		m      State
		f      Facts
		remove bool
	}{
		{"exit after a session ended", mk("exit", 1, now), running, true},
		{"exit before any session", mk("exit", 0, time.Time{}), running, false},
		{"exit with a session open", mk("exit", 1, now), with(running, func(f *Facts) { f.Sessions = 1 }), false},
		{"exit while locked", mk("exit", 1, now), with(running, func(f *Facts) { f.Locked = true }), false},
		{"exit while another otter removes it", mk("exit", 1, now), with(running, func(f *Facts) { f.State = containermanager.StateRemoving }), false},
		{"exit while paused", mk("exit", 1, now), with(running, func(f *Facts) { f.State = containermanager.StatePaused }), false},
		{"exit while starting", mk("exit", 1, now), with(running, func(f *Facts) { f.State = containermanager.StateStarting }), false},
		{"runs:2 after one", mk("runs:2", 1, now), running, false},
		{"runs:2 after two", mk("runs:2", 2, now), running, true},
		{"stop when stopped", mk("stop", 0, time.Time{}), stopped, true},
		{"stop when never started", mk("stop", 0, time.Time{}), with(stopped, func(f *Facts) { f.State = containermanager.StateCreated }), false},
		{"stop while running", mk("stop", 3, now), running, false},
		{"boot on the same boot", mk("boot", 0, time.Time{}), stopped, false},
		{"boot after a reboot", mk("boot", 0, time.Time{}), with(stopped, func(f *Facts) { f.BootID = "boot-2" }), true},
		{"idle:2d since a session 3d ago", mk("idle:2d", 1, now.Add(-72*time.Hour)), stopped, true},
		{"idle:2d since a session 1h ago", mk("idle:2d", 1, now.Add(-time.Hour)), stopped, false},
		{"idle:2d with no session, made 3d ago", mk("idle:2d", 0, time.Time{}), stopped, true},
		{"idle:2d with a session open", mk("idle:2d", 1, now.Add(-72*time.Hour)), with(running, func(f *Facts) { f.Sessions = 2 }), false},
		{"broken in its first setup, under any policy", mk("idle:2d", 0, now),
			with(stopped, func(f *Facts) { f.State = containermanager.StateBroken; f.SetUp = false }), true},
		{"broken on a later boot (a failed upgrade)", mk("idle:2d", 3, now),
			with(stopped, func(f *Facts) { f.State = containermanager.StateBroken }), false},
		{"broken but locked", mk("exit", 0, now),
			with(stopped, func(f *Facts) { f.State = containermanager.StateBroken; f.SetUp = false; f.Locked = true }), false},
	}
	for _, c := range cases {
		remove, reason := Decide(c.m, c.f)
		if remove != c.remove {
			t.Errorf("%s: remove %v (%q), want %v", c.name, remove, reason, c.remove)
		}
		if remove && reason == "" {
			t.Errorf("%s: no reason", c.name)
		}
	}
	progress := map[string]string{
		"exit":    "no open session",
		"runs:5":  "2/5 runs",
		"idle:2d": "idle 3h of 2d",
		"boot":    "until reboot",
		"stop":    "until stopped",
	}
	for policy, want := range progress {
		m := mk(policy, 2, now.Add(-3*time.Hour))
		if got := Progress(m, stopped); got != want {
			t.Errorf("Progress(%s) = %q, want %q", policy, got, want)
		}
	}
	if got := Progress(mk("exit", 1, now), with(running, func(f *Facts) { f.Sessions = 2 })); got != "2 open sessions" {
		t.Errorf("Progress with sessions = %q", got)
	}
	if got := Progress(mk("exit", 1, now), with(running, func(f *Facts) { f.Locked = true })); got != "paused: locked" {
		t.Errorf("Progress locked = %q", got)
	}
	// The clock alone makes only an idle box at rest due, at its deadline.
	for name, c := range map[string]struct {
		m   State
		f   Facts
		due time.Time
	}{
		"idle:2d since a session 1h ago":       {mk("idle:2d", 1, now.Add(-time.Hour)), stopped, now.Add(47 * time.Hour)},
		"idle:2d with no session, made 3d ago": {mk("idle:2d", 0, time.Time{}), running, now.Add(-24 * time.Hour)},
		"idle:2d with a session open":          {mk("idle:2d", 1, now), with(running, func(f *Facts) { f.Sessions = 1 }), time.Time{}},
		"idle:2d while locked":                 {mk("idle:2d", 1, now), with(stopped, func(f *Facts) { f.Locked = true }), time.Time{}},
		"idle:2d while paused":                 {mk("idle:2d", 1, now), with(running, func(f *Facts) { f.State = containermanager.StatePaused }), time.Time{}},
		"exit":                                 {mk("exit", 0, time.Time{}), stopped, time.Time{}},
		"boot":                                 {mk("boot", 0, time.Time{}), stopped, time.Time{}},
	} {
		if got := NextDue(c.m, c.f); !got.Equal(c.due) {
			t.Errorf("NextDue(%s) = %v, want %v", name, got, c.due)
		}
	}
}

func TestEphemeralNamesProbe(t *testing.T) {
	shape := regexp.MustCompile(`^[a-z]+-[a-z]+$`)
	seq := 0
	intn := func(n int) int { seq++; return seq % n }
	name := GenerateName(func(string) bool { return false }, intn)
	if !shape.MatchString(name) || len(name) > 20 {
		t.Errorf("name %q", name)
	}
	calls := 0
	name = GenerateName(func(string) bool { calls++; return calls <= 10 }, intn)
	if !regexp.MustCompile(`^[a-z]+-[a-z]+-[0-9]+$`).MatchString(name) {
		t.Errorf("after ten taken names: %q", name)
	}
	taken := map[string]bool{}
	for range 200 {
		n := GenerateName(func(s string) bool { return taken[s] }, intn)
		if taken[n] {
			t.Fatalf("GenerateName returned a taken name %q", n)
		}
		taken[n] = true
	}
}

func TestEphemeralHomeProbe(t *testing.T) {
	data := t.TempDir()
	if got := HomeDir(data, "mossy-brook"); got != filepath.Join(data, "ephemeral", "mossy-brook") {
		t.Errorf("HomeDir = %q", got)
	}
	home := HomeDir(data, "mossy-brook")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "anchor")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	cases := map[string]bool{
		home:                                    true,
		link:                                    true,
		filepath.Join(data, "ephemeral"):        false,
		data:                                    false,
		outside:                                 false,
		filepath.Join(home, "sub"):              false,
		"":                                      false,
		"ephemeral/mossy-brook":                 false,
		filepath.Join(data, "ephemeral", ".."):  false,
	}
	for path, want := range cases {
		if got := PolicyHome(data, path); got != want {
			t.Errorf("PolicyHome(%q) = %v, want %v", path, got, want)
		}
	}
}

// Describe says when a policy removes the box, for inspect.
func TestEphemeralDescribeProbe(t *testing.T) {
	for in, want := range map[string]string{
		"exit":    "when its last open session ends",
		"stop":    "when it stops",
		"boot":    "when the host reboots",
		"runs:1":  "when its 1st session ends",
		"runs:2":  "when its 2nd session ends",
		"runs:3":  "when its 3rd session ends",
		"runs:12": "when its 12th session ends",
		"runs:22": "when its 22nd session ends",
		"idle:2d": "after 2d with no open session",
	} {
		p, err := ParsePolicy(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Describe(); got != want {
			t.Errorf("%s: Describe() = %q, want %q", in, got, want)
		}
	}
}
EOF
overlay_probe 'ephemeral policies, state, decision, names and homes' pkg/ephemeral zz_ephemeral_probe_test.go 'TestEphemeral(Policy|State|Decide|Names|Home|Describe)Probe'

cat > "$tmp/zz_sessions_probe_test.go" <<'EOF'
package containermanager

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Enter runs each session through the helper, which accounts for it.
func TestBuildCommandArgsSessionProbe(t *testing.T) {
	args := BuildCommandArgs([]string{"ls", "-l"}, "me", false, false)
	if !slices.Equal(args, []string{HelperPath, SessionCommand, "--", "ls", "-l"}) {
		t.Fatalf("args = %q", args)
	}
	su := BuildCommandArgs([]string{"ls"}, "me", true, true)
	if !slices.Equal(su[:3], []string{HelperPath, SessionCommand, "--"}) ||
		!slices.Contains(su, "/usr/lib/otter/scripts/otter-subreaper") || su[len(su)-1] != "ls" {
		t.Errorf("unshare-groups args = %q", su)
	}
}

// The session probe reports the boot ID and which PIDs are alive, with
// their start ticks; it reads nothing else and changes nothing.
func TestSessionProbeScriptProbe(t *testing.T) {
	out, err := exec.Command("/bin/sh", "-c", SessionProbeScript, "otter-probe",
		strconv.Itoa(os.Getpid()), "999999999").Output()
	if err != nil {
		t.Fatal(err)
	}
	bootID, alive, err := ParseSessionProbe(string(out))
	data, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || bootID != strings.TrimSpace(string(data)) {
		t.Fatalf("boot ID %q, %v", bootID, err)
	}
	stat, _ := os.ReadFile("/proc/self/stat")
	ticks, err := ProcessStart(string(stat))
	if err != nil || alive[os.Getpid()] != ticks || len(alive) != 1 {
		t.Fatalf("alive %v, want this process at %d (%v)", alive, ticks, err)
	}
	for _, junk := range []string{"", "boot\nx 1 (sh) S", "boot\n12 (sh) S 1"} {
		if _, _, err := ParseSessionProbe(junk); err == nil {
			t.Errorf("parsed %q", junk)
		}
	}
	for name, stat := range map[string]string{
		"plain":    "123 (sh) S 1 1 1 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 4242 1000 10",
		"odd name": "123 (a) b) S c) S 1 1 1 0 -1 4194560 100 0 0 0 0 0 0 0 20 0 1 0 4242 1000 10",
	} {
		if ticks, err := ProcessStart(stat); err != nil || ticks != 4242 {
			t.Errorf("%s: %d %v", name, ticks, err)
		}
	}
}

// A box without a markers folder has no markers: every engine's "not
// found" from the copy says so; any other failure is an error.
func TestMarkerDirMissingProbe(t *testing.T) {
	for _, out := range []string{
		`command execution failed: Error: "/usr/lib/otter/markers" could not be found on container old: no such file or directory`,
		`Error response from daemon: Could not find the file /usr/lib/otter/markers in container old`,
		`time="2026-12-09T00:00:00Z" level=fatal msg="unable to copy: source does not exist"`,
	} {
		if !MarkerDirMissing(out, "old") {
			t.Errorf("not seen as missing: %s", out)
		}
	}
	for _, out := range []string{
		`command execution failed: Error: no container with name or ID "old" found: no such container`,
		`Error: "/usr/lib/otter/markers" could not be found on container other: no such file or directory`,
		`permission denied`,
	} {
		if MarkerDirMissing(out, "old") {
			t.Errorf("seen as missing: %s", out)
		}
	}
}
EOF
overlay_probe 'sessions' pkg/containermanager zz_sessions_probe_test.go 'TestBuildCommandArgsSessionProbe|TestSessionProbeScriptProbe|TestMarkerDirMissingProbe'

cat > "$tmp/zz_cli_clone_flags_probe_test.go" <<'EOF'
package cli

import (
	"context"
	"testing"

	"github.com/urfave/cli/v3"

	"github.com/reynard-linux/otter/pkg/config"
)

// --initsystem and --unshare-all set the flags they imply only when on:
// =false leaves what the box had on its own.
func TestCloneImpliedFlagsProbe(t *testing.T) {
	overrides := func(args ...string) map[string]bool {
		t.Helper()
		var set map[string]bool
		cmd := newCloneCommand(&config.Values{})
		cmd.Action = func(_ context.Context, c *cli.Command) error {
			set = cloneOverridesFromCLI(c).Set
			return nil
		}
		if err := cmd.Run(context.Background(), append(append([]string{"clone"}, args...), "dev")); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return set
	}
	if set := overrides("--initsystem"); !set["unshare-process"] || !set["initsystem"] {
		t.Errorf("--initsystem: %v", set)
	}
	if set := overrides("--initsystem=false"); set["unshare-process"] || set["unshare-groups"] || !set["initsystem"] {
		t.Errorf("--initsystem=false: %v", set)
	}
	if set := overrides("--unshare-all=false"); len(set) != 0 {
		t.Errorf("--unshare-all=false: %v", set)
	}
}
EOF
overlay_probe 'cli clone flags' internal/cli zz_cli_clone_flags_probe_test.go 'TestCloneImpliedFlagsProbe'

cat > "$tmp/zz_ephemeral_sweep_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
	"github.com/reynard-linux/otter/pkg/manifest"
)

type sweepProbeBox struct {
	status   string
	exitCode int
	markers  map[string][]byte
	readErr  error
	home     string
	token    string
	// alive are the box's live processes, by PID; probeErr fails the
	// session probe.
	alive    map[int]uint64
	probeErr error
}

type sweepProbeManager struct {
	containermanager.ContainerManager
	boxes map[string]*sweepProbeBox
	calls []string
	// removeErr fails every removal.
	removeErr error
	// inspected runs before each inspect of a box, with how many times it
	// was inspected before.
	inspected func(name string, before int)
	mu        sync.Mutex
	inspects  map[string]int
	// markerReads counts the reads of boxes' markers.
	markerReads int
}

func (m *sweepProbeManager) Name() string { return "podman" }
func (m *sweepProbeManager) call(c string) { m.calls = append(m.calls, c) }

func (m *sweepProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	var out []containermanager.Container
	for name, b := range m.boxes {
		out = append(out, containermanager.Container{ID: name + "-id", Name: name, Status: b.status,
			Labels: map[string]string{"otter.managed_container": "1", containermanager.LabelCreationToken: b.token}})
	}
	slices.SortFunc(out, func(a, b containermanager.Container) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (m *sweepProbeManager) Exists(_ context.Context, name string) bool { return m.boxes[name] != nil }

func (m *sweepProbeManager) ListByID(ctx context.Context, ids []string) ([]containermanager.Container, error) {
	all, _ := m.ListContainers(ctx)
	return slices.DeleteFunc(all, func(c containermanager.Container) bool { return !slices.Contains(ids, c.ID) }), nil
}

func (m *sweepProbeManager) InspectContainer(_ context.Context, name string) (*containermanager.InspectResult, error) {
	if m.inspected != nil {
		m.mu.Lock()
		before := m.inspects[name]
		if m.inspects == nil {
			m.inspects = map[string]int{}
		}
		m.inspects[name]++
		m.mu.Unlock()
		m.inspected(name, before)
	}
	b := m.boxes[name]
	if b == nil {
		return nil, containermanager.ErrContainerNotFound
	}
	return &containermanager.InspectResult{ContainerID: name + "-id", ContainerStatus: b.status,
		ContainerExitCode: b.exitCode, ContainerCustomHomeSource: b.home, CreationToken: b.token}, nil
}

func (m *sweepProbeManager) ReadMarkers(_ context.Context, name string) (map[string][]byte, error) {
	m.mu.Lock()
	m.markerReads++
	m.mu.Unlock()
	b := m.boxes[name]
	if b.readErr != nil {
		return nil, b.readErr
	}
	return maps_clone(b.markers), nil
}

func maps_clone(in map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (m *sweepProbeManager) WriteMarkers(_ context.Context, name string, files map[string][]byte) error {
	m.call("markers " + name)
	for k, v := range files {
		m.boxes[name].markers[k] = v
	}
	return nil
}

func (m *sweepProbeManager) SessionProbe(_ context.Context, id string, _ []int) (string, map[int]uint64, error) {
	m.call("probe " + strings.TrimSuffix(id, "-id"))
	b := m.boxes[strings.TrimSuffix(id, "-id")]
	return "boot-1", b.alive, b.probeErr
}

func (m *sweepProbeManager) IsSetupDone(context.Context, string) bool { return true }

func (m *sweepProbeManager) NeedsHomeMapping(context.Context) (bool, error) { return false, nil }

func (m *sweepProbeManager) FileExistsInContainer(context.Context, string, string) (bool, error) {
	return false, nil
}

func (m *sweepProbeManager) Stop(_ context.Context, names []string, _ bool) error {
	for _, n := range names {
		m.call("stop " + n)
		m.boxes[n].status = "exited"
	}
	return nil
}

func (m *sweepProbeManager) Remove(_ context.Context, name string, opts containermanager.RmOptions) error {
	m.call("rm " + name)
	if m.removeErr != nil {
		return m.removeErr
	}
	if opts.RemoveHome {
		m.call("rmhome " + opts.ContainerHome)
		_ = os.RemoveAll(opts.ContainerHome)
	}
	delete(m.boxes, name)
	return nil
}

type sweepProbeEnv struct {
	m      *sweepProbeManager
	s      *Sweeper
	out    *bytes.Buffer
	home   string
	data   string
	now    time.Time
	bootID string
}

func sweepProbeSetup(t *testing.T) *sweepProbeEnv {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	for _, dir := range []string{home, filepath.Join(base, "run"), filepath.Join(base, "config")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	e := &sweepProbeEnv{
		m:      &sweepProbeManager{boxes: map[string]*sweepProbeBox{}},
		out:    &bytes.Buffer{},
		home:   home,
		data:   containermanager.OtterDataDir(home),
		now:    time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		bootID: "boot-1",
	}
	e.s = NewSweeper(e.m)
	e.s.now = func() time.Time { return e.now }
	e.s.bootID = func() string { return e.bootID }
	e.s.out = e.out
	e.s.userHome = home
	return e
}

// record is the folder of the box records and a box's key in it.
func (e *sweepProbeEnv) record(t *testing.T, name string) (string, containermanager.BoxKey) {
	t.Helper()
	dir, err := machineDir(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return dir, containermanager.BoxKey{Manager: e.m.Name(), ID: name + "-id"}
}

// change changes a box's host record.
func (e *sweepProbeEnv) change(t *testing.T, name string, change func(*hoststate.Record)) {
	t.Helper()
	dir, key := e.record(t, name)
	record, _, err := hoststate.Load(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	if b := e.m.boxes[name]; b != nil {
		record.CreationToken = b.token
	}
	change(&record)
	if err := hoststate.Save(dir, key, record); err != nil {
		t.Fatal(err)
	}
}

// lock locks a box in its host record.
func (e *sweepProbeEnv) lock(t *testing.T, name string) {
	t.Helper()
	e.change(t, name, func(r *hoststate.Record) { r.Locked = true })
}

// damage makes a box's host record unreadable.
func (e *sweepProbeEnv) damage(t *testing.T, name string) {
	t.Helper()
	dir, key := e.record(t, name)
	file, err := key.FileName()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "boxes", file+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// state is a box's ephemeral state, from its host record.
func (e *sweepProbeEnv) state(t *testing.T, name string) *ephemeral.State {
	t.Helper()
	dir, key := e.record(t, name)
	record, _, err := hoststate.Load(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	return record.Ephemeral
}

// box adds an ephemeral box with its own home under ephemeral/.
func (e *sweepProbeEnv) box(t *testing.T, name, status, policy string, runs int) *sweepProbeBox {
	t.Helper()
	home := ephemeral.HomeDir(e.data, name)
	if err := containermanager.EnsureCustomHome(home, name, e.home); err != nil {
		t.Fatal(err)
	}
	b := &sweepProbeBox{status: status, home: home, token: rand.Text(), markers: map[string][]byte{
		containermanager.MarkerBootstrapped: {},
	}}
	e.m.boxes[name] = b
	if policy != "" {
		p, err := ephemeral.ParsePolicy(policy)
		if err != nil {
			t.Fatal(err)
		}
		e.change(t, name, func(r *hoststate.Record) {
			r.Ephemeral = ephemeral.NewState(p, e.now.Add(-time.Hour), "boot-1")
			r.Ephemeral.Runs = runs
		})
	}
	return b
}

// receipts is a box's receipt folder.
func (e *sweepProbeEnv) receipts(t *testing.T, name string) string {
	t.Helper()
	machine, _ := e.record(t, name)
	dir, err := hoststate.MakeReceiptDir(machine, e.m.boxes[name].token)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// admit admits a session into a box's record a minute ago, in its current
// generation, and returns its token.
func (e *sweepProbeEnv) admit(t *testing.T, name string) string {
	t.Helper()
	token := rand.Text()
	e.change(t, name, func(r *hoststate.Record) {
		if err := r.Admit(token, e.now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	})
	return token
}

// start writes a session's start receipt, as its helper with pid would.
func (e *sweepProbeEnv) start(t *testing.T, name, token string, pid int) {
	t.Helper()
	err := hoststate.WriteStart(e.receipts(t, name), hoststate.StartReceipt{
		Token: token, PID: pid, StartTicks: uint64(pid) * 10, BootID: "boot-1", Time: e.now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
}

// end writes a session's end receipt.
func (e *sweepProbeEnv) end(t *testing.T, name, token string) {
	t.Helper()
	if err := hoststate.WriteEnd(e.receipts(t, name), hoststate.EndReceipt{Token: token, Time: e.now}); err != nil {
		t.Fatal(err)
	}
}

// open gives a box a session that has started and is still running.
func (e *sweepProbeEnv) open(t *testing.T, name string) string {
	t.Helper()
	token := e.admit(t, name)
	e.start(t, name, token, 4242)
	e.m.boxes[name].alive = map[int]uint64{4242: 42420}
	return token
}

// sweepOne is what a pass did with one box.
type sweepOne struct {
	Removed, Ephemeral bool
	Reason             string
}

// one applies one box's policy, as the user daemon's pass does.
func (e *sweepProbeEnv) one(t *testing.T, name string) (sweepOne, error) {
	t.Helper()
	rows := e.s.sweep(t.Context(), []string{name}, true)
	if len(rows) == 0 {
		return sweepOne{}, nil
	}
	var err error
	if rows[0].Action == SweepFailed {
		err = errors.New(rows[0].Error)
	}
	return sweepOne{Removed: rows[0].Action == SweepRemoved, Ephemeral: true, Reason: rows[0].Reason}, err
}

// stop, list and an assemble item whose box exists leave policies to the
// user daemon: they remove no box and look into none for its policy.
func TestCommandsLeavePoliciesProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "tide", "running", "stop", 0)
	e.box(t, "spent", "exited", "exit", 1)
	e.open(t, "tide")
	res, err := NewStopCommand(e.m).Execute(t.Context(), &StopOptions{ContainerNames: []string{"tide"}, JSON: true})
	if err != nil || len(res.Results) != 1 || res.Results[0].Detail != "stopped" {
		t.Fatalf("stop: %+v, %v", res, err)
	}
	var out bytes.Buffer
	l := NewListCommand(e.m)
	l.out = &out
	if err := l.Run(t.Context(), false); err != nil || !strings.Contains(out.String(), "spent ⧗ exit") {
		t.Fatalf("list: %v\n%s", err, out.String())
	}
	if err := (&AssembleCommand{}).makeItem(t.Context(), e.m, manifest.Item{Name: "spent"}, "", false, true); err == nil ||
		!strings.Contains(err.Error(), "use --replace") {
		t.Errorf("assemble onto a due box: %v", err)
	}
	if e.m.boxes["tide"] == nil || e.m.boxes["spent"] == nil || e.m.markerReads != 0 ||
		slices.ContainsFunc(e.m.calls, func(c string) bool { return strings.HasPrefix(c, "probe ") }) {
		t.Errorf("boxes %v, marker reads %d, calls %q", e.m.boxes, e.m.markerReads, e.m.calls)
	}
}

func TestSweepOneProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	b := e.box(t, "mossy-brook", "running", "exit", 1)
	res, err := e.one(t, "mossy-brook")
	if err != nil || !res.Removed || !res.Ephemeral {
		t.Fatalf("One = %+v, %v", res, err)
	}
	want := []string{"stop mossy-brook", "rm mossy-brook", "rmhome " + b.home}
	if !slices.Equal(e.m.calls, want) {
		t.Errorf("calls = %q, want %q", e.m.calls, want)
	}
	if _, err := os.Stat(b.home); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the ephemeral home survived: %v", err)
	}
	if !strings.Contains(e.out.String(), "mossy-brook removed: its last session ended") {
		t.Errorf("stderr = %q", e.out.String())
	}

	// Kept: a session open, locked, a normal box, a box never entered.
	e = sweepProbeSetup(t)
	e.box(t, "open", "running", "exit", 1)
	e.open(t, "open")
	e.box(t, "locked", "exited", "exit", 1)
	e.lock(t, "locked")
	e.box(t, "normal", "exited", "", 0)
	e.box(t, "fresh", "running", "exit", 0)
	e.box(t, "unknown", "running", "exit", 1)
	e.open(t, "unknown")
	e.m.boxes["unknown"].probeErr = errors.New("exec failed")
	for _, name := range []string{"open", "locked", "normal", "fresh", "unknown"} {
		res, err := e.one(t, name)
		if res.Removed {
			t.Errorf("%s removed (%v)", name, err)
		}
		if name == "normal" && res.Ephemeral {
			t.Errorf("a normal box reads as ephemeral")
		}
	}
	if slices.ContainsFunc(e.m.calls, func(c string) bool { return !strings.HasPrefix(c, "probe ") }) {
		t.Errorf("kept boxes were changed: %q", e.m.calls)
	}

	// A home outside ephemeral/ is kept, and otter says so.
	e = sweepProbeSetup(t)
	b = e.box(t, "own-home", "exited", "stop", 0)
	own := filepath.Join(e.home, "projects", "own-home")
	if err := containermanager.EnsureCustomHome(own, "own-home", e.home); err != nil {
		t.Fatal(err)
	}
	b.home = own
	if res, err := e.one(t, "own-home"); err != nil || !res.Removed {
		t.Fatalf("own-home: %+v, %v", res, err)
	}
	if _, err := os.Stat(own); err != nil {
		t.Errorf("a home outside ephemeral/ was deleted: %v", err)
	}
	if slices.ContainsFunc(e.m.calls, func(c string) bool { return strings.HasPrefix(c, "rmhome") }) {
		t.Errorf("calls = %q", e.m.calls)
	}
	if !strings.Contains(e.out.String(), "kept") {
		t.Errorf("no note about the kept home: %q", e.out.String())
	}
}

func TestSweepAllProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "a-broken-read", "exited", "stop", 0).readErr = errors.New("cp failed")
	e.box(t, "b-bad-record", "exited", "stop", 0)
	e.damage(t, "b-bad-record")
	e.box(t, "c-due", "exited", "stop", 0)
	e.box(t, "d-idle", "exited", "idle:2d", 0)
	// A box without a host record is normal: its markers are never read.
	e.box(t, "e-normal", "exited", "", 0).readErr = errors.New("a normal box's markers were read")

	rows, err := e.s.All(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.m.calls) != 0 {
		t.Errorf("--no-apply changed things: %q", e.m.calls)
	}
	got := map[string]SweepRow{}
	for _, r := range rows {
		got[r.Name] = r
	}
	if _, ok := got["e-normal"]; ok || len(rows) != 4 {
		t.Errorf("rows = %+v", rows)
	}
	if got["a-broken-read"].Action != SweepUnreadable || got["b-bad-record"].Action != SweepUnreadable ||
		got["c-due"].Action != SweepWouldRemove || got["d-idle"].Action != SweepKept ||
		got["d-idle"].Progress != "idle 1h of 2d" || got["c-due"].Policy != "stop" {
		t.Errorf("rows = %+v", rows)
	}

	rows, err = e.s.All(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.m.boxes["c-due"]; ok {
		t.Error("the due box was kept")
	}
	for _, name := range []string{"a-broken-read", "b-bad-record", "d-idle", "e-normal"} {
		if _, ok := e.m.boxes[name]; !ok {
			t.Errorf("%s was removed", name)
		}
	}
	if !slices.ContainsFunc(rows, func(r SweepRow) bool { return r.Name == "c-due" && r.Action == SweepRemoved }) {
		t.Errorf("rows = %+v", rows)
	}

	// boot and idle, through the seams.
	e.bootID = "boot-2"
	e.box(t, "f-boot", "exited", "boot", 0)
	e.now = e.now.Add(72 * time.Hour)
	if _, err := e.s.All(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"d-idle", "f-boot"} {
		if _, ok := e.m.boxes[name]; ok {
			t.Errorf("%s was kept", name)
		}
	}
}

func TestSweepReplacementProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "reused", "exited", "stop", 0)
	if removed, _, err := e.s.remove(t.Context(), "reused", containermanager.BoxKey{Manager: "podman", ID: "original-id"}); err != nil || removed {
		t.Fatalf("sweep against the old ID removed its replacement: removed=%t, err=%v", removed, err)
	}
	if len(e.m.calls) != 0 {
		t.Errorf("the replacement was modified: %v", e.m.calls)
	}
}

func TestSweepSessionEndedProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "runs", "running", "runs:3", 0)
	// A session's end settles its box, then enter asks for a pass.
	ended := func(name, token string) (sweepOne, error) {
		ephemeralBox, err := e.s.SessionEnded(t.Context(), name,
			containermanager.BoxKey{Manager: "podman", ID: name + "-id"}, token, true)
		if err != nil || !ephemeralBox {
			return sweepOne{}, err
		}
		return e.one(t, name)
	}
	token := e.admit(t, "runs")
	e.start(t, "runs", token, 10)
	e.end(t, "runs", token)
	res, err := ended("runs", token)
	if err != nil || res.Removed {
		t.Fatalf("SessionEnded = %+v, %v", res, err)
	}
	if m := e.state(t, "runs"); m == nil || m.Runs != 1 || !m.LastSessionEnd.Equal(e.now) || len(e.m.calls) != 0 {
		t.Errorf("state after a session = %+v, calls %q", m, e.m.calls)
	}
	if entries, _ := os.ReadDir(e.receipts(t, "runs")); len(entries) != 0 {
		t.Errorf("counted receipts were kept: %v", entries)
	}
	// The same session again counts nothing.
	if _, err := ended("runs", token); err != nil || e.state(t, "runs").Runs != 1 {
		t.Errorf("a session counted twice: %d, %v", e.state(t, "runs").Runs, err)
	}
	// Two sessions ending at once both count.
	first, second := e.admit(t, "runs"), e.admit(t, "runs")
	for _, tok := range []string{first, second} {
		e.start(t, "runs", tok, 11)
		e.end(t, "runs", tok)
	}
	if res, err := ended("runs", first); err != nil || !res.Removed {
		t.Errorf("the third run: %+v, %v", res, err)
	}

	// A second session still open keeps an exit box.
	e = sweepProbeSetup(t)
	e.box(t, "two", "running", "exit", 0)
	e.open(t, "two")
	token = e.admit(t, "two")
	e.start(t, "two", token, 20)
	e.end(t, "two", token)
	if res, err := ended("two", token); err != nil || res.Removed || e.state(t, "two").Runs != 1 {
		t.Errorf("with a session open: %+v, %v", res, err)
	}
	// Once its helper is gone without a receipt, it counts as ended then.
	e.m.boxes["two"].alive = nil
	if res, err := e.one(t, "two"); err != nil || !res.Removed {
		t.Errorf("after the open session's helper went: %+v, %v", res, err)
	}

	// A launch the engine refused is revoked: it counts nothing and keeps
	// nothing open, and its helper could never start it later.
	e = sweepProbeSetup(t)
	e.box(t, "refused", "running", "exit", 0)
	token = e.admit(t, "refused")
	if res, err := ended("refused", token); err != nil || res.Removed {
		t.Errorf("a refused launch: %+v, %v", res, err)
	}
	dir, k := e.record(t, "refused")
	if record, _, err := hoststate.Load(dir, k); err != nil || len(record.Sessions) != 0 || record.Ephemeral.Runs != 0 {
		t.Errorf("after a refused launch: %+v, %v", record, err)
	}
	if err := hoststate.WriteStart(e.receipts(t, "refused"), hoststate.StartReceipt{Token: token, PID: 1}); !errors.Is(err, hoststate.ErrRevoked) {
		t.Errorf("the refused session could still start: %v", err)
	}

	// The host client was lost while its session runs on: the session
	// stays open until its helper is gone.
	e = sweepProbeSetup(t)
	e.box(t, "lost", "running", "exit", 0)
	token = e.open(t, "lost")
	if res, err := ended("lost", token); err != nil || res.Removed {
		t.Errorf("a session still running: %+v, %v", res, err)
	}
	e.m.boxes["lost"].alive = map[int]uint64{4242: 1}
	if res, err := e.one(t, "lost"); err != nil || !res.Removed {
		t.Errorf("a PID reused by another process kept the box: %+v, %v", res, err)
	}

	// A box that stopped (or restarted unclean) ended every session in it,
	// without a receipt: they count, and the box isn't asked.
	e = sweepProbeSetup(t)
	e.box(t, "halted", "exited", "exit", 0)
	e.open(t, "halted")
	if res, err := e.one(t, "halted"); err != nil || !res.Removed || slices.Contains(e.m.calls, "probe halted") {
		t.Errorf("a stopped box with a session it never ended: %+v, %v, %q", res, err, e.m.calls)
	}

	// A session admitted long ago that never started (otter was killed
	// before the engine ran it) is revoked when the box is otherwise due.
	e = sweepProbeSetup(t)
	e.box(t, "orphan", "running", "exit", 1)
	token = e.admit(t, "orphan")
	if res, err := e.one(t, "orphan"); err != nil || res.Removed {
		t.Errorf("a recent admission: %+v, %v", res, err)
	}
	e.now = e.now.Add(admissionTimeout + time.Minute)
	if res, err := e.one(t, "orphan"); err != nil || !res.Removed {
		t.Errorf("a stale admission kept the box: %+v, %v", res, err)
	}

	// A box made ephemeral with a session open: the session protects it but
	// doesn't count toward the new policy.
	e = sweepProbeSetup(t)
	e.box(t, "converted", "running", "", 0)
	token = e.admit(t, "converted")
	e.start(t, "converted", token, 30)
	e.m.boxes["converted"].alive = map[int]uint64{30: 300}
	exit, _ := ephemeral.ParsePolicy("exit")
	e.change(t, "converted", func(r *hoststate.Record) { r.Ephemeral = ephemeral.NewState(exit, e.now, "boot-1") })
	if res, err := e.one(t, "converted"); err != nil || res.Removed {
		t.Errorf("an open session from before the policy: %+v, %v", res, err)
	}
	e.end(t, "converted", token)
	if res, err := ended("converted", token); err != nil || res.Removed || e.state(t, "converted").Runs != 0 {
		t.Errorf("a session from before the policy counted: %+v, %v", res, err)
	}

	// A normal box is not touched.
	e.box(t, "normal", "running", "", 0)
	e.m.calls = nil
	if res, err := ended("normal", rand.Text()); err != nil || res.Ephemeral || len(e.m.calls) != 0 {
		t.Errorf("normal box: %+v, %v, %q", res, err, e.m.calls)
	}
}

// A session that starts while otter revokes it wins: it is open, started,
// and its start receipt is kept.
func TestSweepRevokeRaceProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "race", "running", "exit", 0)
	token := e.admit(t, "race")
	dir, key := e.record(t, "race")
	record, _, err := hoststate.Load(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	inspect, _ := e.m.InspectContainer(t.Context(), "race")
	e.m.boxes["race"].alive = map[int]uint64{4242: 42420}
	_, done, err := settleSessions(t.Context(), e.m, inspect, &record, e.receipts(t, "race"), e.now, settle{
		revoke: func(string, hoststate.Session) bool {
			e.start(t, "race", token, 4242) // the helper starts first
			return true
		},
		probe: true,
	})
	if err != nil || record.Sessions[token].Started.IsZero() || len(done) != 0 {
		t.Fatalf("the raced session: %+v, done %v, %v", record.Sessions, done, err)
	}
}

// list marks ephemeral boxes from their host records, and its JSON carries
// the marker's facts, or null.
func TestListEphemeralProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "scratch", "running", "idle:2d", 2)
	e.box(t, "plain", "running", "", 0)
	e.box(t, "frozen", "exited", "stop", 0)
	e.lock(t, "frozen")
	e.box(t, "gone", "running", "exit", 1)
	var out bytes.Buffer
	l := NewListCommand(e.m)
	l.out = &out
	if err := l.Run(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		Name      string          `json:"name"`
		Ephemeral json.RawMessage `json:"ephemeral"`
	}
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Name] = string(r.Ephemeral)
	}
	created := e.now.Add(-time.Hour).Format(time.RFC3339)
	want := map[string]string{
		"plain":   "null",
		"scratch": `{"policy":"idle:2d","created":"` + created + `","runs":2,"last_session_end":null,"locked_pause":false}`,
		"frozen":  `{"policy":"stop","created":"` + created + `","runs":0,"last_session_end":null,"locked_pause":true}`,
	}
	for name, w := range want {
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(got[name])); err != nil || compact.String() != w {
			t.Errorf("%s: ephemeral = %s, want %s", name, got[name], w)
		}
	}
	if got["gone"] == "" || got["gone"] == "null" {
		t.Error("a due box was not listed: only the user daemon removes it")
	}

	out.Reset()
	if err := l.Run(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "scratch ⧗ idle:2d") || !strings.Contains(text, "frozen ⧗ stop") ||
		strings.Contains(text, "plain ⧗") {
		t.Errorf("list = %s", text)
	}
}

// inspect shows an Ephemeral section with the facts, progress and when it
// goes; a normal box has none.
func TestInspectEphemeralProbe(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	p, _ := ephemeral.ParsePolicy("runs:5")
	m := ephemeral.NewState(p, now.Add(-time.Hour), "boot-1")
	m.Runs = 2
	m.LastSessionEnd = now.Add(-time.Minute)
	rows := inspectEphemeralRows(m, ephemeral.Facts{State: "running", Sessions: 1, Now: now})
	got := map[string]string{}
	for _, r := range rows {
		if r.section != "Ephemeral" {
			t.Errorf("row %+v is not in the Ephemeral section", r)
		}
		got[r.key] = r.value
	}
	want := map[string]string{
		"Policy":           "runs:5",
		"Removed":          "when its 5th session ends",
		"Progress":         "1 open session",
		"Since":            "2026-12-09 11:00:00",
		"Runs":             "2",
		"Last Session End": "2026-12-09 11:59:00",
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %q, want %q (rows %+v)", k, got[k], w, rows)
		}
	}
	locked := inspectEphemeralRows(m, ephemeral.Facts{State: "stopped", Locked: true, Now: now})
	for _, r := range locked {
		if r.key == "Progress" && r.value != "paused: locked" {
			t.Errorf("locked progress = %q", r.value)
		}
	}
	if rows := inspectEphemeralRows(nil, ephemeral.Facts{}); len(rows) != 0 {
		t.Errorf("a normal box has rows %+v", rows)
	}
}

// cleanup removes an ephemeral home whose box is gone: not a box in any
// queried scope, no home anchor points at it, not just made, and only one
// otter marked as a box's own.
func TestCleanupEphemeralHomesProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	old := time.Now().Add(-time.Hour)
	mk := func(name string, marked bool, made time.Time) string {
		t.Helper()
		home := ephemeral.HomeDir(e.data, name)
		if err := os.MkdirAll(filepath.Join(home, "work"), 0o755); err != nil {
			t.Fatal(err)
		}
		if marked {
			if err := containermanager.EnsureCustomHome(home, name, e.home); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(filepath.Join(home, ".otter-custom-home"), made, made); err != nil {
				t.Fatal(err)
			}
		}
		return home
	}
	orphan := mk("orphan", true, old)
	mk("live", true, old)
	anchored := mk("anchored", true, old)
	nested := mk("nested", true, old)
	mk("fresh", true, time.Now())
	mk("unmarked", false, old)
	anchors := filepath.Join(e.data, "containers")
	if err := os.MkdirAll(anchors, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(anchored, filepath.Join(anchors, "rootful-podman-anchored")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(nested, "work"), filepath.Join(anchors, "podman-nested")); err != nil {
		t.Fatal(err)
	}
	e.m.boxes["live"] = &sweepProbeBox{status: "running", markers: map[string][]byte{}}

	planner := func(unknown bool) *cleanupPlanner {
		return &cleanupPlanner{
			ctx:         t.Context(),
			paths:       &exportPaths{home: e.home},
			actions:     map[string]cleanupAction{},
			problemSeen: map[string]struct{}{},
			unknown:     unknown,
			scopes: []*cleanupScope{{manager: "podman", state: "ok", cm: e.m,
				allNames: map[string]struct{}{"live": {}}}},
		}
	}
	p := planner(false)
	p.planEphemeralHomes()
	if len(p.actions) != 1 {
		t.Fatalf("actions = %+v", p.actions)
	}
	action, ok := p.actions[orphan]
	if !ok || action.Category != "ephemeral-home" || action.Action != actionRemove {
		t.Fatalf("orphan action = %+v", p.actions)
	}
	noted := false
	for _, problem := range p.problems {
		noted = noted || strings.HasSuffix(problem.Path, "unmarked")
	}
	if !noted {
		t.Errorf("an unmarked folder was not reported: %+v", p.problems)
	}

	// A box by that name made meanwhile keeps the home.
	e.m.boxes["orphan"] = &sweepProbeBox{status: "created", markers: map[string][]byte{}}
	if err := action.apply(); err == nil {
		t.Error("a home whose box came back was removed")
	}
	delete(e.m.boxes, "orphan")
	if err := action.apply(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the orphaned home survived: %v", err)
	}
	if _, err := os.Stat(anchored); err != nil {
		t.Errorf("an anchored home went: %v", err)
	}

	// A stale anchor this cleanup removes doesn't keep the home.
	stale := filepath.Join(anchors, "podman-stale")
	staleHome := mk("stale", true, old)
	if err := os.Symlink(staleHome, stale); err != nil {
		t.Fatal(err)
	}
	r := planner(false)
	r.actions[stale] = cleanupAction{CleanupItem: CleanupItem{Category: categoryAnchor, Path: stale}}
	r.planEphemeralHomes()
	if _, ok := r.actions[staleHome]; !ok {
		t.Errorf("a home whose anchor cleanup removes was kept: %+v", r.actions)
	}
	if _, ok := r.actions[anchored]; ok {
		t.Error("an anchored home was queued")
	}

	q := planner(true)
	q.planEphemeralHomes()
	if len(q.actions) != 0 {
		t.Errorf("a failed scope still removed homes: %+v", q.actions)
	}
}

// A box that has never run its first setup has not stopped, whatever the
// engine says: rootless nerdctl leaves a new box exited after writing its
// markers. Its stop policy waits for a real stop.
func TestSweepNeverStartedProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	fresh := e.box(t, "fresh", "exited", "stop", 0)
	delete(fresh.markers, containermanager.MarkerBootstrapped)
	e.box(t, "ran", "exited", "stop", 0)
	res, err := e.one(t, "fresh")
	if err != nil || res.Removed {
		t.Errorf("a never-started box was removed: %+v, %v", res, err)
	}
	res, err = e.one(t, "ran")
	if err != nil || !res.Removed {
		t.Errorf("a box that ran and stopped was kept: %+v, %v", res, err)
	}
}

// A pass reads a box's markers only when its decision turns on them: a
// stopped box under the stop policy, or a broken one. Reading a stopped
// box's costs a quick start on rootless nerdctl.
func TestSweepMarkerReadsProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "idle", "exited", "idle:2d", 0)
	e.box(t, "boot", "exited", "boot", 0)
	e.box(t, "runs", "exited", "runs:3", 1)
	e.box(t, "exit", "running", "exit", 0)
	e.box(t, "plain", "exited", "", 0)
	e.s.sweep(t.Context(), []string{"idle", "boot", "runs", "exit", "plain"}, true)
	if e.m.markerReads != 0 {
		t.Fatalf("%d marker reads for boxes whose decision needs none", e.m.markerReads)
	}
	e.box(t, "tide", "exited", "stop", 0)
	broken := e.box(t, "broken", "exited", "idle:2d", 0)
	broken.exitCode = containermanager.BrokenExitCode
	for _, name := range []string{"tide", "broken"} {
		before := e.m.markerReads
		e.s.sweep(t.Context(), []string{name}, false)
		if e.m.markerReads == before {
			t.Errorf("%s: its markers were not read", name)
		}
	}
}

// A box whose first setup failed goes under any policy; one that broke on
// a later boot (a failed otter upgrade) keeps its home and its policy.
func TestSweepBrokenProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	first := e.box(t, "first", "exited", "idle:2d", 0)
	first.exitCode = containermanager.BrokenExitCode
	delete(first.markers, containermanager.MarkerBootstrapped)
	later := e.box(t, "later", "exited", "idle:2d", 3)
	later.exitCode = containermanager.BrokenExitCode
	if res, err := e.one(t, "first"); err != nil || !res.Removed || res.Reason != "its first-time setup failed" {
		t.Errorf("a box whose first setup failed: %+v, %v", res, err)
	}
	if res, err := e.one(t, "later"); err != nil || res.Removed {
		t.Errorf("a box broken on a later boot was removed: %+v, %v", res, err)
	}
	if _, err := os.Stat(later.home); err != nil {
		t.Errorf("its home went: %v", err)
	}
}

// schedulerProbe is a scope over the sweep probe's boxes whose passes the
// probe paces: asked hears each wait the scope sets, fire ends it.
type schedulerProbe struct {
	scope *daemonScope
	asked chan time.Duration
	fire  chan time.Time
}

func newSchedulerProbe(t *testing.T, e *sweepProbeEnv) *schedulerProbe {
	t.Helper()
	dir, _ := e.record(t, "")
	p := &schedulerProbe{asked: make(chan time.Duration), fire: make(chan time.Time)}
	p.scope = newDaemonScope(daemon.ScopeKey{Manager: e.m.Name()}, e.m, daemon.NewStore(), dir, e.out)
	p.scope.sweeper = e.s
	p.scope.after = func(d time.Duration) <-chan time.Time {
		p.asked <- d
		return p.fire
	}
	if err := p.scope.reread(t.Context()); err != nil {
		t.Fatal(err)
	}
	go p.scope.schedule(t.Context())
	return p
}

// wait is the wait the scope sets after its pass.
func (p *schedulerProbe) wait(t *testing.T) time.Duration {
	t.Helper()
	select {
	case d := <-p.asked:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("the scope set no wait")
		return 0
	}
}

// listed reports whether the scope's rows hold a box.
func (p *schedulerProbe) listed(name string) bool {
	_, ok := p.scope.store.Row(daemon.Key{Manager: "podman", ID: name + "-id"})
	return ok
}

// The scope's first pass removes what is due; an idle box goes when its
// deadline comes, not before; a box that stops goes when its event comes;
// a reboot is applied by a requested pass.
func TestDaemonSchedulerProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "spent", "exited", "exit", 1)
	e.box(t, "counted", "exited", "runs:2", 2)
	e.box(t, "fresh", "exited", "runs:2", 1)
	e.box(t, "idle", "exited", "idle:1h", 0)
	e.box(t, "tide", "running", "stop", 0)
	e.box(t, "boot", "exited", "boot", 0)
	e.box(t, "plain", "exited", "", 0)
	e.now = e.now.Add(-30 * time.Second)
	p := newSchedulerProbe(t, e)

	if d := p.wait(t); d != passEvery {
		t.Fatalf("before the first pass: %v", d)
	}
	if d := p.wait(t); d != 30*time.Second {
		t.Fatalf("after the first pass, the idle deadline: %v", d)
	}
	for name, gone := range map[string]bool{"spent": true, "counted": true, "fresh": false, "idle": false, "tide": false, "plain": false} {
		if (e.m.boxes[name] == nil) != gone || p.listed(name) == gone {
			t.Errorf("after the first pass, %s gone %v, listed %v", name, e.m.boxes[name] == nil, p.listed(name))
		}
	}

	e.now = e.now.Add(29 * time.Second)
	p.fire <- e.now
	if d := p.wait(t); d != retryFirst || e.m.boxes["idle"] == nil {
		t.Fatalf("a second early: wait %v, idle box gone %v", d, e.m.boxes["idle"] == nil)
	}
	e.now = e.now.Add(time.Second)
	p.fire <- e.now
	if d := p.wait(t); d != passEvery || e.m.boxes["idle"] != nil || p.listed("idle") {
		t.Fatalf("at the deadline: wait %v, idle box kept %v", d, e.m.boxes["idle"] != nil)
	}
	if !strings.Contains(e.out.String(), "idle removed: idle for 1h") {
		t.Errorf("removal report: %q", e.out.String())
	}

	e.m.boxes["tide"].status = "exited"
	if err := p.scope.refresh(t.Context(), []string{"tide-id"}); err != nil {
		t.Fatal(err)
	}
	if d := p.wait(t); d != passEvery || e.m.boxes["tide"] != nil {
		t.Fatalf("after its stop event: wait %v, stop box kept %v", d, e.m.boxes["tide"] != nil)
	}

	e.bootID = "boot-2"
	result := p.scope.requestPass()
	p.wait(t)
	r := <-result
	if len(r.rows) != 2 || r.err != nil || e.m.boxes["boot"] != nil || e.m.boxes["fresh"] == nil {
		t.Fatalf("a requested pass after a reboot: %+v", r)
	}
	for _, row := range r.rows {
		if want := map[string]string{"boot": SweepRemoved, "fresh": SweepKept}[row.Name]; row.Action != want {
			t.Errorf("%s: %s, want %s", row.Name, row.Action, want)
		}
	}
}

// A session admitted, or a lock taken, between a pass reading a due box
// and removing it keeps the box; a failed scope answers a requested pass
// with its error.
func TestDaemonSchedulerRaceProbe(t *testing.T) {
	e := sweepProbeSetup(t)
	e.box(t, "opened", "running", "exit", 1)
	e.box(t, "locked", "exited", "exit", 1)
	// The pass's read is the first inspect; its reread, under the box's
	// lock, the second.
	e.m.inspected = func(name string, before int) {
		if before != 1 {
			return
		}
		switch name {
		case "opened":
			e.open(t, name)
		case "locked":
			e.lock(t, name)
		}
	}
	p := newSchedulerProbe(t, e)
	p.wait(t)
	p.wait(t)
	if e.m.boxes["opened"] == nil || e.m.boxes["locked"] == nil || !p.listed("opened") || !p.listed("locked") {
		t.Fatalf("a box in use was removed: %v", e.m.calls)
	}

	rootful := false
	p.scope.set(daemon.ScopeFailed, &daemon.Error{Manager: "podman", Rootful: &rootful, StatusCode: StatusCodeEngineNotRunning}, nil)
	result := p.scope.requestPass()
	p.wait(t)
	if r := <-result; r.err == nil || r.err.StatusCode != StatusCodeEngineNotRunning || len(r.rows) != 0 {
		t.Fatalf("a failed scope's pass: %+v", r)
	}
}
EOF
overlay_probe 'ephemeral sweep' pkg/commands zz_ephemeral_sweep_probe_test.go 'TestSweep(One|All|Replacement|SessionEnded|RevokeRace|NeverStarted|Broken|MarkerReads)Probe|TestDaemonScheduler(Race)?Probe|TestListEphemeralProbe|TestCommandsLeavePoliciesProbe|TestInspectEphemeralProbe|TestCleanupEphemeralHomesProbe'

cat > "$tmp/zz_enter_signal_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
)

// enterSignalProbeManager runs a session as the box's helper would: it
// writes the session's receipts in the box's receipt folder.
type enterSignalProbeManager struct {
	containermanager.ContainerManager
	t        *testing.T
	markers  map[string][]byte
	creation string
	receipts string
	removed  bool
	entered  bool
	addEnv   []string
	// session is the token of the session entered; alive are the box's
	// live processes, by PID.
	session     string
	alive       map[int]uint64
	signalled   []syscall.Signal
	signalPID   int
	signalTicks uint64
	enterFn     func(context.Context, *enterSignalProbeManager) error
}

func (m *enterSignalProbeManager) Name() string                            { return "podman" }
func (m *enterSignalProbeManager) Exists(_ context.Context, _ string) bool { return !m.removed }
func (m *enterSignalProbeManager) IsSetupDone(context.Context, string) bool {
	return true
}
func (m *enterSignalProbeManager) NeedsHomeMapping(context.Context) (bool, error) {
	return false, nil
}
func (m *enterSignalProbeManager) FileExistsInContainer(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *enterSignalProbeManager) inspect() *containermanager.InspectResult {
	return &containermanager.InspectResult{ContainerID: "term-id", ContainerStatus: containermanager.RunningStatus,
		UnshareGroups: true, CreationToken: m.creation}
}
func (m *enterSignalProbeManager) InspectContainer(context.Context, string) (*containermanager.InspectResult, error) {
	return m.inspect(), nil
}
func (m *enterSignalProbeManager) ReadMarkers(_ context.Context, _ string) (map[string][]byte, error) {
	return m.markers, nil
}
func (m *enterSignalProbeManager) Stop(context.Context, []string, bool) error { return nil }
func (m *enterSignalProbeManager) Remove(_ context.Context, _ string, _ containermanager.RmOptions) error {
	m.removed = true
	return nil
}
func (m *enterSignalProbeManager) RemoveHome(_ context.Context, _ string) error { return nil }
func (m *enterSignalProbeManager) SessionProbe(context.Context, string, []int) (string, map[int]uint64, error) {
	return "boot-1", m.alive, nil
}
func (m *enterSignalProbeManager) Enter(ctx context.Context, opts containermanager.EnterOptions) error {
	m.entered = true
	m.addEnv = append([]string(nil), opts.AddEnv...)
	m.session = ""
	for _, env := range opts.AddEnv {
		if token, ok := strings.CutPrefix(env, "OTTER_SESSION_TOKEN="); ok {
			m.session = token
		}
	}
	return m.enterFn(ctx, m)
}

// start starts a session as its helper with pid would.
func (m *enterSignalProbeManager) start(token string, pid int) {
	m.t.Helper()
	err := hoststate.WriteStart(m.receipts, hoststate.StartReceipt{
		Token: token, PID: pid, StartTicks: uint64(pid) * 10, BootID: "boot-1", Time: time.Now(),
	})
	if err != nil {
		m.t.Fatal(err)
	}
	m.alive[pid] = uint64(pid) * 10
}

// end ends the entered session, as its helper would.
func (m *enterSignalProbeManager) end() {
	m.t.Helper()
	if err := hoststate.WriteEnd(m.receipts, hoststate.EndReceipt{Token: m.session, Time: time.Now()}); err != nil {
		m.t.Fatal(err)
	}
	delete(m.alive, 77)
}

// SignalSession ends the session it signals, as a helper does.
func (m *enterSignalProbeManager) SignalSession(
	_ context.Context, _, _ string, pid int, ticks uint64, sig syscall.Signal,
) error {
	m.signalPID, m.signalTicks = pid, ticks
	m.signalled = append(m.signalled, sig)
	m.end()
	return nil
}

// serveUserDaemonPass stands in for the user daemon in dir until the test
// ends: it answers run_pass with a pass of sw over the box "term".
func serveUserDaemonPass(t *testing.T, dir string, sw *Sweeper) {
	t.Helper()
	buildID, err := daemon.BuildID()
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := daemon.Listen(dir, buildID, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = endpoint.Close() })
	go func() {
		for {
			raw, _, err := endpoint.Accept()
			if err != nil {
				return
			}
			c := daemon.NewConn(raw, daemon.MaxRequest)
			if daemon.Greet(c, buildID, daemon.KindUser) == nil {
				if line, err := c.Receive(); err == nil && daemon.TypeOf(line) == daemon.RequestRunPass {
					rows := sw.sweep(context.Background(), []string{"term"}, true)
					_ = c.Send(passReply{Type: daemon.TypeOK, Results: rows, Errors: []daemon.Error{}})
				}
			}
			_ = c.Close()
		}
	}()
}

// A session is admitted into its box's record before it runs, and the
// box's sessions are settled when it returns: a foreground session the
// host loses is signalled through its helper, and a launch that never ran
// is revoked.
func TestEnterEphemeralSignalProbe(t *testing.T) {
	now := time.Now()
	setup := func(policy string, enterFn func(context.Context, *enterSignalProbeManager) error) (*enterSignalProbeManager, *Sweeper) {
		t.Helper()
		mgr := &enterSignalProbeManager{
			t:        t,
			creation: rand.Text(),
			markers:  map[string][]byte{containermanager.MarkerBootstrapped: {}},
			alive:    map[int]uint64{},
			enterFn:  enterFn,
		}
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
		dir, err := machineDir(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if mgr.receipts, err = hoststate.MakeReceiptDir(dir, mgr.creation); err != nil {
			t.Fatal(err)
		}
		record := hoststate.Record{CreationToken: mgr.creation}
		if policy != "" {
			p, err := ephemeral.ParsePolicy(policy)
			if err != nil {
				t.Fatal(err)
			}
			record.Ephemeral = ephemeral.NewState(p, now.Add(-time.Hour), "boot-1")
		}
		if err := hoststate.Save(dir, containermanager.BoxKey{Manager: "podman", ID: "term-id"}, record); err != nil {
			t.Fatal(err)
		}
		sw := &Sweeper{cm: mgr, engine: localEngine{mgr}, now: time.Now, bootID: func() string { return "boot-1" }, out: &bytes.Buffer{}, userHome: home}
		serveUserDaemonPass(t, dir, sw)
		return mgr, sw
	}
	enter := func(ctx context.Context, mgr *enterSignalProbeManager, sw *Sweeper) (bool, error) {
		t.Helper()
		return (&EnterCommand{containerManager: mgr}).enterSession(ctx, sw, containermanager.EnterOptions{
			ContainerName: "term", InspectResult: mgr.inspect(),
		}, true)
	}
	record := func() hoststate.Record {
		t.Helper()
		dir, _ := machineDir(t.Context())
		r, _, err := hoststate.Load(dir, containermanager.BoxKey{Manager: "podman", ID: "term-id"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// A cancelled ctx (SIGTERM/SIGINT in main.go) terminates the remote
	// session through its helper, which counts it, before the sweep.
	ctx, cancel := context.WithCancel(t.Context())
	mgr, sw := setup("exit", func(enterCtx context.Context, m *enterSignalProbeManager) error {
		m.start(m.session, 77)
		cancel()
		<-enterCtx.Done()
		return enterCtx.Err()
	})
	removed, err := enter(ctx, mgr, sw)
	if err == nil {
		t.Fatal("cancelled enter returned nil error")
	}
	if len(mgr.addEnv) != 1 || len(mgr.session) != 26 {
		t.Fatalf("addEnv = %q, want an OTTER_SESSION_TOKEN", mgr.addEnv)
	}
	if len(mgr.signalled) != 1 || mgr.signalled[0] != syscall.SIGTERM || mgr.signalPID != 77 || mgr.signalTicks != 770 {
		t.Fatalf("signalled %v to %d at %d, want SIGTERM to 77 at 770", mgr.signalled, mgr.signalPID, mgr.signalTicks)
	}
	if !removed || !mgr.removed {
		t.Fatalf("container not removed after terminated session: removed=%t mgr.removed=%t", removed, mgr.removed)
	}

	// SIGHUP is forwarded as SIGHUP to the session's own process.
	mgr, _ = setup("exit", nil)
	token := rand.Text()
	mgr.session = token
	mgr.start(token, 77)
	forward := func(token string) {
		t.Helper()
		sigs := make(chan os.Signal, 1)
		sigs <- syscall.SIGHUP
		handled := make(chan struct{})
		go (&EnterCommand{containerManager: mgr}).forwardSessionSignal(t.Context(), sigs, make(chan struct{}), handled,
			mgr.inspect(), token)
		<-handled
	}
	forward(token)
	if len(mgr.signalled) != 1 || mgr.signalled[0] != syscall.SIGHUP || mgr.signalPID != 77 {
		t.Fatalf("SIGHUP signalled %v to %d", mgr.signalled, mgr.signalPID)
	}
	// A session not started yet is revoked rather than signalled.
	token = rand.Text()
	forward(token)
	if len(mgr.signalled) != 1 {
		t.Fatalf("an unstarted session was signalled: %v", mgr.signalled)
	}
	if err := hoststate.WriteStart(mgr.receipts, hoststate.StartReceipt{Token: token, PID: 1}); !errors.Is(err, hoststate.ErrRevoked) {
		t.Fatalf("the unstarted session could still start: %v", err)
	}

	// A session that ends by itself is counted, and nothing is signalled.
	mgr, sw = setup("exit", func(_ context.Context, m *enterSignalProbeManager) error {
		m.start(m.session, 77)
		m.end()
		return nil
	})
	if removed, err := enter(t.Context(), mgr, sw); err != nil || !removed || len(mgr.signalled) != 0 {
		t.Fatalf("normal exit removed=%t err=%v signalled=%v", removed, err, mgr.signalled)
	}

	// A launch the engine refused counts nothing and keeps nothing open.
	mgr, sw = setup("exit", func(context.Context, *enterSignalProbeManager) error {
		return errors.New("no such command")
	})
	if removed, err := enter(t.Context(), mgr, sw); err == nil || removed {
		t.Fatalf("a refused launch removed=%t err=%v", removed, err)
	}
	if r := record(); len(r.Sessions) != 0 || r.Ephemeral.Runs != 0 {
		t.Fatalf("after a refused launch: %+v", r)
	}

	// A record full of running sessions refuses an ephemeral box's session,
	// and runs a normal box's uncounted; once they are gone, it admits.
	for _, policy := range []string{"exit", ""} {
		mgr, sw = setup(policy, func(context.Context, *enterSignalProbeManager) error { return nil })
		dir, _ := machineDir(t.Context())
		key := containermanager.BoxKey{Manager: "podman", ID: "term-id"}
		full := record()
		for pid := 1000; pid < 1256; pid++ {
			token := rand.Text()
			if err := full.Admit(token, time.Now()); err != nil {
				t.Fatal(err)
			}
			mgr.start(token, pid)
		}
		if err := hoststate.Save(dir, key, full); err != nil {
			t.Fatal(err)
		}
		_, err := enter(t.Context(), mgr, sw)
		if policy != "" && (err == nil || mgr.entered) {
			t.Fatalf("a full ephemeral box ran the session: %v", err)
		}
		if policy == "" && (err != nil || !mgr.entered || len(mgr.addEnv) != 0) {
			t.Fatalf("a full normal box: err=%v entered=%t env=%q", err, mgr.entered, mgr.addEnv)
		}
		mgr.alive = map[int]uint64{}
		mgr.entered = false
		if _, err := enter(t.Context(), mgr, sw); err != nil || !mgr.entered || mgr.session == "" {
			t.Fatalf("after the sessions went: err=%v entered=%t", err, mgr.entered)
		}
	}

	// Without the user daemon a due box waits for it.
	t.Setenv("HOME", t.TempDir())
	if passAfterSession(t.Context(), "term", containermanager.BoxKey{Manager: "podman", ID: "term-id"}, true) {
		t.Fatal("a box was reported removed with no user daemon")
	}
}
EOF
overlay_probe 'enter ephemeral signal' pkg/commands zz_enter_signal_probe_test.go TestEnterEphemeralSignalProbe

cat > "$tmp/zz_assemble_userns_probe_test.go" <<'EOF'
package commands

import (
	"testing"

	"github.com/reynard-linux/otter/pkg/config"
	"github.com/reynard-linux/otter/pkg/manifest"
)

func TestAssembleUsernsNoLimitOverrideProbe(t *testing.T) {
	ac := &AssembleCommand{cfg: &config.Values{DefaultUsernsNoLimit: true}}
	gpu := "none"
	off := false
	on := true
	base := manifest.Item{
		Name:      "box",
		Image:     "alpine",
		ForcePull: &off,
		Hardware:  manifest.Hardware{GPU: &gpu},
		Isolation: manifest.Isolation{
			Netns: &off, IPC: &off, Process: &off, Devsys: &off,
			Groups: &off, All: &off, HostFs: &off, Tmpfs: &off,
		},
	}

	if got := ac.itemCreateOptions(base, false, false).NoUsernsLimit; !got {
		t.Fatalf("unset isolation.userns-nolimit with DefaultUsernsNoLimit=true: got %v, want true", got)
	}

	explicitOff := base
	explicitOff.Isolation.UsernsNoLimit = &off
	if got := ac.itemCreateOptions(explicitOff, false, false).NoUsernsLimit; got {
		t.Fatalf("explicit isolation.userns-nolimit=false with DefaultUsernsNoLimit=true: got %v, want false", got)
	}

	ac.cfg.DefaultUsernsNoLimit = false
	explicitOn := base
	explicitOn.Isolation.UsernsNoLimit = &on
	if got := ac.itemCreateOptions(explicitOn, false, false).NoUsernsLimit; !got {
		t.Fatalf("explicit isolation.userns-nolimit=true with DefaultUsernsNoLimit=false: got %v, want true", got)
	}
}
EOF
overlay_probe 'assemble userns-nolimit override' pkg/commands zz_assemble_userns_probe_test.go TestAssembleUsernsNoLimitOverrideProbe

cat > "$tmp/zz_daemon_endpoint_probe_test.go" <<'EOF'
package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A daemon claims its folder once; a second gets the first's PID. A long
// home still binds and dials; hellos from different builds are refused;
// closing clears the address so the next daemon can start.
func TestDaemonEndpointProbe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), strings.Repeat("a-long-home-folder/", 10))
	if len(filepath.Join(dir, socketFile)) <= 108 {
		t.Fatalf("the path is too short to test: %d", len(dir))
	}
	first, err := Listen(dir, "build-a", false)
	if err != nil {
		t.Fatal(err)
	}
	var running *RunningError
	if _, err := Listen(dir, "build-a", false); !errors.As(err, &running) || running.PID != os.Getpid() {
		t.Fatalf("a second daemon: %v", err)
	}
	if address, err := Published(dir); err != nil || address.BuildID != "build-a" || address.PID != os.Getpid() {
		t.Fatalf("published %+v, %v", address, err)
	}

	served := make(chan error, 4)
	go func() {
		for {
			raw, uid, err := first.Accept()
			if err != nil {
				return
			}
			if uid != os.Getuid() {
				served <- errors.New("wrong peer UID")
			}
			c := NewConn(raw, MaxRequest)
			err = Greet(c, "build-a", KindUser)
			if err == nil {
				_, err = c.Receive()
			}
			served <- err
			_ = c.Close()
		}
	}()

	c, err := Open(t.Context(), dir, "build-a", KindUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send(map[string]string{"type": strings.Repeat("x", MaxRequest+10)}); err != nil {
		t.Fatal(err)
	}
	if err := <-served; !errors.Is(err, ErrTooLong) {
		t.Fatalf("an oversize request: %v", err)
	}
	_ = c.Close()

	var daemonErr *Error
	if _, err := Open(t.Context(), dir, "build-b", KindUser); !errors.As(err, &daemonErr) || daemonErr.StatusCode != CodeOutdated {
		t.Fatalf("another build: %v", err)
	}
	if err := <-served; err == nil || !strings.Contains(err.Error(), "another build") {
		t.Fatalf("the daemon's side of another build: %v", err)
	}

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Published(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the address outlived its daemon: %v", err)
	}
	if _, err := Open(t.Context(), dir, "build-a", KindUser); !errors.As(err, &daemonErr) || daemonErr.StatusCode != CodeUnavailable {
		t.Fatalf("no daemon: %v", err)
	}
	second, err := Listen(dir, "build-a", false)
	if err != nil {
		t.Fatalf("a daemon after the first closed: %v", err)
	}
	_ = second.Close()
}

// The executable watch fires once the file changes, not before.
func TestDaemonWatchExecutableProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "otter")
	if err := os.WriteFile(path, []byte("one"), 0o755); err != nil {
		t.Fatal(err)
	}
	replaced, err := WatchExecutable(t.Context(), path, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-replaced:
		t.Fatal("fired for an unchanged file")
	case <-time.After(100 * time.Millisecond):
	}
	next := path + ".new"
	if err := os.WriteFile(next, []byte("two"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
	select {
	case <-replaced:
	case <-time.After(2 * time.Second):
		t.Fatal("a replaced executable went unnoticed")
	}
	if id, err := BuildID(); err != nil || len(id) != 64 {
		t.Fatalf("build ID %q, %v", id, err)
	}
}

// A daemon that refuses a client and closes at once is heard, however
// soon it closes: the client reads why even when its hello can't be sent.
func TestDaemonRefusalProbe(t *testing.T) {
	dir := t.TempDir()
	endpoint, err := Listen(dir, "build", false)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	go func() {
		for {
			raw, _, err := endpoint.Accept()
			if err != nil {
				return
			}
			c := NewConn(raw, MaxRequest)
			_ = c.Send(Reply{Type: TypeError, Errors: []Error{{StatusCode: CodeRefused, Detail: "not yours"}}})
			_ = c.Close()
		}
	}()
	for i := range 300 {
		var daemonErr *Error
		if _, err := Open(t.Context(), dir, "build", KindUser); !errors.As(err, &daemonErr) ||
			daemonErr.StatusCode != CodeRefused {
			t.Fatalf("try %d: %v", i, err)
		}
	}
}

// TypeOf reads a leading type field alone, and any other line in full.
func TestDaemonTypeOfProbe(t *testing.T) {
	for line, want := range map[string]string{
		`{"type":"snapshot","results":[{"name":"a"}]}`: "snapshot",
		`{"results":[],"type":"change"}`:               "change",
		`{"type":7}`:                                   "",
		`[]`:                                           "",
		``:                                             "",
	} {
		if got := TypeOf([]byte(line)); got != want {
			t.Errorf("TypeOf(%s) = %q, want %q", line, got, want)
		}
	}
}
EOF
overlay_probe 'daemon endpoint' pkg/daemon zz_daemon_endpoint_probe_test.go 'TestDaemon(Endpoint|WatchExecutable|Refusal|TypeOf)Probe'

cat > "$tmp/zz_daemon_store_probe_test.go" <<'EOF'
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"
	"time"
)

// apply applies an update to a client's state, as a client does.
func apply(state map[Key]Row, u Update) map[Key]Row {
	if u.Type == TypeSnapshot {
		state = map[Key]Row{}
	}
	for _, row := range u.Results {
		state[row.Key()] = row
	}
	for _, key := range u.Removed {
		delete(state, key)
	}
	return state
}

// roundTrip sends an update through JSON, as the socket does.
func roundTrip(t *testing.T, u Update) Update {
	t.Helper()
	data, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	var back Update
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	return back
}

// Replaying every change over the first snapshot gives what a fresh
// snapshot shows, with 1,000 boxes over two scopes and random edits.
func TestDaemonStoreReplayProbe(t *testing.T) {
	store := NewStore()
	sub := store.Subscribe(nil)
	defer sub.Close()
	random := rand.New(rand.NewPCG(1, 2))
	scopes := []Scope{{Manager: "podman", State: ScopeReady}, {Manager: "docker", State: ScopeReady}}
	rowOf := func(i int, state string) Row {
		scope := scopes[i%2]
		return Row{ID: fmt.Sprintf("%064d", i), Name: fmt.Sprintf("box-%d", i), State: state, Image: "alpine",
			Manager: scope.Manager, Ephemeral: json.RawMessage("null")}
	}
	var full [2][]Row
	for i := range 1000 {
		full[i%2] = append(full[i%2], rowOf(i, "running"))
	}
	store.SetScope(scopes[0], nil, full[0])
	store.SetScope(scopes[1], nil, full[1])

	var state map[Key]Row
	drain := func() {
		for {
			ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
			u, err := sub.Next(ctx)
			cancel()
			if err != nil {
				return
			}
			state = apply(state, roundTrip(t, u))
		}
	}
	drain()
	for range 2000 {
		i := random.IntN(1200)
		switch random.IntN(6) {
		case 0:
			store.DeleteRow(rowOf(i, "").Key())
		case 3:
			store.SetRow(rowOf(i, "running"))
		case 1:
			store.SetRow(rowOf(i, "stopped"))
		case 2:
			row := rowOf(i, "running")
			row.Ephemeral = json.RawMessage(`{"policy":"exit"}`)
			store.SetRow(row)
		default:
			// A reread of a scope with a few boxes gone.
			scope := scopes[random.IntN(2)]
			var rows []Row
			for _, row := range store.Rows(nil) {
				if row.Manager == scope.Manager && random.IntN(200) != 0 {
					rows = append(rows, row)
				}
			}
			store.SetScope(scope, nil, rows)
		}
		if random.IntN(10) == 0 {
			drain()
		}
	}
	drain()
	want := apply(nil, roundTrip(t, Update{Type: TypeSnapshot, Results: store.Rows(nil)}))
	if !reflect.DeepEqual(state, want) {
		t.Fatalf("replayed %d rows, a fresh snapshot has %d", len(state), len(want))
	}
	if len(want) < 300 {
		t.Fatalf("too few rows left to mean anything: %d", len(want))
	}
}

// A subscriber that falls behind gets a snapshot in place of its backlog;
// a reread that changes nothing emits nothing; a failing scope keeps its
// rows and says so once.
func TestDaemonStoreSubscriberProbe(t *testing.T) {
	store := NewStore()
	scope := Scope{Manager: "podman", State: ScopeReady}
	row := Row{ID: "a", Name: "a", Manager: "podman", State: "running"}
	store.SetScope(scope, nil, []Row{row})
	sub := store.Subscribe(nil)
	if u, _ := sub.Next(t.Context()); u.Type != TypeSnapshot || len(u.Results) != 1 {
		t.Fatalf("first update %+v", u)
	}
	if u := store.SetScope(scope, nil, []Row{row}); !u.empty() {
		t.Fatalf("an unchanged reread emitted %+v", u)
	}
	for i := range queueSize + 5 {
		store.SetRow(Row{ID: fmt.Sprint(i), Manager: "podman"})
	}
	if len(sub.queue) > queueSize {
		t.Fatalf("queue grew to %d", len(sub.queue))
	}
	if u, _ := sub.Next(t.Context()); u.Type != TypeSnapshot || len(u.Results) != queueSize+6 {
		t.Fatalf("a slow subscriber got %s with %d rows", u.Type, len(u.Results))
	}
	failed := Scope{Manager: "podman", State: ScopeFailed}
	err := &Error{Manager: "podman", StatusCode: "engine_not_running", Detail: "down"}
	if u := store.SetScope(failed, err, nil); len(u.Scopes) != 1 || len(u.Errors) != 1 || len(u.Removed) != 0 {
		t.Fatalf("a failing scope: %+v", u)
	}
	if u := store.SetScope(failed, err, nil); !u.empty() {
		t.Fatalf("the same failure again: %+v", u)
	}
	if _, ok := store.Row(row.Key()); !ok {
		t.Fatal("a failing scope lost its rows")
	}
	// A reread without a box removes it, and only that scope's boxes.
	other := Row{ID: "b", Manager: "docker"}
	store.SetRow(other)
	if u := store.SetScope(scope, nil, []Row{}); len(u.Removed) != queueSize+6 || len(store.Rows(nil)) != 1 {
		t.Fatalf("a reread without its boxes: removed %d, left %d", len(u.Removed), len(store.Rows(nil)))
	}
	data, _ := json.Marshal(Update{Type: TypeChange})
	if string(data) != `{"type":"change","results":[],"removed":[],"errors":[],"scopes":[]}` {
		t.Fatalf("an empty change: %s", data)
	}
}

// A subscriber that keeps only its own rows replays to its own part of a
// fresh snapshot, and never sees another owner's row, added, changed or
// removed; scopes reach it all the same.
func TestDaemonStoreFilterProbe(t *testing.T) {
	store := NewStore()
	mine := func(row Row) bool { return row.OwnerUID == "1000" }
	sub := store.Subscribe(mine)
	defer sub.Close()
	random := rand.New(rand.NewPCG(3, 4))
	scope := Scope{Manager: "podman", Rootful: true, State: ScopeReady}
	rowOf := func(i int, state string) Row {
		return Row{ID: fmt.Sprintf("%064d", i), Name: fmt.Sprintf("box-%d", i), State: state, Manager: "podman",
			Rootful: true, Ephemeral: json.RawMessage("null"), OwnerUID: fmt.Sprint(1000 + i%2),
			CreationToken: fmt.Sprint("token-", i)}
	}
	var state map[Key]Row
	removedOthers, scopes := 0, 0
	drain := func() {
		for {
			ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
			u, err := sub.Next(ctx)
			cancel()
			if err != nil {
				return
			}
			u = roundTrip(t, u)
			scopes += len(u.Scopes)
			for _, row := range u.Results {
				if !mine(row) {
					t.Fatalf("another owner's row reached the subscriber: %+v", row)
				}
			}
			for _, key := range u.Removed {
				if i, _ := strconv.Atoi(key.ID); i%2 == 1 {
					removedOthers++
				}
			}
			state = apply(state, u)
		}
	}
	store.SetScope(scope, nil, []Row{rowOf(0, "running"), rowOf(1, "running")})
	drain()
	for range 1000 {
		i := random.IntN(100)
		switch random.IntN(4) {
		case 0:
			store.DeleteRow(rowOf(i, "").Key())
		case 1:
			store.SetRow(rowOf(i, "stopped"))
		case 2:
			store.SetRow(rowOf(i, "running"))
		default:
			var rows []Row
			for _, row := range store.Rows(nil) {
				if random.IntN(10) != 0 {
					rows = append(rows, row)
				}
			}
			store.SetScope(scope, nil, rows)
		}
		if random.IntN(5) == 0 {
			drain()
		}
	}
	store.SetScope(Scope{Manager: "podman", Rootful: true, State: ScopeFailed}, &Error{StatusCode: "x", Detail: "y"}, nil)
	drain()
	if removedOthers != 0 {
		t.Fatalf("%d removals of another owner's rows reached the subscriber", removedOthers)
	}
	if scopes < 2 {
		t.Fatalf("the subscriber heard %d scope changes", scopes)
	}
	want := map[Key]Row{}
	for _, row := range store.Rows(nil) {
		if mine(row) {
			want[row.Key()] = row
		}
	}
	if !reflect.DeepEqual(state, want) || len(want) == 0 {
		t.Fatalf("replayed %d rows, the owner has %d", len(state), len(want))
	}
}
EOF
overlay_probe 'daemon store' pkg/daemon zz_daemon_store_probe_test.go 'TestDaemonStore(Replay|Subscriber|Filter)Probe'

cat > "$tmp/zz_daemon_events_probe_test.go" <<'EOF'
package providers

import "testing"

// Each engine's event names its box its own way; events about no box name
// none.
func TestEventBoxIDProbe(t *testing.T) {
	for line, want := range map[string]string{
		`{"ID":"1da1","Image":"alpine","Name":"b","Status":"remove","Type":"container"}`:                                 "1da1",
		`{"Type":"container","Action":"destroy","Actor":{"ID":"acde","Attributes":{"name":"b"}},"scope":"local"}`:       "acde",
		`{"ID":"","Namespace":"default","Topic":"/containers/create","Event":"{\"id\":\"ae15\",\"image\":\"alpine\"}"}`: "ae15",
		`{"ID":"","Namespace":"default","Topic":"/tasks/start","Event":"{\"container_id\":\"ae15\",\"pid\":7}"}`:        "ae15",
		`{"ID":"","Namespace":"default","Topic":"/snapshot/remove","Event":"{\"key\":\"/tmp/x\"}"}`:                     "",
		`{"ID":"","Topic":"/containers/delete","Event":"not json"}`:                                                     "",
		`not json`: "",
	} {
		if got := EventBoxID([]byte(line)); got != want {
			t.Errorf("%s: %q, want %q", line, got, want)
		}
	}
}
EOF
overlay_probe 'engine events' pkg/containermanager/providers zz_daemon_events_probe_test.go TestEventBoxIDProbe

cat > "$tmp/zz_daemon_server_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/ephemeral"
	"github.com/reynard-linux/otter/pkg/hoststate"
)

// daemonProbeManager is an engine whose boxes and events the probe sets.
type daemonProbeManager struct {
	containermanager.ContainerManager
	name   string
	mu     sync.Mutex
	boxes  map[string]containermanager.Container
	listErr error
	lists  int
	events chan string
	// streamErr ends the event stream.
	streamErr chan error
	// stopped and removed are the boxes Stop and Remove were given.
	stopped, removed []string
	// afterRemove runs once Remove has removed a box, as its event would.
	afterRemove func(id string)
}

func newDaemonProbeManager(name string) *daemonProbeManager {
	return &daemonProbeManager{name: name, boxes: map[string]containermanager.Container{},
		events: make(chan string, 8), streamErr: make(chan error, 1)}
}

func (m *daemonProbeManager) Name() string                             { return m.name }
func (m *daemonProbeManager) IsSetupDone(context.Context, string) bool { return true }

func (m *daemonProbeManager) add(id, status string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.boxes[id] = containermanager.Container{ID: id, Name: "box-" + id, Status: status, Image: "alpine",
		Labels: map[string]string{"otter.managed_container": "1"}}
}

// own gives a box the owner and creation-token labels otter sets.
func (m *daemonProbeManager) own(id, owner, token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.boxes[id].Labels[containermanager.LabelOwnerUID] = owner
	m.boxes[id].Labels[containermanager.LabelCreationToken] = token
}

// InspectContainer reads a box by ID, or by a prefix of it, as engines do.
func (m *daemonProbeManager) InspectContainer(_ context.Context, id string) (*containermanager.InspectResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.boxes[id]
	for full, box := range m.boxes {
		if !ok && id != "" && strings.HasPrefix(full, id) {
			c, ok = box, true
		}
	}
	if !ok {
		return nil, containermanager.ErrContainerNotFound
	}
	return &containermanager.InspectResult{ContainerID: c.ID, ContainerStatus: c.Status, ContainerCustomHomeSource: "/home/x",
		OwnerUID: c.Labels[containermanager.LabelOwnerUID], CreationToken: c.Labels[containermanager.LabelCreationToken]}, nil
}

func (m *daemonProbeManager) SessionProbe(_ context.Context, _ string, pids []int) (string, map[int]uint64, error) {
	alive := map[int]uint64{}
	for _, pid := range pids {
		alive[pid] = 7
	}
	return "probe-boot", alive, nil
}

func (m *daemonProbeManager) Stop(_ context.Context, names []string, _ bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = append(m.stopped, names...)
	return nil
}

func (m *daemonProbeManager) Remove(_ context.Context, id string, _ containermanager.RmOptions) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removed = append(m.removed, id)
	delete(m.boxes, id)
	if m.afterRemove != nil {
		m.afterRemove(id)
	}
	return nil
}

func (m *daemonProbeManager) ListContainers(context.Context) ([]containermanager.Container, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lists++
	if m.listErr != nil {
		return nil, m.listErr
	}
	var out []containermanager.Container
	for _, c := range m.boxes {
		out = append(out, c)
	}
	return out, nil
}

func (m *daemonProbeManager) ListByID(_ context.Context, ids []string) ([]containermanager.Container, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []containermanager.Container
	for _, id := range ids {
		if c, ok := m.boxes[id]; ok {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *daemonProbeManager) Events(ctx context.Context, seen func(string)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-m.streamErr:
			return err
		case id := <-m.events:
			seen(id)
		}
	}
}

func (m *daemonProbeManager) listCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lists
}

// startProbeDaemon runs a user daemon over managers in a scratch home, with
// no system daemon.
func startProbeDaemon(t *testing.T, managers ...*daemonProbeManager) (context.CancelFunc, chan error) {
	t.Helper()
	return startProbeDaemonWith(t, filepath.Join(t.TempDir(), "no-system-daemon"), managers...)
}

// startProbeDaemonWith runs a user daemon over managers in a scratch home,
// following the system daemon in systemDir.
func startProbeDaemonWith(t *testing.T, systemDir string, managers ...*daemonProbeManager) (context.CancelFunc, chan error) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	byName := map[string]*daemonProbeManager{}
	var installed []string
	for _, m := range managers {
		byName[m.name] = m
		installed = append(installed, m.name)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- RunUserDaemon(ctx, UserDaemonOptions{
			Installed: installed,
			Build: func(name string, _ bool, _ string) (containermanager.ContainerManager, error) {
				return byName[name], nil
			},
			SystemDir: systemDir,
			Log:       os.Stderr,
		})
	}()
	return cancel, done
}

// until retries check for a few seconds.
func until(t *testing.T, what string, check func() bool) {
	t.Helper()
	for range 100 {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// The user daemon serves a ready scope beside a failed one, streams a box
// an event names, rereads a scope whose stream dropped, refuses a second
// daemon, and clears its address when it stops.
// A daemon started before the account's first login, with no runtime
// folder in its environment, gives its engines the folder once it exists.
func TestUserDaemonRuntimeDirProbe(t *testing.T) {
	dir := "/run/user/" + itoa(os.Getuid())
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Skip("no runtime folder on this host")
	}
	t.Setenv("XDG_RUNTIME_DIR", "")
	if err := os.Unsetenv("XDG_RUNTIME_DIR"); err != nil {
		t.Fatal(err)
	}
	podman := newDaemonProbeManager("podman")
	cancel, done := startProbeDaemon(t, podman)
	defer func() { cancel(); <-done }()
	until(t, "the runtime folder", func() bool { return os.Getenv("XDG_RUNTIME_DIR") == dir })
}

func TestUserDaemonProbe(t *testing.T) {
	systemDaemonDir = t.TempDir()
	t.Cleanup(func() { systemDaemonDir = daemon.SystemDir })
	podman, docker := newDaemonProbeManager("podman"), newDaemonProbeManager("docker")
	podman.add("aaa", "Up 2 minutes")
	docker.listErr = errors.New("Cannot connect to the Docker daemon at unix:///run/user/1000/docker.sock")
	cancel, done := startProbeDaemon(t, podman, docker)
	defer cancel()

	var status daemon.Status
	until(t, "a degraded status", func() bool {
		var err error
		status, err = daemonStatus(t.Context())
		return err == nil && status.State == daemon.StateDegraded
	})
	// Without a system daemon the rootful scopes fail; the user daemon's
	// own are its rootless ones.
	if len(status.Scopes) != 4 || len(status.Errors) != 3 || status.Errors[0].StatusCode != StatusCodeEngineNotRunning ||
		status.Errors[0].Manager != "docker" || *status.Errors[0].Rootful ||
		status.Errors[1].StatusCode != StatusCodeSystemDaemonUnavailable || !*status.Errors[1].Rootful ||
		len(status.Daemons) != 2 || status.Daemons[0].State != daemon.StateDegraded ||
		status.Daemons[1] != (daemon.Instance{Kind: daemon.KindSystem, State: daemon.StateStopped}) {
		t.Fatalf("status %+v", status)
	}
	pass, err := openUserDaemon(t.Context(), daemon.RequestRunPass)
	if err != nil {
		t.Fatal(err)
	}
	line, err := pass.Receive()
	_ = pass.Close()
	var reply passReply
	if err != nil || json.Unmarshal(line, &reply) != nil || reply.Type != daemon.TypeOK || len(reply.Results) != 0 ||
		len(reply.Errors) != 3 || !strings.Contains(string(line), `"manager":"docker","rootful":false,"status_code":"engine_not_running"`) {
		t.Fatalf("run_pass: %s %v", line, err)
	}
	if err := RunUserDaemon(t.Context(), UserDaemonOptions{Installed: []string{"podman"},
		Build: func(string, bool, string) (containermanager.ContainerManager, error) { return podman, nil },
	}); err == nil ||
		err.Error() != "the user daemon is already running (PID "+itoa(os.Getpid())+")" {
		t.Fatalf("a second daemon: %v", err)
	}

	c, err := openUserDaemon(t.Context(), daemon.RequestSubscribe)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	next := func() daemon.Update {
		t.Helper()
		// Only an event or a lost stream may bring it, not the periodic reread.
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		line, err := c.Receive()
		if err != nil {
			t.Fatal(err)
		}
		var u daemon.Update
		if err := json.Unmarshal(line, &u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	if snap := next(); snap.Type != daemon.TypeSnapshot || len(snap.Results) != 1 || snap.Results[0].Name != "box-aaa" {
		t.Fatalf("snapshot %+v", snap)
	}
	podman.add("bbb", "Created")
	podman.events <- "bbb"
	if u := next(); len(u.Results) != 1 || u.Results[0].ID != "bbb" || u.Results[0].State != containermanager.StateCreated {
		t.Fatalf("after an event: %+v", u)
	}
	podman.mu.Lock()
	delete(podman.boxes, "aaa")
	podman.mu.Unlock()
	lists := podman.listCount()
	podman.streamErr <- errors.New("podman closed its event stream")
	if u := next(); len(u.Removed) != 1 || u.Removed[0].ID != "aaa" || podman.listCount() <= lists {
		t.Fatalf("after a lost stream: %+v", u)
	}

	dir, _ := hoststate.DirFor(os.Getenv("HOME"))
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("stopping: %v", err)
	}
	if _, err := daemon.Published(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the address outlived the daemon: %v", err)
	}
	stopped, err := daemonStatus(t.Context())
	if err != nil || stopped.State != daemon.StateStopped || len(stopped.Daemons) != 2 ||
		stopped.Daemons[1] != (daemon.Instance{Kind: daemon.KindSystem, State: daemon.StateStopped}) {
		t.Fatalf("status with both daemons stopped: %+v %v", stopped, err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// A daemon none of whose engines can be read exits, saying why; a client
// of another account is refused.
func TestUserDaemonFailsProbe(t *testing.T) {
	docker := newDaemonProbeManager("docker")
	docker.listErr = errors.New("Cannot connect to the Docker daemon")
	_, done := startProbeDaemon(t, docker)
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, err) || !contains(err.Error(), "no engine could be read: docker: Cannot connect") {
			t.Fatalf("every scope failed: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("a daemon with no readable engine kept running")
	}

	dir := t.TempDir()
	endpoint, err := daemon.Listen(dir, "build", false)
	if err != nil {
		t.Fatal(err)
	}
	defer endpoint.Close()
	d := &userDaemon{daemonCore: daemonCore{kind: daemon.KindUser, buildID: "build", store: daemon.NewStore(), log: os.Stderr},
		uid: os.Getuid() + 1}
	go d.accept(t.Context(), endpoint, d.serve)
	var daemonErr *daemon.Error
	if _, err := daemon.Open(t.Context(), dir, "build", daemon.KindUser); !errors.As(err, &daemonErr) ||
		daemonErr.StatusCode != daemon.CodeRefused {
		t.Fatalf("another account: %v", err)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// startSystemDaemon runs a system daemon over managers on a scratch
// folder, as this account: only RunSystemDaemon insists on root.
func startSystemDaemon(t *testing.T, managers ...*daemonProbeManager) (*systemDaemon, string) {
	t.Helper()
	byName := map[string]*daemonProbeManager{}
	var installed []string
	for _, m := range managers {
		byName[m.name] = m
		installed = append(installed, m.name)
	}
	dir := filepath.Join(t.TempDir(), "run-otter")
	d, err := newSystemDaemon(SystemDaemonOptions{
		Dir: dir, Installed: installed, Log: os.Stderr,
		Build: func(name string, root bool, _ string) (containermanager.ContainerManager, error) {
			if !root {
				t.Errorf("the system daemon built a rootless %s", name)
			}
			return byName[name], nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- d.serveScopes(ctx, dir, true, d.serve) }()
	stopped := false
	stop := func() {
		if !stopped {
			cancel()
			<-done
			stopped = true
		}
	}
	t.Cleanup(stop)
	systemStops[d] = stop
	return d, dir
}

// systemStops stop the probes' system daemons.
var systemStops = map[*systemDaemon]func(){}

// The system daemon refuses to run but as root; it opens its socket to
// every account and streams each account only the rootful boxes it owns,
// with their owner and creation token.
func TestSystemDaemonProbe(t *testing.T) {
	if os.Geteuid() != 0 {
		if err := RunSystemDaemon(t.Context(), SystemDaemonOptions{}); !errors.Is(err, errSystemNeedsRoot) {
			t.Fatalf("as an account: %v", err)
		}
	}
	if ownedBy(0) != nil {
		t.Fatal("root does not own every box")
	}
	me := itoa(os.Getuid())
	podman := newDaemonProbeManager("podman")
	podman.add("mine", "Up 2 minutes")
	podman.own("mine", me, "token-mine")
	podman.add("theirs", "Up 2 minutes")
	podman.own("theirs", "4242", "token-theirs")
	_, dir := startSystemDaemon(t, podman)

	var c *daemon.Conn
	until(t, "the system daemon", func() bool {
		var err error
		c, err = daemon.Open(t.Context(), dir, mustBuildID(t), daemon.KindSystem)
		return err == nil
	})
	defer c.Close()
	for path, want := range map[string]os.FileMode{dir: 0o755, filepath.Join(dir, "daemon.sock"): 0o666} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Fatalf("%s: %v %v, want %v", path, info.Mode(), err, want)
		}
	}
	if err := c.Send(daemon.Request{Type: daemon.RequestSubscribe}); err != nil {
		t.Fatal(err)
	}
	next := func() daemon.Update {
		t.Helper()
		_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
		line, err := c.Receive()
		if err != nil {
			t.Fatal(err)
		}
		var u daemon.Update
		if err := json.Unmarshal(line, &u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	snap := next()
	for snap.Type == daemon.TypeSnapshot && len(snap.Scopes) == 1 && snap.Scopes[0].State == daemon.ScopeStarting {
		snap = next()
	}
	if len(snap.Results) != 1 || snap.Results[0].ID != "mine" || !snap.Results[0].Rootful ||
		snap.Results[0].OwnerUID != me || snap.Results[0].CreationToken != "token-mine" {
		t.Fatalf("first rows %+v", snap)
	}
	podman.add("theirs2", "Created")
	podman.own("theirs2", "4242", "t")
	podman.events <- "theirs2"
	podman.add("mine2", "Created")
	podman.own("mine2", me, "t")
	podman.events <- "mine2"
	if u := next(); len(u.Results) != 1 || u.Results[0].ID != "mine2" || len(u.Removed) != 0 {
		t.Fatalf("after two new boxes: %+v", u)
	}
	podman.mu.Lock()
	delete(podman.boxes, "theirs")
	delete(podman.boxes, "mine")
	podman.mu.Unlock()
	podman.events <- "theirs"
	podman.events <- "mine"
	if u := next(); len(u.Results) != 0 || len(u.Removed) != 1 || u.Removed[0].ID != "mine" {
		t.Fatalf("after two boxes went: %+v", u)
	}
}

// askSystem makes one box request of the system daemon in dir.
func askSystem(t *testing.T, dir string, req daemon.Request) daemon.BoxReply {
	t.Helper()
	var c *daemon.Conn
	until(t, "the system daemon", func() bool {
		var err error
		c, err = daemon.Open(t.Context(), dir, mustBuildID(t), daemon.KindSystem)
		return err == nil
	})
	defer c.Close()
	if err := c.Send(req); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := c.Receive()
	if err != nil {
		t.Fatal(err)
	}
	var reply daemon.BoxReply
	if err := json.Unmarshal(line, &reply); err != nil {
		t.Fatal(err)
	}
	return reply
}

// The system daemon serves an account's box requests on its own boxes
// only, by full ID, and stops or removes a box only with its creation
// token: a box of another account, a stale token or a box replaced under
// the same name is never touched. Root may act on any box.
func TestSystemDaemonRequestsProbe(t *testing.T) {
	me := itoa(os.Getuid())
	mine, theirs := strings.Repeat("a", 64), strings.Repeat("b", 64)
	podman := newDaemonProbeManager("podman")
	podman.add(mine, "Up 2 minutes")
	podman.own(mine, me, "token-a")
	podman.add(theirs, "Up 2 minutes")
	podman.own(theirs, "4242", "token-b")
	d, dir := startSystemDaemon(t, podman)
	refusedWith := func(what string, reply daemon.BoxReply, detail string) {
		t.Helper()
		if reply.Type != daemon.TypeError || len(reply.Errors) != 1 || reply.Errors[0].StatusCode != daemon.CodeRefused ||
			!strings.Contains(reply.Errors[0].Detail, detail) {
			t.Errorf("%s: %+v, want refused: %s", what, reply, detail)
		}
	}
	ok := func(what string, reply daemon.BoxReply) daemon.BoxReply {
		t.Helper()
		if reply.Type != daemon.TypeOK {
			t.Errorf("%s: %+v", what, reply)
		}
		return reply
	}

	box := ok("inspect", askSystem(t, dir, daemon.Request{Type: daemon.RequestInspect, Manager: "podman", ID: mine})).Box
	if box == nil || box.ID != mine || box.State != containermanager.StateRunning || box.CreationToken != "token-a" ||
		box.CustomHome != "/home/x" {
		t.Errorf("inspect: %+v", box)
	}
	probe := ok("probe", askSystem(t, dir, daemon.Request{Type: daemon.RequestProbeSessions, Manager: "podman", ID: mine,
		PIDs: []int{5}}))
	if probe.BootID != "probe-boot" || probe.Alive[5] != 7 {
		t.Errorf("probe_sessions: %+v", probe)
	}
	for _, kind := range []string{daemon.RequestInspect, daemon.RequestProbeSessions, daemon.RequestStop, daemon.RequestRemove} {
		refusedWith(kind+" of another account's box",
			askSystem(t, dir, daemon.Request{Type: kind, Manager: "podman", ID: theirs, CreationToken: "token-b"}),
			"another account's")
		refusedWith(kind+" by a short ID",
			askSystem(t, dir, daemon.Request{Type: kind, Manager: "podman", ID: mine[:12], CreationToken: "token-a"}),
			"no box has the ID")
	}
	refusedWith("an unknown engine", askSystem(t, dir, daemon.Request{Type: daemon.RequestStop, Manager: "lxc", ID: mine,
		CreationToken: "token-a"}), "no engine named")
	for _, kind := range []string{daemon.RequestStop, daemon.RequestRemove} {
		for _, token := range []string{"", "token-old"} {
			refusedWith(kind+" with token "+strconv.Quote(token),
				askSystem(t, dir, daemon.Request{Type: kind, Manager: "podman", ID: mine, CreationToken: token}),
				"creation token differs")
		}
	}
	// A box with no creation token can't be named by one.
	tokenless := strings.Repeat("d", 64)
	podman.add(tokenless, "Up 2 minutes")
	podman.own(tokenless, me, "")
	refusedWith("stop of a box without a token", askSystem(t, dir, daemon.Request{Type: daemon.RequestStop,
		Manager: "podman", ID: tokenless}), "creation token differs")
	if len(podman.stopped)+len(podman.removed) != 0 {
		t.Fatalf("refused requests touched boxes: stopped %v, removed %v", podman.stopped, podman.removed)
	}
	ok("stop", askSystem(t, dir, daemon.Request{Type: daemon.RequestStop, Manager: "podman", ID: mine, CreationToken: "token-a"}))
	if !slices.Equal(podman.stopped, []string{mine}) {
		t.Fatalf("stopped %v", podman.stopped)
	}

	// The box is replaced under its name: the old ID and token name nothing.
	podman.mu.Lock()
	delete(podman.boxes, mine)
	podman.mu.Unlock()
	replacement := strings.Repeat("c", 64)
	podman.add(replacement, "Up 1 second")
	podman.own(replacement, me, "token-c")
	refusedWith("remove of a replaced box", askSystem(t, dir, daemon.Request{Type: daemon.RequestRemove, Manager: "podman",
		ID: mine, CreationToken: "token-a"}), "no box has the ID")
	refusedWith("remove of the replacement with the old token", askSystem(t, dir, daemon.Request{
		Type: daemon.RequestRemove, Manager: "podman", ID: replacement, CreationToken: "token-a"}), "creation token differs")
	if len(podman.removed) != 0 {
		t.Fatalf("removed %v", podman.removed)
	}
	ok("remove", askSystem(t, dir, daemon.Request{Type: daemon.RequestRemove, Manager: "podman", ID: replacement,
		CreationToken: "token-c"}))
	// The removal's event takes the box's row before the log names it.
	podman.afterRemove = func(id string) { d.store.DeleteRow(daemon.Key{Manager: "podman", Rootful: true, ID: id}) }
	var log bytes.Buffer
	d.log = &log
	if r := d.boxRequest(t.Context(), daemon.Request{Type: daemon.RequestRemove, Manager: "podman", ID: theirs,
		CreationToken: "token-b"}, 0); r.Type != daemon.TypeOK {
		t.Fatalf("root's remove: %+v", r)
	}
	if log.String() != "removed box-"+theirs+" (podman) for UID 0\n" {
		t.Errorf("the log: %q", log.String())
	}
	if !slices.Equal(podman.removed, []string{replacement, theirs}) {
		t.Fatalf("removed %v", podman.removed)
	}
}

// The user daemon follows the account's rootful boxes through the system
// daemon, with their ephemeral state from the account's records, and
// without their owner and token. A pass stops and removes a due one
// through the system daemon and cleans up its host record. Losing the
// system daemon fails only the rootful scopes, which recover with it.
func TestUserDaemonRootfulProbe(t *testing.T) {
	me := itoa(os.Getuid())
	tokenE, tokenF := strings.Repeat("E", 26), strings.Repeat("F", 26)
	due, kept := strings.Repeat("e", 64), strings.Repeat("f", 64)
	rootful := newDaemonProbeManager("podman")
	rootful.add(due, "Up 2 minutes")
	rootful.own(due, me, tokenE)
	rootful.add(kept, "Up 2 minutes")
	rootful.own(kept, me, tokenF)
	system, systemDir := startSystemDaemon(t, rootful)
	rootless := newDaemonProbeManager("podman")
	rootless.add("aaa", "Up 2 minutes")
	cancel, done := startProbeDaemonWith(t, systemDir, rootless)
	defer cancel()

	scopeState := func(rootfulScope bool) (string, string) {
		status, err := daemonStatus(t.Context())
		if err != nil {
			return "", ""
		}
		for _, scope := range status.Scopes {
			if scope.Rootful == rootfulScope {
				return scope.State, status.Daemons[1].State
			}
		}
		return "", ""
	}
	until(t, "the rootful scope", func() bool { state, _ := scopeState(true); return state == daemon.ScopeReady })

	c, err := openUserDaemon(t.Context(), daemon.RequestSubscribe)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err := c.Receive()
	_ = c.Close()
	var snap daemon.Update
	if err != nil || json.Unmarshal(line, &snap) != nil || len(snap.Results) != 3 || strings.Contains(string(line), "owner_uid") ||
		strings.Contains(string(line), tokenE) {
		t.Fatalf("snapshot %s %v", line, err)
	}

	// The box becomes ephemeral and due, with no engine event to say so:
	// the next pass reads its record.
	dir, _ := hoststate.DirFor(os.Getenv("HOME"))
	key := containermanager.BoxKey{Manager: "podman", Rootful: true, ID: due}
	state := ephemeral.NewState(ephemeral.Policy{Kind: ephemeral.KindExit}, time.Now(), "boot")
	state.Runs = 1
	if err := hoststate.Save(dir, key, hoststate.Record{CreationToken: tokenE, Ephemeral: state}); err != nil {
		t.Fatal(err)
	}
	// The other is due too, but locked.
	lockedKey := containermanager.BoxKey{Manager: "podman", Rootful: true, ID: kept}
	if err := hoststate.Save(dir, lockedKey, hoststate.Record{CreationToken: tokenF, Ephemeral: state, Locked: true}); err != nil {
		t.Fatal(err)
	}
	pass, err := openUserDaemon(t.Context(), daemon.RequestRunPass)
	if err != nil {
		t.Fatal(err)
	}
	_ = pass.SetReadDeadline(time.Now().Add(10 * time.Second))
	line, err = pass.Receive()
	_ = pass.Close()
	if err != nil || !strings.Contains(string(line), `"action":"removed"`) || !strings.Contains(string(line), `"progress":"paused: locked"`) {
		t.Fatalf("run_pass: %s %v", line, err)
	}
	until(t, "the due box's removal", func() bool {
		rootful.mu.Lock()
		defer rootful.mu.Unlock()
		return slices.Equal(rootful.removed, []string{due})
	})
	if !slices.Equal(rootful.stopped, []string{due}) {
		t.Fatalf("stopped %v", rootful.stopped)
	}
	if _, ok, err := hoststate.Load(dir, key); ok || err != nil {
		t.Fatalf("the removed box's record: %v %v", ok, err)
	}

	systemStops[system]()
	until(t, "the rootful scope to fail", func() bool {
		state, systemState := scopeState(true)
		return state == daemon.ScopeFailed && systemState == daemon.StateStopped
	})
	if state, _ := scopeState(false); state != daemon.ScopeReady {
		t.Fatalf("the rootless scope with the system daemon gone: %s", state)
	}
	again, err := newSystemDaemon(SystemDaemonOptions{Dir: systemDir, Installed: []string{"podman"}, Log: os.Stderr,
		Build: func(string, bool, string) (containermanager.ContainerManager, error) { return rootful, nil }})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stopAgain := context.WithCancel(t.Context())
	defer stopAgain()
	go func() { _ = again.serveScopes(ctx, systemDir, true, again.serve) }()
	until(t, "the rootful scope to recover", func() bool {
		state, systemState := scopeState(true)
		return state == daemon.ScopeReady && systemState == daemon.StateReady
	})
	cancel()
	<-done
}

func mustBuildID(t *testing.T) string {
	t.Helper()
	id, err := daemon.BuildID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
EOF
overlay_probe 'user daemon' pkg/commands zz_daemon_server_probe_test.go 'TestUserDaemon(Fails|Rootful|RuntimeDir)?Probe|TestSystemDaemon(Requests)?Probe'

cat > "$tmp/zz_services_render_probe_test.go" <<'EOF'
package services

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// renderProbeUnits are a system daemon, a user daemon, and a user daemon
// whose home and executable hold every character a format quotes.
func renderProbeUnits() []Unit {
	return []Unit{
		{Executable: "/usr/bin/otter", Path: "/usr/local/bin:/usr/bin"},
		{Account: "dev", Home: "/home/dev", Executable: "/usr/bin/otter", Path: "/usr/local/bin:/usr/bin"},
		{Account: "dev", Home: `/home/dev's "$HOME" 100% \x`, Executable: `/opt/my otter/$x%i`, Path: "/usr/bin"},
	}
}

var renderProbeDirs = map[Init]string{Systemd: "/etc/systemd/system", OpenRC: "/etc/init.d", Runit: "/etc/sv",
	Dinit: "/etc/dinit.d"}

// The services of both daemons, in every format, match their goldens;
// OTTER_UPDATE_GOLDEN=1 writes them.
func TestServicesRenderProbe(t *testing.T) {
	for _, init := range Inits() {
		var got bytes.Buffer
		for _, u := range renderProbeUnits() {
			files, err := Render(init, renderProbeDirs[init], u)
			if err != nil {
				t.Fatalf("%s %+v: %v", init, u, err)
			}
			for _, f := range files {
				fmt.Fprintf(&got, "=== %s %o\n%s", f.Path, f.Mode, f.Data)
			}
		}
		golden := filepath.Join("..", "..", "tests", "golang", "services", string(init)+".golden")
		if os.Getenv("OTTER_UPDATE_GOLDEN") == "1" {
			if err := os.WriteFile(golden, got.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), want) {
			t.Errorf("%s differs from %s:\n%s", init, golden, got.String())
		}
	}
}

// A shell gets back each argument as written, from runit's run script
// and from OpenRC's command_args, which openrc-run evals.
func TestServicesShellArgsProbe(t *testing.T) {
	u := renderProbeUnits()[2]
	want := append([]string{env}, daemonArgs(u)...)
	runit, err := Render(Runit, "/etc/sv", u)
	if err != nil {
		t.Fatal(err)
	}
	// The run script's last line, with chpst dropped and exec printing.
	lines := strings.Split(strings.TrimSpace(string(runit[0].Data)), "\n")
	line := strings.Replace(lines[len(lines)-1], "exec chpst -u dev ", `printf '%s\n' `, 1)
	if got := shellWords(t, line); !slices.Equal(got, want) {
		t.Errorf("runit: %q, want %q", got, want)
	}
	openrc, err := Render(OpenRC, "/etc/init.d", u)
	if err != nil {
		t.Fatal(err)
	}
	var script []string
	for _, l := range strings.Split(string(openrc[0].Data), "\n") {
		if strings.HasPrefix(l, "command=") || strings.HasPrefix(l, "command_args=") {
			script = append(script, l)
		}
	}
	script = append(script, `eval "printf '%s\n' $command -- $command_args"`)
	got := shellWords(t, strings.Join(script, "\n"))
	if !slices.Equal(got, append([]string{env, "--"}, want[1:]...)) {
		t.Errorf("openrc: %q, want %q", got, want)
	}
	// What no format can carry is refused.
	if _, err := Render(Dinit, "/etc/dinit.d", Unit{Executable: "/usr/bin/otter\nx", Path: "/usr/bin"}); err == nil {
		t.Error("a newline in the executable was rendered")
	}
	if _, err := Render(Systemd, "/etc/systemd/system", Unit{Executable: "otter", Path: "/usr/bin"}); err == nil {
		t.Error("a relative executable was rendered")
	}
}

func shellWords(t *testing.T, script string) []string {
	t.Helper()
	out, err := exec.Command("sh", "-c", script).Output()
	if err != nil {
		t.Fatalf("%s: %v", script, err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}
EOF
overlay_probe 'service rendering' pkg/services zz_services_render_probe_test.go 'TestServices(Render|ShellArgs)Probe'

cat > "$tmp/zz_services_plan_probe_test.go" <<'EOF'
package services

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeInit stands in for an init's tools: it keeps which services are
// enabled and active, and logs every call that changes something.
type fakeInit struct {
	root            string
	enabled, active map[string]bool
	calls           []string
	fail            string
}

func newFakeInit(root string) *fakeInit {
	return &fakeInit{root: root, enabled: map[string]bool{}, active: map[string]bool{}}
}

func (f *fakeInit) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	if f.fail != "" && call == f.fail {
		return []byte("it broke"), errors.New("exit status 1")
	}
	unit := args[len(args)-1]
	switch {
	case name == "systemctl" && args[0] == "is-enabled":
		if f.enabled[unit] {
			return []byte("enabled\n"), nil
		}
		return []byte("disabled\n"), errors.New("exit status 1")
	case name == "systemctl" && args[0] == "is-active":
		if f.active[unit] {
			return []byte("active\n"), nil
		}
		return []byte("inactive\n"), errors.New("exit status 3")
	case name == "rc-service" && args[1] == "status":
		if f.active[args[0]] {
			return nil, nil
		}
		return []byte(" * status: stopped\n"), errors.New("exit status 3")
	case name == "rc-service":
		f.calls = append(f.calls, call)
		f.active[args[0]] = args[1] != "stop"
		return nil, nil
	case name == "rc-update":
		f.calls = append(f.calls, call)
		link := filepath.Join(f.root, "/etc/runlevels/default", args[1])
		if args[0] == "add" {
			_ = os.MkdirAll(filepath.Dir(link), 0o755)
			return nil, os.Symlink("/etc/init.d/"+args[1], link)
		}
		return nil, os.Remove(link)
	case name == "sv" && args[0] == "status":
		if f.active[filepath.Base(unit)] {
			return []byte("run: " + unit + ": (pid 9) 5s\n"), nil
		}
		return []byte("down: " + unit + "\n"), nil
	}
	f.calls = append(f.calls, call)
	switch args[0] {
	case "enable":
		f.enabled[unit] = true
	case "disable":
		f.enabled[unit] = false
	case "start", "restart", "up":
		f.active[filepath.Base(unit)] = true
	case "stop", "down":
		f.active[filepath.Base(unit)] = false
	}
	return nil, nil
}

// snapshot is every file under root with its content.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, _ := os.Readlink(p)
			files[p] = "-> " + target
			return nil
		}
		data, err := os.ReadFile(p)
		files[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func changes(steps []Step) []string {
	var out []string
	for _, s := range steps {
		if s.Change {
			out = append(out, strings.TrimSpace(s.Kind+" "+s.Service+" "+s.Path))
		}
	}
	return out
}

func probeUnits(account string) (Unit, Unit) {
	return Unit{Executable: "/usr/bin/otter", Path: "/usr/bin"},
		Unit{Account: account, Home: "/home/" + account, Executable: "/usr/bin/otter", Path: "/usr/bin"}
}

func install(t *testing.T, h Host, o InstallOptions) []Step {
	t.Helper()
	steps, err := PlanInstall(t.Context(), h, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(t.Context(), steps); err != nil {
		t.Fatal(err)
	}
	return steps
}

func TestServicesDetectProbe(t *testing.T) {
	host := func(comm string, files map[string]string, dirs ...string) Host {
		root := t.TempDir()
		for p, data := range map[string]string{"/proc/1/comm": comm + "\n"} {
			files[p] = data
		}
		for p, data := range files {
			_ = os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
			if target, ok := strings.CutPrefix(data, "-> "); ok {
				if err := os.Symlink(target, filepath.Join(root, p)); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.WriteFile(filepath.Join(root, p), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, d := range dirs {
			_ = os.MkdirAll(filepath.Join(root, d), 0o755)
		}
		return Host{Root: root}
	}
	for _, tc := range []struct {
		comm string
		dirs []string
		want Init
	}{
		{"systemd", nil, Systemd}, {"dinit", nil, Dinit}, {"openrc-init", nil, OpenRC},
		{"init", []string{"/run/openrc"}, OpenRC}, {"bash", []string{"/run/systemd/system"}, Systemd},
	} {
		if got, err := Detect(host(tc.comm, map[string]string{}, tc.dirs...), "", ""); err != nil || got.Init != tc.want {
			t.Errorf("%s %v: %+v %v", tc.comm, tc.dirs, got, err)
		}
	}
	if _, err := Detect(host("init", map[string]string{}), "", ""); !errors.Is(err, ErrUnsupportedInit) ||
		!strings.Contains(err.Error(), "otter daemon run") {
		t.Errorf("sysvinit: %v", err)
	}
	if _, err := Detect(host("init", map[string]string{}), "upstart", ""); err == nil {
		t.Error("an unknown --init was taken")
	}
	// Void: runsvdir runs on a /run link to a folder kept in /etc.
	void := map[string]string{
		"/proc/77/cmdline":            "runsvdir\x00-P\x00/run/runit/runsvdir/current\x00log: ...\x00",
		"/run/runit/runsvdir/current": "-> ../../../etc/runit/runsvdir/default",
		"/proc/78/cmdline":            "runsv\x00sshd\x00",
	}
	got, err := Detect(host("runit", void, "/etc/runit/runsvdir/default", "/etc/sv"), "", "")
	if err != nil || got != (Target{Init: Runit, ServiceDir: "/etc/sv", RunsvDir: "/etc/runit/runsvdir/default"}) {
		t.Errorf("void: %+v %v", got, err)
	}
	// Two runsvdirs, or one on a folder under /run, can't be told.
	two := maps.Clone(void)
	two["/proc/90/cmdline"] = "runsvdir\x00/srv/other\x00"
	if _, err := Detect(host("runit", two, "/etc/runit/runsvdir/default", "/srv/other"), "", ""); err == nil ||
		!strings.Contains(err.Error(), "--runit-dir") {
		t.Errorf("two runsvdirs: %v", err)
	}
	artix := map[string]string{"/proc/5/cmdline": "runsvdir\x00-P\x00/run/runit/service\x00"}
	if _, err := Detect(host("runit", artix, "/run/runit/service", "/etc/runit/sv"), "", ""); err == nil ||
		!strings.Contains(err.Error(), "not kept across boots") {
		t.Errorf("a /run folder: %v", err)
	}
	got, err = Detect(host("runit", artix, "/run/runit/service", "/etc/runit/sv", "/etc/runit/runsvdir/default"), "",
		"/etc/runit/runsvdir/default")
	if err != nil || got != (Target{Init: Runit, ServiceDir: "/etc/runit/sv", RunsvDir: "/etc/runit/runsvdir/default"}) {
		t.Errorf("--runit-dir: %+v %v", got, err)
	}
}

func TestServicesInstallProbe(t *testing.T) {
	root := t.TempDir()
	fake := newFakeInit(root)
	h := Host{Root: root, Run: fake.run}
	system, dev := probeUnits("dev")
	o := InstallOptions{Target: Target{Init: Systemd, ServiceDir: "/etc/systemd/system"}, System: system, User: dev,
		EnableNow: true}

	// A plan alone changes nothing.
	steps, err := PlanInstall(t.Context(), h, o)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"write otter-daemon /etc/systemd/system/otter-daemon.service", "record otter-daemon " + RecordDir + "/system.json",
		"write otter-daemon@dev /etc/systemd/system/otter-daemon@dev.service",
		"record otter-daemon@dev " + RecordDir + "/user-dev.json", "reload",
		"enable otter-daemon", "start otter-daemon", "enable otter-daemon@dev", "start otter-daemon@dev",
	}
	if got := changes(steps); !slices.Equal(got, want) {
		t.Fatalf("first plan:\n%q\nwant\n%q", got, want)
	}
	if files := snapshot(t, h.Root); len(files) != 0 || len(fake.calls) != 0 {
		t.Fatalf("a plan wrote %v and ran %v", files, fake.calls)
	}
	if _, err := Apply(t.Context(), steps); err != nil {
		t.Fatal(err)
	}
	wantCalls := []string{"systemctl daemon-reload", "systemctl enable otter-daemon.service",
		"systemctl start otter-daemon.service", "systemctl enable otter-daemon@dev.service",
		"systemctl start otter-daemon@dev.service"}
	if !slices.Equal(fake.calls, wantCalls) {
		t.Fatalf("calls %q", fake.calls)
	}
	rendered, _ := Render(Systemd, "/etc/systemd/system", system)
	if data, _ := os.ReadFile(filepath.Join(h.Root, rendered[0].Path)); string(data) != string(rendered[0].Data) {
		t.Fatalf("the system service: %s", data)
	}

	// Again, nothing changes.
	fake.calls = nil
	if got := changes(install(t, h, o)); len(got) != 0 || len(fake.calls) != 0 {
		t.Fatalf("a repeat install: %q, calls %q", got, fake.calls)
	}

	// A new executable needs --replace, then restarts the running services.
	moved := o
	moved.System.Executable, moved.User.Executable = "/opt/otter/otter", "/opt/otter/otter"
	if _, err := PlanInstall(t.Context(), h, moved); err == nil || !strings.Contains(err.Error(), "--replace") {
		t.Fatalf("changed contents without --replace: %v", err)
	}
	moved.Replace = true
	if got := changes(install(t, h, moved)); !slices.Contains(got, "restart otter-daemon") ||
		!slices.Contains(got, "restart otter-daemon@dev") || !slices.Contains(got, "reload") {
		t.Fatalf("--replace: %q", got)
	}

	// A hand-edited file is never overwritten, even with --replace.
	path := filepath.Join(h.Root, "/etc/systemd/system/otter-daemon.service")
	edited, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(edited, "# mine\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	o.Replace = true
	if _, err := PlanInstall(t.Context(), h, o); err == nil || !strings.Contains(err.Error(), "isn't as otter wrote it") {
		t.Fatalf("a hand-edited file: %v", err)
	}
	if err := os.WriteFile(path, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	o = moved

	// A second account shares the system daemon, and has a unit of its own
	// with its engines' folders.
	_, ann := probeUnits("ann")
	ann.Executable, ann.Path = "/opt/otter/otter", "/opt/engines:/usr/bin"
	o.User = ann
	fake.calls = nil
	if got := changes(install(t, h, o)); !slices.Equal(got, []string{
		"write otter-daemon@ann /etc/systemd/system/otter-daemon@ann.service",
		"record otter-daemon@ann " + RecordDir + "/user-ann.json", "reload", "enable otter-daemon@ann",
		"start otter-daemon@ann",
	}) {
		t.Fatalf("a second account: %q", got)
	}

	// Uninstalling one account keeps what the other uses.
	before := snapshot(t, h.Root)
	steps, err = PlanUninstall(t.Context(), h, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(snapshot(t, h.Root), before) {
		t.Fatal("an uninstall plan changed the host")
	}
	if _, err := Apply(t.Context(), steps); err != nil {
		t.Fatal(err)
	}
	if got := changes(steps); !slices.Equal(got, []string{"stop otter-daemon@dev", "disable otter-daemon@dev",
		"remove otter-daemon@dev /etc/systemd/system/otter-daemon@dev.service",
		"record otter-daemon@dev " + RecordDir + "/user-dev.json", "reload"}) {
		t.Fatalf("uninstall dev: %q", got)
	}
	if unit, _ := os.ReadFile(filepath.Join(h.Root, "/etc/systemd/system/otter-daemon@ann.service")); !bytes.Contains(unit, []byte("PATH=/opt/engines:/usr/bin")) {
		t.Fatalf("ann's unit after dev's uninstall: %q", unit)
	}

	// The last account takes the system daemon's service with it.
	steps, err = PlanUninstall(t.Context(), h, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(t.Context(), steps); err != nil {
		t.Fatal(err)
	}
	for p := range snapshot(t, h.Root) {
		t.Errorf("left behind: %s", p)
	}
	if fake.active["otter-daemon.service"] || fake.enabled["otter-daemon.service"] {
		t.Error("the system daemon's service is still on")
	}
	if steps, err := PlanUninstall(t.Context(), h, "ann"); err != nil || len(changes(steps)) != 0 ||
		!strings.Contains(steps[0].Detail, "no user daemon service") {
		t.Errorf("uninstall again: %+v %v", steps, err)
	}
}

// A failed registration is reported with what was done, and a rerun
// finishes it without writing again. A daemon started by hand is named.
func TestServicesPartialProbe(t *testing.T) {
	root := t.TempDir()
	fake := newFakeInit(root)
	h := Host{Root: root, Run: fake.run}
	system, dev := probeUnits("dev")
	o := InstallOptions{Target: Target{Init: OpenRC, ServiceDir: "/etc/init.d"}, System: system, User: dev,
		EnableNow: true}
	fake.fail = "rc-update add otter-daemon.dev default"
	steps, err := PlanInstall(t.Context(), h, o)
	if err != nil {
		t.Fatal(err)
	}
	done, err := Apply(t.Context(), steps)
	if err == nil || !strings.Contains(err.Error(), "it broke") || steps[done].Kind != StepEnable ||
		steps[done].Service != "otter-daemon.dev" {
		t.Fatalf("a failing enable: step %d %v", done, err)
	}
	fake.fail = ""
	fake.calls = nil
	if got := changes(install(t, h, o)); !slices.Equal(got, []string{"enable otter-daemon.dev", "start otter-daemon.dev"}) {
		t.Fatalf("the rerun: %q", got)
	}
	fake.active["otter-daemon"] = false
	o.Running = func(u Unit) int {
		if u.Account == "" {
			return 4242
		}
		return 0
	}
	if _, err := PlanInstall(t.Context(), h, o); err == nil || !strings.Contains(err.Error(), "PID 4242") {
		t.Fatalf("a hand-started daemon: %v", err)
	}
}

// fakeRunsv stands in for the runsv that runsvdir runs for a linked
// service: it holds the read end of supervise/ok from the start. Once the
// returned function is called, it lets it go 300 ms after the service's
// link is gone, and closes the channel that function returns.
func fakeRunsv(t *testing.T, h Host, service string) func() chan struct{} {
	t.Helper()
	dir := filepath.Join(h.Root, "/etc/sv", service, "supervise")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok, err := os.OpenFile(filepath.Join(dir, "ok"), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ok.Close() })
	link := filepath.Join(h.Root, "/etc/runit/runsvdir/default", service)
	return func() chan struct{} {
		exited := make(chan struct{})
		go func() {
			defer close(exited)
			for t.Context().Err() == nil {
				if _, err := os.Lstat(link); err != nil {
					time.Sleep(300 * time.Millisecond)
					_ = ok.Close()
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		}()
		return exited
	}
}

// A runit service is enabled by linking it into runsvdir's folder, and
// uninstalled with runsv's state once its runsv exits.
func TestServicesRunitProbe(t *testing.T) {
	root := t.TempDir()
	fake := newFakeInit(root)
	h := Host{Root: root, Run: fake.run}
	for _, d := range []string{"/etc/sv", "/etc/runit/runsvdir/default"} {
		_ = os.MkdirAll(filepath.Join(h.Root, d), 0o755)
	}
	system, dev := probeUnits("dev")
	o := InstallOptions{Target: Target{Init: Runit, ServiceDir: "/etc/sv", RunsvDir: "/etc/runit/runsvdir/default"},
		System: system, User: dev, EnableNow: true}
	runsvs := []func() chan struct{}{fakeRunsv(t, h, "otter-daemon"), fakeRunsv(t, h, "otter-daemon.dev")}
	install(t, h, o)
	var exited []chan struct{}
	for _, runsv := range runsvs {
		exited = append(exited, runsv())
	}
	link, err := os.Readlink(filepath.Join(h.Root, "/etc/runit/runsvdir/default/otter-daemon.dev"))
	if err != nil || link != "/etc/sv/otter-daemon.dev" {
		t.Fatalf("the link: %q %v", link, err)
	}
	if !slices.Equal(fake.calls, []string{"sv up /etc/runit/runsvdir/default/otter-daemon",
		"sv up /etc/runit/runsvdir/default/otter-daemon.dev"}) {
		t.Fatalf("calls %q", fake.calls)
	}
	// An edited file is kept by uninstall, and so is its folder.
	edited := filepath.Join(h.Root, "/etc/sv/otter-daemon.dev/run")
	if err := os.WriteFile(edited, []byte("#!/bin/sh\nexec mine\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	steps, err := PlanUninstall(t.Context(), h, "dev")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(t.Context(), steps); err != nil {
		t.Fatal(err)
	}
	for _, e := range exited {
		select {
		case <-e:
		default:
			t.Error("uninstall removed runsv's state while runsv still ran")
		}
	}
	left := snapshot(t, h.Root)
	if len(left) != 1 || left[edited] != "#!/bin/sh\nexec mine\n" {
		t.Errorf("left behind: %v", slices.Collect(maps.Keys(left)))
	}
	for _, d := range []string{"/etc/sv/otter-daemon", "/etc/sv/otter-daemon.dev/log"} {
		if exists(filepath.Join(h.Root, d)) {
			t.Errorf("left behind: %s", d)
		}
	}
}

// A runsv that never lets its service go holds uninstall only until the
// command is stopped.
func TestServicesRunitCancelProbe(t *testing.T) {
	root := t.TempDir()
	h := Host{Root: root, Run: newFakeInit(root).run}
	_ = os.MkdirAll(filepath.Join(root, "/etc/runit/runsvdir/default"), 0o755)
	fakeRunsv(t, h, "otter-daemon")
	if err := os.Symlink("/etc/sv/otter-daemon", filepath.Join(root, "/etc/runit/runsvdir/default/otter-daemon")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	o := ops{h: h, t: Target{Init: Runit, ServiceDir: "/etc/sv", RunsvDir: "/etc/runit/runsvdir/default"}}
	err := o.disable(ctx, "otter-daemon")
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 2*time.Second {
		t.Fatalf("disable returned %v after %s", err, time.Since(began))
	}
}
EOF
overlay_probe 'service plans' pkg/services zz_services_plan_probe_test.go 'TestServices(Detect|Install|Partial|Runit|RunitCancel)Probe'

cat > "$tmp/zz_box_tables_probe_test.go" <<'EOF'
package commands

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/reynard-linux/otter/pkg/containermanager"
	"github.com/reynard-linux/otter/pkg/daemon"
	"github.com/reynard-linux/otter/pkg/ui"
)

// list and daemon watch draw a box's ID and an ephemeral box's name alike.
func TestBoxTablesProbe(t *testing.T) {
	ui.SetNoColor(false)
	defer ui.SetNoColor(true)
	id := "0123456789abcdef"
	var listed, watched bytes.Buffer
	printList(&listed, &ListResult{Containers: []containermanager.Container{{ID: id, Name: "box", Image: "alpine"}}},
		map[string]string{id: "running"}, map[string]*EphemeralInfo{"box": {Policy: "exit"}})
	row := daemon.Row{ID: id, Name: "box", State: "running", Image: "alpine", Manager: "podman",
		Ephemeral: json.RawMessage(`{"policy":"exit"}`)}
	printWatchRows(&watched, map[daemon.Key]daemon.Row{row.Key(): row}, nil)
	name := ui.Teal("box") + ui.Dim(ephemeralSuffix+"exit")
	for what, out := range map[string]string{"list": listed.String(), "watch": watched.String()} {
		if !strings.Contains(out, name) || !strings.Contains(out, "0123456789ab") || strings.Contains(out, id) {
			t.Errorf("%s drew %q", what, out)
		}
	}
}
EOF
overlay_probe 'box tables' pkg/commands zz_box_tables_probe_test.go 'TestBoxTablesProbe'

cat > "$tmp/zz_decode_inspect_probe_test.go" <<'EOF'
package providers

import (
	"errors"
	"testing"
)

// A box's inspect reads as an image's does: a list, one object or JSON
// lines, and nothing printed is told apart from output that isn't JSON.
func TestDecodeInspectProbe(t *testing.T) {
	for _, output := range []string{
		`[{"Id":"abc","State":{"Status":"running"}}]`,
		`{"Id":"abc","State":{"Status":"running"}}`,
		"warning: something\n{\"Id\":\"abc\",\"State\":{\"Status\":\"running\"}}\n",
	} {
		box, err := decodeInspect[inspectOutput](output)
		if err != nil || box.ID != "abc" || box.State.Status != "running" {
			t.Errorf("%q: %+v %v", output, box, err)
		}
	}
	for _, output := range []string{"", " \n", "[]"} {
		if _, err := decodeInspect[inspectOutput](output); !errors.Is(err, errInspectEmpty) {
			t.Errorf("%q: %v, want errInspectEmpty", output, err)
		}
	}
	if _, err := decodeInspect[inspectOutput]("[{"); err == nil || errors.Is(err, errInspectEmpty) {
		t.Errorf("broken JSON: %v", err)
	}
}
EOF
overlay_probe 'decode inspect' pkg/containermanager/providers zz_decode_inspect_probe_test.go TestDecodeInspectProbe

cat > "$tmp/zz_watch_reader_probe_test.go" <<'EOF'
package commands

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A watch ends once nothing reads its output, and not while a file or a
// pipe still read is its output.
func TestWatchReaderGoneProbe(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer write.Close()
	ctx, cancel := untilReaderGone(t.Context(), write)
	defer cancel()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	fileCtx, fileCancel := untilReaderGone(t.Context(), file)
	defer fileCancel()
	select {
	case <-ctx.Done():
		t.Fatal("a pipe still read ended the watch")
	case <-time.After(1500 * time.Millisecond):
	}
	_ = read.Close()
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("a pipe whose reader closed did not end the watch")
	}
	if fileCtx.Err() != nil {
		t.Fatal("a file ended the watch")
	}
}
EOF
overlay_probe 'watch reader gone' pkg/commands zz_watch_reader_probe_test.go TestWatchReaderGoneProbe

cat > "$tmp/zz_daemon_dial_error_probe_test.go" <<'EOF'
package daemon

import (
	"strings"
	"testing"
)

// A daemon that isn't there is named by its socket in its folder, the same
// way at every try.
func TestDaemonDialErrorProbe(t *testing.T) {
	dir := t.TempDir()
	var details []string
	for range 2 {
		_, err := Dial(t.Context(), dir)
		if err == nil {
			t.Fatal("dialled a folder with no daemon")
		}
		details = append(details, err.Error())
	}
	if !strings.Contains(details[0], dir+"/daemon.sock") || strings.Contains(details[0], "/proc/self/fd") ||
		details[0] != details[1] {
		t.Fatalf("dial errors %q", details)
	}
}
EOF
overlay_probe 'daemon dial error' pkg/daemon zz_daemon_dial_error_probe_test.go TestDaemonDialErrorProbe
