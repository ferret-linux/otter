#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# Real-engine checks for otter modify, one engine and mode per run:
#   - limits (memory, swap, cpu threads, cpuset, pids) change on a running
#     box, show in inspect at once and reach the box's cgroup;
#   - --no-apply changes nothing; a call that changes nothing is refused;
#   - --home applies at the next start, with the old home kept; --restart
#     applies it now; --shared-home and back;
#   - --home-mapping switches on rootless docker/nerdctl, and is refused
#     where the engine maps the user itself.
#
# otter runs with a scratch HOME, so every home is a scratch folder, never
# your real home. The box is named otter-mod-*, and removed on exit.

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
work="$(mktemp -d "${TMPDIR:-/tmp}/otter-mod.XXXXXX")"
# The engine keeps its state under the real data folder.
data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
E2E_OTTER=(env HOME="$work" XDG_DATA_HOME="$data_home" otter --container-manager="$runtime")
E2E_ENGINE=("$runtime")
E2E_ROOT_FLAGS=()
E2E_FAILURES=()
if [[ "$mode" == rootful ]]; then
    escalator=''
    for candidate in sudo sudo-rs doas run0 pkexec; do
        if escalator="$(command -v "$candidate" 2>/dev/null)" && [[ -n "$escalator" ]]; then
            break
        fi
    done
    if [[ -z "$escalator" ]] || ! command -v "$runtime" >/dev/null 2>&1 || ! command -v otter >/dev/null 2>&1; then
        unavailable "rootful modify checks need $runtime, otter and a privilege escalation program"
        exit 0
    fi
    E2E_OTTER+=(--sudo-command="$escalator")
    E2E_ROOT_FLAGS=(--root)
    E2E_ENGINE=("$escalator" "$runtime")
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
fi

# A rootless cpuset needs systemd to delegate the cpuset controller to you.
cpuset_ok=1
if [[ "$mode" == rootless ]]; then
    uid="$(id -u)"
    controllers="/sys/fs/cgroup/user.slice/user-$uid.slice/user@$uid.service/cgroup.controllers"
    if [[ -r "$controllers" ]] && ! grep -qw cpuset "$controllers"; then
        cpuset_ok=0
    fi
fi

box="otter-mod-box-$suffix"

existing="$("${E2E_ENGINE[@]}" ps -a --format '{{.Names}}')" || die 'could not list containers'
if grep -Fxq -- "$box" <<< "$existing"; then
    die "test container name $box is already in use; choose a different OTTER_E2E_ID"
fi

cleanup() {
    "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$box" >/dev/null 2>&1 || true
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
exists() { if [[ -e "$1" ]]; then echo exists; else echo "missing $1"; return 1; fi; }
modify() { "${E2E_OTTER[@]}" modify "${E2E_ROOT_FLAGS[@]}" "$@"; }
restart_box() {
    "${E2E_OTTER[@]}" stop "${E2E_ROOT_FLAGS[@]}" "$box" >/dev/null && in_box "$box" 'echo started'
}
# Resolve the engine's PID in the host cgroup tree. A container can see the
# host's /sys mount and its own cgroup namespace at the same time.
cgroup_limit() {
    local pid cgroup
    pid="$("${E2E_ENGINE[@]}" inspect --format '{{.State.Pid}}' "$box")" || return 1
    [[ "$pid" =~ ^[1-9][0-9]*$ ]] || return 1
    cgroup="$(awk -F: '$1 == "0" && $2 == "" { print $3; exit }' "/proc/$pid/cgroup")" || return 1
    [[ "$cgroup" == /* ]] || return 1
    cat "/sys/fs/cgroup$cgroup/$1"
}

printf '==> modify | runtime=%s | mode=%s\n' "$runtime" "$mode"

home_a="$work/boxes/a"
home_b="$work/boxes/b"
mkdir -p "$home_a" "$home_b"
echo a > "$home_a/mark"
echo b > "$home_b/mark"
echo shared > "$work/mark"
run_step 'create the box' "$box" "${E2E_OTTER[@]}" create "${E2E_ROOT_FLAGS[@]}" --image "$image" \
    "${create_flags[@]}" --home "$home_a" --memory 512m "$box"
run_step 'the box runs on its home' 'a' in_box "$box" 'cat ~/mark'

# --- limits -------------------------------------------------------------------
run_step '--no-apply shows the change' '"dry_run":true' modify --memory 2g --no-apply --json "$box"
run_step '--no-apply changed nothing' '512mb' inspect_field "$box" 'j["memory"]'
run_step 'change the limits of a running box' 'memory: 512m → 1g (now)' \
    modify --memory 1g --swap 0 --cpu-threads 1 --pids-limit 512 "$box"
if (( cpuset_ok )); then
    run_step 'change the cpuset' 'cpuset: none → 0 (now)' modify --cpuset 0 "$box"
    run_step 'inspect shows the cpuset' "'0'" inspect_field "$box" 'repr(j["options"]["cpuset"])'
else
    expect_fail_step 'a cpuset systemd does not delegate is refused' 'needs the cpuset cgroup controller' \
        modify --cpuset 0 "$box"
fi
run_step 'the box keeps running' 'state=running;' state "$box"
run_step 'inspect shows the memory' '1024mb' inspect_field "$box" 'j["memory"]'
run_step 'inspect shows the cpu threads' '1' inspect_field "$box" 'j["cpu_threads"]'
run_step 'inspect shows the pids limit' '512' inspect_field "$box" 'j["options"]["pids_limit"]'
run_step "the box's cgroup has the memory limit" '1073741824' cgroup_limit memory.max
run_step "the box's cgroup has the pids limit" '512' cgroup_limit pids.max
run_step '--swap alone keeps the memory' 'swap: 0m → 256m (now)' modify --swap 256m "$box"
run_step 'the memory is kept' '1024mb' inspect_field "$box" 'j["memory"]'
expect_fail_step 'asking for what the box has is refused' 'nothing to change' modify --memory 1g "$box"

# A stopped box takes limits too; they apply when it starts. (podman's
# inspect shows a stopped box's old limits until it starts again.)
run_step 'stop the box' '' "${E2E_OTTER[@]}" stop "${E2E_ROOT_FLAGS[@]}" "$box"
run_step 'change the limits of a stopped box' 'memory: 1g → 768m (now)' \
    modify --memory 768m --pids-limit 300 "$box"
run_step 'start the box again' 'started' in_box "$box" 'echo started'
run_step "the started box's cgroup has the memory limit" '805306368' cgroup_limit memory.max
run_step "the started box's cgroup has the pids limit" '300' cgroup_limit pids.max
run_step 'inspect shows the new memory' '768mb' inspect_field "$box" 'j["memory"]'
run_step 'inspect shows the new pids limit' '300' inspect_field "$box" 'j["options"]["pids_limit"]'
run_step 'the swap is kept' '256m' inspect_field "$box" 'j["options"]["swap"]'

# --- home ---------------------------------------------------------------------
run_step 'point the box at another home' '(next start)' modify --home "$home_b" "$box"
run_step 'a running box keeps its home until it starts again' 'a' in_box "$box" 'cat ~/mark'
run_step 'restart the box' 'started' restart_box
run_step 'the new home is used after a restart' 'b' in_box "$box" 'cat ~/mark'
run_step 'the old home is kept' 'exists' exists "$home_a/mark"
run_step 'the new home is marked as the box'"'"'s' "$box" cat "$home_b/.otter-custom-home"
run_step '--shared-home with --restart' 'Restarted' modify --shared-home --restart "$box"
run_step 'the box uses your home now' 'shared' in_box "$box" 'cat ~/mark'
run_step 'back to its own home with --restart' 'Restarted' modify --home "$home_a" --restart "$box"
run_step 'the box uses its own home again' 'a' in_box "$box" 'cat ~/mark'
expect_fail_step '--restart with only limits is refused' '--restart is for a home' \
    modify --memory 2g --restart "$box"

# --- home mapping -------------------------------------------------------------
if (( mapped_engine )); then
    run_step 'switch the home mapping to fuse' 'home-mapping: ' modify --home-mapping fuse --restart "$box"
    run_step 'inspect records fuse' 'fuse' inspect_field "$box" 'j["options"]["home_mapping"]'
    run_step 'the home works through fuse' 'a' in_box "$box" 'cat ~/mark'
    run_step 'the box writes its home through fuse' 'wrote' in_box "$box" 'touch ~/new && echo wrote'
    run_step 'switch the home mapping to acl' 'home-mapping: fuse → acl' modify --home-mapping acl --restart "$box"
    run_step 'inspect records acl' 'acl' inspect_field "$box" 'j["options"]["home_mapping"]'
    run_step 'the home works through acl' 'a' in_box "$box" 'cat ~/mark'
else
    expect_fail_step '--home-mapping is refused where the engine maps the user' 'maps the box user to you itself' \
        modify --home-mapping fuse "$box"
fi

if (( ${#E2E_FAILURES[@]} > 0 )); then
    fail "failed steps: ${E2E_FAILURES[*]}"
    exit 1
fi
printf 'all modify steps passed\n'
