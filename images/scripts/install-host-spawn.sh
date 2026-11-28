#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: ./install-host-spawn.sh
# Downloads the pinned 1player/host-spawn release (static binary,
# amd64/arm64 only) and installs it to /usr/bin/host-spawn.
# Fails the build if the arch is unsupported or the download does not
# succeed. The release's per-asset GitHub API digest is verified before install
# because upstream does not publish a checksum file.

set -eu

HOST_SPAWN_VERSION="v1.6.2"

verify_release_asset()
{
	release_json="$1"
	asset="$2"
	file="$3"

	expected="$(grep -A 40 "\"name\": \"${asset}\"" "${release_json}" \
		| sed -n 's/.*"digest": "sha256:\([0-9a-f]\{64\}\)".*/\1/p' \
		| head -n1)"
	case "${expected}" in
		'' | *[!0-9a-f]*)
			echo "ERROR: no valid sha256 digest found for ${asset}" >&2
			exit 1
			;;
	esac
	[ "${#expected}" -eq 64 ] || {
		echo "ERROR: no valid sha256 digest found for ${asset}" >&2
		exit 1
	}

	actual="$(sha256sum "${file}" | cut -d ' ' -f1)"
	if [ "${actual}" != "${expected}" ]; then
		echo "ERROR: sha256 mismatch for ${asset}" >&2
		exit 1
	fi
}

case "$(uname -m)" in
    x86_64) arch="x86_64" ;;
    aarch64) arch="aarch64" ;;
    *) echo "ERROR: unsupported architecture for host-spawn: $(uname -m)" >&2; exit 1 ;;
esac

url="https://github.com/1player/host-spawn/releases/download/${HOST_SPAWN_VERSION}/host-spawn-${arch}"

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

curl -fsSL -H 'Accept: application/vnd.github+json' \
    -o "${tmp}/release.json" \
    "https://api.github.com/repos/1player/host-spawn/releases/tags/${HOST_SPAWN_VERSION}"
curl -fsSL -o "${tmp}/host-spawn" "${url}"
verify_release_asset "${tmp}/release.json" "host-spawn-${arch}" "${tmp}/host-spawn"

install -m 0755 "${tmp}/host-spawn" /usr/bin/host-spawn
