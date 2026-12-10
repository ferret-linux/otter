#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# Real-engine checks for ephemeral boxes, one engine and mode per run:
#   - otter dip -- true removes the box and its home, and passes the
#     session's exit code through;
#   - closing the terminal under a dip's shell ends the session, and the
#     box goes;
#   - an exit box with a second session open is kept until that ends too;
#   - runs:2 goes after its second session; stop when otter stop stops it;
#     boot once the record's boot ID is another boot's; idle
#     once its last session ended long enough ago;
#   - modify --ephemeral / --no-ephemeral, and a --home of your own kept;
#   - dip --clone copies a normal box, and only the copy goes;
#   - a locked box is kept until it is unlocked;
#   - cleanup plans an orphaned ephemeral home, and removes it in CI.
#
# otter runs with a scratch HOME, so every home is a scratch folder, never
# your real home. Every box is named otter-eph-*, and removed on exit.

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
work="$(mktemp -d "${TMPDIR:-/tmp}/otter-eph.XXXXXX")"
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
        unavailable "rootful ephemeral checks need $runtime, otter and a privilege escalation program"
        exit 0
    fi
    E2E_OTTER+=(--sudo-command="$escalator")
    E2E_ROOT_FLAGS=(--root)
    E2E_ENGINE=("$escalator" "$runtime")
else
    rootless_engine_ready "$runtime" || exit 0
fi
# nerdctl on hosts without the CNI bridge plugin needs the host network.
box_flags=()
if [[ "$runtime" == nerdctl ]]; then
    box_flags+=(--additional-flags "--net=host")
fi

names=(exit code hup term two lost detached runs stop boot idle idle2 mod src copy locked)
boxes=()
for n in "${names[@]}"; do
    boxes+=("otter-eph-$n-$suffix")
done
existing="$("${E2E_ENGINE[@]}" ps -a --format '{{.Names}}')" || die 'could not list containers'
for b in "${boxes[@]}"; do
    if grep -Fxq -- "$b" <<< "$existing"; then
        die "test container name $b is already in use; choose a different OTTER_E2E_ID"
    fi
done
box() { printf 'otter-eph-%s-%s' "$1" "$suffix"; }

cleanup() {
    for b in "${boxes[@]}"; do
        "${E2E_OTTER[@]}" unlock "${E2E_ROOT_FLAGS[@]}" "$b" >/dev/null 2>&1 || true
        "${E2E_OTTER[@]}" remove "${E2E_ROOT_FLAGS[@]}" --force "$b" >/dev/null 2>&1 || true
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

eph_home() { printf '%s/.local/share/otter/ephemeral/%s' "$work" "$1"; }
dip() { "${E2E_OTTER[@]}" dip "${E2E_ROOT_FLAGS[@]}" "$@"; }
otter_cmd() {
    local sub="$1"
    shift
    "${E2E_OTTER[@]}" "$sub" "${E2E_ROOT_FLAGS[@]}" "$@"
}
# exit_code <command...> prints the command's exit code.
exit_code() {
    local status=0
    "$@" >/dev/null 2>&1 || status=$?
    echo "code=$status"
}
gone() {
    if "${E2E_ENGINE[@]}" ps -a --format '{{.Names}}' | grep -Fxq -- "$1"; then
        echo "still there: $1"
        return 1
    fi
    echo gone
}
present() {
    if "${E2E_ENGINE[@]}" ps -a --format '{{.Names}}' | grep -Fxq -- "$1"; then
        echo present
        return 0
    fi
    echo "missing: $1"
    return 1
}
missing_path() { if [[ -e "$1" ]]; then echo "exists $1"; return 1; fi; echo missing; }
existing_path() { if [[ -e "$1" ]]; then echo exists; else echo "missing $1"; return 1; fi; }
# set_state <box> <key> <value> rewrites one key of a box's ephemeral state
# in its host record, as a later boot or a long idle would leave it.
# host_dir prints this machine's folder of host records.
host_dir() {
    local file machine_id
    for file in /etc/machine-id /var/lib/dbus/machine-id /var/lib/otter/machine-id; do
        machine_id="$(cat "$file" 2>/dev/null || true)"
        if [[ "$machine_id" =~ ^[0-9a-f]{32}$ ]]; then
            printf '%s\n' "$work/.local/share/otter/hosts/$machine_id"
            return 0
        fi
    done
    return 1
}
# box_record <box> prints the path of the box's host record.
box_record() {
    local dir id prefix=''
    dir="$(host_dir)" || return 1
    id="$("${E2E_ENGINE[@]}" inspect --format '{{.Id}}' "$1")" || return 1
    [[ "$mode" == rootful ]] && prefix=rootful-
    printf '%s\n' "$dir/boxes/$prefix$runtime-$id.json"
}
# receipts <box> prints the box's receipt folder.
receipts() {
    local record token
    record="$(box_record "$1" 2>/dev/null)" || return 1
    token="$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["creation_token"])' "$record" 2>/dev/null)" ||
        return 1
    printf '%s\n' "$(host_dir)/receipts/$token"
}
# session_started <box> succeeds once a session in the box has written its
# start receipt.
session_started() {
    local dir
    dir="$(receipts "$1")" && compgen -G "$dir/*.start" >/dev/null
}
# wait_for <seconds> <command...> retries the command once a second until
# it succeeds.
wait_for() {
    local tries="$1" _
    shift
    for _ in $(seq 1 "$tries"); do
        "$@" && return 0
        sleep 1
    done
    return 1
}
set_state() {
    local record
    record="$(box_record "$1")" || return 1
    python3 - "$record" "$2" "$3" <<'PY'
import json
import sys

path, key, value = sys.argv[1:]
with open(path, encoding="utf-8") as f:
    record = json.load(f)
record["ephemeral"][key] = value
with open(path, "w", encoding="utf-8") as f:
    json.dump(record, f)
print(f"{key}={value}")
PY
}
# dip_field <box> <key> prints one field of the box's dip list row.
dip_field() {
    otter_cmd dip list --json |
        python3 -c 'import json, sys; print([r.get(sys.argv[2], "") for r in json.load(sys.stdin) if r["name"] == sys.argv[1]])' "$1" "$2"
}
# Close the PTY itself after the interactive shell announces it is ready.
# Closing script(1)'s stdin only sends EOF and can leave sudo's PTY open.
closed_terminal() {
    local name="$1"
    python3 - "${E2E_OTTER[@]}" dip "${E2E_ROOT_FLAGS[@]}" --image "$image" "${box_flags[@]}" \
        --name "$name" -- sh -ic 'printf "%s\n" otter-session-ready; exec sh -i' <<'PYTHON' || return 1
import errno
import os
import pty
import select
import signal
import sys
import time

pid, terminal = pty.fork()
if pid == 0:
    os.execvp(sys.argv[1], sys.argv[1:])

output = bytearray()
ready = False
try:
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline:
        if not select.select([terminal], [], [], 1)[0]:
            continue
        try:
            chunk = os.read(terminal, 4096)
        except OSError as exc:
            if exc.errno != errno.EIO:
                raise
            break
        if not chunk:
            break
        output.extend(chunk)
        if b"otter-session-ready" in output:
            ready = True
            break
finally:
    os.close(terminal)

deadline = time.monotonic() + 45
while time.monotonic() < deadline:
    if os.waitpid(pid, os.WNOHANG)[0]:
        if ready:
            sys.exit(0)
        sys.stderr.buffer.write(output)
        sys.exit("the interactive shell never became ready")
    time.sleep(0.1)
os.kill(pid, signal.SIGKILL)
os.waitpid(pid, 0)
sys.stderr.buffer.write(output)
sys.exit("otter did not exit after its terminal closed")
PYTHON
    gone "$name"
}
term_cleanup() {
    local name="$1"
    python3 - "${E2E_OTTER[@]}" dip "${E2E_ROOT_FLAGS[@]}" --image "$image" "${box_flags[@]}" \
        --name "$name" -- sh -c 'printf "%s\n" otter-session-ready; sleep 60' <<'PYTHON' || return 1
import signal
import subprocess
import sys
import time

proc = subprocess.Popen(sys.argv[1:], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
deadline = time.monotonic() + 120
line = b""
while time.monotonic() < deadline:
    line = proc.stdout.readline()
    if b"otter-session-ready" in line or not line:
        break
if b"otter-session-ready" not in line:
    proc.kill()
    _, err = proc.communicate(timeout=10)
    sys.stderr.buffer.write(err)
    sys.exit("session never became ready")
proc.send_signal(signal.SIGTERM)
try:
    proc.communicate(timeout=20)
except subprocess.TimeoutExpired:
    proc.kill()
    proc.communicate()
    sys.exit("otter did not exit after SIGTERM")
PYTHON
    gone "$name"
}
# two_sessions <box> holds a dip's session open while a second session in
# the box ends, then lets the first end.
two_sessions() {
    dip --image "$image" "${box_flags[@]}" --name "$1" -- sleep 20 >/dev/null 2>&1 &
    wait_for 180 session_started "$1"
    if ! otter_cmd enter "$1" -- true >/dev/null 2>&1; then
        echo 'the second session failed'
        wait
        return 1
    fi
    printf 'after the second session: '
    present "$1" || { wait; return 1; }
    wait
    printf 'after the first: '
    gone "$1"
}
# lost_client <box> kills the otter running a dip's session: the session
# runs on and keeps the box. Its helper is then killed without writing an
# end receipt, and a sweep sees the session gone.
lost_client() {
    local job pid start
    dip --image "$image" "${box_flags[@]}" --name "$1" -- sleep 600 >/dev/null 2>&1 &
    job=$!
    wait_for 180 session_started "$1" || { echo 'the session never started'; return 1; }
    for pid in "$job" $(pgrep -P "$job"); do
        if [[ "$(cat "/proc/$pid/comm" 2>/dev/null)" == otter ]]; then
            kill -9 "$pid"
        fi
    done
    wait "$job" || true
    printf 'without its client: '
    present "$1" || return 1
    otter_cmd dip sweep --json >/dev/null || return 1
    printf 'after a sweep: '
    present "$1" || return 1
    start="$(compgen -G "$(receipts "$1")/*.start" | head -1)"
    pid="$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["pid"])' "$start")" || return 1
    "${E2E_ENGINE[@]}" exec --user root "$1" kill -9 "$pid" || return 1
    otter_cmd dip sweep --json >/dev/null || return 1
    printf 'without its helper: '
    gone "$1"
}
# session_ended <box> succeeds once a session in the box has written its
# end receipt.
session_ended() {
    local dir
    dir="$(receipts "$1")" && compgen -G "$dir/*.end" >/dev/null
}
inspect_field() {
    otter_cmd inspect --json "$1" |
        python3 -c 'import json, sys; j = json.load(sys.stdin); print(eval(sys.argv[1]))' "$2"
}

printf '==> ephemeral | runtime=%s | mode=%s\n' "$runtime" "$mode"

# --- exit ---------------------------------------------------------------------
b="$(box exit)"
run_step 'dip runs a command in a new box' '' dip --image "$image" "${box_flags[@]}" --name "$b" -- true
run_step 'the box went when its session ended' 'gone' gone "$b"
run_step 'its home went with it' 'missing' missing_path "$(eph_home "$b")"
b="$(box code)"
# nerdctl exec exits 1 whatever the command's code, and only prints it.
want_code=7
if [[ "$runtime" == nerdctl ]]; then
    want_code=1
fi
run_step "dip exits with the session's code" "code=$want_code" \
    exit_code dip --image "$image" "${box_flags[@]}" --name "$b" -- sh -c 'exit 7'
run_step 'a failed session still removes the box' 'gone' gone "$b"
b="$(box hup)"
run_step 'closing the terminal under its shell removes the box' 'gone' closed_terminal "$b"
run_step 'and its home' 'missing' missing_path "$(eph_home "$b")"
b="$(box term)"
run_step 'SIGTERM on a running dip session removes the box' 'gone' term_cleanup "$b"
run_step 'and its home after SIGTERM' 'missing' missing_path "$(eph_home "$b")"
b="$(box two)"
run_step 'a box with a session still open is kept' 'after the second session: present' two_sessions "$b"
run_step 'it went when the last session ended' 'gone' gone "$b"
b="$(box lost)"
run_step 'a session that lost its client keeps the box until its helper is gone' \
    'without its helper: gone' lost_client "$b"

# --- a detached session -------------------------------------------------------
b="$(box detached)"
run_step 'dip with runs:2 for a detached session' '' \
    dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy runs:2 -- true
run_step 'a detached session' '' otter_cmd enter --background "$b" -- sleep 5
run_step 'the box is kept while it runs' 'present' present "$b"
run_step 'the detached session ends' '' wait_for 60 session_ended "$b"
run_step 'a sweep counts it' '2 of 2 runs done' otter_cmd dip sweep
run_step 'the box went after its detached run' 'gone' gone "$b"

# --- runs:2 -------------------------------------------------------------------
b="$(box runs)"
run_step 'dip with runs:2' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy runs:2 -- true
run_step 'the box is kept after one run' 'present' present "$b"
run_step 'its own home is under ephemeral/' 'exists' existing_path "$(eph_home "$b")/.otter-custom-home"
run_step 'list marks it' "$b ⧗ runs:2" otter_cmd list
run_step 'list --json carries its marker' '"runs": 1' otter_cmd list --json
run_step 'dip list shows its progress' "['1/2 runs']" dip_field "$b" progress
run_step 'inspect shows when it goes' 'when its 2nd session ends' otter_cmd inspect "$b"
run_step 'a second session' '' otter_cmd enter "$b" -- true
run_step 'the box went after its second run' 'gone' gone "$b"
run_step 'its home went with it' 'missing' missing_path "$(eph_home "$b")"

# --- stop ---------------------------------------------------------------------
b="$(box stop)"
run_step 'dip with stop' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy stop -- true
run_step 'a running box is kept' 'present' present "$b"
run_step 'otter stop removes it' "$b removed: it stopped" otter_cmd stop "$b"
run_step 'the stopped box went' 'gone' gone "$b"
run_step 'and its home' 'missing' missing_path "$(eph_home "$b")"

# --- boot ---------------------------------------------------------------------
b="$(box boot)"
run_step 'dip with boot' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy boot -- true
run_step 'a sweep keeps it this boot' 'kept' otter_cmd dip sweep --json
run_step 'make its record an earlier boot' 'boot_id=an-earlier-boot' set_state "$b" boot_id an-earlier-boot
expect_fail_step 'invalid modify options are rejected before sweeping' 'invalid --memory' \
    otter_cmd modify --memory invalid "$b"
run_step 'the invalid modify kept the box' 'present' present "$b"
run_step 'sweep --no-apply shows it would go' 'would remove' otter_cmd dip sweep --no-apply
run_step 'sweep --no-apply kept it' 'present' present "$b"
run_step 'sweep removes it' 'the host rebooted' otter_cmd dip sweep
run_step 'the box from an earlier boot went' 'gone' gone "$b"

# --- idle ---------------------------------------------------------------------
b="$(box idle)"
run_step 'dip with idle:1m' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy idle:1m -- true
run_step 'a box used just now is kept' 'present' present "$b"
b2="$(box idle2)"
run_step 'dip a second with idle:1m' '' dip --image "$image" "${box_flags[@]}" --name "$b2" --rm-policy idle:1m -- true
run_step 'the second one idled long ago' 'last_session_end=2000-01-01T00:00:00Z' \
    set_state "$b2" last_session_end 2000-01-01T00:00:00Z
expect_fail_step 'a batch sweeps every box it names' "'$b2' was removed: idle for 1m" otter_cmd start "$b" "$b2"
run_step 'the second idle box went' 'gone' gone "$b2"
run_step 'the first was kept' 'present' present "$b"
run_step 'its last session ended long ago' 'last_session_end=2000-01-01T00:00:00Z' \
    set_state "$b" last_session_end 2000-01-01T00:00:00Z
expect_fail_step 'naming the box sweeps it' "'$b' was removed: idle for 1m" otter_cmd inspect "$b"
run_step 'the idle box went' 'gone' gone "$b"

# --- modify -------------------------------------------------------------------
b="$(box mod)"
own="$work/boxes/own"
mkdir -p "$own"
run_step 'create a normal box with a home of its own' '' otter_cmd create --image "$image" --no-entry \
    "${box_flags[@]}" --home "$own" "$b"
run_step 'make it ephemeral' 'ephemeral: none → idle:2d (now)' otter_cmd modify --ephemeral idle:2d "$b"
run_step 'inspect shows its policy' 'idle:2d' inspect_field "$b" 'j["ephemeral"]["policy"]'
run_step 'change its policy' 'ephemeral: idle:2d → exit (now)' otter_cmd modify --ephemeral exit "$b"
run_step 'make it normal again' 'ephemeral: exit → none (now)' otter_cmd modify --no-ephemeral "$b"
run_step 'inspect shows a normal box' 'None' inspect_field "$b" 'j["ephemeral"]'
run_step 'a session in a normal box' '' otter_cmd enter "$b" -- true
run_step 'its user can write the box receipt folder' 'written' otter_cmd enter "$b" -- \
    sh -c 'f=/usr/lib/otter/receipts/.e2e-probe && echo x >"$f" && rm "$f" && echo written'
run_step 'a normal box is kept' 'present' present "$b"
run_step 'make it ephemeral with exit' 'ephemeral: none → exit (now)' otter_cmd modify --ephemeral exit "$b"
run_step 'its next session ends it, keeping your home' 'is not an ephemeral home' otter_cmd enter "$b" -- true
run_step 'the box went' 'gone' gone "$b"
run_step 'a home of your own is kept' 'exists' existing_path "$own"

# --- clone --------------------------------------------------------------------
src="$(box src)"
b="$(box copy)"
run_step 'create a normal box to copy' '' otter_cmd create --image "$image" --no-entry "${box_flags[@]}" "$src"
run_step 'dip --clone runs a command in a copy' '' dip --clone "$src" --name "$b" -- true
run_step 'the copy went' 'gone' gone "$b"
run_step "and the copy's home" 'missing' missing_path "$(eph_home "$b")"
run_step 'the box it copied is kept' 'present' present "$src"
run_step 'remove the copied box' '' otter_cmd remove --force "$src"

# --- locked -------------------------------------------------------------------
b="$(box locked)"
run_step 'dip with boot, to lock' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy boot -- true
# Locked first: a command that names a due box removes it.
run_step 'lock it' '' otter_cmd lock "$b"
run_step 'make its record an earlier boot' 'boot_id=an-earlier-boot' set_state "$b" boot_id an-earlier-boot
run_step 'a locked box is kept' 'paused: locked' otter_cmd dip sweep
run_step 'the locked box is there' 'present' present "$b"
run_step 'unlock it' '' otter_cmd unlock "$b"
run_step 'the next sweep removes the unlocked box' 'the host rebooted' otter_cmd dip sweep
run_step 'the unlocked box went' 'gone' gone "$b"

# --- orphaned home ------------------------------------------------------------
orphan="$(eph_home "otter-eph-orphan-$suffix")"
mkdir -p "$orphan/work"
printf 'otter-eph-orphan-%s\n' "$suffix" > "$orphan/.otter-custom-home"
touch -d '1 hour ago' "$orphan/.otter-custom-home"
run_step 'cleanup --no-apply plans the orphaned home' 'ephemeral-home' otter_cmd cleanup --no-apply --json
run_step 'cleanup --no-apply kept it' 'exists' existing_path "$orphan"
if is_truthy "${CI:-}" || is_truthy "${OTTER_E2E_CLEANUP_APPLY:-}"; then
    run_step 'cleanup removes the orphaned home' 'ephemeral-home' otter_cmd cleanup --json
    run_step 'the orphaned home went' 'missing' missing_path "$orphan"
else
    skip 'cleanup apply: set OTTER_E2E_CLEANUP_APPLY=1 (CI runs it)'
fi

if (( ${#E2E_FAILURES[@]} > 0 )); then
    fail "failed steps: ${E2E_FAILURES[*]}"
    exit 1
fi
printf 'all ephemeral steps passed\n'
