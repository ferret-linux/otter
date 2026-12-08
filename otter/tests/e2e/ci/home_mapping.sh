#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: OTTER_E2E_MUTATE=1 ./home_mapping.sh <runtime> [rootless]
#   runtime: podman | docker | nerdctl
#
# Real-engine checks for home mapping. On rootless docker and nerdctl the
# container user is one of your sub-UIDs; for each choice the container user
# writes the home, otter-init records the mode it used, and your own files
# stay yours:
#   - auto on a custom home uses ACLs; on the shared home, the FUSE layer;
#   - fuse shows your files as the container user's, and stores its files as
#     yours; it survives an init system and a restart, and otter upgrade
#     keeps exactly one layer;
#   - --unshare-devsys keeps FUSE (the container is privileged, so the
#     engine still creates /dev/fuse), and doctor reports the mode in use;
#   - chown gives the home to the container user;
#   - remove --rm-home deletes a home holding sub-UID files.
# On podman nothing is mapped: the engine runs the container user as you.
#
# otter runs with a scratch HOME, so the shared home and every custom home
# are scratch folders, never your real home. Every container is named
# otter-hm-*, and removed on exit.

set -euo pipefail

# shellcheck source=tests/e2e/ci/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

runtime="${1:-podman}"
mode="${2:-rootless}"
case "$runtime" in
    podman | docker | nerdctl) ;;
    *) die "invalid runtime '$runtime' (expected podman, docker or nerdctl)" ;;
esac
[[ "$mode" == rootless ]] || die 'home mapping checks run rootless only'
is_truthy "${OTTER_E2E_MUTATE:-}" || { skip 'set OTTER_E2E_MUTATE=1 to run the container-mutating checks'; exit 0; }
command -v "$runtime" >/dev/null 2>&1 || { skip "$runtime is not installed"; exit 0; }
command -v otter >/dev/null 2>&1 || { skip 'otter is not on PATH'; exit 0; }
if [[ "$runtime" == docker ]] &&
    ! docker info --format '{{range .SecurityOptions}}{{println .}}{{end}}' | grep -Fxq 'name=rootless'; then
    skip 'the selected Docker daemon is rootful; select a rootless context or socket'
    exit 0
fi

suffix="${OTTER_E2E_ID:-$$}"
[[ "$suffix" =~ ^[A-Za-z0-9][A-Za-z0-9_-]{0,23}$ ]] || die "invalid OTTER_E2E_ID '$suffix'"
image="${OTTER_E2E_IMAGE:-alpine}"
# The engine's own image for emptying the scratch folder as its root.
clean_image="${OTTER_E2E_CLEAN_IMAGE:-docker.io/library/alpine:latest}"
work="$(mktemp -d "${TMPDIR:-/tmp}/otter-hm.XXXXXX")"
# The engine keeps its state under the real data folder.
data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
E2E_OTTER=(env HOME="$work" XDG_DATA_HOME="$data_home" otter --container-manager="$runtime")
E2E_FAILURES=()
# nerdctl on hosts without the CNI bridge plugin needs the host network.
create_flags=(--no-entry)
if [[ "$runtime" == nerdctl ]]; then
    create_flags+=(--additional-flags "--net=host")
fi

uid="$(id -u)"
if [[ "$runtime" == podman ]]; then
    sub="$uid"
else
    base="$(awk -F: -v u="$(id -un)" '$1 == u { print $2; exit }' /etc/subuid)"
    [[ -n "$base" ]] || die "no /etc/subuid range for $(id -un)"
    # Container root is you; container UID n is the range's (n - 1)th ID.
    sub=$((base + uid - 1))
fi

acl="otter-hm-acl-$suffix"
shared="otter-hm-shared-$suffix"
fuse="otter-hm-fuse-$suffix"
chowned="otter-hm-chown-$suffix"
devsys="otter-hm-devsys-$suffix"
init="otter-hm-init-$suffix"
pod="otter-hm-podman-$suffix"
names=("$acl" "$shared" "$fuse" "$chowned" "$devsys" "$init" "$pod")

existing="$("$runtime" ps -a --format '{{.Names}}')" || die 'could not list containers'
for name in "${names[@]}"; do
    if grep -Fxq -- "$name" <<< "$existing"; then
        die "test container name $name is already in use; choose a different OTTER_E2E_ID"
    fi
done

cleanup() {
    local name
    for name in "${names[@]}"; do
        "${E2E_OTTER[@]}" remove --force "$name" >/dev/null 2>&1 || true
    done
    if [[ "$runtime" != podman ]]; then
        # Files of the container user belong to a sub-UID; the engine's root
        # can delete them.
        "$runtime" run --rm --net none --user 0:0 --entrypoint /bin/sh -v "$work:/w" "$clean_image" \
            -c 'find /w -xdev -mindepth 1 -delete' >/dev/null 2>&1 || true
    fi
    rm -rf "$work"
}
trap cleanup EXIT

owner() { printf 'owner=%s;\n' "$(stat -c %u "$1")"; }
mapped() { "${E2E_OTTER[@]}" enter "$1" -- cat /usr/lib/otter/markers/home-mapped; }
writes() { "${E2E_OTTER[@]}" enter "$1" -- sh -c "touch ~/$2 && echo wrote"; }
gone() { if [[ -e "$1" ]]; then ls -la "$1"; return 1; fi; echo gone; }
home_layers() {
    "${E2E_OTTER[@]}" enter "$1" -- sh -c 'printf "layers=%s;\n" "$(grep -c -- " - fuse.otter otter-home " /proc/self/mountinfo)"'
}
# otter reads markers by copying /usr/lib/otter/markers out whole: it holds
# only small files, never a folder or a mount such as the raw home.
marker_folder_small() {
    local entries
    entries="$("$runtime" cp "$1:/usr/lib/otter/markers" - | tar -tv)" || return 1
    if grep -v '^-' <<< "$entries" | grep -v ' markers/$'; then
        return 1
    fi
    echo small
}
create() {
    local name="$1"
    shift
    run_step "create $name" "$name" "${E2E_OTTER[@]}" create --image "$image" "${create_flags[@]}" "$@" "$name"
}
new_home() {
    mkdir -p "$work/homes/$1"
    echo keep > "$work/homes/$1/keep"
    printf '%s\n' "$work/homes/$1"
}

printf '==> home mapping | runtime=%s | mode=%s | container user on the host=%s\n' "$runtime" "$mode" "$sub"

if [[ "$runtime" == podman ]]; then
    # --- Podman: the engine maps the user; otter maps nothing ---------------
    home="$(new_home podman)"
    create "$pod" --home "$home" --home-mapping fuse
    run_step 'podman: the container user writes the home' 'wrote' writes "$pod" x
    run_step 'podman: no home mapping is recorded' 'no-choice' \
        "${E2E_OTTER[@]}" enter "$pod" -- sh -c 'test -e /usr/lib/otter/markers/home-mapping || echo no-choice'
    run_step 'podman: nothing is mapped' 'none' mapped "$pod"
    run_step 'podman: x is yours' "owner=$uid;" owner "$home/x"
    run_step 'podman: --rm-home removes the home' 'removed' "${E2E_OTTER[@]}" remove --force --rm-home "$pod"
    run_step 'podman: the home is gone' 'gone' gone "$home"
else
    # --- auto, custom home: ACLs ---------------------------------------------
    acl_home="$(new_home acl)"
    create "$acl" --home "$acl_home"
    run_step 'acl: the container user writes the home and your file' 'wrote' \
        "${E2E_OTTER[@]}" enter "$acl" -- sh -c 'touch ~/x && echo more >> ~/keep && mkdir -p ~/deep/er && touch ~/deep/er/f && echo wrote'
    run_step 'acl: home mapping in use' 'acl' mapped "$acl"
    run_step "acl: x belongs to the container user's sub-UID" "owner=$sub;" owner "$acl_home/x"
    run_step 'acl: keep is still yours' "owner=$uid;" owner "$acl_home/keep"
    run_step 'acl: you can delete x' '' rm -f "$acl_home/x"

    # --- auto, shared home: the FUSE layer -----------------------------------
    echo keep > "$work/keep"
    create "$shared"
    run_step 'shared: the container user writes the home' 'wrote' writes "$shared" x
    run_step 'shared: home mapping in use' 'fuse' mapped "$shared"
    run_step 'shared: x is yours' "owner=$uid;" owner "$work/x"
    run_step 'shared: keep is still yours' "owner=$uid;" owner "$work/keep"
    run_step 'remove the shared-home container' 'removed' "${E2E_OTTER[@]}" remove --force "$shared"

    # --- fuse, custom home ---------------------------------------------------
    fuse_home="$(new_home fuse)"
    create "$fuse" --home "$fuse_home" --home-mapping fuse
    run_step 'fuse: the container user writes the home' 'wrote' writes "$fuse" x
    run_step 'fuse: home mapping in use' 'fuse' mapped "$fuse"
    run_step 'fuse: x is yours' "owner=$uid;" owner "$fuse_home/x"
    run_step 'fuse: x shows as the container user'"'"'s' "owner=$uid;" \
        "${E2E_OTTER[@]}" enter "$fuse" -- sh -c 'printf "owner=%s;\n" "$(stat -c %u ~/x)"'
    run_step 'fuse: keep shows as the container user'"'"'s' "owner=$uid;" \
        "${E2E_OTTER[@]}" enter "$fuse" -- sh -c 'printf "owner=%s;\n" "$(stat -c %u ~/keep)"'
    run_step 'fuse: keep is still yours' "owner=$uid;" owner "$fuse_home/keep"
    run_step 'fuse: one home layer' 'layers=1;' home_layers "$fuse"
    run_step 'fuse: the marker folder holds no home and no binary' 'small' marker_folder_small "$fuse"
    run_step 'fuse: otter upgrade' '' "${E2E_OTTER[@]}" upgrade "$fuse"
    run_step 'fuse: still one home layer after the upgrade' 'layers=1;' home_layers "$fuse"
    run_step 'fuse: the home still works after the upgrade' 'wrote' writes "$fuse" z

    # --- chown, custom home --------------------------------------------------
    chown_home="$(new_home chown)"
    create "$chowned" --home "$chown_home" --home-mapping chown
    run_step 'chown: the container user writes the home' 'wrote' writes "$chowned" x
    run_step 'chown: home mapping in use' 'chown' mapped "$chowned"
    run_step "chown: x belongs to the container user's sub-UID" "owner=$sub;" owner "$chown_home/x"
    run_step 'chown: keep was given to the container user' "owner=$sub;" owner "$chown_home/keep"
    run_step 'chown: --rm-home removes the home' 'removed' \
        "${E2E_OTTER[@]}" remove --force --rm-home "$chowned"
    run_step 'chown: the home is gone' 'gone' gone "$chown_home"

    # --- fuse with --unshare-devsys: privileged, so /dev/fuse stays ---------
    devsys_home="$(new_home devsys)"
    create "$devsys" --home "$devsys_home" --home-mapping fuse --unshare-devsys
    run_step 'devsys: the container user writes the home' 'wrote' writes "$devsys" x
    run_step 'devsys: still uses fuse' 'fuse' mapped "$devsys"
    run_step 'devsys: doctor reports the mode in use' 'in use: fuse' \
        "${E2E_OTTER[@]}" enter "$devsys" -- sh -c 'otter doctor 2>&1 || :'

    # --- fuse with an init system, across a restart --------------------------
    init_home="$(new_home init)"
    create "$init" --home "$init_home" --home-mapping fuse --initsystem
    run_step 'init: the container user writes the home' 'wrote' writes "$init" x
    run_step 'init: home mapping in use' 'fuse' mapped "$init"
    run_step 'init: stop' '' "${E2E_OTTER[@]}" stop "$init"
    run_step 'init: after a restart the home works and x is readable' 'wrote' \
        "${E2E_OTTER[@]}" enter "$init" -- sh -c 'touch ~/y && test -r ~/x && echo wrote'
    run_step 'init: y is yours' "owner=$uid;" owner "$init_home/y"

    # --- --rm-home deletes a home holding sub-UID files ----------------------
    run_step 'acl: --rm-home removes the home' 'removed' "${E2E_OTTER[@]}" remove --force --rm-home "$acl"
    run_step 'acl: the home is gone' 'gone' gone "$acl_home"
fi

if (( ${#E2E_FAILURES[@]} > 0 )); then
    fail "failed steps: ${E2E_FAILURES[*]}"
    exit 1
fi
printf 'all home mapping steps passed\n'
