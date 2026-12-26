<div align="center">
  <img src="docs/assets/icon.png" width="96" height="96" alt="Audiliberate icon"/>
  <h1>Audiliberate</h1>
  <p><strong>Your Audible library, liberated to lossless <code>.m4b</code> audiobooks.</strong></p>
  <p>Native desktop app and CLI written in pure Go + Wails v3 — zero FFmpeg, zero Python, zero <code>audible-cli</code>.</p>
  <p>
    <a href="https://crueber.github.io/audiliberate/">Website</a> ·
    <a href="https://github.com/crueber/audiliberate/releases/latest">Download</a> ·
    <a href="#how-it-works">How It Works</a> ·
    <a href="#developer-info">Developer Info</a> ·
    <a href="docs/DEVELOPMENT.md">Full CLI &amp; Dev Guide</a> ·
    <a href="LICENSE">MIT License</a>
  </p>
</div>

<p align="center">
  <img src="docs/assets/screenshot-library.png" alt="Audiliberate Recent 20 books view showing the 1. Download &amp; Convert → 2. Move workflow"/>
</p>

---

## Why Audiliberate?

- **100% lossless M4B output:** Audible's `.aax` and `.aaxc` files already contain AAC audio wrapped in AES-128-CBC DRM. Audiliberate decrypts audio frames in place via Go's hardware-accelerated `crypto/aes` and remuxes them untouched with `mp4ff` — no re-encoding, zero quality loss, and conversions finish in seconds.
- **Intentional 2-step control:** Displays the **last 20 books** added to your account (plus an **All Books** toggle and instant filter). Click books to select them, press **1. Download & Convert** (reporting any download or conversion errors clearly), then press **2. Move** when ready.
- **One clean `.m4b` per book:** Multipart audiobooks automatically try Audible's whole-book AAXC first and seamlessly merge child AAX parts if needed — preserving chapters, cover art, series, narrators, and tags.
- **Organized `Author/Book` folders:** Moves completed files to `<destination>/<Author>/<Book>/<Book>.m4b` (customizable in Settings with live preview).
- **Zero third-party dependencies at runtime:** Owns its Audible PKCE login, RSA-signed API client, license downloader, decryptor, MP4 muxer, and SQLite state. Native OS webview window with zero open localhost ports.

---

## How it works

1. **Download & open** Audiliberate (macOS Universal `.dmg`, Linux `.AppImage`, or Windows installer).
2. **Sign in once** from the welcome screen — an isolated in-app Amazon sign-in window completes Audible's PKCE login and stores device credentials locally in SQLite (`0600`). *(Have an existing `audible.json`? Use **Settings → Import audible.json**.)*
3. **Click books to select**, then step across the toolbar:
   - **1. Download & Convert** — pulls encrypted AAXC/AAX sources, voucher keys, and cover art into staging with live MB progress, then immediately decrypts & muxes into one tagged, chaptered `.m4b` per book (supports 64-bit duration boxes for 27+ hour epics). If either phase fails for a book, the error banner, row badge, and Activity log let you know without blocking Move or the rest of the batch.
   - **2. Move** — verifies size, files books cleanly under `Author/Book`, and cleans up staging.

<p align="center">
  <img src="docs/assets/screenshot-settings.png" width="840" alt="Audiliberate Settings with live Author/Book naming preview and marketplace picker"/>
</p>

### Sensible defaults

| Setting | Default |
| --- | --- |
| **Marketplace** | `us` (`au`, `br`, `ca`, `de`, `es`, `fr`, `in`, `it`, `jp`, `uk` in Settings) |
| **Destination folder** | `~/Audiobooks` formatted as `{author}/{title}/{title}.m4b` |
| **Staging folder** | Per-user cache (`~/Library/Caches/audiliberate/work` on macOS, `~/.cache/audiliberate/work` on Linux, `%LocalAppData%` on Windows) |
| **Database** | Per-user config dir (`audiliberate.db`, mode `0600`) |

---

## Install

### Linux / Omarchy quick install (Walker launcher, no AUR)

Install the desktop app user-locally into `~/.local/bin`, `~/.local/share/applications`, and `~/.local/share/icons/hicolor` so it appears immediately in Omarchy's Walker launcher (`Super + Space`) and any XDG desktop menu — verifying `SHA256SUMS` automatically:

```sh
curl -fsSL https://raw.githubusercontent.com/crueber/audiliberate/main/scripts/install-desktop.sh | sh
```

To uninstall later without touching your database or audiobooks:

```sh
curl -fsSL https://raw.githubusercontent.com/crueber/audiliberate/main/scripts/install-desktop.sh | sh -s -- --uninstall
```

Or install a native package or portable binary from [Releases](https://github.com/crueber/audiliberate/releases/latest) (verified against `SHA256SUMS`):

#### Desktop App (`audiliberate-desktop_*`)

- **Arch / Omarchy (`x86_64`):** `sudo pacman -U audiliberate-desktop_<version>_linux_x86_64.pkg.tar.zst`
- **Debian / Ubuntu (`amd64`):** `sudo apt install ./audiliberate-desktop_<version>_linux_amd64.deb`
- **Fedora / RHEL (`x86_64`):** `sudo dnf install ./audiliberate-desktop_<version>_linux_x86_64.rpm`
- **Portable Linux (`x86_64`):** `audiliberate-desktop_<version>_linux_amd64.AppImage` (`chmod +x` and run; supports 1-click **Update & Restart**), or extract `audiliberate-desktop_<version>_linux_amd64.tar.gz` and run `./install-desktop.sh --from-archive ...`
- **macOS (Apple Silicon & Intel Universal):** `audiliberate-desktop_<version>_macos_universal.dmg` — drag `Audiliberate` into `Applications` (also `.zip`).
- **Windows (`amd64`):** `audiliberate-desktop_<version>_windows_amd64_installer.exe` or portable `audiliberate-desktop_<version>_windows_amd64.zip`.

#### Headless CLI / Server (`audiliberate_*`, without `-desktop`)

- **Linux / macOS (`amd64` & `arm64`):** `audiliberate_<version>_<os>_<arch>.tar.gz`
- **Windows (`amd64` & `arm64`):** `audiliberate_<version>_windows_<arch>.zip`

### The first launch

The app is ad-hoc signed rather than notarized by Apple, so macOS may warn you the first time it opens. If it refuses to open, go to **System Settings › Privacy & Security**, scroll down and choose **Open Anyway** once.

> Hey! It's [@crueber](https://github.com/crueber). If someone wants to pay for my Apple Developer Account, I'm happy to get rid of the annoying nag when installing this tool.
>
> [♡ Sponsor crueber on GitHub](https://github.com/sponsors/crueber)

---

## Developer Info

Audiliberate is written in **Go (`1.27`)** with a **Wails v3.1.0 (`purego`)** desktop shell and pure-Go SQLite (`modernc.org/sqlite`) + MP4 (`github.com/Eyevinn/mp4ff`) stack. No CGo is required for CLI or purego macOS/Linux desktop builds.

### Architecture

```
internal/audible    In-house auth, PKCE login, RSA-SHA256 signing, library/children, AAX/AAXC licensing & downloads
internal/aax        AAX adrm key derivation, AAXC voucher keys, AES-128-CBC sample decryptor
internal/mp4        Lightweight bounds-checked ISO BMFF box & sample-table reader
internal/decrypt    In-place AAX/AAXC -> M4B decryptor
internal/merge      mp4ff-based multipart merger, 64-bit durations, chapters, iTunes tags & cover art
internal/store      Pure-Go SQLite auth, books, parts, incremental sync, staged paths & reconciliation
internal/pipeline   Independent Download / Convert / Move stages, naming templates & cover fetch
cmd/audiliberate    Headless CLI (sync, list, run, download, convert, move, reconcile, verify, daemon)
cmd/audiblelogin    Standalone CLI PKCE device registration
desktop/            Wails v3.1.0 native desktop app, bindings, TypeScript frontend & Wake packaging manifest
```

### Build, test, and package

```bash
# Vet, race-test, and build core Go modules & CLI
go vet ./...
go test -race -count=1 ./...
go build ./...

# Desktop tests & pure-Go run/package (CGO_ENABLED=0; omit -race when CGo is disabled, or run `make test`)
cd desktop
CGO_ENABLED=0 go test -tags purego -count=1 ./...
WAILS_EXP_USE_WAKE=1 wails3 build macos   # -> bin/audiliberate.signed.dmg (works on Linux & macOS)
WAILS_EXP_USE_WAKE=1 wails3 build linux   # -> bin/audiliberate.AppImage (on Linux)

# Full release artifact matrices -> dist/cli/ and dist/desktop/
../scripts/packaging/build-cli.sh
../scripts/packaging/build-desktop.sh
```

### Security & storage notes

- **Database as source of truth:** Device keys, OAuth tokens, activation bytes, and book state live in SQLite (`0600` file inside `0700` dir) with no extra passphrase encryption layered on top; `~/.audible/audible.json` is an import-only migration path.
- **No runtime subprocesses or localhost server:** The desktop app communicates directly with the native webview via Wails bindings, and all Audible crypto/media operations execute in pure Go.

### More documentation

- **[Architecture Overview](docs/ARCHITECTURE.md)** & **[ADR 0001: Architecture & Auth](docs/DECISIONS/0001-architecture-and-auth.md)** — package boundaries, data flow, and auth/interface decisions.
- **[Operations & Troubleshooting Guide](docs/OPERATIONS.md)** — SQLite schema/locations, staging recovery, and log diagnostics.
- **[Full Developer & Headless CLI Guide](docs/DEVELOPMENT.md)** — all CLI commands, server/headless setup, smoke tests, and protocol probes.
- **[Packaging & Release Guide](docs/PACKAGING.md)** — Forgejo/GitHub CI, pure-Go DMG & AppImage details, Gatekeeper/notarization, and WebView2.
- **[Desktop Shell README](desktop/README.md)** — Wails layout, defaults, and frontend structure.
- **[Headless CLI Scheduler](docs/SCHEDULER.md)** & **[Architecture Plan](PLAN.md)**.
- **[Contributing](CONTRIBUTING.md)** · **[Security Policy](SECURITY.md)** · **[Changelog](CHANGELOG.md)**.

---

## License

Audiliberate is free and open source — now and always — under the [MIT License](LICENSE).
