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
if [[ -n "${OTTER_FAKE_MANAGER_LOG:-}" ]]; then
    printf '%s\n' "$*" >> "$OTTER_FAKE_MANAGER_LOG"
fi
case "${1:-}" in
    ps)
        printf '%s\n' '[{"ID":"0123456789abcdef0123456789abcdef01234567","Image":"docker.io/library/alpine:latest","Names":["otter-smoke"],"Status":"Up 5 minutes","Labels":{"otter.managed_container":"1"}}]'
        ;;
    image)
        case "${2:-}" in
            ls)
                printf '%s\n' '[]'
                ;;
            inspect)
                printf '%s\n' '[{"Id":"imgid","Os":"linux","Architecture":"amd64","Config":{"Labels":{}}}]'
                ;;
            *)
                printf 'unexpected fake podman image call: %s\n' "$*" >&2
                exit 1
                ;;
        esac
        ;;
    inspect)
        name="${@: -1}"
        if [[ "$name" == "planned-box" ]]; then
            exit 1
        fi
        printf '%s\n' '[{"Id":"cid","Created":"2026-01-01T00:00:00Z","Image":"imgid","State":{"Status":"running"},"Config":{"Image":"alpine","Hostname":"otter-smoke","Labels":{},"Env":["HOME=/home/otter-smoke"]},"HostConfig":{}}]'
        ;;
    exec)
        if [[ "${2:-}" == "otter-smoke" && "${3:-}" == "sh" && "${4:-}" == "-c" && "${6:-}" == "sh" && "${7:-}" == "/usr/lib/otter/container.lock" ]]; then
            printf 'OTTER_FILE_ABSENT\n'
        else
            printf 'unexpected fake podman exec call: %s\n' "$*" >&2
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
export OTTER_FAKE_MANAGER_LOG="$SCRATCH/fake-manager.log"

OUT="$SCRATCH/stdout"
ERR="$SCRATCH/stderr"
MANIFEST="$SCRATCH/manifest.toml"
cat > "$MANIFEST" <<'TOML'
[[container]]
name = "planned-box"
image = "alpine"
settings = { rootful = false }

[[container]]
name = "otter-smoke"
image = "alpine"
settings = { rootful = false }
TOML

EXPORT_BIN="$HOME_DIR/.local/bin"
EXPORT_INDEX="$HOME_DIR/.local/share/otter/exports/index"
EXPORT_ICONS="$HOME_DIR/.local/share/otter/icons/apps"
mkdir -p "$EXPORT_BIN" "$EXPORT_ICONS"
python3 - "$EXPORT_INDEX" "$HOME_DIR" <<'PY'
import hashlib
import json
import os
import sys

index_root, home = sys.argv[1:]
owner = {"container": "planned-box", "manager": "podman", "rootful": False}
export_path = os.path.join(home, ".local", "bin", "missing-export")
digest = hashlib.sha256(export_path.encode()).hexdigest()[:16]
record_dir = os.path.join(index_root, "podman", "rootless", "planned-box")
os.makedirs(record_dir)
with open(os.path.join(record_dir, digest + ".json"), "w", encoding="utf-8") as handle:
    json.dump({"version": 1, "kind": "binary", "owner": owner, "path": export_path, "source": "/usr/bin/true"}, handle)
PY
cat > "$EXPORT_BIN/orphan-export" <<'MARKER'
# otter_binary
# otter-container: planned-box
# otter-manager: podman
# otter-rootful: false
# otter-source: /usr/bin/true
MARKER
: > "$EXPORT_BIN/orphan-export.otter.tmp.123.abcdef12"
: > "$EXPORT_ICONS/orphan.desktop"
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

expect_action_json() {
    local name="$1"
    shift
    printf '  $ %s\n' "$*"
    if ! "$@" >"$OUT" 2>"$ERR"; then
        fail "$name (unexpected failure)"
    fi
    python3 - "$OUT" "$ERR" <<'PY'
import json
import sys

out = open(sys.argv[1], encoding="utf-8").read()
err = open(sys.argv[2], encoding="utf-8").read()
if "\x1b" in out:
    sys.exit("ANSI escape in JSON stdout")
if err:
    sys.exit("unexpected stderr for successful JSON plan: " + err)
data = json.loads(out)
required = {"ok", "dry_run", "command", "summary", "results", "errors"}
if set(data) != required:
    sys.exit("unexpected envelope keys: " + repr(sorted(data)))
summary = data["summary"]
expected = {"targets", "would_change", "changed", "unchanged", "skipped", "failed"}
if set(summary) != expected:
    sys.exit("unexpected summary keys: " + repr(sorted(summary)))
if data["dry_run"] is not True or data["errors"] != []:
    sys.exit("invalid dry-run envelope")
if summary["targets"] != len(data["results"]):
    sys.exit("target count mismatch")
PY
    pass "$name"
}

assert_manager_readonly() {
    local name="$1"
    python3 - "$OTTER_FAKE_MANAGER_LOG" <<'PY'
import sys

log = open(sys.argv[1], encoding="utf-8").read().splitlines()
for line in log:
    verb = line.split(" ", 1)[0]
    if verb not in {"ps", "image", "inspect", "exec"}:
        sys.exit("forbidden manager call in plan mode: " + line)
    if verb == "exec" and not (
        line.startswith('exec otter-smoke sh -c if [ -f "$1" ]; then printf')
        and line.endswith("sh /usr/lib/otter/container.lock")
    ):
        sys.exit("unexpected exec body in plan mode: " + line)
PY
    pass "$name"
}

snapshot_tree() {
    find "$HOME_DIR" "$XDG_DIR" -printf '%p %y %s\n' 2>/dev/null | sort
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

: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'remove --no-apply --json' "$OTTER" --container-manager=podman remove --no-apply --json otter-smoke
assert_manager_readonly 'remove plan uses only read-only manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'remove plan changed the filesystem'
pass 'remove plan made no filesystem changes'
expect_fail 'remove apply-mode --json rejected' '--json requires --no-apply' "$OTTER" --container-manager=podman remove --json otter-smoke

: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'assemble create --no-apply --json' "$OTTER" --container-manager=podman assemble create --no-apply --json --file "$MANIFEST" planned-box
assert_manager_readonly 'assemble create plan uses only read-only manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'assemble create plan changed the filesystem'
pass 'assemble create plan made no filesystem changes'
expect_fail 'assemble create apply-mode --json rejected' '--json requires --no-apply' "$OTTER" --container-manager=podman assemble create --json --file "$MANIFEST" planned-box

: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'assemble remove --no-apply --json' "$OTTER" --container-manager=podman assemble remove --no-apply --json --file "$MANIFEST" otter-smoke
assert_manager_readonly 'assemble remove plan uses only read-only manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'assemble remove plan changed the filesystem'
pass 'assemble remove plan made no filesystem changes'

: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'exports prune --no-apply --json' "$OTTER" exports prune --no-apply --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "exports prune":
    sys.exit("unexpected exports prune command: " + data["command"])
if len(data["results"]) != 1:
    sys.exit("exports prune must emit one host-scope row")
result = data["results"][0]
want = "stale_records=1 orphan_files=1 orphan_icons=1 temp_artifacts=1 empty_dirs=3"
if result["detail"] != want:
    sys.exit("unexpected prune detail: " + result["detail"])
PY
pass 'exports prune plan reports every prune counter'
assert_manager_readonly 'exports prune plan makes no manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'exports prune plan changed the filesystem'
pass 'exports prune plan made no filesystem changes'
expect_fail 'exports prune apply-mode --json rejected' '--json requires --no-apply' "$OTTER" exports prune --json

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
