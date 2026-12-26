# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.11] - 2026-12-26

### Changed
- Joined the desktop **Download** and **Convert** toolbar buttons into **1 Download & Convert** while keeping **2 Move** separate (`desktop/`), automatically resuming at Convert for already-downloaded books and surfacing clear download or conversion failure messages in the error banner, book row, and activity log.

## [1.0.10] - 2026-12-22

### Added
- Linux / Omarchy (Walker launcher, no AUR) desktop install path: added Walker-friendly `Keywords=` and `hicolor` SVG + PNG icon bundling, a POSIX `sh` user-local installer (`scripts/install-desktop.sh`) with redirect-based latest release lookup, `SHA256SUMS` verification, absolute `Exec=` rewriting, `purego`-aware GTK3/WebKit2GTK checks, and `--uninstall`, plus `nfpm` native desktop packages (`.pkg.tar.zst`, `.deb`, `.rpm`) and `audiliberate-desktop_*_linux_amd64.tar.gz` wired into release workflows and docs.

## [1.0.9] - 2026-12-22

### Fixed
- Removed the unnecessary `rm -rf` on Go's read-only temporary module cache in `.github/workflows/build.yml` and `.github/workflows/nightly.yml` so the `Go & frontend tests` and `nightly` jobs pass cleanly on ephemeral GitHub Actions runners.

## [1.0.8] - 2026-12-22

### Fixed
- Generated Wails TypeScript bindings (`desktop/frontend/bindings`) using isolated temporary Go caches before frontend typechecking and builds in `.github/workflows/build.yml` and `.github/workflows/nightly.yml` so clean CI checkouts pass `tsc --noEmit` and `vite build` without bloating the `main` Go cache.

## [1.0.7] - 2026-12-22

### Changed
- Improved GitHub Actions cache hygiene: added `.github/workflows/cache-cleanup.yml` to delete closed-PR caches immediately and sweep tag, stale, and superseded caches weekly; gated CLI and desktop packaging jobs in `.github/workflows/build.yml` to version tags and `workflow_dispatch`; restricted Go/npm cache writes in `build.yml` and `.github/workflows/nightly.yml` to the fast test job on `main` (adding frontend `tsc`/`vite` + `desktop` Go checks to the test job); and grouped weekly Dependabot updates per ecosystem in `.github/dependabot.yml`.
- Updated dependencies: bumped `typescript` (`7.0.2` → `7.1.2`) in `desktop/frontend` and `actions/upload-pages-artifact` (`5.0.0` → `5.0.1`) in `.github/workflows/pages.yml`.

### Fixed
- Populated `desktop/frontend/dist` before `make check` and `make test-slow` in `.github/workflows/nightly.yml` (full frontend build) and `.forgejo/workflows/nightly.yml` (stub HTML for `go:embed`) so fresh checkouts pass `desktop` vet/test checks.

## [1.0.6] - 2026-12-17

### Changed
- Docked the desktop header and command panel (`desktop/frontend/`) flush to the top, left, and right edges with an opaque container surface so scrolled book rows stay clipped below it, prevented button label wrapping (`white-space: nowrap`) and `.input` width cascade on `.search-input`, and anchored a viewport-fixed multi-stop `body::before` background gradient so tall library lists have no repeating seam.

## [1.0.5] - 2026-12-15

### Added
- **Reset book status for re-download & re-conversion (`internal/store`, `desktop/`):** Added per-row and bulk **Reset** buttons to clear staged cache and pipeline state back to `Ready` (without deleting existing library files until replaced on **Move**), plus atomic destination overwrite when moving converted books from the desktop app.

## [1.0.4] - 2026-12-15

### Added
- One-click in-app **Update & Restart** for desktop releases (`desktop/updater.go`): downloads the matching platform asset over trusted GitHub HTTPS hosts, verifies it against `SHA256SUMS`, atomically swaps writable macOS `.app` bundles / Linux `.AppImage` / Windows `.exe` installs with live progress, and relaunches the updated app (falling back cleanly to GitHub Releases for system packages or read-only folders).

## [1.0.3] - 2026-12-15

### Fixed
- **Large (>4 GiB) & >255-chapter M4B container compatibility (`internal/merge`, `internal/decrypt`):**
  - Decode input parts whose trailing `mdat` uses MP4 32-bit size `0` ("to EOF") instead of failing `merge.M4B` and falling back to uncleaned `.raw.m4b` output.
  - Omit the 255-chapter-limited Nero `chpl` box when a book has more than 255 chapters (preserving all chapters via the 64-bit QuickTime `text` chapter track + `co64`), and truncate `chpl` chapter titles cleanly on UTF-8 boundaries to `<= 255` bytes.
  - Detect corrupt/32-bit-wrapped chapter tables (`stco` >4 GiB, truncated `mdhd`/`stts` durations, or invalid UTF-8/control bytes) and prefer clean Audible API chapters + sample-entry boxes.
  - Chunk merged audio sample tables in `1024`-sample chunks (`stsc`/`co64`) and strip decrypted `free`/`adrm`/`aabd`/`sinf` child boxes from audio sample entries and `aaxc`/`aax ` from `ftyp` compatible brands.

## [1.0.2] - 2026-12-15

### Added
- Live byte-level progress reporting and cancellation support during Stage 3 (**Move**) for both file renames and cross-filesystem copies.
- Non-blocking desktop startup update check against GitHub Releases (`checkUpdates` preference in Settings, dismissible update banner, and manual **Check for updates** action; notify-only without auto-downloading binaries).

### Changed
- Updated Go dependencies (`github.com/Eyevinn/mp4ff` `v0.65.0`, `modernc.org/sqlite` `v1.64.0`, `github.com/ebitengine/purego` `v0.11.3`), frontend dev dependencies (`vite` `^8.4.2`, `typescript` `^7.0.2`), and GitHub Actions workflow actions to Node 24 releases.

## [1.0.1] - 2026-12-15

### Added
- "The first launch" ad-hoc macOS Gatekeeper notice and `@crueber` GitHub Sponsors callout in `README.md` and the GitHub Pages site.
- AI-Instructions Tiers 1–3 baseline: repository governance docs (`CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, `NOTICE`, `CHANGELOG.md`), architecture and operations guides (`docs/ARCHITECTURE.md`, `docs/OPERATIONS.md`), ADRs (`docs/DECISIONS/0001-architecture-and-auth.md`, `docs/DECISIONS/0002-brand.md`), `.editorconfig`, `.gitattributes`, `.env.example`, and GitHub issue/PR/Dependabot/CODEOWNERS templates.
- `Makefile` targets and repository/product verification gates (`make check`, `fmt-check`, `lint`, `test`, `repo-check`, `product-check`).
- SHA-pinned GitHub Actions workflows and nightly verification CI (`test-slow`, `bench`).
- SEO metadata, favicons, custom `404.html`, and compressed social preview assets for the GitHub Pages site.

### Fixed
- Authenticated Forgejo AppImage `type2-runtime` fetch to avoid anonymous GitHub API rate limits during release builds.

## [1.0.0] - 2026-12-15

### Added
- Pure-Go desktop application (`desktop/`, Wails v3.1.0 `purego`) and headless CLI (`cmd/audiliberate`) with zero runtime FFmpeg, Python, or `audible-cli` dependencies.
- Streaming `Adrm` (AAX/AAXC) AES-128-CBC decryption and multi-codec M4B / unencrypted `Mpeg` passthrough (`internal/decrypt`, `internal/merge`).
- Audible `chapter_info` API chapter synthesis for books lacking usable embedded chapter atoms.
- Companion PDF download, staging, and verified move alongside `.m4b` audiobooks.
- **All Books** toggle, automatic sync, and multi-page library pagination fixes.
- Isolated ephemeral native sign-in WebView (`desktop/authwindow*.go`) on macOS (`WKWebView`) and Linux (`WebKit2GTK 4.1`) with strict HTTPS trusted-host navigation guards.
- Pure-Go cross-platform release packaging: universal macOS `.dmg`, Linux `.AppImage` and `.deb`, Windows NSIS installer and `.zip`, plus 6-target CLI archives and `SHA256SUMS`.
- Neon Glass Prism visual identity and GitHub Pages landing site (`docs/`).

## [0.1.0] - 2026-11-16

### Added
- Initial headless CLI (`cmd/audiliberate`), PKCE login helper (`cmd/audiblelogin`), pure-Go Audible client, SQLite state store, and AAX/AAXC/multipart merge pipeline foundation.

[Unreleased]: https://github.com/crueber/audiliberate/compare/v1.0.11...HEAD
[1.0.11]: https://github.com/crueber/audiliberate/compare/v1.0.10...v1.0.11
[1.0.10]: https://github.com/crueber/audiliberate/compare/v1.0.9...v1.0.10
[1.0.9]: https://github.com/crueber/audiliberate/compare/v1.0.8...v1.0.9
[1.0.8]: https://github.com/crueber/audiliberate/compare/v1.0.7...v1.0.8
[1.0.7]: https://github.com/crueber/audiliberate/compare/v1.0.6...v1.0.7
[1.0.6]: https://github.com/crueber/audiliberate/compare/v1.0.5...v1.0.6
[1.0.5]: https://github.com/crueber/audiliberate/compare/v1.0.4...v1.0.5
[1.0.4]: https://github.com/crueber/audiliberate/compare/v1.0.3...v1.0.4
[1.0.3]: https://github.com/crueber/audiliberate/compare/v1.0.2...v1.0.3
[1.0.2]: https://github.com/crueber/audiliberate/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/crueber/audiliberate/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/crueber/audiliberate/compare/v0.1.0...v1.0.0
[0.1.0]: https://github.com/crueber/audiliberate/releases/tag/v0.1.0
