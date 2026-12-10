# syntax=docker/dockerfile:1

# acode for the local compose stack: Go and Rust toolchains, the Godot engine
# rendering headlessly on Wayland (cage with Mesa software rendering), the
# GDScript toolkit (gdtoolkit), the released binary, the GitHub CLI, and the
# Go check tools, so the agent can build, test, lint, and push the workspace
# it edits. The published image stays toolchain-free; this one is a build
# environment. See docs/container.md section 6.
ARG ACODE_IMAGE=ghcr.io/eddiectc/acode:latest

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
# lets the image user add a component or a target without a rebuild.
RUN set -eux; \
    rustup component add clippy rustfmt; \
    rustc --version; cargo --version; cargo clippy --version; cargo fmt --version

FROM golang:1.27.4-trixie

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
ARG GODOT_VERSION=4.7.2-stable
ARG GODOT_EXPORT_TEMPLATES=0

# The GDScript toolkit (gdlint, gdformat, gdparse) for Godot 4 projects,
# installed with pip below.
ARG GDTOOLKIT_VERSION=4.5.0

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

# The packages that base does not supply. unzip is build-time only: it opens
# the Godot release zip and template pack below. libfontconfig1 is run time: the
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
# carries python3 itself but no pip module.
# hadolint ignore=DL3008
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libfontconfig1 unzip python3-pip \
      cage libgl1-mesa-dri libegl1 libegl-mesa0 \
      libvulkan1 mesa-vulkan-drivers \
      libwayland-egl1 libwayland-cursor0 libxkbcommon0 \
 && rm -rf /var/lib/apt/lists/*

# The user, its HOME, the state directory, the cache directories of
# docs/container.md section 3, and the mount targets the stack binds into. A
# golang base sets GOPATH to root-owned /go, and Go keeps the checksum
# database's signed tree head in $GOPATH/pkg/sumdb, outside the module-cache
# volume, so every level of the user's GOPATH is listed here and the final ENV
# points GOPATH at it. install -d applies ownership to each operand, not to the
# parents it has to create, so one line per level is what makes the tree
# writable. The two Rust homes are created under HOME and owned by the user,
# because the COPY below merges into an existing directory and keeps that
# ownership: rustup and cargo have to create entries in them, while the toolchain
# files the copy brings stay root-owned.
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
      /home/acode/.rustup /home/acode/.cargo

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
# directory `cargo install` writes to and the toolchain root rustup adds under
# accept a new entry. The official image's `cargo/env` is a PATH export naming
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
# a tool call wraps its capture command in cage the same way.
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
    rm -rf "${xdg}" "${proj}"

STOPSIGNAL SIGTERM
ENTRYPOINT ["acode"]
