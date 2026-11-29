#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250,SC2292 # matches the repository's shell style
# SPDX-License-Identifier: GPL-3.0-only
#
# Regression checks for release-version validation and the pipefail-guarded
# fallbacks in otter-init. No root, network or container manager is needed.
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

printf 'all script regression checks passed\n'
