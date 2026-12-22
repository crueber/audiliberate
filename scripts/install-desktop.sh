#!/bin/sh
set -eu

REPO="${AUDILIBERATE_REPO:-crueber/audiliberate}"
BIN_DIR="${AUDILIBERATE_BIN_DIR:-$HOME/.local/bin}"
DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"
CACHE_HOME="${XDG_CACHE_HOME:-$HOME/.cache}"

APP_BIN="audiliberate-desktop"
DESKTOP_ID="audiliberate"

FROM_ARCHIVE=""
CHECKSUMS_PATH=""
REQ_VERSION=""
DO_UNINSTALL=0
WORK_DIR=""

cleanup() {
  if [ -n "$WORK_DIR" ] && [ -d "$WORK_DIR" ]; then
    rm -rf "$WORK_DIR"
  fi
}
trap cleanup EXIT INT TERM

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat <<'EOF'
Install or uninstall the Audiliberate Desktop app for Linux (user-local, XDG/Walker ready).

Usage:
  install-desktop.sh [options]

Options:
  --from-archive <path>  Install from a local audiliberate-desktop_*.tar.gz archive
  --checksums <path>     Verify --from-archive against a local SHA256SUMS file
  --version <ver>        Install a specific GitHub release tag (e.g. v1.0.9)
  --repo <owner/repo>    GitHub repository slug (default: crueber/audiliberate)
  --bin-dir <dir>        Binary install directory (default: ~/.local/bin)
  --data-dir <dir>       XDG data directory (default: ~/.local/share)
  --uninstall            Remove binary, .desktop entry, and icons (keeps DB & audiobooks)
  -h, --help             Show this help message
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --from-archive)
      [ $# -ge 2 ] || die "--from-archive requires a path"
      FROM_ARCHIVE="$2"
      shift 2
      ;;
    --checksums)
      [ $# -ge 2 ] || die "--checksums requires a path"
      CHECKSUMS_PATH="$2"
      shift 2
      ;;
    --version)
      [ $# -ge 2 ] || die "--version requires a version string"
      REQ_VERSION="$2"
      shift 2
      ;;
    --repo)
      [ $# -ge 2 ] || die "--repo requires owner/repo"
      REPO="$2"
      shift 2
      ;;
    --bin-dir)
      [ $# -ge 2 ] || die "--bin-dir requires a directory"
      BIN_DIR="$2"
      shift 2
      ;;
    --data-dir)
      [ $# -ge 2 ] || die "--data-dir requires a directory"
      DATA_HOME="$2"
      shift 2
      ;;
    --uninstall)
      DO_UNINSTALL=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      die "Unknown option: $1 (try --help)"
      ;;
  esac
done

refresh_caches() {
  if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database -q "$DATA_HOME/applications" >/dev/null 2>&1 || true
  fi
  if command -v gtk-update-icon-cache >/dev/null 2>&1; then
    gtk-update-icon-cache -q -t -f "$DATA_HOME/icons/hicolor" >/dev/null 2>&1 || true
  fi
}

do_uninstall() {
  _bin_file="$BIN_DIR/$APP_BIN"
  _desktop_file="$DATA_HOME/applications/${DESKTOP_ID}.desktop"
  _svg_icon="$DATA_HOME/icons/hicolor/scalable/apps/${DESKTOP_ID}.svg"
  _png_icon="$DATA_HOME/icons/hicolor/256x256/apps/${DESKTOP_ID}.png"

  rm -f "$_bin_file" "$_desktop_file" "$_svg_icon" "$_png_icon"
  refresh_caches

  printf 'Uninstalled Audiliberate Desktop:\n'
  printf '  removed %s\n' "$_bin_file"
  printf '  removed %s\n' "$_desktop_file"
  printf '  removed %s\n' "$_svg_icon"
  printf '  removed %s\n' "$_png_icon"
  printf 'Preserved user data (if present):\n'
  printf '  config/DB: %s/audiliberate\n' "$CONFIG_HOME"
  printf '  cache:     %s/audiliberate\n' "$CACHE_HOME"
  printf '  library:   %s/Audiobooks\n' "$HOME"
}

verify_sha256() {
  _file="$1"
  _sums="$2"
  _base=$(basename "$_file")
  _expected=$(awk -v fname="$_base" '
    NF >= 2 {
      name = $2
      sub(/^\*/, "", name)
      sub(/^.*\//, "", name)
      if (name == fname) {
        print $1
        exit
      }
    }
  ' "$_sums" | tr '[:upper:]' '[:lower:]')
  [ -n "$_expected" ] || die "Checksum entry not found for $_base in $_sums"

  if command -v sha256sum >/dev/null 2>&1; then
    _actual=$(sha256sum "$_file" | awk '{print $1}' | tr '[:upper:]' '[:lower:]')
  elif command -v shasum >/dev/null 2>&1; then
    _actual=$(shasum -a 256 "$_file" | awk '{print $1}' | tr '[:upper:]' '[:lower:]')
  else
    die "Neither sha256sum nor shasum found; cannot verify download checksum"
  fi

  if [ "$_actual" != "$_expected" ]; then
    die "SHA-256 mismatch for $_base (expected $_expected, got $_actual)"
  fi
}

download_file() {
  _url="$1"
  _dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$_url" -o "$_dest" || die "Failed to download $_url"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$_dest" "$_url" || die "Failed to download $_url"
  else
    die "Neither curl nor wget found; install curl or use --from-archive"
  fi
}

resolve_latest_tag() {
  _latest_url="https://github.com/${REPO}/releases/latest"
  _final=""
  if command -v curl >/dev/null 2>&1; then
    _final=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$_latest_url" 2>/dev/null || true)
    case "$_final" in
      */releases/tag/v*) ;;
      *) _final=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$_latest_url" 2>/dev/null || true) ;;
    esac
  elif command -v wget >/dev/null 2>&1; then
    _final=$(wget --max-redirect=5 --spider -S "$_latest_url" 2>&1 | sed -n 's/^[[:space:]]*[Ll]ocation:[[:space:]]*//p' | tail -n 1 | tr -d '\r')
  else
    die "Neither curl nor wget found; install curl or use --from-archive"
  fi

  _tag="${_final##*/}"
  case "$_tag" in
    v[0-9]*)
      case "$_tag" in
        */*|*" "*|*"	"*) die "Invalid resolved release tag: $_tag" ;;
      esac
      ;;
    *) die "Could not resolve latest release tag from $_latest_url (got: $_final)" ;;
  esac
  printf '%s\n' "$_tag"
}

check_linux_runtime_libs() {
  [ "$(uname -s)" = "Linux" ] || return 0
  _ldconfig=""
  if command -v ldconfig >/dev/null 2>&1; then
    _ldconfig=$(command -v ldconfig)
  elif [ -x /sbin/ldconfig ]; then
    _ldconfig=/sbin/ldconfig
  elif [ -x /usr/sbin/ldconfig ]; then
    _ldconfig=/usr/sbin/ldconfig
  fi

  _missing_gtk=1
  _missing_webkit=1
  if [ -n "$_ldconfig" ]; then
    _cache=$("$_ldconfig" -p 2>/dev/null || true)
    case "$_cache" in
      *libgtk-3.so.0*) _missing_gtk=0 ;;
    esac
    case "$_cache" in
      *libwebkit2gtk-4.1.so.0*) _missing_webkit=0 ;;
    esac
  fi

  if [ "$_missing_gtk" -eq 1 ]; then
    for _p in /usr/lib/libgtk-3.so.0* /usr/lib64/libgtk-3.so.0* /usr/lib/*-linux-gnu/libgtk-3.so.0* /lib/*-linux-gnu/libgtk-3.so.0*; do
      if [ -e "$_p" ]; then
        _missing_gtk=0
        break
      fi
    done
  fi
  if [ "$_missing_webkit" -eq 1 ]; then
    for _p in /usr/lib/libwebkit2gtk-4.1.so.0* /usr/lib64/libwebkit2gtk-4.1.so.0* /usr/lib/*-linux-gnu/libwebkit2gtk-4.1.so.0* /lib/*-linux-gnu/libwebkit2gtk-4.1.so.0*; do
      if [ -e "$_p" ]; then
        _missing_webkit=0
        break
      fi
    done
  fi

  if [ "$_missing_gtk" -eq 1 ] || [ "$_missing_webkit" -eq 1 ]; then
    printf '\nWarning: missing runtime libraries for Audiliberate Desktop' >&2
    [ "$_missing_gtk" -eq 1 ] && printf ' (libgtk-3.so.0)' >&2
    [ "$_missing_webkit" -eq 1 ] && printf ' (libwebkit2gtk-4.1.so.0)' >&2
    printf '.\nInstall GTK3 + WebKit2GTK 4.1 with your package manager:\n' >&2
    printf '  Arch / Omarchy:  sudo pacman -S gtk3 webkit2gtk-4.1\n' >&2
    printf '  Debian / Ubuntu: sudo apt install libgtk-3-0 libwebkit2gtk-4.1-0\n' >&2
    printf '  Fedora / RHEL:   sudo dnf install gtk3 webkit2gtk4.1\n' >&2
  fi
}

if [ "$DO_UNINSTALL" -eq 1 ]; then
  do_uninstall
  exit 0
fi

command -v tar >/dev/null 2>&1 || die "tar is required"
WORK_DIR=$(mktemp -d)
ARCHIVE_PATH=""

if [ -n "$FROM_ARCHIVE" ]; then
  [ -f "$FROM_ARCHIVE" ] || die "Archive not found: $FROM_ARCHIVE"
  ARCHIVE_PATH="$FROM_ARCHIVE"
  if [ -n "$CHECKSUMS_PATH" ]; then
    [ -f "$CHECKSUMS_PATH" ] || die "Checksums file not found: $CHECKSUMS_PATH"
    verify_sha256 "$ARCHIVE_PATH" "$CHECKSUMS_PATH"
  fi
else
  _os=$(uname -s)
  [ "$_os" = "Linux" ] || die "Remote desktop installer supports Linux only (detected: $_os). Use --from-archive to test locally."

  _mach=$(uname -m)
  case "$_mach" in
    x86_64|amd64) ARCH="amd64" ;;
    aarch64|arm64)
      die "Prebuilt Linux desktop releases target x86_64 (amd64). For ARM64 servers, download the headless CLI archive audiliberate_<version>_linux_arm64.tar.gz from GitHub Releases."
      ;;
    *)
      die "Unsupported Linux architecture: $_mach (desktop releases target x86_64 / amd64)"
      ;;
  esac

  if [ -n "$REQ_VERSION" ]; then
    TAG="v${REQ_VERSION#v}"
  else
    TAG=$(resolve_latest_tag)
  fi
  VERSION="${TAG#v}"
  ARCHIVE_NAME="audiliberate-desktop_${VERSION}_linux_${ARCH}.tar.gz"
  BASE_URL="https://github.com/${REPO}/releases/download/${TAG}"
  ARCHIVE_PATH="$WORK_DIR/$ARCHIVE_NAME"
  SUMS_FILE="$WORK_DIR/SHA256SUMS"

  printf 'Downloading Audiliberate Desktop %s (%s)...\n' "$TAG" "$ARCH"
  download_file "${BASE_URL}/${ARCHIVE_NAME}" "$ARCHIVE_PATH"
  download_file "${BASE_URL}/SHA256SUMS" "$SUMS_FILE"
  verify_sha256 "$ARCHIVE_PATH" "$SUMS_FILE"
  printf 'Verified %s against SHA256SUMS.\n' "$ARCHIVE_NAME"
fi

EXTRACT_DIR="$WORK_DIR/extract"
mkdir -p "$EXTRACT_DIR"
tar -xzf "$ARCHIVE_PATH" -C "$EXTRACT_DIR"

SRC_ROOT=""
if [ -f "$EXTRACT_DIR/$APP_BIN" ]; then
  SRC_ROOT="$EXTRACT_DIR"
else
  for _cand in "$EXTRACT_DIR"/*; do
    if [ -d "$_cand" ] && [ -f "$_cand/$APP_BIN" ]; then
      SRC_ROOT="$_cand"
      break
    fi
  done
fi
[ -n "$SRC_ROOT" ] || die "Could not find $APP_BIN inside $ARCHIVE_PATH"

SRC_BIN="$SRC_ROOT/$APP_BIN"
SRC_DESKTOP="$SRC_ROOT/${DESKTOP_ID}.desktop"
SRC_SVG="$SRC_ROOT/share/icons/hicolor/scalable/apps/${DESKTOP_ID}.svg"
SRC_PNG="$SRC_ROOT/share/icons/hicolor/256x256/apps/${DESKTOP_ID}.png"

[ -f "$SRC_DESKTOP" ] || die "Missing ${DESKTOP_ID}.desktop inside archive"
[ -f "$SRC_SVG" ] || die "Missing SVG icon inside archive"
[ -f "$SRC_PNG" ] || die "Missing 256x256 PNG icon inside archive"

mkdir -p \
  "$BIN_DIR" \
  "$DATA_HOME/applications" \
  "$DATA_HOME/icons/hicolor/scalable/apps" \
  "$DATA_HOME/icons/hicolor/256x256/apps"

ABS_BIN_DIR=$(cd "$BIN_DIR" && pwd)
ABS_BIN_PATH="$ABS_BIN_DIR/$APP_BIN"

TMP_BIN=$(mktemp "$ABS_BIN_DIR/.${APP_BIN}.XXXXXX")
cp "$SRC_BIN" "$TMP_BIN"
chmod 0755 "$TMP_BIN"
mv -f "$TMP_BIN" "$ABS_BIN_PATH"

cp "$SRC_SVG" "$DATA_HOME/icons/hicolor/scalable/apps/${DESKTOP_ID}.svg"
chmod 0644 "$DATA_HOME/icons/hicolor/scalable/apps/${DESKTOP_ID}.svg"

cp "$SRC_PNG" "$DATA_HOME/icons/hicolor/256x256/apps/${DESKTOP_ID}.png"
chmod 0644 "$DATA_HOME/icons/hicolor/256x256/apps/${DESKTOP_ID}.png"

case "$ABS_BIN_PATH" in
  *" "*) EXEC_VALUE="\"$ABS_BIN_PATH\"" ;;
  *) EXEC_VALUE="$ABS_BIN_PATH" ;;
esac
TMP_DESKTOP="$WORK_DIR/${DESKTOP_ID}.desktop"
EXEC_LINE="Exec=${EXEC_VALUE}" awk '
  BEGIN { replaced = 0 }
  /^Exec=/ { print ENVIRON["EXEC_LINE"]; replaced = 1; next }
  { print }
  END { if (!replaced) print ENVIRON["EXEC_LINE"] }
' "$SRC_DESKTOP" > "$TMP_DESKTOP"
cp "$TMP_DESKTOP" "$DATA_HOME/applications/${DESKTOP_ID}.desktop"
chmod 0644 "$DATA_HOME/applications/${DESKTOP_ID}.desktop"

refresh_caches
check_linux_runtime_libs

printf '\nInstalled Audiliberate Desktop:\n'
printf '  binary:   %s\n' "$ABS_BIN_PATH"
printf '  desktop:  %s/applications/%s.desktop\n' "$DATA_HOME" "$DESKTOP_ID"
printf '  svg icon: %s/icons/hicolor/scalable/apps/%s.svg\n' "$DATA_HOME" "$DESKTOP_ID"
printf '  png icon: %s/icons/hicolor/256x256/apps/%s.png\n' "$DATA_HOME" "$DESKTOP_ID"
printf '\nOpen your launcher (e.g. Omarchy Walker via Super + Space) and search "Audiliberate" or "audiobook".\n'

case ":${PATH:-}:" in
  *":$ABS_BIN_DIR:"*) ;;
  *)
    printf 'Note: %s is not in your shell PATH (Walker still works via the absolute Exec= entry).\n' "$ABS_BIN_DIR"
    ;;
esac
