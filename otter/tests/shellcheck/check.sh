#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: bash tests/shellcheck/check.sh
# Lint every shell script shipped by otter plus the repository's shared
# image scripts. --rcfile=/dev/null matches the repository-root CI invocation
# so optional checks do not differ based on the caller's working directory;
# info-level advisories are reported by CI but do not gate this local suite.

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

pass() { printf 'ok   %s\n' "$1"; }
skip() { printf 'SKIP %s\n' "$1"; }
fail() {
    printf 'FAIL %s\n' "$1" >&2
    exit 1
}

if ! command -v shellcheck >/dev/null 2>&1; then
    skip 'shellcheck is not installed; install it from https://www.shellcheck.net/'
    exit 0
fi

FILES=(
    internal/insidecontainer/assets/otter-init
    internal/insidecontainer/assets/otter-export
    internal/insidecontainer/assets/otter-host-exec
    ../images/scripts/setup-common.sh
    ../images/scripts/pkg-validator.sh
    tests/golang/check.sh
    tests/scripts/check.sh
    tests/shellcheck/check.sh
    tests/e2e/ci/common.sh
    tests/e2e/ci/alpine.sh
    tests/e2e/ci/arch.sh
    tests/e2e/ci/fedora.sh
    tests/e2e/ci/gentoo.sh
    tests/e2e/ci/rocky.sh
    tests/e2e/ci/tumbleweed.sh
    tests/e2e/ci/ubuntu.sh
    tests/e2e/ci/void.sh
    tests/e2e/cli/check.sh
    tests/e2e/images/check.sh
)

for file in "${FILES[@]}"; do
    [[ -f "$file" ]] || fail "missing shell script: $file"
done

printf '  $ shellcheck --severity=warning %d files\n' "${#FILES[@]}"
if shellcheck --rcfile=/dev/null --severity=warning "${FILES[@]}"; then
    pass "shellcheck (${#FILES[@]} files)"
else
    fail 'shellcheck'
fi
