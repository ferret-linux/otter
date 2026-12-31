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

# Pre-create otter dirs
COPY images/scripts/setup-common.sh /tmp/setup-common.sh
RUN sh /tmp/setup-common.sh

# Add otter image identifiers
RUN touch /usr/lib/otter/container.opensuse

# Configure zypper to install recommended packages and docs
RUN mkdir -p /etc/zypp/zypp.conf.d \
    && echo -e "[main]\nsolver.onlyRequires = false\nrpm.install.excludedocs = no" \
    > /etc/zypp/zypp.conf.d/99-otter.conf

# Lock parallel-printer-support as it can't be installed in rootless containers
RUN zypper al parallel-printer-support

# Enable the full Packman repo and VideoLAN for nonfree builds. Packman
# supplies the patent-encumbered codecs, libraries and media tools that the
# default repos omit; VideoLAN is the only source of libdvdcss2. URLs are
# derived from /etc/os-release so the dynamic base tags keep working without
# pinning Leap or Tumbleweed. VideoLAN gets a lower priority so Packman wins
# for packages both repos provide. VideoLAN currently has no aarch64 repo, so
# nonfree arm64 builds fail early rather than silently producing a subset.
RUN set -eu; \
    case "${TAG:-}" in \
        *-nonfree) \
            . /etc/os-release; \
            case "$(uname -m)" in \
                x86_64) ;; \
                *) echo "ERROR: openSUSE nonfree repositories do not support $(uname -m)" >&2; exit 1 ;; \
            esac; \
            case "${ID}" in \
                opensuse-leap) \
                    packman_url="https://ftp.gwdg.de/pub/linux/misc/packman/suse/openSUSE_Leap_${VERSION_ID}"; \
                    videolan_url="https://download.videolan.org/SuSE/${VERSION_ID}"; \
                    ;; \
                opensuse-tumbleweed) \
                    packman_url="https://ftp.gwdg.de/pub/linux/misc/packman/suse/openSUSE_Tumbleweed"; \
                    videolan_url="https://download.videolan.org/SuSE/Tumbleweed"; \
                    ;; \
                *) \
                    echo "ERROR: unsupported openSUSE ID: ${ID}" >&2; \
                    exit 1; \
                    ;; \
            esac; \
            zypper -n install -y gpg2; \
            rpm --import "${packman_url}/repodata/repomd.xml.key"; \
            zypper -n ar -f -c -p 90 "${packman_url}" packman; \
            curl -fsSL -o /tmp/videolan.key "${videolan_url}/repodata/repomd.xml.key"; \
            gpg --show-keys --with-colons /tmp/videolan.key \
                | grep -q '^fpr:::::::::BC8D780DE3308581B2E0708533DE8FB7C8DA93D2:$'; \
            rpm --import /tmp/videolan.key; \
            rm -f /tmp/videolan.key; \
            zypper -n ar -f -c -p 95 "${videolan_url}" videolan; \
            ;; \
    esac

# Refresh metadata before the validator queries the repositories, so stale
# cache cannot hide renamed or missing packages on dynamic base tags.
RUN zypper --non-interactive refresh

# Leap 16.1 images can ship patterns-base-fips, which conditionally pulls in
# crypto-policies-scripts and forces a downgrade of the vendor-provided
# crypto-policies package when openssh-clients is installed. Locking the
# pattern is not enough; it must be removed before validating packages.
RUN if rpm -q patterns-base-fips >/dev/null 2>&1; then \
        zypper --non-interactive remove -y patterns-base-fips; \
    fi

# Run package install script
COPY images/scripts/pkg-validator.sh /tmp/pkg-validator.sh

# Install the requested packages, update the system, remove unneeded packages
# while preserving locked/protected packages, and clean Zypper metadata in the
# same layer. Nonfree builds add the Packman codec/media stack and VideoLAN's
# DVD CSS library.
RUN set -eu; \
    case "${TAG:-}" in \
        *-nonfree) extra_packages="gstreamer-plugins-bad-codecs gstreamer-plugins-ugly-codecs libx264-165 libfdk-aac2 libaacs0 libdvdcss2 vlc vlc-codecs" ;; \
        *) extra_packages="" ;; \
    esac; \
    . /etc/os-release; \
    case "${ID}" in \
        opensuse-tumbleweed) \
            python_pkg="$(zypper -n -q se -t package -s python3 | sed -n 's/^[^|]*|[[:space:]]*\(python3[0-9][0-9]\)[[:space:]]*|.*/\1/p' | sort -u | sort -V | tail -1)"; \
            ;; \
        *) python_pkg="python3" ;; \
    esac; \
    [ -n "${python_pkg}" ] || { echo "ERROR: no python3 package found in repos" >&2; exit 1; }; \
    package_list="$(sh /tmp/pkg-validator.sh --pkgmgr zypper -- \
    bc \
    zsh \
    man \
    mtr \
    pam \
    zip \
    acl \
    fish \
    bash \
    curl \
    fuse3 \
    zypper \
    less \
    lsof \
    pigz \
    sudo \
    time \
    tree \
    wget \
    Mesa \
    bzip2 \
    gpg2 \
    glibc \
    rsync \
    unzip \
    words \
    xauth \
    procps \
    shadow \
    ffmpeg \
    libva2 \
    iputils \
    ncurses \
    systemd \
    ${python_pkg} \
    libvpx2 \
    wayland \
    libdrm2 \
    Mesa-dri \
    hostname \
    keyutils \
    nss-mdns \
    pinentry \
    timezone \
    pipewire \
    libopus0 \
    xwayland \
    xdg-utils \
    diffutils \
    findutils \
    man-pages \
    pam-extra \
    gstreamer \
    libFLAC12 \
    libvulkan1 \
    glibc-i18n \
    util-linux \
    mesa-libva \
    wireplumber \
    libx264-164 \
    libx265-215 \
    glibc-locale \
    xdg-user-dirs \
    pipewire-jack \
    pipewire-alsa \
    glibc-i18ndata \
    libwayland-egl1 \
    bash-completion \
    libvulkan_intel \
    openssh-clients \
    libvulkan_radeon \
    glibc-locale-base \
    xdg-desktop-portal \
    libwayland-server0 \
    libwayland-client0 \
    system-group-wheel \
    util-linux-systemd \
    intel-media-driver \
    libva-intel-driver \
    glibc-locale-source \
    pipewire-pulseaudio \
    gstreamer-plugins-bad \
    gstreamer-plugins-base \
    gstreamer-plugins-good \
    gstreamer-plugins-ugly \
    gstreamer-plugins-libav \
    ${extra_packages})"; \
    [ -n "${package_list}" ] || { echo "ERROR: no valid packages to install" >&2; exit 1; }; \
    zypper -n install --auto-agree-with-licenses -y \
    --allow-downgrade --allow-vendor-change \
    ${package_list} || { \
        rc=${?}; \
        if [ "${rc}" -lt 100 ] || [ "${rc}" -ge 200 ] || [ "${rc}" -eq 105 ]; then \
            echo "ERROR: zypper install failed with exit code ${rc}" >&2; \
            exit "${rc}"; \
        fi; \
        echo "zypper install exited ${rc} (informational); continuing"; \
    }; \
    zypper --non-interactive update -y --auto-agree-with-licenses; \
    protected_packages="zypper rpm bash glibc ${python_pkg} ${package_list}"; \
    locked_packages="$(zypper --non-interactive locks | awk -F'|' '/^[0-9]+/ {gsub(/^[ \t]+|[ \t]+$/, "", $2); print $2}')"; \
    protected_packages="${protected_packages} ${locked_packages}"; \
    unneeded="$(zypper --non-interactive packages --unneeded -i | awk -F'|' '/^i/ {gsub(/^[ \t]+|[ \t]+$/, "", $3); print $3}')"; \
    orphans="$(printf '%s\n' ${unneeded} | awk -v protected="${protected_packages}" 'BEGIN {n = split(protected, list, /[[:space:]]+/); for (i = 1; i <= n; i++) if (list[i] != "") keep[list[i]] = 1} $0 != "" && !($0 in keep)')"; \
    if [ -n "${orphans}" ]; then \
        zypper --non-interactive rm -y ${orphans}; \
    else \
        echo "No unneeded packages to remove."; \
    fi && \
    zypper --non-interactive clean && \
    zypper clean --all \
    && rm -rf \
    /var/cache/zypp/* \
    /var/log/* \
    /var/tmp/*

# Locale setup — glibc-locale (installed via pkg script) pre-builds locales on Leap;
# localedef requires glibc-i18ndata charmap files which are not available on Leap 15.x
RUN echo "LANG=en_US.UTF-8" > /etc/locale.conf

# Timezone default
RUN ln -sf /usr/share/zoneinfo/UTC /etc/localtime \
    && echo "UTC" > /etc/timezone

# Ensure a python3 binary is resolvable (Wolfi ships versioned
# python3.X only, no unversioned symlink)
COPY images/scripts/python-fix.sh /tmp/python-fix.sh
RUN sh /tmp/python-fix.sh

# Install gum (static binary, amd64/arm64) into otter's helpers dir.
# Requires curl, so this must come after curl is installed above.
COPY images/scripts/install-gum.sh /tmp/install-gum.sh
RUN sh /tmp/install-gum.sh

# Install host-spawn (static binary, amd64/arm64) for host D-Bus/session integration.
COPY images/scripts/install-host-spawn.sh /tmp/install-host-spawn.sh
RUN sh /tmp/install-host-spawn.sh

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
