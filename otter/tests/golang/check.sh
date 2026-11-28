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
