# hold_if_requested keeps otter-init from doing anything while otter copies
# files into or out of a stopped container (rootless nerdctl can only copy
# while the container runs). otter writes a hold file named after the
# container's key, holding the exit code the container had; otter-init then
# waits for otter to stop it, and exits with that code, so a broken container
# stays broken.
# Arguments:
#   $1: the hold directory (mounted read-only from the host)
#   $2: this container's hold key; empty means never hold
# Outputs:
#   Returns at once when there is no hold file; otherwise never returns.
hold_if_requested()
{
	if [ -z "$2" ] || [ ! -f "$1/$2" ]; then
		return 0
	fi
	hold_code="$(head -n 1 "$1/$2" 2> /dev/null | tr -cd '0-9')"
	trap 'exit "${hold_code:-0}"' TERM INT
	while :; do
		sleep 1 &
		wait "$!"
	done
}
