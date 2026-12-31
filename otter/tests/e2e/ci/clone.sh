#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: OTTER_E2E_MUTATE=1 ./clone.sh <runtime> [rootless|rootful]
#   runtime: podman | docker | nerdctl
#
# Real-engine checks for otter clone:
#   - a copy of the box keeps a file written in it, runs on its own private
#     image, and runs its own first-time setup on its first start;
#   - --stop stops a running box and starts it again after;
#   - a fresh clone (--from image) has no such file and runs the hooks again;
#     a clone of a clone still records the registry image;
#   - a create flag given to clone (--memory) shows in inspect;
#   - homes: a new folder next to the source's, --reuse-home, and
#     --duplicate-home (keeping a sub-UID owner on rootless docker/nerdctl);
#   - --include-exports makes <bin>-<clone> next to the source's <bin>-<box>
#     (not on rootless docker/nerdctl, where exports can't reach your home);
#   - remove deletes a clone's private image and keeps the source's home,
#     remove --rm-home keeps a home another box shares, and the source
#     can still remove its own home after;
#   - a refused clone leaves no image behind.
#
# otter runs with a scratch HOME, so every home and export is a scratch
# folder, never your real home. Every container is named otter-cln-*, and
# removed with its private image on exit.

set -euo pipefail

# shellcheck source=tests/e2e/ci/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

runtime="${1:-podman}"
mode="${2:-rootless}"
case "$runtime" in
    podman | docker | nerdctl) ;;
    *) die "invalid runtime '$runtime' (expected podman, docker or nerdctl)" ;;
esac
case "$mode" in
    rootless | rootful) ;;
    *) die "invalid mode '$mode' (expected rootless or rootful)" ;;
esac
if ! is_truthy "${OTTER_E2E_MUTATE:-}" && ! is_truthy "${CI:-}"; then
    skip 'set OTTER_E2E_MUTATE=1 to run the container-mutating checks (CI enables them)'
    exit 0
fi

suffix="${OTTER_E2E_ID:-$$}"
[[ "$suffix" =~ ^[A-Za-z0-9][A-Za-z0-9_-]{0,23}$ ]] || die "invalid OTTER_E2E_ID '$suffix'"
image="${OTTER_E2E_IMAGE:-alpine}"
# The engine's own image for emptying the scratch folder as its root.
clean_image="${OTTER_E2E_CLEAN_IMAGE:-docker.io/library/alpine:latest}"
work="$(mktemp -d "${TMPDIR:-/tmp}/otter-cln.XXXXXX")"
# The engine keeps its state under the real data folder.
data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
E2E_OTTER=(env HOME="$work" XDG_DATA_HOME="$data_home" otter --container-manager="$runtime")
E2E_ENGINE=("$runtime")
E2E_ROOT_FLAGS=()
E2E_FAILURES=()
key_prefix="$runtime"
export_prefix=''
if [[ "$mode" == rootful ]]; then
    escalator=''
    for candidate in sudo sudo-rs doas run0 pkexec; do
        if escalator="$(command -v "$candidate" 2>/dev/null)" && [[ -n "$escalator" ]]; then
            break
        fi
    done
    if [[ -z "$escalator" ]] || ! command -v "$runtime" >/dev/null 2>&1 || ! command -v otter >/dev/null 2>&1; then
        unavailable "rootful clone checks need $runtime, otter and a privilege escalation program"
        exit 0
    fi
    E2E_OTTER+=(--sudo-command="$escalator")
    E2E_ROOT_FLAGS=(--root)
    E2E_ENGINE=("$escalator" "$runtime")
    key_prefix="rootful-$runtime"
    export_prefix='rootful-'
else
    rootless_engine_ready "$runtime" || exit 0
fi
# nerdctl on hosts without the CNI bridge plugin needs the host network.
create_flags=(--no-entry)
if [[ "$runtime" == nerdctl ]]; then
    create_flags+=(--additional-flags "--net=host")
fi
mapped_engine=0
if [[ "$mode" == rootless && "$runtime" != podman ]]; then
    mapped_engine=1
    base="$(awk -F: -v u="$(id -un)" '$1 == u { print $2; exit }' /etc/subuid)"
    [[ -n "$base" ]] || die "no /etc/subuid range for $(id -un)"
    # Container root is you; container UID n is the range's (n - 1)th ID.
    sub=$((base + $(id -u) - 1))
fi

src="otter-cln-src-$suffix"
copy="otter-cln-copy-$suffix"
fresh="otter-cln-fresh-$suffix"
again="otter-cln-again-$suffix"
reuse="otter-cln-reuse-$suffix"
dup="otter-cln-dup-$suffix"
names=("$src" "$copy" "$fresh" "$again" "$reuse" "$dup")

existing="$("${E2E_ENGINE[@]}" ps -a --format '{{.Names}}')" || die 'could not list containers'
for name in "${names[@]}"; do
    if grep -Fxq -- "$name" <<< "$existing"; then
        die "test container name $name is already in use; choose a different OTTER_E2E_ID"
    fi
done

private_image() { printf 'localhost/otter/%s-%s:latest\n' "$key_prefix" "$1"; }

cleanup() {
    local name
    for name in "${names[@]}"; do
        "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$name" >/dev/null 2>&1 || true
        "${E2E_ENGINE[@]}" rmi "$(private_image "$name")" >/dev/null 2>&1 || true
    done
    if [[ "$mode" == rootful || "$runtime" != podman ]]; then
        # Files the container wrote may belong to root or a sub-UID; the
        # engine's root can delete them.
        "${E2E_ENGINE[@]}" run --rm --net none --user 0:0 --entrypoint /bin/sh -v "$work:/w" "$clean_image" \
            -c 'find /w -xdev -mindepth 1 -delete' >/dev/null 2>&1 || true
    fi
    rm -rf "$work"
}
trap cleanup EXIT

in_box() {
    local name="$1"
    shift
    "${E2E_OTTER[@]}" enter "${E2E_ROOT_FLAGS[@]}" "$name" -- sh -c "$*"
}
state() {
    "${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" --json "$1" |
        python3 -c 'import json, sys; print("state=" + json.load(sys.stdin)["state"] + ";")'
}
# inspect_field <box> <python expression over the inspect JSON as j>
inspect_field() {
    "${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" --json "$1" |
        python3 -c 'import json, sys; j = json.load(sys.stdin); print(eval(sys.argv[1]))' "$2"
}
ready_mtime() { in_box "$1" 'stat -c %Y /usr/lib/otter/container.ready'; }
newer_ready() {
    local before="$1" after
    after="$(ready_mtime "$2")" || return 1
    if (( after > before )); then
        echo newer
    else
        printf 'ready marker %s is not newer than the source'"'"'s %s\n' "$after" "$before"
    fi
}
image_gone() {
    if "${E2E_ENGINE[@]}" image inspect "$1" >/dev/null 2>&1; then
        echo "image $1 still exists"
        return 1
    fi
    echo gone
}
owner() { printf 'owner=%s;\n' "$(stat -c %u "$1")"; }
exists() { if [[ -e "$1" ]]; then echo exists; else echo "missing $1"; return 1; fi; }
folder_gone() { if [[ -e "$1" ]]; then echo "still there: $1"; return 1; else echo gone; fi; }

printf '==> clone | runtime=%s | mode=%s\n' "$runtime" "$mode"

src_home="$work/boxes/$src"
mkdir -p "$src_home"
echo keep > "$src_home/keep"
run_step 'create the source' "$src" "${E2E_OTTER[@]}" create "${E2E_ROOT_FLAGS[@]}" --image "$image" \
    "${create_flags[@]}" --home "$src_home" --post-init-hooks 'echo hook > /var/tmp/otter-cln-hook' "$src"
run_step 'write a file into the source' 'wrote' in_box "$src" 'echo mark > /var/tmp/otter-cln-mark && echo wrote'
src_ready="$(ready_mtime "$src")"
# Exports write your home through /run/host, which the box user can reach
# only where the engine maps it to you: on rootless docker and nerdctl it
# is a sub-UID, so exports are checked on the other engines only.
export_flags=()
if (( ! mapped_engine )); then
    run_step 'export a binary from the source' '' in_box "$src" '/usr/lib/otter/scripts/otter-export --bin /bin/busybox'
    run_step 'the export is on the host' 'exists' exists "$work/.local/bin/busybox-$export_prefix$src"
    export_flags=(--include-exports)
fi
if (( mapped_engine )); then
    run_step 'the container user writes the source home' 'wrote' in_box "$src" 'touch ~/sub && echo wrote'
fi
sleep 1

# --- a running box needs --stop ---------------------------------------------
expect_fail_step 'a running box is refused without --stop' 'stop it first' \
    "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$copy" "$src"
run_step 'the refused clone left no image' 'gone' image_gone "$(private_image "$copy")"

# --- a copy of the box --------------------------------------------------------
run_step 'copy the running box with --stop' "$copy" \
    "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$copy" --stop "${export_flags[@]}" --memory 512m "$src"
run_step '--stop started the source again' 'state=running;' state "$src"
run_step 'the copy runs on its own image' "$(private_image "$copy")" \
    inspect_field "$copy" 'j["image"]'
run_step 'the copy keeps the file' 'mark' in_box "$copy" 'cat /var/tmp/otter-cln-mark'
run_step 'the copy ran its own first-time setup' 'newer' newer_ready "$src_ready" "$copy"
run_step 'the copy records where it came from' "$src (box)" \
    "${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" "$copy"
run_step '--memory shows in inspect' '512m' inspect_field "$copy" 'j["options"]["memory"]'
run_step 'the copy gets a new home next to the source'"'"'s' 'exists' exists "$work/boxes/$copy"
run_step 'the copy writes its own home' 'wrote' in_box "$copy" 'touch ~/mine && echo wrote'
run_step 'its file is in the new home' 'exists' exists "$work/boxes/$copy/mine"
if (( ! mapped_engine )); then
    run_step '--include-exports made the binary for the copy' 'exists' exists "$work/.local/bin/busybox-$export_prefix$copy"
fi

# --- a fresh box from the image ----------------------------------------------
run_step 'a fresh clone from the image' "$fresh" \
    "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$fresh" --from image "$src"
run_step 'the fresh clone ran the hook again' 'hook' in_box "$fresh" 'cat /var/tmp/otter-cln-hook'
run_step 'the fresh clone has no copied file' 'no-mark' \
    in_box "$fresh" 'test -e /var/tmp/otter-cln-mark || echo no-mark'
run_step 'a fresh clone of the copy' "$again" \
    "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$again" --from image --no-entry "$copy"
run_step 'a clone of a clone records the registry image' 'registry' \
    inspect_field "$again" '"registry" if not j["options"]["image"].startswith("localhost/") else j["options"]["image"]'

# --- homes ----------------------------------------------------------------------
run_step 'stop the source' '' "${E2E_OTTER[@]}" stop "${E2E_ROOT_FLAGS[@]}" "$src"
run_step 'a clone sharing the source home' "$reuse" \
    "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$reuse" --reuse-home "$src"
run_step 'it writes the shared home' 'wrote' in_box "$reuse" 'touch ~/shared && echo wrote'
run_step 'its file is in the source home' 'exists' exists "$src_home/shared"
run_step 'stop the source again' '' "${E2E_OTTER[@]}" stop "${E2E_ROOT_FLAGS[@]}" "$src"
run_step 'a clone with a copy of the source home' "$dup" \
    "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$dup" --duplicate-home "$src"
run_step 'the copied home has your file' 'keep' cat "$work/boxes/$dup/keep"
run_step 'your file is still yours' "owner=$(id -u);" owner "$work/boxes/$dup/keep"
if (( mapped_engine )); then
    run_step "the container user's file keeps its sub-UID" "owner=$sub;" owner "$work/boxes/$dup/sub"
fi

# --- removal ----------------------------------------------------------------------
run_step 'remove --rm-home of a sharing clone' 'removed' \
    "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force --rm-home "$reuse"
run_step 'the shared home is kept' 'exists' exists "$src_home/keep"
run_step 'remove the copy' 'removed' "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$copy"
run_step "remove deleted the copy's private image" 'gone' image_gone "$(private_image "$copy")"
run_step "the source's home is kept" 'exists' exists "$src_home/keep"
expect_fail_step 'a clone named like an existing box is refused' 'already exists' \
    "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$fresh" "$src"
run_step 'the refused clone made no image' 'gone' image_gone "$(private_image "$fresh")"
# A clone that shared the home never took it from its owner.
run_step 'the source still owns its home' 'removed' \
    "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force --rm-home "$src"
run_step 'remove --rm-home deleted it' 'gone' folder_gone "$src_home"

if (( ${#E2E_FAILURES[@]} > 0 )); then
    fail "failed steps: ${E2E_FAILURES[*]}"
    exit 1
fi
printf 'all clone steps passed\n'
