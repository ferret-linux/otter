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
printf 'LC_ALL=C\n' > "$tmp/locale.conf"

# Run each extracted real code fragment in its own bash process: errexit is
# suppressed inside a subshell that is the left operand of `||`, which would
# make a strict-mode regression look like a passing test.
for source in /run/host/etc/locale.conf /run/host/etc/default/locale; do
    expr="$(grep -F "$source" "$init" | grep -F 'HOST_LOCALE=$(' | head -1 || :)"
    [ -n "$expr" ] || fail "missing HOST_LOCALE fallback for $source"
    expr="${expr//$source/$tmp/locale.conf}"
    probe="$tmp/locale-probe.sh"
    {
        printf '%s\n' '#!/usr/bin/env bash' 'set -euo pipefail'
        printf '%s\n' 'HOST_LOCALE=unset'
        printf '%s\n' "$expr"
        printf '%s\n' "[ -z \"\$HOST_LOCALE\" ]"
    } > "$probe"
    if ! bash "$probe" >/dev/null 2>&1; then
        fail "HOST_LOCALE fallback aborts under pipefail ($source)"
    fi
done
pass 'HOST_LOCALE fallback survives pipefail'

# A noisy `su --version` must not make grep -q die of SIGPIPE: under pipefail
# that false positive would install the wrapper on modern util-linux releases.
su_expr="$(awk '
    /^if \[ ! -e \/usr\/local\/bin\/su \]/ { capture=1 }
    capture { print }
    capture && /^\}; then$/ { exit }
' "$init")"
[ -n "$su_expr" ] || fail 'missing su --pty version check'
su_expr="${su_expr//\/usr\/local\/bin\/su/$tmp/no-su-wrapper}"

probe="$tmp/su-probe.sh"
cat > "$probe" <<EOF
#!/usr/bin/env bash
set -euo pipefail
su() { printf 'su from util-linux 2.40.1\n'; for i in \$(seq 1 50000); do printf 'noise\n'; done; }
cp() { :; }
chmod() { :; }
su_version="\$(su --version 2>/dev/null || :)"
RESULT=NO_WRAPPER
$su_expr
    RESULT=WRAPPER
fi
printf 'RESULT=%s\n' "\$RESULT"
EOF
output="$(bash "$probe" 2>&1 || :)"
case "$output" in
    *NO_WRAPPER*) pass 'modern su skips the --pty wrapper under pipefail' ;;
    *) fail "su version check regressed under pipefail: $output" ;;
esac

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

printf 'all script regression checks passed\n'
