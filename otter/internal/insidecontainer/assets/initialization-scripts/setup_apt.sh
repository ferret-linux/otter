# setup_deb_exceptions will create path-excludes for host mounts, dpkg/apt only.
# Arguments:
#   None
# Expected global variables:
#   init: if this is an initful container
#   HOST_MOUNTS_RO: list of readonly mountpoints, to avoid
#   HOST_MOUNTS: list of readwrite mountpoints, to avoid
# Expected env variables:
#   None
# Outputs:
#   None
setup_deb_exceptions()
{
	setup_pkg_manager_hooks

	# In case of an DEB distro, we can specify that our bind_mount directories
	# have to be ignored. This prevents conflicts during package installations.
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	if [ "${init}" -eq 0 ]; then
		# Loop through all the environment vars
		# and export them to the container.
		mkdir -p /etc/dpkg/dpkg.cfg.d/
		printf "" > /etc/dpkg/dpkg.cfg.d/00_otter
		# shellcheck disable=SC2154 # HOST_MOUNTS_RO, HOST_MOUNTS assigned by otter-init before sourcing this file
		for net_mount in ${HOST_MOUNTS_RO} ${HOST_MOUNTS}; do
			printf "path-exclude %s/*\n" "${net_mount}" >> /etc/dpkg/dpkg.cfg.d/00_otter
		done

		# Also we put a hook to clear some critical paths that do not play well
		# with read only filesystems, like Systemd.
		if [ -d "/etc/apt/apt.conf.d/" ]; then
			printf 'DPkg::Pre-Invoke {/etc/otter-pre-hook.sh};\n' > /etc/apt/apt.conf.d/00_otter
			printf 'DPkg::Post-Invoke {/etc/otter-post-hook.sh};\n' >> /etc/apt/apt.conf.d/00_otter
		fi
	fi
}

# setup_apt will upgrade or setup all packages for apt based systems.
# Arguments:
#   None
# Expected global variables:
#   upgrade: if we need to upgrade or not
#   container_additional_packages: additional packages to install during this phase
# Expected env variables:
#   OTTER_IMAGE_VARIANT: internal variant identity (generic/free/nonfree)
# Outputs:
#   None
setup_apt()
{
	export DEBIAN_FRONTEND=noninteractive

	# If we need to upgrade, do it and exit, no further action required.
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	if [ "${upgrade}" -ne 0 ]; then
		apt-get update
		apt-get upgrade -o Dpkg::Options::="--force-confold" -y
		exit
	fi
	if [ ! -f /usr/lib/otter/container.official ]; then
		# In Ubuntu official images, dpkg is configured to ignore locale and docs
		# This however, results in a rather poor out-of-the-box experience
		# So, let's enable them.
		rm -f /etc/dpkg/dpkg.cfg.d/excludes

		apt-get update
		# Check if shell_bin is available in distro's repo. If not we
		# fall back to bash, and we set the SHELL variable to bash so
		# that it is set up correctly for the user. nu has no official
		# apt package, so skip the doomed install attempt entirely.
		if [ "${shell_bin}" = "nu" ]; then
			shell_bin="bash"
		elif ! apt-get install -y "${shell_bin}"; then
			shell_bin="bash"
		fi
		shell_pkg="${shell_bin}"
		distro_id="$(get_distro_id)"
		case "${distro_id}" in
			ubuntu)
				base_deps="
					libva2
					systemd
					libva-drm2
					libva-x11-2
					va-driver-all
					libva-wayland2
				"
				nonfree_deps="
					ubuntu-restricted-addons
					ubuntu-restricted-extras
				"
				;;
			debian)
				base_deps="
					systemd
					libwayland-client0
				"
				nonfree_deps="
					firmware-linux-nonfree
				"
				;;
			devuan)
				base_deps="
					sysvinit
				"
				nonfree_deps="
					firmware-linux-nonfree
				"
				;;
			kali)
				base_deps="
					systemd
					kali-linux-core
					kali-tools-top10
					kali-linux-headless
				"
				nonfree_deps="
					firmware-linux-nonfree
				"
				;;
			*)
				printf "Error: unsupported apt-based distro '%s'.\n" "${distro_id}"
				printf "Error: could not set up base dependencies.\n"
				exit 127
				;;
		esac

		# Additive only: nonfree adds packages on top of the vendor's own
		# components. generic/free never remove or replace anything.
		# shellcheck disable=SC2154 # exported by otter-init
		if [ "${OTTER_IMAGE_VARIANT:-generic}" = "nonfree" ]; then
			if [ "${distro_id}" = "ubuntu" ]; then
				echo "ttf-mscorefonts-installer msttcorefonts/accepted-mscorefonts-eula select true" | debconf-set-selections
			fi
			distro_deps="${base_deps}
				${nonfree_deps}
				intel-media-va-driver-non-free"
		else
			distro_deps="${base_deps}"
		fi
		deps="${distro_deps}
			bc
			mtr
			zip
			zsh
			acl
			bash
			curl
			fish
			less
			lsof
			pigz
			sudo
			time
			tree
			wget
			bzip2
			gnupg
			gpgsm
			rsync
			unrar
			unzip
			xauth
			fuse3
			dialog
			ffmpeg
			gnupg2
			libgl1
			man-db
			passwd
			procps
			tzdata
			libdrm2
			libegl1
			libvpx9
			libxcb1
			locales
			python3
			tcpdump
			hostname
			iproute2
			keyutils
			libopus0
			libx11-6
			libxext6
			manpages
			pipewire
			xwayland
			xz-utils
			xdg-utils
			apt-utils
			diffutils
			findutils
			libflac12
			libkrb5-3
			libvdpau1
			libvulkan1
			libxfixes3
			libxrandr2
			traceroute
			util-linux
			libcap2-bin
			libmp3lame0
			libnss-mdns
			libx264-164
			libx265-199
			libxcursor1
			libxdamage1
			libxrender1
			wireplumber
			${shell_pkg}
			iputils-ping
			libegl-mesa0
			libegl1-mesa
			libglx-mesa0
			libxinerama1
			ncurses-base
			xdg-user-dirs
			libvte-common
			libxkbcommon0
			pipewire-alsa
			pipewire-jack
			libxcomposite1
			openssh-client
			pipewire-pulse
			bash-completion
			libgl1-mesa-dri
			libgl1-mesa-glx
			libwayland-egl1
			mesa-va-drivers
			pinentry-curses
			language-pack-en
			libavcodec-extra
			libnss-myhostname
			libpipewire-0.3-0
			wayland-protocols
			gstreamer1.0-libav
			gstreamer1.0-tools
			libvte-2.9*-common
			libwayland-cursor0
			libwayland-server0
			libxkbcommon-x11-0
			xdg-desktop-portal
			mesa-vulkan-drivers
			gstreamer1.0-pipewire
			gstreamer1.0-plugins-bad
			gstreamer1.0-plugins-base
			gstreamer1.0-plugins-good
			gstreamer1.0-plugins-ugly
		"
		# shellcheck disable=SC2086,2046
		apt-get install -y $(apt-cache show ${deps} 2> /dev/null | grep "Package:" | sort -u | cut -d' ' -f2-)
	fi

	# In case the locale is not available, install it
	# will ensure we don't fallback to C.UTF-8
	# shellcheck disable=SC2154 # assigned by otter-init before sourcing this file
	# shellcheck disable=SC2016 # sed replacement uses literal backslashes
	host_locale_pattern="$(printf '%s' "${HOST_LOCALE}" | sed 's/[][\.*^$()+{}|\\&/]/\\&/g')"
	available_locales="$(locale -a 2>/dev/null || :)"
	if [ -e /etc/locale.gen ] && {
		! printf '%s\n' "${available_locales}" | grep -i en_us.utf8 >/dev/null ||
		! printf '%s\n' "${available_locales}" | grep -Fi "$(printf '%s' "${HOST_LOCALE}" | tr -d '-')" >/dev/null
	}; then
		sed -i "s|#.*en_US.UTF-8|en_US.UTF-8|g" /etc/locale.gen
		sed -i "s|#.*${host_locale_pattern}|${host_locale_pattern}|g" /etc/locale.gen
		locale-gen
		update-locale LC_ALL="${HOST_LOCALE}" LANG="${HOST_LOCALE}"
		dpkg-reconfigure locales
	fi

	# Ensure we have tzdata installed and populated, sometimes container
	# images blank the zoneinfo directory, so we reinstall the package to
	# ensure population
	if [ ! -e /usr/share/zoneinfo/UTC ]; then
		apt-get --reinstall install tzdata
	fi

	# Install additional packages passed at otter create time
	if [ -n "${container_additional_packages}" ]; then
		# Otter images are built without APT lists and skip the refresh
		# above, so fetch them before resolving the requested packages.
		if [ -f /usr/lib/otter/container.official ]; then
			apt-get update
		fi
		# shellcheck disable=SC2086
		apt-get install -y ${container_additional_packages}
	fi

	# Make APT return to normal so it works as intended for user
	unset DEBIAN_FRONTEND
}
