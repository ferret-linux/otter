# read_first_run_markers loads the first-run inputs otter recorded as marker
# files when it created the container.
# Arguments:
#   $1: the marker directory (/usr/lib/otter)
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
	if [ -f "$1/container.pre-init-hooks" ]; then
		pre_init_hook="$(cat "$1/container.pre-init-hooks")"
	fi
	if [ -f "$1/container.post-init-hooks" ]; then
		init_hook="$(cat "$1/container.post-init-hooks")"
	fi
	if [ -f "$1/container.extra-packages" ]; then
		container_additional_packages="$(tr '\n' ' ' < "$1/container.extra-packages" | sed 's/ *$//')"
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
