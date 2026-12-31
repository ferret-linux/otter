#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: ./install-host-spawn.sh
# Downloads the pinned 1player/host-spawn release (static binary,
# amd64/arm64 only) and installs it to /usr/bin/host-spawn.
# Fails the build if the arch is unsupported or the download does not
# succeed. The pinned SHA-256 for the release asset is verified before install.

set -eu

HOST_SPAWN_VERSION="v1.6.2"

arch="$(uname -m)"
# Keep these release digests in sync with otter-host-exec.
case "${arch}" in
    x86_64) sha256="077bc09a087292447ba17cfe2156a93f71bf56c4c6be8e38d3abe65c1240f34c" ;;
    aarch64) sha256="8b30215b0b6b66c8c34a3e22d372dd39020295cd0904608bc2c5f5ecff829e5f" ;;
    *) echo "ERROR: unsupported architecture for host-spawn: ${arch}" >&2; exit 1 ;;
esac

url="https://github.com/1player/host-spawn/releases/download/${HOST_SPAWN_VERSION}/host-spawn-${arch}"

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

curl -fsSL -o "${tmp}/host-spawn" "${url}"
printf '%s  %s\n' "${sha256}" "${tmp}/host-spawn" | sha256sum -c -

install -m 0755 "${tmp}/host-spawn" /usr/bin/host-spawn
