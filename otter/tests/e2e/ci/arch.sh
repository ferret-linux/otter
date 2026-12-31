#!/usr/bin/env bash
# shellcheck shell=bash
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: ./arch.sh <runtime> <mode>
#   runtime: podman | docker | nerdctl
#   mode:    rootless | rootful

set -euo pipefail

# shellcheck source=tests/e2e/ci/common.sh
source "$(dirname "${BASH_SOURCE[0]}")/common.sh"

if [[ "$(uname -m)" == "aarch64" ]]; then
    export OTTER_E2E_SKIP_REASON='arch is not supported on arm64'
fi

run_distro_e2e arch arch "$@"
