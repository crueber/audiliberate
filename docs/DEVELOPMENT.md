# Audiliberate — Developer & CLI Guide

A native desktop app and Go CLI that turns an Audible library into tagged, chaptered `.m4b` files using an in-house Audible client and a pure-Go AAX/AAXC decryptor + `mp4ff` muxer.

**Status:** M0 validated, M1 shell built, M2 client proved for AAX and AAXC, and the DB/sync/reconcile/merged-multipart pipeline is working. See [PLAN.md](../PLAN.md) for the architecture, milestones, and progress log.

---

## What works today

- `internal/aax` — AAX `adrm` key derivation, AAXC voucher decrypt, AES-128-CBC per-sample decryption (length-preserving, hardware-accelerated via Go `crypto/aes`).
- `internal/mp4` — box tree + `stsz`/`stsc`/`stco`/`co64` sample walker with bounds checking.
- `cmd/aaxdecrypt` — decrypt an AAX/AAXC and emit a playable M4B without ffmpeg/mp4v2. Verified: decoded PCM MD5 matches ffmpeg; chapters/cover/tags survive.
- `cmd/mkaaxc` — synthetic AAXC fixture builder for tests.
- `internal/audible` + `cmd/audibleprobe` — auth file import, RSA-SHA256 request signing, library pagination, signed AAX CDN URL, streaming download, and the per-file AAXC license/voucher request. No `audible-cli`, Python, or Audible SDK.
- `internal/audible` login — external-browser PKCE device registration with the current device profile (`app 4.60` / `iOS 26.2` / 40-char serial). The desktop app runs this from its welcome screen.
- `internal/store` — SQLite (`modernc.org/sqlite`, pure Go) for auth, books, parts, sync state, and reconciliation. The device key/tokens live here, not in `~/.audible`.
- `internal/decrypt` + `internal/merge` + `internal/pipeline` + `cmd/audiliberate` — DB → license → download → decrypt → verify → merge (multipart) → move, plus independent `download`, `convert`, and `move` stages. Incremental sync pulls only new purchases; reconciliation links existing files.
- `desktop/` — Wails v3.1.0 (`purego`) native app with a first-run welcome/sign-in screen, **Recent 20 / All Books** one-click selection, **Download → Convert → Move** staged workflow, destination picker, and Settings. No HTTP server, no ports. See [desktop/README.md](../desktop/README.md).

---

## Build from source

```bash
# Go engine / probes
go vet ./...
go test -race -count=1 ./...
go build -o bin/audibleprobe ./cmd/audibleprobe
go build -o bin/aaxdecrypt ./cmd/aaxdecrypt

# Native app (pure-Go Wails v3.1.0, no C compiler required)
cd desktop
CGO_ENABLED=0 wails3 build -tags purego,gtk3   # Linux GTK3 + WebKit2GTK 4.1
CGO_ENABLED=0 wails3 build -tags purego        # macOS
```

### Native desktop installers (`wails.yaml`)

```bash
cd desktop
WAILS_EXP_USE_WAKE=1 wails3 build macos   # -> bin/audiliberate.signed.dmg (works on Linux & macOS)
WAILS_EXP_USE_WAKE=1 wails3 build linux   # -> bin/audiliberate.AppImage (on Linux)
```

Paths and preferences live in `config.json` in the per-user config dir (Linux `~/.config/audiliberate/`, macOS `~/Library/Application Support/audiliberate/`), alongside `audiliberate.db` for auth, books, and sync state. The welcome screen registers a device into the DB directly; **Settings → Import audible.json** stays as an import-only migration path for an existing `audible-cli` auth file. Neither needs a restart.

| Setting | Default |
| --- | --- |
| Marketplace | `us` (`au`, `br`, `ca`, `de`, `es`, `fr`, `in`, `it`, `jp`, `uk` also supported) |
| Destination folder | `~/Audiobooks` (organized as `{author}/{title}/{title}.m4b`) |
| Staging folder | Per-user cache dir (`~/.cache/audiliberate/work`, `~/Library/Caches/audiliberate/work` on macOS, `%LocalAppData%` on Windows) |
| Database | Per-user config dir (`~/.config/audiliberate/audiliberate.db` on Linux, mode `0600`) |

Folders are created when needed. If a default cannot be used (for example an unwritable home folder) the window shows a short message with the fix instead of quitting, and the app still opens.

---

## End-to-end smoke test

```bash
# one book from the DB (multipart parents use whole-book AAXC)
./bin/audiliberate run -asin B00QU3YIQS -library ~/Audiobooks

# verify structural integrity, duration, chapters, and cover
./bin/audiliberate verify -file ~/Audiobooks/.../book.m4b
```

`cmd/audibleprobe`, `cmd/aaxdecrypt`, and `cmd/mergetest` are developer spikes for protocol/media investigation; they can still take an auth file or voucher explicitly if you need to probe one endpoint.

---

## Headless CLI scheduling (optional)

For servers or NAS boxes, the headless CLI also provides `audiliberate download`, `audiliberate convert`, `audiliberate move`, and `audiliberate daemon -schedule 03:30`. See [SCHEDULER.md](SCHEDULER.md).

---

## Appendix: headless / server setup (optional)

**You do not need this for the desktop app — it registers the device for you.** This is for servers, containers, and scripted installs where there is no window. `cmd/audiblelogin` is unchanged and independent of the desktop first-run flow.

```bash
go build -o bin/audiblelogin ./cmd/audiblelogin

# 1. open the printed URL in a browser and sign in (stores pending PKCE state privately in your config dir)
./bin/audiblelogin -mode start -country us

# 2. paste the final maplanding URL back; write the device straight into the DB
./bin/audiblelogin -mode finish \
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

# or run staged commands independently
./bin/audiliberate download -asin B00QU3YIQS
./bin/audiliberate convert -asin B00QU3YIQS
./bin/audiliberate move -asin B00QU3YIQS -library ~/Audiobooks

# dry run / whole DB
./bin/audiliberate run -all -dry-run
./bin/audiliberate run -all

# link already-downloaded files / find missing ones
./bin/audiliberate reconcile -library ~/Audiobooks

# verify the result
./bin/audiliberate verify -file ~/Audiobooks/.../book.m4b
```

The DB is at `~/.config/audiliberate/audiliberate.db` on Linux (mode `0600`). Auth is imported once and stored there; `~/.audible` is never read automatically at runtime. Per-book state in the DB means re-runs skip completed books and resume failures.

---

## Development and release

- Development happens in the primary repository. Its CI runs vet/tests/CLI cross-builds, tests the desktop app, and builds both the macOS Universal `.dmg` and Linux `.AppImage` purely in Go inside the pinned `golang:1.27` container, publishing all CLI and desktop installers on every `v*` tag.
- GitHub is a one-way mirror. The manual "publish to github" workflow bumps a version, squash-publishes the tree and pushes the tag; GitHub runners build Linux, Windows, and macOS packages plus the CLI. Nothing on GitHub ever writes back to the primary repository.
- See [PACKAGING.md](PACKAGING.md) for artifact names, signing, and notarization.

---

## Packaging

```bash
# Six CLI targets (linux/windows/darwin × amd64/arm64) -> dist/cli/
./scripts/packaging/build-cli.sh

# Desktop installers (macOS Universal DMG + Linux AppImage) -> dist/desktop/
./scripts/packaging/build-desktop.sh
```

Both `build-cli.sh` and `build-desktop.sh` run purely with Go (`CGO_ENABLED=0` + Wails v3.1.0 `purego`), so macOS Universal DMGs and Linux AppImages build directly inside the Linux `golang:1.27` container. On `v*` tags, CI publishes the full CLI matrix, macOS Universal DMG, and Linux AppImage with unified `SHA256SUMS`.

See [PACKAGING.md](PACKAGING.md) for GTK3 vs GTK4, WebView2 offline installs, Gatekeeper/notarization, the CI matrix, required secrets, and the clean-VM release checklist.

---

## Security & data model

- **Database permissions:** Device tokens, RSA signing key, activation bytes, and cookies live in `audiliberate.db` at the per-user config path (`0600` file, `0700` parent folder). No encryption at rest is layered over SQLite; rely on OS user permissions and full-disk encryption.
- **No external runtime tools:** All Audible API requests, cryptographic operations, MP4 sample parsing, and muxing run in pure Go (`internal/audible`, `internal/aax`, `internal/mp4`, `internal/decrypt`, `internal/merge`).
- **Import-only legacy auth:** `~/.audible/audible.json` is never read automatically at runtime; it is only imported on explicit user request (`Import audible.json` or `audiliberate auth import`).
- **Path & URL safety:** ASINs are validated, staging/output paths enforce directory containment, atomic file writes use unpredictable `os.CreateTemp` files, browser URL launches require HTTPS Amazon/Audible hosts, and cover fetches validate HTTPS + public IP + image magic bytes.
- **Secret hygiene:** Never commit databases, media, `.audible/`, or `.authcode` (all ignored in `.gitignore`).
