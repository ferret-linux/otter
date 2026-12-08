#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: OTTER_E2E_MUTATE=1 ./foundation.sh <runtime> [rootless]
#   runtime: podman | docker | nerdctl
#
# Real-engine checks for the home anchor and the nerdctl quick start, which
# the distro flow (common.sh) does not cover:
#   - re-pointing a custom home's anchor between two starts changes the home,
#     and otter-init records the new custom home;
#   - in a shared home, enter keeps the working directory;
#   - on rootless nerdctl, reading a stopped container's markers starts and
#     stops it without changing its exit code, and a broken one stays broken.
# The home checks run on podman and docker; on rootless nerdctl the container
# user is a sub-UID and the home is shared by home mapping, which
# home_mapping.sh covers. The nerdctl container gets a custom home in a
# scratch directory, never the real one. Every container is named otter-fdn-*, and removed on exit.

set -euo pipefail

# shellcheck source=tests/e2e/ci/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

runtime="${1:-podman}"
mode="${2:-rootless}"
case "$runtime" in
    podman | docker | nerdctl) ;;
    *) die "invalid runtime '$runtime' (expected podman, docker or nerdctl)" ;;
esac
[[ "$mode" == rootless ]] || die 'foundation checks run rootless only'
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
E2E_OTTER=(otter --container-manager="$runtime")
E2E_ROOT_FLAGS=()
E2E_ENGINE=("$runtime")
E2E_FAILURES=()
# nerdctl on hosts without the CNI bridge plugin needs the host network.
create_flags=(--no-entry)
if [[ "$runtime" == nerdctl ]]; then
    create_flags+=(--additional-flags "--net=host")
fi

custom="otter-fdn-custom-$suffix"
shared="otter-fdn-shared-$suffix"
quick="otter-fdn-quick-$suffix"
isolated="otter-fdn-isolated-$suffix"
work="$(mktemp -d)"
project="$HOME/otter-fdn-proj-$suffix"
names=("$custom" "$shared" "$quick" "$isolated")

existing="$("$runtime" ps -a --format '{{.Names}}')" || die 'could not list containers'
for name in "${names[@]}"; do
    if grep -Fxq -- "$name" <<< "$existing"; then
        die "test container name $name is already in use; choose a different OTTER_E2E_ID"
    fi
done
[[ ! -e "$project" ]] || die "$project already exists"

cleanup() {
    local name
    for name in "${names[@]}"; do
        "${E2E_OTTER[@]}" remove --force "$name" >/dev/null 2>&1 || true
    done
    if [[ "$runtime" == nerdctl ]]; then
        # Files the container user made in the custom home belong to a
        # sub-UID; root in the engine's user namespace can remove them.
        nerdctl run --rm --net none -v "$work:/w" "$image" sh -c 'rm -rf /w/*' >/dev/null 2>&1 || true
    fi
    rm -rf "$work" "$project"
}
trap cleanup EXIT

printf '==> foundation | runtime=%s | mode=%s\n' "$runtime" "$mode"

if [[ "$runtime" != nerdctl ]]; then
    # --- A re-pointed anchor changes the home at the next start ----------------
    mkdir -p "$work/home-a" "$work/home-b"
    : > "$work/home-a/marker-a"
    : > "$work/home-b/marker-b"
    run_step 'create with a custom home' "$custom" \
        "${E2E_OTTER[@]}" create --image "$image" --home "$work/home-a" "${create_flags[@]}" "$custom"
    run_step 'custom home is mounted' 'marker-a' \
        "${E2E_OTTER[@]}" enter "$custom" -- ls -a "/home/$USER"
    run_step 'otter-init records the custom home' "$work/home-a" \
        "${E2E_OTTER[@]}" enter "$custom" -- cat /usr/lib/otter/container.custom-home
    run_step 'stop before re-pointing' '' "${E2E_OTTER[@]}" stop "$custom"
    run_step 're-point the anchor' '' ln -sfn "$work/home-b" "$(anchor_path "$custom")"
    run_step 're-pointed home is mounted at the next start' 'marker-b' \
        "${E2E_OTTER[@]}" enter "$custom" -- ls -a "/home/$USER"
    run_step 'otter-init records the re-pointed home' "$work/home-b" \
        "${E2E_OTTER[@]}" enter "$custom" -- cat /usr/lib/otter/container.custom-home
    run_step 'stop before breaking the anchor' '' "${E2E_OTTER[@]}" stop "$custom"
    rm -rf "$work/home-b"
    expect_fail_step 'start refuses a dangling anchor' 'home anchor' "${E2E_OTTER[@]}" start "$custom"
    run_step 'remove the custom-home container' 'removed' "${E2E_OTTER[@]}" remove --force "$custom"
    run_step 'remove deletes its anchor' 'anchor gone' check_anchor_gone "$custom"

    # Without the host bridge, otter-init still reads the anchor.
    mkdir -p "$work/home-isolated"
    run_step 'create with a custom home and no host bridge' "$isolated" \
        "${E2E_OTTER[@]}" create --image "$image" --home "$work/home-isolated" --unshare-host-fs \
        "${create_flags[@]}" "$isolated"
    run_step 'otter-init records the custom home without the host bridge' "$work/home-isolated" \
        "${E2E_OTTER[@]}" enter "$isolated" -- cat /usr/lib/otter/container.custom-home
    run_step 'remove the isolated container' 'removed' "${E2E_OTTER[@]}" remove --force "$isolated"

    # --- In a shared home, enter keeps the working directory --------------------
    mkdir -p "$project"
    run_step 'create with the shared home' "$shared" \
        "${E2E_OTTER[@]}" create --image "$image" "${create_flags[@]}" "$shared"
    run_step 'shared home has no custom-home marker' 'no-marker' \
        "${E2E_OTTER[@]}" enter "$shared" -- sh -c 'test -e /usr/lib/otter/container.custom-home || echo no-marker'
    enter_from_project() { (cd "$project" && "${E2E_OTTER[@]}" enter "$shared" -- pwd); }
    inspect_stopped() { "${E2E_OTTER[@]}" stop "$shared" >/dev/null && "${E2E_OTTER[@]}" inspect --json "$shared"; }
    run_step 'enter keeps the working directory' "/home/$USER/otter-fdn-proj-$suffix" enter_from_project
    run_step 'stopped container can be inspected' '"options"' inspect_stopped
else
    skip 'home checks: rootless nerdctl home mapping is covered by home_mapping.sh'
fi

# --- Rootless nerdctl: the quick start keeps the exit code -----------------
exit_code() { nerdctl inspect --format '{{.State.ExitCode}}' "$1"; }
state() { nerdctl inspect --format '{{.State.Status}}' "$1"; }
if [[ "$runtime" == nerdctl ]]; then
    mkdir -p "$work/quick-home"
    run_step 'create on rootless nerdctl' "$quick" \
        "${E2E_OTTER[@]}" create --image "$image" --home "$work/quick-home" "${create_flags[@]}" "$quick"
    run_step 'first start' '' "${E2E_OTTER[@]}" start "$quick"
    run_step 'stop' '' "${E2E_OTTER[@]}" stop "$quick"
    before="$(exit_code "$quick")"
    run_step 'inspect reads the markers of a stopped container' '"options"' \
        "${E2E_OTTER[@]}" inspect --json "$quick"
    run_step 'the quick start stops it again' 'exited' state "$quick"
    run_step 'the quick start keeps the exit code' "$before" exit_code "$quick"
    if [[ -e "$HOME/.local/share/otter/hold/nerdctl-$quick" ]]; then
        fail 'the hold file was left behind'
        E2E_FAILURES+=(hold-file)
    else
        pass 'the hold file is removed'
    fi

    run_step 'start it to mark it broken' '' "${E2E_OTTER[@]}" start "$quick"
    run_step 'mark the container broken' '' nerdctl exec "$quick" touch /usr/lib/otter/container.borked
    run_step 'stop the broken container' '' nerdctl stop "$quick"
    "${E2E_OTTER[@]}" start "$quick" >/dev/null 2>&1 || true
    run_step 'it lists as broken' 'broken' "${E2E_OTTER[@]}" list --json
    run_step 'inspect of the broken container' '"options"' "${E2E_OTTER[@]}" inspect --json "$quick"
    run_step 'the quick start keeps it broken' '70' exit_code "$quick"
    run_step 'it still lists as broken' 'broken' "${E2E_OTTER[@]}" list --json
fi

if (( ${#E2E_FAILURES[@]} > 0 )); then
    fail "failed steps: ${E2E_FAILURES[*]}"
    exit 1
fi
printf 'all foundation steps passed\n'
