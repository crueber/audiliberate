# Audiliberate — Agent Instructions

## Product

Native desktop app (Go + Wails v3) and headless CLI that turn an Audible library into one tagged, chaptered `.m4b` per book. Audiliberate owns its Audible API client and pure-Go media pipeline; it never shells out to `audible-cli`, Python, FFmpeg, or `mp4v2` at runtime.

## Commands

```bash
make help           # list available Makefile targets
make dev            # run desktop app in development mode
make fmt            # format Go and frontend sources
make fmt-check      # verify formatting without modifying files
make lint           # run go vet and static/lint checks
make test           # run core and desktop unit tests
make test-slow      # run slow/integration test suites
make bench          # run Go benchmarks
make build          # build core binaries and desktop app
make check          # full gate: fmt-check, lint, test, repo-check, product-check
make repo-check     # verify repo baseline files, hygiene, and secret checks
make product-check  # verify PRODUCT-CHECKLIST.md and release readiness invariants
make social-card    # render/compress social preview card from assets/social/card.svg
make site           # prepare/verify GitHub Pages site assets under docs/
make cli            # cross-build 6-target CLI release archives
make release        # build full CLI + desktop release artifacts and SHA256SUMS
make publish        # run mirror/release publishing script (maintainer only)
```

Direct Go test/build commands:

```bash
go test ./...
go build ./...

cd desktop
CGO_ENABLED=0 go test -tags purego -count=1 ./...        # macOS / Windows
CGO_ENABLED=0 go test -tags purego,gtk3 -count=1 ./...   # Linux (WebKit2GTK 4.1)
wails3 build -tags gtk3                                  # Linux desktop build
```

## Non-negotiable decisions

- **No encryption at rest.** The SQLite database (`~/.config/audiliberate/audiliberate.db` on Linux, `~/Library/Application Support/audiliberate/audiliberate.db` on macOS, `%AppData%\audiliberate\audiliberate.db` on Windows) is mode `0600` inside a `0700` dir and is accepted as-is. Do **not** add keyring/AES/passphrase encryption for the DB or auth fields.
- **The database is the source of truth** for auth, books, parts, sync state, and reconciliation. `~/.audible/audible.json` is an **import-only** migration path; the app must not read it at runtime.
- **The Audible client is ours.** No third-party Audible downloader/library.
- **One M4B per book.** Multipart books prefer the parent-ASIN whole-book AAXC. If that is unavailable, download child AAX parts and merge them into one M4B. Never emit a multi-file book.
- **Mux with `github.com/Eyevinn/mp4ff`** (MIT), not a hand-rolled MP4 writer.
- **SQLite is `modernc.org/sqlite`** (pure Go).
- **UI is a native window with an embedded webview**, no localhost server, no browser tab, no ports.
- **Drop-in replacement for `latest.sh`:** incremental sync → license → download → decrypt → verify/merge → move, with per-book state.

## Architecture

```
internal/audible   own auth/signing/library/children/AAX/AAXC/login
internal/aax       AAX adrm derivation, AAXC voucher, sample decrypt
internal/mp4       small box parser used by decrypt/verify/reconcile
internal/decrypt   AAX/AAXC -> M4B (streaming AES-128-CBC + multi-codec)
internal/merge     mp4ff-based multipart merge + metadata/chapters/cover
internal/store     SQLite auth/books/parts/sync/reconcile
internal/pipeline  DB -> license -> download -> decrypt -> merge -> verify -> move
internal/schedule  daemon scheduling helpers for headless CLI
cmd/audiliberate   headless CLI
cmd/audiblelogin   PKCE device registration
desktop/           Wails v3.1.0 purego app/services/UI + isolated authwindow
```

## Invariants

- **Database permissions & encryption exception (owner-approved):** Explicit exception to baseline Invariant #5 — auth tokens, device keys, and activation bytes reside in SQLite at mode `0600` inside a `0700` directory with no extra keyring, AES, or passphrase encryption at rest (see `docs/DECISIONS/0001-architecture-and-auth.md`).
- **OIDC Accounts (§14) — N/A:** Audiliberate does not host user accounts, passwords, or an OIDC server; it acts solely as a local Amazon/Audible PKCE OAuth client (`docs/DECISIONS/0001-architecture-and-auth.md`).
- **Agent Surfaces / MCP (§15) — Deferred:** The headless CLI (`cmd/audiliberate`) covers scripted automation over the shared `internal/store` + `internal/pipeline` layer; an MCP server is out of scope for `1.x`.
- **Network & path safety:** Companion PDF and cover downloads must pass SSRF validation (HTTPS, public IP resolution, redirect checks, bounded reads); ASINs and staged/output paths must pass `store.ValidASIN` and `subpathSafe`/`strictSubpathSafe` checks; URL errors must strip query tokens (`audible.RedactURLError`).
- **Isolated auth WebView:** In-app sign-in must use an ephemeral WebView session with strict HTTPS trusted-host rules (`audible.IsTrustedAudibleHost`) and zero local/Wails scheme access.

## Working rules

- Stay inside your assigned files/area; do not refactor unrelated code.
- Do not add dependencies unless the task explicitly requires it.
- Do not modify the user's real library or real config DB (`~/.config/audiliberate/audiliberate.db` / `~/Library/Application Support/audiliberate/audiliberate.db`); use `t.TempDir()` or copy a DB to `/tmp` for destructive/testing work.
- Do not commit secrets, DBs, media, `.audible/`, `.authcode`, or `.env`; `.gitignore` already covers them.
- Use `-tags gtk3` for Linux Wails builds on systems with WebKit2GTK 4.1.
- Never include private internal forge hostnames in published repository files.

## Stop conditions

Stop and report to the user/coordinator before proceeding if:
- A requested change violates a non-negotiable decision (e.g., introducing runtime FFmpeg/Python/audible-cli, localhost HTTP ports, or DB passphrase encryption).
- Verification gates (`make check` or `go test ./...`) fail in an area outside your ownership and cannot be resolved cleanly.
- Required external credentials, signing identities, or platform toolchains are missing for the requested release target.

## Definition of done

- Changes stay strictly within the requested scope and follow existing package patterns.
- Relevant unit tests, `make check` (when available), and platform-appropriate `desktop/` tests pass after the final edit.
- Documentation and ADRs (`docs/DECISIONS/`) reflect any architectural, operational, or security changes.
- Zero leaked secrets, test DBs, media files, or private hostnames remain in the working tree.

## Report format

When finishing a task, report concisely:
1. **Files changed / added / removed** (clickable paths).
2. **Commands run & verification results** (exact command and observed outcome).
3. **Blockers or follow-ups** (if any).
