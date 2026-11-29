#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: bash tests/e2e/cli/check.sh
# Container-free CLI smoke and negative checks. A fake podman binary returns
# deterministic read-only output; no real container manager, root or network
# access is involved.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$ROOT_DIR"
export OTTER_REGISTRY_PROPERTIES_FILE="$ROOT_DIR/../images/images-properties.json"

pass() { printf 'ok   %s\n' "$1"; }
fail() {
    printf 'FAIL %s\n' "$1" >&2
    exit 1
}

SCRATCH="$(mktemp -d)"
trap 'rm -rf "$SCRATCH"' EXIT

if [[ -n "${OTTER_BIN:-}" ]]; then
    OTTER="$OTTER_BIN"
    [[ "$OTTER" == /* ]] || OTTER="$ROOT_DIR/$OTTER"
else
    OTTER="$SCRATCH/otter"
    (
        unset GOOS GOARCH CGO_ENABLED
        cd "$ROOT_DIR"
        go build -o "$OTTER" ./cmd/otter
    )
fi
[[ -x "$OTTER" ]] || fail "otter binary is not executable: $OTTER"

HOME_DIR="$SCRATCH/home"
XDG_DIR="$SCRATCH/config"
mkdir -p "$HOME_DIR" "$XDG_DIR"
export HOME="$HOME_DIR"
export XDG_CONFIG_HOME="$XDG_DIR"
export NO_COLOR=1
export TERM=dumb

# Fake, strictly read-only container manager used for list/registry checks.
FAKE_BIN="$SCRATCH/bin"
mkdir -p "$FAKE_BIN"
cat > "$FAKE_BIN/podman" <<'STUB'
#!/usr/bin/env bash
# shellcheck shell=bash
set -euo pipefail
case "${1:-}" in
    ps)
        printf '%s\n' '[{"ID":"0123456789abcdef0123456789abcdef01234567","Image":"docker.io/library/alpine:latest","Names":["otter-smoke"],"Status":"Up 5 minutes","Labels":{"otter.managed_container":"1"}}]'
        ;;
    image)
        if [[ "${2:-}" == "ls" ]]; then
            printf '%s\n' '[]'
        else
            printf 'unexpected fake podman image call: %s\n' "$*" >&2
            exit 1
        fi
        ;;
    *)
        printf 'unexpected fake podman call: %s\n' "$*" >&2
        exit 1
        ;;
esac
STUB
chmod 0755 "$FAKE_BIN/podman"
export PATH="$FAKE_BIN:$PATH"

OUT="$SCRATCH/stdout"
ERR="$SCRATCH/stderr"
show_output() { sed 's/^/      /' "$OUT" "$ERR" >&2; }

expect_ok() {
    local name="$1"
    local needle="$2"
    shift 2
    printf '  $ %s\n' "$*"
    if ! "$@" >"$OUT" 2>"$ERR"; then
        fail "$name (unexpected failure)"
    fi
    if grep -Fq -- "$needle" "$OUT" || grep -Fq -- "$needle" "$ERR"; then
        pass "$name"
    else
        printf 'FAIL %s (missing expected text: %s)\n' "$name" "$needle" >&2
        show_output
        return 1
    fi
}

expect_fail() {
    local name="$1"
    local needle="$2"
    shift 2
    printf '  $ %s (expected failure)\n' "$*"
    if "$@" >"$OUT" 2>"$ERR"; then
        fail "$name (unexpected success)"
    fi
    if grep -Fq -- "$needle" "$OUT" || grep -Fq -- "$needle" "$ERR"; then
        pass "$name"
    else
        printf 'FAIL %s (missing expected error: %s)\n' "$name" "$needle" >&2
        show_output
        return 1
    fi
}

printf '==> local CLI smoke checks (%s)\n' "$OTTER"

expect_ok 'root help' 'otter <command> [args]' "$OTTER" --help
expect_ok 'root help alias' 'Use any Linux distribution inside your terminal' "$OTTER" help
expect_ok 'version fields' 'go version' "$OTTER" --version
expect_ok 'version build time' 'build time' "$OTTER" --version
expect_ok 'bash completion' '__otter_init_completion' "$OTTER" completion bash
expect_ok 'fish completion' '__otter_perform_completion' "$OTTER" completion fish
expect_ok 'zsh completion' '#compdef otter' "$OTTER" completion zsh

expect_ok 'list --json' '"name": "otter-smoke"' "$OTTER" --container-manager=podman list --json
expect_ok 'list alias --json' '"status": "Up 5 minutes"' "$OTTER" --container-manager=podman ls --json
expect_ok 'registry list --json' '"name": "ubuntu-lts"' "$OTTER" registry list --json

expect_fail 'unknown command' "No help topic for 'frobnicate'" "$OTTER" frobnicate
expect_fail 'unknown flag' 'flag provided but not defined' "$OTTER" --not-a-real-flag
expect_fail 'inspect arity' 'too many arguments' "$OTTER" inspect a b
expect_fail 'registry pull without target' 'specify at least one image name' "$OTTER" registry pull
expect_fail 'assemble without manifest' 'manifest path is required' "$OTTER" assemble create

# A symlinked data directory that still resolves inside the home must not
# break export paths; H4 must only reject symlinks that escape the home or
# appear as the final path component.
SYMLINK_HOME="$SCRATCH/symlink-home"
mkdir -p "$SYMLINK_HOME/.data" "$SYMLINK_HOME/.local"
ln -s "$SYMLINK_HOME/.data" "$SYMLINK_HOME/.local/share"
(
    export HOME="$SYMLINK_HOME"
    export XDG_CONFIG_HOME="$SYMLINK_HOME/.config"
    expect_ok 'exports with in-home symlinked data dir' 'no exports found' "$OTTER" exports list
)

if [[ -e "$XDG_DIR/otter" ]]; then
    fail 'checks unexpectedly wrote to the isolated otter config directory'
fi
pass 'no configuration written'

printf 'all local CLI checks passed\n'
