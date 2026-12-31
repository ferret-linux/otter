#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Shared implementation for tests/e2e/ci/<distro>.sh. Distro scripts only
# pick a distro/image and optionally set OTTER_E2E_SKIP_REASON.
#
# The helpers and state below are used by those sourcing scripts, not here.
# shellcheck disable=SC2034,SC2317,SC2329

E2E_OTTER=()
E2E_ENGINE=()
E2E_ROOT_FLAGS=()
E2E_CONTAINER=''
E2E_CLONE=''
E2E_RESTORE=''
E2E_BACKUP_DIR=''
E2E_BACKUP_ARCHIVE=''
E2E_VOLUME_DIR=''
E2E_ANCHOR_DIR="${HOME}/.local/share/otter/containers"
E2E_FAILURES=()
# Package installed with --additional-packages; distro scripts may override
# it where the short name is ambiguous (Portage needs a category).
E2E_EXTRA_PACKAGE='git'

pass() { printf 'ok   %s\n' "$1"; }
fail() { printf 'FAIL %s\n' "$1" >&2; }
skip() { printf 'SKIP %s\n' "$1"; }
die() { fail "$1"; exit 2; }

# unavailable: this machine can't run the checks. Locally that is a skip; in
# CI it fails the job, so a job can never pass having tested nothing.
unavailable() {
    if is_truthy "${CI:-}"; then
        die "$1"
    fi
    skip "$1"
}

# rootless_engine_ready <runtime>: the runtime and otter are on PATH and, for
# docker, the selected daemon is rootless. Reports and returns 1 otherwise.
rootless_engine_ready() {
    if ! command -v "$1" >/dev/null 2>&1; then
        unavailable "$1 is not installed"
        return 1
    fi
    if ! command -v otter >/dev/null 2>&1; then
        unavailable 'otter is not on PATH; build it with make build and add otter/bin to PATH'
        return 1
    fi
    if [[ "$1" == docker ]] &&
        ! docker info --format '{{range .SecurityOptions}}{{println .}}{{end}}' | grep -Fxq 'name=rootless'; then
        unavailable 'the selected Docker daemon is rootful; select a rootless context or socket'
        return 1
    fi
}

is_truthy() {
    case "${1,,}" in
        1 | true | yes | on) return 0 ;;
        *) return 1 ;;
    esac
}

# remove_test_clone removes the clone, which takes its private image with it.
remove_test_clone() {
    local image
    image="$("${E2E_ENGINE[@]}" inspect --format '{{index .Config.Labels "otter.private_image"}}' "$E2E_CLONE")" ||
        return 1
    if [[ ! "$image" =~ ^localhost/otter/.*-${E2E_CLONE,,}:latest$ ]]; then
        fail "unexpected private image for test clone $E2E_CLONE: $image"
        return 1
    fi
    "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$E2E_CLONE" || return 1
    if "${E2E_ENGINE[@]}" image inspect "$image" >/dev/null 2>&1; then
        fail "remove kept the clone's private image $image"
        return 1
    fi
    echo removed
}

cleanup_containers() {
    if [[ -z "$E2E_CONTAINER" ]]; then
        return 0
    fi
    if [[ -n "$E2E_CLONE" ]]; then
        remove_test_clone >/dev/null 2>&1 || true
    fi
    if [[ -n "$E2E_RESTORE" ]]; then
        "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$E2E_RESTORE" >/dev/null 2>&1 || true
    fi
    if [[ -n "$E2E_BACKUP_DIR" ]]; then
        rm -rf "$E2E_BACKUP_DIR"
    fi
    if [[ -n "$E2E_VOLUME_DIR" ]]; then
        rm -rf "$E2E_VOLUME_DIR"
    fi
    "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$E2E_CONTAINER" >/dev/null 2>&1 || true
}

# anchor_path <name>: the container's home anchor on the host.
anchor_path() {
    local key="${E2E_OTTER[1]#--container-manager=}-$1"
    if (( ${#E2E_ROOT_FLAGS[@]} )); then
        key="rootful-$key"
    fi
    printf '%s/%s' "$E2E_ANCHOR_DIR" "$key"
}

check_anchor_resolves() {
    local anchor
    anchor="$(anchor_path "$1")"
    [[ -L "$anchor" && -d "$anchor" ]] || { printf 'anchor %s is missing or dangling\n' "$anchor" >&2; return 1; }
    printf 'anchor %s -> %s\n' "$anchor" "$(readlink "$anchor")"
}

check_anchor_gone() {
    local anchor
    anchor="$(anchor_path "$1")"
    [[ ! -L "$anchor" ]] || { printf 'anchor %s was left behind\n' "$anchor" >&2; return 1; }
    printf 'anchor gone\n'
}

# check_session_leftover <name>: an init box is entered through su under
# otter-subreaper. The session ends with its command, not with what the
# command leaves running, and the leftover is the session reaper's child,
# not the box's PID 1's.
check_session_leftover() {
    timeout 60 "${E2E_OTTER[@]}" enter "${E2E_ROOT_FLAGS[@]}" "$1" -- \
        sh -c '( sleep 299 </dev/null >/dev/null 2>&1 & ); echo left-running' >/dev/null ||
        { printf 'the session waited for what it left running\n' >&2; return 1; }
    "${E2E_OTTER[@]}" enter "${E2E_ROOT_FLAGS[@]}" "$1" -- sh -c '
        for p in /proc/[0-9]*; do
            [ "$(tr "\0" " " < "$p/cmdline" 2>/dev/null)" = "sleep 299 " ] || continue
            parent="$(cut -d " " -f 4 "$p/stat")"
            reaper="$(tr "\0" " " < "/proc/$parent/cmdline")"
            kill "${p#/proc/}"
            case "$reaper" in
                *otter-subreaper*) echo "leftover reaped by the session"; exit 0 ;;
            esac
            echo "the leftover went to pid $parent ($reaper), not the session reaper" >&2
            exit 1
        done
        echo "the leftover is not running" >&2
        exit 1'
}

# check_session_pipes <name>: a session's commands start with SIGPIPE at its
# default, so a pipeline whose reader exits early ends quietly.
check_session_pipes() {
    local out
    out="$("${E2E_OTTER[@]}" enter "${E2E_ROOT_FLAGS[@]}" "$1" -- sh -c 'yes | head -n 1' 2>&1)" || return 1
    [[ "$out" != *'Broken pipe'* ]] || { printf '%s\n' "$out" >&2; return 1; }
    printf 'pipes end quietly\n'
}

# Check that a host terminal does not allocate a terminal for a foreground command.
check_enter_no_tty() {
    python3 - "${E2E_OTTER[@]}" enter "${E2E_ROOT_FLAGS[@]}" --no-tty "$1" -- \
        sh -c 'if [ -t 0 ] || [ -t 1 ]; then exit 99; fi; exit 7' <<'PY'
import os
import pty
import subprocess
import sys

master, slave = pty.openpty()
try:
    result = subprocess.run(sys.argv[1:], stdin=slave, stdout=slave,
                            stderr=subprocess.PIPE, text=True, timeout=30, check=False)
finally:
    os.close(slave)
    os.close(master)
if result.returncode != 7:
    sys.exit(f"enter --no-tty returned {result.returncode}, expected 7: {result.stderr}")
print("no terminal allocated and exit status preserved")
PY
}

# check_options <name> <volume> <package>: inspect --json records them.
check_options() {
    "${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" --json "$1" | python3 -c '
import json, sys
options = json.load(sys.stdin)["options"]
volume, package = sys.argv[1:3]
if options["volumes"] != [volume] or options["extra_packages"] != [package]:
    sys.exit(f"options do not record the volume and package: {options!r}")
print("options recorded")
' "$2" "$3"
}

# same_options <a> <b>: both containers were created with the same options.
# cloned_from is not compared: a clone records its source there.
same_options() {
    local a b
    a="$("${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" --json "$1")" || return 1
    b="$("${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" --json "$2")" || return 1
    python3 -c '
import json, sys
a, b = (json.loads(text)["options"] for text in sys.argv[1:3])
for options in (a, b):
    options.pop("cloned_from", None)
if a != b:
    diff = {k: (a.get(k), b.get(k)) for k in a.keys() | b.keys() if a.get(k) != b.get(k)}
    sys.exit(f"options differ: {diff!r}")
print("options match")
' "$a" "$b"
}

show_output() {
    sed 's/^/      /' "$1" "$2" >&2
}

run_step() {
    local name="$1"
    local expected="$2"
    shift 2
    local out
    local err
    local status
    out="$(mktemp)"
    err="$(mktemp)"
    printf '  $ %s\n' "$*"
    if "$@" >"$out" 2>"$err"; then
        if [[ -n "$expected" ]] && ! grep -Fq -- "$expected" "$out" && ! grep -Fq -- "$expected" "$err"; then
            fail "$name (missing expected text: $expected)"
            show_output "$out" "$err"
            E2E_FAILURES+=("$name")
        else
            pass "$name"
        fi
    else
        status=$?
        fail "$name (exit $status)"
        show_output "$out" "$err"
        E2E_FAILURES+=("$name")
    fi
    rm -f "$out" "$err"
}

expect_fail_step() {
    local name="$1"
    local expected="$2"
    shift 2
    local out
    local err
    out="$(mktemp)"
    err="$(mktemp)"
    printf '  $ %s (expected failure)\n' "$*"
    if "$@" >"$out" 2>"$err"; then
        fail "$name (unexpected success)"
        show_output "$out" "$err"
        E2E_FAILURES+=("$name")
    elif ! grep -Fq -- "$expected" "$out" && ! grep -Fq -- "$expected" "$err"; then
        fail "$name (missing expected error: $expected)"
        show_output "$out" "$err"
        E2E_FAILURES+=("$name")
    else
        pass "$name"
    fi
    rm -f "$out" "$err"
}

run_distro_e2e() {
    if (( $# < 2 || $# > 4 )); then
        die "usage: $(basename "$0") [runtime] [mode]"
    fi

    local distro="$1"
    local image="$2"
    local runtime="${3:-podman}"
    local mode="${4:-rootless}"

    case "$runtime" in
        podman | docker | nerdctl) ;;
        *) die "invalid runtime '$runtime' (expected podman, docker or nerdctl)" ;;
    esac
    case "$mode" in
        rootless | rootful) ;;
        *) die "invalid mode '$mode' (expected rootless or rootful)" ;;
    esac

    local suffix="${OTTER_E2E_ID:-$$}"
    if [[ ! "$suffix" =~ ^[A-Za-z0-9][A-Za-z0-9_-]*$ ]] || (( ${#suffix} > 24 )); then
        die "invalid OTTER_E2E_ID '$suffix' (use at most 24 letters, digits, _ or -)"
    fi

    E2E_FAILURES=()
    E2E_CONTAINER="otter-test-${distro}-${suffix}"
    E2E_CLONE="${E2E_CONTAINER}-clone"
    E2E_RESTORE="${E2E_CONTAINER}-restore"
    E2E_OTTER=(otter --container-manager="$runtime")
    E2E_ROOT_FLAGS=()
    E2E_ENGINE=("$runtime")
    if [[ "$mode" == "rootful" ]]; then
        local escalator=''
        local candidate
        # Mirrors rootcheck.Resolve's autodetect order without invoking sudo
        # during resolution; the explicit flag is global and must precede the
        # subcommand.
        for candidate in sudo sudo-rs doas run0 pkexec; do
            if escalator="$(command -v "$candidate" 2>/dev/null)" && [[ -n "$escalator" ]]; then
                break
            fi
        done
        if [[ -z "$escalator" ]]; then
            unavailable 'rootful mode needs a privilege escalation program; install sudo, sudo-rs, doas, run0 or pkexec'
            return 0
        fi
        E2E_OTTER+=(--sudo-command="$escalator")
        E2E_ROOT_FLAGS=(--root)
        E2E_ENGINE=("$escalator" "$runtime")
        case "$(basename "$escalator")" in
            sudo | sudo-rs)
                if ! "$escalator" -n true >/dev/null 2>&1; then
                    unavailable "UNVERIFIED: $(basename "$escalator") cannot elevate non-interactively"
                    return 0
                fi
                ;;
            *)
                printf 'note  UNVERIFIED: %s is not preflighted by this suite\n' "$(basename "$escalator")"
                ;;
        esac
    fi

    printf '==> %s | runtime=%s | mode=%s | container=%s\n' "$distro" "$runtime" "$mode" "$E2E_CONTAINER"

    if [[ -n "${OTTER_E2E_SKIP_REASON:-}" ]]; then
        skip "OTTER_E2E_SKIP_REASON: $OTTER_E2E_SKIP_REASON"
        return 0
    fi
    if [[ "$mode" == rootless ]]; then
        rootless_engine_ready "$runtime" || return 0
    elif ! command -v "$runtime" >/dev/null 2>&1 || ! command -v otter >/dev/null 2>&1; then
        unavailable "$runtime or otter is not on PATH"
        return 0
    fi

    local mutate=0
    if is_truthy "${OTTER_E2E_MUTATE:-}" || is_truthy "${CI:-}"; then
        mutate=1
    fi
    if (( mutate )); then
        local existing name
        if ! existing="$("${E2E_ENGINE[@]}" ps -a --format '{{.Names}}')"; then
            die 'could not check for existing test container names'
        fi
        for name in "$E2E_CONTAINER" "$E2E_CLONE" "$E2E_RESTORE"; do
            if grep -Fxq -- "$name" <<< "$existing"; then
                die "test container name $name is already in use; choose a different OTTER_E2E_ID"
            fi
        done
        # backup appends the format suffix unless --output already ends with
        # it, so give the archive an explicit .ocb name in a private directory.
        E2E_BACKUP_DIR="$(mktemp -d)"
        E2E_VOLUME_DIR="$(mktemp -d)"
        E2E_BACKUP_ARCHIVE="$E2E_BACKUP_DIR/$E2E_CONTAINER.ocb"
        trap cleanup_containers EXIT
    else
        skip 'container-mutating steps are off by default; set OTTER_E2E_MUTATE=1 (CI enables them)'
    fi

    # Read-only checks run in both modes.
    run_step 'registry list' '' "${E2E_OTTER[@]}" registry list
    run_step 'list' '' "${E2E_OTTER[@]}" list "${E2E_ROOT_FLAGS[@]}" --json
    expect_fail_step 'inspect missing container' 'not found' \
        "${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER-missing"

    if (( mutate )); then
        # A pull prints the image reference or an "already up to date" note,
        # never the registry display name, so only its exit status is checked;
        # the create step below proves the image is usable.
        run_step 'registry pull' '' "${E2E_OTTER[@]}" registry pull "${E2E_ROOT_FLAGS[@]}" "$image"
        local volume="$E2E_VOLUME_DIR:/mnt/otter-e2e"
        run_step 'create' "$E2E_CONTAINER" \
            "${E2E_OTTER[@]}" create "${E2E_ROOT_FLAGS[@]}" --image "$image" --initsystem \
            --additional-packages "$E2E_EXTRA_PACKAGE" --volume "$volume" --shell bash "$E2E_CONTAINER"
        run_step 'create records its options' 'options recorded' \
            check_options "$E2E_CONTAINER" "$volume" "$E2E_EXTRA_PACKAGE"
        run_step 'home anchor resolves' 'anchor' check_anchor_resolves "$E2E_CONTAINER"
        run_step 'start' '' "${E2E_OTTER[@]}" start "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER"
        run_step 'list created container' "\"name\": \"$E2E_CONTAINER\"" \
            "${E2E_OTTER[@]}" list "${E2E_ROOT_FLAGS[@]}" --json
        run_step 'inspect' "\"name\": \"$E2E_CONTAINER\"" \
            "${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" --json "$E2E_CONTAINER"
        run_step 'journal' '' \
            "${E2E_OTTER[@]}" journal "${E2E_ROOT_FLAGS[@]}" --tail 20 --timestamps "$E2E_CONTAINER"
        run_step 'restart' 'restarted' "${E2E_OTTER[@]}" restart "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER"
        run_step 'enter' 'otter-e2e-entered' \
            "${E2E_OTTER[@]}" enter "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER" -- printf 'otter-e2e-entered\n'
        run_step 'enter --no-tty' 'no terminal allocated and exit status preserved' \
            check_enter_no_tty "$E2E_CONTAINER"
        run_step 'a session ends with its command' 'leftover reaped by the session' \
            check_session_leftover "$E2E_CONTAINER"
        run_step 'pipes in a session end quietly' 'pipes end quietly' check_session_pipes "$E2E_CONTAINER"
        run_step 'lock' 'locked' "${E2E_OTTER[@]}" lock "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER"
        run_step 'unlock' 'unlocked' "${E2E_OTTER[@]}" unlock "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER"
        run_step 'pause' 'paused' "${E2E_OTTER[@]}" pause "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER"
        run_step 'stop' '' "${E2E_OTTER[@]}" stop "${E2E_ROOT_FLAGS[@]}" "$E2E_CONTAINER"
        run_step 'clone' "$E2E_CLONE" \
            "${E2E_OTTER[@]}" clone "${E2E_ROOT_FLAGS[@]}" --as "$E2E_CLONE" "$E2E_CONTAINER"
        run_step 'clone keeps every option' 'options match' same_options "$E2E_CONTAINER" "$E2E_CLONE"
        run_step 'remove clone and its image' 'removed' remove_test_clone
        run_step 'backup stopped container' "$E2E_CONTAINER" \
            "${E2E_OTTER[@]}" backup "${E2E_ROOT_FLAGS[@]}" --output "$E2E_BACKUP_ARCHIVE" "$E2E_CONTAINER"
        run_step 'restore plan' '"status": "would_change"' \
            "${E2E_OTTER[@]}" restore "${E2E_ROOT_FLAGS[@]}" --name "$E2E_RESTORE" --no-apply --json "$E2E_BACKUP_ARCHIVE"
        run_step 'restore stopped container' "$E2E_RESTORE" \
            "${E2E_OTTER[@]}" restore "${E2E_ROOT_FLAGS[@]}" --name "$E2E_RESTORE" "$E2E_BACKUP_ARCHIVE"
        run_step 'inspect restored container' "\"name\": \"$E2E_RESTORE\"" \
            "${E2E_OTTER[@]}" inspect "${E2E_ROOT_FLAGS[@]}" --json "$E2E_RESTORE"
        run_step 'restore keeps every option' 'options match' \
            same_options "$E2E_CONTAINER" "$E2E_RESTORE"
        run_step 'remove restored container' 'removed' \
            "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$E2E_RESTORE"
        run_step 'remove' 'removed' \
            "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$E2E_CONTAINER"
        run_step 'remove deletes the home anchor' 'anchor gone' check_anchor_gone "$E2E_CONTAINER"
    fi

    if (( ${#E2E_FAILURES[@]} > 0 )); then
        fail "failed steps: ${E2E_FAILURES[*]}"
        return 1
    fi
    printf 'all steps passed\n'
    return 0
}
