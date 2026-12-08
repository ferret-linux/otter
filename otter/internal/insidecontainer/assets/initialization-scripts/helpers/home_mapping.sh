#!/bin/sh
# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/ferret-linux/otter
# Copyright (C) 2026 otter contributors

# Home mapping on rootless docker and nerdctl, where the container user is
# one of the host user's sub-UIDs and the host user is container root. otter
# records the choice (auto, acl, fuse or chown) in container.home-mapping;
# without that file the engine maps users itself and nothing is done.
#
# Each boot tries modes in order until one works, and never fails the boot:
#   custom home: auto/acl: acl, fuse, chown; fuse: fuse, acl, chown;
#                chown: chown
#   shared home: fuse only; ACLs and chown never touch your real home.
# It writes the mode used to container.home-mapped (acl, fuse, chown or
# none) and, after a fallback, why to container.home-fallback.
#
# The ACL and FUSE work is done by the otter binary that docker and nerdctl
# mount at /usr/libexec/otter-home-map; the container's own otter command is
# the in-container wrapper. Neither the binary nor the raw home may live in
# /usr/lib/otter: otter reads markers by copying that whole folder out.

# map_home_mounted <mountpoint>: whether a FUSE file system is mounted there.
map_home_mounted()
{
	awk -v m="$1" '{
		for (i = 7; i <= NF; i++) {
			if ($i == "-") {
				if ($5 == m && $(i + 1) ~ /^fuse/) found = 1
				break
			}
		}
	} END { exit !found }' "${OTTER_MOUNTINFO:-/proc/self/mountinfo}"
}

# map_home_acl: ACL entries for the container user on the custom home. The
# recursive pass over existing content runs once per home path.
map_home_acl()
{
	_mha_path="$(cat "${_mh_dir}/container.custom-home")"
	_mha_recursive=""
	if [ "$(cat "${_mh_dir}/container.home-acl" 2> /dev/null || :)" != "${_mha_path}" ]; then
		_mha_recursive=1
	fi
	if [ -n "${_mha_recursive}" ]; then
		_mha_out="$("${_mh_otter}" home-map acl --uid "${_mh_uid}" --gid "${_mh_gid}" --recursive "${_mh_home}" 2>&1)" &&
			_mha_status=0 || _mha_status=$?
	else
		_mha_out="$("${_mh_otter}" home-map acl --uid "${_mh_uid}" --gid "${_mh_gid}" "${_mh_home}" 2>&1)" &&
			_mha_status=0 || _mha_status=$?
	fi
	if [ "${_mha_status}" -eq 0 ]; then
		printf '%s\n' "${_mha_path}" > "${_mh_dir}/container.home-acl"
		if [ -n "${_mha_out}" ]; then
			printf 'otter: home ACLs: %s\n' "${_mha_out}"
		fi
		return 0
	fi
	if [ "${_mha_status}" -eq 3 ]; then
		_mh_reason="acl: the filesystem has no POSIX ACLs"
	else
		_mh_reason="acl: $(printf '%s\n' "${_mha_out}" | head -n 1)"
	fi
	return 1
}

# map_home_fuse: bind the home to the raw home (/var/lib/otter/home-raw, a
# path no init system mounts over), then serve the mapping layer over the
# home. The layer runs in its own session so it outlives otter-init.
map_home_fuse()
{
	_mhf_raw="${OTTER_HOME_RAW:-/var/lib/otter/home-raw}"
	_mhf_log="${_mh_dir}/home-layer.log"
	mkdir -p "${_mhf_raw}" || :
	if ! _mhf_out="$(mount --bind "${_mh_home}" "${_mhf_raw}" 2>&1)"; then
		_mh_reason="fuse: $(printf '%s\n' "${_mhf_out}" | head -n 1)"
		return 1
	fi
	if command -v setsid > /dev/null 2>&1; then
		NO_COLOR=1 setsid "${_mh_otter}" home-map serve --uid "${_mh_uid}" --gid "${_mh_gid}" \
			"${_mhf_raw}" "${_mh_home}" < /dev/null > "${_mhf_log}" 2>&1 &
	else
		NO_COLOR=1 "${_mh_otter}" home-map serve --uid "${_mh_uid}" --gid "${_mh_gid}" \
			"${_mhf_raw}" "${_mh_home}" < /dev/null > "${_mhf_log}" 2>&1 &
	fi
	_mhf_pid=$!
	# Wait up to about 10 seconds for the layer.
	_mhf_waited=0
	while [ "${_mhf_waited}" -lt 100 ]; do
		if map_home_mounted "${_mh_home}"; then
			printf '%s\n' "${_mh_home}" > "${_mh_dir}/container.home-layer"
			return 0
		fi
		if ! kill -0 "${_mhf_pid}" 2> /dev/null; then
			break
		fi
		if sleep 0.1 2> /dev/null; then
			_mhf_waited=$((_mhf_waited + 1))
		else
			sleep 1
			_mhf_waited=$((_mhf_waited + 10))
		fi
	done
	if map_home_mounted "${_mh_home}"; then
		printf '%s\n' "${_mh_home}" > "${_mh_dir}/container.home-layer"
		return 0
	fi
	kill "${_mhf_pid}" 2> /dev/null || :
	umount "${_mhf_raw}" 2> /dev/null || :
	_mhf_err="$(head -n 1 "${_mhf_log}" 2> /dev/null || :)"
	_mh_reason="fuse: ${_mhf_err:-the home layer did not start}"
	return 1
}

# map_home_chown: give the custom home to the container user, as before
# home mapping existed. Native speed; the home becomes the container's. The
# ownership marker otter create wrote stays yours (container root), so
# otter remove --rm-home can still read it.
map_home_chown()
{
	if _mhc_out="$(chown -R "${_mh_uid}:${_mh_gid}" "${_mh_home}" 2>&1)"; then
		if [ -e "${_mh_home}/.otter-custom-home" ]; then
			chown -h 0:0 "${_mh_home}/.otter-custom-home" || :
		fi
		return 0
	fi
	_mh_reason="chown: $(printf '%s\n' "${_mhc_out}" | head -n 1)"
	return 1
}

# map_home <marker_dir> <home> <uid> <gid> <upgrade>
# Shares the home with the container user (uid, gid) as chosen in
# <marker_dir>/container.home-mapping. With <upgrade> non-zero (otter upgrade
# re-running otter-init in a running container) it does nothing: the mapping
# of this boot stays in place.
map_home()
{
	_mh_dir="$1"
	_mh_home="$2"
	_mh_uid="$3"
	_mh_gid="$4"
	_mh_otter="${OTTER_BIN:-/usr/libexec/otter-home-map}"
	if [ "${5:-0}" -ne 0 ]; then
		return 0
	fi
	rm -f "${_mh_dir}/container.home-fallback" "${_mh_dir}/container.home-layer"
	if [ ! -s "${_mh_dir}/container.home-mapping" ]; then
		printf 'none\n' > "${_mh_dir}/container.home-mapped"
		return 0
	fi
	_mh_choice="$(cat "${_mh_dir}/container.home-mapping")"
	if [ -s "${_mh_dir}/container.custom-home" ]; then
		case "${_mh_choice}" in
			fuse) _mh_chain="fuse acl chown" ;;
			chown) _mh_chain="chown" ;;
			*) _mh_chain="acl fuse chown" ;;
		esac
	else
		_mh_chain="fuse"
	fi
	_mh_reasons=""
	for _mh_mode in ${_mh_chain}; do
		_mh_reason=""
		if "map_home_${_mh_mode}"; then
			printf '%s\n' "${_mh_mode}" > "${_mh_dir}/container.home-mapped"
			if [ -n "${_mh_reasons}" ]; then
				printf '%s\n' "${_mh_reasons}" > "${_mh_dir}/container.home-fallback"
				printf 'otter: home mapping: using %s (%s)\n' "${_mh_mode}" "${_mh_reasons}"
			fi
			return 0
		fi
		_mh_reasons="${_mh_reasons:+${_mh_reasons}; }${_mh_reason}"
	done
	printf 'none\n' > "${_mh_dir}/container.home-mapped"
	printf '%s\n' "${_mh_reasons}" > "${_mh_dir}/container.home-fallback"
	printf 'otter: home mapping: none worked (%s)\n' "${_mh_reasons}"
}

# home_entries <home>: the names seeding compares before and after it runs:
# the home's entries, and the XDG user-dirs files in .config.
home_entries()
{
	ls -A "$1" 2> /dev/null || :
	for _he_file in .config/user-dirs.dirs .config/user-dirs.locale; do
		if [ -e "$1/${_he_file}" ] || [ -L "$1/${_he_file}" ]; then
			printf '%s\n' "${_he_file}"
		fi
	done
}

# share_new_entry <path> <owner> <uid> <gid> <mapped>
# Gives an entry otter-init just created the home folder's owner, and in
# ACL mode grants it to the container user (uid, gid): a file created with
# an explicit mode would otherwise cap what the default entries give.
share_new_entry()
{
	chown -h "$2" "$1" || :
	if [ "$5" = acl ]; then
		"${OTTER_BIN:-/usr/libexec/otter-home-map}" home-map acl --uid "$3" --gid "$4" --recursive "$1" > /dev/null 2>&1 || :
	fi
}

# share_new_entries <home> <before> <owner> <uid> <gid> <mapped>
# share_new_entry for each entry of home_entries not listed in <before>.
share_new_entries()
{
	home_entries "$1" | while IFS= read -r _sne_name; do
		if ! printf '%s\n' "$2" | grep -Fxq -- "${_sne_name}"; then
			share_new_entry "$1/${_sne_name}" "$3" "$4" "$5" "$6"
		fi
	done
}

# seed_home_dir <home> <relpath> <owner> <uid> <gid> <mapped>
# Creates <home><relpath> one folder at a time, sharing each folder it
# creates with share_new_entry. Existing folders are left alone.
seed_home_dir()
{
	_shd_path="$1"
	_shd_rest="${2#/}"
	while [ -n "${_shd_rest}" ]; do
		_shd_part="${_shd_rest%%/*}"
		case "${_shd_rest}" in
			*/*) _shd_rest="${_shd_rest#*/}" ;;
			*) _shd_rest="" ;;
		esac
		if [ -z "${_shd_part}" ]; then
			continue
		fi
		_shd_path="${_shd_path}/${_shd_part}"
		if [ ! -d "${_shd_path}" ]; then
			mkdir "${_shd_path}" || return 1
			share_new_entry "${_shd_path}" "$3" "$4" "$5" "$6"
		fi
	done
}
