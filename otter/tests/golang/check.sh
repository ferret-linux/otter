#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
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

python3 - "$ROOT_DIR/pkg/containermanager/zz_home_root_probe_test.go" "$tmp/zz_home_root_probe_test.go" > "$tmp/go-overlay.json" <<'EOF'
import json
import sys

print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
EOF
run 'home root custom-home probe' go test -overlay="$tmp/go-overlay.json" ./pkg/containermanager -run TestHomeRootIsNotOtterManaged -count=1
