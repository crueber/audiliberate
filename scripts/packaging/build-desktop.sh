#!/usr/bin/env bash
#
# Build and package Audiliberate desktop installers using pure Go (Wails v3.1.0
# Wake + purego). Both macOS Universal DMG and Linux AppImage can be built on
# a Linux host (including Forgejo's golang:1.27 container) without Xcode,
# hdiutil, FUSE, or linuxdeploy.
#
# Outputs (default dist/desktop/):
#   audiliberate-desktop_<version>_macos_universal.dmg   (when MAKE_DMG=1)
#   audiliberate-desktop_<version>_linux_<arch>.AppImage (Linux, when MAKE_APPIMAGE=1)
#   audiliberate_<version>_<arch>.deb                    (Linux, when MAKE_DEB=1)
#   SHA256SUMS
#
# Environment overrides:
#   VERSION             version string (default: git describe, else "0.1.0")
#   OUT_DIR             output directory (default: <repo>/dist/desktop)
#   MAKE_DMG=0|1        build macOS universal DMG (default: 1)
#   MAKE_APPIMAGE=0|1   build Linux AppImage on Linux (default: 1 on Linux, 0 elsewhere)
#   MAKE_DEB=0|1        build Linux DEB on Linux (default: 0)
#   REQUIRE_DEB=0|1     fail if DEB build fails (default: 0)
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
VERSION="${VERSION:-0.1.0}"
VERSION="${VERSION#v}"
if ! [[ "$VERSION" =~ ^[A-Za-z0-9._+-]+$ ]]; then
    echo "error: invalid VERSION '$VERSION'" >&2
    exit 1
fi
OUT_DIR="${OUT_DIR:-$ROOT_DIR/dist/desktop}"
MAKE_DMG="${MAKE_DMG:-1}"
if [ "$OS" = "Linux" ]; then
    MAKE_APPIMAGE="${MAKE_APPIMAGE:-1}"
else
    MAKE_APPIMAGE="${MAKE_APPIMAGE:-0}"
fi
MAKE_DEB="${MAKE_DEB:-0}"
REQUIRE_DEB="${REQUIRE_DEB:-0}"

# Numeric semver for bundle plists / DEBs / wails.yaml project.version.
SEMVER="${VERSION%%-*}"
if [[ "$SEMVER" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    :
elif [[ "$SEMVER" =~ ^[0-9]+\.[0-9]+$ ]]; then
    SEMVER="${SEMVER}.0"
else
    SEMVER="0.1.0"
fi

PKG_VERSION="$(printf '%s' "$VERSION" | sed 's/-/./g')"
case "$PKG_VERSION" in
    [0-9]*) ;;
    *) PKG_VERSION="0.0.0.${PKG_VERSION}" ;;
esac

for tool in go wails3 npm; do
    if ! command -v "$tool" >/dev/null 2>&1; then
        echo "error: '$tool' not found in PATH" >&2
        exit 1
    fi
done

ARCH="$(go env GOARCH)"

# Restore stamped manifest files on exit so local builds leave git status clean.
TMP_BACKUP="$(mktemp -d)"
cp desktop/wails.yaml "$TMP_BACKUP/wails.yaml"
cp desktop/build/darwin/Info.plist "$TMP_BACKUP/Info.plist"
restore_manifests() {
    cp "$TMP_BACKUP/wails.yaml" desktop/wails.yaml
    cp "$TMP_BACKUP/Info.plist" desktop/build/darwin/Info.plist
    rm -rf "$TMP_BACKUP"
}
trap restore_manifests EXIT

stamp_version() {
    local wails_tmp="$TMP_BACKUP/wails.yaml.stamped"
    awk -v semver="$SEMVER" -v ver="$VERSION" '
        /^  version:/ { print "  version: " semver; next }
        /main\.Version=/ { print "    - main.Version=" ver; next }
        { print }
    ' desktop/wails.yaml > "$wails_tmp"
    mv "$wails_tmp" desktop/wails.yaml

    local plist_tmp="$TMP_BACKUP/Info.plist.stamped"
    awk -v semver="$SEMVER" '
        {
            if (prev ~ /CFBundleVersion|CFBundleShortVersionString/) {
                sub(/<string>[^<]*<\/string>/, "<string>" semver "</string>")
            }
            print
            prev = $0
        }
    ' desktop/build/darwin/Info.plist > "$plist_tmp"
    mv "$plist_tmp" desktop/build/darwin/Info.plist
}

verify_dmg() {
    local dmg="$1"
    if [ ! -s "$dmg" ]; then
        echo "error: empty or missing DMG: $dmg" >&2
        exit 1
    fi
    local trailer
    trailer="$(tail -c 512 "$dmg" | head -c 4 || true)"
    if [ "$trailer" != "koly" ]; then
        echo "error: $dmg lacks UDIF koly trailer (got '$trailer')" >&2
        exit 1
    fi
}

verify_appimage() {
    local img="$1"
    if [ ! -s "$img" ]; then
        echo "error: empty or missing AppImage: $img" >&2
        exit 1
    fi
    local magic
    magic="$(od -An -tx1 -N 11 "$img" | tr -d ' \n')"
    # ELF magic (7f454c46) + AppImage type-2 magic at offset 8 (414902)
    case "$magic" in
        7f454c46????????414902) ;;
        *)
            echo "error: $img is not a valid type-2 AppImage ELF (header=$magic)" >&2
            exit 1
            ;;
    esac
}

stamp_version
rm -rf "$OUT_DIR" desktop/.wails/build/*/assets
mkdir -p "$OUT_DIR"

if [ "$MAKE_DMG" = "1" ]; then
    echo "Building macOS universal DMG (purego, v${VERSION})..."
    rm -f desktop/bin/audiliberate*.dmg
    (cd desktop && WAILS_EXP_USE_WAKE=1 CGO_ENABLED=0 wails3 build macos)

    DMG_SRC=""
    for candidate in desktop/bin/audiliberate.signed.dmg desktop/bin/audiliberate.dmg; do
        if [ -f "$candidate" ]; then
            DMG_SRC="$candidate"
            break
        fi
    done
    if [ -z "$DMG_SRC" ]; then
        DMG_SRC="$(find desktop/bin -maxdepth 1 -name '*.dmg' | head -n1 || true)"
    fi
    if [ -z "$DMG_SRC" ] || [ ! -f "$DMG_SRC" ]; then
        echo "error: no .dmg produced in desktop/bin" >&2
        exit 1
    fi
    DMG_DEST="$OUT_DIR/audiliberate-desktop_${VERSION}_macos_universal.dmg"
    cp "$DMG_SRC" "$DMG_DEST"
    verify_dmg "$DMG_DEST"
    echo "  DMG verified: $DMG_DEST"
fi

if [ "$OS" = "Linux" ] && [ "$MAKE_APPIMAGE" = "1" ]; then
    echo "Building Linux ${ARCH} AppImage (purego + gtk3, v${VERSION})..."
    rm -f desktop/bin/audiliberate*.AppImage
    (cd desktop && WAILS_EXP_USE_WAKE=1 CGO_ENABLED=0 wails3 build linux)

    APPIMAGE_SRC=""
    if [ -f desktop/bin/audiliberate.AppImage ]; then
        APPIMAGE_SRC="desktop/bin/audiliberate.AppImage"
    else
        APPIMAGE_SRC="$(find desktop/bin -maxdepth 1 -name '*.AppImage' | head -n1 || true)"
    fi
    if [ -z "$APPIMAGE_SRC" ] || [ ! -f "$APPIMAGE_SRC" ]; then
        echo "error: no .AppImage produced in desktop/bin" >&2
        exit 1
    fi
    APPIMAGE_DEST="$OUT_DIR/audiliberate-desktop_${VERSION}_linux_${ARCH}.AppImage"
    cp "$APPIMAGE_SRC" "$APPIMAGE_DEST"
    chmod 0755 "$APPIMAGE_DEST"
    verify_appimage "$APPIMAGE_DEST"
    echo "  AppImage verified: $APPIMAGE_DEST"
fi

if [ "$OS" = "Linux" ] && [ "$MAKE_DEB" = "1" ]; then
    echo "Building Linux ${ARCH} DEB (v${PKG_VERSION})..."
    rm -f desktop/bin/audiliberate*.deb
    if (cd desktop && WAILS_EXP_USE_WAKE=1 CGO_ENABLED=0 wails3 build linux-deb); then
        DEB_SRC="$(find desktop/bin -maxdepth 1 -name '*.deb' | head -n1 || true)"
        if [ -n "$DEB_SRC" ] && [ -f "$DEB_SRC" ]; then
            cp "$DEB_SRC" "$OUT_DIR/audiliberate_${PKG_VERSION}_${ARCH}.deb"
            echo "  DEB written: $OUT_DIR/audiliberate_${PKG_VERSION}_${ARCH}.deb"
        elif [ "$REQUIRE_DEB" = "1" ]; then
            echo "error: no .deb produced in desktop/bin" >&2
            exit 1
        fi
    else
        echo "warning: DEB packaging failed" >&2
        if [ "$REQUIRE_DEB" = "1" ]; then
            exit 1
        fi
    fi
fi

shopt -s nullglob
DIST_FILES=("$OUT_DIR"/*.dmg "$OUT_DIR"/*.AppImage "$OUT_DIR"/*.deb)
if [ "${#DIST_FILES[@]}" -gt 0 ]; then
    if command -v sha256sum >/dev/null 2>&1; then
        (cd "$OUT_DIR" && sha256sum "${DIST_FILES[@]##*/}" > SHA256SUMS)
    else
        (cd "$OUT_DIR" && shasum -a 256 "${DIST_FILES[@]##*/}" > SHA256SUMS)
    fi
fi

echo
echo "Desktop artifacts:"
if [ "${#DIST_FILES[@]}" -gt 0 ]; then
    ls -lh "${DIST_FILES[@]}"
else
    echo "  (none)"
fi
if [ -f "$OUT_DIR/SHA256SUMS" ]; then
    echo
    cat "$OUT_DIR/SHA256SUMS"
fi
