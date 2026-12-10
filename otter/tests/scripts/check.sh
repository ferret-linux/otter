#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250,SC2292 # matches the repository's shell style
# SPDX-License-Identifier: GPL-3.0-only
#
# Regression checks for release-version validation and pipefail-sensitive code
# in otter-init and the setup scripts. No root, network or container manager is
# needed.
#
# Usage: bash tests/scripts/check.sh

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

pass() { printf 'ok   %s\n' "$1"; }
fail() { printf 'FAIL %s\n' "$1" >&2; exit 1; }

printf '==> release version and init fallback checks\n'

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# The version target rewrites files in place, so exercise it in a throwaway
# copy with a single asset rather than mutating the working tree.
mkdir -p "$tmp/repo/internal/insidecontainer/assets"
cp Makefile "$tmp/repo/Makefile"
cp internal/insidecontainer/assets/otter-init "$tmp/repo/internal/insidecontainer/assets/otter-init"

for version in 1.2.3 1.2.3-rc.1 1.2.3+meta 1.2.3-rc.1+meta; do
    if ! make -C "$tmp/repo" version VERSION="$version" >/dev/null 2>&1; then
        fail "version rejects valid SemVer $version"
    fi
done
pass 'version accepts SemVer with prerelease and build metadata'

if make -C "$tmp/repo" version VERSION='1.2.3;touch pwned' >/dev/null 2>&1; then
    fail 'version accepts shell metacharacters'
fi
pass 'version rejects shell metacharacters'

if make -C "$tmp/repo" version VERSION=$'1.2.3\n"; echo INJECTED; : "' >/dev/null 2>&1; then
    fail 'version accepts multiline shell input'
fi
pass 'version rejects multiline shell input'

init="$ROOT_DIR/internal/insidecontainer/assets/otter-init"

# Run the real locale block in its own process, under strict mode, against
# a host root holding one locale file: errexit is suppressed inside a
# subshell that is the left operand of `||`, which would make a strict-mode
# regression look like a passing test.
host_locale_expr="$(sed -n '/^# Get host \$LANG/,/^esac$/p' "$init")"
[ -n "$host_locale_expr" ] || fail 'missing host locale fragment'
host_locale_expr="${host_locale_expr//\/run\/host/$tmp/localeroot}"
probe="$tmp/locale-probe.sh"
{
    printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail' 'no_host_fs=0'
    printf '%s\n' "$host_locale_expr"
    printf '%s\n' 'printf "%s|%s|%s\n" "$HOST_LOCALE" "$HOST_LOCALE_LANG" "$HOST_LOCALE_ENCODING"'
} > "$probe"
for case in \
    'etc/locale.conf|LC_ALL=C|en_US.UTF-8|en_US|UTF-8' \
    'etc/default/locale|LC_ALL=C|en_US.UTF-8|en_US|UTF-8' \
    'etc/locale.conf|LANG="de_DE.UTF-8"|de_DE.UTF-8|de_DE|UTF-8' \
    "etc/default/locale|LANG='fr_FR.UTF-8@euro'|fr_FR.UTF-8@euro|fr_FR|UTF-8@euro" \
    'etc/default/locale|LANG=C|C||' \
    'etc/locale.conf|LANG=xx_XX.UTF-8\nLANG=pt_BR.ISO-8859-1|pt_BR.ISO-8859-1|pt_BR|ISO-8859-1'; do
    IFS='|' read -r file content want_locale want_lang want_encoding <<<"$case"
    rm -rf "$tmp/localeroot"
    mkdir -p "$tmp/localeroot/etc/default"
    printf '%b\n' "$content" >"$tmp/localeroot/$file"
    got="$(bash "$probe")" || fail "the host locale block aborts under strict mode ($file: $content)"
    [ "$got" = "$want_locale|$want_lang|$want_encoding" ] ||
        fail "host locale from $file ($content): got $got"
done
pass 'the host locale is read unquoted from either file, with its language and encoding'

docker_expr="$(awk '
    /id="\$\(curl -s --unix-socket/ { capture=1 }
    capture { print }
    capture && /\)"$/ { exit }
' "$init")"
[ -n "$docker_expr" ] || fail 'missing guarded docker container ID lookup'

probe="$tmp/docker-probe.sh"
{
    printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
    printf '%s\n' 'curl() { return 7; }' 'CONTAINER_ID=abc'
    printf '%s\n' "$docker_expr"
    printf '%s\n' "[ -z \"\$id\" ]"
} > "$probe"
if ! bash "$probe" >/dev/null 2>&1; then
    fail 'docker container ID fallback aborts under pipefail'
fi
pass 'docker container ID fallback survives pipefail'

# setup_zypper.sh must not use grep -q against a live gpg process: grep exits
# on the first fingerprint and gpg can then die of SIGPIPE under pipefail.
bin="$tmp/bin"
mkdir -p "$bin"
cat > "$bin/curl" <<'STUB'
#!/usr/bin/env bash
exit 0
STUB
cat > "$bin/gpg" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' 'fpr:::::::::BC8D780DE3308581B2E0708533DE8FB7C8DA93D2:'
for i in $(seq 1 50000); do printf 'extra:%s\n' "$i"; done
STUB
cat > "$bin/rpm" <<'STUB'
#!/usr/bin/env bash
exit 0
STUB
chmod 0755 "$bin/curl" "$bin/gpg" "$bin/rpm"

videolan_expr="$(awk '
    /videolan_key="\$\(mktemp\)"/ { capture=1 }
    capture { print }
    capture && /zypper -n ar -f -c -p 95/ { exit }
' "$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/setup_zypper.sh" | sed '$d')"
[ -n "$videolan_expr" ] || fail 'missing VideoLAN key verification fragment'

probe="$tmp/videolan-probe.sh"
{
    printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
    printf '%s\n' 'videolan_url=https://example.invalid' 'verify_videolan_key() {'
    printf '%s\n' "$videolan_expr"
    printf '%s\n' '}' 'verify_videolan_key' 'echo VERIFIED'
} > "$probe"
output="$(TMPDIR="$tmp" PATH="$bin:$PATH" bash "$probe" 2>&1 || :)"
case "$output" in
    *VERIFIED*) pass 'VideoLAN key check survives pipefail' ;;
    *) fail "VideoLAN key check regressed under pipefail: $output" ;;
esac

# The locale presence checks must consume locale -a before grepping it. With
# grep -q on a live producer, a matching early line closes the pipe and the
# producer gets SIGPIPE, which pipefail turns into a false "missing locale".
for script in setup_apt.sh setup_dnf.sh setup_emerge.sh setup_pacman.sh setup_slackpkg.sh setup_xbps.sh setup_zypper.sh; do
    conds="$(awk '
        /! printf .*available_locales/ || /! locale -a \| grep/ {
            sub(/; then$/, "")
            if (n == 0) { sub(/^[[:space:]]*if[[:space:]]+/, ""); print }
            else print $0 ";"
            n++
        }
        n == 2 { exit }
    ' "$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/$script")"
    [ -n "$conds" ] || fail "missing locale presence check in $script"

    probe="$tmp/locale-probe.sh"
    {
        printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail' 'HOST_LOCALE=en_US.UTF-8'
        printf '%s\n' 'locale() { printf "%s\n" C C.utf8 POSIX en_US.utf8; for i in $(seq 1 50000); do printf "loc%s\n" "$i"; done; }'
        printf '%s\n' 'available_locales="$(locale -a 2>/dev/null || :)"'
        printf '%s\n' 'if {'
        printf '%s\n' "$conds"
        printf '%s\n' '}; then echo WOULD_INSTALL; else echo OK; fi'
    } > "$probe"
    output="$(bash "$probe" 2>&1 || :)"
    case "$output" in
        *OK*) ;;
        *) fail "locale presence check regressed under pipefail ($script): $output" ;;
    esac
done
pass 'locale presence checks survive pipefail'

printf '==> image pipeline properties-writer checks\n'

# Both properties writers share one concurrency group. GitHub's default queue
# keeps only one pending job, so later successful image builds replace earlier
# pending timestamp updates and leave images-properties.json stale.
for workflow in ../.github/workflows/.ib-update-props.yml ../.github/workflows/.ib-regenerate-props.yml; do
    if ! grep -Fq 'group: otter-props-write-${{ github.ref }}' "$workflow"; then
        fail "properties writer does not join the shared group ($workflow)"
    fi
    if ! awk '
        /^[[:space:]]*concurrency:/ { block = 1; next }
        block && /^[[:space:]]*cancel-in-progress: false/ { cancel = 1 }
        block && /^[[:space:]]*queue: max/ { queue = 1 }
        END { exit !(cancel && queue) }
    ' "$workflow"; then
        fail "properties writer does not queue pending jobs ($workflow)"
    fi
done
pass 'properties writers queue every pending job'

enabled="$(jq '[.[] | select(.enabled == true)] | length' ../images/images.json)"
if [ "$enabled" -gt 100 ]; then
    fail "props-write queue cannot hold all $enabled enabled images"
fi
pass 'enabled image count fits the props-write queue'

printf '==> base image architecture preflight checks\n'

bin="$tmp/preflight-bin"
mkdir -p "$bin"
cat > "$bin/skopeo" <<'STUB'
#!/usr/bin/env bash
case "$1 $2" in
    'inspect --raw') printf '%s\n' "$RAW_MANIFEST" ;;
    'inspect --config') printf '%s\n' "$CONFIG_JSON" ;;
    *) printf 'unexpected skopeo call: %s\n' "$*" >&2; exit 64 ;;
esac
STUB
chmod 0755 "$bin/skopeo"

# Each preflight fragment is executed verbatim from the reusable workflow,
# with skopeo stubbed so both single-architecture schema2 manifests and
# multi-architecture indexes are covered without registry access.
for arch in amd64 arm64; do
    workflow="../.github/workflows/.ib-image-$arch.yml"
    command="$(awk '
        /name: Preflight base image architecture/ { capture = 1; next }
        capture && /command: \|/ { block = 1; next }
        block && /^      - name:/ { exit }
        block { sub(/^            /, ""); print }
    ' "$workflow")"
    [ -n "$command" ] || fail "missing preflight fragment in $workflow"

    if [ "$arch" = amd64 ]; then other=arm64; else other=amd64; fi
    single='{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json"}'

    for scenario in single-match single-mismatch index-match index-mismatch; do
        case "$scenario" in
            single-match)
                raw="$single"
                config="{\"architecture\":\"$arch\",\"os\":\"linux\"}"
                expected=ok ;;
            single-mismatch)
                raw="$single"
                config="{\"architecture\":\"$other\",\"os\":\"linux\"}"
                expected=fail ;;
            index-match)
                raw="{\"manifests\":[{\"platform\":{\"architecture\":\"$arch\",\"os\":\"linux\"}}]}"
                config="{\"architecture\":\"$other\",\"os\":\"linux\"}"
                expected=ok ;;
            index-mismatch)
                raw="{\"manifests\":[{\"platform\":{\"architecture\":\"$other\",\"os\":\"linux\"}}]}"
                config="{\"architecture\":\"$arch\",\"os\":\"linux\"}"
                expected=fail ;;
            *) fail "unknown preflight scenario $scenario" ;;
        esac
        fragment="${command//'${{ inputs.image }}'/docker://example.invalid/image:tag}"
        probe="$tmp/preflight-$arch-$scenario.sh"
        {
            printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
            printf '%s\n' "$fragment"
            printf '%s\n' 'echo PREFLIGHT_OK'
        } > "$probe"

        output="$(PATH="$bin:$PATH" RAW_MANIFEST="$raw" CONFIG_JSON="$config" bash "$probe" 2>&1 || :)"
        case "$expected:$output" in
            ok:*PREFLIGHT_OK*) ;;
            fail:*) if [[ "$output" == *PREFLIGHT_OK* ]]; then
                        fail "preflight accepted wrong architecture ($arch/$scenario)"
                    fi ;;
            *) fail "preflight rejected matching architecture ($arch/$scenario): $output" ;;
        esac
    done
done
pass 'base image preflight accepts schema2 config and manifest indexes'

printf '==> host-fs marker lifecycle and init skip checks\n'

init="$ROOT_DIR/internal/insidecontainer/assets/otter-init"

awk '
	/^set -o errexit$/ { errexit = NR }
	/^[ \t]*set -o pipefail$/ { pipefail = NR }
	/OTTER_UNSHARE_HOST_FS:-0/ { marker = NR }
	/host filesystem bridge disabled; skipping host integrations/ { quiet = NR; n++ }
	/HOST_LOCALE="\$\(sed/ { locale = NR }
	END {
		exit !(errexit && pipefail && marker && quiet && locale &&
			errexit < pipefail && pipefail < marker && marker < quiet && quiet < locale && n == 1)
	}
' "$init" || fail 'marker lifecycle ordering is wrong'
if grep -Fq 'rm -f /usr/lib/otter/container.no-host-fs' "$init"; then
	fail 'otter-init removes the no-host-fs marker'
fi
pass 'marker touch follows strict mode and precedes locale read'

marker_expr="$(awk '
	/^# The bootstrap env only writes the marker/ { capture = 1 }
	capture { print }
	capture && /^fi$/ && seen { exit }
	capture && /^fi$/ { seen = 1 }
' "$init")"
[ -n "$marker_expr" ] || fail 'missing marker lifecycle fragment'
marker_expr="${marker_expr//\/usr\/lib\/otter\/container.no-host-fs/$tmp/marker}"
marker_expr="${marker_expr//\/usr\/lib\/otter/$tmp/marker-dir}"
marker_probe="$tmp/marker-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' "$marker_expr"
} > "$marker_probe"

output="$(OTTER_UNSHARE_HOST_FS=1 bash "$marker_probe")"
[ "$output" = 'host filesystem bridge disabled; skipping host integrations' ] ||
	fail "unexpected marker quiet line: $output"
[ -f "$tmp/marker" ] || fail 'marker was not created from bootstrap env'
rm -f "$tmp/marker"

output="$(OTTER_UNSHARE_HOST_FS=0 bash "$marker_probe")"
[ -z "$output" ] && [ ! -e "$tmp/marker" ] ||
	fail 'OTTER_UNSHARE_HOST_FS=0 must not create the marker'
touch "$tmp/marker"
output="$(bash "$marker_probe")"
[ -z "$output" ] && [ -f "$tmp/marker" ] ||
	fail 'marker must survive a boot without the bootstrap env'
pass 'marker is sticky and its quiet line is emitted once'

locale_expr="$(sed -n '/^# Get host \$LANG/,/^esac$/p' "$init")"
[ -n "$locale_expr" ] || fail 'missing locale fallback fragment'
mkdir -p "$tmp/hostroot/etc"
printf 'LANG=zz_ZZ.UTF-8\n' > "$tmp/hostroot/etc/locale.conf"
locale_expr="${locale_expr//\/run\/host/$tmp/hostroot}"
locale_probe="$tmp/locale-skip-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' 'no_host_fs=${1:-0}'
	printf '%s\n' "$locale_expr"
	printf '%s\n' 'printf "%s\n" "$HOST_LOCALE"'
} > "$locale_probe"
for scenario in bridge unshared; do
	if [ "$scenario" = bridge ]; then mode=0; want=zz_ZZ.UTF-8; else mode=1; want=en_US.UTF-8; fi
	got="$(bash "$locale_probe" "$mode")"
	[ "$got" = "$want" ] || fail "locale $scenario produced $got, wanted $want"
done
pass 'host-fs marker skips only host locale reads'

pkg_expr="$(awk '
	/^setup_pkg_manager_hooks\(\)$/ { capture = 1 }
	capture { print }
	capture && /^}$/ { exit }
' "$init")"
[ -n "$pkg_expr" ] || fail 'missing setup_pkg_manager_hooks fragment'
pkg_expr="${pkg_expr//\/usr\/lib\/otter\/container.no-host-fs/$tmp/marker}"
pkg_expr="${pkg_expr//\/etc\/dpkg\/dpkg.cfg.d\//$tmp/dpkg/}"
pkg_expr="${pkg_expr//\/etc\/otter-pre-hook.sh/$tmp/pre-hook.sh}"
pkg_expr="${pkg_expr//\/etc\/otter-post-hook.sh/$tmp/post-hook.sh}"
pkg_expr="${pkg_expr//\/usr\/share\/libalpm\/scripts/$tmp/libalpm}"
mkdir -p "$tmp/dpkg"
pkg_probe="$tmp/pkg-hook-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' 'chmod() { :; }' 'init=0' 'HOST_MOUNTS_RO_INIT=/etc/localtime'
	printf '%s\n' "if [ -f \"$tmp/marker\" ]; then no_host_fs=1; else no_host_fs=0; fi"
	printf '%s\n' "$pkg_expr"
	printf '%s\n' 'setup_pkg_manager_hooks'
} > "$pkg_probe"
touch "$tmp/marker"
bash "$pkg_probe"
grep -Fq 'exit 0' "$tmp/post-hook.sh" || fail 'no-host-fs post-hook is not a no-op'
if grep -Fq '/run/host' "$tmp/post-hook.sh"; then
	fail 'no-host-fs post-hook still remounts /run/host'
fi
grep -Fq 'umount' "$tmp/pre-hook.sh" || fail 'no-host-fs pre-hook was altered'
rm -f "$tmp/marker"
bash "$pkg_probe"
grep -Fq '/run/host' "$tmp/post-hook.sh" || fail 'shared post-hook lost its remount loop'
pass 'apt and pacman post-hooks become no-ops under the marker'

host_start="$(($(grep -n -F '/usr/lib/otter/scripts/initialization-scripts/helpers/setup_host_mounts.sh' "$init" | head -1 | cut -d: -f1) - 2))"
host_end="$(grep -n 'otter: Setting up container profile' "$init" | head -1 | cut -d: -f1)"
[ -n "$host_start" ] && [ -n "$host_end" ] || fail 'missing host integration block'
host_expr="$(sed -n "${host_start},$((host_end - 1))p" "$init")"
printf '%s\n' 'setup_host_mounts() { echo HOST_MOUNTS_CALLED; }' > "$tmp/host-mounts.sh"
printf '%s\n' 'setup_nvidia_gpu() { echo NVIDIA_CALLED; }' > "$tmp/nvidia.sh"
chmod 0755 "$tmp/host-mounts.sh" "$tmp/nvidia.sh"
host_expr="${host_expr//\/usr\/lib\/otter\/scripts\/initialization-scripts\/helpers\/setup_host_mounts.sh/$tmp/host-mounts.sh}"
host_expr="${host_expr//\/usr\/lib\/otter\/scripts\/initialization-scripts\/setup_nvidia_gpu.sh/$tmp/nvidia.sh}"
host_probe="$tmp/host-integration-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' 'mount_bind() { echo THEME_CALLED; }' 'nvidia=1'
	printf '%s\n' 'no_host_fs=${1:-0}'
	printf '%s\n' "$host_expr"
} > "$host_probe"
[ -z "$(bash "$host_probe" 1)" ] || fail 'host integrations ran with the marker present'
shared_output="$(bash "$host_probe" 0)"
for called in HOST_MOUNTS_CALLED NVIDIA_CALLED THEME_CALLED; do
	case "$shared_output" in
		*"$called"*) ;;
		*) fail "shared init skipped $called" ;;
	esac
done
pass 'host mounts, NVIDIA mirroring, and theme binds are marker-gated'

loop_start="$(grep -n -F '# Keepalive loop' "$init" | head -1 | cut -d: -f1)"
loop_end="$(awk -v start="$loop_start" 'NR > start && /^\tdone$/ { print NR; exit }' "$init")"
[ -n "$loop_start" ] && [ -n "$loop_end" ] || fail 'missing keepalive loop boundaries'
loop_expr="$(sed -n "${loop_start},${loop_end}p" "$init")"
[ -n "$loop_expr" ] || fail 'missing keepalive loop fragment'
loop_probe="$tmp/keepalive-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' 'SLEEP_COUNT=0' 'sleep() { SLEEP_COUNT=$((SLEEP_COUNT + 1)); [ "$SLEEP_COUNT" -lt 2 ] || exit 0; }'
	printf '%s\n' 'findmnt() { echo FINDMNT_CALLED >&2; }'
	printf '%s\n' 'init=0' 'HOST_WATCH=/etc/hostname' 'hostname_explicit=0' 'id='
	printf '%s\n' 'no_host_fs=${1:-0}'
	printf '%s\n' "$loop_expr"
} > "$loop_probe"
[ -z "$(bash "$loop_probe" 1 2>&1)" ] || fail 'keepalive watched host paths with the marker present'
case "$(bash "$loop_probe" 0 2>&1)" in
	*FINDMNT_CALLED*) ;;
	*) fail 'shared keepalive stopped watching host paths' ;;
esac
pass 'keepalive watches host paths only when the bridge exists'

# The loop binds a changed host file again, through a relative host
# symlink, and leaves alone a file the engine itself mounted.
readlink_expr="$(awk '/^init_readlink\(\)$/ { capture = 1 } capture { print } capture && /^}$/ { exit }' "$init")"
[ -n "$readlink_expr" ] || fail 'missing init_readlink fragment'
mkdir -p "$tmp/kroot/etc"
ln -s ../usr/share/zoneinfo/Europe/Paris "$tmp/kroot/etc/localtime"
: >"$tmp/kroot/etc/hosts"
sync_probe="$tmp/keepalive-sync-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' 'sleep() { exit 0; }' 'diff() { return 1; }' 'umount() { :; }' 'hostname() { :; }'
	printf '%s\n' 'mount_bind() { printf "BIND %s %s\n" "$1" "$2"; }'
	printf '%s\n' 'findmnt() { case "$*" in *localtime*) echo "/dev/vda1[/zoneinfo]" ;; *hosts*) echo "overlay[/c/ID123/hosts]" ;; esac; }'
	printf '%s\n' 'init=0' 'HOST_WATCH="/etc/localtime /etc/hosts"' 'hostname_explicit=0' 'id=ID123' 'no_host_fs=0'
	printf '%s\n' "$readlink_expr"
	printf '%s\n' "${loop_expr//\/run\/host/$tmp/kroot}"
} >"$sync_probe"
got="$(bash "$sync_probe" 2>&1)"
[ "$got" = "BIND $tmp/kroot/usr/share/zoneinfo/Europe/Paris /etc/localtime" ] ||
	fail "keepalive synced: $got"
pass 'keepalive binds a changed host file through its link, not the engine-owned ones'

# The locked flags of a path are the nodev, noexec and nosuid of its mount,
# matched as whole options.
flags_expr="$(awk '/^get_locked_mount_flags\(\)$/ { capture = 1 } capture { print } capture && /^}$/ { exit }' "$init")"
[ -n "$flags_expr" ] || fail 'missing get_locked_mount_flags fragment'
flags_probe="$tmp/locked-flags-probe.sh"
{
	printf '%s\n' 'set -eu'
	printf '%s\n' 'findmnt() { printf "%s\n" "$FLAGS"; }'
	printf '%s\n' "$flags_expr"
	printf '%s\n' 'get_locked_mount_flags "$1"'
} >"$flags_probe"
for case in 'rw,nosuid,nodev,relatime|nodev,nosuid' 'ro,noexec|noexec' 'rw,relatime,x-nodevice|'; do
	got="$(FLAGS="${case%%|*}" sh "$flags_probe" "$tmp")" || fail "get_locked_mount_flags failed on ${case%%|*}"
	[ "$got" = "${case#*|}" ] || fail "locked flags of ${case%%|*}: got $got"
done
[ -z "$(FLAGS=nodev sh "$flags_probe" "$tmp/missing")" ] || fail 'a missing path has locked flags'
pass 'locked mount flags match whole options'

# A box's log is what otter-init and its helpers print: command -v asks
# whether a tool is there without printing where.
printing="$(grep -rnE 'command -v' "$ROOT_DIR/internal/insidecontainer/assets" |
	grep -vE '/dev/null|\$\(|:[0-9]+:[[:space:]]*#' || :)"
[ -z "$printing" ] || fail "command -v prints into the box's log: $printing"
pass "in-box scripts' tool checks print nothing"

# Run outside a box, otter-init refuses with one line naming the command
# that sets it up, as otter's commands are named now.
guard_expr="$(sed -n "/^# Check we're running inside a container/,/^fi$/p" "$init")"
[ -n "$guard_expr" ] || fail 'missing outside-a-box guard'
guard_expr="${guard_expr//\/run\/.containerenv/$tmp/no-containerenv}"
guard_expr="${guard_expr//\/.dockerenv/$tmp/no-dockerenv}"
set +e
got="$(env -u container sh -c "$guard_expr" 2>&1)"
status=$?
set -e
[ "$status" = 126 ] && [ "$got" = "Error: otter-init runs only as an otter box's entrypoint, which otter create sets up." ] ||
	fail "otter-init outside a box: $status $got"
if grep -rnE 'otter-(create|enter)\b' "$ROOT_DIR/internal/insidecontainer/assets"; then
	fail 'in-box scripts name otter-create or otter-enter'
fi
pass 'otter-init outside a box says what sets it up, and no script names old commands'

# The network is checked only when the boot installs packages: a box that
# is set up starts offline.
net_expr="$(sed -n '/^# Check the network/,/^fi$/p' "$init")"
[ -n "$net_expr" ] || fail 'missing network check fragment'
printf '%s\n' 'network_check() { echo CHECKED; }' >"$tmp/network-check.sh"
net_expr="${net_expr//\/usr\/lib\/otter\/scripts\/initialization-scripts\/helpers\/network_check.sh/$tmp/network-check.sh}"
net_expr="${net_expr//\/.containersetupdone/$tmp/setupdone}"
for case in '0|absent|CHECKED' '0|present|' '1|present|CHECKED'; do
	IFS='|' read -r upgrade setupdone want <<<"$case"
	rm -f "$tmp/setupdone"
	[ "$setupdone" = absent ] || : >"$tmp/setupdone"
	got="$(upgrade="$upgrade" sh -c "set -eu; $net_expr")" || fail "network check fragment failed ($case)"
	[ "$got" = "$want" ] || fail "network check with upgrade=$upgrade, setup $setupdone: got '$got'"
done
pass 'the network is checked only on a boot that installs packages'

# setup_user adds the box's user to the admin group that exists, prints only
# its steps into the box's log, finds a DOMAIN\user it added on the next boot,
# and refuses a name sudoers can't quote.
uroot="$tmp/userroot"
mkdir -p "$uroot/etc" "$uroot/var/tmp"
user_expr="$(sed -e "s|/etc/|$uroot/etc/|g" -e "s|/var/tmp|$uroot/var/tmp|g" -e "s|/run/host/|$uroot/nohost/|g" \
	"$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/helpers/setup_user.sh")"
user_probe="$tmp/setup-user-probe.sh"
{
	printf '%s\n' 'set -eu'
	printf 'ETC=%s\n' "$uroot/etc"
	cat <<'STUBS'
getent() { awk -F: -v k="$2" '$1 == k || $3 == k { print; found = 1 } END { exit !found }' "$ETC/passwd"; }
groupadd() { printf '%s:x:%s:\n' "$4" "$3" >>"$ETC/group"; }
useradd() { echo "USERADD $*" >&2; eval "_name=\${$#}"; printf '%s:x:1000:1000::/home/u:/bin/sh\n' "$_name" >>"$ETC/passwd"; }
usermod() { [ -z "${USERMOD_FAIL:-}" ]; }
id() { echo "$2"; }
chpasswd() { cat >/dev/null; }
passwd() { :; }
chown() { :; }
STUBS
	printf '%s\n' "$user_expr"
	printf '%s\n' 'container_user_name="$1" container_user_uid=1000 container_user_gid=1000'
	printf '%s\n' 'container_user_home=/home/u rootful=0 SHELL=/bin/sh setup_user'
} >"$user_probe"
printf 'root:x:0:0::/root:/bin/sh\n' >"$uroot/etc/passwd"
printf 'root:x:0:\nsudoers:x:5:\nwheel:x:10:\n' >"$uroot/etc/group"
: >"$uroot/etc/shadow"
got="$(sh "$user_probe" u 2>"$tmp/setup-user.err")" || fail "setup_user failed: $(cat "$tmp/setup-user.err")"
stray="$(printf '%s\n' "$got" | grep -v '^otter: ' || :)"
[ -z "$stray" ] || fail "setup_user printed into the box's log: $stray"
grep -q -- '--groups wheel ' "$tmp/setup-user.err" || fail "setup_user groups: $(cat "$tmp/setup-user.err")"
printf 'root:x:0:0::/root:/bin/sh\nold:x:1000:1000::/home/old:/bin/sh\n' >"$uroot/etc/passwd"
rm -f "$uroot/etc/passwd.done"
got="$(sh "$user_probe" u 2>"$tmp/setup-user.err")" || fail "setup_user on an existing UID failed: $(cat "$tmp/setup-user.err")"
stray="$(printf '%s\n' "$got" | grep -v '^otter: ' || :)"
[ -z "$stray" ] || fail "setup_user printed into the box's log for an existing UID: $stray"
printf 'root:x:0:0::/root:/bin/sh\n' >"$uroot/etc/passwd"
rm -f "$uroot/etc/passwd.done"
for boot in first second; do
	sh "$user_probe" 'DOMAIN\user' >/dev/null 2>"$tmp/setup-user.err" ||
		fail "setup_user DOMAIN\\user, $boot boot: $(cat "$tmp/setup-user.err")"
done
[ "$(grep -c '^DOMAIN\\user:' "$uroot/etc/passwd")" = 1 ] || fail "setup_user DOMAIN\\user: $(cat "$uroot/etc/passwd")"
# usermod failing, the user joins the admin group by name, not as part of
# another member's.
printf 'root:x:0:0::/root:/bin/sh\nann:x:1000:1000::/home/u:/bin/sh\n' >"$uroot/etc/passwd"
printf 'root:x:0:\nwheel:x:10:joanne\n' >"$uroot/etc/group"
rm -f "$uroot/etc/passwd.done"
USERMOD_FAIL=1 sh "$user_probe" ann >/dev/null 2>"$tmp/setup-user.err" || fail "setup_user ann: $(cat "$tmp/setup-user.err")"
grep -qx 'wheel:x:10:joanne,ann' "$uroot/etc/group" || fail "setup_user ann groups: $(cat "$uroot/etc/group")"
if sh "$user_probe" 'a b' >/dev/null 2>&1; then
	fail 'setup_user took a user name with a space'
fi
pass "setup_user picks the admin group, logs only its steps and takes DOMAIN\\user"

# The su wrapper goes in only when su has no --pty, whatever its version.
su_expr="$(sed -n '/^# otter enter runs su --pty/,/^fi$/p' "$init")"
[ -n "$su_expr" ] || fail 'missing su wrapper fragment'
su_expr="${su_expr//\/usr\/local\/bin\/su/$tmp/su-wrapper}"
su_expr="${su_expr//cp \/usr\/lib\/otter\/scripts\/initialization-scripts\/configs\/su-pty-wrapper.sh/cp /dev/null}"
# A long help after --pty must not end the check early under pipefail.
for case in 'util-linux 2.34| -P, --pty  create a new pseudo-terminal|50000|no' \
	'util-linux 2.33|Usage: su [options]|0|yes' \
	'busybox|Usage: su [-lmp] [-s SH]|0|yes'; do
	IFS='|' read -r label help noise want <<<"$case"
	rm -f "$tmp/su-wrapper"
	SU_HELP="$help" SU_NOISE="$noise" bash -c 'set -euo pipefail
su() { echo "$SU_HELP"; i=0; while [ "$i" -lt "$SU_NOISE" ]; do echo noise; i=$((i + 1)); done; }
'"$su_expr" || fail "su wrapper fragment failed for $label"
	got=no
	[ ! -e "$tmp/su-wrapper" ] || got=yes
	[ "$got" = "$want" ] || fail "su wrapper for $label: got $got"
done
pass 'the su wrapper goes in only for an su without --pty'

# The tty group is found by name and added as a line of its own.
tty_expr="$(sed -n '/^# First we need to ensure we have a tty group/,/^fi$/p' "$init")"
[ -n "$tty_expr" ] || fail 'missing tty group fragment'
tty_expr="${tty_expr//\/etc\/group/$tmp/tty-group}"
printf 'root:x:0:\nusers:x:100:betty\n' >"$tmp/tty-group"
sh -c "$tty_expr" || fail 'tty group fragment failed'
printf 'video:x:44:\n' >>"$tmp/tty-group"
if ! grep -qx 'tty:x:5:' "$tmp/tty-group" || ! grep -qx 'video:x:44:' "$tmp/tty-group"; then
	fail "tty group: $(cat "$tmp/tty-group")"
fi
pass 'the tty group is found by name and added as its own line'

# A host folder is bound over only when nothing is mounted on or below it.
sub_expr="$(awk '/^has_submounts\(\)$/ { c = 1 } c { print } c && /^}$/ { exit }' \
	"$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/helpers/setup_host_mounts.sh")"
[ -n "$sub_expr" ] || fail 'missing has_submounts fragment'
sub_expr="${sub_expr//\/proc\/self\/mountinfo/$tmp/mountinfo}"
mkdir -p "$tmp/subroot/mnt" "$tmp/subroot/media" "$tmp/subroot/mntx"
printf '%s\n' "1 0 0:1 / $tmp/subroot/mnt/my\\040disk rw - ext4 /dev/x rw" \
	"2 0 0:2 / $tmp/subroot/media rw - ext4 /dev/y rw" "3 0 0:3 / $tmp/subroot/mntxy rw - ext4 /dev/z rw" >"$tmp/mountinfo"
for case in 'mnt/|0' 'media|0' 'mntx|1' 'missing|1'; do
	set +e
	bash -c "set -euo pipefail; $sub_expr; has_submounts '$tmp/subroot/${case%|*}'"
	status=$?
	set -e
	[ "$status" = "${case#*|}" ] || fail "has_submounts ${case%|*}: $status"
done
pass 'host folders with a mount on or below them are found'

# Each init's wait loop prints only its waiting line and the done line
# otter start reads, and marks the box ready, once the init is up.
initsys="$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/setup_initsystem.sh"
waitbin="$tmp/waitbin"
mkdir -p "$waitbin"
# Each stub answers "not up" on its first call and "up" after.
for stub in 'systemctl|running|starting' 'runlevel|N 2|unknown unknown' 'sv|run: x|down: x' \
	'dinitctl|State: STARTED|State: STARTING' 'cat|default|boot'; do
	IFS='|' read -r name up down <<<"$stub"
	printf '#!/bin/sh\ncase "$1" in start) exit 0 ;; esac\nif [ -e "$0.seen" ]; then echo "%s"; exit 0; fi\n: >"$0.seen"; echo "%s"; exit 1\n' \
		"$up" "$down" >"$waitbin/$name"
	chmod +x "$waitbin/$name"
done
printf '#!/bin/sh\nexit 0\n' >"$waitbin/sleep"
printf '#!/bin/sh\nexit 0\n' >"$waitbin/loginctl"
chmod +x "$waitbin/sleep" "$waitbin/loginctl"
mkdir -p "$tmp/waitroot"
waits=0
while IFS= read -r -d '' block; do
	waits=$((waits + 1))
	label="$(printf '%s\n' "$block" | sed -n "s/.*printf 'waiting for \(.*\) to come up.*/\1/p")"
	rm -f "$waitbin"/*.seen "$tmp/waitroot/ready"
	block="${block%&}"
	block="${block//\/usr\/lib\/otter\/container.ready/$tmp/waitroot/ready}"
	block="${block//\/usr\/lib\/otter\/markers\/bootstrapped/$tmp/waitroot/bootstrapped}"
	block="${block//\/lib\/init\/bootclean.sh/$tmp/waitroot/no-bootclean}"
	got="$(PATH="$waitbin:$PATH" container_user_uid=1000 sh -c "$block")"
	want="$(printf 'waiting for %s to come up...\ncontainer_setup_done' "$label")"
	[ "$got" = "$want" ] || fail "the $label wait loop printed: $got"
	[ -e "$tmp/waitroot/ready" ] || fail "the $label wait loop did not mark the box ready"
done < <(awk '/sh -c "timeout=120/ { c = 1; b = "" } c { b = b $0 "\n" } c && /\|\| :" &$/ { printf "%s%c", b, 0; c = 0 }' "$initsys")
[ "$waits" = 5 ] || fail "expected 5 init wait loops, found $waits"
pass 'init wait loops print only their progress and mark the box ready'

initsystem="$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/setup_initsystem.sh"
localtime_expr="$(sed -n "/^[[:space:]]*# Restore the symlink to host's timezone$/,/^[[:space:]]*fi$/p" "$initsystem")"
[ -n "$localtime_expr" ] || fail 'missing localtime symlink fragment'
printf 'fake host localtime\n' > "$tmp/host-localtime"
localtime_expr="${localtime_expr//\/run\/host\/etc\/localtime/$tmp/host-localtime}"
localtime_expr="${localtime_expr//\/etc\/localtime/$tmp/localtime}"
localtime_probe="$tmp/localtime-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' 'no_host_fs=${1:-0}'
	printf '%s\n' "$localtime_expr"
} > "$localtime_probe"
bash "$localtime_probe" 1
[ ! -e "$tmp/localtime" ] || fail 'marker did not skip the host localtime symlink'
rm -f "$tmp/localtime"
bash "$localtime_probe" 0
[ "$(readlink "$tmp/localtime")" = "$tmp/host-localtime" ] ||
	fail 'shared init lost the host localtime symlink'
pass 'init localtime symlink is marker-gated'

integration_expr="$(awk '
	/^write_user_integration_script\(\)$/ { capture = 1 }
	capture { print }
	capture && /^}$/ { exit }
' "$initsystem")"
[ -n "$integration_expr" ] || fail 'missing write_user_integration_script fragment'
integration_expr="${integration_expr//\/usr\/local\/bin\/user-integration/$tmp/user-integration}"
integration_probe="$tmp/user-integration-probe.sh"
{
	printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
	printf '%s\n' 'chmod() { :; }'
	printf '%s\n' 'no_host_fs=${1:-0}'
	printf '%s\n' "$integration_expr"
	printf '%s\n' 'write_user_integration_script'
} > "$integration_probe"
bash "$integration_probe" 1
grep -Fq 'exit 0' "$tmp/user-integration" || fail 'user-integration is not a no-op under the marker'
if grep -Fq '/run/host' "$tmp/user-integration"; then
	fail 'user-integration still mirrors host sockets under the marker'
fi
bash "$integration_probe" 0
grep -Fq '/run/host/run/user/' "$tmp/user-integration" ||
	fail 'shared user-integration lost its host socket links'
pass 'generated user-integration is marker-gated'

# Without keep-id (rootless docker and nerdctl) the host's runtime dir
# belongs to the box's root, so the user can't read it: user-integration
# links nothing and still succeeds, or an init box never becomes ready.
ui_host="$tmp/ui-host" ui_run="$tmp/ui-run"
sed -e "s|/run/host/run/user/|$ui_host/|g" -e "s|/run/user/|$ui_run/|g" -e '/^sleep 1$/d' \
	"$tmp/user-integration" > "$tmp/user-integration-local"
mkdir -p "$ui_host/$(id -ru)" "$ui_run"
: > "$ui_host/$(id -ru)/wayland-0"
sh "$tmp/user-integration-local" 2> "$tmp/ui.err" || fail "user-integration failed on a readable runtime dir: $(cat "$tmp/ui.err")"
[ -L "$ui_run/$(id -ru)/wayland-0" ] || fail 'user-integration did not link the host Wayland socket'
rm -rf "${ui_run:?}/$(id -ru)"
chmod 000 "$ui_host/$(id -ru)"
if [ -r "$ui_host/$(id -ru)" ]; then
	printf 'SKIP unreadable runtime dir: this user reads mode-000 directories\n'
else
	sh "$tmp/user-integration-local" 2> "$tmp/ui.err" ||
		fail "user-integration failed on an unreadable host runtime dir: $(cat "$tmp/ui.err")"
	[ -d "$ui_run/$(id -ru)" ] || fail 'user-integration did not create the runtime dir'
fi
chmod 700 "$ui_host/$(id -ru)"
pass 'user-integration succeeds when the host runtime dir is not readable'

call_sites="$(grep -Ec '^[[:space:]]*write_user_integration_script[[:space:]]*$' "$initsystem")"
[ "$call_sites" -eq 6 ] || fail "user-integration wiring changed ($call_sites call sites)"
grep -Fxq "Defaults env_keep += 'OTTER_UNSHARE_HOST_FS'" \
	"$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/configs/sudoers" ||
	fail 'sudoers does not preserve OTTER_UNSHARE_HOST_FS'
pass 'user-integration wiring and sudoers env preservation remain intact'

printf '==> host-fs runtime guard checks\n'

guard_assets="$tmp/guard-scripts"
mkdir -p "$guard_assets" "$tmp/redirect-bin" "$tmp/doctor-markers" "$tmp/guard-home"
marker="$tmp/guard-marker"
touch "$marker"

patch_guard_asset() {
    local source="$1" destination="$2"
    sed \
        -e "s|NO_HOST_FS_MARKER = \"/usr/lib/otter/container.no-host-fs\"|NO_HOST_FS_MARKER = \"$marker\"|" \
        -e "s|OTTER_DIR = \"/usr/lib/otter\"|OTTER_DIR = \"$tmp/doctor-markers\"|" \
        -e "s|SCRIPTS_DIR = \"/usr/lib/otter/scripts\"|SCRIPTS_DIR = \"$guard_assets\"|" \
        -e "s|REDIRECT_DIR = \"/usr/local/bin\"|REDIRECT_DIR = \"$tmp/redirect-bin\"|" \
        "$source" > "$destination"
    chmod 0755 "$destination"
}

for asset in otter otter-host-exec otter-redirect otter-export otter-doctor; do
    patch_guard_asset "$ROOT_DIR/internal/insidecontainer/assets/$asset" "$guard_assets/$asset"
done
printf '%s\n' '#!/bin/sh' 'echo SERVICE_CALLED' > "$guard_assets/otter-service"
chmod 0755 "$guard_assets/otter-service"

guard_error() {
    local command="$1"
    printf 'otter: host filesystem sharing is disabled for this container (/usr/lib/otter/container.no-host-fs; --unshare-host-fs/--unshare-all or isolation.unshare-host-fs or backup metadata). %s requires the /run/host bridge. Recreate the container without those flags.\n' "'$command'"
}
expect_guard_error() {
    local name="$1" command="$2"
    shift 2
    local status=0
    "$@" > "$tmp/guard-out" 2> "$tmp/guard-err" || status=$?
    [ "$status" -eq 1 ] || fail "$name: exit $status, wanted 1"
    [ ! -s "$tmp/guard-out" ] || fail "$name: guard wrote to stdout"
    grep -Fxq -- "$(guard_error "$command")" "$tmp/guard-err" || {
        printf 'stderr: %s\n' "$(cat "$tmp/guard-err")" >&2
        fail "$name: exact marker error missing"
    }
    pass "$name"
}

expect_no_guard() {
    local name="$1"
    shift
    "$@" > "$tmp/guard-out" 2> "$tmp/guard-err" || :
    if grep -Fq 'host filesystem sharing is disabled' "$tmp/guard-out" "$tmp/guard-err"; then
        fail "$name: unexpectedly hit the marker guard"
    fi
    pass "$name"
}

# The dispatcher stays a pure redirector: each command owns its own guard.
expect_guard_error 'dispatcher host-exec reaches command guard' host-exec "$guard_assets/otter" host-exec ls
expect_guard_error 'dispatcher hex reaches command guard' host-exec "$guard_assets/otter" hex ls
expect_guard_error 'direct host-exec is guarded' host-exec "$guard_assets/otter-host-exec" ls
expect_guard_error 'host-exec --yes is guarded' host-exec "$guard_assets/otter-host-exec" --yes ls
expect_guard_error 'host-exec --help is guarded' host-exec "$guard_assets/otter-host-exec" --help
expect_guard_error 'host-exec --version is guarded' host-exec "$guard_assets/otter-host-exec" --version

ln -s "$guard_assets/otter-host-exec" "$tmp/xdg-open"
expect_guard_error 'host-exec symlink reports the fixed command' host-exec "$tmp/xdg-open" https://example.invalid

expect_no_guard 'dispatcher help still works' "$guard_assets/otter" --help
expect_no_guard 'dispatcher version still works' "$guard_assets/otter" --version
expect_no_guard 'unknown dispatcher command is unchanged' "$guard_assets/otter" bogus
grep -Fq "ERROR: unknown command 'bogus'" "$tmp/guard-err" ||
    fail 'unknown dispatcher command lost its stderr error'
pass 'unknown dispatcher command keeps its original error'

expect_guard_error 'dispatcher redirect add is guarded' redirect "$guard_assets/otter" redirect add --host-cmd x --as y
expect_guard_error 'dispatcher rd add is guarded' redirect "$guard_assets/otter" rd add --host-cmd x --as y
expect_guard_error 'direct redirect add is guarded' redirect "$guard_assets/otter-redirect" add --host-cmd x --as y
expect_guard_error 'redirect list is guarded' redirect "$guard_assets/otter-redirect" list
expect_guard_error 'redirect remove is guarded' redirect "$guard_assets/otter-redirect" remove missing
expect_guard_error 'redirect help is guarded' redirect "$guard_assets/otter-redirect" --help
if find "$tmp/redirect-bin" -mindepth 1 -print -quit | grep -q .; then
    fail 'redirect wrote files before the guard'
fi
pass 'redirect writes nothing when guarded'

export_invocations=(
    '-a firefox'
    '--app firefox'
    '-b /bin/true'
    '--bin /bin/true'
    '-n custom'
    '-S'
    '-dl'
    '--delete'
    '-R'
    '--refresh'
    '-la'
    '-lb'
    '-la -a firefox'
    '--skip-ask'
    '-el label'
    '-ep /tmp/bin'
    '-ef flag'
    '-nf flag'
    '--help'
    '--version'
)
for invocation in "${export_invocations[@]}"; do
    read -r -a export_argv <<< "$invocation"
    expect_guard_error "export is guarded: $invocation" export \
        "$guard_assets/otter" export "${export_argv[@]}"
done
expect_guard_error 'direct export is guarded' export "$guard_assets/otter-export" -la
read -r -a mixed_export_argv <<< '-a firefox --help'
expect_guard_error 'direct export with help is guarded' export \
    "$guard_assets/otter-export" "${mixed_export_argv[@]}"

expect_no_guard 'doctor passes through the dispatcher' "$guard_assets/otter" doctor
expect_no_guard 'service passes through the dispatcher' "$guard_assets/otter" service
grep -Fq 'SERVICE_CALLED' "$tmp/guard-out" || fail 'service stub was not reached'
pass 'doctor and service remain available'

doctor_expr="$(awk '
    /^# 6\. host-spawn present/ { capture = 1 }
    capture { print }
    /^# 8\. Network reachable/ { exit }
' "$ROOT_DIR/internal/insidecontainer/assets/otter-doctor" | sed '$d')"
socket_expr="$(awk '
    /^# 15\. Integration sockets/ { capture = 1 }
    capture { print }
    /^# Print results/ { exit }
' "$ROOT_DIR/internal/insidecontainer/assets/otter-doctor" | sed '$d')"
[ -n "$doctor_expr" ] && [ -n "$socket_expr" ] || fail 'missing doctor marker branches'
doctor_probe="$tmp/doctor-marker-probe.py"
{
    printf '%s\n' 'import os' 'from pathlib import Path'
    printf '%s\n' 'disabled_by_marker = "disabled by --unshare-host-fs marker"' 'no_host_fs = True'
    printf '%s\n' 'results = []' 'exit_code = 0'
    printf '%s\n' 'def report(label, status, message): results.append((label, status, message))'
    printf '%s\n' 'def fail(label, message):'
    printf '%s\n' '    global exit_code' '    report(label, "fail", message)' '    exit_code = 1'
    printf '%s\n' 'class Marker:'
    printf '%s\n' '    def is_file(self): return True'
    printf '%s\n' 'initsystem_marker = Marker()'
    printf '%s\n' "$doctor_expr"
    printf '%s\n' "$socket_expr"
    printf '%s\n' 'assert exit_code == 0, results'
    printf '%s\n' 'for label, status, message in results:'
    printf '%s\n' '    assert status == "warn", (label, status, message)'
    printf '%s\n' '    assert message == disabled_by_marker, (label, status, message)'
    printf '%s\n' 'assert len(results) == 3, results'
    printf '%s\n' 'print("DOCTOR_MARKER_WARNINGS_OK")'
} > "$doctor_probe"
output="$(PATH="$tmp/empty-bin:$PATH" python3 "$doctor_probe")"
[ "$output" = 'DOCTOR_MARKER_WARNINGS_OK' ] ||
    fail "doctor marker branches changed: $output"
pass 'doctor reports bridge checks as marker warnings with exit 0'

# runit's supervise dirs and dinit's control socket are root-only: a user's
# doctor checks PID 1 and the integration loop through /proc instead of
# failing with "access denied".
init_expr="$(awk '
    /^# 11\. Init system status/ { capture = 1 }
    capture { print }
    /^# 12\. Custom home/ { exit }
' "$ROOT_DIR/internal/insidecontainer/assets/otter-doctor" | sed '$d')"
[ -n "$init_expr" ] || fail 'missing doctor init-system branch'
fake_proc="$tmp/fake-proc"
init_expr="${init_expr//\/proc\//$fake_proc/}"
init_probe="$tmp/doctor-init-probe.py"
{
    printf '%s\n' 'import glob, os, subprocess, sys' 'from pathlib import Path'
    printf '%s\n' "OTTER_DIR = '$tmp/fake-markers'" "MARKERS_DIR = OTTER_DIR + '/markers'"
    printf '%s\n' 'results = []'
    printf '%s\n' 'def report(label, status, message): results.append((status, message))'
    printf '%s\n' 'def fail(label, message): report(label, "fail", message)'
    printf '%s\n' 'os.geteuid = lambda: 1000'
    printf '%s\n' "$init_expr"
    printf '%s\n' 'print(results[0][0], results[0][1])'
} > "$init_probe"
mkdir -p "$tmp/fake-markers" "$fake_proc/1" "$fake_proc/42"
for doctor_init in runit dinit; do
    printf '%s' "$doctor_init" > "$tmp/fake-markers/container.initsystem"
    printf '%s\n' "$doctor_init" > "$fake_proc/1/comm"
    printf 'su\0-s\0/bin/sh\0-\0alice\0-c\0while true; do /usr/local/bin/user-integration; sleep 60; done\0' > "$fake_proc/42/cmdline"
    output="$(python3 "$init_probe")"
    [ "$output" = "ok $doctor_init: PID 1 is $doctor_init, user integration running" ] || fail "user doctor on $doctor_init: $output"
    : > "$fake_proc/42/cmdline"
    output="$(python3 "$init_probe")"
    [ "$output" = "fail $doctor_init unhealthy: PID 1 is $doctor_init, user integration not running" ] ||
        fail "user doctor on $doctor_init missed a dead integration loop: $output"
done
pass 'doctor checks runit and dinit health as a user'

printf '==> otter-init strict mode on shells without pipefail\n'

# Some image shells (Void's dash 0.5.12) reject `set -o pipefail`, and an error
# in the special builtin `set` exits a non-interactive shell even under `||`.
# Run otter-init's real strict-mode block under a `set` that fails the same way.
strict_block="$(awk '/^set -o errexit$/ {on = 1} /^NO_HOST_FS_MARKER=/ {exit} on' "$init")"
[ -n "$strict_block" ] || fail 'otter-init strict-mode block not found'
strict_probe="$tmp/strict-probe.sh"
{
    printf '%s\n' 'set() {'
    printf '%s\n' '    case " $* " in *" pipefail "*) echo "set: Illegal option -o pipefail" >&2; exit 2 ;; esac'
    printf '%s\n' '    builtin set "$@"'
    printf '%s\n' '}'
    printf '%s\n' "$strict_block"
    printf '%s\n' 'echo STRICT_MODE_SURVIVED'
} > "$strict_probe"
output="$(bash "$strict_probe" 2>/dev/null || :)"
[ "$output" = 'STRICT_MODE_SURVIVED' ] ||
    fail 'otter-init exits on shells without pipefail'
pass 'otter-init strict mode survives a shell without pipefail'
output="$(printf '%s\n' "$strict_block" 'false | true && echo masked || echo caught' | bash)"
[ "$output" = 'caught' ] || fail 'otter-init no longer enables pipefail where available'
pass 'otter-init enables pipefail where the shell supports it'

printf '==> otter-init routes xdg-open to the host\n'

# otter images ship xdg-utils, so a "link only when xdg-open is missing" check
# never fires and URLs opened in the container go nowhere. Run the real block
# against a scratch /usr/local/bin.
xdg_block="$(awk '/^\txdg_open_link=/ {on = 1} on {print} on && /^\tfi$/ {exit}' "$init")"
[ -n "$xdg_block" ] || fail 'otter-init xdg-open block not found'
xdg_root="$tmp/xdg-root"
xdg_run() { # xdg_run <init>
    mkdir -p "$xdg_root/usr/local/bin"
    printf 'init=%s\n%s\n' "$1" "$xdg_block" |
        sed "s|/usr/local/bin|$xdg_root/usr/local/bin|g" | sh
}
xdg_link="$xdg_root/usr/local/bin/xdg-open"
xdg_run 0
[ "$(readlink "$xdg_link")" = /usr/lib/otter/scripts/otter-host-exec ] ||
    fail 'otter-init does not link xdg-open to otter-host-exec'
pass 'otter-init links xdg-open to otter-host-exec'
xdg_run 0
[ "$(readlink "$xdg_link")" = /usr/lib/otter/scripts/otter-host-exec ] ||
    fail 'otter-init does not keep its own xdg-open link on restart'
pass 'otter-init keeps its xdg-open link on restart'
rm -f "$xdg_link"
xdg_run 1
if [ -e "$xdg_link" ] || [ -L "$xdg_link" ]; then
    fail 'otter-init links xdg-open in an init container'
fi
pass 'otter-init leaves xdg-open alone in init containers'
printf '#!/bin/sh\necho mine\n' > "$xdg_link"
xdg_run 0
if [ -L "$xdg_link" ] || ! grep -q mine "$xdg_link"; then
    fail 'otter-init overwrote a user-owned /usr/local/bin/xdg-open'
fi
pass 'otter-init keeps a user-owned /usr/local/bin/xdg-open'

printf '==> non-systemd inits create the user runtime dir\n'

# Without logind nothing creates /run/user/<uid>, and user-integration runs as
# the user, who cannot: no host socket was ever mirrored and XDG_RUNTIME_DIR
# pointed nowhere. The root-side resync launcher and dinit service create it.
runtime_cmd="$(sh -c '. "$1"; container_user_uid=4242 container_user_gid=4343; runtime_dir_command' sh "$initsystem")"
[ "$runtime_cmd" = 'mkdir -p /run/user/4242 && chown 4242:4343 /run/user/4242 && chmod 700 /run/user/4242' ] ||
    fail "unexpected runtime dir command: $runtime_cmd"
runtime_root="$tmp/runtime-root"
mkdir -p "$runtime_root"
printf '%s\n' "$runtime_cmd" | sed "s|/run/user|$runtime_root/run/user|g; s|chown [^ ]*|chown $(id -u):$(id -g)|" | sh
[ "$(stat -c %a "$runtime_root/run/user/4242")" = 700 ] || fail 'runtime dir command does not create a 0700 dir'
pass 'runtime dir command creates a private /run/user/<uid>'
resync_body="$(awk '/^write_resync_loop_script\(\)/ {on = 1} on {print} on && /^}/ {exit}' "$initsystem")"
case "$resync_body" in
    *'$(runtime_dir_command)'*'exec su'*) ;;
    *) fail 'user-integration-resync does not create the runtime dir before dropping to the user' ;;
esac
pass 'user-integration-resync creates the runtime dir as root'
dinit_body="$(awk '/^setup_init_dinit\(\)/ {on = 1} on {print} on && /^}/ {exit}' "$initsystem")"
case "$dinit_body" in
    *write_resync_loop_script*'command = /usr/local/bin/user-integration-resync'*) ;;
    *) fail 'dinit user-integration does not create the runtime dir' ;;
esac
pass 'dinit user-integration creates the runtime dir as root'

printf '==> posix integration asks for the first password only on a terminal\n'

# Rootful containers set a first-shell password marker. A non-interactive login
# shell (`otter enter --root c -- sh -lc cmd`) used to stop in passwd and hang
# on a stdin that never closes (nerdctl), or eat piped input.
posix_integration="$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/configs/posix_integration.sh"
pw_user="otter-check-$$"
pw_marker="/var/tmp/.${pw_user}.passwd.initialize"
pw_bin="$tmp/passwd-bin"
mkdir -p "$pw_bin"
printf '#!/bin/sh\necho PASSWD_CALLED\n' > "$pw_bin/passwd"
printf '#!/bin/sh\nexit 1\n' > "$pw_bin/host-spawn"
chmod +x "$pw_bin/passwd" "$pw_bin/host-spawn"
: > "$pw_marker"
pw_probe="PATH=$pw_bin:\$PATH USER=$pw_user XAUTHORITY=x XAUTHLOCALHOSTNAME=x WAYLAND_DISPLAY=x DISPLAY=x; . '$posix_integration'; echo SHELL_DONE"
output="$(sh -c "$pw_probe" < /dev/null 2>&1)"
case "$output" in
    *PASSWD_CALLED*) rm -f "$pw_marker"; fail 'posix integration runs passwd without a terminal' ;;
    *SHELL_DONE*) ;;
    *) rm -f "$pw_marker"; fail "posix integration probe failed: $output" ;;
esac
pass 'posix integration skips the password prompt without a terminal'
if command -v script > /dev/null 2>&1; then
    output="$(script -qec "sh -c \"$pw_probe\"" /dev/null < /dev/null 2>&1 || :)"
    case "$output" in
        *PASSWD_CALLED*) pass 'posix integration asks for the first password on a terminal' ;;
        *) rm -f "$pw_marker"; fail "posix integration no longer asks on a terminal: $output" ;;
    esac
fi
rm -f "$pw_marker"

printf '==> su --pty shim keeps the command'"'"'s own arguments\n'

# On su builds without --pty, otter-init installs a shim that drops su's own
# --pty. It used to drop every --pty, so `otter enter c -- tool --pty` lost the
# argument in --unshare-groups/--initsystem containers.
su_shim="$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/configs/su-pty-wrapper.sh"
su_stub="$tmp/su-stub"
printf '#!/bin/sh\nfor a do printf "[%%s]" "$a"; done\n' > "$su_stub"
chmod +x "$su_stub"
output="$(sed "s|/bin/su |$su_stub |" "$su_shim" |
    sh -s -- --pty -s /bin/sh -c '"$0" "$@"' -- alice tool --pty 'a b')"
[ "$output" = '[-s][/bin/sh][-c]["$0" "$@"][--][alice][tool][--pty][a b]' ] ||
    fail "su shim mangles arguments: $output"
pass 'su shim drops only su'"'"'s own --pty'

printf '==> init boots stay off the host\n'

# extract_fn NAME: print a function from setup_initsystem.sh with its absolute
# paths moved under $init_root, so it runs against a fake root.
init_root="$tmp/init-root"
extract_fn() {
	awk -v fn="$1" '
		$0 == fn "()" { capture = 1 }
		capture { print }
		capture && /^}$/ { exit }
	' "$initsystem" | sed \
		-e "s|\\([ \"=(]\\)/etc/|\\1$init_root/etc/|g" \
		-e "s|\\([ \"=(]\\)/usr/|\\1$init_root/usr/|g" \
		-e "s|\\([ \"=(]\\)/run/sysctl.d|\\1$init_root/run/sysctl.d|g" \
		-e "s|\\([ \"=(]\\)/var/lib/|\\1$init_root/var/lib/|g" \
		-e "s|\\([ \"=(]\\)/lib/|\\1$init_root/lib/|g"
}

# No init spawns gettys on the host's ttys, in either inittab style.
inittab_sed="$(sed -n '/^[[:space:]]*if \[ -e \/etc\/inittab \]; then$/,/^[[:space:]]*fi$/p' "$initsystem" |
	sed "s|/etc/inittab|$tmp/inittab|g")"
[ -n "$inittab_sed" ] || fail 'missing inittab fragment'
cat > "$tmp/inittab" << 'EOF'
::sysinit:/sbin/openrc sysinit
tty1::respawn:/sbin/getty 38400 tty1
tty12::respawn:/sbin/getty 38400 tty12
c1:12345:respawn:/sbin/agetty --noclear 38400 tty1 linux
s0:12345:respawn:/sbin/agetty -L 9600 ttyS0 vt100
si::sysinit:/sbin/openrc sysinit
#c2:2345:respawn:/sbin/agetty 38400 tty2 linux
l0:0:wait:/sbin/openrc shutdown
EOF
sh -c "$inittab_sed"
if grep -vE '^#' "$tmp/inittab" | grep -q getty; then fail "inittab still spawns gettys: $(cat "$tmp/inittab")"; fi
[ "$(grep -c '^[^#]' "$tmp/inittab")" -eq 3 ] || fail "inittab sed touched non-getty lines: $(cat "$tmp/inittab")"
grep -Fxq '#c2:2345:respawn:/sbin/agetty 38400 tty2 linux' "$tmp/inittab" || fail 'inittab sed rewrote a commented line'
pass 'no inittab getty survives, other entries untouched'

# OpenRC: rc_sys names the manager and host-owned services carry the keyword
# that skips them in containers, once, whatever rc.conf looked like.
rm -rf "$init_root"
mkdir -p "$init_root/etc/init.d" "$init_root/usr/lib/otter"
printf '#rc_sys=""\nrc_parallel="NO"\n' > "$init_root/etc/rc.conf"
for service in sysctl hwclock agetty modules local avahi-daemon net.lo loopback network; do
	: > "$init_root/etc/init.d/$service"
done
echo podman > "$init_root/usr/lib/otter/container.manager"
openrc_fn="$(extract_fn openrc_keep_off_host)"
[ -n "$openrc_fn" ] || fail 'missing openrc_keep_off_host'
sh -c "shares_host_network() { false; }
$openrc_fn"'
openrc_keep_off_host; openrc_keep_off_host'
{ [ "$(grep -c '^rc_sys=' "$init_root/etc/rc.conf")" -eq 1 ] && grep -Fxq 'rc_sys="podman"' "$init_root/etc/rc.conf"; } ||
	fail "rc_sys not set for podman: $(cat "$init_root/etc/rc.conf")"
for service in sysctl hwclock agetty modules; do
	[ "$(grep -c -- '-docker -podman' "$init_root/etc/conf.d/$service" 2> /dev/null)" = 1 ] ||
		fail "$service is not skipped exactly once in containers"
done
[ ! -e "$init_root/etc/conf.d/local" ] || fail 'a container service was keyworded off'
for service in avahi-daemon net loopback network; do
	[ ! -e "$init_root/etc/conf.d/$service" ] || fail "$service keyworded off on a private network"
done
[ ! -e "$init_root/etc/conf.d/udev" ] || fail 'a conf.d file was made for a service the image lacks'
# OpenRC sources conf.d, so the keyword must expand onto the existing one.
# shellcheck source=/dev/null # written by the test above
kw="$(rc_keyword='-lxc'; . "$init_root/etc/conf.d/sysctl"; printf '%s' "$rc_keyword")"
[ "$kw" = '-lxc -docker -podman' ] || fail "conf.d rc_keyword does not extend the service's: $kw"
printf 'rc_parallel="NO"\n' > "$init_root/etc/rc.conf"
echo docker > "$init_root/usr/lib/otter/container.manager"
sh -c "shares_host_network() { true; }
$openrc_fn"'
openrc_keep_off_host'
grep -Fxq 'rc_sys="docker"' "$init_root/etc/rc.conf" || fail 'rc_sys not appended for docker'
[ "$(grep -c -- '-docker -podman' "$init_root/etc/conf.d/avahi-daemon" 2> /dev/null)" = 1 ] ||
	fail 'avahi left on with the host network'
# netifrc's net.* instances read conf.d/net.
[ "$(grep -c -- '-docker -podman' "$init_root/etc/conf.d/net" 2> /dev/null)" = 1 ] ||
	fail "netifrc's interfaces left on with the host network"
# loopback and ifupdown-ng's network would configure the host's interfaces.
for service in loopback network; do
	[ "$(grep -c -- '-docker -podman' "$init_root/etc/conf.d/$service" 2> /dev/null)" = 1 ] ||
		fail "$service left on with the host network"
done
pass 'OpenRC skips host-owned services in containers'

# OpenRC: the distro's /sbin/init runs, as the distro's poweroff, reboot and
# halt talk to it (BusyBox's signals, sysvinit's /run/initctl), and
# openrc-init answers neither. openrc-init runs only when it is the only init.
# openrc-init keeps its own name where /sbin/init links to it (Artix, Wolfi):
# `otter stop` picks the shutdown command by PID 1's name.
openrc_exec="$(awk '/^setup_init_openrc\(\)$/ { c = 1 } c && /^\tcase "\$\(readlink -f \/sbin\/init/ { e = 1 }
	e { print } e && /^\texec / { exit }' "$initsystem" |
	sed -e 's|exec \([^ ;]*\)|{ echo \1; exit; }|' -e "s| /\([su]\)| $init_root/\\1|g")"
[ -n "$openrc_exec" ] || fail 'missing the OpenRC init choice'
for case in 'sbin/init sbin/openrc-init:sbin/init' 'usr/sbin/openrc-init sbin/openrc-init:usr/sbin/openrc-init' \
	'sbin/openrc-init:sbin/openrc-init' 'sbin/init>usr/bin/openrc-init usr/sbin/openrc-init:usr/sbin/openrc-init' \
	'sbin/init>usr/bin/openrc-init sbin/openrc-init:sbin/openrc-init'; do
	rm -rf "$init_root"
	for path in ${case%%:*}; do
		target="${path#*>}" path="${path%%>*}"
		mkdir -p "$init_root/${path%/*}" "$init_root/${target%/*}" && : > "$init_root/$target"
		[ "$target" = "$path" ] || ln -s "$init_root/$target" "$init_root/$path"
	done
	got="$(sh -c "$openrc_exec")"
	[ "$got" = "$init_root/${case#*:}" ] || fail "OpenRC with ${case%%:*} runs ${got#"$init_root"/}, want ${case#*:}"
done
pass "OpenRC runs the distro's init, and openrc-init by its own name"

# Debian-style LSB: host-owned scripts lose their rc links.
rm -rf "$init_root"
mkdir -p "$init_root/etc/init.d" "$init_root/etc/rcS.d" "$init_root/etc/rc2.d" "$init_root/etc/rc0.d"
for script in hwclock.sh udev procps cron umountfs avahi-daemon networking halt; do : > "$init_root/etc/init.d/$script"; done
mkdir -p "$init_root/etc/default"; printf '# halt\nNETDOWN=yes\n' > "$init_root/etc/default/halt"
: > "$init_root/etc/rcS.d/S02hwclock.sh"; : > "$init_root/etc/rcS.d/S03udev"
: > "$init_root/etc/rcS.d/S10procps"; : > "$init_root/etc/rc0.d/K02hwclock.sh"; : > "$init_root/etc/rc0.d/K04umountfs"
: > "$init_root/etc/rc2.d/S01cron"; : > "$init_root/etc/rc2.d/S02avahi-daemon"
lsb_fn="$(extract_fn lsb_keep_off_host)"
[ -n "$lsb_fn" ] || fail 'missing lsb_keep_off_host'
# Native path: update-rc.d, which Debian's insserv reorders cleanly after.
mkdir -p "$tmp/lsb-native-bin" "$tmp/lsb-fallback-bin"
printf '#!/bin/sh\necho "$*" >> "%s"\n' "$tmp/update-rc.d.calls" > "$tmp/lsb-native-bin/update-rc.d"
chmod +x "$tmp/lsb-native-bin/update-rc.d"
PATH="$tmp/lsb-native-bin:$PATH" sh -c "shares_host_network() { false; }
$lsb_fn"'
lsb_keep_off_host'
[ "$(cat "$tmp/update-rc.d.calls")" = "$(printf -- '-f hwclock.sh remove\n-f udev remove\n-f procps remove\n-f umountfs remove')" ] ||
	fail "update-rc.d calls: $(cat "$tmp/update-rc.d.calls")"
# Fallback without update-rc.d: the links themselves go.
for tool in rm grep sed; do ln -s "$(command -v "$tool")" "$tmp/lsb-fallback-bin/$tool"; done
PATH="$tmp/lsb-fallback-bin" /bin/sh -c "shares_host_network() { false; }
$lsb_fn"'
lsb_keep_off_host'
[ "$(find "$init_root/etc" -path '*/rc?.d/*' | sed "s|$init_root||" | sort | tr '\n' ' ')" = \
	'/etc/rc2.d/S01cron /etc/rc2.d/S02avahi-daemon ' ] ||
	fail "LSB host-owned links remain: $(find "$init_root/etc" -path '*/rc?.d/*')"
grep -Fxq NETDOWN=yes "$init_root/etc/default/halt" || fail 'halt NETDOWN changed on a private network'
: > "$init_root/etc/rcS.d/S05networking"
PATH="$tmp/lsb-fallback-bin" /bin/sh -c "shares_host_network() { true; }
$lsb_fn"'
lsb_keep_off_host'
[ "$(find "$init_root/etc" -path '*/rc?.d/*' | sed "s|$init_root||")" = /etc/rc2.d/S01cron ] ||
	fail "LSB network services left on with the host network: $(find "$init_root/etc" -path '*/rc?.d/*')"
{ [ "$(grep -c '^NETDOWN=' "$init_root/etc/default/halt")" = 1 ] && grep -Fxq NETDOWN=no "$init_root/etc/default/halt"; } ||
	fail "halt still downs the host's interfaces: $(cat "$init_root/etc/default/halt")"
pass 'LSB host-owned scripts are taken out of the runlevels'

# Debian-style bootclean empties /run unless it is marked a tmpfs, and its
# find would cross into /run/host: once the boot is over (bootmisc unmarks
# it), the readiness step marks /run again, only where bootclean exists.
runlevel_fn="$(awk '/^wait_for_sysvinit_runlevel\(\)$/ { c = 1 } c { print } c && /^}$/ { exit }' "$initsystem" |
	sed -e "s| /run/| $tmp/bc/run/|g" -e "s|/lib/init/bootclean.sh|$tmp/bc/bootclean.sh|" -e "s|/usr/lib/otter/|$tmp/bc/otter/|g")"
[ -n "$runlevel_fn" ] || fail 'missing wait_for_sysvinit_runlevel'
mkdir -p "$tmp/bc-bin"
printf '#!/bin/sh\necho N 2\n' > "$tmp/bc-bin/runlevel"
chmod +x "$tmp/bc-bin/runlevel"
for layout in debian slackware; do
	rm -rf "$tmp/bc"
	mkdir -p "$tmp/bc/run/lock" "$tmp/bc/otter"
	[ "$layout" = slackware ] || : > "$tmp/bc/bootclean.sh"
	PATH="$tmp/bc-bin:$PATH" sh -c "$runlevel_fn"'
wait_for_sysvinit_runlevel; wait' > /dev/null
	[ -e "$tmp/bc/otter/container.ready" ] || fail "$layout: container not marked ready"
	case "$layout" in
		debian) [ -e "$tmp/bc/run/.tmpfs" ] && [ -e "$tmp/bc/run/lock/.tmpfs" ] ||
			fail 'bootclean may still empty /run after boot' ;;
		slackware) [ ! -e "$tmp/bc/run/.tmpfs" ] || fail 'a bootclean marker was written without bootclean' ;;
		*) fail "unknown layout: $layout" ;;
	esac
done
pass 'Debian bootclean leaves /run, and the host behind it, alone after boot'

# Void runit's core-services apply sysctl.d even in containers: mask the
# packaged files, keep the admin's own.
rm -rf "$init_root"
mkdir -p "$init_root/usr/lib/sysctl.d" "$init_root/etc/sysctl.d"
: > "$init_root/usr/lib/sysctl.d/10-void.conf"; : > "$init_root/usr/lib/sysctl.d/20-bpf.conf"
echo 'kernel.x = 1' > "$init_root/etc/sysctl.d/20-bpf.conf"
sysctl_fn="$(extract_fn mask_packaged_sysctl)"
sh -c "$sysctl_fn"'
mask_packaged_sysctl; mask_packaged_sysctl'
[ "$(readlink "$init_root/etc/sysctl.d/10-void.conf")" = /dev/null ] || fail 'packaged sysctl.d file not masked'
grep -Fxq 'kernel.x = 1' "$init_root/etc/sysctl.d/20-bpf.conf" || fail 'an existing /etc/sysctl.d file was replaced'
pass 'packaged sysctl.d files are masked, admin files kept'

# Slackware: its own container mode (rc.S/rc.M/rc.6 skip hardware when PID
# 1 has container=lxc) is widened to any container, and the host-owned
# services it does not guard lose their exec bit.
rm -rf "$init_root"
mkdir -p "$init_root/etc/rc.d"
printf '#!/bin/sh\nif grep -aq container=lxc /proc/1/environ 2> /dev/null ; then\n  container="lxc"\nfi\n' > "$init_root/etc/rc.d/rc.6"
ln -s rc.6 "$init_root/etc/rc.d/rc.0"
cp "$init_root/etc/rc.d/rc.6" "$init_root/etc/rc.d/rc.S"
for script in rc.font rc.ntpd rc.bluetooth rc.inet1 rc.avahidaemon rc.crond; do
	printf '#!/bin/sh\n' > "$init_root/etc/rc.d/$script"
	chmod +x "$init_root/etc/rc.d/$script"
done
bsd_fn="$(extract_fn bsd_keep_off_host)"
[ -n "$bsd_fn" ] || fail 'missing bsd_keep_off_host'
for network in private shared; do
	chmod +x "$init_root/etc/rc.d/rc.inet1" "$init_root/etc/rc.d/rc.avahidaemon"
	sh -c "shares_host_network() { [ $network = shared ]; }
$bsd_fn"'
bsd_keep_off_host'
	case "$network" in
		private) [ -x "$init_root/etc/rc.d/rc.inet1" ] && [ -x "$init_root/etc/rc.d/rc.avahidaemon" ] ||
			fail 'network services disabled on a private network' ;;
		shared) [ ! -x "$init_root/etc/rc.d/rc.inet1" ] && [ ! -x "$init_root/etc/rc.d/rc.avahidaemon" ] ||
			fail 'network services left on with the host network' ;;
		*) fail "unknown network case: $network" ;;
	esac
done
for rc in rc.6 rc.S; do
	grep -Fq 'grep -aq container= /proc/1/environ' "$init_root/etc/rc.d/$rc" || fail "$rc container check not widened"
	# The widened check must recognise otter's own container= values.
	cond="$(sed -n 's|^if \(grep -aq container= \)/proc/1/environ.*|\1|p' "$init_root/etc/rc.d/$rc")"
	printf 'PATH=/usr/bin\0container=podman\0' | sh -c "${cond} -" || fail "$rc does not detect container=podman"
done
[ -L "$init_root/etc/rc.d/rc.0" ] || fail 'rc.0 symlink was replaced with a file'
[ ! -x "$init_root/etc/rc.d/rc.font" ] && [ ! -x "$init_root/etc/rc.d/rc.ntpd" ] && [ ! -x "$init_root/etc/rc.d/rc.bluetooth" ] ||
	fail 'Slackware console/clock services still enabled'
[ -x "$init_root/etc/rc.d/rc.crond" ] || fail 'a container service was disabled'
pass 'Slackware runs in its own container mode, host-owned rc scripts off'

# /dev is the host's: on a sysvinit host the container's init must get its
# own control FIFO, so neither side's telinit reaches the other's init.
if unshare -rm true 2> /dev/null; then
	mkdir -p "$tmp/fifo-dev" "$tmp/fifo-run"
	rm -f "$tmp/fifo-dev/initctl"
	mkfifo "$tmp/fifo-dev/initctl"
	fifo_fn="$(printf '%s\n' "$bsd_fn" | sed -e "s|/dev/initctl|$tmp/fifo-dev/initctl|g" -e "s|/run/otter-initctl|$tmp/fifo-run/otter-initctl|g")"
	fifo_out="$(unshare -rm sh -c "shares_host_network() { false; }
$fifo_fn"'
bsd_keep_off_host
[ "$1/fifo-dev/initctl" -ef "$1/fifo-run/otter-initctl" ] && echo private' sh "$tmp" 2>&1)" || :
	[ "$fifo_out" = private ] || fail "container init still on the host's initctl: $fifo_out"
	pass "Slackware's init gets its own control FIFO over the host's"
else
	printf 'SKIP initctl isolation: unprivileged user+mount namespaces are unavailable\n'
fi

# On the host's network the container's avahi clients use the host's daemon.
avahi_fn="$(awk '/^use_host_avahi\(\)$/ { c = 1 } c { print } c && /^}$/ { exit }' "$initsystem" |
	sed "s| /run/avahi-daemon| $tmp/avahi-run|g")"
[ -n "$avahi_fn" ] || fail 'missing use_host_avahi'
for case in 'private:0:' 'shared:1:' 'shared:0:/run/host/run/avahi-daemon/socket'; do
	network="${case%%:*}" rest="${case#*:}" no_host="${rest%%:*}" want="${rest#*:}"
	rm -rf "$tmp/avahi-run"
	no_host_fs="$no_host" sh -c "shares_host_network() { [ $network = shared ]; }
$avahi_fn"'
use_host_avahi'
	got="$(readlink "$tmp/avahi-run/socket" 2> /dev/null || :)"
	[ "$got" = "$want" ] || fail "avahi socket ($network network, no_host_fs=$no_host): got '$got', want '$want'"
done
pass "the host's avahi serves the container on a shared network"

# Rootful: the host's /dev turns read-only for what the init boots. Run the
# function on a bind of the real /dev in a private user+mount namespace.
if unshare -rm true 2> /dev/null; then
	devro_fn="$(awk '/^host_dev_read_only\(\)$/ { c = 1 } c { print } c && /^}$/ { exit }' "$initsystem")"
	[ -n "$devro_fn" ] || fail 'missing host_dev_read_only'
	printf '         0          0 4294967295\n' > "$tmp/uid-map-host-root"
	printf '         0       1000          1\n' > "$tmp/uid-map-rootless"
	devro_out="$(unshare -rm sh -c '
		fn="$1" tmp="$2"
		mkdir -p "$tmp/devro" "$tmp/devro-private"
		mount --rbind /dev "$tmp/devro" && mount -t tmpfs tmpfs "$tmp/devro-private" || exit 9
		run() { # run <uid_map> <dev>
			printf "%s\n" "$fn" | sed -e "s|/proc/self/uid_map|$1|" -e "s| /dev)| $2)|g" -e "s|\" /dev;|\" $2;|" > "$tmp/devro.sh"
			sh -c ". \"$tmp/devro.sh\"; host_dev_read_only"
		}
		run "$tmp/uid-map-rootless" "$tmp/devro"
		case ",$(findmnt -no OPTIONS "$tmp/devro")," in *,ro,*) echo rootless-made-ro ;; esac
		run "$tmp/uid-map-host-root" "$tmp/devro-private"
		case ",$(findmnt -no OPTIONS "$tmp/devro-private")," in *,ro,*) echo private-dev-made-ro ;; esac
		run "$tmp/uid-map-host-root" "$tmp/devro"
		mkfifo "$tmp/devro/otter-probe" 2>&1 | grep -q "Read-only file system" || echo create-not-refused
		echo x > "$tmp/devro/null" || echo device-not-writable
		f="$tmp/devro/shm/otter-probe-$$"; { : > "$f" && rm -f "$f"; } || echo shm-not-writable
		case ",$(findmnt -no OPTIONS "$tmp/devro")," in *,nosuid,*) ;; *) echo nosuid-dropped ;; esac
		echo done
	' sh "$devro_fn" "$tmp" 2>&1)" || :
	[ "$devro_out" = 'done' ] || fail "rootful /dev guard: $devro_out"
	pass "a rootful init sees the host's /dev read-only, devices and /dev/shm still usable"
else
	printf 'SKIP rootful /dev guard: unprivileged user+mount namespaces are unavailable\n'
fi

# The resync loop is the supervised process itself: su is exec'd (no
# setsid fork the supervisor would lose), and elogind keeps the runtime dir.
rm -rf "$init_root"
mkdir -p "$init_root/usr/local/bin" "$init_root/usr/libexec"
: > "$init_root/usr/libexec/elogind"
resync_fn="$(extract_fn elogind_installed; extract_fn write_resync_loop_script)"
[ -n "$resync_fn" ] || fail 'missing write_resync_loop_script'
container_user_name=alice container_user_uid=1001 container_user_gid=1002 sh -c "
runtime_dir_command() { echo 'mkdir -p /run/user/1001'; }
$resync_fn"'
write_resync_loop_script'
resync="$init_root/usr/local/bin/user-integration-resync"
sh -n "$resync" || fail 'resync script does not parse'
grep -q '^exec su -s /bin/sh - "alice"' "$resync" || fail "resync does not exec su: $(cat "$resync")"
! grep -q setsid "$resync" || fail 'resync still forks through setsid'
[ -e "$init_root/var/lib/elogind/linger/alice" ] || fail 'elogind linger not enabled for the user'
pass 'resync loop execs su and lingers under elogind'

# dinit: host-owned services are overridden, integration is a supervised
# process ordered after local.target (early-tmpfs remounts /run/user).
dinit_fn="$(awk '/^setup_init_dinit\(\)$/ { c = 1 } c { print } c && /^}$/ { exit }' "$initsystem")"
for want in 'type = process' 'restart = true' 'depends-on = local.target' \
	'type = internal' 'udevd early-sysctl early-tmpfiles-dev' \
	'networkmanager dhcpcd iwd wpa_supplicant connman avahi-daemon'; do
	printf '%s\n' "$dinit_fn" | grep -Fq -- "$want" || fail "dinit setup lost: $want"
done
! printf '%s\n' "$dinit_fn" | grep -q 'type = scripted' || fail 'dinit integration is a scripted service again'
pass 'dinit overrides host-owned services and supervises integration'

# systemd masks the units that would reach the host's kernel or hardware.
for unit in systemd-sysctl.service systemd-modules-load.service kmod-static-nodes.service \
	proc-sys-fs-binfmt_misc.automount 'systemd-oomd.*' 'systemd-tpm2-setup*' 'e2scrub*' 'dm-event.*' \
	'/usr/lib/systemd/system/avahi-*' '/usr/lib/systemd/system/dhcpcd*' '/usr/lib/systemd/system/iwd.service' \
	'/usr/lib/systemd/system/wpa_supplicant*' \
	'for service in NetworkManager dhcpcd iwd wpa_supplicant connmand avahi-daemon; do'; do
	grep -Fq -- "$unit" "$initsystem" || fail "systemd no longer masks $unit"
done
pass 'systemd host-owned units are masked'

# systemd never arms the host's hardware watchdog: a container's reboot would
# leave it running, and the host would be reset.
systemd_fn="$(awk '/^setup_init_systemd\(\)$/ { c = 1 } c { print } c && /^}$/ { exit }' "$initsystem")"
watchdog_conf="$(printf '%s\n' "$systemd_fn" |
	sed -n '/cat << EOF > \/etc\/systemd\/system.conf.d\/otter.conf$/,/^EOF$/p')"
for setting in '[Manager]' RuntimeWatchdogSec=0 RebootWatchdogSec=0 KExecWatchdogSec=0; do
	printf '%s\n' "$watchdog_conf" | grep -Fxq -- "$setting" || fail "systemd watchdog drop-in lacks $setting"
done
pass "systemd leaves the host's hardware watchdog alone"

# systemd: the user's audio stack stays the host's. User units are masked for
# every user (--global); a plain mask only masks a system unit of that name.
mask_block="$(printf '%s\n' "$systemd_fn" | sed -n '/^\t\tUNIT_TARGETS="$/,/^\t\tdone$/p' |
	sed "s|/usr/lib/systemd/|$init_root/usr/lib/systemd/|g")"
[ -n "$mask_block" ] || fail 'missing the systemd mask loop'
rm -rf "$init_root"
mkdir -p "$init_root/usr/lib/systemd/user" "$init_root/usr/lib/systemd/system" "$tmp/mask-bin"
for unit in user/pipewire.service user/pipewire.socket user/pipewire-pulse.service user/wireplumber.service \
	user/filter-chain.service user/pulseaudio.socket user/dbus.service system/systemd-sysctl.service; do
	: > "$init_root/usr/lib/systemd/$unit"
done
printf '#!/bin/sh\necho "$*" >> "%s"\n' "$tmp/masked" > "$tmp/mask-bin/systemctl"
chmod +x "$tmp/mask-bin/systemctl"
: > "$tmp/masked"
PATH="$tmp/mask-bin:$PATH" sh -c "shares_host_network() { false; }
$mask_block"
for want in '--global mask pipewire.service' '--global mask pipewire.socket' '--global mask pipewire-pulse.service' \
	'--global mask wireplumber.service' '--global mask filter-chain.service' '--global mask pulseaudio.socket' \
	'mask systemd-sysctl.service'; do
	grep -Fxq -- "$want" "$tmp/masked" || fail "systemd setup did not run: systemctl $want ($(tr '\n' ';' < "$tmp/masked"))"
done
! grep -Fq dbus.service "$tmp/masked" || fail "systemd setup masked the user's D-Bus"
! grep -Eq '^mask (pipewire|wireplumber|filter-chain|pulseaudio)' "$tmp/masked" ||
	fail 'an audio user unit was masked as a system unit'
pass "systemd leaves the user's audio stack to the host"

# LSB integration script stops its loop and starts after elogind.
for want in '# Should-Start:      elogind' '# Default-Stop:      0 1 6' 'start-stop-daemon --stop'; do
	grep -Fq -- "$want" "$initsystem" || fail "LSB integration script lost: $want"
done
pass 'LSB integration script is stoppable and ordered after elogind'

# logind, systemd's or elogind, leaves the host's /dev/shm, power keys, lid
# and sleep alone, and only where it is installed.
logind_fn="$(extract_fn elogind_installed; extract_fn logind_keep_off_host)"
printf '%s\n' "$logind_fn" | grep -q '^logind_keep_off_host()$' || fail 'missing logind_keep_off_host'
for case in 'usr/lib/systemd/systemd-logind:systemd' 'lib/systemd/systemd-logind:systemd' \
	'usr/lib/elogind/elogind:elogind' 'usr/libexec/elogind:elogind' 'usr/bin/true:'; do
	rm -rf "$init_root"
	mkdir -p "$init_root/${case%%:*}" && rmdir "$init_root/${case%%:*}" && : > "$init_root/${case%%:*}"
	sh -c "$logind_fn
logind_keep_off_host; logind_keep_off_host" || fail "logind_keep_off_host failed with ${case%%:*}"
	want="${case#*:}"
	written="$(cd "$init_root/etc" 2> /dev/null && find . -type f | sort | tr '\n' ' ' || :)"
	if [ -z "$want" ]; then
		[ -z "$written" ] || fail "logind drop-ins written without a logind: $written"
		continue
	fi
	[ "$written" = "./$want/logind.conf.d/otter.conf ./$want/sleep.conf.d/otter.conf " ] ||
		fail "logind drop-ins for ${case%%:*}: $written"
	for setting in '[Login]' RemoveIPC=no HandlePowerKey=ignore HandleSuspendKey=ignore HandleHibernateKey=ignore \
		HandleLidSwitch=ignore HandleLidSwitchExternalPower=ignore HandleLidSwitchDocked=ignore; do
		[ "$(grep -Fxc -- "$setting" "$init_root/etc/$want/logind.conf.d/otter.conf")" = 1 ] ||
			fail "$want logind drop-in lacks $setting once"
	done
	for setting in '[Sleep]' AllowSuspend=no AllowHibernation=no AllowSuspendThenHibernate=no AllowHybridSleep=no; do
		[ "$(grep -Fxc -- "$setting" "$init_root/etc/$want/sleep.conf.d/otter.conf")" = 1 ] ||
			fail "$want sleep drop-in lacks $setting once"
	done
done
grep -q '^	logind_keep_off_host$' "$initsystem" || fail 'logind_keep_off_host is not called before init starts'
pass "logind leaves the host's /dev/shm, power keys, lid and sleep alone"

# Slackware: rc.M has the console as its controlling terminal, and what it
# leaves in the background gets SIGHUP when it exits (rootful). The
# user-integration loop rc.local starts runs in a session of its own, and
# ignores SIGHUP from the start, as rc.M may exit before it has left.
rc_hook="$(awk '/cat << EOF > \/etc\/rc.d\/rc.otter-user-integration$/ { c = 1 } c { print } c && /^EOF$/ { exit }' \
	"$initsystem" | sed -e "s|/etc/rc.d/rc.otter-user-integration|$tmp/rc.hook|" \
	-e "s|/usr/local/bin/user-integration-resync|$tmp/resync|")"
[ -n "$rc_hook" ] || fail 'missing the Slackware user-integration hook'
sh -c "$rc_hook"
printf '#!/bin/sh\nawk '"'"'/^SigIgn:/ { print $2 }'"'"' /proc/$$/status > "%s"\nps -o sid= -p $$ > "%s"\n' \
	"$tmp/resync.sigign" "$tmp/resync.sid" > "$tmp/resync"
chmod +x "$tmp/resync" "$tmp/rc.hook"
rc_sid="$(sh -c 'ps -o sid= -p $$; "$1" start' sh "$tmp/rc.hook" | tr -d ' ')"
for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "$tmp/resync.sid" ] && break; sleep 0.1; done
loop_sid="$(tr -d ' ' < "$tmp/resync.sid" 2> /dev/null)"
[ -n "$loop_sid" ] || fail 'the Slackware user-integration hook did not start the loop'
[ "$loop_sid" != "$rc_sid" ] || fail "the Slackware user-integration loop shares rc.local's session ($rc_sid)"
# SigIgn is a hex mask; SIGHUP is its lowest bit.
[ $((0x$(cat "$tmp/resync.sigign") & 1)) = 1 ] || fail 'the Slackware user-integration loop does not ignore SIGHUP'
pass "Slackware's user-integration loop outlives rc.M"

# otter stop: each init gets its own shutdown command.
shutdown_fn="$(awk '/^shutdown_initsystem\(\)$/ { c = 1 } c { print } c && /^}$/ { exit }' "$initsystem")"
[ -n "$shutdown_fn" ] || fail 'missing shutdown_initsystem'
mkdir -p "$tmp/shutdown-bin"
# kill is a shell builtin, so a fake in PATH is not enough: shadow it with a
# function, or the test would signal the real PID 1.
no_real_kill='kill() { echo kill "$@"; }
'
for tool in openrc-shutdown runit-init dinitctl telinit; do
	printf '#!/bin/sh\necho %s "$@"\n' "$tool" > "$tmp/shutdown-bin/$tool"
	chmod +x "$tmp/shutdown-bin/$tool"
done
mkfifo "$tmp/init.ctl"
for case in 'openrc-init:openrc-shutdown --poweroff now' 'runit:runit-init 0' \
	'dinit:dinitctl shutdown' 'init:telinit 0' 'systemd:rc=3'; do
	comm="${case%%:*}" want="${case#*:}"
	got="$(PATH="$tmp/shutdown-bin:$PATH" sh -c "$no_real_kill$(printf '%s\n' "$shutdown_fn" |
		sed -e "s|cat /proc/1/comm|echo $comm|" -e "s|/run/openrc/init.ctl|$tmp/init.ctl|g")"'
shutdown_initsystem || echo "rc=$?"')"
	[ "$got" = "$want" ] || fail "shutdown for $comm: got '$got', want '$want'"
done
# A stop in the first seconds of a boot: otter-init is still PID 1, and then
# openrc-init has not opened its control FIFO yet. Each wait ends when the init
# is there, and openrc-shutdown, which exits 0 even without the FIFO, does not
# run without it.
rm -f "$tmp/init.ctl"
printf '#!/bin/sh
[ -p "%s" ] && echo openrc-shutdown "$@" || echo openrc-shutdown without its FIFO
' \
	"$tmp/init.ctl" > "$tmp/shutdown-bin/openrc-shutdown"
midboot_fn="$(printf '%s\n' "$shutdown_fn" | sed -e "s|cat /proc/1/comm|cat $tmp/comm|" \
	-e "s|/run/openrc/init.ctl|$tmp/init.ctl|g" -e 's|sleep 0.1|sleep 0.01|')"
echo otter-init > "$tmp/comm"
(sleep 0.3 && echo runit > "$tmp/comm") &
got="$(PATH="$tmp/shutdown-bin:$PATH" sh -c "$no_real_kill$midboot_fn"'
shutdown_initsystem || echo "rc=$?"')"
wait
[ "$got" = 'runit-init 0' ] || fail "shutdown while otter-init is PID 1: got '$got', want 'runit-init 0'"
echo openrc-init > "$tmp/comm"
(sleep 0.3 && mkfifo "$tmp/init.ctl") &
got="$(PATH="$tmp/shutdown-bin:$PATH" sh -c "$no_real_kill$midboot_fn"'
shutdown_initsystem || echo "rc=$?"')"
wait
[ "$got" = 'openrc-shutdown --poweroff now' ] || fail "shutdown while OpenRC boots: got '$got'"
rm -f "$tmp/init.ctl"
got="$(PATH="$tmp/shutdown-bin:$PATH" sh -c "$no_real_kill$midboot_fn"'
shutdown_initsystem || echo "rc=$?"')"
[ "$got" = 'rc=1' ] || fail "shutdown without openrc-init's FIFO: got '$got', want 'rc=1'"
# Without a control FIFO (rootless Slackware) telinit fails: Slackware's
# runlevel 0 script runs with init's environment, so its halt powers off.
mkdir -p "$tmp/slack-rc"
printf '#!/bin/sh\necho "rc.0 RUNLEVEL=$RUNLEVEL INIT_VERSION=$INIT_VERSION" > "%s"\n' "$tmp/rc0.ran" > "$tmp/slack-rc/rc.0"
chmod +x "$tmp/slack-rc/rc.0"
printf '#!/bin/sh\necho "telinit: /dev/initctl: No such file or directory" >&2\nexit 1\n' > "$tmp/shutdown-bin/telinit"
PATH="$tmp/shutdown-bin:$PATH" sh -c "$no_real_kill$(printf '%s\n' "$shutdown_fn" |
	sed -e 's|cat /proc/1/comm|echo init|' -e "s|/etc/rc.d/rc.0|$tmp/slack-rc/rc.0|g")"'
shutdown_initsystem' || fail 'Slackware shutdown without initctl failed'
for _ in 1 2 3 4 5 6 7 8 9 10; do [ -s "$tmp/rc0.ran" ] && break; sleep 0.2; done
[ "$(cat "$tmp/rc0.ran" 2> /dev/null)" = 'rc.0 RUNLEVEL=0 INIT_VERSION=sysvinit' ] ||
	fail "Slackware rc.0 not run as init would: $(cat "$tmp/rc0.ran" 2> /dev/null)"
rm "$tmp/shutdown-bin/telinit"
got="$(PATH="$tmp/shutdown-bin" /bin/sh -c "$no_real_kill$(printf '%s\n' "$shutdown_fn" | sed "s|cat /proc/1/comm|echo init|")"'
shutdown_initsystem')"
[ "$got" = 'kill -USR2 1' ] || fail "BusyBox init shutdown: $got"
pass 'otter stop asks each init for its own shutdown, also during the boot'

mkdir -p "$tmp/e2e-bin"
cat > "$tmp/e2e-bin/podman" <<'SH'
#!/bin/sh
[ "$1" = ps ] || exit 1
printf '%s\n' otter-test-alpine-existing-restore
SH
cat > "$tmp/e2e-bin/otter" <<'SH'
#!/bin/sh
printf '%s\n' "$*" >> "$E2E_TEST_CALLS"
exit 1
SH
chmod +x "$tmp/e2e-bin/"*
if output="$(PATH="$tmp/e2e-bin:$PATH" E2E_TEST_CALLS="$tmp/e2e-calls" \
    OTTER_E2E_MUTATE=1 OTTER_E2E_ID=existing bash tests/e2e/ci/alpine.sh podman rootless 2>&1)"; then
    fail 'mutating e2e suite accepted an existing test container name'
fi
[[ "$output" == *"test container name otter-test-alpine-existing-restore is already in use"* ]] ||
    fail "unexpected test-name collision result: $output"
[[ ! -e "$tmp/e2e-calls" ]] || fail 'test-name collision called otter before aborting'
pass 'mutating e2e suite preserves an existing test container'

if output="$(bash -c '
    source tests/e2e/ci/common.sh
    E2E_CONTAINER=otter-test-alpine-fixture
    E2E_CLONE="$E2E_CONTAINER-clone"
    fake_engine() { printf "%s\n" "other.example/$E2E_CONTAINER:20261207T012345.123456789"; }
    E2E_ENGINE=(fake_engine)
    E2E_OTTER=(echo unexpected-remove)
    remove_test_clone
' 2>&1)"; then
    fail 'test clone cleanup accepted an unrelated image'
fi
[[ "$output" == *'unexpected private image for test clone'* && "$output" != *unexpected-remove* ]] ||
    fail "unexpected clone cleanup result: $output"
pass 'test clone cleanup refuses an unrelated image'

cat > "$tmp/e2e-bin/docker" <<'SH'
#!/bin/sh
[ "$1" = info ] || exit 1
printf '%s\n' 'name=seccomp,profile=builtin' 'name=cgroupns'
SH
chmod +x "$tmp/e2e-bin/docker"
output="$(PATH="$tmp/e2e-bin:$PATH" E2E_TEST_CALLS="$tmp/e2e-calls" CI='' \
    OTTER_E2E_MUTATE=1 bash tests/e2e/ci/alpine.sh docker rootless 2>&1)"
[[ "$output" == *'SKIP the selected Docker daemon is rootful'* ]] ||
    fail "unexpected Docker mode check result: $output"
[[ ! -e "$tmp/e2e-calls" ]] || fail 'rootless Docker e2e suite used the rootful daemon'
pass 'rootless Docker e2e suite skips a rootful daemon'
# In CI the same daemon fails the job, so it can't pass having tested nothing.
if output="$(PATH="$tmp/e2e-bin:$PATH" E2E_TEST_CALLS="$tmp/e2e-calls" CI=true \
    OTTER_E2E_MUTATE=1 bash tests/e2e/ci/alpine.sh docker rootless 2>&1)"; then
    fail "rootless Docker e2e suite passed in CI on a rootful daemon: $output"
fi
[[ "$output" == *'FAIL the selected Docker daemon is rootful'* ]] ||
    fail "unexpected Docker mode check result in CI: $output"
[[ ! -e "$tmp/e2e-calls" ]] || fail 'rootless Docker e2e suite used the rootful daemon in CI'
pass 'rootless Docker e2e suite fails in CI on a rootful daemon'

# otter-init hold mode: with a hold file for its key, otter-init does nothing
# until SIGTERM and then exits with the code the file carries.
helpers="$ROOT_DIR/internal/insidecontainer/assets/initialization-scripts/helpers"
hold_dir="$tmp/hold"
mkdir -p "$hold_dir"
printf '70\n' > "$hold_dir/podman-box"
sh -c '. "$1/hold.sh"; hold_if_requested "$2" podman-box; echo returned' sh "$helpers" "$hold_dir" > "$tmp/hold.out" 2>&1 &
hold_pid=$!
sleep 0.3
kill -TERM "$hold_pid"
hold_status=0
wait "$hold_pid" || hold_status=$?
[[ "$hold_status" -eq 70 ]] || fail "hold mode exited $hold_status, want 70"
! grep -q returned "$tmp/hold.out" || fail 'hold mode returned instead of waiting'
output="$(sh -c '. "$1/hold.sh"; hold_if_requested "$2" podman-other; echo returned' sh "$helpers" "$hold_dir")"
[[ "$output" == returned ]] || fail "hold mode without a hold file: $output"
output="$(sh -c '. "$1/hold.sh"; hold_if_requested "$2" ""; echo returned' sh "$helpers" "$hold_dir")"
[[ "$output" == returned ]] || fail "hold mode with no key: $output"
pass 'otter-init hold mode waits and keeps the exit code'

# First-run hooks and packages come from the marker files.
marker_dir="$tmp/markers"
mkdir -p "$marker_dir"
printf 'git\nvim\n' > "$marker_dir/extra-packages"
printf 'echo pre' > "$marker_dir/pre-init-hooks"
printf "echo 'post x'" > "$marker_dir/post-init-hooks"
output="$(sh -c '. "$1/markers.sh"; read_first_run_markers "$2"; printf "%s|%s|%s" "$container_additional_packages" "$pre_init_hook" "$init_hook"' sh "$helpers" "$marker_dir")"
[[ "$output" == "git vim|echo pre|echo 'post x'" ]] || fail "first-run markers read as: $output"
output="$(sh -c '. "$1/markers.sh"; read_first_run_markers "$2"; printf "[%s|%s|%s]" "$container_additional_packages" "$pre_init_hook" "$init_hook"' sh "$helpers" "$tmp/no-markers")"
[[ "$output" == "[||]" ]] || fail "missing first-run markers read as: $output"
pass 'otter-init reads first-run hooks and packages from markers'

# A host home outside /home (ostree's /var/home) gets a link to the
# container's home, so host paths under it resolve.
mkdir -p "$tmp/hh/home/u"
sh -c '. "$1/markers.sh"; link_host_home "$2/var/home/u" "$2/home/u"; link_host_home "$2/var/home/u" "$2/home/u"' sh "$helpers" "$tmp/hh"
[[ "$(readlink "$tmp/hh/var/home/u")" == "$tmp/hh/home/u" ]] || fail 'host home link missing'
sh -c '. "$1/markers.sh"; link_host_home "$2/home/u" "$2/home/u"' sh "$helpers" "$tmp/hh"
[[ ! -L "$tmp/hh/home/u" ]] || fail 'host home link made for equal paths'
pass 'otter-init links the host home path to the container home'

# Hooks and packages are no longer otter-init arguments.
output="$(sh -c 'version=x; . "$1/parse_args.sh"; parse_args --pre-init-hooks x' sh "$helpers" 2>&1)" && status=0 || status=$?
[[ "$status" -eq 1 && "$output" == *"Invalid flag '--pre-init-hooks'"* ]] ||
    fail "otter-init still accepts --pre-init-hooks ($status): $output"
output="$(sh -c 'version=x; . "$1/parse_args.sh"; parse_args --hold-key podman-box; printf %s "$hold_key"' sh "$helpers" 2>&1)"
[[ "$output" == podman-box ]] || fail "otter-init --hold-key parsed as: $output"
pass 'otter-init takes --hold-key and no hook or package arguments'

# Home mapping: otter-init's chain of modes on rootless docker and nerdctl.
# otter, mount, umount, chown and setsid are stubs that log their calls.
hm="$tmp/hm"
mkdir -p "$hm/bin"
cat > "$hm/bin/otter" <<'STUB'
#!/bin/sh
printf 'otter %s\n' "$*" >> "$HM_LOG"
case "$2" in
    acl)
        status="${STUB_ACL:-0}"
        [ "$status" -eq 3 ] && echo unsupported >&2
        [ "$status" -ne 0 ] && [ "$status" -ne 3 ] && echo 'acl broke' >&2
        exit "$status"
        ;;
    serve)
        if [ "${STUB_SERVE:-0}" -ne 0 ]; then
            echo 'fuse: device not found, try modprobe fuse' >&2
            exit 1
        fi
        for last; do :; done
        printf '1 1 0:1 / %s rw - fuse.otter otter-home rw\n' "$last" >> "$OTTER_MOUNTINFO"
        ;;
esac
STUB
for tool in mount umount setsid; do
    printf '#!/bin/sh\nprintf "%%s %%s\\n" %s "$*" >> "$HM_LOG"\n[ %s = setsid ] && exec "$@"\nexit 0\n' "$tool" "$tool" > "$hm/bin/$tool"
done
printf '#!/bin/sh\nprintf "chown %%s\\n" "$*" >> "$HM_LOG"\nexit "${STUB_CHOWN:-0}"\n' > "$hm/bin/chown"
chmod +x "$hm/bin/"*
# map_home_case <choice|-> <custom home path|-> [env...]: runs map_home on a
# fresh marker dir and prints "<mapped>|<fallback>".
map_home_case() {
    local choice="$1" custom="$2"
    shift 2
    rm -rf "${hm:?}/m" "${hm:?}/home"
    mkdir -p "$hm/m" "$hm/home"
    : > "$hm/log"
    : > "$hm/mountinfo"
    [[ "$choice" == - ]] || printf '%s\n' "$choice" > "$hm/m/home-mapping"
    if [[ "$custom" != - ]]; then
        : > "$hm/home/.otter-custom-home"
    else
        custom=""
    fi
    env PATH="$hm/bin:$PATH" OTTER_BIN="$hm/bin/otter" OTTER_HOME_RAW="$hm/raw" OTTER_MOUNTINFO="$hm/mountinfo" HM_LOG="$hm/log" "$@" \
        sh -c '. "$1/home_mapping.sh"; map_home "$2" "$3" "$4" 1000 1000 "${UPGRADE:-0}"' sh "$helpers" "$hm/m" "$custom" "$hm/home" \
        > "$hm/stdout"
    # The layer logs beside the raw home, never in the marker folder.
    [[ -z "$(find "$hm/m" -mindepth 1 ! -name 'home-*')" && ! -e "$hm/m/home-layer.log" ]] ||
        fail "map_home left other files in the marker folder: $(ls "$hm/m")"
    printf '%s|%s' "$(cat "$hm/m/home-mapped" 2>/dev/null)" "$(cat "$hm/m/home-fallback" 2>/dev/null)"
}
expect_map() { # expect_map <want> <choice> <custom> [env...]
    local want="$1" got
    shift
    got="$(map_home_case "$@")"
    [[ "$got" == "$want" ]] || fail "map_home $*: got '$got', want '$want'; calls: $(tr '\n' ';' < "$hm/log")"
}
no_acl='acl: the filesystem has no POSIX ACLs'
no_fuse='fuse: fuse: device not found, try modprobe fuse'
expect_map 'acl|' auto /host/h
expect_map "fuse|$no_acl" auto /host/h STUB_ACL=3
expect_map "chown|$no_acl; $no_fuse" auto /host/h STUB_ACL=3 STUB_SERVE=1
expect_map 'acl|' acl /host/h
expect_map 'fuse|' fuse /host/h
expect_map "acl|$no_fuse" fuse /host/h STUB_SERVE=1
expect_map "chown|$no_fuse; acl: acl broke" fuse /host/h STUB_SERVE=1 STUB_ACL=1
expect_map 'chown|' chown /host/h
grep -q '^otter' "$hm/log" && fail "the chown choice ran otter: $(cat "$hm/log")"
grep -q '^chown -R 1000:1000 '"$hm/home"'$' "$hm/log" || fail "the chown choice ran no chown -R: $(cat "$hm/log")"
# The ownership marker stays yours (container root), so --rm-home can read it.
grep -q '^chown -h 0:0 '"$hm/home"'/.otter-custom-home$' "$hm/log" ||
    fail "the chown choice gave away the ownership marker: $(cat "$hm/log")"
expect_map 'none|' - /host/h
[[ -s "$hm/log" ]] && fail "no choice still ran: $(cat "$hm/log")"
pass 'otter-init home mapping follows the chain for a custom home'

for choice in auto acl fuse chown; do
    expect_map 'fuse|' "$choice" -
    grep -Eq '^otter home-map acl|^chown' "$hm/log" && fail "a shared home got ACLs or chown ($choice): $(cat "$hm/log")"
    expect_map "none|$no_fuse" "$choice" - STUB_SERVE=1
done
pass 'otter-init home mapping never gives a shared home ACLs or chown'

expect_map 'fuse|' fuse /host/h
grep -q "^mount --bind $hm/home $hm/raw\$" "$hm/log" || fail "fuse mode did not bind the raw home: $(cat "$hm/log")"
grep -q "^otter home-map serve --uid 1000 --gid 1000 $hm/raw $hm/home\$" "$hm/log" ||
    fail "fuse mode served the wrong paths: $(cat "$hm/log")"
[[ "$(cat "$hm/m/home-layer")" == "$hm/home" ]] || fail 'fuse mode did not record the layer'
expect_map "acl|$no_fuse" fuse /host/h STUB_SERVE=1
grep -q "^umount $hm/raw\$" "$hm/log" || fail "a failed layer left the raw bind: $(cat "$hm/log")"
[[ -e "$hm/m/home-layer" ]] && fail 'a failed layer was recorded'
pass 'otter-init fuse mode binds, serves and cleans up'

# Upgrade re-runs otter-init in the running container: nothing is redone.
rm -rf "$hm/m" && mkdir -p "$hm/m" && : > "$hm/log"
printf 'fuse\n' > "$hm/m/home-mapping"
printf 'fuse\n' > "$hm/m/home-mapped"
printf '%s\n' "$hm/home" > "$hm/m/home-layer"
env PATH="$hm/bin:$PATH" OTTER_BIN="$hm/bin/otter" HM_LOG="$hm/log" \
    sh -c '. "$1/home_mapping.sh"; map_home "$2" "" "$3" 1000 1000 1' sh "$helpers" "$hm/m" "$hm/home"
[[ -s "$hm/log" ]] && fail "upgrade redid the mapping: $(cat "$hm/log")"
[[ "$(cat "$hm/m/home-mapped")|$(cat "$hm/m/home-layer")" == "fuse|$hm/home" ]] ||
    fail 'upgrade changed the mapping markers'
pass 'otter-init upgrade leaves the home mapping alone'

# The recursive ACL pass runs once per custom home path.
acl_recursive() { # acl_recursive <home-acl content|-> <custom home>
    rm -rf "$hm/m" && mkdir -p "$hm/m" "$hm/home" && : > "$hm/log"
    printf 'acl\n' > "$hm/m/home-mapping"
    [[ "$1" == - ]] || printf '%s\n' "$1" > "$hm/m/home-acl"
    env PATH="$hm/bin:$PATH" OTTER_BIN="$hm/bin/otter" HM_LOG="$hm/log" \
        sh -c '. "$1/home_mapping.sh"; map_home "$2" "$3" "$4" 1000 1000 0' sh "$helpers" "$hm/m" "$2" "$hm/home"
    grep -c -- '--recursive' "$hm/log" || :
}
[[ "$(acl_recursive - /new)" == 1 ]] || fail 'a new home got no recursive ACL pass'
[[ "$(cat "$hm/m/home-acl")" == /new ]] || fail 'the recursive pass was not recorded'
[[ "$(acl_recursive /old /new)" == 1 ]] || fail 'a re-pointed home got no recursive ACL pass'
[[ "$(acl_recursive /new /new)" == 0 ]] || fail 'the same home got a second recursive ACL pass'
pass 'otter-init runs the recursive ACL pass once per home'

# Seeding gives only what otter-init created the home folder's owner, and
# in ACL mode grants it to the container user.
rm -rf "${hm:?}/home" && mkdir -p "$hm/home/.config" && : > "$hm/log"
: > "$hm/home/keep"
before="$(sh -c '. "$1/home_mapping.sh"; home_entries "$2"' sh "$helpers" "$hm/home")"
mkdir "$hm/home/Documents"
: > "$hm/home/.config/user-dirs.dirs"
env PATH="$hm/bin:$PATH" OTTER_BIN="$hm/bin/otter" HM_LOG="$hm/log" \
    sh -c '. "$1/home_mapping.sh"; share_new_entries "$2" "$3" 0:0 1000 1000 acl' sh "$helpers" "$hm/home" "$before"
grep -q "^chown -h 0:0 $hm/home/Documents\$" "$hm/log" || fail "a new folder was not given the owner: $(cat "$hm/log")"
grep -q "^chown -h 0:0 $hm/home/.config/user-dirs.dirs\$" "$hm/log" || fail "user-dirs.dirs was not given the owner"
grep -Eq "keep|chown -h 0:0 $hm/home/.config\$|chown -h 0:0 $hm/home\$|-R" "$hm/log" &&
    fail "seeding touched what it didn't create: $(cat "$hm/log")"
grep -q "^otter home-map acl --uid 1000 --gid 1000 --recursive $hm/home/Documents\$" "$hm/log" ||
    fail "ACL mode did not grant a seeded entry: $(cat "$hm/log")"
: > "$hm/log"
env PATH="$hm/bin:$PATH" OTTER_BIN="$hm/bin/otter" HM_LOG="$hm/log" \
    sh -c '. "$1/home_mapping.sh"; share_new_entry "$2/keep" 1000:1000 1000 1000 none' sh "$helpers" "$hm/home"
[[ "$(cat "$hm/log")" == "chown -h 1000:1000 $hm/home/keep" ]] || fail "share_new_entry outside ACL mode: $(cat "$hm/log")"
# Skel folders: every folder seeding creates is shared, not only the last.
rm -rf "${hm:?}/home" && mkdir -p "$hm/home/.config" && : > "$hm/log"
env PATH="$hm/bin:$PATH" OTTER_BIN="$hm/bin/otter" HM_LOG="$hm/log" \
    sh -c '. "$1/home_mapping.sh"; seed_home_dir "$2" /.config/a/b 0:0 1000 1000 none' sh "$helpers" "$hm/home"
[[ -d "$hm/home/.config/a/b" ]] || fail 'seed_home_dir did not create the folders'
[[ "$(tr '\n' ';' < "$hm/log")" == "chown -h 0:0 $hm/home/.config/a;chown -h 0:0 $hm/home/.config/a/b;" ]] ||
    fail "seed_home_dir shared the wrong folders: $(cat "$hm/log")"
pass 'otter-init seeding gives only new entries the home folder owner'

# No takeover is left: the only recursive chown is the chown mode itself.
init_asset="$ROOT_DIR/internal/insidecontainer/assets/otter-init"
grep -n 'chown -R' "$init_asset" && fail 'otter-init still takes over the home with chown -R'
grep -q 'map_home /usr/lib/otter/markers "$(cat /usr/lib/otter/container.custom-home 2> /dev/null || :)" "${container_user_home}"' "$init_asset" ||
    fail 'otter-init does not map the home with its custom home'
pass 'otter-init has no chown -R takeover'

# Every image and every setup script's base list installs an ACL package
# (getfacl/setfacl) and FUSE 3, in length order, with each distro's names.
python3 - "$ROOT_DIR" <<'PY' || fail 'acl and fuse3 are missing from a package list'
import pathlib
import re
import sys

root = pathlib.Path(sys.argv[1])
images = root.parent / "images"
scripts = root / "internal/insidecontainer/assets/initialization-scripts"
token = re.compile(r"^[A-Za-z0-9@+._/:-]+$")


def item(line):
    return line.strip().removesuffix("\\").strip()


def check(path, name):
    lines = path.read_text(encoding="utf-8").splitlines()
    found = [i for i, line in enumerate(lines) if item(line) == name]
    if not found:
        sys.exit(f"{path.name} does not install {name}")
    for i in found:
        before, after = item(lines[i - 1]), item(lines[i + 1])
        if token.match(before) and len(before) > len(name):
            sys.exit(f"{path.name}: {name} comes after the longer {before}")
        if token.match(after) and len(after) < len(name):
            sys.exit(f"{path.name}: {name} comes before the shorter {after}")


names = {"chimera": ("acl", "fuse"), "void": ("acl-progs", "fuse3"), "gentoo": ("sys-apps/acl", "sys-fs/fuse")}
for containerfile in sorted(images.glob("*.Containerfile")):
    for name in names.get(containerfile.name.split(".")[0], ("acl", "fuse3")):
        check(containerfile, name)
setup = {"xbps": ("acl-progs", "fuse3"), "emerge": ("sys-apps/acl", "sys-fs/fuse")}
for manager in ("apk", "apt", "dnf", "emerge", "pacman", "slackpkg", "xbps", "zypper"):
    for name in setup.get(manager, ("acl", "fuse3")):
        check(scripts / f"setup_{manager}.sh", name)
check(scripts / "setup_apk.sh", "fuse")  # chimera's FUSE 3
PY
pass 'every image and setup script installs acl and fuse3 in length order'

# All six manager modes are supported: the e2e flow skips none of them.
if grep -n "rootless is not supported" tests/e2e/ci/common.sh tests/README.md; then
    fail 'the e2e flow skips a supported manager mode'
fi
pass 'the e2e flow runs every manager mode'

# home-map runs the otter binary docker and nerdctl mount for it; the
# container's /usr/bin/otter is the command wrapper, which has no home-map.
hm_helper=internal/insidecontainer/assets/initialization-scripts/helpers/home_mapping.sh
if grep -n '/usr/bin/otter' "$hm_helper" ||
    [[ "$(grep -c 'OTTER_BIN:-/usr/libexec/otter-helper}' "$hm_helper")" -ne 2 ]]; then
    fail 'home mapping does not run the mounted otter binary'
fi
pass 'home mapping runs the mounted otter binary'

# CI runs rootless nerdctl beside rootful for every distro, sets it up, and
# runs the home mapping checks on it.
python3 - "$ROOT_DIR/../.github/workflows" <<'PY' || fail 'CI does not run rootless nerdctl'
import pathlib
import re
import sys

for name in (".tests.x64.yml", ".tests.arm.yml"):
    text = (pathlib.Path(sys.argv[1]) / name).read_text(encoding="utf-8")
    rows = re.findall(r"distro: (\w+),\s+runtime: (\w+),\s+mode: (\w+)", text)
    rootful = {d for d, r, m in rows if r == "nerdctl" and m == "rootful"}
    rootless = {d for d, r, m in rows if r == "nerdctl" and m == "rootless"}
    if not rootful or rootful != rootless:
        sys.exit(f"{name}: rootless nerdctl is missing for {sorted(rootful - rootless)}")
    rootless_docker = {d for d, r, m in rows if r == "docker" and m == "rootless"}
    if not rootless_docker:
        sys.exit(f"{name}: no rootless docker jobs")
    for needle in ("containerd-rootless-setuptool.sh install", "get.docker.com/rootless",
                   "DOCKER_HOST=unix://", "matrix.runtime != 'podman' && matrix.mode == 'rootless'",
                   "home_mapping.sh ${{ matrix.runtime }} rootless",
                   "clone.sh ${{ matrix.runtime }} ${{ matrix.mode }}",
                   "modify.sh ${{ matrix.runtime }} ${{ matrix.mode }}",
                   "ephemeral.sh ${{ matrix.runtime }} ${{ matrix.mode }}"):
        if needle not in text:
            sys.exit(f"{name}: no {needle}")
PY
pass 'CI runs real rootless docker and nerdctl, with the home mapping, clone, modify and ephemeral checks'

# Nothing big lives in /usr/lib/otter: otter reads markers by copying that
# whole folder out of the container, so the raw home and the otter binary
# stay elsewhere.
if grep -n 'home-raw' "$hm_helper" | grep -v 'OTTER_HOME_RAW:-/var/lib/otter/home-raw}' | grep -q '_mh_dir'; then
    fail 'the raw home is under the marker folder'
fi
grep -q 'OTTER_HOME_RAW:-/var/lib/otter/home-raw}' "$hm_helper" || fail 'the raw home is not at /var/lib/otter/home-raw'
pass 'the raw home and the otter binary stay out of the marker folder'

# What otter reads back lives in /usr/lib/otter/markers, never beside the
# scripts and helpers in /usr/lib/otter: otter copies the folder out whole.
if grep -rnE '/usr/lib/otter/container\.(platform|volumes|oci-image|extra-packages|pre-init-hooks|post-init-hooks|additional-flags|home-mapping|home-mapped|home-fallback|home-layer|home-acl|bootstrapped)\b' \
    "$ROOT_DIR/internal/insidecontainer/assets" "$ROOT_DIR/pkg" "$ROOT_DIR/../images"; then
    fail 'a marker otter reads is outside /usr/lib/otter/markers'
fi
pass 'markers otter reads stay in /usr/lib/otter/markers'

# In CI an e2e that can't run fails: a job never passes having tested nothing.
for script in common.sh foundation.sh home_mapping.sh clone.sh modify.sh ephemeral.sh; do
    grep -q 'skip .*is not installed\|skip .*Docker daemon is rootful' "$ROOT_DIR/tests/e2e/ci/$script" &&
        fail "$script skips, instead of failing in CI, when its engine is missing"
done
grep -q 'if is_truthy "${CI:-}"; then' "$ROOT_DIR/tests/e2e/ci/common.sh" || fail 'unavailable does not fail in CI'
pass 'e2e jobs fail in CI when they cannot run'

printf 'all script regression checks passed\n'
