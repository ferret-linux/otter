#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors
#
# Usage: github-api.sh <url> [curl options...]
# Fetches a GitHub API URL to stdout. GitHub limits anonymous API calls by
# address, which shared CI runners use up, so a build passes its token as
# the github_token secret; without it the call goes out anonymously, as a
# local build's does. The token goes to curl in a header file, never on
# its command line.

set -eu

url="$1"
shift

token_file=/run/secrets/github_token
if [ -s "${token_file}" ]; then
	headers="$(mktemp)"
	trap 'rm -f "${headers}"' EXIT
	printf 'Authorization: Bearer %s\n' "$(cat "${token_file}")" > "${headers}"
	curl -fsSL --retry 3 -H 'Accept: application/vnd.github+json' -H "@${headers}" "$@" "${url}"
else
	curl -fsSL --retry 3 -H 'Accept: application/vnd.github+json' "$@" "${url}"
fi
