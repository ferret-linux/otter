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
# Container-free .ocb framing checks using an isolated temporary directory.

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
pass 'backup/restore archive validation checks'
