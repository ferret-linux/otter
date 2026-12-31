#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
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

# The fake otter-smoke is locked in its host record, which lives in this
# machine's folder, found as otter finds it.
for file in /etc/machine-id /var/lib/dbus/machine-id /var/lib/otter/machine-id; do
    MACHINE_ID="$(cat "$file" 2>/dev/null || true)"
    [[ "$MACHINE_ID" =~ ^[0-9a-f]{32}$ ]] && break
done
[[ "$MACHINE_ID" =~ ^[0-9a-f]{32}$ ]] || fail 'no machine ID for the host records'
SMOKE_RECORD="$HOME/.local/share/otter/hosts/$MACHINE_ID/boxes/podman-0123456789abcdef0123456789abcdef01234567.json"
mkdir -p "${SMOKE_RECORD%/*}"
printf '{"creation_token":"","locked":true}\n' > "$SMOKE_RECORD"
cp "$SMOKE_RECORD" "$SCRATCH/smoke-record.json"

# with_unreadable_record runs a command while otter-smoke's host record is
# damaged.
with_unreadable_record() {
    local status=0
    printf '{' > "$SMOKE_RECORD"
    "$@" || status=$?
    cp "$SCRATCH/smoke-record.json" "$SMOKE_RECORD"
    return "$status"
}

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
fake_inspect() {
    name="${@: -1}"
    # The status alone, as the engine prints it for --format {{.State.Status}}.
    if [[ "$*" == *'{{.State.Status}}'* ]]; then
        if [[ "$name" == "planned-box" || ( "$name" == phase5-* && "$name" != phase5-inspect ) ]]; then
            exit 1
        fi
        if [[ -n "${OTTER_FAKE_STOPPED:-}" && -z "${OTTER_FAKE_READY_FILE:-}" ]]; then
            printf 'exited\n'
        else
            printf 'running\n'
        fi
        exit 0
    fi
    if [[ "$name" == "phase5-inspect" ]]; then
        printf '%s\n' '[{"Id":"cid","Created":"2026-01-01T00:00:00Z","Image":"imgid","State":{"Status":"running"},"Config":{"Image":"alpine","Hostname":"otter-smoke","Labels":{"otter.unshare_host_fs":"1"},"Env":["HOME=/home/otter-smoke"]},"HostConfig":{}}]'
        exit 0
    fi
    anchor="$HOME/.local/share/otter/containers/${OTTER_FAKE_ANCHOR_PREFIX:-podman-}$name"
    if [[ "$name" == "planned-box" || "$name" == phase5-* ]]; then
        # The defaults checks use the new box's anchor to simulate create.
        [[ "$name" == phase5-defaults-* && -L "$anchor" ]] || exit 1
    fi
    if [[ -n "${OTTER_FAKE_PRIVATE_IMAGE:-}" ]]; then
        printf '%s\n' '[{"Id":"0123456789abcdef0123456789abcdef01234567","Created":"2026-01-01T00:00:00Z","Image":"imgid","State":{"Status":"running"},"Config":{"Image":"localhost/otter/podman-otter-smoke:latest","Hostname":"otter-smoke","Labels":{"otter.private_image":"localhost/otter/podman-otter-smoke:latest"},"Env":["HOME=/home/otter-smoke"]},"HostConfig":{}}]'
        exit 0
    fi
    # With OTTER_FAKE_ANCHOR, the container mounts its home anchor; it is
    # another box, with no host record and so unlocked.
    if [[ -n "${OTTER_FAKE_ANCHOR:-}" ]]; then
        status=running
        [[ -n "${OTTER_FAKE_STOPPED:-}" ]] && status=exited
        rootful=0
        [[ "${OTTER_FAKE_ANCHOR_PREFIX:-}" == rootful-* ]] && rootful=1
        printf '[{"Id":"89abcdef0123456789abcdef0123456789abcdef","Created":"2026-01-01T00:00:00Z","Image":"imgid","State":{"Status":"%s"},"Config":{"Image":"alpine","Hostname":"otter-smoke","Labels":{"otter.rootful":"%s"},"Env":["HOME=/home/otter-smoke"]},"HostConfig":{},"Mounts":[{"Source":"%s","Destination":"/home/otter-smoke"}]}]\n' \
            "$status" "$rootful" "$anchor"
        exit 0
    fi
    if [[ -n "${OTTER_FAKE_STOPPED:-}" ]]; then
        printf '%s\n' '[{"Id":"0123456789abcdef0123456789abcdef01234567","Image":"imgid","State":{"Status":"exited"},"Config":{"Image":"alpine","Hostname":"otter-smoke"},"HostConfig":{}}]'
        exit 0
    fi
    printf '%s\n' '[{"Id":"0123456789abcdef0123456789abcdef01234567","Created":"2026-01-01T00:00:00Z","Image":"imgid","State":{"Status":"running"},"Config":{"Image":"alpine","Hostname":"otter-smoke","Labels":{},"Env":["HOME=/home/otter-smoke"]},"HostConfig":{}}]'
}
case "${1:-}" in
    ps)
        if [[ "${0##*/}" == podman ]]; then
            printf '%s\n' '[{"ID":"0123456789abcdef0123456789abcdef01234567","Image":"docker.io/library/alpine:latest","Names":["otter-smoke"],"Status":"Up 5 minutes","Labels":{"otter.managed_container":"1"}}]'
        else
            printf '%s\n' '{"ID":"0123456789abcdef0123456789abcdef01234567","Image":"docker.io/library/alpine:latest","Names":"otter-smoke","Status":"Up 5 minutes","Labels":"otter.managed_container=1"}'
        fi
        ;;
    info)
        [[ "${0##*/}" == docker ]] || exit 1
        printf 'name=rootless\n'
        ;;
    image)
        case "${2:-}" in
            ls)
                printf '%s\n' '[]'
                ;;
            inspect)
                # A phase5 box's private image exists once clone commits it.
                if [[ "${!#}" == localhost/otter/podman-phase5-* ]] &&
                    ! grep -Eq "^container commit --pause=false [0-9a-f]+ ${!#}\$" "${OTTER_FAKE_MANAGER_LOG:-/dev/null}"; then
                    exit 1
                fi
                # A private image is its own image unless OTTER_FAKE_PRIVATE_IMAGE=used.
                if [[ "${!#}" == localhost/otter/* && "${OTTER_FAKE_PRIVATE_IMAGE:-}" != used ]]; then
                    printf '%s\n' '[{"Id":"privid","Os":"linux","Architecture":"amd64","Config":{"Labels":{}}}]'
                else
                    printf '%s\n' '[{"Id":"imgid","Os":"linux","Architecture":"amd64","Config":{"Labels":{}}}]'
                fi
                ;;
            *)
                printf 'unexpected fake podman image call: %s\n' "$*" >&2
                exit 1
                ;;
        esac
        ;;
    stop|rm)
        # A slow engine lets the checks observe otter's operation states.
        sleep "${OTTER_FAKE_SLOW:-0}"
        ;;
    start|pause|pull|rmi|untag)
        ;;
    container)
        case "${2:-}" in
            commit) ;;
            inspect) fake_inspect "$@" ;;
            *)
                printf 'unexpected fake podman container call: %s\n' "$*" >&2
                exit 1
                ;;
        esac
        ;;
    create)
        if [[ -n "${OTTER_FAKE_CREATE_FAIL:-}" ]]; then
            printf 'engine refused to create the container\n' >&2
            exit 1
        fi
        ;;
    cp)
        # "cp -- - name:/usr/lib/" streams the marker files in as a tar.
        if [[ "${3:-}" == - ]]; then
            if [[ -n "${OTTER_FAKE_CP_FAIL:-}" ]]; then
                printf 'engine failed to copy into the container\n' >&2
                exit 1
            fi
            cat > "${OTTER_FAKE_CP_TAR:-/dev/null}"
        fi
        # "cp -- name:/usr/lib/otter/markers -" reads them back.
        if [[ "${3:-}" == *:/usr/lib/otter/markers && "${4:-}" == - ]]; then
            if [[ -n "${OTTER_FAKE_MARKERS_FAIL:-}" && "${3%%:*}" == otter-smoke ]]; then
                printf 'engine failed to read markers\n' >&2
                exit 1
            fi
            if [[ "${3%%:*}" == phase5-inspect ]]; then
                cat "${OTTER_FAKE_MARKER_SOURCE%.tar}-clone.tar"
            else
                cat "$OTTER_FAKE_MARKER_SOURCE"
            fi
        fi
        ;;
    exec)
        # With OTTER_FAKE_READY_FILE set, setup is done once that file exists.
        if [[ -n "${OTTER_FAKE_READY_FILE:-}" ]]; then
            if [[ "$*" == *'test -f /usr/lib/otter/container.ready'* ]]; then
                [[ -e "$OTTER_FAKE_READY_FILE" ]]
                exit
            fi
            if [[ "${3:-}" == sh && "${7:-}" == /usr/lib/otter/container.ready ]]; then
                [[ -e "$OTTER_FAKE_READY_FILE" ]] || exit 1
                date +%s
                exit 0
            fi
            if [[ "${3:-}" == test && "${4:-}" == -d && "${5:-}" == /usr/lib/otter ]]; then
                exit 0
            fi
        fi
        # The state resolver's setup check on running containers: ready.
        if [[ "${3:-}" == "sh" && "$*" == *'test -f /usr/lib/otter/container.ready && [ ! -f /usr/lib/otter/container.borked ]'* ]]; then
            exit 0
        fi
        if [[ -n "${OTTER_FAKE_ENTER_EXIT:-}" ]]; then
            if [[ "$*" == *'test -f /usr/lib/otter/container.ready'* ]]; then
                exit 0
            fi
            if [[ "${@: -1}" == otter-fake-enter-command ]]; then
                printf 'entered\n'
                exit "$OTTER_FAKE_ENTER_EXIT"
            fi
        fi
        if [[ "${3:-}" == "mkdir" && "${4:-}" == "-p" ]]; then
            exit 0
        fi
        if [[ "${3:-}" == "rm" && "${4:-}" == "-rf" ]]; then
            exit 0
        fi
        if [[ "${4:-}" == "sh" && "${5:-}" == "-c" ]]; then
            exit 0
        fi
        printf 'unexpected fake podman exec call: %s\n' "$*" >&2
        exit 1
        ;;
    logs)
        ;;
    update)
        ;;
    *)
        printf 'unexpected fake podman call: %s\n' "$*" >&2
        exit 1
        ;;
esac
STUB

# Every fake container reads back the same, complete set of marker files.
export OTTER_FAKE_MARKER_SOURCE="$SCRATCH/fake-markers.tar"
python3 - "$OTTER_FAKE_MARKER_SOURCE" <<'PY'
import io
import sys
import tarfile

markers = {
    "platform": "",
    "volumes": "",
    "oci-image": "docker.io/library/alpine:latest\n",
    "extra-packages": "",
    "pre-init-hooks": "",
    "post-init-hooks": "",
    "additional-flags": "",
    "bootstrapped": "",
    "cloned-from": "",
}
base = sys.argv[1].removesuffix(".tar")
for path, origin in ((sys.argv[1], ""), (base + "-clone.tar", "dev\nimage\n")):
    markers["cloned-from"] = origin
    with tarfile.open(path, "w") as archive:
        for name, content in markers.items():
            data = content.encode()
            info = tarfile.TarInfo("markers/" + name)
            info.size = len(data)
            archive.addfile(info, io.BytesIO(data))
PY
chmod 0755 "$FAKE_BIN/podman"

# Additional deterministic engines for `list --all-managers`. The duplicate
# otter-smoke name verifies that rows are not deduplicated across managers,
# and the foreign nerdctl container verifies the otter-only filter.
cat > "$FAKE_BIN/nerdctl" <<'STUB'
#!/bin/bash
# shellcheck shell=bash
set -euo pipefail
if [[ "${1:-}" == "exec" && "$*" == *'test -f /usr/lib/otter/container.ready'* ]]; then
    exit 0
fi
if [[ "${1:-}" == "ps" ]]; then
    printf '%s\n' '{"ID":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","Image":"docker.io/library/ubuntu:latest","Names":"otter-smoke","Status":"Up 3 minutes","Labels":"otter.managed_container=1"}' '{"ID":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","Image":"docker.io/library/busybox:latest","Names":"foreign","Status":"Up 4 minutes","Labels":""}'
    exit 0
fi
printf 'unexpected fake nerdctl call: %s\n' "$*" >&2
exit 1
STUB
cat > "$FAKE_BIN/docker" <<'STUB'
#!/bin/bash
# shellcheck shell=bash
set -euo pipefail
if [[ -n "${OTTER_FAKE_DOCKER_FAIL:-}" ]]; then
    printf 'engine unavailable\n' >&2
    exit 1
fi
if [[ -n "${OTTER_FAKE_DOCKER_EMPTY:-}" && "${1:-}" == "ps" ]]; then
    exit 0
fi
if [[ "${1:-}" == "ps" ]]; then
    printf '%s\n' '{"ID":"cccccccccccccccccccccccccccccccccccccccc","Image":"docker.io/library/postgres:latest","Names":"db","Status":"Exited 1 hour ago","Labels":"otter.managed_container=1"}'
    exit 0
fi
printf 'unexpected fake docker call: %s\n' "$*" >&2
exit 1
STUB
cat > "$FAKE_BIN/otter-fake-escalator" <<'STUB'
#!/bin/bash
# shellcheck shell=bash
exec "$@"
STUB
chmod 0755 "$FAKE_BIN/nerdctl" "$FAKE_BIN/docker" "$FAKE_BIN/otter-fake-escalator"
export PATH="$FAKE_BIN:$PATH"
FAKE_ESCALATOR="$FAKE_BIN/otter-fake-escalator"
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
        show_output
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

expect_pre_envelope_fail() {
    local name="$1"
    local needle="$2"
    shift 2
    printf '  $ %s (expected pre-envelope failure)\n' "$*"
    if "$@" >"$OUT" 2>"$ERR"; then
        fail "$name (unexpected success)"
    fi
    if [[ -s "$OUT" ]]; then
        fail "$name (stdout must stay empty before an envelope)"
    fi
    if grep -Fq -- "$needle" "$ERR"; then
        pass "$name"
    else
        printf 'FAIL %s (missing expected error: %s)\n' "$name" "$needle" >&2
        show_output
        return 1
    fi
}

expect_apply_json() {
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
    sys.exit("unexpected stderr for successful JSON apply: " + err)
data = json.loads(out)
required = {"ok", "dry_run", "command", "summary", "results", "errors"}
if set(data) != required:
    sys.exit("unexpected envelope keys: " + repr(sorted(data)))
summary = data["summary"]
expected = {"targets", "would_change", "changed", "unchanged", "skipped", "failed"}
if set(summary) != expected:
    sys.exit("unexpected summary keys: " + repr(sorted(summary)))
if data["dry_run"] is not False or data["errors"] != []:
    sys.exit("invalid apply envelope")
if summary["targets"] != len(data["results"]):
    sys.exit("target count mismatch")
PY
    pass "$name"
}

expect_failed_apply_json() {
    local name="$1"
    shift
    printf '  $ %s (expected failed envelope)\n' "$*"
    if "$@" >"$OUT" 2>"$ERR"; then
        fail "$name (unexpected success)"
    fi
    python3 - "$OUT" <<'PY'
import json
import sys

out = open(sys.argv[1], encoding="utf-8").read()
if "\x1b" in out:
    sys.exit("ANSI escape in JSON stdout")
data = json.loads(out)
required = {"ok", "dry_run", "command", "summary", "results", "errors"}
if set(data) != required:
    sys.exit("unexpected envelope keys: " + repr(sorted(data)))
if data["ok"] is not False or data["dry_run"] is not False:
    sys.exit("failed apply envelope must be ok:false and dry_run:false")
if data["errors"] != []:
    sys.exit("per-target rows must be authoritative, got scope errors: " + repr(data["errors"]))
if not data["results"]:
    sys.exit("failed apply envelope must keep its target rows")
PY
    pass "$name"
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
    if line.startswith("container inspect "):
        verb = "inspect"
    if verb not in {"ps", "image", "inspect", "cp"}:
        sys.exit("forbidden manager call in plan mode: " + line)
    if verb == "cp" and not line.endswith(":/usr/lib/otter/markers -"):
        sys.exit("plan mode copied something other than the markers out: " + line)
PY
    pass "$name"
}

snapshot_tree() {
    find "$HOME_DIR" "$XDG_DIR" -printf '%p %y %s\n' 2>/dev/null | sort
}

printf '==> local CLI smoke checks (%s)\n' "$OTTER"

expect_ok 'root help' 'otter ⟮command⟯' "$OTTER" --help
expect_ok 'root help alias' 'Create, manage & run every OS from one terminal' "$OTTER" help
expect_ok 'version fields' 'go version' "$OTTER" --version
expect_ok 'version build time' 'build time' "$OTTER" --version
expect_ok 'bash completion' '__otter_init_completion' "$OTTER" completion bash
expect_ok 'fish completion' '__otter_perform_completion' "$OTTER" completion fish
expect_ok 'zsh completion' '#compdef otter' "$OTTER" completion zsh

expect_ok 'list --json' '"name": "otter-smoke"' "$OTTER" --container-manager=podman list --json
expect_ok 'list alias --json' '"state": "running"' "$OTTER" --container-manager=podman ls --json
expect_ok 'list table shows the STATE column' 'STATE' "$OTTER" --container-manager=podman list
"$OTTER" --container-manager=podman list > "$OUT" 2>&1
! grep -q 'STATUS\|Up 5 minutes' "$OUT" || fail 'list table must not show engine status text'
pass 'list table shows only otter states'

cat > "$SCRATCH/default-list-expected.json" <<'JSON'
[
  {
    "id": "0123456789abcdef0123456789abcdef01234567",
    "name": "otter-smoke",
    "state": "running",
    "image": "docker.io/library/alpine:latest",
    "ephemeral": null
  }
]
JSON
"$OTTER" --container-manager=podman list --json > "$OUT"
cmp -s "$OUT" "$SCRATCH/default-list-expected.json" ||
    fail 'default list --json changed'
pass 'default list --json stays byte-identical'

"$OTTER" index list --json > "$OUT" 2> "$ERR"
python3 - "$OUT" "$ERR" "$HOME_DIR" <<'PY'
import json
import os
import sys

out = open(sys.argv[1], encoding="utf-8").read()
err = open(sys.argv[2], encoding="utf-8").read()
home = sys.argv[3]
if "\x1b" in out:
    sys.exit("ANSI escape in index list JSON stdout")
if err:
    sys.exit("unexpected stderr for index list --json: " + err)
if not out.endswith("\n") or out.endswith("\n\n"):
    sys.exit("index list JSON must end with exactly one newline")
records = json.loads(out)
if not isinstance(records, list) or len(records) != 1:
    sys.exit("index list --json must be one bare array with one record")
record = records[0]
if list(record) != ["version", "path", "source", "kind", "owner"]:
    sys.exit("unexpected index list record key order: " + repr(list(record)))
if list(record["owner"]) != ["container", "manager", "rootful"]:
    sys.exit("unexpected index list owner key order: " + repr(list(record["owner"])))
expected_path = os.path.join(home, ".local", "bin", "missing-export")
if record != {
    "version": 1,
    "path": expected_path,
    "source": "/usr/bin/true",
    "kind": "binary",
    "owner": {"container": "planned-box", "manager": "podman", "rootful": False},
}:
    sys.exit("unexpected index list record: " + repr(record))
PY
pass 'index list --json has the frozen bare-array shape'

APP_DIR="$HOME_DIR/.local/share/applications"
APP_LAUNCHER="$APP_DIR/otter-test.desktop"
mkdir -p "$APP_DIR"
cat > "$APP_LAUNCHER" <<'DESKTOP'
[Desktop Entry]
Type=Application
Name=Otter test
Exec=/usr/bin/true
X-Otter-Export=app
X-Otter-Container=planned-box
X-Otter-Manager=podman
X-Otter-Rootful=false
X-Otter-Source=/usr/share/applications/otter-test.desktop
DESKTOP
cat > "$FAKE_BIN/gio" <<'GIO'
#!/usr/bin/env bash
set -eu
[[ "$#" == 2 && "$1" == launch ]]
printf '%s\n' "$2" > "$OTTER_FAKE_GIO_LOG"
# A desktop app can retain the launcher's output descriptors for its lifetime.
sleep 15 &
printf '%s\n' "$!" > "$OTTER_FAKE_GIO_LOG.pid"
GIO
chmod +x "$FAKE_BIN/gio"
export OTTER_FAKE_GIO_LOG="$SCRATCH/gio.log"
expect_fail 'index launch refuses an unindexed desktop entry' 'not recorded in the export index' \
    "$OTTER" index launch "$APP_LAUNCHER"
[[ ! -e "$OTTER_FAKE_GIO_LOG" ]] || fail 'unindexed launcher was opened'
APP_RECORD="$EXPORT_INDEX/podman/rootless/planned-box/otter-test.json"
python3 - "$APP_RECORD" "$APP_LAUNCHER" <<'PY'
import json
import pathlib
import sys

destination, path = sys.argv[1:]
record = {
    "version": 1, "kind": "app", "path": path,
    "source": "/usr/share/applications/otter-test.desktop",
    "owner": {"container": "planned-box", "manager": "podman", "rootful": False},
}
pathlib.Path(destination).write_text(json.dumps(record), encoding="utf-8")
PY
launch_status=0
timeout 5 "$OTTER" index launch "$APP_LAUNCHER" > "$OUT" 2> "$ERR" || launch_status=$?
if [[ -s "$OTTER_FAKE_GIO_LOG.pid" ]]; then
    kill "$(cat "$OTTER_FAKE_GIO_LOG.pid")" 2>/dev/null || true
fi
[[ "$launch_status" == 0 ]] ||
    { show_output; fail "index launch waited on or failed to open an indexed application ($launch_status)"; }
[[ "$(cat "$OTTER_FAKE_GIO_LOG")" == "$APP_LAUNCHER" ]] || fail 'index launch opened a different file'
pass 'index launch opens an indexed application'
rm -f "$APP_LAUNCHER" "$APP_RECORD" "$FAKE_BIN/gio"

expect_ok 'list --all-managers' 'MANAGER' "$OTTER" list --all-managers
cat > "$SCRATCH/all-managers-expected.json" <<'JSON'
{
  "ok": true,
  "dry_run": false,
  "command": "list",
  "results": [
    {
      "id": "cccccccccccccccccccccccccccccccccccccccc",
      "name": "db",
      "manager": "docker",
      "rootful": false,
      "state": "stopped",
      "image": "docker.io/library/postgres:latest"
    },
    {
      "id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      "name": "otter-smoke",
      "manager": "nerdctl",
      "rootful": false,
      "state": "running",
      "image": "docker.io/library/ubuntu:latest"
    },
    {
      "id": "0123456789abcdef0123456789abcdef01234567",
      "name": "otter-smoke",
      "manager": "podman",
      "rootful": false,
      "state": "running",
      "image": "docker.io/library/alpine:latest"
    }
  ],
  "errors": []
}
JSON
"$OTTER" list --all-managers --json > "$OUT" 2> "$ERR"
cmp -s "$OUT" "$SCRATCH/all-managers-expected.json" ||
    { diff -u "$SCRATCH/all-managers-expected.json" "$OUT" >&2 || :; fail 'list --all-managers --json changed'; }
[[ ! -s "$ERR" ]] || fail 'successful all-managers JSON wrote to stderr'
pass 'list --all-managers --json has the frozen envelope shape'

expect_pre_envelope_fail 'all-managers hidden manager conflict' \
    '--all-managers cannot be combined with --container-manager' \
    "$OTTER" --container-manager=podman list --all-managers --json

ROOTFUL_CONFIG="$SCRATCH/rootful-config"
mkdir -p "$ROOTFUL_CONFIG/otter"
cat > "$ROOTFUL_CONFIG/otter/otter.conf" <<'CONF'
[settings]
rootful = true
CONF
XDG_CONFIG_HOME="$ROOTFUL_CONFIG" "$OTTER" --sudo-command="$FAKE_ESCALATOR" \
    list --all-managers --json > "$OUT" 2> "$ERR"
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if any(row["rootful"] for row in data["results"]):
    raise SystemExit(0)
sys.exit("settings.rootful was not applied to all-manager scopes")
PY
XDG_CONFIG_HOME="$ROOTFUL_CONFIG" "$OTTER" --sudo-command="$FAKE_ESCALATOR" \
    list --all-managers --root=false --json > "$OUT" 2> "$ERR"
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["results"] and not any(row["rootful"] for row in data["results"]):
    raise SystemExit(0)
sys.exit("--root=false did not override settings.rootful")
PY
pass 'all-managers honors settings.rootful and --root=false'

SPARSE_BIN="$SCRATCH/sparse-bin"
mkdir -p "$SPARSE_BIN"
for engine in podman nerdctl; do
    sed '1s|.*|#!/bin/bash|' "$FAKE_BIN/$engine" > "$SPARSE_BIN/$engine"
    chmod 0755 "$SPARSE_BIN/$engine"
done
(
    export PATH="$SPARSE_BIN"
    output="$("$OTTER" list --all-managers --json 2> "$ERR")"
    case "$output" in
        *'"manager": "docker"'*) fail 'uninstalled docker was queried' ;;
        *) ;;
    esac
    case "$output" in
        *'"manager": "podman"'*) ;;
        *) fail 'installed podman was skipped' ;;
    esac
    case "$output" in
        *'"manager": "nerdctl"'*) ;;
        *) fail 'installed nerdctl was skipped' ;;
    esac
)
pass 'all-managers skips uninstalled engines'

if OTTER_FAKE_DOCKER_FAIL=1 "$OTTER" list --all-managers --json > "$OUT" 2> "$ERR"; then
    fail 'erroring manager scope unexpectedly succeeded'
fi
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if set(data) != {"ok", "dry_run", "command", "results", "errors"}:
    sys.exit("unexpected all-managers error envelope keys")
if data["ok"] is not False or data["dry_run"] is not False:
    sys.exit("failed listing must be ok:false and dry_run:false")
if not data["results"]:
    sys.exit("healthy scopes contributed no rows")
if len(data["errors"]) != 1:
    sys.exit("expected one failed scope error")
scope = data["errors"][0]
if set(scope) != {"manager", "rootful", "status_code", "detail"}:
    sys.exit("unexpected scope error shape")
if scope["manager"] != "docker" or scope["rootful"] is not False:
    sys.exit("wrong failed scope")
if scope["status_code"] != "manager_error":
    sys.exit("wrong scope status code")
if not scope["detail"].startswith("failed while listing containers: "):
    sys.exit("wrong scope detail prefix")
PY
grep -Fq 'one or more manager scopes failed' "$ERR" ||
    fail 'all-managers failure did not emit one aggregate diagnostic'
if grep -Fq 'engine unavailable' "$ERR"; then
    fail 'all-managers wrote a per-scope diagnostic to stderr'
fi
pass 'all-managers isolates failed scopes and emits a complete envelope'

expect_ok 'registry list --json' '"name": "ubuntu-lts"' "$OTTER" registry list --json

expect_apply_json 'registry pull --json apply' "$OTTER" --container-manager=podman registry pull --json ubuntu-lts
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "registry pull" or data["dry_run"] is not False:
    sys.exit("unexpected registry pull envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("registry pull apply must emit one row")
row = data["results"][0]
if row["action"] != "registry pull" or row["status"] != "changed":
    sys.exit("unexpected registry pull row: " + repr(row))
if row["manager"] != "podman" or row["rootful"] is not False:
    sys.exit("registry pull row must carry owner scope: " + repr(row))
PY
pass 'registry pull --json apply emits the envelope'

expect_apply_json 'registry remove --json apply' "$OTTER" --container-manager=podman registry remove --force --json ubuntu-lts
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "registry remove" or data["dry_run"] is not False:
    sys.exit("unexpected registry remove envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("registry remove apply must emit one row")
row = data["results"][0]
if row["action"] != "registry remove" or row["status"] != "changed":
    sys.exit("unexpected registry remove row: " + repr(row))
if row["manager"] != "podman" or row["rootful"] is not False:
    sys.exit("registry remove row must carry owner scope: " + repr(row))
PY
pass 'registry remove --json apply emits the envelope'

printf '  $ %s (expected failed envelope)\n' "$OTTER --container-manager=podman registry remove --json ubuntu-lts"
if "$OTTER" --container-manager=podman registry remove --json ubuntu-lts >"$OUT" 2>"$ERR"; then
    fail 'registry remove image_in_use unexpectedly succeeded'
fi
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["ok"] is not False or data["command"] != "registry remove":
    sys.exit("unexpected blocked-image envelope: " + repr(data))
if len(data["results"]) != 1 or data["summary"]["failed"] != 1:
    sys.exit("blocked image must fail one row: " + repr(data))
row = data["results"][0]
if row["status"] != "failed" or row["status_code"] != "image_in_use":
    sys.exit("unexpected blocked-image row: " + repr(row))
PY
pass 'registry remove --json reports image_in_use per target'

: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'remove --no-apply --json' "$OTTER" --container-manager=podman remove --no-apply --json otter-smoke
assert_manager_readonly 'remove plan uses only read-only manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'remove plan changed the filesystem'
pass 'remove plan made no filesystem changes'
expect_apply_json 'remove --json apply' "$OTTER" --container-manager=podman remove --json missing-box-for-json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "remove" or data["dry_run"] is not False:
    sys.exit("unexpected remove apply envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("remove apply must emit one row")
row = data["results"][0]
if row["name"] != "missing-box-for-json" or row["action"] != "remove":
    sys.exit("unexpected remove apply row: " + repr(row))
if row["status"] != "changed":
    sys.exit("missing-container cleanup must report changed: " + repr(row))
if row["manager"] != "podman" or row["rootful"] is not False:
    sys.exit("remove apply row must carry owner scope: " + repr(row))
PY
pass 'remove --json apply emits the envelope'
expect_failed_apply_json 'remove --json all locked' "$OTTER" --container-manager=podman remove --json otter-smoke

: > "$OTTER_FAKE_MANAGER_LOG"
with_unreadable_record expect_failed_apply_json 'remove with unreadable lock state' \
    "$OTTER" --container-manager=podman remove --json otter-smoke
if grep -Eq '^(stop|rm) ' "$OTTER_FAKE_MANAGER_LOG"; then
    fail 'remove changed a container with unreadable lock state'
fi
grep -Fq '"status_code": "lock_state_unknown"' "$OUT" ||
    fail 'remove did not report the unreadable lock state'

for command in lock unlock upgrade; do
    with_unreadable_record expect_failed_apply_json "$command with unreadable lock state" \
        "$OTTER" --container-manager=podman "$command" --json otter-smoke
    grep -Fq 'could not verify lock state' "$OUT" ||
        fail "$command did not report the unreadable lock state"
done
with_unreadable_record expect_fail 'inspect with unreadable lock state' \
    'could not verify lock state' "$OTTER" --container-manager=podman inspect --json otter-smoke
OTTER_FAKE_MARKERS_FAIL=1 OTTER_FAKE_STOPPED=1 expect_failed_apply_json 'backup with unreadable markers' \
    "$OTTER" --container-manager=podman backup --json --no-home --output "$SCRATCH/locked.ocb" otter-smoke
if ! grep -Fq '"status_code": "manager_error"' "$OUT" || ! grep -Fq 'read markers' "$OUT"; then
    fail 'backup did not report the unreadable markers'
fi
[[ ! -e "$SCRATCH/locked.ocb" ]] || fail 'backup wrote an archive with unreadable lock state'

# enter -- COMMAND keeps stdout to the command's own output and exits with
# its status.
for status in 0 7; do
    printf '  $ otter enter otter-smoke -- otter-fake-enter-command (exit %s)\n' "$status"
    set +e
    OTTER_FAKE_ENTER_EXIT="$status" "$OTTER" --container-manager=podman enter otter-smoke -- \
        otter-fake-enter-command > "$OUT" 2> "$ERR"
    got=$?
    set -e
    [[ "$got" == "$status" ]] || { show_output; fail "enter exited $got, expected $status"; }
    [[ "$(od -An -c "$OUT")" == "$(printf 'entered\n' | od -An -c)" ]] ||
        { show_output; fail "enter added output to the command's stdout (exit $status)"; }
    if grep -Fq 'ERROR' "$ERR"; then
        show_output
        fail "enter reported an error for a command that exited $status"
    fi
    pass "enter -- command keeps stdout and exit status $status"
done

ENTER_BIN="$SCRATCH/enter-bin"
mkdir -p "$ENTER_BIN"
for manager in podman docker nerdctl; do
    ln -s "$FAKE_BIN/podman" "$ENTER_BIN/$manager"
done
OTTER_FAKE_ENTER_EXIT=7 python3 - "$OTTER" "$OTTER_FAKE_MANAGER_LOG" "$FAKE_ESCALATOR" "$ENTER_BIN" <<'PY'
import os
import pathlib
import pty
import subprocess
import sys

log = pathlib.Path(sys.argv[2])
engine_env = {**os.environ, "PATH": sys.argv[4] + os.pathsep + os.environ["PATH"]}


def check_enter(manager, root, no_tty):
    flags = [f"--root={str(root).lower()}"]
    if no_tty:
        flags.append("--no-tty")
    offset = log.stat().st_size
    master, slave = pty.openpty()
    try:
        result = subprocess.run(
            [sys.argv[1], f"--container-manager={manager}", f"--sudo-command={sys.argv[3]}", "enter", *flags,
             "otter-smoke", "--", "otter-fake-enter-command"],
            stdin=slave, stdout=slave, stderr=subprocess.PIPE, text=True, timeout=10, env=engine_env,
        )
    finally:
        os.close(slave)
        os.close(master)
    if result.returncode != 7:
        sys.exit(f"{manager} enter {flags} returned {result.returncode}, expected 7: {result.stderr}")
    calls = log.read_bytes()[offset:].decode().splitlines()
    exec_args = next(line.split() for line in calls if line.endswith(" otter-fake-enter-command"))
    if ("--tty" in exec_args) == no_tty:
        sys.exit(f"{manager} enter {flags} allocated the wrong terminal: {exec_args}")
    if "--interactive" not in exec_args or "--detach" in exec_args:
        sys.exit(f"{manager} enter {flags} did not stay in the foreground: {exec_args}")


for manager in ("podman", "docker", "nerdctl"):
    for root in (False, True):
        for no_tty in (False, True):
            check_enter(manager, root, no_tty)
PY
pass 'enter --no-tty keeps foreground behavior in all six fake manager modes'

# enter on a container still setting up: refused without --wait; --wait
# waits for setup, then enters.
READY_FILE="$SCRATCH/otter-smoke.ready"
printf '  $ otter enter otter-smoke (setup not finished)\n'
if OTTER_FAKE_READY_FILE="$READY_FILE" OTTER_FAKE_ENTER_EXIT=0 "$OTTER" --container-manager=podman \
    enter otter-smoke -- otter-fake-enter-command > "$OUT" 2> "$ERR"; then
    show_output
    fail 'enter without --wait entered a container still setting up'
fi
grep -Fq "container 'otter-smoke' is initializing, please wait" "$ERR" ||
    { show_output; fail 'enter without --wait did not report initializing'; }
pass 'enter without --wait refuses a container still setting up'
for wait_flag in --wait -w; do
    printf '  $ otter enter %s otter-smoke (setup finishes after 1 s)\n' "$wait_flag"
    ( sleep 1 && : > "$READY_FILE" ) &
    ready_pid=$!
    OTTER_FAKE_READY_FILE="$READY_FILE" OTTER_FAKE_ENTER_EXIT=0 "$OTTER" --container-manager=podman \
        enter "$wait_flag" otter-smoke -- otter-fake-enter-command > "$OUT" 2> "$ERR" ||
        { show_output; fail "enter $wait_flag failed"; }
    wait "$ready_pid"
    [[ "$(cat "$OUT")" == entered ]] || { show_output; fail "enter $wait_flag did not enter after setup"; }
    pass "enter $wait_flag waits for setup, then enters"
    mv "$READY_FILE" "$READY_FILE.done"
done

: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'assemble create --no-apply --json' "$OTTER" --container-manager=podman assemble create --no-apply --json --file "$MANIFEST" planned-box
assert_manager_readonly 'assemble create plan uses only read-only manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'assemble create plan changed the filesystem'
pass 'assemble create plan made no filesystem changes'
: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'assemble remove --no-apply --json' "$OTTER" --container-manager=podman assemble remove --no-apply --json --file "$MANIFEST" otter-smoke
assert_manager_readonly 'assemble remove plan uses only read-only manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'assemble remove plan changed the filesystem'
pass 'assemble remove plan made no filesystem changes'

expect_action_json 'assemble previews a selected box from stdin' "$OTTER" --container-manager=podman \
    assemble create --no-apply --rootless-only --json --file - planned-box < "$MANIFEST"
python3 - "$OUT" <<'PY'
import json
import sys

plan = json.loads(open(sys.argv[1], encoding="utf-8").read())
assert plan["dry_run"] and [row["name"] for row in plan["results"]] == ["planned-box"]
PY

cat > "$SCRATCH/rootful.toml" <<'TOML'
[[container]]
name = "planned-box"
image = "alpine"
[container.settings]
rootful = true
TOML
for action in create remove; do
    : > "$OTTER_FAKE_MANAGER_LOG"
    expect_fail "assemble $action refuses rootful boxes in rootless-only mode" \
        'rootful boxes are forbidden by --rootless-only' "$OTTER" --container-manager=podman \
        assemble "$action" --rootless-only --file - planned-box < "$SCRATCH/rootful.toml"
    [[ ! -s "$OTTER_FAKE_MANAGER_LOG" ]] || fail "assemble $action contacted an engine for a forbidden box"
done

: > "$OTTER_FAKE_MANAGER_LOG"
snapshot_tree > "$SCRATCH/fs.before"
expect_action_json 'index prune --no-apply --json' "$OTTER" index prune --no-apply --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "index prune":
    sys.exit("unexpected index prune command: " + data["command"])
if len(data["results"]) != 1:
    sys.exit("index prune must emit one host-scope row")
result = data["results"][0]
want = "stale_records=1 orphan_files=1 orphan_icons=1 temp_artifacts=1 empty_dirs=3"
if result["detail"] != want:
    sys.exit("unexpected prune detail: " + result["detail"])
PY
pass 'index prune plan reports every prune counter'
assert_manager_readonly 'index prune plan makes no manager calls'
snapshot_tree > "$SCRATCH/fs.after"
diff -u "$SCRATCH/fs.before" "$SCRATCH/fs.after" >/dev/null || fail 'index prune plan changed the filesystem'
pass 'index prune plan made no filesystem changes'
expect_fail 'unknown command' "No help topic for 'frobnicate'" "$OTTER" frobnicate
expect_fail 'unknown flag' 'flag provided but not defined' "$OTTER" --not-a-real-flag
expect_fail 'inspect arity' 'too many arguments' "$OTTER" inspect a b
expect_fail 'registry pull without target' 'specify at least one image name' "$OTTER" registry pull
expect_fail 'assemble without manifest' 'manifest path is required' "$OTTER" assemble create

expect_apply_json 'index rebuild --json' "$OTTER" index rebuild --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "index rebuild":
    sys.exit("unexpected index rebuild command: " + data["command"])
if len(data["results"]) != 1:
    sys.exit("index rebuild must emit one host-scope row")
row = data["results"][0]
if row["name"] != "exports" or row["manager"] != "host":
    sys.exit("unexpected index rebuild row identity: " + repr(row))
if row["action"] != "rebuild":
    sys.exit("unexpected index rebuild action: " + row["action"])
if row["status"] not in ("changed", "unchanged"):
    sys.exit("unexpected index rebuild status: " + row["status"])
if not row["detail"].startswith("added="):
    sys.exit("unexpected index rebuild detail: " + row["detail"])
PY
pass 'index rebuild --json emits the apply envelope'

expect_apply_json 'index delete --json' "$OTTER" index delete --json "$EXPORT_BIN/orphan-export"
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "index delete":
    sys.exit("unexpected index delete command: " + data["command"])
if len(data["results"]) != 1:
    sys.exit("index delete must emit one row")
row = data["results"][0]
if row["name"] != "orphan-export" or row["action"] != "delete":
    sys.exit("unexpected index delete row: " + repr(row))
if row["status"] != "changed":
    sys.exit("index delete must report changed: " + repr(row))
if row["manager"] != "podman" or row["rootful"] is not False:
    sys.exit("index delete must report the export owner: " + repr(row))
PY
pass 'index delete --json emits the apply envelope'

expect_apply_json 'index delete --json absent' "$OTTER" index delete --json "$HOME_DIR/.local/bin/not-an-export"
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if len(data["results"]) != 1 or data["results"][0]["status"] != "unchanged":
    sys.exit("absent index delete must report unchanged: " + repr(data["results"]))
PY
pass 'index delete --json reports absent export as unchanged'

expect_apply_json 'index prune --json apply' "$OTTER" index prune --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "index prune" or data["dry_run"] is not False:
    sys.exit("unexpected index prune apply envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("index prune apply must emit one host-scope row")
row = data["results"][0]
if row["status"] not in ("changed", "unchanged"):
    sys.exit("unexpected index prune apply status: " + row["status"])
PY
pass 'index prune --json apply emits the envelope'

printf '  $ %s\n' "$OTTER --container-manager=podman assemble create --json --file $MANIFEST otter-smoke"
if "$OTTER" --container-manager=podman assemble create --json --file "$MANIFEST" otter-smoke >"$OUT" 2>"$ERR"; then
    fail 'assemble create apply envelope should report the existing box'
fi
python3 - "$OUT" "$ERR" <<'PY'
import json
import sys

out = open(sys.argv[1], encoding="utf-8").read()
if "\x1b" in out:
    sys.exit("ANSI escape in assemble create JSON stdout")
err = open(sys.argv[2], encoding="utf-8").read()
if "INFO" in err or "large images may take a while" in err:
    sys.exit("human INFO log in assemble create JSON stderr: " + repr(err))
data = json.loads(out)
if data["command"] != "assemble create" or data["dry_run"] is not False:
    sys.exit("unexpected assemble create apply envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("assemble create apply must emit one row")
row = data["results"][0]
if row["name"] != "otter-smoke" or row["action"] != "create":
    sys.exit("unexpected assemble create apply row: " + repr(row))
if row["status"] != "failed" or row["status_code"] != "invalid_state":
    sys.exit("existing box must fail with invalid_state: " + repr(row))
PY
pass 'assemble create --json apply emits the failure envelope'

expect_apply_json 'assemble remove --json apply' "$OTTER" --container-manager=podman assemble remove --json --file "$MANIFEST" planned-box
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "assemble remove" or data["dry_run"] is not False:
    sys.exit("unexpected assemble remove apply envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("assemble remove apply must emit one row")
row = data["results"][0]
if row["name"] != "planned-box" or row["action"] != "remove":
    sys.exit("unexpected assemble remove apply row: " + repr(row))
if row["status"] != "changed":
    sys.exit("missing box cleanup must report changed: " + repr(row))
if row["manager"] != "podman" or row["rootful"] is not False:
    sys.exit("assemble remove row must carry owner scope: " + repr(row))
PY
pass 'assemble remove --json apply emits the envelope'

# otter-smoke ends locked, so upgrade skips it.
for batch_cmd in start stop restart pause unlock lock upgrade; do
    if [[ "$batch_cmd" == "upgrade" ]]; then
        expect_failed_apply_json "$batch_cmd --json apply" "$OTTER" --container-manager=podman "$batch_cmd" --json otter-smoke
    else
        expect_apply_json "$batch_cmd --json apply" "$OTTER" --container-manager=podman "$batch_cmd" --json otter-smoke
    fi
    python3 - "$OUT" "$batch_cmd" <<'PY'
import json
import sys

out_path, command = sys.argv[1:]
data = json.load(open(out_path, encoding="utf-8"))
if data["command"] != command or data["dry_run"] is not False:
    sys.exit("unexpected batch apply envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("batch apply must emit one row")
row = data["results"][0]
if row["name"] != "otter-smoke" or row["action"] != command:
    sys.exit("unexpected batch apply row: " + repr(row))
if row["status"] not in ("changed", "skipped"):
    sys.exit("unexpected batch apply status: " + repr(row))
if row["manager"] != "podman" or row["rootful"] is not False:
    sys.exit("batch apply row must carry owner scope: " + repr(row))
PY
    pass "$batch_cmd --json apply emits the envelope"
done

# list, lock and unlock read a stopped box's lock and policy from its host
# record: they never copy markers out of it, which on rootless nerdctl
# would start it.
: > "$OTTER_FAKE_MANAGER_LOG"
for command in list unlock lock; do
    if [[ "$command" == list ]]; then
        OTTER_FAKE_STOPPED=1 "$OTTER" --container-manager=podman list --json > "$OUT" 2>&1 ||
            fail "list on a stopped box failed: $(cat "$OUT")"
    else
        OTTER_FAKE_STOPPED=1 "$OTTER" --container-manager=podman "$command" --json otter-smoke > "$OUT" 2>&1 ||
            fail "$command on a stopped box failed: $(cat "$OUT")"
    fi
done
if grep -q '^cp ' "$OTTER_FAKE_MANAGER_LOG"; then
    fail "list, lock or unlock copied markers out of a stopped box: $(grep '^cp ' "$OTTER_FAKE_MANAGER_LOG")"
fi
pass 'list, lock and unlock never copy out of a stopped box'

# watch_states PID: poll otter-smoke's list state every 0.2 s (at most 20 s)
# while PID runs; print each distinct state seen.
watch_states() {
    local pid="$1" i state seen=""
    for ((i = 0; i < 100; i++)); do
        state="$("$OTTER" --container-manager=podman list --json |
            python3 -c 'import json,sys; print(next(r["state"] for r in json.load(sys.stdin) if r["name"]=="otter-smoke"))')"
        [[ " $seen " == *" $state "* ]] || seen="$seen $state"
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.2
    done
    printf '%s\n' "$seen"
}
list_state() {
    "$OTTER" --container-manager=podman list --json |
        python3 -c 'import json,sys; print(next(r["state"] for r in json.load(sys.stdin) if r["name"]=="otter-smoke"))'
}

OTTER_FAKE_SLOW=2 "$OTTER" --container-manager=podman restart otter-smoke >/dev/null 2>&1 &
op_pid=$!
seen="$(watch_states "$op_pid")"
wait "$op_pid" || fail 'restart against the slow fake engine failed'
[[ " $seen " == *" restarting "* ]] || fail "restart never showed restarting (saw:$seen)"
[[ " $seen " != *" stopping "* && " $seen " != *" starting "* ]] ||
    fail "restart showed stopping/starting instead of restarting (saw:$seen)"
[[ "$(list_state)" == running ]] || fail 'state after restart is not running'
pass 'list reports restarting for the whole restart'

OTTER_FAKE_SLOW=2 "$OTTER" --container-manager=podman remove --force --bypass-lock otter-smoke >/dev/null 2>&1 &
op_pid=$!
seen="$(watch_states "$op_pid")"
wait "$op_pid" || fail 'remove against the slow fake engine failed'
[[ " $seen " == *" removing "* ]] || fail "remove never showed removing (saw:$seen)"
pass 'list reports removing while remove runs'

OTTER_FAKE_SLOW=5 "$OTTER" --container-manager=podman remove --force --bypass-lock otter-smoke >/dev/null 2>&1 &
op_pid=$!
for ((i = 0; i < 50; i++)); do
    [[ "$(list_state)" == removing ]] && break
    sleep 0.1
done
[[ "$(list_state)" == removing ]] || fail 'remove never showed removing before the kill'
kill -9 "$op_pid"
wait "$op_pid" 2>/dev/null || :
[[ "$(list_state)" != removing ]] || fail 'a killed remove left the container in removing'
pass 'a killed remove leaves no stale removing state'

expect_apply_json 'start --all --json zero targets' env OTTER_FAKE_DOCKER_EMPTY=1 "$OTTER" --container-manager=docker start --all --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "start" or data["ok"] is not True:
    sys.exit("unexpected zero-target envelope: " + repr(data))
if data["results"] != [] or data["errors"] != []:
    sys.exit("zero-target envelope must be empty: " + repr(data))
if data["summary"]["targets"] != 0 or data["summary"]["failed"] != 0:
    sys.exit("unexpected zero-target summary: " + repr(data["summary"]))
PY
pass 'start --all --json emits a zero-target envelope'

GE_HOME="$SCRATCH/entry-home"
GE_CONFIG="$SCRATCH/entry-config"
mkdir -p "$GE_HOME" "$GE_CONFIG"
expect_apply_json 'entry --json apply' env HOME="$GE_HOME" XDG_CONFIG_HOME="$GE_CONFIG" "$OTTER" --container-manager=podman entry --json otter-smoke
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "entry" or data["dry_run"] is not False:
    sys.exit("unexpected entry envelope: " + repr(data))
if len(data["results"]) != 1:
    sys.exit("entry apply must emit one row")
row = data["results"][0]
if row["name"] != "otter-smoke" or row["action"] != "entry":
    sys.exit("unexpected entry row: " + repr(row))
if row["status"] != "changed":
    sys.exit("unexpected entry status: " + repr(row))
if row["manager"] != "podman" or row["rootful"] is not False:
    sys.exit("entry row must carry owner scope: " + repr(row))
PY
pass 'entry --json apply emits the envelope'

expect_apply_json 'entry --delete --json apply' env HOME="$GE_HOME" XDG_CONFIG_HOME="$GE_CONFIG" "$OTTER" --container-manager=podman entry --delete --json otter-smoke
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
row = data["results"][0]
if row["status"] != "changed" or row["detail"] != "desktop entry removed":
    sys.exit("unexpected entry delete row: " + repr(row))
PY
pass 'entry --delete --json apply removes the entry'

expect_apply_json 'entry --delete --json unchanged' env HOME="$GE_HOME" XDG_CONFIG_HOME="$GE_CONFIG" "$OTTER" --container-manager=podman entry --delete --json otter-smoke
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
row = data["results"][0]
if row["status"] != "unchanged" or data["summary"]["unchanged"] != 1:
    sys.exit("unexpected entry unchanged row: " + repr(row))
PY
pass 'entry --delete --json reports unchanged for a missing entry'

# Settings CLI checks use their own config dir so the global
# "no configuration written" assertion below stays meaningful.
SETTINGS_HOME="$SCRATCH/settings-home"
SETTINGS_CONFIG="$SCRATCH/settings-config"
mkdir -p "$SETTINGS_HOME" "$SETTINGS_CONFIG"
ORIGINAL_HOME="$HOME"
ORIGINAL_XDG_CONFIG_HOME="$XDG_CONFIG_HOME"
export HOME="$SETTINGS_HOME"
export XDG_CONFIG_HOME="$SETTINGS_CONFIG"

expect_ok 'cfg list' 'shell=' "$OTTER" cfg list
expect_ok 'settings get' 'shell=' "$OTTER" settings get shell
expect_ok 'cfg get parity' 'shell=' "$OTTER" cfg get shell
expect_ok 'settings list --json' '"field": "shell"' "$OTTER" settings list --json

"$OTTER" settings list --json > "$SCRATCH/settings-list.json"
cat > "$SCRATCH/settings-list-expected.json" <<'JSON'
[
  {
    "section": "container",
    "field": "hostname",
    "kind": "text",
    "value": "",
    "description": "Default hostname for newly created containers, if --hostname isn't passed."
  },
  {
    "section": "container",
    "field": "name",
    "kind": "text",
    "value": "my-container",
    "description": "Default container name used when neither a name nor --image is given to otter create."
  },
  {
    "section": "container",
    "field": "home-prefix",
    "kind": "text",
    "value": "",
    "description": "Parent directory for a per-container home when otter create is run without --home."
  },
  {
    "section": "images",
    "field": "default",
    "kind": "text",
    "value": "ghcr.io/reynard-linux/ubuntu-otr:lts",
    "description": "Image used by otter create when --image isn't passed. Accepts a short registry name (see otter registry list) or a full image reference."
  },
  {
    "section": "images",
    "field": "always-pull",
    "kind": "toggle",
    "value": false,
    "description": "Pull the selected image on each otter create, even if it is already present."
  },
  {
    "section": "images",
    "field": "staleness-warn-threshold",
    "kind": "text",
    "value": "5",
    "description": "Build-count difference behind upstream at which otter warns about a stale local image. 0 disables warning.",
    "numeric": true
  },
  {
    "section": "images",
    "field": "staleness-autopull-threshold",
    "kind": "text",
    "value": "10",
    "description": "Build-count difference behind upstream at which otter auto-pulls instead of just warning. 0 disables auto-pull.",
    "numeric": true
  },
  {
    "section": "settings",
    "field": "shell",
    "kind": "text",
    "value": "",
    "description": "Default shell inside new containers: bash, zsh, fish, or nu.",
    "options": [
      "bash",
      "zsh",
      "fish",
      "nu"
    ]
  },
  {
    "section": "settings",
    "field": "init-system",
    "kind": "toggle",
    "value": false,
    "description": "Enable an init system (systemd) by default, as if --init were always passed."
  },
  {
    "section": "settings",
    "field": "rootful",
    "kind": "toggle",
    "value": false,
    "description": "Run containers as root by default, as if --root were always passed."
  },
  {
    "section": "settings",
    "field": "userns-nolimit",
    "kind": "toggle",
    "value": false,
    "description": "Disable the rootless uid/gid range limit for user namespaces by default."
  },
  {
    "section": "settings",
    "field": "home-mapping",
    "kind": "text",
    "value": "",
    "description": "How a home is shared on rootless docker/nerdctl: auto, acl (fast), fuse (exact ownership) or chown.",
    "options": [
      "auto",
      "acl",
      "fuse",
      "chown"
    ]
  },
  {
    "section": "settings",
    "field": "scripts-dir",
    "kind": "text",
    "value": "",
    "description": "Host directory where otter's provisioned helper scripts (otter-init, otter-export, otter-host-exec) are stored."
  },
  {
    "section": "settings",
    "field": "clean-path",
    "kind": "toggle",
    "value": false,
    "description": "Keep the container's native PATH when entering without adding the host PATH."
  },
  {
    "section": "settings",
    "field": "no-workdir",
    "kind": "toggle",
    "value": false,
    "description": "Start otter enter from the container's home directory by default."
  },
  {
    "section": "ephemeral",
    "field": "default-policy",
    "kind": "text",
    "value": "",
    "description": "Removal policy for otter dip without --rm-policy: exit, stop, boot, runs:N or idle:DURATION (like 2d)."
  },
  {
    "section": "preferences",
    "field": "container-manager",
    "kind": "text",
    "value": "autodetect",
    "description": "Which container manager to use: autodetect, podman, docker, or nerdctl.",
    "options": [
      "autodetect",
      "podman",
      "docker",
      "nerdctl"
    ]
  },
  {
    "section": "preferences",
    "field": "sudo-program",
    "kind": "text",
    "value": "autodetect",
    "description": "Privilege-escalation program used for --root operations. autodetect tries sudo, sudo-rs, doas, run0, then pkexec, in that order."
  },
  {
    "section": "preferences",
    "field": "no-entry",
    "kind": "toggle",
    "value": false,
    "description": "Skip desktop entry generation by default, as if --no-entry were always passed to otter create."
  },
  {
    "section": "preferences",
    "field": "rm-home",
    "kind": "toggle",
    "value": false,
    "description": "Remove an eligible custom home when running otter remove."
  }
]
JSON
cmp -s "$SCRATCH/settings-list.json" "$SCRATCH/settings-list-expected.json" ||
    fail 'settings list --json changed the frozen bridge bytes'
pass 'settings list --json preserves the frozen JSON bytes'

expect_fail 'settings --list-json removed' 'flag provided but not defined' \
    "$OTTER" settings --list-json
expect_fail 'settings --apply-json removed' 'flag provided but not defined' \
    "$OTTER" settings --apply-json

"$OTTER" settings get shell --json > "$SCRATCH/settings-get.json"
python3 - "$SCRATCH/settings-get.json" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
want = {"section", "field", "kind", "value", "description", "options"}
if set(data) != want:
    sys.exit("unexpected settings get shape: " + repr(sorted(data)))
if data["field"] != "shell" or data["kind"] != "text":
    sys.exit("unexpected settings get field: " + repr(data))
PY
pass 'settings get --json is one bare object'

expect_pre_envelope_fail 'settings get arity' 'expected exactly one settings field' \
    "$OTTER" settings get
expect_pre_envelope_fail 'settings get extra argument' 'expected exactly one settings field' \
    "$OTTER" settings get shell zsh
expect_pre_envelope_fail 'settings set arity' 'expected one or more field value pairs' \
    "$OTTER" settings set shell
expect_pre_envelope_fail 'settings set unknown field' 'unknown settings field "nope"' \
    "$OTTER" settings set hostname my-box nope value
expect_pre_envelope_fail 'settings set duplicate field' 'duplicate settings field "shell"' \
    "$OTTER" settings set shell zsh shell fish
expect_pre_envelope_fail 'settings set invalid value' 'must be one of: bash, zsh, fish, nu' \
    "$OTTER" settings set shell bogus
expect_pre_envelope_fail 'settings set invalid toggle' 'expects true or false' \
    "$OTTER" settings set init-system True
expect_pre_envelope_fail 'settings set empty numeric' 'must be a whole number' \
    "$OTTER" settings set staleness-warn-threshold ''
expect_pre_envelope_fail 'settings set negative numeric' 'must be a whole number' \
    "$OTTER" settings set staleness-autopull-threshold -1
# shellcheck disable=SC2088 # the literal "~" is the value under test
expect_pre_envelope_fail 'settings set relative scripts-dir' '"scripts-dir" must be an absolute path' \
    "$OTTER" settings set scripts-dir '~/otter-scripts'
expect_pre_envelope_fail 'settings set invalid hostname' '"hostname" must be a valid hostname' \
    "$OTTER" settings set hostname 'bad_host!'
expect_pre_envelope_fail 'settings set invalid container name' '"name" must be a valid container name' \
    "$OTTER" settings set name 'bad name'

expect_ok 'settings set human output' 'changed shell=zsh' \
    "$OTTER" settings set shell zsh init-system true
expect_ok 'settings set unchanged output' 'unchanged shell=zsh' \
    "$OTTER" cfg set shell zsh
expect_ok 'settings set empty text accepted' 'changed hostname=' \
    "$OTTER" settings set hostname ''
expect_ok 'settings get empty text' 'hostname=' "$OTTER" settings get hostname

expect_apply_json 'settings set --json' "$OTTER" settings set name probe-box no-entry false --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data["command"] != "settings set":
    sys.exit("unexpected settings set command: " + data["command"])
if data["summary"] != {
    "targets": 2,
    "would_change": 0,
    "changed": 1,
    "unchanged": 1,
    "skipped": 0,
    "failed": 0,
}:
    sys.exit("unexpected settings set summary: " + repr(data["summary"]))
if [row["action"] for row in data["results"]] != ["settings set", "settings set"]:
    sys.exit("unexpected settings set actions")
if [row["name"] for row in data["results"]] != ["name", "no-entry"]:
    sys.exit("settings set rows are not in argv order")
for row in data["results"]:
    if "manager" in row or "rootful" in row:
        sys.exit("field-scoped settings rows must omit manager/rootful")
PY
pass 'settings set --json rows omit manager and rootful'

export HOME="$ORIGINAL_HOME"
export XDG_CONFIG_HOME="$ORIGINAL_XDG_CONFIG_HOME"

# Phase 5 create-time plumbing. Use isolated HOME/XDG so create cannot affect
# the export fixtures above, and inspect the fake engine's argv log for the
# label/env/mount contract.
PHASE5_HOME="$SCRATCH/phase5-home"
PHASE5_CONFIG="$SCRATCH/phase5-config"
mkdir -p "$PHASE5_HOME" "$PHASE5_CONFIG"
export HOME="$PHASE5_HOME"
export XDG_CONFIG_HOME="$PHASE5_CONFIG"

phase5_expect_create_argv() {
    local name="$1"
    local expected_label="$2"
    local expected_env="$3"
    local expect_host_mount="$4"
    python3 - "$OTTER_FAKE_MANAGER_LOG" "$name" "$expected_label" "$expected_env" "$expect_host_mount" <<'PY'
import sys

log, name, label, env, host_mount = sys.argv[1:]
lines = [line for line in open(log, encoding="utf-8").read().splitlines() if line.startswith("create ")]
if len(lines) != 1:
    sys.exit("expected exactly one create call, got " + repr(lines))
line = lines[0]
expected_name = "--name " + name
if expected_name not in line:
    sys.exit("create call did not target " + name + ": " + line)
if label not in line:
    sys.exit("missing label " + label + " in " + line)
if env == "yes" and "OTTER_UNSHARE_HOST_FS=1" not in line:
    sys.exit("missing marker env in " + line)
if env == "no" and "OTTER_UNSHARE_HOST_FS" in line:
    sys.exit("unexpected marker env in " + line)
has_host_root = ":/run/host" in line
if host_mount == "yes" and not has_host_root:
    sys.exit("missing otter-generated /run/host mount in " + line)
if host_mount == "no" and has_host_root:
    sys.exit("otter-generated /run/host mount was not removed in " + line)
PY
    pass "phase5 create argv for $name"
}

: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create keeps host bridge by default' 'successfully created' \
    "$OTTER" --container-manager=podman create --image=alpine --no-entry phase5-shared
phase5_expect_create_argv phase5-shared otter.unshare_host_fs=0 no yes

expect_ok 'enable userns-nolimit default for override check' 'changed userns-nolimit=true' \
    "$OTTER" settings set userns-nolimit true
: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create --no-userns-limit=false overrides settings.userns-nolimit' 'successfully created' \
    "$OTTER" --container-manager=podman create --image=alpine --no-entry --no-userns-limit=false phase5-userns-false
phase5_expect_create_argv phase5-userns-false otter.userns_nolimit=0 no yes
: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create honors settings.userns-nolimit when flag omitted' 'successfully created' \
    "$OTTER" --container-manager=podman create --image=alpine --no-entry phase5-userns-true
phase5_expect_create_argv phase5-userns-true otter.userns_nolimit=1 no yes
expect_ok 'restore userns-nolimit default' 'userns-nolimit=false' \
    "$OTTER" settings set userns-nolimit false

: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create --unshare-host-fs' 'successfully created' \
    "$OTTER" --container-manager=podman create --unshare-host-fs --image=alpine --no-entry phase5-unshared
phase5_expect_create_argv phase5-unshared otter.unshare_host_fs=1 yes no

: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create -uh alias' 'successfully created' \
    "$OTTER" --container-manager=podman create -uh --image=alpine --no-entry phase5-alias
phase5_expect_create_argv phase5-alias otter.unshare_host_fs=1 yes no

: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create --unshare-all implies host-fs' 'successfully created' \
    "$OTTER" --container-manager=podman create --unshare-all --image=alpine --no-entry phase5-all
phase5_expect_create_argv phase5-all otter.unshare_host_fs=1 yes no

for value in 0 1; do
    : > "$OTTER_FAKE_MANAGER_LOG"
    expect_fail "reject joined forged marker env=$value" \
        'OTTER_UNSHARE_HOST_FS override' \
        "$OTTER" --container-manager=podman create --unshare-host-fs --image=alpine \
            --no-entry --additional-flags="--env=OTTER_UNSHARE_HOST_FS=$value" phase5-forged
    python3 - "$OTTER_FAKE_MANAGER_LOG" <<'PY'
import sys

lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
if any(line.startswith("create ") for line in lines):
    sys.exit("forbidden create call after rejected marker env: " + repr(lines))
PY
done

for value in 0 1; do
    : > "$OTTER_FAKE_MANAGER_LOG"
    expect_fail "reject split forged marker env=$value" \
        'OTTER_UNSHARE_HOST_FS override' \
        "$OTTER" --container-manager=podman create --unshare-host-fs --image=alpine \
            --no-entry --additional-flags=--env \
            --additional-flags="OTTER_UNSHARE_HOST_FS=$value" phase5-forged
    python3 - "$OTTER_FAKE_MANAGER_LOG" <<'PY'
import sys

lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
if any(line.startswith("create ") for line in lines):
    sys.exit("forbidden create call after rejected marker env: " + repr(lines))
PY
done

: > "$OTTER_FAKE_MANAGER_LOG"
expect_fail 'reject --env-file with --unshare-host-fs' \
    '--unshare-host-fs cannot be combined with --env-file' \
    "$OTTER" --container-manager=podman create --unshare-host-fs --image=alpine \
        --no-entry --additional-flags=--env-file=/tmp/otter.env phase5-forged-file
python3 - "$OTTER_FAKE_MANAGER_LOG" <<'PY'
import sys

lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
if any(line.startswith("create ") for line in lines):
    sys.exit("forbidden create call after rejected env file: " + repr(lines))
PY

# /tmp: shared by default; private (tmpfs, never the host's /tmp) with
# --unshare-tmpfs, -ut, --unshare-all, and always with --initsystem, whose
# boot cleans /tmp.
tmp_expect_create_argv() {
    local name="$1" private="$2"
    python3 - "$OTTER_FAKE_MANAGER_LOG" "$name" "$private" <<'PY'
import sys

log, name, private = sys.argv[1:]
lines = [line for line in open(log, encoding="utf-8").read().splitlines() if line.startswith("create ")]
if len(lines) != 1 or "--name " + name not in lines[0]:
    sys.exit("expected one create call for " + name + ": " + repr(lines))
line = lines[0]
shared_bind = "--volume /tmp:/tmp" in line
tmpfs = "--tmpfs /tmp:" in line
if private == "yes":
    if shared_bind or not tmpfs or "otter.unshare_tmpfs=1" not in line:
        sys.exit("expected a private /tmp for " + name + ": " + line)
elif not shared_bind or tmpfs or "otter.unshare_tmpfs=0" not in line:
    sys.exit("expected the host /tmp for " + name + ": " + line)
PY
    pass "tmp create argv for $name"
}

for spec in 'phase5-tmp-shared:no:' 'phase5-tmp-flag:yes:--unshare-tmpfs' 'phase5-tmp-alias:yes:-ut' \
    'phase5-tmp-init:yes:--initsystem' 'phase5-tmp-all:yes:--unshare-all'; do
    IFS=: read -r name private flag <<< "$spec"
    : > "$OTTER_FAKE_MANAGER_LOG"
    # shellcheck disable=SC2086 # flag is empty or a single word
    expect_ok "create $name" 'successfully created' \
        "$OTTER" --container-manager=podman create $flag --image=alpine --no-entry "$name"
    tmp_expect_create_argv "$name" "$private"
done

mkdir -p "$SCRATCH/init-config/otter"
printf '[settings]\ninit-system = true\n' > "$SCRATCH/init-config/otter/otter.conf"
for spec in 'phase5-tmp-config:yes:' 'phase5-tmp-config-off:no:--initsystem=false'; do
    IFS=: read -r name private flag <<< "$spec"
    : > "$OTTER_FAKE_MANAGER_LOG"
    # shellcheck disable=SC2086 # flag is empty or a single word
    XDG_CONFIG_HOME="$SCRATCH/init-config" expect_ok "create $name" 'successfully created' \
        "$OTTER" --container-manager=podman create $flag --image=alpine --no-entry "$name"
    tmp_expect_create_argv "$name" "$private"
    enabled=0
    if [[ "$private" == yes ]]; then
        enabled=1
    fi
    for label in init unshare_groups unshare_process; do
        grep -Fq -- "--label otter.$label=$enabled " "$OTTER_FAKE_MANAGER_LOG" ||
            fail "wrong $label setting for $name"
    done
done

# Derived names drop an image digest, and an empty configured name derives
# from the default image instead of producing a bare "my-".
DIGEST="sha256:$(printf '0%.0s' {1..64})"
: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create derives a name without the image digest' "'phase5-digest' successfully created" \
    "$OTTER" --container-manager=podman create --image="example.org/phase5-digest@$DIGEST" --no-entry
grep -Fq -- '--name phase5-digest ' "$OTTER_FAKE_MANAGER_LOG" ||
    fail 'create did not derive the container name without the digest'
mkdir -p "$SCRATCH/empty-name-config/otter"
printf '[container]\nname = ""\n[images]\ndefault = "example.org/phase5-default:1"\n' \
    > "$SCRATCH/empty-name-config/otter/otter.conf"
: > "$OTTER_FAKE_MANAGER_LOG"
XDG_CONFIG_HOME="$SCRATCH/empty-name-config" expect_ok 'empty container.name derives from the default image' \
    "'phase5-default-1' successfully created" "$OTTER" --container-manager=podman create --no-entry
: > "$OTTER_FAKE_MANAGER_LOG"
expect_fail 'create has no --clone; otter clone replaced it' 'flag provided but not defined: -clone' \
    "$OTTER" --container-manager=podman create --clone otter-smoke --no-entry phase5-clone
expect_ok 'clone --help shows its help file' 'Make a new box from an existing one' "$OTTER" clone --help
for alias in clone pup pp; do
    : > "$OTTER_FAKE_MANAGER_LOG"
    OTTER_FAKE_STOPPED=1 expect_ok "$alias plans a clone as JSON" '"name":"phase5-smoke-2"' \
        "$OTTER" --container-manager=podman "$alias" otter-smoke --as phase5-smoke-2 --memory 8g --no-apply --json
    grep -Fq '"changed_options":{"memory":"8g"}' "$OUT" || fail "$alias plan did not list --memory under changed options"
    if grep -Eq '^(create|container commit|stop|start|rm) ' "$OTTER_FAKE_MANAGER_LOG"; then
        fail "$alias --no-apply changed the engine"
    fi
done
expect_fail 'clone refuses --stop with --from image' '--stop only applies to --from box' \
    "$OTTER" --container-manager=podman clone otter-smoke --as phase5-refused --stop --from image --no-apply
OTTER_FAKE_STOPPED=1 expect_fail 'clone refuses --reuse-home with --home' \
    "--home, --reuse-home and --shared-home can't be combined" \
    "$OTTER" --container-manager=podman clone otter-smoke --as phase5-refused --reuse-home --home "$SCRATCH/x" --no-apply
OTTER_FAKE_STOPPED=1 expect_fail 'clone refuses packages for a copy of the box' "can't change a copy of the box" \
    "$OTTER" --container-manager=podman clone otter-smoke --as phase5-refused --additional-packages vim --no-apply
OTTER_FAKE_STOPPED=1 expect_fail 'clone refuses --shell for a copy of the box' "can't change a copy of the box" \
    "$OTTER" --container-manager=podman clone otter-smoke --as phase5-refused --shell zsh --no-apply
: > "$OTTER_FAKE_MANAGER_LOG"
OTTER_FAKE_STOPPED=1 expect_ok 'clone makes a box from a stopped one' '"name":"phase5-clone"' \
    "$OTTER" --container-manager=podman clone otter-smoke --as phase5-clone --json
tail -n 1 "$OUT" | grep -Fq '"source":"otter-smoke","from":"box","image":"localhost/otter/podman-phase5-clone:latest"' ||
    fail 'clone --json did not end with the clone it made'
# The stopped box is copied without pausing it: nerdctl can't pause a box
# that never started.
grep -Eq '^container commit --pause=false [0-9a-f]+ localhost/otter/podman-phase5-clone:latest$' "$OTTER_FAKE_MANAGER_LOG" ||
    fail 'clone did not copy the stopped box to its own image without pausing it'
: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'modify --help shows its help file' 'Change a box without recreating it' "$OTTER" modify --help
for alias in modify mod md; do
    : > "$OTTER_FAKE_MANAGER_LOG"
    OTTER_FAKE_STOPPED=1 expect_ok "$alias plans a change as JSON" \
        '"changes":[{"option":"memory","from":"none","to":"1g","applies":"now"}]' \
        "$OTTER" --container-manager=podman "$alias" otter-smoke --memory 1g --no-apply --json
    if grep -Eq '^update ' "$OTTER_FAKE_MANAGER_LOG"; then
        fail "$alias --no-apply changed the engine"
    fi
done
expect_fail 'modify refuses a call that changes nothing' 'nothing to change' \
    "$OTTER" --container-manager=podman modify otter-smoke
expect_fail 'modify refuses two homes' '--home or --shared-home' \
    "$OTTER" --container-manager=podman modify otter-smoke --home "$SCRATCH/modify-home" --shared-home
OTTER_FAKE_STOPPED=1 expect_fail 'modify refuses --home-mapping where the engine maps the user' \
    'maps the box user to you itself' \
    "$OTTER" --container-manager=podman modify otter-smoke --home-mapping fuse
: > "$OTTER_FAKE_MANAGER_LOG"
OTTER_FAKE_STOPPED=1 expect_ok 'modify changes a limit' 'memory: none → 1g (now)' \
    "$OTTER" --container-manager=podman modify otter-smoke --memory 1g
grep -Fxq 'update --memory 1g otter-smoke' "$OTTER_FAKE_MANAGER_LOG" ||
    fail "modify did not update the limit: $(grep '^update' "$OTTER_FAKE_MANAGER_LOG" || true)"

printf '[[container]]\nname = "phase5-asm-clone"\nclone = "otter-smoke"\nclone-from = "box"\n' > "$SCRATCH/clone.toml"
expect_fail 'assemble refuses to copy a running box' 'stop it first' \
    "$OTTER" --container-manager=podman assemble create --file "$SCRATCH/clone.toml"
if grep -Eq '^(stop|container commit|create) ' "$OTTER_FAKE_MANAGER_LOG"; then
    fail 'assemble changed the engine for a running clone source'
fi
expect_fail 'modify refuses a bad ephemeral policy' 'idle must be at least 1m' \
    "$OTTER" --container-manager=podman modify otter-smoke --ephemeral idle:5s
expect_fail 'modify refuses --ephemeral with --no-ephemeral' '--ephemeral or --no-ephemeral' \
    "$OTTER" --container-manager=podman modify otter-smoke --ephemeral exit --no-ephemeral
printf '[[container]]\nname = "phase5-asm-eph"\nimage = "alpine"\nephemeral = "sometimes"\n' > "$SCRATCH/eph.toml"
expect_fail 'a manifest refuses a bad ephemeral policy' "container 'phase5-asm-eph': ephemeral" \
    "$OTTER" --container-manager=podman assemble create --file "$SCRATCH/eph.toml"
printf '[[container]]\nname = "phase5-asm-clone"\nclone = "otter-smoke"\nimage = "alpine"\n' > "$SCRATCH/clone-image.toml"
expect_fail 'a manifest clone with an image needs clone-from = "image"' 'clone-from = "image"' \
    "$OTTER" --container-manager=podman assemble create --file "$SCRATCH/clone-image.toml"
: > "$OTTER_FAKE_MANAGER_LOG"
expect_fail 'create rejects an invalid container name' 'invalid container name' \
    "$OTTER" --container-manager=podman create --image=alpine --no-entry 'phase5 bad/name'
expect_fail 'create rejects an invalid hostname' 'invalid hostname "bad_host"' \
    "$OTTER" --container-manager=podman create --image=alpine --no-entry --hostname bad_host phase5-bad-host
mkdir -p "$SCRATCH/empty-image-config/otter"
printf '[images]\ndefault = ""\n' > "$SCRATCH/empty-image-config/otter/otter.conf"
XDG_CONFIG_HOME="$SCRATCH/empty-image-config" expect_fail 'create without any image' \
    'no image: pass --image' "$OTTER" --container-manager=podman create --no-entry phase5-no-image
if grep -Eq '^(create|container commit|pull) ' "$OTTER_FAKE_MANAGER_LOG"; then
    fail 'create changed the engine for a missing or invalid container name'
fi
# A hand-edited relative scripts-dir must not scatter scripts into the
# working directory or reach the engine as a bind mount source.
mkdir -p "$SCRATCH/relative-scripts-config/otter" "$SCRATCH/relative-scripts-cwd"
printf '[settings]\nscripts-dir = "otter-scripts"\n' > "$SCRATCH/relative-scripts-config/otter/otter.conf"
: > "$OTTER_FAKE_MANAGER_LOG"
(
    cd "$SCRATCH/relative-scripts-cwd"
    XDG_CONFIG_HOME="$SCRATCH/relative-scripts-config" expect_fail 'create rejects a relative scripts-dir' \
        'must be an absolute path' "$OTTER" --container-manager=podman create --image=alpine --no-entry phase5-relative
)
[[ -z "$(ls -A "$SCRATCH/relative-scripts-cwd")" ]] || fail 'relative scripts-dir wrote into the working directory'
if grep -q '^create ' "$OTTER_FAKE_MANAGER_LOG"; then
    fail 'create reached the engine with a relative scripts-dir'
fi

for name in phase5-json-create otter-smoke; do
    expect_ok "create --json for $name" '"message":' \
        "$OTTER" --container-manager=podman create --json --image=alpine --no-entry "$name"
    python3 - "$OUT" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as output:
    messages = [json.loads(line).get("message") for line in output]
if not messages or not all(isinstance(message, str) for message in messages):
    sys.exit("create --json did not emit JSON progress messages")
PY
    if grep -Fq 'to enter, run:' "$ERR"; then
        fail "create --json wrote interactive guidance for $name"
    fi
done

PHASE5_MANIFEST="$SCRATCH/phase5-manifest.toml"
cat > "$PHASE5_MANIFEST" <<'TOML'
[[container]]
name = "phase5-manifest"
image = "alpine"
settings = { rootful = false, entry = false }
isolation = { unshare-host-fs = true }
TOML

: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'assemble create honors isolation.unshare-host-fs' \
    '"command": "assemble create"' \
    "$OTTER" --container-manager=podman assemble create --json \
        --file "$PHASE5_MANIFEST" phase5-manifest
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data.get("dry_run") is not False or data.get("ok") is not True:
    sys.exit("unexpected assemble apply envelope: " + repr(data))
if len(data.get("results", [])) != 1 or data["results"][0].get("name") != "phase5-manifest":
    sys.exit("assemble apply did not create the manifest container: " + repr(data))
PY
phase5_expect_create_argv phase5-manifest otter.unshare_host_fs=1 yes no

cat > "$PHASE5_MANIFEST" <<'TOML'
[[container]]
name = "phase5-manifest-forged"
image = "alpine"
settings = { rootful = false, entry = false }
isolation = { unshare-host-fs = true }
additional = { flags = ["--env=OTTER_UNSHARE_HOST_FS=0"] }
TOML

: > "$OTTER_FAKE_MANAGER_LOG"
expect_fail 'assemble rejects manifest marker forgery' \
    'OTTER_UNSHARE_HOST_FS override' \
    "$OTTER" --container-manager=podman assemble create --json \
        --file "$PHASE5_MANIFEST" phase5-manifest-forged
python3 - "$OTTER_FAKE_MANAGER_LOG" <<'PY'
import sys

lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
if any(line.startswith("create ") for line in lines):
    sys.exit("forbidden create call after rejected manifest forgery: " + repr(lines))
PY

export HOME="$ORIGINAL_HOME"
export XDG_CONFIG_HOME="$ORIGINAL_XDG_CONFIG_HOME"

expect_ok 'inspect JSON exposes host-fs label' '"unshare_host_fs": true' \
    "$OTTER" --container-manager=podman inspect phase5-inspect --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data.get("unshare_host_fs") is not True:
    sys.exit("unshare_host_fs was not true: " + repr(data))
PY
expect_ok 'inspect JSON reports no custom home or entry' '"entry": false' \
    "$OTTER" --container-manager=podman inspect phase5-inspect --json
python3 - "$OUT" <<'PY'
import json
import sys

data = json.load(open(sys.argv[1], encoding="utf-8"))
if data.get("custom_home") is not False or data.get("entry") is not False:
    sys.exit("expected custom_home/entry false: " + repr(data))
if data.get("state") != "running":
    sys.exit("expected normalized state running: " + repr(data))
if "status" in data:
    sys.exit("inspect --json must not expose engine status: " + repr(data))
PY
mkdir -p "$HOME/.local/share/applications"
: >"$HOME/.local/share/applications/podman-phase5-inspect.desktop"
expect_ok 'inspect JSON reports a pinned desktop entry' '"entry": true' \
    "$OTTER" --container-manager=podman inspect phase5-inspect --json
rm -f "$HOME/.local/share/applications/podman-phase5-inspect.desktop"
expect_ok 'inspect JSON reports the create options' '"options"' \
    "$OTTER" --container-manager=podman inspect phase5-inspect --json
python3 - "$OUT" <<'PY'
import json
import sys

report = json.load(open(sys.argv[1], encoding="utf-8"))
options = report["options"]
if options["image"] != "docker.io/library/alpine:latest" or options["volumes"] != []:
    sys.exit("unexpected inspect options: " + repr(options))
for key in ("pre_init_hooks", "post_init_hooks", "extra_packages", "additional_flags", "unshare", "nopasswd"):
    if key not in options:
        sys.exit("inspect options lack " + key)
# podman maps users itself: no home mapping choice, nothing in use.
if options.get("home_mapping") != "" or report.get("home_mapping_in_use") != "":
    sys.exit("podman inspect reports a home mapping: " + repr(report))
PY
python3 - "$OUT" <<'PY'
import json
import sys

origin = json.load(open(sys.argv[1], encoding="utf-8"))["options"].get("cloned_from")
if origin != {"source": "dev", "from": "image"}:
    sys.exit("inspect options.cloned_from = " + repr(origin))
PY
pass 'inspect JSON reports what the container was cloned from'
expect_ok 'inspect JSON reports no clone origin for a box that is not a clone' '"cloned_from": null' \
    "$OTTER" --container-manager=podman inspect otter-smoke --json
expect_ok 'inspect table shows the Created with section' 'Created with' \
    "$OTTER" --container-manager=podman inspect phase5-inspect
grep -F 'Cloned from' "$OUT" | grep -Fq 'dev (image)' ||
    fail "inspect table does not show the clone origin: $(grep -F 'Cloned' "$OUT" || true)"
expect_ok 'inspect table exposes host bridge state' 'Host Root Bridge' \
    "$OTTER" --container-manager=podman inspect phase5-inspect
grep -F 'Host Root Bridge' "$OUT" | grep -Fq 'disabled' ||
    fail 'inspect table did not report the host bridge as disabled'

# create records the options no label holds as marker files, streamed into
# the new container before its first start.
: > "$OTTER_FAKE_MANAGER_LOG"
export OTTER_FAKE_CP_TAR="$SCRATCH/markers.tar"
expect_ok 'create records its options as markers' 'successfully created' \
    "$OTTER" --container-manager=podman create -i alpine:latest -v /a:/b \
        -ap "git vim" -ih "echo hi" --no-entry phase5-fdn1
unset OTTER_FAKE_CP_TAR
grep -q '^cp -- - phase5-fdn1:/usr/lib$' "$OTTER_FAKE_MANAGER_LOG" ||
    fail "create did not stream markers into phase5-fdn1: $(grep '^cp' "$OTTER_FAKE_MANAGER_LOG" || true)"
python3 - "$SCRATCH/markers.tar" <<'PY'
import sys
import tarfile

with tarfile.open(sys.argv[1]) as archive:
    files = {m.name: archive.extractfile(m).read().decode() for m in archive.getmembers() if m.isfile()}
expected = {
    "otter/markers/volumes": "/a:/b\n",
    "otter/markers/extra-packages": "git\nvim\n",
    "otter/markers/pre-init-hooks": "echo hi",
    "otter/markers/post-init-hooks": "",
    "otter/markers/platform": "",
    "otter/markers/additional-flags": "",
    "otter/markers/cloned-from": "",
}
for name, content in expected.items():
    if files.get(name) != content:
        sys.exit(f"{name}: got {files.get(name)!r}, want {content!r}")
if not files.get("otter/markers/oci-image", "").strip():
    sys.exit("the oci-image marker is empty")
PY
pass 'create markers carry the given options'

: > "$OTTER_FAKE_MANAGER_LOG"
export OTTER_FAKE_CP_FAIL=1
expect_fail 'create fails when its options cannot be recorded' 'failed to record create options' \
    "$OTTER" --container-manager=podman create -i alpine:latest --no-entry phase5-fdn1b
unset OTTER_FAKE_CP_FAIL
python3 - "$OTTER_FAKE_MANAGER_LOG" <<'PY'
import sys

lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
cp = next((i for i, line in enumerate(lines) if line.startswith("cp -- - phase5-fdn1b:")), None)
rm = next((i for i, line in enumerate(lines) if line.startswith("rm ") and line.endswith("phase5-fdn1b")), None)
if cp is None or rm is None or rm < cp:
    sys.exit("the half-recorded container was not removed: " + repr(lines))
PY
pass 'create removes a container whose options could not be recorded'
if [[ -L "$HOME/.local/share/otter/containers/podman-phase5-fdn1b" ]]; then
    fail 'create left the home anchor of a container whose options could not be recorded'
fi
pass 'create removes the anchor of a container whose options could not be recorded'

# The home anchor: remove deletes the link only, start and enter refuse a
# dangling one, and cleanup removes links whose container is gone.
# shellcheck disable=SC2030,SC2031 # each subshell isolates its own HOME
(
    export HOME="$SCRATCH/anchor-home"
    export XDG_CONFIG_HOME="$SCRATCH/anchor-config"
    anchors="$HOME/.local/share/otter/containers"
    mkdir -p "$anchors" "$XDG_CONFIG_HOME"
    printf 'keep\n' > "$HOME/keep.txt"

    ln -s "$HOME" "$anchors/podman-otter-smoke"
    OTTER_FAKE_ANCHOR=1 expect_ok 'remove deletes the anchor link' 'otter-smoke' \
        "$OTTER" --container-manager=podman remove --force otter-smoke
    [[ ! -L "$anchors/podman-otter-smoke" ]] || fail 'remove left the anchor link behind'
    [[ -f "$HOME/keep.txt" ]] || fail 'remove followed the anchor into the shared home'
    pass 'remove deletes only the anchor link of a shared home'

    : > "$OTTER_FAKE_MANAGER_LOG"
    OTTER_FAKE_ANCHOR=1 OTTER_FAKE_PRIVATE_IMAGE=own expect_ok 'remove deletes an unused private image' 'otter-smoke' \
        "$OTTER" --container-manager=podman remove --force otter-smoke
    grep -qx 'rmi localhost/otter/podman-otter-smoke:latest' "$OTTER_FAKE_MANAGER_LOG" ||
        fail "remove kept an unused private image: $(grep -E '^(rm|rmi) ' "$OTTER_FAKE_MANAGER_LOG" || true)"
    [[ "$(grep -nE '^rm ' "$OTTER_FAKE_MANAGER_LOG" | head -1 | cut -d: -f1)" -lt \
        "$(grep -n '^rmi ' "$OTTER_FAKE_MANAGER_LOG" | cut -d: -f1)" ]] ||
        fail 'remove deleted the private image before the container'
    : > "$OTTER_FAKE_MANAGER_LOG"
    OTTER_FAKE_ANCHOR=1 OTTER_FAKE_PRIVATE_IMAGE=used expect_ok 'remove keeps a private image another container uses' 'otter-smoke' \
        "$OTTER" --container-manager=podman remove --force otter-smoke
    if grep -q '^rmi ' "$OTTER_FAKE_MANAGER_LOG"; then
        fail 'remove deleted a private image another container still uses'
    fi

    ln -s "$HOME" "$anchors/podman-otter-smoke"
    OTTER_FAKE_ANCHOR=1 "$OTTER" --container-manager=podman remove --force --rm-home otter-smoke >"$OUT" 2>"$ERR" || true
    [[ -f "$HOME/keep.txt" ]] || fail 'remove --rm-home deleted the shared home'
    [[ ! -L "$anchors/podman-otter-smoke" ]] || fail 'remove --rm-home left the anchor link behind'
    pass 'remove --rm-home keeps a shared home'

    mkdir -p "$HOME/boxhome"
    printf 'otter-smoke\n' > "$HOME/boxhome/.otter-custom-home"
    ln -s "$HOME/boxhome" "$anchors/podman-otter-smoke"
    ln -s "$HOME/boxhome" "$anchors/podman-other"
    : > "$OTTER_FAKE_MANAGER_LOG"
    OTTER_FAKE_ANCHOR=1 expect_ok 'remove --rm-home of a home another box uses' 'otter-smoke' \
        "$OTTER" --container-manager=podman remove --force --rm-home otter-smoke
    [[ -f "$HOME/boxhome/.otter-custom-home" ]] || fail 'remove --rm-home deleted a home another box uses'
    grep -Fq 'also used by podman-other' "$OUT" "$ERR" ||
        fail "remove did not say which box keeps the home: $(cat "$OUT" "$ERR")"
    if grep -q '^run ' "$OTTER_FAKE_MANAGER_LOG"; then
        fail 'remove ran the home cleanup for a home another box uses'
    fi
    rm -rf "$anchors/podman-other" "$HOME/boxhome"
    pass 'remove --rm-home keeps a home another box uses'

    ln -s "$HOME/nowhere" "$anchors/podman-otter-smoke"
    OTTER_FAKE_ANCHOR=1 OTTER_FAKE_STOPPED=1 expect_fail 'enter refuses a dangling home anchor' 'home anchor' \
        "$OTTER" --container-manager=podman enter otter-smoke
    grep -Fq "$anchors/podman-otter-smoke" "$ERR" || fail 'the dangling anchor error does not name the anchor'
    if grep -Eq '^start ' "$OTTER_FAKE_MANAGER_LOG"; then
        fail 'enter started a container whose home anchor dangles'
    fi
    rm "$anchors/podman-otter-smoke"

    ln -s "$HOME" "$anchors/podman-otter-smoke"
    ln -s "$HOME" "$anchors/podman-gone"
    expect_ok 'cleanup plans an orphaned anchor' '"anchor"' \
        "$OTTER" --container-manager=podman cleanup --no-apply --json
    python3 - "$OUT" "$anchors" <<'PY'
import json
import sys

items = json.load(open(sys.argv[1], encoding="utf-8"))["items"]
anchors = [item["path"] for item in items if item["category"] == "anchor"]
if anchors != [sys.argv[2] + "/podman-gone"]:
    sys.exit("cleanup planned anchors " + repr(anchors))
PY
    [[ -L "$anchors/podman-gone" ]] || fail 'cleanup --no-apply removed an anchor'
    expect_ok 'cleanup removes an orphaned anchor' '"anchor"' \
        "$OTTER" --container-manager=podman cleanup --json
    [[ ! -L "$anchors/podman-gone" ]] || fail 'cleanup left the orphaned anchor'
    [[ -L "$anchors/podman-otter-smoke" ]] || fail 'cleanup removed the anchor of a live container'
    [[ -f "$HOME/keep.txt" ]] || fail 'cleanup followed an anchor'
    pass 'cleanup removes only the orphaned anchor link'
)

# pin --list reads the launchers otter owns.
# shellcheck disable=SC2030,SC2031 # each subshell isolates its own HOME
(
    export HOME="$SCRATCH/pin-list-home"
    export XDG_CONFIG_HOME="$SCRATCH/pin-list-config"
    apps="$HOME/.local/share/applications"
    mkdir -p "$apps" "$XDG_CONFIG_HOME"
    for entry in podman-fdn4:/icons/a.png rootful-docker-fdn5:auto; do
        printf '[Desktop Entry]\nName=x\nIcon=%s\nX-Otter-Pin=x\nType=Application\n' "${entry#*:}" \
            > "$apps/${entry%%:*}.desktop"
    done
    printf '[Desktop Entry]\nName=other\nType=Application\n' > "$apps/podman-other.desktop"

    expect_ok 'pin --list lists every owned launcher' '"container"' \
        "$OTTER" --container-manager=podman pin --list --json
    python3 - "$OUT" "$apps" <<'PY'
import json
import sys

rows = json.load(open(sys.argv[1], encoding="utf-8"))
apps = sys.argv[2]
want = [
    {"container": "fdn5", "engine": "docker", "rootful": True, "icon": "auto",
     "path": apps + "/rootful-docker-fdn5.desktop"},
    {"container": "fdn4", "engine": "podman", "rootful": False, "icon": "/icons/a.png",
     "path": apps + "/podman-fdn4.desktop"},
]
if sorted(rows, key=lambda r: r["path"]) != sorted(want, key=lambda r: r["path"]):
    sys.exit("pin --list rows: " + repr(rows))
PY
    expect_ok 'pin --list filters by name' '"fdn4"' \
        "$OTTER" --container-manager=podman pin -l fdn4 --json
    python3 -c 'import json, sys; rows = json.load(open(sys.argv[1])); sys.exit(len(rows) != 1 or rows[0]["container"] != "fdn4")' "$OUT" ||
        fail 'pin --list fdn4 returned other launchers'
    expect_ok 'pin --list table' 'ROOTFUL' "$OTTER" --container-manager=podman pin --list
    expect_fail 'pin --list refuses --delete' '--list cannot be combined with --delete' \
        "$OTTER" --container-manager=podman pin --list --delete
    [[ -f "$apps/podman-fdn4.desktop" ]] || fail 'pin --list --delete removed a launcher'
)

# --swap, --cpuset and --pids-limit reach the engine's create. A rootless
# --cpuset needs systemd to delegate the cpuset controller; otter refuses
# it on hosts that don't.
cli_uid="$(id -u)"
cli_controllers="/sys/fs/cgroup/user.slice/user-$cli_uid.slice/user@$cli_uid.service/cgroup.controllers"
if [[ -r "$cli_controllers" ]] && ! grep -qw cpuset "$cli_controllers"; then
    expect_fail 'create refuses a cpuset systemd does not delegate' 'needs the cpuset cgroup controller' \
        "$OTTER" --container-manager=podman create -i alpine:latest -cs 0-1 --no-entry phase5-fdn5
    cli_cpuset=()
    cli_cpuset_argv=''
else
    cli_cpuset=(-cs 0-1)
    cli_cpuset_argv=' --cpuset-cpus 0-1'
fi
: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'create --swap --cpuset --pids-limit' 'successfully created' \
    "$OTTER" --container-manager=podman create -i alpine:latest -m 512m -w 1g "${cli_cpuset[@]}" -pl 256 \
        --no-entry phase5-fdn5
grep '^create ' "$OTTER_FAKE_MANAGER_LOG" | grep -q -- "--memory-swap 1610612736$cli_cpuset_argv --pids-limit 256" ||
    fail "create argv lacks the swap, cpuset and pids limits: $(grep '^create ' "$OTTER_FAKE_MANAGER_LOG")"
pass 'create passes the swap, cpuset and pids limits'
: > "$OTTER_FAKE_MANAGER_LOG"
expect_fail 'create --swap needs --memory' '--swap needs --memory' \
    "$OTTER" --container-manager=podman create -i alpine:latest -w 1g --no-entry phase5-fdn6
grep -q '^create ' "$OTTER_FAKE_MANAGER_LOG" && fail 'create ran the engine for --swap without --memory'
pass 'create refuses --swap without --memory before the engine'

# --home-mapping is checked before the engine; podman maps the user itself,
# so it records no choice and says the flag has no effect.
: > "$OTTER_FAKE_MANAGER_LOG"
expect_fail 'create rejects an unknown --home-mapping' 'auto, acl, fuse, chown' \
    "$OTTER" --container-manager=podman create -i alpine:latest -hm bindfs --no-entry phase5-hm1
grep -q '^create ' "$OTTER_FAKE_MANAGER_LOG" && fail 'create ran the engine for an unknown --home-mapping'
pass 'create refuses an unknown --home-mapping before the engine'
export OTTER_FAKE_CP_TAR="$SCRATCH/hm-markers.tar"
expect_ok 'create --home-mapping on podman' 'has no effect with podman' \
    "$OTTER" --container-manager=podman create -i alpine:latest --home-mapping acl --no-entry phase5-hm2
unset OTTER_FAKE_CP_TAR
python3 - "$SCRATCH/hm-markers.tar" <<'PY'
import sys
import tarfile

with tarfile.open(sys.argv[1]) as archive:
    names = [m.name for m in archive.getmembers()]
if "otter/markers/home-mapping" in names:
    sys.exit("podman recorded a home mapping choice")
if "otter/markers/oci-image" not in names:
    sys.exit("no markers were captured: " + repr(names))
PY
pass 'podman records no home mapping choice'

# The hidden home-map command otter-init runs inside a container.
"$OTTER" --help > "$OUT" 2>&1 || true
grep -q 'home-map' "$OUT" && fail 'otter --help lists the hidden home-map command'
pass 'home-map is hidden'
if command -v getfacl >/dev/null 2>&1; then
    mkdir -p "$SCRATCH/hm-acl"
    "$OTTER" home-map acl --uid 4242 --gid 4343 "$SCRATCH/hm-acl" > "$OUT" 2>&1 ||
        fail "home-map acl failed: $(cat "$OUT")"
    getfacl -n "$SCRATCH/hm-acl" 2>/dev/null | grep -qx 'default:user:4242:rwx' ||
        fail "home-map acl set no default entry: $(getfacl -n "$SCRATCH/hm-acl" 2>&1)"
    pass 'home-map acl sets default entries'
fi
expect_fail 'home-map acl needs --uid' 'uid' "$OTTER" home-map acl --gid 1 "$SCRATCH"

# A symlinked data directory that still resolves inside the home must not
# break export paths; H4 must only reject symlinks that escape the home or
# appear as the final path component.
SYMLINK_HOME="$SCRATCH/symlink-home"
mkdir -p "$SYMLINK_HOME/.data" "$SYMLINK_HOME/.local"
ln -s "$SYMLINK_HOME/.data" "$SYMLINK_HOME/.local/share"
# shellcheck disable=SC2030,SC2031 # each subshell isolates its own HOME
(
    export HOME="$SYMLINK_HOME"
    export XDG_CONFIG_HOME="$SYMLINK_HOME/.config"
    expect_ok 'exports with in-home symlinked data dir' 'no exports found' "$OTTER" index list
)

if [[ -e "$XDG_DIR/otter" ]]; then
    fail 'checks unexpectedly wrote to the isolated otter config directory'
fi
pass 'no configuration written'

# otter dip: refusals come before anything is made; list and sweep with no
# ephemeral boxes.
: > "$OTTER_FAKE_MANAGER_LOG"
expect_fail 'dip refuses a bad policy' 'idle must be at least 1m' \
    "$OTTER" --container-manager=podman dip --rm-policy idle:5s
expect_fail 'dip refuses an unknown policy' 'invalid policy' \
    "$OTTER" --container-manager=podman dp --rm-policy sometimes
expect_fail 'dip refuses a bare word' "name the box with --name scratch" \
    "$OTTER" --container-manager=podman dip scratch
expect_fail 'dip refuses a bare word before --' "name the box with --name scratch" \
    "$OTTER" --container-manager=podman dip scratch -- true
expect_fail 'dip refuses --stop without --clone' '--stop is for --clone' \
    "$OTTER" --container-manager=podman ephemeral --stop
expect_fail 'dip refuses a name in use' "a box named 'otter-smoke' already exists" \
    "$OTTER" --container-manager=podman dip --name otter-smoke
expect_fail 'dip refuses without the user daemon' "start it with 'otter daemon run'" \
    "$OTTER" --container-manager=podman dip --name planned-box
if grep -Eq '^(create|run|start|rm|stop) ' "$OTTER_FAKE_MANAGER_LOG"; then
    fail "a refused dip changed things: $(grep -E '^(create|run|start|rm|stop) ' "$OTTER_FAKE_MANAGER_LOG")"
fi
pass 'a refused dip changes nothing'
expect_ok 'dip list with no ephemeral boxes' 'No ephemeral containers.' \
    "$OTTER" --container-manager=podman dip list
expect_ok 'dip sweep --no-apply --json' '[]' \
    "$OTTER" --container-manager=podman dp sw --no-apply --json
expect_fail 'dip list takes no arguments' 'list takes no arguments' \
    "$OTTER" --container-manager=podman dip ls extra

# With no user daemon, commands leave policies to it: a due ephemeral box is
# listed, inspected, stopped and started, never removed or looked into for
# its policy (inspect reads the markers it shows).
printf '{"creation_token":"","ephemeral":{"policy":"exit","generation":"G","created":"2026-01-01T00:00:00Z","boot_id":"b","runs":1}}\n' \
    > "$SMOKE_RECORD"
: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'list shows a due box' 'otter-smoke ⧗ exit' "$OTTER" --container-manager=podman list
expect_ok 'stop leaves a due box' 'stopped' "$OTTER" --container-manager=podman stop otter-smoke
expect_ok 'start leaves a due box' 'started' "$OTTER" --container-manager=podman start otter-smoke
if grep -Eq '^(rm|container rm) |otter-probe|^cp -- otter-smoke:' "$OTTER_FAKE_MANAGER_LOG"; then
    fail "a command applied a policy: $(grep -E '^(rm|container rm) |otter-probe|^cp -- otter-smoke:' "$OTTER_FAKE_MANAGER_LOG")"
fi
: > "$OTTER_FAKE_MANAGER_LOG"
expect_ok 'inspect shows a due box' 'exit' "$OTTER" --container-manager=podman inspect otter-smoke
if grep -Eq '^(rm|container rm) |otter-probe' "$OTTER_FAKE_MANAGER_LOG"; then
    fail "inspect applied a policy: $(grep -E '^(rm|container rm) |otter-probe' "$OTTER_FAKE_MANAGER_LOG")"
fi
pass 'commands leave policies to the user daemon'
cp "$SCRATCH/smoke-record.json" "$SMOKE_RECORD"

# Daemon services: plans read the host and change nothing; applying runs
# otter again through the escalator, which must make it root.
me="$(id -un)"
if [[ "$(id -u)" != 0 && ! -e /etc/init.d/otter-daemon && ! -e /var/lib/otter/services ]]; then
    expect_ok 'daemon install --no-apply' "write /etc/init.d/otter-daemon.$me: would change" \
        "$OTTER" daemon install --init openrc --account "$me" --no-apply
    expect_ok 'the plan shows what the service runs' "daemon run as $me" \
        "$OTTER" dn in -i openrc -a "$me" -na
    expect_action_json 'daemon install --no-apply --json' \
        "$OTTER" daemon install --init openrc --account "$me" --no-apply --json
    expect_ok 'daemon uninstall --no-apply' "no user daemon service is installed for $me" \
        "$OTTER" daemon uninstall --account "$me" --no-apply
    expect_fail 'daemon install stops when the escalator gives no root' "didn't run otter as root" \
        timeout 20 "$OTTER" --sudo-command="$FAKE_ESCALATOR" daemon install --init openrc --account "$me"
    # The run as root gets the install's flags, in one order every time.
    cat > "$SCRATCH/recording-escalator" <<'STUB'
#!/bin/bash
# shellcheck shell=bash
printf '%s\n' "${*:2}" >>"$OTTER_ESCALATED_LOG"
exit 3
STUB
    chmod 0755 "$SCRATCH/recording-escalator"
    : >"$SCRATCH/escalated.log"
    for _ in 1 2 3 4 5 6; do
        OTTER_ESCALATED_LOG="$SCRATCH/escalated.log" "$OTTER" --sudo-command="$SCRATCH/recording-escalator" \
            daemon install --init openrc --account "$me" --replace --enable-now >/dev/null 2>&1 || true
    done
    if [[ "$(sort -u "$SCRATCH/escalated.log" | wc -l)" != 1 ]] ||
        ! grep -q -- "^daemon install --escalated --account $me --engine-path .* --init openrc --replace --enable-now\$" \
            "$SCRATCH/escalated.log"; then
        fail "daemon install ran as root as: $(sort -u "$SCRATCH/escalated.log")"
    fi
    pass 'daemon install runs as root with its flags, in one order'
    if [[ -e /etc/init.d/otter-daemon || -e /var/lib/otter/services ]]; then
        fail 'a daemon service plan wrote to the host'
    fi
    pass 'daemon service plans change nothing'
else
    printf 'skip daemon service plans: run as a non-root account on a host without otter services\n'
fi
expect_fail 'daemon install refuses an unknown init' 'unknown init "upstart"' \
    "$OTTER" daemon install --init upstart --no-apply
expect_fail "daemon install refuses root's user daemon" "root's boxes are the system daemon's" \
    "$OTTER" daemon install --account root --no-apply
expect_fail 'daemon install refuses --container-manager' 'drop --container-manager' \
    "$OTTER" --container-manager=podman daemon install --no-apply

python3 - "$OTTER" "$SCRATCH" "$ENTER_BIN" "$FAKE_ESCALATOR" <<'PY'
import json
import os
from pathlib import Path
import subprocess
import sys

otter, scratch, engines, escalator = sys.argv[1:]


def check_defaults(manager, root):
    mode = "rootful" if root else "rootless"
    base = Path(scratch) / f"defaults-{manager}-{mode}"
    home = base / "home"
    homes = home / "boxes"
    log = base / "engine.log"
    prefix = ("rootful-" if root else "") + manager + "-"
    anchors = home / ".local/share/otter/containers"
    anchors.mkdir(parents=True)
    env = {**os.environ, "HOME": str(home), "XDG_CONFIG_HOME": str(base / "config"),
           "OTTER_FAKE_MANAGER_LOG": str(log), "OTTER_FAKE_ANCHOR": "1",
           "OTTER_FAKE_ANCHOR_PREFIX": prefix, "OTTER_FAKE_ENTER_EXIT": "0",
           "PATH": engines + os.pathsep + os.environ["PATH"]}
    root_flag = f"--root={str(root).lower()}"

    def run(*args, cwd=None, error=None):
        log.write_text("", encoding="utf-8")
        result = subprocess.run([otter, f"--container-manager={manager}", f"--sudo-command={escalator}", *args],
                                env=env, cwd=cwd, text=True, capture_output=True, timeout=15, check=False)
        if error is not None:
            assert result.returncode and error in result.stderr, (args, result.stderr)
        elif result.returncode:
            sys.exit(f"{manager} {mode} {args}: {result.stdout}{result.stderr}")
        return result.stdout, log.read_text(encoding="utf-8")

    run("settings", "set", "home-prefix", str(homes), "always-pull", "true",
        "clean-path", "true", "no-workdir", "true", "rm-home", "true", "scripts-dir", str(base / "scripts"))
    name = "phase5-defaults-create"
    _, calls = run("create", root_flag, "--image", "alpine:latest", "--no-entry", name)
    assert any(line.startswith("pull ") for line in calls.splitlines()), (manager, mode, calls)
    assert (anchors / (prefix + name)).resolve(strict=True) == homes / name, (manager, mode)

    for label, choice, expected in (("explicit", str(home / "custom"), home / "custom"), ("shared", "", home)):
        name = "phase5-defaults-" + label
        _, calls = run("create", root_flag, "--image", "alpine:latest", "--no-entry",
                       "--always-pull=false", f"--home={choice}", name)
        assert not any(line.startswith("pull ") for line in calls.splitlines()), (manager, mode, calls)
        assert (anchors / (prefix + name)).resolve(strict=True) == expected, (manager, mode, name)

    custom_home = homes / "otter-smoke"
    workdir = custom_home / "nested"
    workdir.mkdir(parents=True)
    (custom_home / ".otter-custom-home").write_text("otter-smoke\n", encoding="utf-8")
    anchor = anchors / (prefix + "otter-smoke")
    anchor.symlink_to(custom_home)
    for override in (False, True):
        flags = ["--clean-path=false", "--no-workdir=false"] if override else []
        _, calls = run("enter", root_flag, *flags, "otter-smoke", "--", "otter-fake-enter-command", cwd=workdir)
        session = next(line for line in calls.splitlines() if line.startswith("exec --interactive"))
        expected = "/home/otter-smoke/nested" if override else "/home/otter-smoke"
        assert f"--workdir={expected} " in session, (manager, mode, session)
        assert (" --env=HOST_PATH=" in session) == override, (manager, mode, session)

    for override in (True, False):
        flags = ["--rm-home=false"] if override else []
        remove = ["remove", root_flag, "--force", "--json", *flags, "otter-smoke"]
        output, calls = run(*remove, "--no-apply")
        result = json.loads(output)["results"][0]
        assert result.get("remove_home", False) == (not override), (manager, mode, result)
        assert custom_home.is_dir() and anchor.is_symlink(), (manager, mode)
        assert not any(line.startswith(("rm ", "stop ", "run ", "start ")) for line in calls.splitlines()), calls
        run(*remove)
        assert custom_home.exists() == override, (manager, mode, override)
        assert not anchor.is_symlink(), (manager, mode)
        if override:
            anchor.symlink_to(custom_home)

    run("settings", "set", "home-prefix", "relative", error="must be an absolute path")


for runtime in ("podman", "docker", "nerdctl"):
    for rootful in (False, True):
        check_defaults(runtime, rootful)
PY
pass 'configured defaults and explicit overrides work across all six fake manager modes'

printf 'all local CLI checks passed\n'
