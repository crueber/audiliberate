# Audiliberate Architecture

Audiliberate is a pure-Go desktop application and headless CLI that downloads, decrypts, muxes, and organizes Audible audiobooks into one tagged, chaptered `.m4b` per book without shelling out to `audible-cli`, Python, FFmpeg, or `mp4v2` at runtime.

## Module Responsibilities

```
internal/audible   Amazon/Audible PKCE OAuth, RSA-SHA256 request signing, library sync/children,
                   AAX CDN location resolution, AAXC/Mpeg license requests, streaming downloads
internal/aax       AAX `adrm` key derivation and AAXC voucher decryption
internal/mp4       Bounds-checked ISO BMFF box tree and sample-table (`stsz`/`stsc`/`stco`/`co64`) reader
internal/decrypt   Streaming AES-128-CBC decryptor (bounded memory `maxMoovSize = 128 MiB`) -> `.m4b`
internal/merge     `github.com/Eyevinn/mp4ff` multipart merger, 64-bit durations, chapter synthesis,
                   iTunes metadata tags, and cover art embedding
internal/store     `modernc.org/sqlite` persistence for auth, books, parts, sync metadata, runs,
                   and unmatched library reconciliation
internal/pipeline  Independent Download / Convert / Move stages, combined Run, naming templates,
                   companion PDF caching, and path/SSRF guards
internal/schedule  Daemon scheduling helpers for unattended headless CLI runs
cmd/audiliberate   Headless CLI (`sync`, `list`, `run`, `download`, `convert`, `move`, `reconcile`,
                   `verify`, `daemon`, `auth`)
cmd/audiblelogin   Standalone CLI PKCE device registration helper
desktop/           Wails v3.1.0 (`purego`) native shell, bound AppService, config persistence,
                   isolated ephemeral native auth WebView (`authwindow*.go`), and TypeScript UI
```

Developer investigation and fixture tools also live under `cmd/aaxdecrypt`, `cmd/audibleprobe`, `cmd/mergetest`, and `cmd/mkaaxc`.

## 3-Step Pipeline (`Download → Convert → Move`)

Both the desktop UI and the headless CLI share `internal/pipeline` and `internal/store`.

```mermaid
flowchart LR
    S0["Sync (Recent 20 / All Books)"] --> S1["1. Download (staging: WorkDir/ASIN)"]
    S1 --> S2["2. Convert (decrypt / merge -> staged .m4b)"]
    S2 --> S3["3. Move (verify size -> Author/Book/Book.m4b + .pdf)"]
```

1. **Download (`Pipeline.Download`)**
   - For multipart books, prefers the parent-ASIN whole-book AAXC license first; falls back to child AAX parts when whole-book AAXC is unavailable (unless `ForceParts` is enabled for diagnostics).
   - Requests content licenses (`supported_drm_types`: `Mpeg`, `Adrm`) with `response_groups`: `last_position_heard, pdf_url, content_reference, chapter_info`.
   - Streams encrypted `.aaxc` / `.aax` (or unencrypted `Mpeg` `.m4a` / `.mp3`) with `.part` resume and throttled byte progress into `WorkDir/<ASIN>/`.
   - Saves voucher keys (`*.voucher.json`, mode `0600`), API chapter JSON (`*.chapters.json`), cover art, and optional companion PDF (`<ASIN>.pdf`).
2. **Convert (`Pipeline.Convert`)**
   - Decrypts `Adrm` (AAXC or AAX) in a single streaming pass via `internal/decrypt` using Go's `crypto/aes`, or passes through unencrypted `Mpeg` streams.
   - Merges child parts via `internal/merge` (`mp4ff`), producing a single `.m4b` per book (with 64-bit `mvhd`/`mdhd`/`tkhd` duration handling for 27+ hour audiobooks).
3. **Move (`Pipeline.Move`)**
   - Validates `store.ValidASIN` and ensures source/target paths remain strictly confined inside `WorkDir` and `LibraryDir` (`subpathSafe` / `strictSubpathSafe`).
   - Moves `.m4b` (and companion `.pdf` when present) using rename or verified atomic copy + byte-size check, then cleans up staging unless `KeepSource` is set.

## SQLite Schema & Book State Machine

`internal/store` opens SQLite (`modernc.org/sqlite`) with `SetMaxOpenConns(1)`, WAL mode, `busy_timeout=5000`, `foreign_keys=ON`, `0700` parent directory, and `0600` permissions on the database and `-wal`/`-shm` sidecars.

Core tables defined in `internal/store/store.go`:
- `meta`: key/value metadata (`last_library_sync`, `last_full_sync`).
- `auth`: singleton row (`id = 1`) storing marketplace, OAuth tokens, RSA device private key, device serial/type, customer info, and activation bytes.
- `books`: catalog metadata, URLs (`cover_url`, `pdf_url`), pipeline status, staged paths, output paths, duration/chapter/cover summary, and errors.
- `parts`: child part records keyed by `(parent_asin, asin)`.
- `runs`: batch execution summaries (`done`, `skipped`, `failed`, `error`).
- `unmatched_files`: local `.m4b` files discovered during library reconciliation that could not be matched to an ASIN.

```mermaid
stateDiagram-v2
    [*] --> new: Sync / UpsertBooks
    new --> downloaded: Stage 1 Download
    downloaded --> converted: Stage 2 Convert
    converted --> done: Stage 3 Move
    new --> failed: Error
    downloaded --> failed: Error
    converted --> failed: Error
    failed --> downloaded: Retry Download
    failed --> converted: Retry Convert
    done --> missing: Reconcile missing file
```

Sync behavior (`internal/store/sync.go`):
- **Recent 20 (`SyncRecent`):** fetches only the newest additions for fast first-run and default UI loads.
- **All Books (`Sync`):** paginates at `pageSize = 1000` (with dedupe and page termination checks) and uses a 7-day overlap window (`purchased_after` = `last_library_sync - 7d`) for incremental syncs.

## Desktop Shell & Isolated Auth WebView

- **Wails v3.1.0 (`purego`):** `desktop/main.go` and `desktop/appservice.go` bind Go methods directly to the embedded OS webview over Wails IPC (`@wailsio/runtime`). No HTTP server is started and no localhost ports are opened.
- **Native Sign-In Window (`desktop/authwindow*.go`):**
  - On macOS (`authwindow_darwin.go`, `WKWebView` via `purego`) and Linux (`authwindow_linux_gtk3.go`, WebKit2GTK 4.1 via `purego`), sign-in opens a dedicated ephemeral window with non-persistent storage (`WKWebsiteDataStore.nonPersistentDataStore` / `webkit_web_context_new_ephemeral`) and TLS errors set to fail.
  - Top-level navigation (`isAllowedAuthMainURL`) allows only `about:blank` or `https://` URLs on trusted Amazon/Audible domains (`audible.IsTrustedAudibleHost`).
  - Subframes (`isAllowedAuthSubframeURL`, used by Amazon CAPTCHA/WAF challenges) allow only `https`, `data`, `blob`, `about:blank`, or `about:srcdoc`, blocking `http`, `javascript`, and `wails://` schemes.
  - A native read-only origin bar (`formatAuthOrigin`) displays `https://<host>` with paths and query parameters stripped. Once navigation reaches the trusted `maplanding` callback with an authorization code (`extractAuthCallbackURL`), the PKCE exchange completes and the ephemeral window closes.

## Multi-Codec Support & Chapter Synthesis

- **Multi-codec decryptor (`internal/decrypt/decrypt.go`):** Recognizes sample entries `aavd`, `mp4a`, `enca`, `ec-3`, `ac-4`, `ac-3`, `opus`, `flac`, and `alac`, handling both `moov`-before-`mdat` and `mdat`-before-`moov` layouts as well as unencrypted `Mpeg` (`m4a`/`mp3`) deliveries.
- **Chapter synthesis (`internal/merge/merge.go`):** When embedded QuickTime/MP4 chapter tracks are missing or empty, `buildChaptersFromAPI` synthesizes chapters from Audible's `chapter_info` metadata returned by `LicenseAAXC`.

## SSRF & Path Protections

- **Cover & Companion PDF downloads (`internal/pipeline/pipeline.go`):** `safePublicHTTPClient` enforces `https` (loopback only when explicitly permitted in tests), validates resolved DNS IPs via `isPublicIP` (rejecting loopback, private RFC1918/ULA, link-local, multicast, and unspecified addresses) at dial time, re-validates redirect targets (`CheckRedirect`, max 5 hops), bounds companion PDF reads to 250 MiB, and verifies the `%PDF-` header before atomic rename.
- **Audible CDN downloads (`internal/audible/download.go`):** Redirects enforce `validateDownloadURL` (HTTPS required for remote hosts) and strip `x-adp-token`, `x-adp-alg`, and `x-adp-signature` headers when following redirects off trusted Audible/Amazon hosts. `RedactURLError` strips query strings and fragments from `*url.Error` before logging or storing errors in SQLite.
