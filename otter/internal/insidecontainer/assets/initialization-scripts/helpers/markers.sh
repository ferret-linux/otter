# read_first_run_markers loads the first-run inputs otter recorded as marker
# files when it created the container.
# Arguments:
#   $1: the marker directory (/usr/lib/otter/markers)
# Outputs:
#   Sets: pre_init_hook, init_hook (the post-init hook) and
#   container_additional_packages (one line per package, joined by spaces).
#   A missing marker leaves its variable empty.
# shellcheck disable=SC2034 # the variables are consumed by otter-init and the setup_<pkgmgr>.sh helpers
read_first_run_markers()
{
	pre_init_hook=""
	init_hook=""
	container_additional_packages=""
	if [ -f "$1/pre-init-hooks" ]; then
		pre_init_hook="$(cat "$1/pre-init-hooks")"
	fi
	if [ -f "$1/post-init-hooks" ]; then
		init_hook="$(cat "$1/post-init-hooks")"
	fi
	if [ -f "$1/extra-packages" ]; then
		container_additional_packages="$(tr '\n' ' ' < "$1/extra-packages" | sed 's/ *$//')"
	fi
}

# link_host_home makes the host's home path resolve inside the container
# when it differs from the container's home (ostree's /var/home/<user>), so
# host paths under the home work in shared and custom homes alike.
# Arguments:
#   $1: the host's home path
#   $2: the container's home (/home/<user>)
# Outputs:
#   Creates $1 as a link to $2 unless the paths are equal or $1 exists.
link_host_home()
{
	if [ -z "$1" ] || [ "$1" = "$2" ]; then
		return 0
	fi
	if [ -e "$1" ] || [ -L "$1" ]; then
		return 0
	fi
	mkdir -p "$(dirname "$1")" && ln -s "$2" "$1"
}

# record_custom_home <link> <host_root> <host_home> <marker> <upgrade>
# Writes the host path of the container's custom home to <marker>, or removes
# <marker> for a shared home. <link> is the container's home anchor as mounted
# read-only into the container; otter re-points it (otter modify), so it is
# read on every boot. <host_root> is the host bridge, used only to compare
# paths when it is there. Without the anchor, no marker is written. An
# upgrade keeps the existing marker because it does not remount the home.
record_custom_home() {
	if [ "${5:-0}" -ne 0 ]; then
		return 0
	fi
	_rch_link="$1"
	_rch_root="$2"
	_rch_host_home="$3"
	_rch_marker="$4"
	rm -f "${_rch_marker}"
	if [ ! -L "${_rch_link}" ]; then
		return 0
	fi
	_rch_target="$(readlink "${_rch_link}")" || return 0
	case "${_rch_target}" in
		/*) ;;
		*) return 0 ;;
	esac
	if [ "${_rch_target}" = "${_rch_host_home}" ]; then
		return 0
	fi
	if [ -d "${_rch_root}" ] && [ "${_rch_root}${_rch_target}" -ef "${_rch_root}${_rch_host_home}" ]; then
		return 0
	fi
	printf '%s\n' "${_rch_target}" > "${_rch_marker}"
}
