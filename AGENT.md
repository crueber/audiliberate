# Audiliberate — agent instructions

## Product

Native desktop app (Go + Wails v3) that turns an Audible library into one
tagged, chaptered `.m4b` per book. It has its own Audible API client and a
pure-Go media path; it does not shell out to `audible-cli`, Python, ffmpeg, or
mp4v2 at runtime.

## Non-negotiable decisions

- **No encryption at rest.** The SQLite database at
  `~/.config/audiliberate/audiliberate.db` is mode `0600` and is accepted as-is.
  Do **not** add keyring/AES/passphrase encryption for the DB or auth fields.
- **The database is the source of truth** for auth, books, parts, sync state,
  and reconciliation. `~/.audible/audible.json` is an **import-only** migration
  path; the app must not read it at runtime.
- **The Audible client is ours.** No third-party Audible downloader/library.
- **One M4B per book.** Multipart books prefer the parent-ASIN whole-book
  AAXC. If that is unavailable, download child AAX parts and merge them into
  one M4B. Never emit a multi-file book.
- **Mux with `github.com/Eyevinn/mp4ff`** (MIT), not a hand-rolled MP4 writer.
- **SQLite is `modernc.org/sqlite`** (pure Go).
- **UI is a native window with an embedded webview**, no localhost server, no
  browser tab, no ports.
- **Drop-in replacement for `latest.sh`:** incremental sync → license →
  download → decrypt → verify/merge → move, with per-book state.

## Architecture

```
internal/audible   own auth/signing/library/children/AAX/AAXC/login
internal/aax       AAX adrm derivation, AAXC voucher, sample decrypt
internal/mp4       small box parser used by decrypt/verify/reconcile
internal/decrypt   AAX/AAXC -> M4B
internal/merge     mp4ff-based multipart merge + metadata/chapters/cover
internal/store     SQLite auth/books/parts/sync/reconcile
internal/pipeline  DB -> license -> download -> decrypt -> merge -> verify -> move
cmd/audiliberate   headless CLI
cmd/audiblelogin   PKCE device registration
desktop/           Wails v3 app/services/UI
```

## Build and test

```bash
go test ./...
go build ./...

cd desktop
wails3 build -tags gtk3   # this Linux box has WebKit2GTK 4.1, not 6.0
```

The app DB and test output live under `/tmp/opencode` for local tests. **Do not
modify the user's real library or `~/.config/audiliberate/audiliberate.db`**;
copy the DB to `/tmp` for destructive/testing work.

## Working rules for subagents

- Stay inside your assigned files/area; do not refactor unrelated code.
- Do not add dependencies unless the task explicitly requires it.
- Do not commit secrets, DBs, media, `.audible/`, or `.authcode`; `.gitignore`
  already covers them.
- Use `-tags gtk3` for Linux Wails builds on this machine.
- Report files changed, commands run, test results, and any blockers.
