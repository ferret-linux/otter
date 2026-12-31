# SPDX-License-Identifier: GPL-3.0-only
#
# This file is part of the otter project:
#    https://github.com/reynard-linux/otter
# Copyright (C) 2026 otter contributors

ARG IMAGE
FROM ${IMAGE}

ARG OTTER_BUILD_NUMBER
LABEL otter.image_build=${OTTER_BUILD_NUMBER}
ARG TAG
ARG DEBIAN_FRONTEND=noninteractive

# Pre-create otter dirs
COPY images/scripts/setup-common.sh /tmp/setup-common.sh
RUN sh /tmp/setup-common.sh

# Add otter image identifiers
RUN touch /usr/lib/otter/container.ubuntu

# Re-enable locale and docs
RUN rm -f /etc/dpkg/dpkg.cfg.d/excludes

# Accept the Microsoft fonts EULA and prepare the update-notifier download
# directory for nonfree builds only. Acceptance must happen before the font
# package is installed; otherwise a download timeout leaves dpkg in a broken
# half-configured state.
RUN set -eu; \
    case "${TAG:-}" in \
        *-nonfree) \
            echo "ttf-mscorefonts-installer msttcorefonts/accepted-mscorefonts-eula select true" | debconf-set-selections; \
            id _apt >/dev/null 2>&1 || { echo "ERROR: _apt user is required for mscorefonts downloads" >&2; exit 1; }; \
            mkdir -p /var/lib/update-notifier/package-data-downloads/partial; \
            chown _apt:root /var/lib/update-notifier/package-data-downloads/partial; \
            chmod 0700 /var/lib/update-notifier/package-data-downloads/partial; \
            ;; \
    esac

# Upgrade the base system before optional font downloads so a later upgrade
# cannot re-trigger the mscorefonts downloader after it has succeeded.
RUN set -eux; \
    apt-get update && \
    apt-get upgrade -y

# Install Microsoft core fonts in an isolated, retried step for nonfree builds.
# Keeping this separate from the main package transaction contains flaky
# SourceForge mirror failures and prevents a half-configured dpkg state from
# breaking the rest of the image build.
RUN set -eu; \
    case "${TAG:-}" in \
        *-nonfree) \
            installed=0; \
            for attempt in 1 2 3 4; do \
                echo "Installing ttf-mscorefonts-installer (attempt ${attempt}, retry $((attempt - 1))/3)"; \
                if apt-get install -y --no-install-recommends ttf-mscorefonts-installer && \
                   dpkg-query -W -f='${Status}' ttf-mscorefonts-installer 2>/dev/null | grep -q 'install ok installed'; then \
                    installed=1; \
                    break; \
                fi; \
                echo "ttf-mscorefonts-installer attempt ${attempt} failed" >&2; \
                apt-get purge -y ttf-mscorefonts-installer >/dev/null 2>&1 || true; \
                dpkg --purge --force-remove-reinstreq ttf-mscorefonts-installer >/dev/null 2>&1 || true; \
                rm -f /var/lib/update-notifier/package-data-downloads/ttf-mscorefonts-installer*; \
                rm -rf /var/lib/update-notifier/package-data-downloads/partial/*; \
            done; \
            if [ "${installed}" -ne 1 ]; then \
                echo "ERROR: failed to install ttf-mscorefonts-installer after 3 retries" >&2; \
                exit 1; \
            fi; \
            ;; \
    esac

# Run package install script
COPY images/scripts/pkg-validator.sh /tmp/pkg-validator.sh

# Install the requested packages and clean APT metadata/cache in the same
# layer. The base system was upgraded before the optional font install above.
RUN set -eux; \
    case "${TAG:-}" in \
        *-nonfree) extra_packages="ubuntu-restricted-extras ubuntu-restricted-addons gstreamer1.0-plugins-ugly" ;; \
        *) extra_packages="" ;; \
    esac; \
    apt-get install -y --no-install-suggests $(sh /tmp/pkg-validator.sh --pkgmgr apt -- \
        bc \
        mtr \
        zip \
        zsh \
        acl \
        bash \
        curl \
        fish \
        less \
        lsof \
        pigz \
        sudo \
        time \
        tree \
        wget \
        bzip2 \
        gnupg \
        gpgsm \
        rsync \
        unzip \
        xauth \
        fuse3 \
        dialog \
        libgl1 \
        libva2 \
        man-db \
        passwd \
        procps \
        tzdata \
        libegl1 \
        locales \
        python3 \
        systemd \
        tcpdump \
        hostname \
        iproute2 \
        keyutils \
        manpages \
        xz-utils \
        pipewire \
        xdg-utils \
        apt-utils \
        diffutils \
        findutils \
        libkrb5-3 \
        libva-drm2 \
        libvulkan1 \
        traceroute \
        util-linux \
        wireplumber \
        libcap2-bin \
        libnss-mdns \
        libva-x11-2 \
        iputils-ping \
        libegl-mesa0 \
        libglx-mesa0 \
        ncurses-base \
        xdg-user-dirs \
        libvte-common \
        pipewire-alsa \
        pipewire-jack \
        va-driver-all \
        libva-wayland2 \
        openssh-client \
        pipewire-pulse \
        bash-completion \
        mesa-va-drivers \
        pinentry-curses \
        language-pack-en \
        libnss-myhostname \
        libpipewire-0.3-0 \
        gstreamer1.0-libav \
        xdg-desktop-portal \
        mesa-vulkan-drivers \
        gstreamer1.0-pipewire \
        gstreamer1.0-plugins-bad \
        gstreamer1.0-plugins-base \
        gstreamer1.0-plugins-good \
        ${extra_packages}) && \
    apt-get autoremove -y && \
    apt-get autoclean && \
    apt-get clean && \
    rm -rf \
    /var/lib/apt/lists/* \
    /var/log/* \
    /var/tmp/*

# Install gum (static binary, amd64/arm64) into otter's helpers dir.
# Requires curl, so this must come after curl is installed above.
COPY images/scripts/install-gum.sh /tmp/install-gum.sh
RUN sh /tmp/install-gum.sh

# Install host-spawn (static binary, amd64/arm64) for host D-Bus/session integration.
COPY images/scripts/install-host-spawn.sh /tmp/install-host-spawn.sh
RUN sh /tmp/install-host-spawn.sh

# Locale setup
RUN sed -i "s|# en_US.UTF-8|en_US.UTF-8|g" /etc/locale.gen \
    && locale-gen \
    && update-locale LANG=en_US.UTF-8

# Timezone default
RUN ln -sf /usr/share/zoneinfo/UTC /etc/localtime \
    && echo "UTC" > /etc/timezone

# Ensure a python3 binary is resolvable (Wolfi ships versioned
# python3.X only, no unversioned symlink)
COPY images/scripts/python-fix.sh /tmp/python-fix.sh
RUN sh /tmp/python-fix.sh

# Static-binary backstop for fish/nushell where the distro's own package
# manager doesn't carry them (checked via command -v inside the script).
COPY images/scripts/install-shell.sh images/scripts/github-api.sh /tmp/
RUN --mount=type=secret,id=github_token sh /tmp/install-shell.sh fish nu

# Silence fish/nushell startup & welcome messages (see silence-shell.sh).
COPY images/scripts/silence-shell.sh /tmp/silence-shell.sh
RUN sh /tmp/silence-shell.sh

# Install starship (static musl binary, amd64/arm64) into
# /usr/local/bin. Official images only.
COPY images/scripts/install-starship.sh /tmp/install-starship.sh
RUN sh /tmp/install-starship.sh

# Ship the default otter starship integration config.
COPY images/scripts/starship.toml /usr/lib/otter/helpers/starship.toml