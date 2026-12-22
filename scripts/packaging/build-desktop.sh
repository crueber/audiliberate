#!/usr/bin/env bash
#
# Build and package Audiliberate desktop installers using pure Go (Wails v3.1.0
# Wake + purego). Both macOS Universal DMG and Linux AppImage can be built on
# a Linux host (including Forgejo's golang:1.27 container) without Xcode,
# hdiutil, FUSE, or linuxdeploy.
#
# Outputs (default dist/desktop/):
#   audiliberate-desktop_<version>_macos_universal.dmg           (when MAKE_DMG=1)
#   audiliberate-desktop_<version>_linux_<arch>.AppImage         (Linux, when MAKE_APPIMAGE=1)
#   audiliberate-desktop_<version>_linux_<arch>.tar.gz           (when MAKE_LINUX_TARBALL=1)
#   audiliberate-desktop_<version>_linux_<deb_arch>.deb          (when MAKE_LINUX_PKGS=1)
#   audiliberate-desktop_<version>_linux_<rpm_arch>.rpm          (when MAKE_LINUX_PKGS=1)
#   audiliberate-desktop_<version>_linux_<archlinux>.pkg.tar.zst (when MAKE_LINUX_PKGS=1)
#   SHA256SUMS
#
# Environment overrides:
#   VERSION                 version string (default: git describe, else "0.1.0")
#   OUT_DIR                 output directory (default: <repo>/dist/desktop)
#   TARGET_ARCH             Linux package GOARCH (amd64 or arm64; default: go env GOARCH on Linux else amd64)
#   MAKE_DMG=0|1            build macOS universal DMG (default: 1)
#   MAKE_APPIMAGE=0|1       build Linux AppImage on Linux (default: 1 on Linux, 0 elsewhere)
#   MAKE_LINUX_TARBALL=0|1  build Linux desktop tarball w/ install-desktop.sh (default: 1 on Linux, 0 elsewhere)
#   MAKE_LINUX_PKGS=0|1     build .deb/.rpm/.pkg.tar.zst via nfpm (default: MAKE_DEB or 0)
#   REQUIRE_LINUX_PKGS=0|1  fail if nfpm packaging fails (default: REQUIRE_DEB or 0)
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
    MAKE_LINUX_TARBALL="${MAKE_LINUX_TARBALL:-1}"
    TARGET_ARCH="${TARGET_ARCH:-$(go env GOARCH)}"
else
    MAKE_APPIMAGE="${MAKE_APPIMAGE:-0}"
    MAKE_LINUX_TARBALL="${MAKE_LINUX_TARBALL:-0}"
    TARGET_ARCH="${TARGET_ARCH:-amd64}"
fi
MAKE_LINUX_PKGS="${MAKE_LINUX_PKGS:-${MAKE_DEB:-0}}"
REQUIRE_LINUX_PKGS="${REQUIRE_LINUX_PKGS:-${REQUIRE_DEB:-0}}"
NFPM_BIN="${NFPM_BIN:-nfpm}"
MAINTAINER="${MAINTAINER:-Audiliberate contributors <noreply@users.noreply.github.com>}"

case "$TARGET_ARCH" in
    amd64)
        DEB_ARCH="amd64"
        RPM_ARCH="x86_64"
        ARCHLINUX_ARCH="x86_64"
        ;;
    arm64)
        DEB_ARCH="arm64"
        RPM_ARCH="aarch64"
        ARCHLINUX_ARCH="aarch64"
        ;;
    *)
        echo "error: unsupported TARGET_ARCH '$TARGET_ARCH' (expected amd64 or arm64)" >&2
        exit 1
        ;;
esac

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

if [ "$MAKE_LINUX_TARBALL" = "1" ] || [ "$MAKE_LINUX_PKGS" = "1" ]; then
    echo "Building Linux ${TARGET_ARCH} desktop binary (purego + gtk3, v${VERSION})..."
    if [ ! -d desktop/frontend/dist ] || [ ! -d desktop/frontend/bindings ]; then
        mkdir -p desktop/frontend/dist
        [ -f desktop/frontend/dist/index.html ] || printf '<!doctype html>\n' > desktop/frontend/dist/index.html
        (cd desktop && CGO_ENABLED=0 wails3 generate bindings -ts -i -d frontend/bindings -f "-tags=purego,gtk3")
        (cd desktop/frontend && npm ci --ignore-scripts && npm run build)
    fi

    LINUX_STAGE="$TMP_BACKUP/linux-stage"
    mkdir -p "$LINUX_STAGE"
    (
        cd desktop
        CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" go build \
            -tags "purego,gtk3" \
            -trimpath \
            -buildvcs=false \
            -ldflags "-s -w -X main.Version=${VERSION}" \
            -o "${LINUX_STAGE}/audiliberate-desktop" \
            .
    )
    chmod 0755 "${LINUX_STAGE}/audiliberate-desktop"

    if [ "$MAKE_LINUX_TARBALL" = "1" ]; then
        TAR_NAME="audiliberate-desktop_${VERSION}_linux_${TARGET_ARCH}"
        TAR_STAGE="$TMP_BACKUP/tarball/$TAR_NAME"
        mkdir -p \
            "$TAR_STAGE/share/icons/hicolor/scalable/apps" \
            "$TAR_STAGE/share/icons/hicolor/256x256/apps"
        cp "${LINUX_STAGE}/audiliberate-desktop" "$TAR_STAGE/audiliberate-desktop"
        chmod 0755 "$TAR_STAGE/audiliberate-desktop"
        cp desktop/build/linux/audiliberate.desktop "$TAR_STAGE/audiliberate.desktop"
        chmod 0644 "$TAR_STAGE/audiliberate.desktop"
        cp assets/brand/icon.svg "$TAR_STAGE/share/icons/hicolor/scalable/apps/audiliberate.svg"
        chmod 0644 "$TAR_STAGE/share/icons/hicolor/scalable/apps/audiliberate.svg"
        cp docs/assets/icon.png "$TAR_STAGE/share/icons/hicolor/256x256/apps/audiliberate.png"
        chmod 0644 "$TAR_STAGE/share/icons/hicolor/256x256/apps/audiliberate.png"
        cp scripts/install-desktop.sh "$TAR_STAGE/install-desktop.sh"
        chmod 0755 "$TAR_STAGE/install-desktop.sh"
        cp LICENSE "$TAR_STAGE/LICENSE"
        chmod 0644 "$TAR_STAGE/LICENSE"

        TAR_DEST="$OUT_DIR/${TAR_NAME}.tar.gz"
        tar -C "$TMP_BACKUP/tarball" -czf "$TAR_DEST" "$TAR_NAME"
        echo "  Tarball written: $TAR_DEST"
    fi

    if [ "$MAKE_LINUX_PKGS" = "1" ]; then
        echo "Packaging Linux ${TARGET_ARCH} (.deb, .rpm, .pkg.tar.zst, v${PKG_VERSION})..."
        if ! command -v "$NFPM_BIN" >/dev/null 2>&1 && [ ! -x "$NFPM_BIN" ]; then
            echo "warning: nfpm not found ('$NFPM_BIN')" >&2
            if [ "$REQUIRE_LINUX_PKGS" = "1" ]; then
                exit 1
            fi
        else
            awk '
                /^Exec=/ { print "Exec=/usr/bin/audiliberate-desktop"; next }
                { print }
            ' desktop/build/linux/audiliberate.desktop > "${LINUX_STAGE}/audiliberate.desktop"
            chmod 0644 "${LINUX_STAGE}/audiliberate.desktop"

            NFPM_CONF="$TMP_BACKUP/nfpm.yaml"
            STAGE_DIR_VAL="$LINUX_STAGE" awk '
                BEGIN { pat = "${NFPM_STAGE_DIR}"; rep = ENVIRON["STAGE_DIR_VAL"] }
                {
                    while ((i = index($0, pat)) > 0) {
                        $0 = substr($0, 1, i - 1) rep substr($0, i + length(pat))
                    }
                    print
                }
            ' desktop/build/linux/nfpm/nfpm.yaml > "$NFPM_CONF"

            DEB_DEST="$OUT_DIR/audiliberate-desktop_${PKG_VERSION}_linux_${DEB_ARCH}.deb"
            RPM_DEST="$OUT_DIR/audiliberate-desktop_${PKG_VERSION}_linux_${RPM_ARCH}.rpm"
            ARCH_DEST="$OUT_DIR/audiliberate-desktop_${PKG_VERSION}_linux_${ARCHLINUX_ARCH}.pkg.tar.zst"

            pkg_ok=1
            GOARCH="$TARGET_ARCH" PKG_VERSION="$PKG_VERSION" MAINTAINER="$MAINTAINER" \
                "$NFPM_BIN" package -f "$NFPM_CONF" -p deb -t "$DEB_DEST" || pkg_ok=0
            GOARCH="$TARGET_ARCH" PKG_VERSION="$PKG_VERSION" MAINTAINER="$MAINTAINER" \
                "$NFPM_BIN" package -f "$NFPM_CONF" -p rpm -t "$RPM_DEST" || pkg_ok=0
            GOARCH="$TARGET_ARCH" PKG_VERSION="$PKG_VERSION" MAINTAINER="$MAINTAINER" \
                "$NFPM_BIN" package -f "$NFPM_CONF" -p archlinux -t "$ARCH_DEST" || pkg_ok=0

            if [ "$pkg_ok" = "1" ]; then
                echo "  DEB written:  $DEB_DEST"
                echo "  RPM written:  $RPM_DEST"
                echo "  Arch written: $ARCH_DEST"
            else
                echo "warning: one or more nfpm packages failed" >&2
                if [ "$REQUIRE_LINUX_PKGS" = "1" ]; then
                    exit 1
                fi
            fi
        fi
    fi
fi

shopt -s nullglob
DIST_FILES=(
    "$OUT_DIR"/*.dmg
    "$OUT_DIR"/*.AppImage
    "$OUT_DIR"/*.tar.gz
    "$OUT_DIR"/*.deb
    "$OUT_DIR"/*.rpm
    "$OUT_DIR"/*.pkg.tar.zst
)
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
