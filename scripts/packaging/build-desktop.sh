#!/usr/bin/env bash
#
# Build and package the Audiliberate desktop app on Linux.
#
# Default: GTK3 + WebKit2GTK 4.1 (`-tags gtk3`), which is the broadest
# compatibility choice and what CI uses. Set TAGS="" when building on a distro
# with GTK4 + WebKitGTK 6.0.
#
# Linux outputs (default dist/desktop/):
#   audiliberate-desktop_<version>_linux_<arch>.tar.gz  binary + .desktop + icon + docs
#   audiliberate_<version>_<arch>.deb                   when nfpm packaging succeeds
#   audiliberate-desktop_<version>_linux_<arch>.AppImage when MAKE_APPIMAGE=1 succeeds
#   SHA256SUMS
#
# Windows and macOS must be packaged on their native hosts (see the printed
# instructions at the bottom of this file); DMG creation requires macOS.
#
# Environment overrides:
#   TAGS=gtk3|""        build tags (default: gtk3)
#   VERSION             version string (default: git describe, else "dev")
#   OUT_DIR             output directory (default: <repo>/dist/desktop)
#   MAKE_DEB=0|1        build a DEB (default: 1)
#   REQUIRE_DEB=0|1     fail if the DEB build fails (default: 0)
#   MAKE_APPIMAGE=0|1   build an AppImage (default: 0)
#
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

OS="$(uname -s)"

git_value() {
    if git rev-parse --git-dir >/dev/null 2>&1; then
        "$@" 2>/dev/null || true
    fi
}

VERSION="${VERSION:-$(git_value git describe --tags --always --dirty)}"
VERSION="${VERSION:-dev}"
VERSION="${VERSION#v}"
OUT_DIR="${OUT_DIR:-$ROOT_DIR/dist/desktop}"
TAGS="${TAGS-gtk3}"
MAKE_DEB="${MAKE_DEB:-1}"
REQUIRE_DEB="${REQUIRE_DEB:-0}"
MAKE_APPIMAGE="${MAKE_APPIMAGE:-0}"

# nfpm/DEB versions must start with a digit and cannot contain the git-describe
# hyphens; turn "0.1.0-3-gabc-dirty" into "0.1.0.3.gabc.dirty".
PKG_VERSION="$(printf '%s' "$VERSION" | sed 's/-/./g')"
case "$PKG_VERSION" in
    [0-9]*) ;;
    *) PKG_VERSION="0.0.0.${PKG_VERSION}" ;;
esac

print_native_instructions() {
    cat <<'EOF'

The desktop app bundles native webview libraries, so package it on the target
OS. Native commands:

  Windows (PowerShell, from the repo root):
    cd desktop
    wails3 build
    wails3 task windows:create:nsis:installer
    # -> bin\audiliberate.exe
    # -> bin\audiliberate-amd64-installer.exe (NSIS; installs WebView2 if needed)

  macOS (from the repo root):
    cd desktop
    wails3 task package                 # -> bin/audiliberate.app (ad-hoc signed)
    wails3 task darwin:package:dmg      # -> bin/audiliberate.dmg (macOS only)
    # Sign/notarize with Developer ID: wails3 task darwin:sign:notarize

  Cross-compiling desktop binaries from Linux is possible with Wails' Docker
  image (`wails3 task setup:docker`) but signing, notarization, DMG creation,
  and NSIS installers still require the native OS. This script deliberately
  does not pretend otherwise.
EOF
}

if [ "$OS" != "Linux" ]; then
    echo "This script packages the Linux desktop build; host is ${OS}."
    print_native_instructions
    exit 0
fi

for tool in go wails3 npm; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        echo "error: '$tool' not found in PATH" >&2
        exit 1
    fi
done

ARCH="$(go env GOARCH)"
BUNDLE="audiliberate-desktop_${VERSION}_linux_${ARCH}"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR/stage/$BUNDLE"

echo "Building desktop app ${VERSION} (tags: ${TAGS:-none})"
BUILD_ARGS=(build)
if [ -n "$TAGS" ]; then
    BUILD_ARGS+=(-tags "$TAGS")
fi
(cd desktop && wails3 "${BUILD_ARGS[@]}")

if [ ! -x "desktop/bin/audiliberate" ]; then
    echo "error: desktop/bin/audiliberate was not produced" >&2
    exit 1
fi

cp desktop/bin/audiliberate "$OUT_DIR/stage/$BUNDLE/"
cp desktop/build/linux/audiliberate.desktop "$OUT_DIR/stage/$BUNDLE/"
cp desktop/build/appicon.png "$OUT_DIR/stage/$BUNDLE/audiliberate.png"
cp README.md "$OUT_DIR/stage/$BUNDLE/"
cp docs/PACKAGING.md "$OUT_DIR/stage/$BUNDLE/"

tar -C "$OUT_DIR/stage" -czf "$OUT_DIR/${BUNDLE}.tar.gz" "$BUNDLE"
rm -rf "$OUT_DIR/stage"

if [ "$MAKE_DEB" = "1" ]; then
    echo "Building DEB package"
    if (
        export VERSION="$PKG_VERSION"
        export GOARCH="$ARCH"
        export GIT_COMMITTER_NAME="${GIT_COMMITTER_NAME:-${GIT_AUTHOR_NAME:-Audiliberate}}"
        export GIT_COMMITTER_EMAIL="${GIT_COMMITTER_EMAIL:-${GIT_AUTHOR_EMAIL:-noreply@users.noreply.github.com}}"
        cd desktop
        wails3 tool package \
            -name audiliberate \
            -format deb \
            -config ./build/linux/nfpm/nfpm.yaml \
            -out "$OUT_DIR"
    ); then
        # Wails always writes <name>.deb; add the version/arch for releases so it
        # cannot collide with other artifacts or releases.
        if [ ! -f "$OUT_DIR/audiliberate.deb" ]; then
            echo "warning: DEB packaging reported success but no audiliberate.deb exists" >&2
        else
            mv "$OUT_DIR/audiliberate.deb" \
                "$OUT_DIR/audiliberate_${PKG_VERSION}_${ARCH}.deb"
        fi
        echo "  DEB written to $OUT_DIR"
    else
        echo "warning: DEB packaging failed (install nfpm support / check metadata)" >&2
        if [ "$REQUIRE_DEB" = "1" ]; then
            exit 1
        fi
    fi
fi

if [ "$MAKE_APPIMAGE" = "1" ]; then
    echo "Building AppImage (downloads linuxdeploy; best effort)"
    APPIMAGE_ARGS=(task linux:create:appimage)
    if [ -n "$TAGS" ]; then
        APPIMAGE_ARGS+=("EXTRA_TAGS=$TAGS")
    fi
    if (cd desktop && APPIMAGE_EXTRACT_AND_RUN=1 wails3 "${APPIMAGE_ARGS[@]}"); then
        if [ -f desktop/bin/audiliberate.AppImage ]; then
            cp desktop/bin/audiliberate.AppImage \
                "$OUT_DIR/audiliberate-desktop_${VERSION}_linux_${ARCH}.AppImage"
            echo "  AppImage written to $OUT_DIR"
        else
            echo "warning: AppImage task succeeded but no desktop/bin/audiliberate.AppImage found" >&2
        fi
    else
        echo "warning: AppImage build failed (linuxdeploy download or packaging); continuing" >&2
    fi
fi

shopt -s nullglob
DIST_FILES=("$OUT_DIR"/*.tar.gz "$OUT_DIR"/*.deb "$OUT_DIR"/*.AppImage)
if [ "${#DIST_FILES[@]}" -gt 0 ]; then
    if command -v sha256sum >/dev/null 2>&1; then
        (cd "$OUT_DIR" && sha256sum "${DIST_FILES[@]##*/}" > SHA256SUMS)
    else
        (cd "$OUT_DIR" && shasum -a 256 "${DIST_FILES[@]##*/}" > SHA256SUMS)
    fi
fi

echo
echo "Artifacts:"
if [ "${#DIST_FILES[@]}" -gt 0 ]; then
    ls -lh "${DIST_FILES[@]}"
else
    echo "  (none)"
fi
if [ -f "$OUT_DIR/SHA256SUMS" ]; then
    echo
    cat "$OUT_DIR/SHA256SUMS"
fi

print_native_instructions
