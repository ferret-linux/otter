#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: bash tests/e2e/images/check.sh
# Read-only checks for image metadata and the CLI registry view. Nothing is
# pulled, removed or built as a container image.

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

IMAGES_DIR="$(cd "$ROOT_DIR/../images" && pwd)"
IMAGES_JSON="$IMAGES_DIR/images.json"
[[ -f "$IMAGES_JSON" ]] || fail "missing $IMAGES_JSON"

printf '==> image metadata and registry view\n'

if ! python3 - "$IMAGES_JSON" "$IMAGES_DIR" <<'PY'
import json
import pathlib
import sys

images_path = pathlib.Path(sys.argv[1])
images_dir = pathlib.Path(sys.argv[2])
entries = json.loads(images_path.read_text(encoding="utf-8"))
expected_types = {
    "image": str,
    "containerfile": str,
    "name": str,
    "tag": str,
    "display_name": str,
    "family": str,
    "image_variant": str,
    "arches": list,
    "is_reliable_fallback": bool,
    "enabled": bool,
}
errors = []
if not isinstance(entries, list) or len(entries) < 20:
    errors.append("expected at least 20 image entries")

display_names = []
name_tags = []
both_arches = 0
for index, entry in enumerate(entries):
    label = f"entry {index}"
    if not isinstance(entry, dict):
        errors.append(f"{label}: not an object")
        continue
    label = entry.get("display_name", label)
    for key, expected_type in expected_types.items():
        if key not in entry or not isinstance(entry[key], expected_type):
            errors.append(f"{label}: missing or invalid {key}")
    if "display_name" in entry:
        display_names.append(entry["display_name"])
    if "name" in entry and "tag" in entry:
        name_tags.append((entry["name"], entry["tag"]))
    arches = entry.get("arches", [])
    if arches and not all(arch in {"amd64", "arm64"} for arch in arches):
        errors.append(f"{label}: unsupported architecture in {arches}")
    if {"amd64", "arm64"}.issubset(arches):
        both_arches += 1
    containerfile = images_dir / str(entry.get("containerfile", ""))
    if not containerfile.is_file():
        errors.append(f"{label}: missing containerfile {containerfile.name}")

if len(display_names) != len(set(display_names)):
    errors.append("duplicate display_name values")
if len(name_tags) != len(set(name_tags)):
    errors.append("duplicate (name, tag) values")
if both_arches == 0:
    errors.append("no entry supports both amd64 and arm64")
if not any(e.get("is_reliable_fallback") and e.get("enabled") for e in entries if isinstance(e, dict)):
    errors.append("no enabled reliable fallback image")
if ("ubuntu-otr", "lts") not in name_tags:
    errors.append("default image ubuntu-otr:lts is not described in images.json")
leap_nonfree = next(
    (e for e in entries if isinstance(e, dict) and e.get("display_name") == "opensuse-leap-nonfree"),
    None,
)
if leap_nonfree is None:
    errors.append("opensuse-leap-nonfree is missing from images.json")
else:
    if not leap_nonfree.get("enabled"):
        errors.append("opensuse-leap-nonfree is disabled")
    if leap_nonfree.get("arches") != ["amd64"]:
        errors.append(f"opensuse-leap-nonfree arches are {leap_nonfree.get('arches')}, expected ['amd64']")

for error in errors:
    print(f"FAIL images.json: {error}", file=sys.stderr)
sys.exit(1 if errors else 0)
PY
then
    fail 'images.json metadata check'
fi
pass 'images.json metadata'

IMAGES_PROPS="$IMAGES_DIR/images-properties.json"
[[ -f "$IMAGES_PROPS" ]] || fail "missing $IMAGES_PROPS"

if ! python3 - "$IMAGES_PROPS" <<'PY'
import json
import pathlib
import sys

data = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
errors = []
for entry in data.get("images", []):
    if not entry.get("enabled"):
        continue
    if not entry.get("built_at"):
        errors.append(f"{entry.get('name')}: enabled without built_at")
    if not entry.get("sizes"):
        errors.append(f"{entry.get('name')}: enabled without sizes")
    if not entry.get("build_number"):
        errors.append(f"{entry.get('name')}: enabled without build_number")
for error in errors:
    print(f"FAIL images-properties.json: {error}", file=sys.stderr)
sys.exit(1 if errors else 0)
PY
then
    fail 'enabled entries have build metadata'
fi
pass 'enabled entries have build metadata'

if ! python3 - "$IMAGES_PROPS" <<'PY'
import json
import pathlib
import sys

data = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
errors = []
for entry in data.get("images", []):
    if not entry.get("built_at"):
        continue
    arches = sorted(entry.get("architecture", []))
    sizes = sorted(entry.get("sizes", {}))
    if arches != sizes:
        errors.append(f"{entry.get('name')}: architectures {arches} but sizes {sizes}")
for error in errors:
    print(f"FAIL images-properties.json: {error}", file=sys.stderr)
sys.exit(1 if errors else 0)
PY
then
    fail 'published entries only have size data for advertised architectures'
fi
pass 'published entries only have size data for advertised architectures'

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

FAKE_BIN="$SCRATCH/bin"
mkdir -p "$FAKE_BIN"
cat > "$FAKE_BIN/podman" <<'STUB'
#!/usr/bin/env bash
# shellcheck shell=bash
set -euo pipefail
case "${1:-}" in
    ps) printf '%s\n' '[]' ;;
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

OUT="$SCRATCH/registry.json"
ERR="$SCRATCH/registry.err"
export OTTER_REGISTRY_PROPERTIES_FILE="$IMAGES_PROPS"
printf '  $ %s registry list --json\n' "$OTTER"
if ! "$OTTER" registry list --json >"$OUT" 2>"$ERR"; then
    printf 'FAIL registry list --json\n' >&2
    sed 's/^/      /' "$ERR" >&2
    exit 1
fi

if ! python3 - "$OUT" "$IMAGES_JSON" <<'PY'
import json
import pathlib
import sys

registry = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
entries = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))
known = {entry["display_name"] for entry in entries}
names = [entry["name"] for entry in registry]
errors = []
if len(names) < 20:
    errors.append(f"only {len(names)} registry entries")
if len(names) != len(set(names)):
    errors.append("duplicate registry names")
unknown = sorted(set(names) - known)
if unknown:
    errors.append(f"unknown registry names: {', '.join(unknown)}")
for expected in (
    "ubuntu-lts",
    "alpine",
    "arch",
    "fedora",
    "rocky",
    "void-glibc",
    "opensuse-leap-nonfree",
):
    if expected not in names:
        errors.append(f"missing registry image {expected}")
for error in errors:
    print(f"FAIL registry list: {error}", file=sys.stderr)
sys.exit(1 if errors else 0)
PY
then
    fail 'registry list --json check'
fi
pass 'registry list --json matches images.json'

printf 'all image checks passed\n'
