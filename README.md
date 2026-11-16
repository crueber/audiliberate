# Audiliberate

A native desktop app that turns an Audible library into tagged, chaptered
`.m4b` files. Go + Wails v3, with an in-house Audible client and a pure-Go
AAX/AAXC decryptor.

**Status:** M0 validated, M1 shell built, M2 client proved for AAX and AAXC,
and the DB/sync/reconcile/merged‑multipart pipeline is working. See
[PLAN.md](PLAN.md) for the architecture, milestones, and progress log.

## Start here: download, open, sign in, sync, run

1. **Download** the release for your OS (Windows installer/zip, macOS `.app`,
   or the Linux AppImage/DEB/tar.gz) from the releases page.
2. **Open Audiliberate.** It starts on a welcome screen — no terminal, flags,
   or config file to edit.
3. **Press “Sign in to Audible”.** The desktop app does device registration
   itself: your browser opens on Amazon, you sign in, and you paste the final
   `amazon.com/ap/maplanding` address back into the window. There is exactly one
   sign-in screen, and you can reopen it later from the Auth card or Settings.
4. **Press “Sync my library”, then “Run all”.** Books are downloaded,
   decrypted, tagged, and written as one `.m4b` per book. After that the
   default nightly schedule (03:30) keeps the library current on its own.

Nothing above needs the CLI, Python, ffmpeg, or `audible-cli`.

**Sensible defaults, zero configuration.** Change any of these in Settings:

| What | Default |
| --- | --- |
| Marketplace | `us` (Australia, Brazil, Canada, France, Germany, India, Italy, Japan, Spain, UK are in the picker) |
| Library | `~/Audiobooks` (created on first launch) |
| Staging | the per-user cache dir (`~/.cache/audiliberate/work`, `~/Library/Caches/...` on macOS, `%LocalAppData%` on Windows) |
| Database | the per-user config dir (`~/.config/audiliberate/audiliberate.db` on Linux) |
| Schedule | daily incremental run at 03:30 local, catch up after launch |

Folders are created when needed. If a default cannot be used (for example an
unwritable home folder) the window shows a short message with the fix instead of
quitting, and the app still opens.

## What works today

- `internal/aax` — AAX `adrm` key derivation, AAXC voucher decrypt, AES‑128‑CBC
  per-sample decryption (length‑preserving).
- `internal/mp4` — box tree + `stsz`/`stsc`/`stco`/`co64` sample walker.
- `cmd/aaxdecrypt` — decrypt an AAX/AAXC and emit a playable M4B without
  ffmpeg/mp4v2. Verified: decoded PCM MD5 matches ffmpeg; chapters/cover/tags
  survive.
- `cmd/mkaaxc` — synthetic AAXC fixture builder for tests.
- `internal/audible` + `cmd/audibleprobe` — auth file import, RSA‑SHA256 request
  signing, library pagination, signed AAX CDN URL, streaming download, and the
  per‑file AAXC license/voucher request. No audible-cli/Python/SDK.
- `internal/audible` login — external-browser PKCE device registration with the
  current device profile (app 4.60 / iOS 26.2 / 40‑char serial). The desktop
  app runs this from its welcome screen.
- `internal/store` — SQLite (pure Go) for auth, books, parts, sync state, and
  reconciliation. The device key/tokens live here, not in `~/.audible`.
- `internal/decrypt` + `internal/merge` + `internal/pipeline` +
  `cmd/audiliberate` — DB → license → download → decrypt → verify → merge
  (multipart) → move. Incremental sync pulls only new purchases; reconciliation
  links existing files.
- `desktop/` — Wails v3 native app with a first-run welcome/sign-in screen, Now /
  Library / Settings screens, live run log/progress, native file/folder pickers,
  and the device login flow. No HTTP server, no ports.

## Build

```bash
# Go engine / probes
go test ./...
go build -o bin/audibleprobe ./cmd/audibleprobe
go build -o bin/aaxdecrypt ./cmd/aaxdecrypt

# Native app (Linux, legacy GTK3 + WebKit2GTK 4.1 on this box)
cd desktop
wails3 build -tags gtk3
```

On a distro with WebKitGTK 6.0, omit `-tags gtk3`.

## Native app

```bash
cd desktop
wails3 build -tags gtk3   # WebKitGTK 6.0 users can omit the tag
./bin/audiliberate
```

Double-clicking the built app opens the window; only the login item uses
`--hidden` to start in the tray. Paths and preferences live in
`config.json` in the per-user config dir (Linux `~/.config/audiliberate/`),
alongside `audiliberate.db` for auth, books, and sync state. The welcome screen
registers a device into the DB directly; **Settings → Import audible.json**
stays as a migration path for an existing `audible-cli` auth file. Neither
needs a restart: the Now screen reloads with the book count and next run as soon
as sign-in finishes.

## End-to-end smoke test

```bash
# one book from the DB (multipart parents use whole-book AAXC)
./bin/audiliberate run -asin B00QU3YIQS -library ~/Audiobooks

# verify
./bin/audiliberate verify -file ~/Audiobooks/.../book.m4b
```

`cmd/audibleprobe`, `cmd/aaxdecrypt`, and `cmd/mergetest` are developer spikes
for protocol/media investigation; they can still take an auth file or voucher
explicitly if you need to probe one endpoint.

## Scheduling and desktop integration

The native app can replace the old `latest.sh` cron:

- nightly/incremental schedule (default 03:30), missed-run catch-up, or interval
- system tray: Show, Run now, Stop, Open Library, Quit
- close-to-tray so the scheduler keeps running
- launch-at-login (Wails autostart, started with `--hidden`)
- headless `audiliberate daemon -schedule 03:30` for a NAS/systemd

See [docs/SCHEDULER.md](docs/SCHEDULER.md).

## Appendix: headless / server setup (optional)

**You do not need this for the desktop app — it registers the device for you.**
This is for servers, containers, and scripted installs where there is no
window. `cmd/audiblelogin` is unchanged and unsupported by the desktop
first-run flow.

```bash
go build -o bin/audiblelogin ./cmd/audiblelogin

# 1. open the printed URL in a browser and sign in
./bin/audiblelogin -mode start -country us -state /tmp/audible-login.json

# 2. paste the final maplanding URL back; write the device straight into the DB
./bin/audiblelogin -mode finish \
  -state /tmp/audible-login.json \
  -response 'https://www.amazon.com/ap/maplanding?openid.oa2.authorization_code=...' \
  -db ~/.config/audiliberate/audiliberate.db
```

The headless pipeline:

```bash
go build -o bin/audiliberate ./cmd/audiliberate

# one-time import from audible-cli; after this the DB is the source of truth
./bin/audiliberate auth import -auth ~/.audible/audible.json

# full sync, then incremental syncs pull only new purchases
./bin/audiliberate sync -full
./bin/audiliberate sync

# list the DB (and cached multipart parts)
./bin/audiliberate list -parts -limit 5

# one book; multipart parents are downloaded as one whole-book AAXC
./bin/audiliberate run -asin B00QU3YIQS -library ~/Audiobooks -prefer best

# dry run / whole DB
./bin/audiliberate run -all -dry-run
./bin/audiliberate run -all

# link already-downloaded files / find missing ones
./bin/audiliberate reconcile -library ~/Audiobooks

# verify the result
./bin/audiliberate verify -file ~/Audiobooks/.../book.m4b
```

The DB is at `~/.config/audiliberate/audiliberate.db` on Linux (mode 0600).
Auth is imported once and stored there; `~/.audible` is no longer read by the
app. Per-book state in the DB means re-runs skip completed books and resume
failures.

## Development and release

- Development happens in the primary repository. Its CI runs vet/tests/CLI
  cross-builds on push and pull request, and publishes a CLI release for every
  `v*` tag.
- GitHub is a one-way mirror. The manual “publish to github” workflow bumps a
  version, squash-publishes the tree and pushes the tag; GitHub runners build
  the Linux, Windows and macOS desktop apps plus the CLI and publish the GitHub
  release. Nothing on GitHub ever writes back to the primary repository.
- Both carry the same tags. Their releases differ only in what each build farm
  can produce: the primary CI ships the headless CLI, GitHub adds the desktop
  packages.
- See [docs/PACKAGING.md](docs/PACKAGING.md) for artifact names, signing and
  notarization.

## Security

The device key, refresh token, activation bytes, and cookies are stored in the
SQLite DB at the per-user config path (`~/.config/audiliberate/audiliberate.db`
on Linux), mode 0600. The app never reads `~/.audible` after the one-time
import. The DB itself is not encrypted at rest; keep it 0600 and use full-disk
encryption, or ask for the keyring wrapper next. Never commit the DB or the
migration `.audible/`/`.authcode` files — they are in `.gitignore`.

## Packaging

```bash
# Six CLI targets (linux/windows/darwin × amd64/arm64) -> dist/cli/
scripts/packaging/build-cli.sh

# Linux desktop app (GTK3/WebKit2GTK 4.1 by default) -> dist/desktop/
scripts/packaging/build-desktop.sh
MAKE_APPIMAGE=1 scripts/packaging/build-desktop.sh   # + AppImage
TAGS= scripts/packaging/build-desktop.sh             # GTK4/WebKitGTK 6.0
```

CI builds the CLI matrix, packages Linux (tar.gz/DEB/AppImage), Windows (zip +
NSIS installer), and macOS (`.app` zip, optional DMG), and publishes the
complete set to both releases on `v*` tags. Signing and notarization only run
when the corresponding repository secrets exist, so pull requests never fail
for lack of certificates.

See [docs/PACKAGING.md](docs/PACKAGING.md) for GTK3 vs GTK4, WebView2 offline
installs, Gatekeeper/notarization, the CI matrix, required secrets, and the
clean-VM release checklist.
