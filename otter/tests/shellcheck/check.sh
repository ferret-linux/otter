#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2250 # matches the existing scripts' unbraced variable style
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: bash tests/shellcheck/check.sh
# Lint every shell script shipped by otter plus the repository's shared
# image scripts and all test scripts. Running from the module root picks up
# the same .shellcheckrc as CI; only SC2016 literal-expression advisories
# are excluded, so style regressions are gated locally too.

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
    ../.github/scripts/*.sh
    ../images/scripts/*.sh
    internal/insidecontainer/assets/otter-init
    internal/insidecontainer/assets/otter-export
    internal/insidecontainer/assets/otter-host-exec
    internal/insidecontainer/assets/initialization-scripts/*.sh
    internal/insidecontainer/assets/initialization-scripts/helpers/*.sh
    internal/insidecontainer/assets/initialization-scripts/configs/*.sh
    tests/golang/check.sh
    tests/scripts/check.sh
    tests/shellcheck/check.sh
    tests/e2e/ci/*.sh
    tests/e2e/cli/check.sh
    tests/e2e/backup/check.sh
    tests/e2e/images/check.sh
    tests/holt/check.sh
)

for file in "${FILES[@]}"; do
    [[ -f "$file" ]] || fail "missing shell script: $file"
done

printf '  $ shellcheck --exclude=SC2016 %d files\n' "${#FILES[@]}"
if shellcheck --exclude=SC2016 "${FILES[@]}"; then
    pass "shellcheck (${#FILES[@]} files)"
else
    fail 'shellcheck'
fi
