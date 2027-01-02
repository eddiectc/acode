# syntax=docker/dockerfile:1

# acode for the local compose stack: Go and Rust toolchains, the Godot engine
# rendering headlessly on Wayland (cage with Mesa software rendering), the
# GDScript toolkit (gdtoolkit), Blender for headless 3D asset export, ffmpeg
# for frame-to-clip encoding, the released binary, the GitHub CLI, the Go
# check tools, and opt-in (GODOT_ANDROID_EXPORT) the Android export toolchain,
# so the agent can build, test, lint, and push the workspace it edits. The
# published image stays toolchain-free; this one is a build environment. See
# docs/container.md section 6.
ARG ACODE_IMAGE=ghcr.io/eddiectc/acode:latest

# Whether the Android export toolchain is built in. It is several GB, so it is
# off unless a machine opts in (compose.local.yaml): it adds the Rust Android
# targets in the rust stage below and the JDK plus Android SDK in the final
# stage. Declared before the first FROM so the rust stage can see it.
ARG GODOT_ANDROID_EXPORT=0

# The tag lives in the ARG default above, which hadolint cannot see through.
# hadolint ignore=DL3006
FROM ${ACODE_IMAGE} AS release

# Rust comes from the image the Rust project publishes, not from a rustup
# download in a RUN: the tag is the pin, and only the two toolchain directories
# are copied, so the operating system below stays the golang one. The slim
# variant's own apt packages are not copied with them; the golang base image
# installs gcc, libc6-dev, make, and pkgconf itself, which a crate with a build
# script or a C dependency links against.
FROM rust:1.100.1-slim-trixie AS rust

# rustup's minimal profile is rustc, cargo, and the standard library, with no
# clippy and no rustfmt, so `cargo clippy` and `cargo fmt --check` would fail on
# a missing component. The image makes its toolchain directories world-writable
# before this RUN, and the copy below keeps those mode bits, which is also what
# lets the image user add a component or a target without a rebuild. The
# Android targets stand beside them, gated the same way: aarch64 for a real
# device, x86_64 for an emulator, and nothing when the gate is off.
ARG GODOT_ANDROID_EXPORT
RUN set -eux; \
    rustup component add clippy rustfmt; \
    if [ "${GODOT_ANDROID_EXPORT}" = "1" ]; then \
      rustup target add aarch64-linux-android x86_64-linux-android; \
    fi; \
    rustc --version; cargo --version; cargo clippy --version; cargo fmt --version

FROM golang:1.27.5-trixie

# The image user; a host UID/GID other than 1000 builds with --build-arg, and
# rootless Podman maps the caller with compose.podman.yaml. Do not reuse a base
# image ID: GID 100 is Debian's `users` group.
ARG UID=1000
ARG GID=1000

# Selects the gh .deb for the platform being built. BuildKit defines it; the
# classic builder leaves it empty and the RUN falls back to dpkg's name for the
# host. Only amd64 and arm64 matter: those are the platforms acode publishes
# images for, and the two whose gh release assets are named linux_amd64 and
# linux_arm64.
ARG TARGETARCH
ARG GH_VERSION=2.105.0

# The Godot release the image carries, and whether it also carries the export
# templates. The version is the release tag, so the project a workspace holds
# has to be on the same minor: a newer editor offers to upgrade it on first
# open. The templates are off by default because they are around 2 GB installed
# for every platform, and the editor alone imports, runs, and tests a project.
ARG GODOT_VERSION=4.8-stable
ARG GODOT_EXPORT_TEMPLATES=0

# The Blender release the image carries, from Blender's official tarball.
# Blender publishes a Linux x64 build only, so the stack image is amd64 only
# and the RUN below fails on another architecture. The hash is compared
# against the release's own .sha256 list rather than typed in, the way the
# Godot step uses its list.
ARG BLENDER_VERSION=5.2.6

# The Android export toolchain, when GODOT_ANDROID_EXPORT=1 (see the RUN
# below): a pinned Temurin JDK 17, because trixie ships no openjdk-17 package
# and Godot 4.8 requires Java 17; the Google commandline-tools build whose
# sdkmanager is still the classic tool (newer builds replace it with a shim
# that looks for a sibling `android` binary and fails through a symlink), its
# SHA1 from Google's repository index; and the SDK component versions the
# 4.8-stable source and docs pin (platform 36, build-tools 36.1.0, NDK r29,
# CMake 3.22.1). Bumping GODOT_VERSION past a minor that changes those pins
# means bumping them here too.
ARG GODOT_ANDROID_EXPORT
ARG TEMURIN_VERSION=17.0.21.1+2
ARG CMDLINE_TOOLS_BUILD=14742923
ARG CMDLINE_TOOLS_SHA1=48833c34b761c10cb20bcd16582129395d121b27
ARG ANDROID_PLATFORM=36
ARG ANDROID_BUILD_TOOLS_VERSION=36.1.0
ARG ANDROID_CMAKE_VERSION=3.22.1
ARG ANDROID_NDK_VERSION=29.0.14206865

# The GDScript toolkit (gdlint, gdformat, gdparse) for Godot 4 projects,
# installed with pip below.
ARG GDTOOLKIT_VERSION=4.8.0

# The check tools of docs/coding-standard.md section 8, at the versions
# .github/workflows/ci.yml installs, so `make dod` here and CI run the same
# formatter, linter, and vulnerability scan. Bump them together.
ARG GOIMPORTS_VERSION=v0.52.0
ARG GOLANGCI_LINT_VERSION=v2.15.0
ARG GOVULNCHECK_VERSION=v1.9.0

# Only the file is needed, not the release image's base: buildpack-deps:scm
# already supplies /bin/sh, git, an SSH client, the CA certificates, curl, and
# dpkg.
COPY --from=release /usr/local/bin/acode /usr/local/bin/acode

# The packages that base does not supply. unzip and xz-utils are used only at
# build time: they open the Godot release zip and template pack and the Blender
# release tarball below. libfontconfig1 is run time: the
# engine opens it with dlopen for system font lookup, and without it every
# headless import prints "Unable to load fontconfig, system font support is
# disabled". cage and Mesa are Godot's display and software renderers: cage
# is a one-client wlroots compositor run on its headless backend, so Godot
# renders through its Wayland driver — the driver a Wayland desktop runs —
# with no host display; libgl1-mesa-dri with libegl1 and libegl-mesa0 (the
# EGL loader and its Mesa vendor) is the OpenGL llvmpipe stack,
# libwayland-egl1 and libwayland-cursor0 are the client libraries the
# engine dlopens for OpenGL-on-Wayland and cursors, and libvulkan1 with
# mesa-vulkan-drivers is Vulkan lavapipe. So a Godot project can render real
# frames for screenshot evidence instead of the dummy headless driver, which
# produces no pixels. cage, not weston: trixie's weston pulls libweston's
# RDP, PipeWire, and GStreamer backends (191 additional packages) for a
# general desktop this image never runs, where cage adds about 50 packages
# over the Mesa set. cage pulls xwayland via wlroots, started lazily only
# for X11 clients and never by a Wayland capture. This
# stays in the stack image, like the Godot binary it serves: the published
# image carries no toolchain. The rendering packages are about 300 MiB
# installed, mostly LLVM behind llvmpipe and lavapipe: a one-off cost of
# this locally built image, unlike the published one every workspace pulls.
# Individual Debian package versions are not pinned, for the
# reason the published Dockerfile gives: the base image digest is the control.
# python3-pip supplies pip3 for the gdtoolkit install below: the golang base
# carries python3 itself but no pip module. ffmpeg encodes captured frames into
# clips. Blender bundles most of its shared libraries in /opt/blender; the
# cage/Mesa packages above provide the X11, GL, Vulkan, and xkbcommon libraries
# it links, and libxi6, libxfixes3, and libopengl0 are the three it needs that
# set does not supply. Debian installs fd-find as fdfind; expose fd on PATH too.
# hadolint ignore=DL3008
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libfontconfig1 unzip xz-utils python3-pip ffmpeg \
      cage libgl1-mesa-dri libegl1 libegl-mesa0 \
      libvulkan1 mesa-vulkan-drivers \
      libwayland-egl1 libwayland-cursor0 libxkbcommon0 \
      libxi6 libxfixes3 libopengl0 \
      ripgrep fd-find jq \
 && ln -s /usr/bin/fdfind /usr/local/bin/fd \
 && rm -rf /var/lib/apt/lists/*

# The user, its HOME, the state directory, the cache directories of
# docs/container.md section 3, and the mount targets the stack binds into. A
# golang base sets GOPATH to root-owned /go, and Go keeps the checksum
# database's signed tree head in $GOPATH/pkg/sumdb, outside the module-cache
# volume, so every level of the user's GOPATH is listed here and the final ENV
# points GOPATH at it. install -d applies ownership to each operand, not to the
# parents it has to create, so one line per level is what makes the tree
# writable. The two Rust homes and the cargo registry cache directory under
# .cargo are created under HOME and owned by the user, because the COPY below
# merges into an existing directory and keeps that ownership: rustup and cargo
# have to create entries in them, while the toolchain files the copy brings
# stay root-owned. The registry directory is the mountpoint for the cache
# volume of docs/container.md section 3.
USER root
RUN groupadd --gid "${GID}" acode \
 && useradd --uid "${UID}" --gid "${GID}" --create-home \
      --home-dir /home/acode --shell /bin/bash acode \
 && install -d -o "${UID}" -g "${GID}" -m 0700 /home/acode/.acode \
 && install -d -o "${UID}" -g "${GID}" -m 0755 /home/acode/.cache \
 && install -d -o "${UID}" -g "${GID}" -m 0755 /home/acode/.cache/go-build \
 && install -d -o "${UID}" -g "${GID}" -m 0755 \
      /home/acode/go \
      /home/acode/go/bin \
      /home/acode/go/pkg \
      /home/acode/go/pkg/mod \
      /home/acode/go/pkg/sumdb \
 && install -d -o "${UID}" -g "${GID}" -m 0755 /workspace \
 && install -d -o "${UID}" -g "${GID}" -m 0700 /home/acode/.config \
 && install -d -o "${UID}" -g "${GID}" -m 0755 \
      /home/acode/.local \
      /home/acode/.local/share \
      /home/acode/.local/share/godot \
      /home/acode/.local/share/godot/export_templates \
 && install -d -o "${UID}" -g "${GID}" -m 0755 \
      /home/acode/.rustup /home/acode/.cargo /home/acode/.cargo/registry

# gh, from the release .deb rather than apt-get: trixie ships 2.46.0, which the
# CLI maintainers call broken. The checksum comes from the release's own list
# rather than a hash typed here, because it differs per architecture. /etc/gitconfig
# is root-owned, so a tool call cannot rewrite the credential helper that lets an
# https push over github.com use the same login; the blank helper first clears
# anything inherited, as `gh auth setup-git` does.
RUN set -eux; \
    arch="${TARGETARCH:-$(dpkg --print-architecture)}"; \
    base="https://github.com/cli/cli/releases/download/v${GH_VERSION}"; \
    deb="gh_${GH_VERSION}_linux_${arch}.deb"; \
    dir="$(mktemp -d)"; \
    curl -fsSLo "${dir}/${deb}" "${base}/${deb}"; \
    curl -fsSLo "${dir}/gh_checksums.txt" "${base}/gh_${GH_VERSION}_checksums.txt"; \
    grep " ${deb}\$" "${dir}/gh_checksums.txt" > "${dir}/gh.sha256"; \
    (cd "${dir}" && sha256sum -c gh.sha256); \
    dpkg -i "${dir}/${deb}"; \
    rm -rf "${dir}"; \
    gh --version; \
    git config --system credential.https://github.com.helper ''; \
    git config --system --add credential.https://github.com.helper '!gh auth git-credential'

# Godot, from the release zip rather than a distribution package, because trixie
# ships no Godot at all. Imports and editor checks run `--headless`; rendering
# a project's frames runs non-headless under cage's headless Wayland backend
# (the render smoke below). The hash is compared
# against the release's own SHA512-SUMS.txt rather than typed in, the way the gh
# step uses its list, because it differs per architecture; the same list covers
# the template pack when that is enabled. The templates land where the engine
# looks for them: the directory is named by the pack's own version.txt, which is
# what the editor derives from its version, and a mismatch there is an export
# that cannot find its templates. The pack is unpacked and dropped in this one
# RUN so the 1.3 GB download never reaches a layer.
RUN set -eux; \
    arch="${TARGETARCH:-$(dpkg --print-architecture)}"; \
    case "${arch}" in \
      amd64) garch=x86_64 ;; \
      arm64) garch=arm64 ;; \
      *) echo "godot: no release binary for ${arch}" >&2; exit 1 ;; \
    esac; \
    base="https://github.com/godotengine/godot/releases/download/${GODOT_VERSION}"; \
    zip="Godot_v${GODOT_VERSION}_linux.${garch}.zip"; \
    dir="$(mktemp -d)"; \
    curl -fsSLo "${dir}/${zip}" "${base}/${zip}"; \
    curl -fsSLo "${dir}/SHA512-SUMS.txt" "${base}/SHA512-SUMS.txt"; \
    want="$(awk -v f="${zip}" '($2 == f) { print $1 }' "${dir}/SHA512-SUMS.txt")"; \
    got="$(sha512sum "${dir}/${zip}")"; \
    test -n "${want}"; \
    test "${want}" = "${got%% *}"; \
    unzip -q "${dir}/${zip}" -d "${dir}/unpack"; \
    install -m 0755 "${dir}/unpack/Godot_v${GODOT_VERSION}_linux.${garch}" \
      /usr/local/bin/godot; \
    if [ "${GODOT_EXPORT_TEMPLATES}" = "1" ]; then \
      tpz="Godot_v${GODOT_VERSION}_export_templates.tpz"; \
      curl -fsSLo "${dir}/${tpz}" "${base}/${tpz}"; \
      want="$(awk -v f="${tpz}" '($2 == f) { print $1 }' "${dir}/SHA512-SUMS.txt")"; \
      got="$(sha512sum "${dir}/${tpz}")"; \
      test -n "${want}"; \
      test "${want}" = "${got%% *}"; \
      unzip -q "${dir}/${tpz}" -d "${dir}/templates"; \
      ver="$(cat "${dir}/templates/templates/version.txt")"; \
      dest="/home/acode/.local/share/godot/export_templates/${ver}"; \
      install -d -o "${UID}" -g "${GID}" -m 0755 "${dest}"; \
      mv "${dir}/templates/templates"/* "${dest}/"; \
      chown -R "${UID}:${GID}" "${dest}"; \
      test -f "${dest}/linux_release.${garch}"; \
    fi; \
    rm -rf "${dir}"; \
    godot --headless --version

# Blender, from the official release tarball rather than a distribution
# package: trixie ships no Blender, and the official build embeds its own
# Python, which is not wired to the system python3 the gdtoolkit step uses.
# Only a Linux x64 tarball is published, so the stack image builds on amd64
# only and fails here on another architecture with the reason. The hash is
# compared against the release's own .sha256 list rather than typed in, the
# way the Godot step uses its list. The tarball is unpacked and dropped in
# this one RUN so the download never reaches a layer.
RUN set -eux; \
    arch="${TARGETARCH:-$(dpkg --print-architecture)}"; \
    if [ "${arch}" != "amd64" ]; then \
      echo "blender: no official linux-${arch} release; build on amd64" >&2; \
      exit 1; \
    fi; \
    series="${BLENDER_VERSION%.*}"; \
    base="https://download.blender.org/release/Blender${series}"; \
    txz="blender-${BLENDER_VERSION}-linux-x64.tar.xz"; \
    dir="$(mktemp -d)"; \
    curl -fsSLo "${dir}/${txz}" "${base}/${txz}"; \
    curl -fsSLo "${dir}/blender-${BLENDER_VERSION}.sha256" \
      "${base}/blender-${BLENDER_VERSION}.sha256"; \
    want="$(awk -v f="${txz}" '($2 == f) { print $1 }' \
      "${dir}/blender-${BLENDER_VERSION}.sha256")"; \
    got="$(sha256sum "${dir}/${txz}")"; \
    test -n "${want}"; \
    test "${want}" = "${got%% *}"; \
    tar -xJf "${dir}/${txz}" -C /opt; \
    mv "/opt/blender-${BLENDER_VERSION}-linux-x64" /opt/blender; \
    ln -s /opt/blender/blender /usr/local/bin/blender; \
    rm -rf "${dir}"; \
    blender --background --version

# The Android export toolchain, when GODOT_ANDROID_EXPORT=1: Temurin JDK 17
# and the Android SDK at /opt/android-sdk, with licenses accepted here so
# nothing prompts or downloads at run time. java, javac, keytool, adb, and
# sdkmanager are symlinked into /usr/local/bin because a run_command child
# gets only the allowlisted environment (docs/container.md section 5):
# JAVA_HOME and ANDROID_HOME set here would never reach a tool call, while
# PATH does. The SDK tree is chowned to the image user, like the Rust homes,
# so a later sdkmanager install from a tool call can write into it.
# Godot itself reads the SDK paths from its editor settings, which
# the last RUN seeds. Only amd64: Google publishes no linux-arm64 host tools
# for build-tools or the NDK, so an arm64 build would ship a toolchain whose
# clang cannot run. platform-tools is unversioned because that is the only
# package path Google publishes for it; sdkmanager installs the current
# stable revision and verifies every package against its repository index.
# The downloads stay in the one RUN and are deleted with it, like the
# template pack above, so neither the JDK tarball nor the tools zip reaches
# a layer. Exporting also needs the templates: set GODOT_EXPORT_TEMPLATES=1
# beside this gate (compose.local.yaml.example shows both).
RUN set -eux; \
    if [ "${GODOT_ANDROID_EXPORT}" = "1" ]; then \
      arch="${TARGETARCH:-$(dpkg --print-architecture)}"; \
      if [ "${arch}" != "amd64" ]; then \
        echo "godot-android: no linux-${arch} SDK/NDK host tools; build on amd64" >&2; \
        exit 1; \
      fi; \
      if [ "${GODOT_EXPORT_TEMPLATES}" != "1" ]; then \
        echo "godot-android: GODOT_EXPORT_TEMPLATES is off; an Android export also needs it" >&2; \
      fi; \
      dir="$(mktemp -d)"; \
      printf %s "${TEMURIN_VERSION}" > "${dir}/ver"; \
      sed -i 's/+/%2B/' "${dir}/ver"; \
      tag="$(cat "${dir}/ver")"; \
      printf %s "${TEMURIN_VERSION}" > "${dir}/ver"; \
      sed -i 's/+/_/' "${dir}/ver"; \
      us="$(cat "${dir}/ver")"; \
      asset="OpenJDK17U-jdk_x64_linux_hotspot_${us}.tar.gz"; \
      base="https://github.com/adoptium/temurin17-binaries/releases/download/jdk-${tag}"; \
      curl -fsSLo "${dir}/${asset}" "${base}/${asset}"; \
      curl -fsSLo "${dir}/${asset}.sha256.txt" "${base}/${asset}.sha256.txt"; \
      want="$(awk '{ print $1 }' "${dir}/${asset}.sha256.txt")"; \
      got="$(sha256sum "${dir}/${asset}")"; \
      test -n "${want}"; \
      test "${want}" = "${got%% *}"; \
      mkdir -p /opt/jdk-17; \
      tar -xzf "${dir}/${asset}" -C /opt/jdk-17 --strip-components=1; \
      ln -s /opt/jdk-17/bin/java /usr/local/bin/java; \
      ln -s /opt/jdk-17/bin/javac /usr/local/bin/javac; \
      ln -s /opt/jdk-17/bin/keytool /usr/local/bin/keytool; \
      toolzip="commandlinetools-linux-${CMDLINE_TOOLS_BUILD}_latest.zip"; \
      curl -fsSLo "${dir}/${toolzip}" \
        "https://dl.google.com/android/repository/${toolzip}"; \
      got="$(sha1sum "${dir}/${toolzip}")"; \
      test "${CMDLINE_TOOLS_SHA1}" = "${got%% *}"; \
      sdk=/opt/android-sdk; \
      mkdir -p "${sdk}/cmdline-tools/latest"; \
      unzip -q "${dir}/${toolzip}" -d "${dir}/ct"; \
      mv "${dir}/ct/cmdline-tools"/* "${sdk}/cmdline-tools/latest/"; \
      ln -s "${sdk}/cmdline-tools/latest/bin/sdkmanager" \
        /usr/local/bin/sdkmanager; \
      export JAVA_HOME=/opt/jdk-17; \
      printf 'y\n%.0s' $(seq 100) > "${dir}/yes.txt"; \
      sdkmanager --sdk_root="${sdk}" --licenses < "${dir}/yes.txt" \
        > /dev/null; \
      sdkmanager --sdk_root="${sdk}" "platform-tools" \
        "build-tools;${ANDROID_BUILD_TOOLS_VERSION}" \
        "platforms;android-${ANDROID_PLATFORM}" \
        "cmake;${ANDROID_CMAKE_VERSION}" "ndk;${ANDROID_NDK_VERSION}"; \
      ln -s "${sdk}/platform-tools/adb" /usr/local/bin/adb; \
      chown -R "${UID}:${GID}" "${sdk}"; \
      rm -rf "${dir}"; \
      java -version; \
      adb --version; \
      sdkmanager --version; \
    fi

# gdtoolkit, the GDScript parser, linter, and formatter a Godot project's
# checks run beside the engine itself. --break-system-packages (PEP 668) is
# needed because trixie marks the system Python externally managed and pip
# refuses it otherwise; in this image that Python is the image's own and
# nothing else manages it, so the override stays inside the build.
# --no-cache-dir keeps pip's cache out of the layer. The smoke file is valid,
# formatted GDScript, so all three tools must accept it — gdformat --check
# included — and gdlint must report the pinned version.
RUN set -eux; \
    pip3 install --no-cache-dir --break-system-packages \
      "gdtoolkit==${GDTOOLKIT_VERSION}"; \
    smoke="$(mktemp -d)"; \
    printf 'extends Node\n\n\nfunc _ready() -> void:\n\tprint("hi")\n' \
      > "${smoke}/smoke.gd"; \
    gdlint "${smoke}/smoke.gd"; \
    gdparse "${smoke}/smoke.gd" > /dev/null; \
    gdformat --check "${smoke}/smoke.gd"; \
    rm -rf "${smoke}"; \
    test "$(gdlint --version)" = "gdlint ${GDTOOLKIT_VERSION}"

# Run as root because /usr/local/bin is root-owned. GOTOOLCHAIN=local keeps the
# install on the base image's Go instead of fetching another toolchain. This RUN
# still uses the base image's GOPATH (/go), so the caches dropped afterwards are
# root's; the ENV below moves the agent's GOPATH to /home/acode/go. goimports
# prints no version, so its smoke test is a file whose unused import it must
# report.
RUN set -eux; \
    export GOTOOLCHAIN=local GOBIN=/usr/local/bin; \
    go install "golang.org/x/tools/cmd/goimports@${GOIMPORTS_VERSION}"; \
    go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@${GOLANGCI_LINT_VERSION}"; \
    go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}"; \
    smoke="$(mktemp -d)"; \
    printf 'package p\n\nimport "fmt"\n' > "${smoke}/p.go"; \
    test "$(goimports -l "${smoke}")" = "${smoke}/p.go"; \
    rm -rf "${smoke}"; \
    golangci-lint version; \
    govulncheck -version; \
    go clean -cache -modcache

# The Rust toolchain built in the stage above, into the user-owned homes the RUN
# above created. COPY merges a source directory's contents into an existing
# destination and keeps that destination's ownership and mode, while the files it
# copies keep the source image's, which is what makes them readable and runnable
# for the image user.
COPY --from=rust /usr/local/rustup /home/acode/.rustup
COPY --from=rust /usr/local/cargo /home/acode/.cargo

# The Rust homes sit under HOME, and these lines repeat rustup's defaults rather
# than redirect them: a run_command child is handed only PATH, LANG, LC_ALL,
# TERM, HOME, and TMPDIR (docs/container.md section 5), so a home anywhere else
# would be invisible to a tool call.
ENV HOME=/home/acode \
    GOPATH=/home/acode/go \
    RUSTUP_HOME=/home/acode/.rustup \
    CARGO_HOME=/home/acode/.cargo \
    LANG=C.UTF-8 \
    PATH=/home/acode/.cargo/bin:/home/acode/go/bin:$PATH

USER ${UID}:${GID}
WORKDIR /workspace

RUN rg --version && fd --version && jq --version

# Go writes the checksum database's signed tree head below $GOPATH/pkg/sumdb,
# and `go install` writes to $GOPATH/bin; neither is covered by the module-cache
# volume. Run as the image user and fail the build here rather than at the first
# module verification, which reports a permission error or a misleading "no such
# file or directory" when the directory is missing.
RUN set -eux; \
    test "$(go env GOPATH)" = "$GOPATH"; \
    for dir in "$GOPATH" "$GOPATH/bin" "$GOPATH/pkg" "$GOPATH/pkg/sumdb"; do \
      test -w "$dir"; \
    done; \
    : > "$GOPATH/pkg/sumdb/.writable"; \
    rm "$GOPATH/pkg/sumdb/.writable"

# Rust, as the agent's user and under the environment a tool call actually gets:
# run_command passes only PATH, LANG, LC_ALL, TERM, HOME, and TMPDIR
# (docs/container.md section 5), so `env -i` with those is the check that
# matters and an inherited ENV would hide a home a child cannot find. A real link
# proves the C toolchain and libc headers, clippy and rustfmt prove the two
# components the minimal profile omits, and the probes prove that the bin
# directory `cargo install` writes to, the registry cache directory the volume
# mounts, and the toolchain root rustup adds under accept a new entry. The
# official image's `cargo/env` is a PATH export naming
# /usr/local/cargo, which the copy above moves and no `/bin/sh -c` child sources.
RUN set -eux; \
    smoke="$(mktemp -d)"; \
    cd "${smoke}"; \
    env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
      TMPDIR=/tmp sh -ec 'cargo init --quiet --vcs none --name smoke; \
        cargo build --quiet; \
        cargo fmt --check; \
        cargo clippy --quiet -- -D warnings'; \
    cd /; \
    rm -rf "${smoke}"; \
    rm -f "${CARGO_HOME}/env"; \
    : > "${CARGO_HOME}/bin/.writable"; \
    rm "${CARGO_HOME}/bin/.writable"; \
    : > "${CARGO_HOME}/registry/.writable"; \
    rm "${CARGO_HOME}/registry/.writable"; \
    : > "${RUSTUP_HOME}/toolchains/.writable"; \
    rm "${RUSTUP_HOME}/toolchains/.writable"

# Godot, as the agent's user and under the same allowlisted environment:
# `--headless` suffices for the import check here, and importing a minimal
# project is what exercises the resource pipeline a tool call will use.
# The fontconfig message is an error that still exits 0, so the log decides, and
# without libfontconfig1 and the chain it pulls every import prints it. With the
# templates installed, the directory must be the one the engine names: an
# official build reports `x.y.z.stable.official.<hash>` and an `x.y` release one
# field fewer, so the name is cut at the marker rather than rebuilt from fields,
# and the pack's own version.txt has to agree with the directory it sits in.
RUN set -eux; \
    proj="$(mktemp -d)"; \
    log="$(mktemp)"; \
    printf 'config_version=5\n\n[application]\n\nconfig/name="smoke"\n' \
      > "${proj}/project.godot"; \
    env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
      TMPDIR=/tmp sh -ec \
      "godot --headless --version; godot --headless --path '${proj}' --import" \
      > "${log}" 2>&1; \
    if grep -q 'Unable to load fontconfig' "${log}"; then \
      echo "godot: libfontconfig1 did not load" >&2; \
      exit 1; \
    fi; \
    rm -rf "${proj}"; \
    if [ "${GODOT_EXPORT_TEMPLATES}" = "1" ]; then \
      godot --headless --version > "${log}"; \
      v="$(cat "${log}")"; \
      dir="$HOME/.local/share/godot/export_templates/${v%%.official*}"; \
      test -f "${dir}/version.txt"; \
      test "$(cat "${dir}/version.txt")" = "$(basename "${dir}")"; \
      test -f "${dir}/android_debug.apk"; \
      test -f "${dir}/android_release.apk"; \
    fi; \
    rm -f "${log}"

# Godot rendering evidence, as the image user: cage on wlroots' headless
# backend supplies the Wayland display the container does not have, and
# Mesa's llvmpipe rasterizes it in software, so a staged scene can save a
# real PNG of its viewport and quit — the capture a Godot project's visual
# checks attach. `gl_compatibility` pins the OpenGL stack whose llvmpipe
# path this exercises; a Forward+ project uses lavapipe instead. The scene
# draws a green rect sized to the viewport each frame — cage sizes the
# window to its 1280x720 headless output, so no size is assumed — and the
# build fails unless the saved centre pixel is that green: a wrong pixel
# quits nonzero at once, and the dummy headless driver, which never posts
# a frame, is stopped by the timeout instead. Neither passes. cage runs the
# one client and exits with it, so there is no display server to start,
# poll, or stop; XDG_RUNTIME_DIR and the backend selection are set inline
# because a run_command child gets neither (docs/container.md section 5):
# a tool call wraps its capture command in cage the same way. The captured
# shot.png then feeds the ffmpeg smoke: loop it into a one-second H.264 clip,
# assert the codec and 1280x720 geometry with ffprobe, and decode a frame back,
# so the build proves captured frames become a clip.
RUN set -eux; \
    proj="$(mktemp -d)"; \
    xdg="$(mktemp -d)"; \
    chmod 700 "${xdg}"; \
    printf 'config_version=5\n\n[application]\n\nconfig/name="render-smoke"\nrun/main_scene="res://main.tscn"\n\n[display]\n\nwindow/size/viewport_width=320\nwindow/size/viewport_height=180\n\n[rendering]\n\nrenderer/rendering_method="gl_compatibility"\nrenderer/rendering_method.mobile="gl_compatibility"\n' \
      > "${proj}/project.godot"; \
    printf '[gd_scene load_steps=2 format=3]\n\n[ext_resource type="Script" path="res://main.gd" id="1"]\n\n[node name="Main" type="Node2D"]\nscript = ExtResource("1")\n' \
      > "${proj}/main.tscn"; \
    printf 'extends Node2D\n\nfunc _ready() -> void:\n\tvar rect := ColorRect.new()\n\trect.color = Color(0.0, 1.0, 0.0)\n\trect.position = Vector2.ZERO\n\trect.size = Vector2(1280, 720)\n\tadd_child(rect)\n\tfor i in 6:\n\t\tawait get_tree().process_frame\n\t\trect.size = get_viewport_rect().size\n\t\tawait RenderingServer.frame_post_draw\n\t\tawait RenderingServer.frame_post_draw\n\tvar img := get_viewport().get_texture().get_image()\n\tif img == null or img.is_empty():\n\t\tpush_error("render smoke: empty viewport image")\n\t\tget_tree().quit(1)\n\t\treturn\n\timg.convert(Image.FORMAT_RGBA8)\n\tvar path := ProjectSettings.globalize_path("res://shot.png")\n\tif img.save_png(path) != OK:\n\t\tpush_error("render smoke: save_png failed")\n\t\tget_tree().quit(1)\n\t\treturn\n\tvar c := img.get_pixel(img.get_width() / 2, img.get_height() / 2)\n\tif c.r > 0.1 or c.g < 0.9 or c.b > 0.1:\n\t\tpush_error("render smoke: centre pixel " + str(c) + " is not green")\n\t\tget_tree().quit(1)\n\t\treturn\n\tprint("render smoke: ", DisplayServer.get_name(), " centre pixel ", c)\n\tget_tree().quit(0)\n' \
      > "${proj}/main.gd"; \
    godot --headless --path "${proj}" --import > /dev/null 2>&1; \
    env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
      TMPDIR=/tmp XDG_RUNTIME_DIR="${xdg}" \
      WLR_BACKENDS=headless WLR_HEADLESS_OUTPUTS=1 LIBGL_ALWAYS_SOFTWARE=1 \
      timeout 120 cage -- godot --display-driver wayland --path "${proj}"; \
    test -s "${proj}/shot.png"; \
    env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
      TMPDIR=/tmp ffmpeg -v error -y -loop 1 -framerate 10 \
      -i "${proj}/shot.png" -frames:v 10 -c:v libx264 -pix_fmt yuv420p \
      "${proj}/clip.mp4"; \
    test -s "${proj}/clip.mp4"; \
    probe="$(env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 \
      TERM=xterm TMPDIR=/tmp ffprobe -v error -select_streams v:0 \
      -show_entries stream=codec_name,width,height -of csv=p=0 \
      "${proj}/clip.mp4")"; \
    test "${probe}" = "h264,1280,720"; \
    env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
      TMPDIR=/tmp ffmpeg -v error -y -i "${proj}/clip.mp4" \
      -frames:v 1 "${proj}/frame.png"; \
    test -s "${proj}/frame.png"; \
    rm -rf "${xdg}" "${proj}"

# Blender and the Godot import of its output, as the image user and under the
# allowlisted environment: `--background` scripting needs no display (a run
# that needs one is expected to use the cage wrapper above; that display run
# is unverified), the script exports a cube as
# GLB through Blender's embedded Python, and Godot's headless import must
# produce the imported scene. The GLB magic is checked beside the non-empty
# file, and the import makes the smoke evidence of an asset Godot can load
# rather than an export alone.
RUN set -eux; \
    proj="$(mktemp -d)"; \
    log="$(mktemp)"; \
    printf 'config_version=5\n\n[application]\n\nconfig/name="glb-smoke"\n' \
      > "${proj}/project.godot"; \
    printf 'import sys\nimport bpy\n\nout = sys.argv[sys.argv.index("--") + 1]\nbpy.ops.wm.read_factory_settings(use_empty=True)\nbpy.ops.mesh.primitive_cube_add()\nbpy.ops.export_scene.gltf(filepath=out, export_format="GLB")\n' \
      > "${proj}/cube.py"; \
    env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
      TMPDIR=/tmp timeout 120 \
      blender --background --python "${proj}/cube.py" -- "${proj}/cube.glb" \
      > "${log}" 2>&1 || { cat "${log}" >&2; exit 1; }; \
    test -s "${proj}/cube.glb" || { cat "${log}" >&2; exit 1; }; \
    test "$(head -c 4 "${proj}/cube.glb")" = "glTF" \
      || { cat "${log}" >&2; exit 1; }; \
    env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
      TMPDIR=/tmp godot --headless --path "${proj}" --import \
      > "${log}" 2>&1 || { cat "${log}" >&2; exit 1; }; \
    test -n "$(find "${proj}/.godot/imported" \
      -name 'cube.glb-*.scn' -size +0 2>/dev/null)" \
      || { cat "${log}" >&2; exit 1; }; \
    rm -rf "${proj}"; \
    rm -f "${log}"

# Android, as the image user and under the allowlisted environment, when the
# gate is on: Godot reads the JDK and SDK paths from its editor settings,
# not from the environment a tool call cannot carry (section 5), and a fresh
# HOME's defaults point at per-user download locations under
# ~/.local/share/godot/ that do not exist, so the editor generates its
# settings file headlessly and the two export/android keys are seeded to the
# installed paths after it exits, before any later editor run can overwrite
# them. The probes then run with
# only HOME, PATH, LANG, LC_ALL, TERM, and TMPDIR set: java, javac, keytool,
# adb, sdkmanager, and the Rust Android targets must resolve through the
# symlinks and the homes under HOME, the installed packages must list at
# their pins, and a trivial crate must cross-compile for aarch64 with
# CLANG_PATH and the NDK linker set inline (API 24 is Godot 4.8's minSdk).
# That proves the linker chain a pure-Rust extension needs; a crate that
# compiles C sets its per-target CC_/AR_ names (cc's convention, pointed at
# the API-suffixed NDK clang) and bindgen reads CLANG_PATH — none of those
# names reaches a tool call either, so a project's Makefile sets them inline.
RUN set -eux; \
    if [ "${GODOT_ANDROID_EXPORT}" = "1" ]; then \
      proj="$(mktemp -d)"; \
      printf 'config_version=5\n\n[application]\n\nconfig/name="android-smoke"\n' \
        > "${proj}/project.godot"; \
      env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
        TMPDIR=/tmp sh -ec \
        "godot --headless --editor --path '${proj}' --quit" > /dev/null 2>&1; \
      set -- "$HOME"/.config/godot/editor_settings-*.tres; \
      test "$#" -eq 1; \
      settings="$1"; \
      test -f "${settings}"; \
      sed -i 's|^export/android/java_sdk_path = .*|export/android/java_sdk_path = "/opt/jdk-17"|; s|^export/android/android_sdk_path = .*|export/android/android_sdk_path = "/opt/android-sdk"|' \
        "${settings}"; \
      grep -Fx 'export/android/java_sdk_path = "/opt/jdk-17"' "${settings}"; \
      grep -Fx 'export/android/android_sdk_path = "/opt/android-sdk"' \
        "${settings}"; \
      rm -rf "${proj}"; \
      ndk="/opt/android-sdk/ndk/${ANDROID_NDK_VERSION}"; \
      clang="${ndk}/toolchains/llvm/prebuilt/linux-x86_64/bin"; \
      test -x "${clang}/aarch64-linux-android24-clang"; \
      : > /opt/android-sdk/.writable; \
      rm /opt/android-sdk/.writable; \
      log="$(mktemp)"; \
      env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
        TMPDIR=/tmp sh -ec 'java -version; javac -version; \
          keytool -help > /dev/null 2>&1; adb --version; \
          rustup target list --installed; \
          sdkmanager --sdk_root=/opt/android-sdk --list_installed' \
        > "${log}" 2>&1; \
      grep -qx 'aarch64-linux-android' "${log}"; \
      grep -qx 'x86_64-linux-android' "${log}"; \
      grep -qF 'platform-tools' "${log}"; \
      grep -qF "build-tools;${ANDROID_BUILD_TOOLS_VERSION}" "${log}"; \
      grep -qF "platforms;android-${ANDROID_PLATFORM}" "${log}"; \
      grep -qF "cmake;${ANDROID_CMAKE_VERSION}" "${log}"; \
      grep -qF "ndk;${ANDROID_NDK_VERSION}" "${log}"; \
      smoke="$(mktemp -d)"; \
      printf '[package]\nname="smoke"\nversion="0.1.0"\nedition="2021"\n\n[lib]\ncrate-type=["cdylib","rlib"]\n' \
        > "${smoke}/Cargo.toml"; \
      mkdir -p "${smoke}/src"; \
      printf 'pub fn answer() -> i32 { 42 }\n' > "${smoke}/src/lib.rs"; \
      env -i HOME="$HOME" PATH="$PATH" LANG=C.UTF-8 LC_ALL=C.UTF-8 TERM=xterm \
        TMPDIR=/tmp CLANG_PATH="${clang}" \
        CARGO_TARGET_AARCH64_LINUX_ANDROID_LINKER="${clang}/aarch64-linux-android24-clang" \
        sh -ec "cd '${smoke}' && cargo build --quiet --target aarch64-linux-android"; \
      test -s "${smoke}/target/aarch64-linux-android/debug/libsmoke.so"; \
      rm -rf "${smoke}"; \
      rm -f "${log}"; \
    fi

STOPSIGNAL SIGTERM
ENTRYPOINT ["acode"]
