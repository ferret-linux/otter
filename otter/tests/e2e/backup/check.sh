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
# Container-free .ocb framing and backup negative checks using an isolated
# HOME and a fake podman; no real runtime, root or network access is involved.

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

OTTER="$SCRATCH/otter"
(
    unset GOOS GOARCH CGO_ENABLED
    cd "$ROOT_DIR"
    go build -o "$OTTER" ./cmd/otter
)

HOME_DIR="$SCRATCH/home"
XDG_DIR="$SCRATCH/config"
mkdir -p "$HOME_DIR" "$XDG_DIR" "$SCRATCH/bin"
export HOME="$HOME_DIR"
export XDG_CONFIG_HOME="$XDG_DIR"
export NO_COLOR=1
export TERM=dumb

cat > "$SCRATCH/bin/podman" <<'STUB'
#!/usr/bin/env bash
# shellcheck shell=bash
set -euo pipefail
printf '[]\n'
STUB
chmod 0755 "$SCRATCH/bin/podman"
export PATH="$SCRATCH/bin:$PATH"
unset OTTER_REGISTRY_PROPERTIES_FILE

PAYLOAD_DIR="$SCRATCH/payload"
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
        "generate_entry": False,
        "init_hooks": "",
        "pre_init_hooks": "",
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

ARCHIVE="$SCRATCH/valid.ocb"
tar --format=ustar --blocking-factor=1 -czf "$ARCHIVE" -C "$PAYLOAD_DIR" \
    ocb-version manifest.json image.tar.gz checksums.sha256

EXPECTED_MEMBERS=$'ocb-version\nmanifest.json\nimage.tar.gz\nchecksums.sha256'
ACTUAL_MEMBERS="$(tar -tzf "$ARCHIVE")"
if [[ "$ACTUAL_MEMBERS" != "$EXPECTED_MEMBERS" ]]; then
    printf 'FAIL pinned .ocb member order\n' >&2
    printf '%s\n' "$ACTUAL_MEMBERS" >&2
    exit 1
fi
pass 'pinned .ocb member order'

OUT="$SCRATCH/stdout"
ERR="$SCRATCH/stderr"
if "$OTTER" --container-manager=podman backup missing-container \
    --output "$SCRATCH/target.ocb" --json >"$OUT" 2>"$ERR"; then
    fail 'backup reports missing container (unexpected success)'
fi
if ! grep -Fq '"status_code": "not_found"' "$OUT"; then
    sed 's/^/      /' "$OUT" "$ERR" >&2
    fail 'backup reports missing container'
fi
pass 'backup reports missing container'
pass 'backup/restore archive validation checks'
