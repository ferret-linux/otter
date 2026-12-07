# setup_initsystem fires up the container's init system (systemd, OpenRC,
# sysvinit, runit, dinit, or generic /sbin/init), masking host-conflicting
# units and setting up console/user integration first. Detection happens
# here; each supported init system does its own setup/launch in a dedicated
# setup_init_<name> function.
# Arguments:
#   None
# Expected global variables:
#   HOST_MOUNTS_RO_INIT: list of readonly init-time mountpoints to unmount
#   id: container id, used to detect host-owned mounts
#   container_user_name: the container's primary user, for user@.service/lingering
# Expected env variables:
#   None
# Outputs:
#   None
setup_initsystem()
{
	###############################################################################
	# If we're here, the init support has been enabled.
	no_host_fs="${no_host_fs:-0}"
	printf "otter: Setting up init system...\n"

	# some of this directories are needed by
	# the init system. If they're mounts, there might
	# be problems. Let's unmount them.
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	for host_mount in ${HOST_MOUNTS_RO_INIT}; do
		if findmnt "${host_mount}" > /dev/null; then umount "${host_mount}"; fi
	done

	private_tmp_for_init

	# Restore the symlink to host's timezone
	if [ "${no_host_fs}" -eq 0 ] && [ -f /run/host/etc/localtime ]; then
		rm -f /etc/localtime
		ln -sf /run/host/etc/localtime /etc/localtime
	fi

	use_host_avahi

	# Remove /dev/console when using init systems, this will confuse host system if
	# we use rootful containers
	# Instantiate a new pty to mount over /dev/console
	# this way we will have init output right of the logs
	[ -e /dev/console ] || touch /dev/console
	rm -f /var/console
	mkfifo /var/console
	# script(1) runs its -c command through $SHELL; override it to a plain
	# POSIX shell here so this internal, non-interactive use doesn't spawn
	# the container user's shell (e.g. fish) as root, which otherwise creates
	# stray root-owned ~/.cache, ~/.config, ~/.local state for no reason.
	SHELL=/bin/sh script -c "cat /var/console" /dev/null &
	console_script_pid="$!"

	# Ensure the pty is created and discover the actual slave pty allocated by
	# script(1). We avoid hardcoding /dev/pts/0, which may be occupied.
	console_pts=""
	for _ in 1 2 3 4 5 6 7 8 9 10; do
		for fd in /proc/"${console_script_pid}"/fd/*; do
			target="$(readlink -f "${fd}" 2> /dev/null || :)"
			case "${target}" in
				/dev/pts/[0-9]*)
					console_pts="${target}"
					break 2
					;;
				*) ;;
			esac
		done
		for child in /proc/"${console_script_pid}"/task/*/children; do
			for child_pid in $(cat "${child}" 2> /dev/null || :); do
				for fd in /proc/"${child_pid}"/fd/*; do
					target="$(readlink -f "${fd}" 2> /dev/null || :)"
					case "${target}" in
						/dev/pts/[0-9]*)
							console_pts="${target}"
							break 3
							;;
						*) ;;
					esac
				done
			done
		done
		sleep 0.1
	done

	# Mount the created pty over /dev/console in order to have systemd logs
	# right into container logs
	if [ -z "${console_pts}" ] || ! mount --bind "${console_pts}" /dev/console; then
		# Fallback to older behaviour or fake plaintext file in case it fails
		# this ensures rootful + initful boxes do not interfere with host's /dev/console
		rm -f /var/console
		touch /var/console
		mount --bind /var/console /dev/console
	fi

	if [ -e /etc/inittab ]; then
		# No init may spawn gettys: they would open the host's ttys. Comment
		# out both inittab styles, BusyBox/OpenRC "ttyN::respawn:..." and
		# classic sysvinit "N:RUNLEVELS:respawn:...getty..." (also used by
		# Gentoo, whose OpenRC runs under sysvinit).
		sed -i \
			-e 's/^\(tty[0-9][0-9]*::\)/#\1/' \
			-e 's/^\([^#:][^:]*:[^:]*:respawn:.*getty.*\)/#\1/' \
			/etc/inittab
	fi

	if [ -e /etc/rc.conf ]; then
		sed -i \
			-e 's/#rc_env_allow=".*"/rc_env_allow="\*"/g' \
			-e 's/#rc_crashed_stop=.*/rc_crashed_stop=NO/g' \
			-e 's/#rc_crashed_start=.*/rc_crashed_start=YES/g' \
			-e 's/#rc_provide=".*"/rc_provide="loopback net"/g' \
			/etc/rc.conf
	fi

	host_dev_read_only
	logind_keep_off_host

	# Now we can launch init
	printf "otter: Firing up init system...\n"

	if [ -e /usr/lib/systemd/systemd ] || [ -e /lib/systemd/systemd ]; then
		printf "systemd" > /usr/lib/otter/container.initsystem
		setup_init_systemd
	elif [ -e /usr/sbin/openrc ] || [ -e /sbin/openrc ]; then
		printf "openrc" > /usr/lib/otter/container.initsystem
		setup_init_openrc
	elif [ -e /usr/sbin/telinit ] || [ -e /sbin/telinit ]; then
		# setup_init_sysvinit writes container.initsystem itself, once it
		# knows whether this is the LSB or BSD sysvinit layout.
		setup_init_sysvinit
	elif [ -e /usr/bin/runit ] || [ -e /usr/sbin/runit ] || [ -e /sbin/runit ]; then
		printf "runit" > /usr/lib/otter/container.initsystem
		setup_init_runit
	elif [ -e /usr/bin/dinit ] || [ -e /usr/sbin/dinit ] || [ -e /sbin/dinit ]; then
		printf "dinit" > /usr/lib/otter/container.initsystem
		setup_init_dinit
	elif [ -e /sbin/init ]; then
		printf "generic" > /usr/lib/otter/container.initsystem
		setup_init_generic
	else
		printf "Error: could not set up init system, no init found! Consider using an image that ships with an init system, or add it with \"--additional-packages\" during creation.!\n"
		exit 1
	fi
}

# private_tmp_for_init makes sure the init never boots on the host's /tmp.
# An init's boot cleans /tmp (Devuan's bootclean deletes every file in it), so
# init containers get a private tmpfs at creation. Containers created before
# that still bind the host's /tmp here: mount a private tmpfs over it inside
# the container, with the host's X11 sockets bound back read-only, and refuse
# to boot if that fails. The host's /tmp is still reachable at /run/host/tmp,
# on another mount, which the boot cleaners do not cross.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   An error on stderr when the init cannot get a private /tmp
private_tmp_for_init()
{
	host_tmp=/run/host/tmp
	if ! [ -d "${host_tmp}" ] || ! [ /tmp -ef "${host_tmp}" ]; then
		return 0
	fi

	if ! mount -t tmpfs -o rw,nosuid,nodev,mode=1777 tmpfs /tmp; then
		printf "Error: /tmp is the host's /tmp and a private one could not be mounted. Booting the init system would let it delete the host's files: recreate the container.\n" >&2
		exit 1
	fi
	if [ -d "${host_tmp}/.X11-unix" ]; then
		mkdir -p /tmp/.X11-unix
		if ! { mount --bind "${host_tmp}/.X11-unix" /tmp/.X11-unix &&
			mount -o remount,bind,ro /tmp/.X11-unix; }; then
			# Better no X11 than host sockets the boot could delete.
			umount /tmp/.X11-unix 2> /dev/null || :
		fi
	fi
}

# shares_host_network succeeds when the container uses the host's network
# namespace. otter binds the host's /etc/resolv.conf only then; a resolv.conf
# owned by the container manager carries the container id in its source.
# Arguments:
#   None
# Expected global variables:
#   id: container id, used to detect host-owned mounts
# Expected env variables:
#   None
# Outputs:
#   None
shares_host_network()
{
	mount_source="$(findmnt -no SOURCE /etc/resolv.conf)" || :
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	[ -n "${mount_source}" ] && { [ -z "${id}" ] || ! printf '%s\n' "${mount_source}" | grep -Fq "${id}"; }
}

# host_dev_read_only makes the host's /dev read-only inside the container
# when the container's root is the host's root (podman --root, docker,
# nerdctl). Otherwise daemons the init boots would create, replace or delete
# entries in the host's /dev, such as a syslog daemon's /dev/log or
# sysvinit's /dev/initctl; rootless containers already cannot. Only the /dev
# mount itself turns read-only: device nodes stay readable and writable (a
# read-only mount does not apply to device files), hotplugged devices still
# appear, and /dev/pts, /dev/shm and /dev/mqueue are mounts of their own and
# stay writable. This guards against accidents, not a hostile container,
# which could remount it.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   A warning when the remount fails
host_dev_read_only()
{
	# The container's root is the host's when uid 0 maps to uid 0.
	if ! awk '$1 == 0 && $2 == 0 { found = 1 } END { exit !found }' /proc/self/uid_map; then
		return 0
	fi
	# --unshare-devsys gives the container a /dev of its own (a tmpfs).
	if [ "$(findmnt -no FSTYPE /dev)" != devtmpfs ]; then
		return 0
	fi
	# Keep the mount's other flags: an older mount(8) replaces them all.
	dev_options="$(findmnt -no OPTIONS /dev)"
	remount_options=remount,bind,ro
	for flag in nosuid nodev noexec; do
		case ",${dev_options}," in
			*",${flag},"*) remount_options="${remount_options},${flag}" ;;
			*) ;;
		esac
	done
	if ! mount -o "${remount_options}" /dev; then
		printf "Warning: the host's /dev stays writable in this container.\n" >&2
	fi
}

# elogind_installed tells whether the image ships elogind, logind outside
# systemd.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
elogind_installed()
{
	[ -e /usr/libexec/elogind ] || [ -e /usr/lib/elogind/elogind ] || [ -e /lib/elogind/elogind ] ||
		[ -e /lib64/elogind/elogind ]
}

# logind_keep_off_host keeps the container's logind, systemd-logind or
# elogind, off what the host's logind owns:
#   - RemoveIPC: when the user's last session in the container ends, logind
#     deletes every POSIX shared memory object the user owns in /dev/shm,
#     which is the host's: podman's rootless lock, PipeWire's, a browser's.
#   - The power, suspend and hibernate keys and the lid switch: the
#     container's logind reads the host's input devices and would act on
#     them as well, ignoring the host's settings and inhibitors.
#   - Sleep: suspending or hibernating is the host's to decide.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
logind_keep_off_host()
{
	logind_configs=""
	if [ -e /usr/lib/systemd/systemd-logind ] || [ -e /lib/systemd/systemd-logind ]; then
		logind_configs=/etc/systemd
	fi
	if elogind_installed; then
		logind_configs="${logind_configs} /etc/elogind"
	fi
	for logind_config in ${logind_configs}; do
		mkdir -p "${logind_config}/logind.conf.d" "${logind_config}/sleep.conf.d"
		cat << EOF > "${logind_config}/logind.conf.d/otter.conf"
# Written by otter at every start: the host's logind owns /dev/shm, the
# power keys and the lid.
[Login]
RemoveIPC=no
HandlePowerKey=ignore
HandleSuspendKey=ignore
HandleHibernateKey=ignore
HandleLidSwitch=ignore
HandleLidSwitchExternalPower=ignore
HandleLidSwitchDocked=ignore
EOF
		cat << EOF > "${logind_config}/sleep.conf.d/otter.conf"
# Written by otter at every start: sleep is the host's to decide.
[Sleep]
AllowSuspend=no
AllowHibernation=no
AllowSuspendThenHibernate=no
AllowHybridSleep=no
EOF
	done
}

# use_host_avahi points the container's avahi clients (nss-mdns for .local
# names, avahi-browse, ...) at the host's avahi-daemon when the network is
# shared. mDNS has one port and one namespace of names per network: a second
# daemon would announce the container on the host's LAN and compete with the
# host's, so each init keeps the container's own avahi-daemon off and its
# clients use the host's socket instead, as with D-Bus and Wayland.
# Arguments:
#   None
# Expected global variables:
#   no_host_fs: 1 when the /run/host bridge is absent
# Expected env variables:
#   None
# Outputs:
#   None
use_host_avahi()
{
	if [ "${no_host_fs:-0}" -eq 1 ] || ! shares_host_network; then
		return 0
	fi
	mkdir -p /run/avahi-daemon
	ln -sfn /run/host/run/avahi-daemon/socket /run/avahi-daemon/socket
}

# write_user_integration_script generates the shared /usr/local/bin/user-integration
# script that mirrors host X11/Wayland/Pipewire/D-Bus/keyring sockets into the
# container user's runtime dir. The script itself is init-agnostic; only how/when
# each init triggers it differs (systemd via a oneshot unit, sysvinit via an LSB
# init script).
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
write_user_integration_script()
{
	no_host_fs="${no_host_fs:-0}"
	if [ "${no_host_fs}" -eq 1 ]; then
		cat << EOF > /usr/local/bin/user-integration
#!/bin/sh
exit 0
EOF
	else
		cat << EOF > /usr/local/bin/user-integration
#!/bin/sh
sleep 1
mkdir -p /run/user/\$(id -ru)
chmod 700 /run/user/\$(id -ru)
ln -sf /run/host/run/user/\$(id -ru)/wayland-* /run/user/\$(id -ru)/
ln -sf /run/host/run/user/\$(id -ru)/pipewire-* /run/user/\$(id -ru)/
ln -sf /run/host/run/user/\$(id -ru)/bus /run/user/\$(id -ru)/bus
find /run/host/run/user/\$(id -ru)/ -maxdepth 1 -type f -exec sh -c 'grep -qlE COOKIE "\$1" && ln -sf "\$1" "/run/user/\$(id -ru)/\$(basename "\$1")"' sh {} \;
mkdir -p /run/user/\$(id -ru)/app && ln -sf /run/host/run/user/\$(id -ru)/app/* /run/user/\$(id -ru)/app/
mkdir -p /run/user/\$(id -ru)/at-spi && ln -sf /run/host/run/user/\$(id -ru)/at-spi/* /run/user/\$(id -ru)/at-spi/
mkdir -p /run/user/\$(id -ru)/dbus-1 && ln -sf /run/host/run/user/\$(id -ru)/dbus-1/* /run/user/\$(id -ru)/dbus-1/
mkdir -p /run/user/\$(id -ru)/dconf && ln -sf /run/host/run/user/\$(id -ru)/dconf/* /run/user/\$(id -ru)/dconf/
mkdir -p /run/user/\$(id -ru)/gnupg && ln -sf /run/host/run/user/\$(id -ru)/gnupg/* /run/user/\$(id -ru)/gnupg/
mkdir -p /run/user/\$(id -ru)/keyring && ln -sf /run/host/run/user/\$(id -ru)/keyring/* /run/user/\$(id -ru)/keyring/
mkdir -p /run/user/\$(id -ru)/p11-kit && ln -sf /run/host/run/user/\$(id -ru)/p11-kit/* /run/user/\$(id -ru)/p11-kit/
mkdir -p /run/user/\$(id -ru)/pulse && ln -sf /run/host/run/user/\$(id -ru)/pulse/* /run/user/\$(id -ru)/pulse/
find /run/user/\$(id -ru) -maxdepth 2 -xtype l -delete
EOF
	fi

	chmod +x /usr/local/bin/user-integration
}

# runtime_dir_command prints a root-side command that creates the container
# user's XDG runtime dir. Without logind (every init but systemd) nothing else
# creates /run/user/<uid>, and user-integration runs as the user, who cannot.
# Arguments:
#   None
# Expected global variables:
#   container_user_uid, container_user_gid: owner of the runtime dir
# Expected env variables:
#   None
# Outputs:
#   The command, on stdout
runtime_dir_command()
{
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	printf 'mkdir -p /run/user/%s && chown %s:%s /run/user/%s && chmod 700 /run/user/%s\n' \
		"${container_user_uid}" "${container_user_uid}" "${container_user_gid}" \
		"${container_user_uid}" "${container_user_uid}"
}

# write_resync_loop_script generates the shared
# /usr/local/bin/user-integration-resync script: a resident loop that
# re-runs /usr/local/bin/user-integration every 60 seconds as the user. Used
# by every init but systemd (which uses a .timer). The script execs su, so
# the process each init starts and supervises (supervise-daemon,
# start-stop-daemon, runsv, dinit) is the loop's own parent; it stays in the
# foreground and leaves detaching to the init. Not setsid: setsid forks when
# its caller already leads a session, as a supervised service does, and the
# supervisor would lose the loop.
# Where elogind manages the user's runtime dir, it mounts a fresh tmpfs over
# /run/user/<uid> at each login and removes it at logout, hiding the
# mirrored sockets. Lingering, as systemd containers already do, makes
# elogind create it once at boot and keep it.
# Arguments:
#   None
# Expected global variables:
#   container_user_name: the container's primary user, passed through to
#     user-integration on each loop iteration
#   container_user_uid, container_user_gid: owner of the runtime dir
# Expected env variables:
#   None
# Outputs:
#   None
write_resync_loop_script()
{
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	cat << EOF > /usr/local/bin/user-integration-resync
#!/bin/sh
$(runtime_dir_command)
exec su -s /bin/sh - "${container_user_name}" -c '
    while true; do
        /usr/local/bin/user-integration
        sleep 60
    done
'
EOF

	if elogind_installed; then
		mkdir -p /var/lib/elogind/linger
		touch "/var/lib/elogind/linger/${container_user_name}"
	fi

	chmod +x /usr/local/bin/user-integration-resync
}

# setup_init_systemd masks host-conflicting systemd units, wires up minimal
# user-session integration (Wayland/Pipewire/D-Bus/keyring), then launches
# systemd and waits for it to report ready before finishing container setup.
# Arguments:
#   None
# Expected global variables:
#   id: container id, used to detect host-owned mounts
#   container_user_name: the container's primary user, for user@.service/lingering
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_systemd()
{
	# Remove symlinks
	rm -f /run/systemd/coredump
	rm -f /run/systemd/io.system.ManagedOOM
	rm -f /run/systemd/notify
	rm -f /run/systemd/private

	# systemd arms the hardware watchdog before rebooting, so that a hung
	# reboot still happens (RebootWatchdogSec defaults to 10 minutes). The
	# watchdog is the host's: rootful, the container's reboot would arm it,
	# end only the container, and leave the host to be reset when it runs
	# out. A container never drives it.
	mkdir -p /etc/systemd/system.conf.d
	cat << EOF > /etc/systemd/system.conf.d/otter.conf
# Written by otter at every start: the hardware watchdog is the host's.
[Manager]
RuntimeWatchdogSec=0
RebootWatchdogSec=0
KExecWatchdogSec=0
EOF

	if command -v systemctl 2> /dev/null; then
		# Cleanup Systemd to not interfere with the host. systemd already
		# skips units marked ConditionVirtualization=!container; these are
		# the rest that act on what the host owns: kernel parameters and
		# modules, /dev nodes, consoles, backlight and rfkill state, EFI
		# variables, the TPM, LVM, and the host's processes (oomd). Rootless
		# they fail; rootful (privileged) they would succeed on the host.
		# The user's audio stack is the host's too: the user's own systemd
		# would start a second PipeWire, WirePlumber or PulseAudio, which
		# open the host's sound cards and restore their mixer settings.
		# Clients use the host's through the mirrored sockets instead.
		UNIT_TARGETS="
			/usr/lib/systemd/system/*.mount
			/usr/lib/systemd/system/console-getty.service
			/usr/lib/systemd/system/getty@.service
			/usr/lib/systemd/system/systemd-machine-id-commit.service
			/usr/lib/systemd/system/systemd-binfmt.service
			/usr/lib/systemd/system/systemd-tmpfiles*
			/usr/lib/systemd/system/systemd-udevd.service
			/usr/lib/systemd/system/systemd-udev-trigger.service
			/usr/lib/systemd/system/systemd-update-utmp*
			/usr/lib/systemd/user/pipewire*
			/usr/lib/systemd/user/pulseaudio*
			/usr/lib/systemd/user/wireplumber*
			/usr/lib/systemd/user/filter-chain.service
			/usr/lib/systemd/system/suspend.target
			/usr/lib/systemd/system/hibernate.target
			/usr/lib/systemd/system/hybrid-sleep.target
			/usr/lib/systemd/system/systemd-remount-fs.service
			/usr/lib/systemd/system/proc-sys-fs-binfmt_misc.automount
			/usr/lib/systemd/system/systemd-sysctl.service
			/usr/lib/systemd/system/systemd-modules-load.service
			/usr/lib/systemd/system/kmod-static-nodes.service
			/usr/lib/systemd/system/systemd-vconsole-setup.service
			/usr/lib/systemd/system/kbdsettings.service
			/usr/lib/systemd/system/systemd-backlight@.service
			/usr/lib/systemd/system/systemd-rfkill.*
			/usr/lib/systemd/system/systemd-oomd.*
			/usr/lib/systemd/system/systemd-boot-clear-sysfail.service
			/usr/lib/systemd/system/systemd-hibernate-clear.service
			/usr/lib/systemd/system/systemd-pcr*
			/usr/lib/systemd/system/systemd-tpm2-setup*
			/usr/lib/systemd/system/e2scrub*
			/usr/lib/systemd/system/dm-event.*
			/usr/lib/systemd/system/lvm2-monitor.service
		"

		# On the host's network, resolved cannot bind localhost:53, network
		# managers, DHCP clients and Wi-Fi daemons would reconfigure the
		# host's interfaces, and avahi would be a second mDNS daemon
		# (use_host_avahi).
		if shares_host_network; then
			UNIT_TARGETS="${UNIT_TARGETS}
				/usr/lib/systemd/system/systemd-resolved.service
				/usr/lib/systemd/system/systemd-networkd*
				/usr/lib/systemd/system/NetworkManager*
				/usr/lib/systemd/system/dhcpcd*
				/usr/lib/systemd/system/iwd.service
				/usr/lib/systemd/system/wpa_supplicant*
				/usr/lib/systemd/system/connman*
				/usr/lib/systemd/system/avahi-*
			"
		fi

		# User units are masked for every user (--global): a plain mask
		# would mask a system unit of the same name.
		# shellcheck disable=SC2086,SC2044
		for unit in $(find ${UNIT_TARGETS} 2> /dev/null); do
			case "${unit}" in
				*/systemd/user/*) systemctl --global mask "$(basename "${unit}")" || : ;;
				*) systemctl mask "$(basename "${unit}")" || : ;;
			esac
		done

		# logind is masked by default in some images, but user@.service's PAM
		# session registration depends on it: without it, $XDG_RUNTIME_DIR
		# never gets set correctly for the user's systemd instance, which
		# causes it to create some of its own state (e.g. ~/.cache,
		# ~/.local/share) as root instead of as the mapped user.
		systemctl unmask systemd-logind.service dbus-org.freedesktop.login1.service || :
	fi

	# Let's do a minimal user-integration for the user when using system
	# as the user@.service will trigger the user-runtime-dir@.service which will
	# undo all the integration we did at the start of the script
	#
	# This will ensure the basic integration for x11/wayland/pipewire/keyring
	if [ -e /usr/lib/systemd/system/user@.service ]; then
		write_user_integration_script

		cat << EOF > /usr/lib/systemd/system/user-integration@.service
[Unit]
Description=User runtime integration for UID %i
After=user@%i.service
Requires=user-runtime-dir@%i.service

[Service]
User=%i
Type=oneshot
ExecStart=/usr/local/bin/user-integration

Slice=user-%i.slice
EOF

		# Periodically re-fires the oneshot service above, so integration
		# survives user-runtime-dir@.service wiping it mid-session and
		# picks up any host socket that appears after boot.
		cat << EOF > /usr/lib/systemd/system/user-integration@.timer
[Unit]
Description=Periodic user runtime integration resync for UID %i

[Timer]
OnBootSec=60s
OnUnitActiveSec=60s

[Install]
WantedBy=timers.target
EOF
	fi

	# Start user Systemd unit, this will attempt until Systemd is ready
	# shellcheck disable=SC2154 # container_user_uid assigned by otter-init before sourcing this file
	sh -c "timeout=120 && sleep 1 && while [ \"\${timeout}\" -gt 0 ]; do \
	    systemctl is-system-running | grep -E 'running|degraded' && break; \
		echo 'waiting for systemd to come up...\n' && sleep 1 && timeout=\$(( timeout -1 )); \
	done && [ \"\${timeout}\" -gt 0 ] && \
	systemctl start user@${container_user_uid}.service && \
	systemctl start user-integration@${container_user_uid}.service && \
	systemctl start user-integration@${container_user_uid}.timer && \
	{ loginctl enable-linger ${container_user_uid} || :; } && \
	touch /usr/lib/otter/container.ready && \
	touch /usr/lib/otter/container.bootstrapped && \
	echo container_setup_done || :" &

	[ -e /usr/lib/systemd/systemd ] && exec /usr/lib/systemd/systemd --system --log-target=console --unit=multi-user.target
	[ -e /lib/systemd/systemd ] && exec /lib/systemd/systemd --system --log-target=console --unit=multi-user.target
}

# setup_init_sysvinit disables host-conflicting getty respawns, then
# dispatches to the real sysvinit layout in use: LSB-style (Devuan) or
# BSD-style (Slackware — detected via /etc/rc.d/rc.M's real presence, not
# by distro). Both run the same upstream sysvinit package, so readiness
# ("runlevel" command) is identical for either; only the service-script
# layout differs.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_sysvinit()
{
	if [ -e /etc/rc.d/rc.M ]; then
		setup_init_sysvinit_bsd
	else
		setup_init_sysvinit_lsb
	fi
}

# wait_for_sysvinit_runlevel blocks until sysvinit reports a real runlevel,
# then marks the container ready. Shared by both sysvinit layouts.
# Debian-style bootclean empties /run unless /run/.tmpfs marks it a tmpfs,
# and its find does not stay on one filesystem: run again after boot, it
# would walk into /run/host and delete the host's files. The boot marks /run
# and bootmisc unmarks it at the end of rcS; the runlevel switches only after
# rcS, so /run (a fresh tmpfs at every start) is marked again here.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
wait_for_sysvinit_runlevel()
{
	# "runlevel" prints "<previous> <current>", e.g. "N 2"; it prints
	# "unknown" for both fields before the switch happens.
	sh -c "timeout=120 && sleep 1 && while [ \"\${timeout}\" -gt 0 ]; do \
	    current_runlevel=\$(runlevel | awk '{print \$2}'); \
	    [ \"\${current_runlevel}\" != \"unknown\" ] && [ -n \"\${current_runlevel}\" ] && break; \
		echo 'waiting for sysvinit to come up...\n' && sleep 1 && timeout=\$(( timeout -1 )); \
	done && [ \"\${timeout}\" -gt 0 ] && \
	{ [ ! -e /lib/init/bootclean.sh ] || touch /run/.tmpfs /run/lock/.tmpfs 2> /dev/null || :; } && \
	touch /usr/lib/otter/container.ready && \
	touch /usr/lib/otter/container.bootstrapped && \
	echo container_setup_done || :" &
}

# lsb_keep_off_host keeps LSB sysvinit (Devuan) from running boot and
# shutdown scripts that act on the kernel or hardware the host owns. Unlike
# systemd, OpenRC, runit and dinit, these scripts have no notion of
# containers (udev only skips a read-only /sys, which a privileged container
# does not have), so their links are removed with update-rc.d, which also
# reorders the rest. The shutdown scripts that unmount and remount
# filesystems are unlinked too, as LXC's Debian template does: umountfs runs
# swapoff -a, which turns off the host's swap, and falls back to remounting
# read-only, which a bind mount passes on to the host's filesystem. A package
# upgrade may relink them; this runs at every boot. On a shared host network
# the network configuration scripts and avahi (use_host_avahi) are unlinked
# too, and halt no longer downs the interfaces, which are the host's.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
lsb_keep_off_host()
{
	host_owned="hwclock.sh udev kmod procps brightness keyboard-setup.sh
		console-setup.sh kbd alsa-utils hdparm cpufrequtils irqbalance
		acpid ntp ntpsec chrony openntpd lvm2 mdadm umountfs umountroot umountnfs.sh"
	if shares_host_network; then
		host_owned="${host_owned} networking network-manager dhcpcd connman
			avahi-daemon avahi-dnsconfd"
		# halt -i downs every interface in the network namespace, which
		# here is the host's: Debian's own switch turns it off.
		if [ -e /etc/init.d/halt ]; then
			if grep -q '^NETDOWN=' /etc/default/halt 2> /dev/null; then
				sed -i 's/^NETDOWN=.*/NETDOWN=no/' /etc/default/halt
			else
				printf 'NETDOWN=no\n' >> /etc/default/halt
			fi
		fi
	fi
	for script in ${host_owned}; do
		[ -e "/etc/init.d/${script}" ] || continue
		if command -v update-rc.d > /dev/null 2>&1; then
			update-rc.d -f "${script}" remove > /dev/null 2>&1 || :
		else
			rm -f /etc/rc[0-6S].d/[SK][0-9][0-9]"${script}"
		fi
	done
}

# setup_init_sysvinit_lsb handles the LSB-style layout (Devuan).
# Arguments:
#   None
# Expected global variables:
#   container_user_name: the container's primary user, for the user-integration
#     LSB script
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_sysvinit_lsb()
{
	lsb_keep_off_host
	write_user_integration_script
	write_resync_loop_script

	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	cat << EOF > /etc/init.d/otter-user-integration
#!/bin/sh
### BEGIN INIT INFO
# Provides:          otter-user-integration
# Required-Start:    \$local_fs \$remote_fs
# Required-Stop:
# Should-Start:      elogind
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: Otter host user-session integration
### END INIT INFO

pidfile=/run/otter-user-integration.pid
command=/usr/local/bin/user-integration-resync

case "\$1" in
	start)
		if command -v start-stop-daemon > /dev/null 2>&1; then
			start-stop-daemon --start --quiet --background --make-pidfile \\
				--pidfile "\$pidfile" --startas "\$command"
		else
			"\$command" < /dev/null > /dev/null 2>&1 &
		fi
		;;
	stop)
		if command -v start-stop-daemon > /dev/null 2>&1; then
			start-stop-daemon --stop --quiet --oknodo --retry 5 --pidfile "\$pidfile" --remove-pidfile
		fi
		;;
	restart | reload | force-reload | status)
		;;
	*)
		echo "Usage: \$0 start" >&2
		exit 1
		;;
esac

exit 0
EOF

	chmod +x /etc/init.d/otter-user-integration

	if command -v update-rc.d > /dev/null 2>&1; then
		update-rc.d otter-user-integration defaults > /dev/null 2>&1 || :
	fi

	printf "sysvinit-lsb" > /usr/lib/otter/container.initsystem

	wait_for_sysvinit_runlevel

	exec /sbin/init
}

# bsd_keep_off_host uses Slackware's own container mode: rc.S, rc.M, rc.6
# and rc.K skip udev, kernel modules, sysctl, the hardware clock, fsck, swap
# and console and power setup when PID 1's environment has container=lxc.
# Otter containers set container=<manager>, so the check is widened to any
# container. Host-owned services that mode does not guard are turned off the
# Slackware way, by clearing their exec bit: console font and keymap, clock
# sync, Bluetooth and, on a shared host network, network configuration and
# avahi (use_host_avahi).
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
bsd_keep_off_host()
{
	for rc in /etc/rc.d/rc.*; do
		# rc.0 is a symlink to rc.6; sed -i would replace it with a copy.
		if [ -L "${rc}" ] || ! [ -f "${rc}" ]; then
			continue
		fi
		if grep -qF 'container=lxc /proc/1/environ' "${rc}"; then
			sed -i 's|grep -aq container=lxc /proc/1/environ|grep -aq container= /proc/1/environ|' "${rc}"
		fi
	done

	host_owned="rc.font rc.keymap rc.ntpd rc.chronyd rc.bluetooth"
	if shares_host_network; then
		host_owned="${host_owned} rc.inet1 rc.networkmanager rc.wicd rc.avahidaemon rc.avahidnsconfd"
	fi
	for script in ${host_owned}; do
		if [ -f "/etc/rc.d/${script}" ]; then
			chmod -x "/etc/rc.d/${script}"
		fi
	done

	# Slackware's init keeps its control FIFO at /dev/initctl, and /dev is
	# the host's. On a host whose own sysvinit uses that FIFO, both inits
	# would read it, and a telinit on either side could switch the other's
	# runlevel. Bind a FIFO of the container's own over it, in this mount
	# namespace only.
	if [ -p /dev/initctl ]; then
		rm -f /run/otter-initctl
		if ! { mkfifo -m 600 /run/otter-initctl && mount --bind /run/otter-initctl /dev/initctl; }; then
			printf "Error: cannot keep the init off the host's /dev/initctl.\n" >&2
			exit 1
		fi
	fi
}

# setup_init_sysvinit_bsd handles the BSD-style layout (Slackware). Unlike
# LSB, scripts under /etc/init.d don't autostart here — the documented
# mechanism is a native /etc/rc.d/rc.<name> script invoked from rc.local.
# Arguments:
#   None
# Expected global variables:
#   container_user_name: the container's primary user, for the user-integration
#     rc script
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_sysvinit_bsd()
{
	bsd_keep_off_host
	write_user_integration_script
	write_resync_loop_script

	# rc.M runs with the console as its controlling terminal, as init gives
	# it, and whatever it leaves in the background gets SIGHUP when it exits:
	# the loop gets a session of its own, as Slackware's daemons do. It
	# ignores SIGHUP from the start: rc.local is the last thing rc.M runs, so
	# rc.M can exit before setsid has run. Rootless the console cannot become
	# anyone's controlling terminal, which hid this.
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	cat << EOF > /etc/rc.d/rc.otter-user-integration
#!/bin/sh

case "\$1" in
	start)
		trap '' HUP
		setsid /usr/local/bin/user-integration-resync < /dev/null > /dev/null 2>&1 &
		;;
	stop | restart | status)
		;;
	*)
		echo "Usage: \$0 start" >&2
		exit 1
		;;
esac

exit 0
EOF

	chmod +x /etc/rc.d/rc.otter-user-integration

	# Append once, guarded by a marker, so a container restart doesn't
	# duplicate the line or clobber any existing rc.local content.
	[ -e /etc/rc.d/rc.local ] || touch /etc/rc.d/rc.local
	if ! grep -qF "# otter-user-integration" /etc/rc.d/rc.local 2> /dev/null; then
		printf '\n# otter-user-integration\n[ -x /etc/rc.d/rc.otter-user-integration ] && /etc/rc.d/rc.otter-user-integration start\n' >> /etc/rc.d/rc.local
	fi
	chmod +x /etc/rc.d/rc.local

	printf "sysvinit-bsd" > /usr/lib/otter/container.initsystem

	wait_for_sysvinit_runlevel

	exec /sbin/init
}

# openrc_keep_off_host keeps OpenRC from starting services that act on the
# kernel or hardware the host owns. OpenRC skips a service in a container when
# the service's keywords name the container type ("keyword -docker -podman"),
# matched against rc_sys. rc_sys is set explicitly: autodetection does not
# know nerdctl, and a stage3's rc.conf may hardcode another value. Services
# that lack the keyword (Gentoo enables sysctl and kmod-static-nodes in
# containers) get it through conf.d's rc_keyword, OpenRC's own per-service
# override; instances such as agetty.tty1 read the base conf.d/agetty. On a
# shared host network the network configuration services (netifrc's net.*,
# networking, ifupdown-ng's network, loopback, DHCP clients, Wi-Fi daemons)
# and avahi (use_host_avahi) are keyworded off too: they would reconfigure
# the host's interfaces, loopback included.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
openrc_keep_off_host()
{
	rc_sys=docker
	if [ "$(cat /usr/lib/otter/container.manager 2> /dev/null)" = podman ]; then
		rc_sys=podman
	fi
	if grep -q '^#\{0,1\}rc_sys=' /etc/rc.conf 2> /dev/null; then
		sed -i "s/^#\{0,1\}rc_sys=.*/rc_sys=\"${rc_sys}\"/" /etc/rc.conf
	else
		printf 'rc_sys="%s"\n' "${rc_sys}" >> /etc/rc.conf
	fi

	host_owned="sysctl kmod-static-nodes systemd-tmpfiles-setup-dev
		udev udev-trigger udev-settle udev-postmount mdev hwdrivers
		modules modules-load modloop hwclock swclock ntpd chronyd openntpd
		keymaps consolefont termencoding save-keymaps save-termencoding
		agetty acpid alsasound cpupower rfkill watchdog rdate loadkmap klogd"
	if shares_host_network; then
		host_owned="${host_owned} net networking network loopback staticroute
			NetworkManager dhcpcd iwd wpa_supplicant connman avahi-daemon avahi-dnsconfd"
	fi
	for service in ${host_owned}; do
		init_script="/etc/init.d/${service}"
		# netifrc's net.lo, net.eth0, ... instances read the base conf.d/net.
		if [ "${service}" = net ]; then
			init_script=/etc/init.d/net.lo
		fi
		[ -e "${init_script}" ] || continue
		grep -qF '# otter: host-owned' "/etc/conf.d/${service}" 2> /dev/null && continue
		mkdir -p /etc/conf.d
		# shellcheck disable=SC2016 # expanded when OpenRC sources conf.d
		printf '%s\n' 'rc_keyword="${rc_keyword} -docker -podman" # otter: host-owned' >> "/etc/conf.d/${service}"
	done
}

# setup_init_openrc handles OpenRC regardless of which process actually owns
# PID 1. Detected via the "openrc" binary's existence (both /usr/sbin and
# /sbin, for merged- and non-merged-/usr layouts) rather than by distro, since
# OpenRC is layered on top of another init rather than being one itself.
# Concretely, two real cases exist and are handled internally rather than as
# separate dispatch branches:
#   - /sbin/init is openrc-init (Artix, Wolfi): OpenRC's own init is PID 1.
#   - /sbin/init is another init (BusyBox init on Alpine, sysvinit on Gentoo)
#     that hands off to OpenRC through "openrc sysinit"/"boot"/"default" in
#     its inittab.
# The distro's /sbin/init is what runs, even where openrc-init is installed
# too: the distro's poweroff, reboot and halt talk to that init (BusyBox's
# signals, sysvinit's /run/initctl), and openrc-init answers neither.
# openrc-init runs directly when /sbin/init is openrc-init or missing.
# Either way, OpenRC itself does the same service management (dependency
# resolution, /etc/init.d, "default" runlevel), so integration and readiness
# are handled identically; only the final exec target differs.
# Arguments:
#   None
# Expected global variables:
#   container_user_name: the container's primary user, for the user-integration
#     openrc-run script
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_openrc()
{
	openrc_keep_off_host
	write_user_integration_script
	write_resync_loop_script

	# openrc-run scripts must use this shebang: it's a real shell wrapper
	# (see openrc's sh/openrc-run.sh.in) that parses the "--lockfd <fd> start"
	# arguments openrc's exec_service() actually invokes services with — a
	# plain "case "$1" in start)" LSB-style script (as used for sysvinit)
	# would see "--lockfd" as $1 and never match.
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	cat << EOF > /etc/init.d/otter-user-integration
#!/sbin/openrc-run
description="Otter host user-session integration"

command="/usr/local/bin/user-integration-resync"
$(if command -v supervise-daemon > /dev/null 2>&1; then
		echo 'supervisor="supervise-daemon"'
	else
		echo 'command_background="yes"'
		echo 'pidfile="/run/otter-user-integration.pid"'
	fi)

depend()
{
	after *
	keyword -timeout
}
EOF

	chmod +x /etc/init.d/otter-user-integration

	if command -v rc-update > /dev/null 2>&1; then
		rc-update add otter-user-integration default > /dev/null 2>&1 || :
	fi

	# Wait for OpenRC to finish reaching the "default" runlevel before
	# marking the container ready. OpenRC writes the active runlevel's name
	# to /run/openrc/softlevel only after every service in it has started
	# (rc_runlevel_set() in librc runs after wait_for_services()), so this
	# is a genuine boot-complete signal, not a guess.
	sh -c "timeout=120 && sleep 1 && while [ \"\${timeout}\" -gt 0 ]; do \
	    current_softlevel=\$(cat /run/openrc/softlevel 2> /dev/null); \
	    [ \"\${current_softlevel}\" = \"default\" ] && break; \
		echo 'waiting for openrc to come up...\n' && sleep 1 && timeout=\$(( timeout -1 )); \
	done && [ \"\${timeout}\" -gt 0 ] && \
	touch /usr/lib/otter/container.ready && \
	touch /usr/lib/otter/container.bootstrapped && \
	echo container_setup_done || :" &

	# openrc-init runs under its own name, which `otter stop` goes by
	# (shutdown_initsystem), also where /sbin/init links to it.
	case "$(readlink -f /sbin/init 2> /dev/null)" in
		*/openrc-init) ;;
		*) [ ! -e /sbin/init ] || exec /sbin/init ;;
	esac
	if [ -e /usr/sbin/openrc-init ]; then
		exec /usr/sbin/openrc-init
	fi
	exec /sbin/openrc-init
}

# mask_packaged_sysctl masks the packaged sysctl.d files with same-named
# /etc/sysctl.d links to /dev/null (sysctl.d(5) overrides), for inits whose
# boot applies sysctl.d without a container check: in a privileged
# container, the values would land in the host's kernel. Files the user put
# in /etc/sysctl.d, and /etc/sysctl.conf, still apply.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
mask_packaged_sysctl()
{
	for conf in /usr/lib/sysctl.d/*.conf /usr/local/lib/sysctl.d/*.conf /run/sysctl.d/*.conf; do
		[ -e "${conf}" ] || continue
		mkdir -p /etc/sysctl.d
		name="$(basename "${conf}")"
		[ -e "/etc/sysctl.d/${name}" ] || [ -L "/etc/sysctl.d/${name}" ] ||
			ln -s /dev/null "/etc/sysctl.d/${name}"
	done
}

# setup_init_runit handles Void's runit. Detected via the "runit" binary's
# existence (/usr/bin, plus /usr/sbin and /sbin for older/non-relocated
# layouts) rather than by distro, matching the systemd/openrc/sysvinit
# precedent. Void's own packaging relocates the real binary to
# /usr/bin/runit (void-packages runit template: "vsed -e
# 's,sbin/runit,usr/bin/runit,g' -i runit.h"); /sbin/init itself is a
# symlink to "runit-init", a tiny shim that, once it detects it's running
# as PID 1, immediately execve()s the real runit binary and never returns
# (void-linux/runit's runit-init.c: "if (getpid() == 1) { ... execve(RUNIT,
# ...) }"). We exec the resolved runit path directly instead of going
# through /sbin/init, skipping that redundant (and already a no-op) hop.
# Void's core services skip hardware setup in containers on their own
# (IS_CONTAINER, set from the container= variable), except 08-sysctl, which
# applies sysctl.d to the kernel: the packaged sysctl.d files are masked the
# sysctl.d(5) way, with same-named /etc/sysctl.d links to /dev/null. Every
# getty service is unlinked from the runsvdirs before boot (Void enables
# agetty-tty1 to agetty-tty6), the same host-getty concern handled for
# systemd (getty@.service masking) and sysvinit (inittab sed). Readiness is the
# otter-user-integration service reporting "run" in /var/service, runit's
# live symlink to the active runsvdir (runsvchdir(8)), which exists once
# stage 2 runs; waiting on every service instead would hang on any service
# meant to stay down. The service runs the resync loop under runsv, which
# restarts it if it dies; it is statically enabled into runsvdir/default
# before exec, the same enable-then-boot pattern used for OpenRC/sysvinit.
# Arguments:
#   None
# Expected global variables:
#   container_user_name: the container's primary user, for the
#     user-integration run script
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_runit()
{
	# Removing only the enable-symlinks, not the service definitions under
	# /etc/sv: a getty would open the host's ttys, and on a shared host
	# network the network managers would reconfigure the host's interfaces
	# and avahi would be a second mDNS daemon (use_host_avahi).
	rm -f /etc/runit/runsvdir/*/*getty*
	if shares_host_network; then
		for service in NetworkManager dhcpcd iwd wpa_supplicant connmand avahi-daemon; do
			rm -f /etc/runit/runsvdir/*/"${service}"
		done
	fi
	mask_packaged_sysctl

	write_user_integration_script
	write_resync_loop_script

	mkdir -p /etc/sv/otter-user-integration

	cat << EOF > /etc/sv/otter-user-integration/run
#!/bin/sh
exec /usr/local/bin/user-integration-resync
EOF

	chmod +x /etc/sv/otter-user-integration/run

	if [ -d /etc/runit/runsvdir/default ]; then
		ln -sf /etc/sv/otter-user-integration /etc/runit/runsvdir/default/otter-user-integration
	fi

	# Stage 2 is up once runsv reports the integration service running.
	sh -c "timeout=120 && sleep 1 && while [ \"\${timeout}\" -gt 0 ]; do \
	    sv status /var/service/otter-user-integration 2> /dev/null | grep -q '^run:' && break; \
		echo 'waiting for runit services to come up...\n' && sleep 1 && timeout=\$(( timeout -1 )); \
	done && [ \"\${timeout}\" -gt 0 ] && \
	touch /usr/lib/otter/container.ready && \
	touch /usr/lib/otter/container.bootstrapped && \
	echo container_setup_done || :" &

	if [ -e /usr/bin/runit ]; then
		exec /usr/bin/runit
	elif [ -e /usr/sbin/runit ]; then
		exec /usr/sbin/runit
	else
		exec /sbin/runit
	fi
}

# setup_init_dinit handles dinit (currently only Chimera Linux). Detection
# is by binary existence, same as the other non-systemd inits. Chimera's
# cports Packaging.md states "/usr/sbin, /bin and /sbin are symbolic links
# to the primary /usr/bin path and should never be present in packages",
# i.e. full usr-merge by policy; /usr/sbin and /sbin are still checked for
# defensiveness, matching the systemd/openrc/runit precedent.
# User-session integration is a "process" dinit service that runs the
# resync loop; dinit supervises it and restarts it if it dies (a scripted
# service is not restarted, and one that sleeps holds up boot). It depends
# on local.target, as dinit-chimera's own services do: boot only waits for
# boot.d services, without ordering them, and early-tmpfs mounts a fresh
# tmpfs over /run/user that would hide the runtime dir made before it. It is
# enabled the same static pre-boot way as OpenRC/sysvinit/runit: a symlink
# into /etc/dinit.d/boot.d (Chimera's own service docs, verbatim: "What
# this does is simply create a symlink in /etc/dinit.d/boot.d" - this is
# the documented, generic dinit enablement mechanism, not Chimera-specific
# tooling). The boot.d directory's existence is only checked, never
# created - on Chimera dinit-chimera already provides it.
# Readiness is polled via "dinitctl status boot", empirically verified
# against a real dinit build (cloned and built davmac314/dinit from source
# in a sandbox, ran it against a live service tree matching this design):
# output is confirmed to be "State: STARTED" on a running/completed
# service, exit code 0 - not assumed from docs.
# No getty conflict exists from dinit-chimera itself: cloned
# chimera-linux/dinit-chimera directly and grepped its full, authoritative
# service list (services/meson.build - every file the package installs,
# 50 total) for getty/agetty - zero matches. "login.target" (previously
# suspected) is confirmed to be a plain synchronization point (type =
# internal, options: runs-on-console) that starts nothing itself.
# A conflict does become real if a third-party image additionally installs
# "nyagetty" (Chimera's standalone agetty), confirmed via its actual
# cports package (main/nyagetty/template.py): post_install() calls
# install_service(..., enable=True) on a milestone that dynamically spawns
# per-tty getty instances - so the milestone symlink is proactively
# removed above; chimera.Containerfile itself never installs nyagetty, so
# this is a no-op today and a real fix for images that do.
# The exec line passes "--container" (a real, documented dinit flag: "run
# in container mode (do not manage system)") - confirmed via "dinit
# --help" against the real build. This isn't needed for dinit to stay
# resident as PID 1 (verified separately with "unshare --pid": a bare
# exec with no flags, actually running as PID 1, correctly stays up as
# the persistent service manager - dinit auto-detects PID 1 same as
# runit-init did). It's added because, unlike systemd (masks host-only
# units via the "container=" env var already set by otter's docker.go/
# podman.go) and OpenRC/runit (self-detect via similar container checks),
# dinit has no equivalent auto-detection found in its source - "--container"
# is the explicit, documented way to tell it the same thing, so it's
# passed rather than relying on default (system-install-assuming) behaviour.
# Arguments:
#   None
# Expected global variables:
#   container_user_name: the container's primary user, for the
#     user-integration service's command
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_dinit()
{
	# If a image installs "nyagetty" alongside dinit-chimera,
	# its package auto-enables this milestone (cports' own install_service
	# helper, called with enable=True, symlinks it into
	# /usr/lib/dinit.d/boot.d unconditionally at package-install time).
	# The milestone itself dynamically spawns per-tty getty instances on
	# demand rather than shipping them as fixed pre-enabled services, so
	# stopping this one symlink from running is sufficient to prevent all
	# of them - same host-getty-conflict concern already handled for
	# systemd/sysvinit/runit. Removing only the enable-symlink, not the
	# service definition at /usr/lib/dinit.d/agetty - fully reversible,
	# and a harmless no-op on today's chimera.Containerfile, which never
	# installs nyagetty.
	rm -f /usr/lib/dinit.d/boot.d/agetty

	# dinit-chimera's early scripts skip hardware setup on their own in
	# containers (DINIT_CONTAINER, set from the container= variable). These
	# still act on what the host owns: udevd on the host's devices, sysctl
	# on its kernel, and the /dev tmpfiles pass on its /dev. A same-named
	# service in /etc/dinit.d overrides the packaged one; an internal
	# service does nothing and still satisfies the services that depend on
	# it. On a shared host network the network managers and avahi
	# (use_host_avahi) are overridden too.
	host_owned="udevd early-sysctl early-tmpfiles-dev"
	if shares_host_network; then
		host_owned="${host_owned} networkmanager dhcpcd iwd wpa_supplicant connman avahi-daemon"
	fi
	for service in ${host_owned}; do
		[ -e "/usr/lib/dinit.d/${service}" ] || continue
		printf '# otter: host-owned, not run in a container\ntype = internal\n' > "/etc/dinit.d/${service}"
	done

	write_user_integration_script
	write_resync_loop_script

	cat << EOF > /etc/dinit.d/otter-user-integration
type = process
command = /usr/local/bin/user-integration-resync
restart = true
$(if [ -e /usr/lib/dinit.d/local.target ] || [ -e /etc/dinit.d/local.target ]; then
		echo 'depends-on = local.target'
	fi)
EOF

	if [ -d /etc/dinit.d/boot.d ]; then
		ln -sf /etc/dinit.d/otter-user-integration /etc/dinit.d/boot.d/otter-user-integration
	fi

	# Wait for dinit's "boot" service (the universal root of the dependency
	# tree) to report started before marking the container ready.
	sh -c "timeout=120 && sleep 1 && while [ \"\${timeout}\" -gt 0 ]; do \
	    dinitctl status boot 2> /dev/null | grep -q 'State: STARTED' && break; \
		echo 'waiting for dinit to come up...\n' && sleep 1 && timeout=\$(( timeout -1 )); \
	done && [ \"\${timeout}\" -gt 0 ] && \
	touch /usr/lib/otter/container.ready && \
	touch /usr/lib/otter/container.bootstrapped && \
	echo container_setup_done || :" &

	if [ -e /usr/bin/dinit ]; then
		exec /usr/bin/dinit --container
	elif [ -e /usr/sbin/dinit ]; then
		exec /usr/sbin/dinit --container
	else
		exec /sbin/dinit --container
	fi
}

# setup_init_generic is the last-resort fallback for any init that ships a
# standard /sbin/init entrypoint but isn't systemd, OpenRC, sysvinit, runit,
# or dinit (all of which are detected and handled by their own dedicated
# functions above).
# It performs no init-specific readiness wait or user-session integration.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   None
setup_init_generic()
{
	touch /usr/lib/otter/container.ready
	touch /usr/lib/otter/container.bootstrapped
	printf "container_setup_done\n"

	# Fallback to standard init path for any init system not specifically
	# detected above
	exec /sbin/init
}

# shutdown_initsystem asks the container's init (PID 1) to shut down the way
# that init expects; `otter stop` runs it before the container manager's own
# stop. The manager stops init containers with SIGRTMIN+3, which only systemd
# understands: openrc-init, runit, sysvinit, BusyBox init and dinit ignore it
# and were killed after the timeout, without running their shutdown.
# Neither does otter-init, PID 1 until it execs the init: a stop in the first
# seconds of a boot waits for the init (up to 15s), rather than have the setup
# killed halfway, and for openrc-init's control FIFO (up to 10s), which it
# opens only once it has booted: until then openrc-shutdown fails, yet exits 0.
# Both waits fit in otter stop's 30s for the init's own shutdown.
# Arguments:
#   None
# Expected global variables:
#   None
# Expected env variables:
#   None
# Outputs:
#   Returns 3 when the manager's own stop is the right way (systemd) or PID 1
#   is not a known init, 1 when openrc-init never opened its control FIFO
shutdown_initsystem()
{
	tries=150
	while [ "$(cat /proc/1/comm 2> /dev/null)" = otter-init ] && [ "${tries}" -gt 0 ]; do
		sleep 0.1
		tries=$((tries - 1))
	done
	case "$(cat /proc/1/comm 2> /dev/null)" in
		openrc-init)
			tries=100
			while [ ! -p /run/openrc/init.ctl ] && [ "${tries}" -gt 0 ]; do
				sleep 0.1
				tries=$((tries - 1))
			done
			[ -p /run/openrc/init.ctl ] || return 1
			openrc-shutdown --poweroff now
			;;
		runit) runit-init 0 ;;
		dinit) dinitctl shutdown ;;
		init)
			if command -v telinit > /dev/null 2>&1; then
				# sysvinit, also under Gentoo's OpenRC
				telinit 0 2> /dev/null && return 0
				# Slackware's init has no control FIFO when it cannot create
				# /dev/initctl in the host's /dev (rootless). Run its
				# runlevel 0 script the way init runs it: halt reads
				# INIT_VERSION and RUNLEVEL to tell it is already in runlevel
				# 0 and powers off instead of calling shutdown. Detached, as
				# the script kills every session but init's.
				[ -x /etc/rc.d/rc.0 ] || return 1
				INIT_VERSION=sysvinit RUNLEVEL=0 \
					setsid /etc/rc.d/rc.0 < /dev/null > /dev/null 2>&1 &
			else
				# BusyBox init powers off on SIGUSR2
				kill -USR2 1
			fi
			;;
		*) return 3 ;;
	esac
}
