#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# Real-init checks for otter daemon install and uninstall, one init per
# run, in a privileged rootful podman box booted with that init as PID 1:
#   - a plan writes nothing;
#   - install --enable-now starts both daemons, which report ready and log
#     where the init keeps logs, and an install again changes nothing;
#   - the init restarts a daemon that is killed or exits;
#   - a second account shares the system daemon;
#   - a changed executable, in a folder whose name needs quoting, needs
#     --replace, which restarts the services on it;
#   - a daemon started by hand is named instead of starting beside it;
#   - uninstall of one account keeps the other's, and the last takes the
#     system daemon's too.
#
# Nothing is installed on this machine: every service lives in the box,
# named otter-test-svc-*, which is removed on exit. The box's engine is a
# stand-in that lists no boxes, so the daemons start healthy.
#
# Usage: services.sh <systemd|openrc|runit|dinit>

set -euo pipefail

# shellcheck source=tests/e2e/ci/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

init="${1:-systemd}"
case "$init" in
    systemd)
        image=ghcr.io/reynard-linux/arch-otr:latest
        boot_flags=(--systemd=always)
        ready='systemctl is-system-running --wait >/dev/null 2>&1; systemctl list-units >/dev/null'
        service() { printf 'otter-daemon@%s' "$1"; }
        stop_service() { in_box "systemctl stop $(service "$1")"; }
        dev_log='journalctl -u otter-daemon@dev --no-pager'
        ;;
    openrc)
        image=ghcr.io/reynard-linux/artix-otr:openrc
        boot_flags=()
        ready='test -e /run/openrc/softlevel'
        service() { printf 'otter-daemon.%s' "$1"; }
        stop_service() { in_box "rc-service $(service "$1") stop"; }
        dev_log='' # logger, read by whichever syslog the host runs
        ;;
    runit)
        image=ghcr.io/reynard-linux/void-otr:glibc
        boot_flags=()
        ready='pgrep -x runsvdir >/dev/null'
        service() { printf 'otter-daemon.%s' "$1"; }
        stop_service() { in_box "sv down /etc/runit/runsvdir/default/$(service "$1")"; }
        dev_log='cat /var/log/otter-daemon.dev/current'
        ;;
    dinit)
        image=ghcr.io/reynard-linux/chimera-otr:latest
        boot_flags=()
        ready='dinitctl list >/dev/null'
        service() { printf 'otter-daemon.%s' "$1"; }
        stop_service() { in_box "dinitctl stop $(service "$1")"; }
        dev_log='cat /var/log/otter-daemon.dev.log'
        ;;
    *) die "invalid init '$init' (expected systemd, openrc, runit or dinit)" ;;
esac
image="${OTTER_E2E_SERVICES_IMAGE:-$image}"
if ! is_truthy "${OTTER_E2E_MUTATE:-}" && ! is_truthy "${CI:-}"; then
    skip 'set OTTER_E2E_MUTATE=1 to run the service checks (CI enables them)'
    exit 0
fi
escalator=''
for candidate in sudo sudo-rs doas run0 pkexec; do
    if escalator="$(command -v "$candidate" 2>/dev/null)" && [[ -n "$escalator" ]]; then
        break
    fi
done
otter_bin="$(command -v otter || true)"
if [[ -z "$escalator" || -z "$otter_bin" ]] || ! command -v podman >/dev/null 2>&1; then
    unavailable 'service checks need podman, otter and a privilege escalation program'
    exit 0
fi

suffix="${OTTER_E2E_ID:-$$}"
[[ "$suffix" =~ ^[A-Za-z0-9][A-Za-z0-9_-]{0,23}$ ]] || die "invalid OTTER_E2E_ID '$suffix'"
box="otter-test-svc-$init-$suffix"
E2E_FAILURES=()
work="$(mktemp -d "${TMPDIR:-/tmp}/otter-svc.XXXXXX")"
cleanup() {
    "$escalator" podman rm -f -t 0 "$box" >/dev/null 2>&1 || true
    rm -rf "$work"
}
trap cleanup EXIT

# The stand-in engine: no boxes, and events that never come.
cat >"$work/podman" <<'STUB'
#!/bin/sh
case "$1" in
    ps) echo '[]' ;;
    events) exec sleep 1000000 ;;
    *) echo '{}' ;;
esac
STUB
chmod 0755 "$work/podman"
cp "$otter_bin" "$work/otter"

# in_box <script> runs a shell script in the box as root.
in_box() { "$escalator" podman exec "$box" sh -c "$1"; }
# as_dev <script> runs it as the account dev.
as_dev() { in_box "su dev -c '$1'"; }


wait_for() {
    local tries="$1" _
    shift
    for _ in $(seq 1 "$tries"); do
        "$@" >/dev/null 2>&1 && return 0
        sleep 1
    done
    return 1
}
booted() { in_box "$ready"; }
# daemon_pid <account> prints the PID of the account's daemon, root's being
# the system daemon.
daemon_pid() { in_box "pgrep -x -u $1 otter"; }
running() { daemon_pid "$1" >/dev/null; }
stopped() { ! daemon_pid "$1" >/dev/null; }
daemons_ready() {
    local status
    status="$(as_dev 'otter daemon status')" || return 1
    grep -q '^user daemon: ready' <<<"$status" && grep -q '^system daemon: ready' <<<"$status"
}
# restarted <account> <signal> stops the account's daemon with the signal
# and waits for the init to run a new one.
restarted() {
    local old new
    old="$(daemon_pid "$1")" || return 1
    in_box "kill -$2 $old"
    for _ in $(seq 1 30); do
        new="$(daemon_pid "$1" 2>/dev/null || true)"
        if [[ -n "$new" && "$new" != "$old" ]]; then
            echo restarted
            return 0
        fi
        sleep 1
    done
    echo "no new daemon after PID $old"
    return 1
}
# no_changes <install args...> installs again and fails on any change.
no_changes() {
    local out
    out="$(in_box "otter daemon install $*")" || { printf '%s\n' "$out"; return 1; }
    if grep -q ': changed' <<<"$out"; then
        printf '%s\n' "$out"
        return 1
    fi
    echo 'nothing changed'
}
# nothing_installed lists what otter left of its services, failing if any.
nothing_installed() {
    local left
    left="$(in_box 'find /var/lib/otter/services -mindepth 1 2>/dev/null; find /etc/systemd/system \
        /etc/init.d /etc/runlevels /etc/sv /etc/runit/runsvdir /etc/dinit.d -name "otter-daemon*" 2>/dev/null')" || true
    if [[ -n "$left" ]]; then
        printf 'left: %s\n' "$left"
        return 1
    fi
    echo 'nothing installed'
}
# runs_exe <account> <path> succeeds when the account's daemon runs the
# executable at path.
runs_exe() { [[ "$(in_box "readlink /proc/\$(pgrep -x -u $1 otter)/exe")" == "$2" ]]; }

printf '==> services | init=%s | image=%s\n' "$init" "$image"

run_step 'boot the box' '' "$escalator" podman run -d -q --name "$box" --privileged --net none "${boot_flags[@]}" \
    -v "$work/otter:/usr/local/bin/otter:ro" -v "$work/podman:/usr/local/bin/podman:ro" "$image" /sbin/init
run_step "the box's init is up" '' wait_for 90 booted
run_step 'make the accounts' '' in_box 'useradd -m dev && useradd -m ann &&
    { test -s /etc/machine-id || tr -d - </proc/sys/kernel/random/uuid >/etc/machine-id; }'

# --- install ------------------------------------------------------------------
run_step 'a plan shows what install would do' "start $(service dev): would change" \
    in_box 'otter daemon install --account dev --enable-now --no-apply'
run_step 'and writes nothing' 'nothing installed' nothing_installed
run_step 'install --enable-now' "start $(service dev): changed" in_box 'otter daemon install --account dev --enable-now'
run_step 'the system daemon runs' '' wait_for 30 running root
run_step "dev's user daemon runs" '' wait_for 30 running dev
run_step 'both report ready' '' wait_for 30 daemons_ready
if [[ -n "$dev_log" ]]; then
    run_step "dev's daemon log is kept" 'otter user daemon serving' in_box "$dev_log"
fi
run_step 'installing again changes nothing' 'nothing changed' no_changes --account dev --enable-now

# --- restart ------------------------------------------------------------------
run_step 'a killed user daemon is restarted' 'restarted' restarted dev KILL
run_step 'a system daemon that exits is restarted' 'restarted' restarted root TERM
run_step 'both report ready again' '' wait_for 30 daemons_ready

# --- a second account ----------------------------------------------------------
run_step "a second account's install" "start $(service ann): changed" \
    in_box 'otter daemon install --account ann --enable-now'
run_step 'it shares the system daemon' 'nothing changed' no_changes --account ann --enable-now
run_step "ann's user daemon runs" '' wait_for 30 running ann

# --- replace ------------------------------------------------------------------
# The new folder's space and quote take each init's quoting.
moved="/usr/local/lib/otter's new"
in_box "mkdir -p \"$moved\" && cp /usr/local/bin/otter \"$moved/otter\""
otter_moved="\"$moved/otter\" daemon install --account dev"
expect_fail_step 'a moved executable needs --replace' '--replace updates it' \
    in_box "$otter_moved --enable-now"
run_step '--replace --enable-now restarts the running services' "restart $(service dev): changed" \
    in_box "$otter_moved --replace --enable-now"
run_step "dev's daemon runs the new executable" '' wait_for 30 runs_exe dev "$moved/otter"

# --- a daemon started by hand --------------------------------------------------
run_step "stop dev's service" '' stop_service dev
run_step "dev's daemon stopped" '' wait_for 20 stopped dev
in_box "su dev -c 'setsid otter daemon run >/dev/null 2>&1 &'"
run_step 'a daemon started by hand' '' wait_for 20 running dev
expect_fail_step 'install names it instead of starting beside it' 'started by hand' \
    in_box "$otter_moved --enable-now"
in_box 'pkill -x -u dev otter' || true
run_step 'without it, install starts the service again' "start $(service dev): changed" \
    in_box "$otter_moved --enable-now"
run_step "dev's user daemon runs again" '' wait_for 30 running dev

# --- uninstall ------------------------------------------------------------------
run_step "uninstall dev's service" "record /var/lib/otter/services/user-dev.json: changed" \
    in_box 'otter daemon uninstall --account dev'
run_step "dev's daemon is gone" '' wait_for 20 stopped dev
run_step "ann's daemon still runs" '' running ann
run_step 'so does the system daemon' '' running root
run_step 'uninstall the last account' "record /var/lib/otter/services/system.json: changed" \
    in_box 'otter daemon uninstall --account ann'
run_step "ann's daemon is gone" '' wait_for 20 stopped ann
run_step 'and the system daemon' '' wait_for 20 stopped root
run_step 'nothing is left installed' 'nothing installed' nothing_installed

if (( ${#E2E_FAILURES[@]} > 0 )); then
    fail "failed steps: ${E2E_FAILURES[*]}"
    exit 1
fi
printf 'all service steps passed\n'
