#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# Real-engine checks for ephemeral boxes, one engine and mode per run, with
# a scratch user daemon removing them:
#   - the daemon starts once, reports its scope ready, streams the boxes,
#     stops on SIGTERM and serves a home too long for a socket path;
#   - otter dip -- true removes the box and its home, and passes the
#     session's exit code through;
#   - closing the terminal under a dip's shell ends the session, and the
#     box goes;
#   - an exit box with a second session open is kept until that ends too;
#   - runs:2 goes after its second session, a detached one counted within
#     a minute; stop when the box stops; boot when the daemon starts after
#     the record's boot ID became another boot's; idle on its deadline;
#   - modify --ephemeral / --no-ephemeral, and a --home of your own kept;
#   - dip --clone copies a normal box, and only the copy goes;
#   - a locked box is kept until it is unlocked;
#   - cleanup plans an orphaned ephemeral home, and removes it in CI.
#
# otter runs with a scratch HOME, so every home is a scratch folder, never
# your real home. Every box is named otter-eph-*, and removed on exit. The
# daemon also reads your own boxes, but only those with a host record in
# the scratch HOME are ephemeral to it.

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
E2E_ENV=(env HOME="$work" XDG_DATA_HOME="$data_home")
E2E_OTTER=("${E2E_ENV[@]}" otter --container-manager="$runtime")
E2E_ENGINE=("$runtime")
E2E_ROOT_FLAGS=()
E2E_FAILURES=()
system_dir=/run/otter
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
    # The machine has one system daemon; one already running may be
    # another build, and is not this suite's to stop.
    if [[ -e "$system_dir/daemon.json" ]]; then
        die "a system daemon already runs ($system_dir); stop it to run the rootful checks"
    fi
else
    rootless_engine_ready "$runtime" || exit 0
fi
# nerdctl on hosts without the CNI bridge plugin needs the host network.
box_flags=()
if [[ "$runtime" == nerdctl ]]; then
    box_flags+=(--additional-flags "--net=host")
fi

names=(exit code hup term two lost detached runs stop boot idle mod src copy locked down)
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

# The daemons run outside this shell's jobs, so a wait for a dip never
# waits for them; each pid is in its log folder.
long_home="$work/$(printf 'a-home-folder-deep-enough-for-a-long-socket-path/%.0s' 1 2 3)"
daemon_pid() { cat "$1/daemon.pid" 2>/dev/null; }
# start_daemon [home] runs a user daemon for the home, $work by default,
# and waits until its scope for this runtime is ready.
start_daemon() {
    local home="${1:-$work}"
    mkdir -p "$home"
    (env HOME="$home" XDG_DATA_HOME="$data_home" setsid otter daemon run >>"$home/daemon.log" 2>&1 &
        echo $! >"$home/daemon.pid")
    if ! wait_for 90 daemon_ready "$home"; then
        cat "$home/daemon.log"
        return 1
    fi
    echo started
}
# scope_state [home] prints the state of the daemon's scope for this
# runtime.
scope_state() {
    env HOME="${1:-$work}" XDG_DATA_HOME="$data_home" otter daemon status --json |
        python3 -c 'import json, sys
status = json.load(sys.stdin)
print(next((s["state"] for s in status["scopes"]
            if s["manager"] == sys.argv[1] and s["rootful"] == (sys.argv[2] == "rootful")), status["state"]))' \
            "$runtime" "$mode"
}
daemon_ready() { [[ "$(scope_state "${1:-$work}")" == ready ]]; }
# stop_daemon [home] stops the home's daemon with SIGTERM and waits for it.
stop_daemon() {
    local home="${1:-$work}" pid
    pid="$(daemon_pid "$home")" || return 0
    kill -TERM "$pid" 2>/dev/null || return 0
    wait_for 20 not_running "$pid" || return 1
    rm -f "$home/daemon.pid"
    env HOME="$home" XDG_DATA_HOME="$data_home" otter daemon status
}
not_running() { ! kill -0 "$1" 2>/dev/null; }
# start_system_daemon runs the system daemon as root and waits until a
# client finds it ready.
start_system_daemon() {
    (setsid "$escalator" "$(command -v otter)" daemon run --system >>"$work/system.log" 2>&1 &)
    if ! wait_for 60 system_ready; then
        cat "$work/system.log"
        return 1
    fi
    echo started
}
scope_failed() { [[ "$(scope_state)" == failed ]]; }
system_ready() { "${E2E_ENV[@]}" otter daemon status | grep -q '^system daemon: ready'; }
system_stopped() { [[ ! -e "$system_dir/daemon.json" ]]; }
# stop_system_daemon stops the system daemon with SIGTERM and waits for it
# to give up its folder.
stop_system_daemon() {
    local pid
    pid="$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["pid"])' "$system_dir/daemon.json" \
        2>/dev/null)" || return 0
    "$escalator" kill -TERM "$pid" || return 1
    wait_for 20 system_stopped || return 1
    echo stopped
}
# as_other <request> sends the system daemon a request as the account
# nobody and prints its reply.
as_other() {
    local build
    build="$(sha256sum "$(command -v otter)")" || return 1
    "$escalator" python3 - "${build%% *}" "$1" "$system_dir/daemon.sock" <<'PY'
import json
import os
import socket
import sys

os.setgroups([])
os.setgid(65534)
os.setuid(65534)
conn = socket.socket(socket.AF_UNIX)
conn.connect(sys.argv[3])
stream = conn.makefile("rwb")
reply = ""
for message in ({"type": "hello", "build_id": sys.argv[1]}, json.loads(sys.argv[2])):
    stream.write((json.dumps(message) + "\n").encode())
    stream.flush()
    reply = stream.readline().decode().strip()
print(reply)
PY
}
# box_request <type> <box> prints a request naming the box by its full ID
# and creation token.
box_request() {
    local id record token
    id="$("${E2E_ENGINE[@]}" inspect --format '{{.Id}}' "$2")" || return 1
    record="$(box_record "$2")" || return 1
    token="$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["creation_token"])' "$record")" ||
        return 1
    printf '{"type":"%s","manager":"%s","id":"%s","creation_token":"%s"}\n' "$1" "$runtime" "$id" "$token"
}
# other_sees <box> fails when another account's subscription names the box.
other_sees() {
    if grep -Fq -- "\"name\":\"$1\"" <<< "$(as_other '{"type":"subscribe"}')"; then
        echo "another account sees $1"
        return 1
    fi
    echo hidden
}
# watch_has <box> succeeds when the daemon's stream names the box.
watch_has() {
    local out
    out="$(timeout 5 "${E2E_ENV[@]}" otter daemon watch --json || true)"
    if grep -Fq -- "\"name\":\"$1\"" <<< "$out"; then
        echo streamed
        return 0
    fi
    printf 'not in the stream: %s\n%s\n' "$1" "$out"
    return 1
}

cleanup() {
    if [[ "$mode" == rootful ]]; then
        stop_system_daemon >/dev/null || true
    fi
    for home in "$work" "$long_home"; do
        if pid="$(daemon_pid "$home")"; then
            kill -TERM "$pid" 2>/dev/null || true
            wait_for 20 not_running "$pid" || kill -KILL "$pid" 2>/dev/null || true
        fi
    done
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
    local job
    dip --image "$image" "${box_flags[@]}" --name "$1" -- sleep 20 >/dev/null 2>&1 &
    job=$!
    wait_for 180 session_started "$1"
    if ! otter_cmd enter "$1" -- true >/dev/null 2>&1; then
        echo 'the second session failed'
        wait "$job"
        return 1
    fi
    printf 'after the second session: '
    present "$1" || { wait "$job"; return 1; }
    wait "$job"
    printf 'after the first: '
    gone "$1"
}
# lost_client <box> kills the otter running a dip's session: the session
# runs on and keeps the box. Its helper is then killed without writing an
# end receipt, and the daemon's pass sees the session gone.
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

# --- the daemons --------------------------------------------------------------
expect_fail_step 'dip refuses to run without the user daemon' "otter daemon run" \
    dip --image "$image" "${box_flags[@]}" --name "$(box exit)" -- true
if [[ "$mode" == rootful ]]; then
    run_step 'the system daemon starts' 'started' start_system_daemon
    expect_fail_step 'a second system daemon refuses to start' 'is already running (PID' \
        "$escalator" "$(command -v otter)" daemon run --system
fi
run_step 'the user daemon starts' 'started' start_daemon
expect_fail_step 'a second user daemon refuses to start' 'is already running (PID' \
    "${E2E_ENV[@]}" otter daemon run
run_step 'status shows the scope ready' "$runtime" "${E2E_ENV[@]}" otter daemon status
run_step "the first daemon still serves" 'ready' scope_state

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
run_step 'the daemon counts it within a minute' 'gone' wait_for 75 gone "$b"

# --- runs:2 -------------------------------------------------------------------
b="$(box runs)"
run_step 'dip with runs:2' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy runs:2 -- true
run_step 'the box is kept after one run' 'present' present "$b"
run_step 'its own home is under ephemeral/' 'exists' existing_path "$(eph_home "$b")/.otter-custom-home"
run_step 'list marks it' "$b ⧗ runs:2" otter_cmd list
run_step 'list --json carries its marker' '"runs": 1' otter_cmd list --json
run_step 'dip list shows its progress' "['1/2 runs']" dip_field "$b" progress
run_step 'inspect shows when it goes' 'when its 2nd session ends' otter_cmd inspect "$b"
run_step 'watch streams the box' 'streamed' watch_has "$b"
if [[ "$mode" == rootful ]]; then
    run_step "another account's subscription leaves it out" 'hidden' other_sees "$b"
    run_step 'another account may not stop it' '"request_refused"' as_other "$(box_request stop "$b")"
    run_step 'nor remove it' '"request_refused"' as_other "$(box_request remove "$b")"
    run_step 'the box is still there' 'present' present "$b"
fi
run_step 'a second session' '' otter_cmd enter "$b" -- true
run_step 'the box went after its second run' 'gone' gone "$b"
run_step 'its home went with it' 'missing' missing_path "$(eph_home "$b")"

# --- stop ---------------------------------------------------------------------
b="$(box stop)"
run_step 'dip with stop' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy stop -- true
run_step 'a running box is kept' 'present' present "$b"
run_step 'otter stop stops it' 'stopped' otter_cmd stop "$b"
run_step 'the daemon removes the stopped box' 'gone' wait_for 60 gone "$b"
run_step 'and its home' 'missing' missing_path "$(eph_home "$b")"

# --- boot ---------------------------------------------------------------------
b="$(box boot)"
run_step 'dip with boot' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy boot -- true
run_step 'a sweep keeps it this boot' 'kept' otter_cmd dip sweep --json
run_step 'SIGTERM stops the user daemon' 'user daemon: stopped' stop_daemon
run_step 'make its record an earlier boot' 'boot_id=an-earlier-boot' set_state "$b" boot_id an-earlier-boot
expect_fail_step 'invalid modify options are rejected' 'invalid --memory' \
    otter_cmd modify --memory invalid "$b"
run_step 'sweep --no-apply shows it would go' 'would remove' otter_cmd dip sweep --no-apply
expect_fail_step 'sweep needs the user daemon' 'otter daemon run' otter_cmd dip sweep
run_step 'with no daemon the box waits' 'present' present "$b"
run_step 'the user daemon starts again' 'started' start_daemon
run_step 'its first pass removes the box from an earlier boot' 'gone' wait_for 60 gone "$b"

# --- idle ---------------------------------------------------------------------
b="$(box idle)"
run_step 'dip with idle:1m' '' dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy idle:1m -- true
run_step 'a box used just now is kept' 'present' present "$b"
run_step 'inspect shows it idle' 'of 1m' otter_cmd inspect "$b"
run_step 'the daemon removes it on its deadline' 'gone' wait_for 90 gone "$b"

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
run_step 'its next session ends it' "$b removed: its last session ended" otter_cmd enter "$b" -- true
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
# Locked first: the daemon removes a due box.
run_step 'lock it' '' otter_cmd lock "$b"
run_step 'make its record an earlier boot' 'boot_id=an-earlier-boot' set_state "$b" boot_id an-earlier-boot
run_step 'a locked box is kept' 'paused: locked' otter_cmd dip sweep
run_step 'the locked box is there' 'present' present "$b"
run_step 'unlock it' '' otter_cmd unlock "$b"
run_step 'a sweep after unlocking' '' otter_cmd dip sweep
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

# --- losing the system daemon -------------------------------------------------
if [[ "$mode" == rootful ]]; then
    b="$(box down)"
    run_step 'dip with stop, to stop while the system daemon is away' '' \
        dip --image "$image" "${box_flags[@]}" --name "$b" --rm-policy stop -- true
    run_step 'SIGTERM stops the system daemon' 'stopped' stop_system_daemon
    run_step 'the rootful scope fails without it' '' wait_for 30 scope_failed
    run_step 'status says why' 'system_daemon_unavailable' "${E2E_ENV[@]}" otter daemon status --json
    expect_fail_step 'a rootful dip refuses without the system daemon' 'otter daemon run --system' \
        dip --image "$image" "${box_flags[@]}" --name "$(box exit)" -- true
    run_step 'otter stop stops the box meanwhile' 'stopped' otter_cmd stop "$b"
    run_step 'with no system daemon the box waits' 'present' present "$b"
    run_step 'the system daemon starts again' 'started' start_system_daemon
    run_step 'the user daemon follows it again' '' wait_for 90 daemon_ready
    run_step 'the box that stopped meanwhile goes' 'gone' wait_for 60 gone "$b"
fi

# --- a long home ---------------------------------------------------------------
run_step 'a daemon serves a home too long for a socket path' 'started' start_daemon "$long_home"
run_step 'and stops' 'user daemon: stopped' stop_daemon "$long_home"

if (( ${#E2E_FAILURES[@]} > 0 )); then
    printf "the user daemon's log:\n"
    cat "$work/daemon.log" 2>/dev/null || true
    if [[ "$mode" == rootful ]]; then
        printf "the system daemon's log:\n"
        cat "$work/system.log" 2>/dev/null || true
    fi
    fail "failed steps: ${E2E_FAILURES[*]}"
    exit 1
fi
printf 'all ephemeral steps passed\n'
