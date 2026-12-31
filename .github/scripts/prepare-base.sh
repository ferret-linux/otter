#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: prepare-base.sh <image>
# Readies an image build's base: pulls it if it is missing, then checks podman
# can build on it. Some bases (BlackArch's) ship an OCI manifest with Docker
# layer types, which podman pulls and runs but refuses to build on ("unsupported
# MIME type for compression"). Such a base is flattened into one clean layer
# under the same name, keeping its config, so the build uses it unchanged. Once
# upstream fixes its manifest the check passes and nothing is flattened.

set -euo pipefail

image="$1"
probe=localhost/otter-base-probe

# can_build fails, printing podman's error, if podman can't build on the base.
can_build() {
	local out
	if out="$(printf 'FROM %s\n' "$image" | podman build --pull=never -q -t "$probe" -f - "$context" 2>&1)"; then
		podman rmi -f "$probe" >/dev/null
		return 0
	fi
	printf '%s\n' "$out"
	return 1
}

context="$(mktemp -d)"
trap 'rm -rf "$context"' EXIT

podman image exists "$image" || podman pull "$image"

if err="$(can_build)"; then
	exit 0
fi
if [[ "$err" != *'unsupported MIME type for compression'* ]]; then
	printf 'ERROR: cannot build on %s:\n%s\n' "$image" "$err" >&2
	exit 1
fi

echo "Base image $image has layer types podman can't build on; flattening it"
changes=()
while IFS= read -r -d '' change; do
	changes+=(--change "$change")
done < <(podman image inspect --format '{{json .Config}}' "$image" | jq -j '
	((.Env // [])[] | "ENV \(sub("=.*"; ""))=\(sub("^[^=]*="; "") | @json)\u0000"),
	((.Labels // {}) | to_entries[] | "LABEL \(.key | @json)=\(.value | @json)\u0000"),
	(if .Entrypoint then "ENTRYPOINT \(.Entrypoint | @json)\u0000" else empty end),
	(if .Cmd then "CMD \(.Cmd | @json)\u0000" else empty end),
	(if (.WorkingDir // "") != "" then "WORKDIR \(.WorkingDir)\u0000" else empty end),
	(if (.User // "") != "" then "USER \(.User)\u0000" else empty end),
	(if (.StopSignal // "") != "" then "STOPSIGNAL \(.StopSignal)\u0000" else empty end),
	((.ExposedPorts // {}) | keys[] | "EXPOSE \(.)\u0000"),
	((.Volumes // {}) | keys[] | "VOLUME \(.)\u0000")')

container="$(podman create "$image" true)"
trap 'podman rm -f "$container" >/dev/null; rm -rf "$context"' EXIT
podman export "$container" | podman import -q "${changes[@]}" - "$image" >/dev/null

if ! err="$(can_build)"; then
	printf 'ERROR: cannot build on %s even flattened:\n%s\n' "$image" "$err" >&2
	exit 1
fi
echo "Flattened $image"
