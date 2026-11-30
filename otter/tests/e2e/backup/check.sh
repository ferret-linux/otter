#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: bash tests/e2e/backup/check.sh
# Container-free backup/restore checks using an isolated HOME and a fake
# podman; no real runtime, root or network access is involved.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
cd "$ROOT_DIR"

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

# Fake podman records every engine invocation. Container inspection fails
# until a restore has created the target, so backup reports a missing target
# while restore apply can still complete. No registry properties file is
# exported or synthesized.
FAKE_BIN="$SCRATCH/bin"
mkdir -p "$FAKE_BIN"
export OTTER_FAKE_MANAGER_LOG="$SCRATCH/fake-manager.log"
export OTTER_FAKE_CREATED="$SCRATCH/fake-created"
export OTTER_FAKE_STARTED="$SCRATCH/fake-started"
export OTTER_FAKE_LOADED="$SCRATCH/fake-loaded"
cat > "$FAKE_BIN/podman" <<'STUB'
#!/usr/bin/env bash
# shellcheck shell=bash
set -euo pipefail
printf '%s\n' "$*" >> "$OTTER_FAKE_MANAGER_LOG"
case "${1:-}" in
    image)
        case "${2:-}" in
            ls)
                if [[ -f "$OTTER_FAKE_LOADED" ]]; then
                    printf '[{"ID":"new-image-id","RepoTags":[],"Labels":{}}]\n'
                else
                    printf '[{"ID":"old-image-id","RepoTags":[],"Labels":{}}]\n'
                fi
                ;;
            inspect)
                printf '[{"ID":"new-image-id","Config":{"Labels":{}}}]\n'
                ;;
        esac
        ;;
    inspect)
        if [[ "${2:-}" != "--type" ]]; then
            exit 4
        fi
        status=exited
        if [[ -f "$OTTER_FAKE_STARTED" ]]; then
            status=running
        fi
        if [[ "$*" == *"--format json"* ]]; then
            if [[ ! -f "$OTTER_FAKE_CREATED" ]]; then
                printf '[]\n'
                exit 0
            fi
            printf '[{"Id":"container-id","Created":"2026-11-29T16:00:00Z","Image":"new-image-id","State":{"Status":"%s"},"Config":{"Image":"new-image-id","Hostname":"otter-host","Labels":{}}}]\n' "$status"
        else
            if [[ ! -f "$OTTER_FAKE_CREATED" ]]; then
                exit 4
            fi
            printf '%s\n' "$status"
        fi
        ;;
    load) : > "$OTTER_FAKE_LOADED" ;;
    tag) ;;
    create) : > "$OTTER_FAKE_CREATED" ;;
    start) : > "$OTTER_FAKE_STARTED" ;;
    stop | rm | rmi | exec | logs) ;;
    *)
        printf 'unexpected fake podman call: %s\n' "$*" >&2
        exit 1
        ;;
esac
STUB
chmod 0755 "$FAKE_BIN/podman"
export PATH="$FAKE_BIN:$PATH"
unset OTTER_REGISTRY_PROPERTIES_FILE

OUT="$SCRATCH/stdout"
ERR="$SCRATCH/stderr"
CORRUPT="$SCRATCH/corrupt.ocb"
printf 'not an ocb archive\n' > "$CORRUPT"

VALID_DIR="$SCRATCH/valid-ocb"
PAYLOAD_DIR="$VALID_DIR/payload"
mkdir -p "$PAYLOAD_DIR"
python3 - "$PAYLOAD_DIR/manifest.json" <<'PY'
import json
import sys

manifest = {
    "format": "otter-container-backup",
    "version": 1,
    "created_at": "2026-11-29T16:00:00Z",
    "source": {
        "name": "dev",
        "image": "example/image:latest",
        "manager": "podman",
        "rootful": False,
        "hostname": "otter-host",
        "shell": "bash",
        "init": False,
        "gpu": "",
        "unshare": {
            "devsys": False,
            "groups": False,
            "ipc": False,
            "netns": False,
            "process": False,
            "host_fs": False,
        },
        "home": "",
        "home_included": False,
        "home_included_reason": "none",
        "memory": "2g",
        "cpu_threads": 1,
        "always_pull": False,
        "generate_entry": True,
        "init_hooks": "informational only",
        "pre_init_hooks": "informational only",
    },
    "locked": False,
    "exports": [],
}
with open(sys.argv[1], "w") as handle:
    json.dump(manifest, handle, separators=(",", ":"))
PY
printf 'otter-container-backup-v1' > "$PAYLOAD_DIR/ocb-version"
printf 'not-a-gzip-stream' > "$PAYLOAD_DIR/image.tar.gz"
(
    cd "$PAYLOAD_DIR"
    {
        sha256sum ocb-version
        sha256sum manifest.json
        sha256sum image.tar.gz
    } | awk '{print $1 "  " $2}' > checksums.sha256
)
rechecksum_payload() {
    local dir="$1"
    (
        cd "$dir"
        {
            sha256sum ocb-version
            sha256sum manifest.json
            sha256sum image.tar.gz
        } | awk '{print $1 "  " $2}' > checksums.sha256
    )
}

repack_archive() {
    local dest="$1"
    local dir="$2"
    tar --format=ustar --blocking-factor=1 -czf "$dest" -C "$dir" \
        ocb-version manifest.json image.tar.gz checksums.sha256
}

VALID_ARCHIVE="$VALID_DIR/valid.ocb"
repack_archive "$VALID_ARCHIVE" "$PAYLOAD_DIR"

# The payload above is intentionally not a real image stream: it is enough for
# --no-apply. A second fixture carries a minimal gzip tar so the apply path can
# reach create without fetching or pulling anything.
APPLY_DIR="$VALID_DIR/apply-payload"
cp -a "$PAYLOAD_DIR" "$APPLY_DIR"
IMG_DIR="$VALID_DIR/apply-image"
mkdir -p "$IMG_DIR"
printf 'image' > "$IMG_DIR/marker"
tar --format=ustar --blocking-factor=1 -cf "$IMG_DIR/image.tar" -C "$IMG_DIR" marker
gzip -c "$IMG_DIR/image.tar" > "$APPLY_DIR/image.tar.gz"
rechecksum_payload "$APPLY_DIR"
APPLY_ARCHIVE="$VALID_DIR/apply.ocb"
repack_archive "$APPLY_ARCHIVE" "$APPLY_DIR"

CHECKSUM_DIR="$VALID_DIR/checksum-corrupt"
cp -a "$PAYLOAD_DIR" "$CHECKSUM_DIR"
printf 'X' >> "$CHECKSUM_DIR/image.tar.gz"
CHECKSUM_ARCHIVE="$VALID_DIR/checksum-corrupt.ocb"
repack_archive "$CHECKSUM_ARCHIVE" "$CHECKSUM_DIR"

JSON_DIR="$VALID_DIR/json-corrupt"
cp -a "$PAYLOAD_DIR" "$JSON_DIR"
python3 - "$JSON_DIR/manifest.json" <<'PY'
import sys

path = sys.argv[1]
with open(path) as handle:
    data = handle.read()
with open(path, "w") as handle:
    handle.write(data.replace('"format":"otter-container-backup",', '"format":"otter-container-backup","format":"otter-container-backup",', 1))
PY
rechecksum_payload "$JSON_DIR"
JSON_ARCHIVE="$VALID_DIR/json-corrupt.ocb"
repack_archive "$JSON_ARCHIVE" "$JSON_DIR"

expect_envelope_fail() {
    local name="$1"
    local needle="$2"
    shift 2
    printf '  $ %s (expected failed envelope)\n' "$*"
    if "$@" >"$OUT" 2>"$ERR"; then
        fail "$name (unexpected success)"
    fi
    if grep -Fq -- "$needle" "$OUT" || grep -Fq -- "$needle" "$ERR"; then
        pass "$name"
    else
        printf 'FAIL %s (missing expected text: %s)\n' "$name" "$needle" >&2
        sed 's/^/      /' "$OUT" "$ERR" >&2
        return 1
    fi
}

EXPECTED_MEMBERS=$'ocb-version\nmanifest.json\nimage.tar.gz\nchecksums.sha256'
ACTUAL_MEMBERS="$(tar -tzf "$VALID_ARCHIVE")"
if [[ "$ACTUAL_MEMBERS" != "$EXPECTED_MEMBERS" ]]; then
    printf 'FAIL pinned .ocb member order\n' >&2
    printf '%s\n' "$ACTUAL_MEMBERS" >&2
    exit 1
fi
pass 'pinned .ocb member order'

if ! "$OTTER" --container-manager=podman restore "$VALID_ARCHIVE" \
    --name otter-backup-target --no-apply --json >"$OUT" 2>"$ERR"; then
    fail 'restore --no-apply accepts a valid archive'
fi
if ! grep -Fq '"status": "would_change"' "$OUT"; then
    printf 'FAIL restore plan did not report would_change\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
pass 'restore --no-apply plans a valid archive'

# The default container-manager value is the autodetect sentinel. Plans must
# accept it because no manager is resolved until apply.
if ! "$OTTER" restore "$VALID_ARCHIVE" \
    --name otter-backup-target --no-apply --json >"$OUT" 2>"$ERR"; then
    fail 'restore --no-apply accepts default autodetect manager'
fi
if ! grep -Fq '"status": "would_change"' "$OUT"; then
    printf 'FAIL autodetect restore plan did not report would_change\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
pass 'restore --no-apply accepts default autodetect manager'

if ! "$OTTER" --container-manager=podman restore "$APPLY_ARCHIVE" \
    --name otter-backup-target --json >"$OUT" 2>"$ERR"; then
    printf 'FAIL restore apply accepts a valid archive\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
if ! grep -Fq '"status": "changed"' "$OUT"; then
    printf 'FAIL restore apply did not report changed\n' >&2
    sed 's/^/      /' "$OUT" "$ERR" >&2
    exit 1
fi
pass 'restore apply completes with the fake manager'

if grep -Eqi 'pull|fetch|staleness' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore apply queried the registry\n' >&2
    sed 's/^/      /' "$OTTER_FAKE_MANAGER_LOG" >&2
    exit 1
fi
pass 'restore apply has no registry fetch, pull or staleness verbs'

if grep -Fq 'SENTINEL' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore replayed archived hooks\n' >&2
    exit 1
fi
pass 'restore apply never replays archived hooks'

if ! grep -Fq 'tag new-image-id otter-restore-' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore did not tag the loaded image with a scratch tag\n' >&2
    sed 's/^/      /' "$OTTER_FAKE_MANAGER_LOG" >&2
    exit 1
fi
pass 'restore apply uses a locally generated scratch tag'

# Later cases need the fake runtime to report no container again.
rm -f "$OTTER_FAKE_CREATED" "$OTTER_FAKE_STARTED" "$OTTER_FAKE_LOADED"

expect_envelope_fail 'restore rejects checksum corruption' \
    '"status_code": "checksum_mismatch"' \
    "$OTTER" --container-manager=podman restore "$CHECKSUM_ARCHIVE" \
    --name otter-backup-target --json

expect_envelope_fail 'restore rejects duplicate JSON keys' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=podman restore "$JSON_ARCHIVE" \
    --name otter-backup-target --no-apply --json

expect_envelope_fail 'restore --name rejects rootful mismatch' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=podman restore "$VALID_ARCHIVE" \
    --name otter-backup-target --root --no-apply --json

expect_envelope_fail 'restore --no-apply rejects manager mismatch' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=docker restore "$VALID_ARCHIVE" \
    --name otter-backup-target --no-apply --json

expect_envelope_fail 'restore --no-apply rejects corrupt archive' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=podman restore "$CORRUPT" --name otter-backup-target --no-apply --json

expect_envelope_fail 'restore rejects corrupt archive' \
    '"status_code": "unsupported_archive"' \
    "$OTTER" --container-manager=podman restore "$CORRUPT" --name otter-backup-target --json

expect_envelope_fail 'backup reports missing container' \
    '"status_code": "not_found"' \
    "$OTTER" --container-manager=podman backup otter-backup-target --output "$SCRATCH/target.ocb" --json

if grep -Eq 'registry\.(Fetch|Pull)|CheckStaleness|(^| )pull( |$)' "$OTTER_FAKE_MANAGER_LOG"; then
    printf 'FAIL restore/backup must not query a registry\n' >&2
    sed 's/^/      /' "$OTTER_FAKE_MANAGER_LOG" >&2
    exit 1
fi
pass 'no registry fetch, pull or staleness query'

pass 'backup/restore archive validation checks'
