#!/usr/bin/env bash
#
# Cross-build the headless Audiliberate CLI for every supported OS/arch,
# archive each binary, and write a SHA-256 manifest.
#
# Outputs (default): dist/cli/
#   audiliberate_<version>_<goos>_<goarch>.tar.gz   (linux, darwin)
#   audiliberate_<version>_<goos>_<goarch>.zip      (windows)
#   raw/<name>                                      (uncompressed binaries)
#   SHA256SUMS
#
# Environment overrides:
#   VERSION   version string (default: git describe --tags --always --dirty, else "dev")
#   COMMIT    commit string  (default: git rev-parse --short HEAD, else "unknown")
#   DATE      build timestamp (default: current UTC time, ISO-8601)
#   OUT_DIR   output directory (default: <repo>/dist/cli)
#
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

git_value() {
    if git rev-parse --git-dir >/dev/null 2>&1; then
        "$@" 2>/dev/null || true
    fi
}

VERSION="${VERSION:-$(git_value git describe --tags --always --dirty)}"
VERSION="${VERSION:-dev}"
VERSION="${VERSION#v}"
COMMIT="${COMMIT:-$(git_value git rev-parse --short HEAD)}"
COMMIT="${COMMIT:-unknown}"
DATE="${DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
OUT_DIR="${OUT_DIR:-$ROOT_DIR/dist/cli}"

# Build metadata for anything that exposes it. The CLI does not currently
# declare main.version/main.commit/main.date; the linker accepts these and they
# become live as soon as the command adds the variables. VCS metadata is also
# available through `go version -m`.
LDFLAGS="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}"

TARGETS=(
    "linux/amd64"
    "linux/arm64"
    "windows/amd64"
    "windows/arm64"
    "darwin/amd64"
    "darwin/arm64"
)

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR/raw" "$OUT_DIR/stage"

echo "Building audiliberate ${VERSION} (${COMMIT})"
echo "Output: ${OUT_DIR}"

for target in "${TARGETS[@]}"; do
    GOOS="${target%/*}"
    GOARCH="${target#*/}"
    NAME="audiliberate_${VERSION}_${GOOS}_${GOARCH}"
    EXT=""
    if [ "$GOOS" = "windows" ]; then
        EXT=".exe"
    fi

    echo "  -> ${GOOS}/${GOARCH}"
    CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
        go build \
        -trimpath \
        -buildvcs=false \
        -ldflags "$LDFLAGS" \
        -o "$OUT_DIR/raw/${NAME}${EXT}" \
        ./cmd/audiliberate

    STAGE="$OUT_DIR/stage/$NAME"
    mkdir -p "$STAGE"
    cp "$OUT_DIR/raw/${NAME}${EXT}" "$STAGE/audiliberate${EXT}"

    if [ "$GOOS" = "windows" ]; then
        if ! command -v zip >/dev/null 2>&1; then
            echo "error: zip is required to package Windows artifacts" >&2
            exit 1
        fi
        (cd "$STAGE" && zip -q -r "$OUT_DIR/${NAME}.zip" .)
    else
        tar -C "$OUT_DIR/stage" -czf "$OUT_DIR/${NAME}.tar.gz" "$NAME"
    fi
    rm -rf "$STAGE"
done

rmdir "$OUT_DIR/stage" 2>/dev/null || true

# Manifest for the distributable archives (and the raw binaries next to them).
if command -v sha256sum >/dev/null 2>&1; then
    (cd "$OUT_DIR" && sha256sum ./*.tar.gz ./*.zip raw/* > SHA256SUMS)
elif command -v shasum >/dev/null 2>&1; then
    (cd "$OUT_DIR" && shasum -a 256 ./*.tar.gz ./*.zip raw/* > SHA256SUMS)
else
    echo "error: sha256sum or shasum is required" >&2
    exit 1
fi

echo
echo "Artifacts:"
ls -lh "$OUT_DIR"/*.tar.gz "$OUT_DIR"/*.zip "$OUT_DIR"/raw/* 2>/dev/null || true
echo
echo "SHA256SUMS: $OUT_DIR/SHA256SUMS"
cat "$OUT_DIR/SHA256SUMS"
