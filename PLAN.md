# Audiliberate — native desktop product plan

Revision 3 · 2026‑11‑15
Working dir: `~/dev/crueber/audiliberate`

> **Revision 3:** the app now stores auth, books, parts, and sync state in
> embedded SQLite. References below to `~/.audible/audible.json` or `auth.json`
> are **import-only migration paths**; the DB is the runtime source of truth.
> Multipart output is one M4B per book, using whole-book parent AAXC when
> available and an `mp4ff` merge of child parts as fallback.

---

## 0. TL;DR — what changed in this revision

Your clarification changes two things and leaves the hard part alone:

1. **UI:** not a browser tab and not a localhost web app. It is a **native desktop window** that embeds the OS webview. The Go backend talks to the UI over **in‑memory IPC**, not HTTP. No ports, no server, no browser chrome.
2. **Dependencies:** the absolute “zero third‑party libraries” rule is gone. We can use a desktop shell, native menus/tray/dialogs, and small utility libraries where they reduce risk.

What did **not** change:

- The **Audible client is ours**. No `audible-cli`, no Python, no Audible SDK. `net/http` + `crypto/*` + `encoding/json` written in‑house.
- The **AAX/AAXC decryption and `.m4b` writing is ours**. No ffmpeg or mp4v2 sidecar in the product; ffmpeg is only a test oracle.
- **No Mac/Windows box required to build.** Wails v3 documents cross‑compiled macOS `.app` bundles and universal binaries from Linux/Windows, and portable macOS signing/notarization from Linux with an exported identity + App Store Connect API key. Fallback if that fails: a GitHub Actions macOS runner.

**Recommendation: Go + Wails v3.** It gives you exactly “native app, web technologies, self‑contained, no browser”, keeps the Go codebase you asked for, and is the least risky path to one‑host builds. Rust + Tauri is the credible alternative if you want Rust; it needs a CI matrix for macOS.

---

## 1. What was pulled

`scp -r pve-docker:~/audible/. .` pulled ~70 MB:

| Path | What it is |
|---|---|
| `audible` | 45 MB PyInstaller build of **audible‑cli 0.5.1** (bundles **audible 0.12.0**, Python 3.14) |
| `audible-download.sh` | manual one‑off download wrapper |
| `pull-from-audible.sh` | incremental “new purchases since last run” downloader |
| `transcode.sh` | batch AAX/AAXC → M4B |
| `cleanup.sh` | wipes staging + trash |
| `latest.sh` | runs pull → transcode → cleanup |
| `AAXtoMP3/` | upstream AAXtoMP3 bash transcoder (WTFPL) + interactive wrapper |
| `mp4v2/` | vendored mp4v2 build (MPL 1.1): `mp4art`, `mp4chaps`, lib, build tree |
| `.audible/audible.json` | live device auth file (refresh token, RSA device key, cookies, activation bytes) — secret |
| `.audible/config.toml` | audible‑cli profile (`auth_file = audible.json`, `country_code = us`) |
| `.authcode` | activation bytes (8 hex chars) — secret |
| `.latestpull`, `.latestpull.bak` | download cursor (UTC timestamp) |
| `.vscode/`, `.DS_Store` | editor/macOS noise |

I unpacked the PyInstaller archive to `/tmp/opencode/audible_extracted` (not into this repo) and confirmed the exact versions. Upstream sources for `audible 0.12.0` / `audible-cli 0.5.1` match the bundled code, so the API and crypto details below are source‑verified. No cleanroom was needed. REA was not needed for this investigation; it is the right tool later if an endpoint changes and we need live wire evidence.

---

## 2. What the current setup does

```
latest.sh
  ├── pull-from-audible.sh   → ~/downloads/audible (aax/aaxc/voucher/jpg/chapter.json)
  ├── transcode.sh           → AAXtoMP3 (ffmpeg + mp4v2 + mediainfo + jq + bc)
  │                              → /mnt/media/audio/audiobooks/library/<genre>/<artist>/<title>/<title>.m4b
  └── cleanup.sh             → rm -rf staging + trash
```

- **`pull-from-audible.sh`** runs `./audible download` with `--start-date "$(.latestpull)" --end-date tomorrow --all --aax-fallback --ignore-podcasts --cover --cover-size 1215 --chapter --ignore-errors --no-confirm --jobs 3`, then advances `.latestpull` to tomorrow **unconditionally**.
- **`transcode.sh`** runs `AAXtoMP3 -e:m4b --target_dir <library> --complete_dir <trash>` on `*.aax` and then `*.aaxc`. `-e:m4b` means AAC passthrough, single file, MP4 container.
- **AAXtoMP3** parses metadata with ffprobe (+ mediainfo for narrator/description/publisher), decrypts with ffmpeg (`-activation_bytes` for AAX, `-audible_key`/`-audible_iv` for AAXC), writes tags, embeds cover via `mp4art`, writes chapters via `mp4chaps`, then moves the source to the trash dir.
- For **AAXC** it auto‑enables `--use-audible-cli-data`, so it uses the downloaded voucher + chapter JSON + cover. For **AAX** it does not; the downloaded chapter/cover files are ignored.
- **`cleanup.sh`** deletes staging and trash regardless of whether the transcode succeeded.

---

## 3. Problems found (product requirements)

1. **Data loss risk (critical).** Cleanup runs even when transcode fails. AAXtoMP3 has `set -e`; one bad book aborts the batch, then cleanup deletes the rest.
2. **Cursor can skip books (critical).** `.latestpull` advances even when downloads fail; with `--ignore-errors`, those titles are never retried.
3. **First run is broken on Linux.** `date -v-1d` is BSD‑only and unguarded.
4. **Auth bootstrap copies the wrong path.** Scripts copy `./config.toml` / `./audible.json`, but they live in `.audible/`.
5. **No overlap window.** Exact‑to‑the‑second cursor misses late library updates/clock skew. Use a re‑scan window (7 days) + per‑ASIN dedupe.
6. **No per‑book state.** No attempted/failed/retry record; success is inferred from files.
7. **Fragile paths.** Unquoted `rm -rf $DL_DIR/*`, empty globs becoming literals, hardcoded `/home/crueber` and `/mnt/media`.
8. **Too many runtime dependencies.** ffmpeg, mp4v2, mediainfo, jq, bc, GNU coreutils — a portability problem on Windows/macOS.
9. **Secrets duplicated and plaintext.** Activation bytes in `.authcode` and `audible.json`; refresh token + RSA key unencrypted.
10. **Unused downloads on the AAX path.** Cover/chapter JSON fetched but not used.
11. **No verification.** “ffmpeg exited 0” is the only check; no duration/stream/chapter/cover validation.
12. **Non‑portable naming.** `<genre>/<artist>/<title>/<title>.m4b`, no Windows‑safe sanitization or collision policy.

---

## 4. Revised stack decision

### 4.1 Requirements as clarified

- Native desktop app, not a browser tab, not a localhost page.
- May use web technologies for the UI, but everything must ship inside the app.
- May use libraries, except **no third‑party Audible downloader**; that logic is ours.
- Build/run on Windows, Linux, macOS without owning all three.

### 4.2 Options

| Option | UI | Native window | Self‑contained | Linux runtime deps | Build from this Linux box | macOS without a Mac | Size |
|---|---|---|---|---|---|---|---|
| **Wails v3 (Go)** | OS WebView, HTML/CSS/JS | Yes | Binary + embedded assets; AppImage bundles WebKit | WebKitGTK 6.0 (AppImage bundles it) | Yes, documented | Cross‑compiled `.app` + portable signing; DMG needs macOS/CI | ~15 MB |
| **Tauri v2 (Rust)** | OS WebView | Yes | Binary + embedded assets | WebKitGTK | Yes for Linux/Windows; macOS needs macOS/CI | CI/cloud Mac | ~10 MB |
| **Fyne (Go)** | Native‑drawn widgets | Yes | Single binary | X11/Wayland/OpenGL | Partial; macOS needs cgo/SDK | CI/cloud Mac | ~20 MB |
| **Gio (Go)** | Native‑drawn | Yes | Single binary | X11/Wayland/OpenGL | Partial; macOS needs cgo | CI/cloud Mac | ~15 MB |
| **Electron/CEF** | Chromium bundled | Yes | Fully self‑contained (bundles browser) | None | Yes (but Node/CEF toolchain) | Yes (unsigned) | 100–200 MB |

### 4.3 Why Wails v3 wins for this product

- **Native window, no browser.** It renders in the OS webview (WebView2 / WKWebView / WebKitGTK).
- **No ports, no localhost server.** Wails v3 explicitly uses in‑memory IPC and auto‑generated Go↔JS bindings. This directly satisfies “can't be served in a browser” and is better than a local HTTP server for security.
- **Self‑contained assets.** Frontend build output is embedded in the Go binary. One executable (plus the OS webview).
- **Native desktop features** out of the box: menus, system tray, native file dialogs, notifications, multiple windows, single‑instance behavior.
- **One‑host builds.** Wails v3 documents:
  - `wails3 package GOOS=windows` from Linux (NSIS installer + WebView2 bootstrapper);
  - `wails3 package GOOS=linux` (AppImage bundles WebKit + helpers, plus DEB/RPM/Arch);
  - cross‑compiled macOS `.app` bundles from Linux/Windows, and universal binaries built on any platform;
  - portable macOS signing/notarization from Linux using an exported PKCS#12 identity + App Store Connect API key;
  - Windows signing from Linux with an exported PFX.
- **Go 1.26+** is required; this machine has **Go 1.27.4**.
- **The Audible client stays ours.** Wails is only the shell; it does not touch the protocol.

Caveats, stated honestly:
- **DMG creation is macOS‑only** (disk‑image/Finder tooling). Ship `.app.zip` from Linux, or add a macOS CI job for a DMG.
- **Cross‑compiled macOS `.app` needs verification in M1.** Wails documents it, but cgo/framework linking is the kind of thing to smoke‑test early. If it fails, a `macos-14`/`macos-15` GitHub Actions runner is the fallback.
- **Windows WebView2 runtime** is an OS component on Win10/11. The NSIS installer includes a bootstrapper that downloads it if missing. For a fully offline installer, bundle the Evergreen Standalone Installer (~150 MB) or a fixed‑version runtime.
- **Linux DEB/RPM** depend on system WebKitGTK 6.0. The **AppImage** bundles WebKit and helpers, so it is the “completely self‑contained” Linux artifact.
- **macOS** uses the system WKWebView; the `.app` is self‑contained with no extra runtime.

### 4.4 Rust/Tauri, if you want Rust

Tauri v2 is the equivalent choice: Rust backend, system webview, embedded assets, native window, CI‑built macOS artifacts. The same architecture and the same “own Audible client” rule apply, with `reqwest`/`rustls`, `serde_json`, `aes`, `sha1`/`sha2`, `pbkdf2`, `rsa` for the protocol layer. The only reason I recommend Wails first is that it keeps the Go codebase you originally asked for and gives the smoothest documented one‑host build/sign path. If you prefer Rust, say so and I'll switch the plan; it does not change the milestones or the media work.

### 4.5 What “self‑contained” means per OS

| OS | What ships | Runtime dependency |
|---|---|---|
| Windows | `.exe` + embedded UI, NSIS installer | WebView2 (OS component; bootstrapper; optional offline bundle) |
| macOS | `.app` with embedded UI | WKWebView (part of macOS) |
| Linux | AppImage (recommended) or DEB/RPM | AppImage bundles WebKitGTK; DEB/RPM use system WebKitGTK 6.0 |

If “self‑contained” must mean *zero OS webview dependency on every OS*, the only real answer is Electron/CEF (bundle Chromium) or a native‑drawn toolkit (Fyne/Gio). That is a size/complexity trade; I do not recommend it for this app.

---

## 5. Product definition

Working name: **Audiliberate** (binary `audiliberate`).

### 5.1 Modes

- **GUI** — default: native window, tray icon, background operation.
- **Headless** — `audiliberate run [--all|--asin ...|--since ...]` for cron/systemd/Task Scheduler on a NAS.
- **Auth** — `audiliberate auth import|login|status`.
- **Verify** — `audiliberate verify <file.m4b>`.

One binary, one config, one engine.

### 5.2 Jobs

- Import the existing `~/.audible/audible.json` (migration path) or log in via browser + PKCE.
- Fetch new library items since the last successful run, with a 7‑day overlap and per‑ASIN dedupe.
- Download AAX/AAXC + voucher + cover + chapter metadata.
- Decrypt and write a single tagged, cover‑art, chaptered `.m4b`.
- Verify, then atomically move into the library; keep the source until verification passes.
- Show per‑book status, errors, retries, and a live log in the native UI.
- Run on a schedule and/or on demand; survive crashes and restarts.

### 5.3 Non‑goals (v1)

- Podcasts/periodicals (detect and skip).
- Wishlist, annotations, PDFs (PDF as a later checkbox).
- Re‑encoding to MP3/FLAC/Opus; per‑chapter splitting (later).
- Multi‑user/server hosting; auto‑update.

---

## 6. Architecture (Go + Wails v3)

```
cmd/audiliberate/            main, subcommands, Wails app bootstrap
internal/app/                lifecycle, single instance, tray, menus, notifications
internal/config/             JSON config, migration from audible-cli TOML
internal/state/              JSON state, atomic writes, per-ASIN history
internal/audible/            OUR client (no audible-cli, no SDK)
    auth.go                  auth file, refresh, RSA signing, cookies
    login.go                 PKCE URL, external browser, /auth/register
    library.go               pagination, response groups, filters
    download.go              AAX/AAXC URLs, license, voucher, cover, chapters
    activation.go            player token → activation blob → bytes
    models.go                only the JSON fields we use
internal/media/              OUR media engine (no ffmpeg/mp4v2 in production)
    mp4/                     box reader/writer, sample tables, moov rebuild
    aax/                     adrm key derivation, AAXC voucher
    m4b/                     output assembly, tags, cover, chapters
internal/pipeline/           discover → download → transcode → verify → move
internal/naming/             templates, sanitization, collision policy
internal/ui/                 embedded HTML/CSS/JS (plain or Svelte; no runtime framework)
internal/services/           Wails-bound services (the UI API)
```

### 6.1 UI ↔ backend: in‑memory IPC, not HTTP

- Wails generates typed Go↔JS bindings. The UI calls Go methods directly; Go pushes state with Wails events.
- **No HTTP server, no port, no CSRF/CORS surface.** The webview loads embedded assets through Wails, not a network URL.
- Services:
  - `StatusService` — state, progress, last run, schedule.
  - `LibraryService` — page/search/filter, per‑item status.
  - `QueueService` — current queue, retry/cancel, history.
  - `SettingsService` — get/set config, path dialogs, naming preview.
  - `AuthService` — import, login start/complete, status, refresh (never returns tokens).
  - `LogService` — subscribe to live logs.
- Treat the webview as untrusted input: validate every argument, never pass secrets to JS, redact errors.

### 6.2 Runtime model

- One `context.Context` tree; Stop cancels HTTP + workers.
- Download worker pool (`jobs`, default 3); a single media worker for decrypt/mux.
- Event bus → Wails events → UI.
- Per‑book state machine:
  `queued → licensing → downloading → downloaded → decrypting → muxing → verifying → moving → done` with `failed(reason)` / `skipped`.
- Persist after every transition (temp+rename). Crash resume is a first‑class feature.

### 6.3 Desktop integration

- Tray icon: Show, Run now, Stop, Quit.
- Native menu: File (Import auth, Open library folder, Quit), Run, View, Help.
- Native folder picker for library/staging (no server‑side directory browser).
- OS notifications on run completion/failure.
- Optional launch‑at‑login.
- Single instance: second launch focuses the existing window.
- Close‑to‑tray option so the scheduler keeps running.

### 6.4 Scheduler

- In‑app daily time, every N hours, on‑launch, or “run missed schedule”.
- Headless `audiliberate run` remains the reliable NAS path; document systemd/launchd/Task Scheduler.
- A run lock prevents GUI + cron double‑runs.

### 6.5 Config/state

`os.UserConfigDir()` / `os.UserCacheDir()`, overridable with `--config-dir`.

```
<config>/config.json
<config>/auth.json            (0600; optional copy, or reference ~/.audible/audible.json)
<config>/state.json           (queue + per-ASIN history + last successful run)
<config>/library-cache.json
<config>/audiliberate.lock
<cache>/work/<asin>/          (part, voucher, cover, chapter json)
<library>/<template>/<title>.m4b
<trash>/                      (only if source_policy=trash)
```

Config sketch:

```json
{
  "marketplace": "us",
  "auth_file": "~/.audible/audible.json",
  "library_dir": "/mnt/media/audio/audiobooks/library",
  "staging_dir": "~/.cache/audiliberate/work",
  "source_policy": "trash",
  "naming": "{author}/{series|}/{title}/{title}",
  "quality": "best",
  "cover_size": 1215,
  "jobs": 3,
  "schedule": {"enabled": true, "at": "03:30", "rescan_days": 7},
  "overwrite": false,
  "keep_cover_file": false,
  "keep_chapter_json": false,
  "close_to_tray": true
}
```

Migrate once from `~/.audible/config.toml` (tiny TOML subset: `[APP]`, `[profile.*]`) to pick `country_code` and `auth_file`.

---

## 7. Audible integration — built in, not delegated

All of this is our code in `internal/audible`. No `audible-cli`, no `audible` Python package, no third‑party Audible SDK.

### 7.1 Marketplaces

Country → `{country_code, domain, market_place_id}` for `us, ca, uk, de, fr, au, in, jp, es, br, it` (same table as the reference client).

### 7.2 Auth file

`~/.audible/audible.json` (configurable) is plain JSON:

```
adp_token, device_private_key, access_token, refresh_token, expires,
website_cookies, store_authentication_cookie,
device_info{device_name, device_serial_number, device_type},
customer_info{user_id, home_region, name},
locale_code, with_username, activation_bytes
```

1. **Import existing file** (primary migration path; no login needed).
2. **Refresh**: `POST https://api.{amazon|audible}.{tld}/auth/token` form:
   `app_name=Audible, app_version=4.60, source_token=<refresh>, requested_token_type=access_token, source_token_type=refresh_token` → `access_token`, `expires_in`.
3. **Signing mode** (preferred when `adp_token` + `device_private_key` exist):
   - canonical string: `METHOD\npath?query\ndate\nbody\nadp_token`
   - RFC3339 UTC `date` with `Z`
   - RSA PKCS#1 v1.5 + SHA‑256, base64
   - headers: `x-adp-token`, `x-adp-alg: SHA256withRSA:1.0`, `x-adp-signature: <b64>:<date>`
   - Go: `crypto/rsa`, `crypto/x509`, `crypto/sha256`, `rsa.SignPKCS1v15`.
4. **Bearer fallback**: `x-amz-access-token: <access_token>`.
5. **Website cookies**: `POST https://www.{amazon|audible}.{tld}/ap/exchangetoken/cookies` with the refresh token; needed for `player-auth-token` and `/library/download`. Or reuse cookies from the auth file.
6. **Encrypted auth files** (audible‑cli optional password): PBKDF2‑HMAC‑SHA256 + AES‑256‑CBC. Go 1.24+ has `crypto/pbkdf2`. Detect and support, or show a clear “export plaintext” message.

### 7.3 Login (new device)

Use **external browser + PKCE**, not HTML form scraping.

1. 32‑byte `code_verifier`; `code_challenge = base64url(SHA256(verifier))` (no padding).
2. Serial: 40 random alphanumeric characters (current client); `client_id = hex(serial + "#A2CZJZGLK2JJVM")`. Older auth files used a 32-char hex serial.
3. Build `https://www.amazon.{tld}/ap/signin?...`:
   `openid.oa2.response_type=code`, `code_challenge_method=S256`, `code_challenge`,
   `return_to=https://www.amazon.{tld}/ap/maplanding`,
   `assoc_handle=amzn_audible_ios_{cc}`, `pageId=amzn_audible_ios`,
   `openid.oa2.client_id=device:{client_id}`, `marketPlaceId`,
   `openid.oa2.scope=device_auth_access`, `forceMobileLayout=true`, plus standard OpenID params.
4. Open in the system browser (Wails can open a URL natively). User signs in; Amazon redirects to `maplanding?...openid.oa2.authorization_code=...`.
5. Catch the redirect:
   - **v1:** the UI asks the user to paste the final URL (simple, robust, matches the reference client’s default); or
   - run a short‑lived loopback listener if Amazon accepts a loopback `return_to` (test; not guaranteed).
6. `POST https://api.amazon.{tld}/auth/register` with the exact registration body: `requested_token_type=[bearer,mac_dms,website_cookies,store_authentication_cookie]`, `registration_data` (device type `A2CZJZGLK2JJVM`, app `4.60`, os `26.2`, software `46000856`, name pattern), `auth_data` (`client_id`, authorization code, verifier, `SHA-256`, `DeviceLegacy`), `requested_extensions=[device_info,customer_info]`.
   - **AAXC requires a fresh registration with this profile.** An old 3.56.2 auth file is authenticated for library/AAX but the license service denies per-file vouchers (`Membership` / `CustomerThrottled` / `Client`).
7. Store tokens/device/customer in our auth file with `0600`; warn if permissions are wrong.

### 7.4 Activation bytes (AAX only)

- **Cookies path:** `GET https://www.audible.{tld}/player-auth-token?ipRedirectOverride=true&playerType=software&bp_ua=y&playerModel=Desktop&playerId=<base64(sha1(""))>&playerManufacturer=Audible&serial=` → follow redirect → `playerToken` query param.
- Then `GET https://www.audible.com/license/licenseForCustomerToken?customer_token=<token>` with `User-Agent: Audible Download Manager` (register/deregister dance), or `GET https://www.audible.com/license/token?player_manuf=Audible,iPhone&action=register&player_model=iPhone` with signing auth.
- Extract: last `0x238` bytes → unpack 8×`70s1x` → first 4 bytes little‑endian → 8 hex chars zero‑padded.
- Prefer `activation_bytes` from the auth file; refresh only if missing or requested.

### 7.5 Library listing

`GET https://api.audible.{tld}/1.0/library`

- `num_results=1000`, `page=1..N`, `status=Active`
- `response_groups=product_desc, media, product_attrs, relationships, series, customer_rights, pdf_url`
- `purchased_after=<start>` (+ optional `purchased_before`)
- total count in the `total-count` response header
- paginate `ceil(total/num_results)`

Per item: `asin, title, subtitle, authors, narrators, series, purchase_date, publication_datetime, content_delivery_type, content_type, is_ayce, customer_rights.is_consumable_offline, available_codecs, pdf_url, library_status`.

Date filter: `purchase_date`, else `library_status.date_added`; if neither, include + log (don’t silently drop).

### 7.6 AAX download

`HEAD https://cde-ta-g7g.amazon.com/FionaCDEServiceEngine/FSDownloadContent`
query `type=AUDI`, `currentTransportMethod=WIFI`, `key=<asin>`, `codec=<AAX_44_128|AAX_44_64>`
→ 302 `Location` (rewrite `cds.audible.com` → `cds.audible.{tld}`).

Alternative: `https://www.audible.{tld}/library/download?asin=<asin>&codec=<codec>` with website cookies.

Then GET with Range/resume. Accept `audio/aax`, `audio/vnd.audible.aax`, `audio/audible`, `audio/mp4`. If the response is a parts manifest, enqueue each part.

### 7.7 AAXC license + voucher

`POST https://api.audible.{tld}/1.0/content/{asin}/licenserequest`

```json
{
  "supported_drm_types": ["Mpeg", "Adrm"],
  "quality": "High",
  "consumption_type": "Download",
  "response_groups": "last_position_heard, pdf_url, content_reference"
}
```

Headers: `X-Amzn-RequestId` (40 hex upper), `X-ADP-SW: 37801821`, `X-ADP-Transport: WIFI`, `X-ADP-LTO: 120`, `X-Device-Type-Id: A2CZJZGLK2JJVM`, `device_idiom: phone`.

Response:
- `status_code == "Denied"` → surface message + denial reasons;
- `content_metadata.content_url.offline_url` → download URL;
- `content_metadata.content_reference.content_format` → codec;
- `license_response` → encrypted voucher (base64).

Voucher decrypt:

```
buf = ascii(device_type + device_serial_number + customer_id + asin)   // user_id
digest = SHA256(buf)
key = digest[0:16]; iv = digest[16:32]
plaintext = AES-128-CBC-decrypt(base64(voucher), key, iv, no padding)
→ JSON {key:"<hex>", iv:"<hex>"}   (tolerate the regex fallback)
```

Also handle voucher reuse until `refresh_date`, expired `offline_url` → re‑license, `DownloadIndividualParts` → child items, and `is_ayce` (Audible Plus) → explain “not downloadable as AAX”.

### 7.8 Extra content

- **Cover:** `image_sizes` from the library item; download JPEG. 1215 is odd but valid for MP4 `covr`.
- **Chapters:** `GET https://api.audible.{tld}/1.0/content/{asin}/metadata?response_groups=chapter_info&quality=High&drm_type=Adrm&chapter_titles_type=Tree`. Use flat absolute offsets for output.
- **PDF:** `pdf_url` if enabled.

### 7.9 HTTP behaviour

- Timeouts: connect 10 s, TLS 15 s, headers 30 s, per request 60 s.
- Retries: 3 with jittered exponential backoff on 408/429/5xx/network; honor `Retry‑After`.
- 401 → refresh once → retry; 403 signature → re‑sign once → retry.
- Per‑host concurrency cap; tunable page size; 429 backoff.
- Resume: `.part` + `Range: bytes=N-`, validate `ETag`/`Content-Length`, fsync before finalize.
- Never forward auth headers cross‑host on redirects (verify Go’s behavior with a test).

---

## 8. Media engine — ours, in‑process

No ffmpeg, mp4v2, mediainfo, jq, or bc in production. ffprobe may be used in tests as an oracle only.

### 8.1 File facts

- **AAX**: ISO BMFF (MP4) with an `adrm` box containing a 56‑byte DRM blob + SHA‑1 checksum. AAC in `mdat`.
- **AAXC**: ISO BMFF with `ftyp` major brand `aaxc`; samples are AES‑CBC encrypted with the voucher key/IV; no `adrm`.
- Decryption is **length‑preserving** in both cases → no re‑encode, no sample‑size changes.

### 8.2 AAX key derivation (`mov_read_adrm`)

```
fixed_key = hex("77214d4b196a87cd520045fd20a51d67")

intermediate_key = SHA1(fixed_key || activation_bytes)[0:20]
intermediate_iv  = SHA1(fixed_key || intermediate_key || activation_bytes)[0:20]
checksum         = SHA1(intermediate_key[0:16] || intermediate_iv[0:16])
assert checksum == file_checksum

blob_plain = AES-128-CBC-decrypt(blob56, intermediate_key[0:16], intermediate_iv[0:16])
assert activation_bytes[i] == blob_plain[3-i]
file_key = blob_plain[8:24]
x        = blob_plain[26:42]
file_iv  = SHA1(x || file_key || fixed_key)[0:20]   // first 16 bytes
```

Parse the `adrm` box rather than trusting absolute offsets; verify the checksum.

### 8.3 AAXC

`file_key` / `file_iv` come from the decrypted voucher. No other derivation.

### 8.4 Sample decryption

For each AAC sample:

```
iv = file_iv                    // reset per sample
blocks = size / 16              // trailing bytes unencrypted
plain = AES-128-CBC-decrypt(sample[:blocks*16], file_key, iv) || sample[blocks*16:]
```

Write into a temp copy; never modify the downloaded source in place.

### 8.5 `.m4b` assembly (append‑only)

1. Copy input → `work/<asin>.m4b.tmp`.
2. Parse top‑level boxes (`ftyp`, `moov`, `mdat`).
3. Decrypt samples using `stbl` (`stsz`, `stsc`, `stco`/`co64`).
4. Change `ftyp` major brand to `M4B `; keep/add compatible brands.
5. Build a new `moov` at EOF:
   - copy existing `mvhd`, `trak`s (drop `adrm`), etc.;
   - update `next_track_id`;
   - add tags + cover under `udta/meta/ilst`;
   - add `chpl` (Nero chapters; ffmpeg/VLC/mpv/Audiobookshelf read it);
   - phase 2: QuickTime text chapter track (Apple Books/QuickTime);
   - append a chapter `mdat` if the text track is added.
6. Turn the original `moov` into `free` (same size), append the new `moov`. Existing chunk offsets stay valid because `mdat` doesn’t move.
7. fsync, rename `.tmp` → final.

### 8.6 Tags / cover / chapters

- `udta/meta` + `hdlr` (`mdir`/`appl`) + `ilst`:
  - `©nam` title, `©ART` author, `aART` album artist, `©alb` album, `©day` date, `©gen` genre, `cprt` copyright, `desc` description, `©wrt` narrator, `©pub` publisher;
  - `covr` with a `data` atom (13=JPEG, 14=PNG);
  - optional `----` for `SERIES`, `SERIES_PART`.
- `chpl`: `version=0`, 3‑byte flags, 1‑byte count, then per chapter `u64 start_100ns`, `u8 title_len`, title bytes.
- QuickTime text track (phase 2): `trak`/`mdia/hdlr` handler `text`, `gmhd` (`gmin`+`text`), `stbl` with `text` sample entry, one sample per chapter (`u16 len + UTF‑8`), `stts`/`stsc`/`stsz`/`stco` → appended chapter `mdat`. Validate on Apple Books/QuickTime/VLC/mpv/ffprobe.
- Metadata precedence: API chapter tree (absolute offsets) > embedded chapters > none.

### 8.7 Verification before move/delete

- Re‑parse output: `moov`, one AAC `trak`, `stsd` `mp4a`, sample count, duration ±1 s.
- Cover decodes as JPEG/PNG; chapter count > 0; last chapter start < duration.
- `ftyp` is `M4B `/`M4A `; size > 0; no `.tmp`/`.part`.
- Optional `ffprobe` oracle if installed (never required).

### 8.8 Edge cases

- 64‑bit box sizes (`size==1`), `co64`.
- Multiple `stsc` entries; constant vs per‑sample `stsz`.
- Multiple `mdat` boxes; samples spanning chunks; `moov` before/after `mdat`.
- Non‑AAC codecs (`.aa`, MP3/ACELP) → reject with a clear message; v1 is AAC only.
- Sample size not a multiple of 16 (trailing bytes).
- >4 GB books → `int64` everywhere.
- Windows path length/rename semantics.
- API chapter times in ms vs `chpl` 100 ns.
- `adrm` checksum mismatch → fail closed, keep the source.

### 8.9 Library vs custom

With dependencies allowed, evaluate a Go MP4 library (e.g. `github.com/Eyevinn/mp4ff` or `github.com/abema/go-mp4`, MIT) for box reading/writing in M0. Keep the AAX/AAXC crypto and the chapter/tag atoms custom. If the library doesn’t cover QuickTime chapter tracks cleanly, keep the small custom writer. Do not add ffmpeg as a runtime dependency.

---

## 9. UI plan (native shell)

One window, three panes, system fonts, our own inline SVG icons. The UI is plain HTML/CSS/JS (or Svelte compiled to static assets); no runtime framework, no CDN, no external fonts.

### Screens

1. **Now** — status (Idle/Running/Stopping/Error), progress (book n/total), current book, throughput, ETA, Run/Stop, last run summary, schedule toggle.
2. **Library** — cover thumb, title, author, series, purchase date, status, per‑row Download, search/filter, server‑side pagination.
3. **Queue/History** — per‑book state, attempts, error, duration, output path, Reveal, Retry.
4. **Settings** — marketplace, auth (import/login/status/refresh), library/staging dirs (native folder pickers), source policy, naming template + live preview, quality, cover size, jobs, schedule, dry run, overwrite.
5. **Logs** — live tail via Wails events, level filter, export.

### Native integration

- Tray + native menu + notifications.
- Native file/folder dialogs (no browser file input).
- “Reveal in Finder/Explorer/file manager”.
- Keyboard: `/` search, `r` run, `Esc` close.
- Theme follows the OS; optional dark/light override.
- No telemetry, no analytics, no auto‑update in v1.

### Security

- No network listener at all.
- Never expose tokens/keys to JS; only redacted status.
- Validate every binding argument; treat the webview as untrusted.
- Auth file `0600`; warn on Windows if ACLs are broad.
- CSP for embedded assets; no remote content.

---

## 10. Milestones

Estimates are focused engineering days; the agent will move faster on code, but real‑file validation is the gate.

### M0 — Media spike (3–5 d)

- Throwaway Go program: load one AAX and one AAXC from the user’s library, derive keys/decrypt voucher, decrypt samples, patch `ftyp`.
- Play in VLC/mpv; check with `ffprobe` as an oracle.
- Evaluate `mp4ff`/`go-mp4` for box I/O.
- **Exit:** both formats play start‑to‑finish; checksum verifies; no glitches.
- **Do not start UI work until this passes.**

### M1 — Native shell (3–5 d)

- Wails v3 app, vanilla UI template, embedded assets, tray/menu/dialogs/notifications.
- Services + event bus; state/config; single instance.
- Cross‑build smoke: Linux amd64, Windows amd64, macOS `.app` from this box; AppImage.
- **Exit:** native window opens on Linux; Windows/macOS artifacts build; no ports open.
- If macOS cross‑build fails, add a `macos-14` CI job and continue.

### M2 — Audible client (4–6 d)

- Auth import, refresh, signing + bearer, cookies, activation bytes.
- Library pagination + cache + filters.
- AAX/AAXC URL + voucher + cover + chapters; retry/backoff/resume.
- **Exit:** `audiliberate run --asin <one>` downloads a real book + voucher + cover + chapter JSON with no audible-cli/ffmpeg.

### M3 — Media engine (6–9 d)

- MP4 box reader/writer; sample tables; AES‑CBC decrypt; `adrm`/AAXC keys.
- `ftyp` rewrite; `moov` rebuild; tags; `covr`; `chpl`; QuickTime chapter track.
- Verification.
- **Exit:** output `.m4b` plays in VLC/mpv/Apple Books/QuickTime; ffprobe reports correct codec/duration/chapters/tags/cover.

### M4 — Pipeline + safety (4–6 d)

- Per‑ASIN state machine, worker pool, cancellation, crash resume.
- Atomic finalize, conflict policy, sanitization, long paths.
- Never delete source until verified; trash/keep; dry run.
- **Exit:** kill ‑9 mid‑run and restart; no loss/dupes; one bad book doesn’t block the rest.

### M5 — UI features (4–6 d)

- Library table, queue/history, settings + naming preview, logs, schedule, auth flows.
- **Exit:** a non‑technical user can import auth, set paths, run, and see per‑book results.

### M6 — Release engineering (3–5 d)

- Version stamping, reproducible builds, installers/AppImage/`.app`.
- macOS signing/notarization (portable from Linux, or CI); Windows signing; Linux PGP.
- Docs: migration from the bash pipeline, systemd/launchd/Task Scheduler, troubleshooting.
- **Exit:** install and run on clean Windows/macOS/Linux VMs.

**Total:** ~27–42 focused days. Critical path is M0/M3.

---

## 11. Testing

- **Crypto vectors:** synthetic MP4 + known key/IV; AAX `adrm` derivation; voucher decrypt against a recorded (redacted) license response.
- **Box parser:** 32/64‑bit sizes, nested boxes, `stsc`/`stsz`/`stco`/`co64`, multi‑chunk; fuzz.
- **Golden output:** one short real book per format; `ffprobe -show_streams -show_chapters -show_format` as oracle + byte‑level invariants.
- **Pipeline fault injection:** 429/500, truncated body, expired URL, denied license, bad voucher, disk full, kill ‑9; assert no data loss.
- **Naming:** Windows reserved names/chars, Unicode, collisions, 260‑char paths.
- **Bindings:** validate service inputs; ensure secrets never cross to JS.
- **Cross‑OS CI:** build + `--help` + window smoke on `ubuntu-latest`, `windows-latest`, `macos-14`.

---

## 12. Packaging and release

| OS | Artifact | Build | Notes |
|---|---|---|---|
| Linux amd64 | AppImage (recommended), DEB/RPM | This box | AppImage bundles WebKit + helpers → truly self‑contained; DEB/RPM use system WebKitGTK 6.0 |
| Linux arm64 | AppImage/DEB | This box, Docker for cgo | Wails notes arm64 from x86_64 uses Docker |
| Windows amd64/arm64 | NSIS `.exe` | This box | WebView2 bootstrapper; optional offline runtime bundle; sign with exported PFX from Linux |
| macOS amd64/arm64/universal | `.app` (zip), optional DMG | Cross‑compiled on this box; DMG on macOS/CI | Wails documents cross‑compiled `.app` + universal from any platform; DMG needs macOS tooling |
| macOS signed/notarized | `.app`/DMG | This box (portable PKCS#12 + API key) or CI | Wails portable signing/notarization from Linux; keychain identity requires macOS |

Signing notes:
- Unsigned macOS apps are blocked by Gatekeeper (right‑click Open or `xattr -cr`). Proper distribution needs a Developer ID + notarization.
- Unsigned Windows exe triggers SmartScreen; Authenticode needs a cert.
- Prefer AppImage for Linux “self‑contained”; DEB/RPM are smaller but depend on the distro’s WebKitGTK.

---

## 13. Risks and legal

| Risk | Mitigation |
|---|---|
| AAX/AAXC format variant | M0 on multiple real books; fail closed; keep source |
| MP4 mux bug corrupts output | verify + never delete until verified; fuzz parser |
| macOS cross‑build doesn’t work as documented | M1 smoke test; fallback to macOS CI runner |
| DMG needs macOS | ship `.app.zip` or add CI |
| WebView2 missing on old Windows | NSIS bootstrapper; optional offline bundle |
| Linux WebKitGTK version | AppImage bundles; GTK3 legacy tag for older distros |
| Audible endpoint changes | isolate `internal/audible`; log wire errors; REA/mitmproxy to diagnose |
| Rate limiting/account flags | conservative concurrency, backoff, overlap window, resumable |
| Windows path/rename quirks | dedicated tests + CI |
| Gatekeeper/SmartScreen | document unsigned flow; optional signing |

Legal/policy:
- Personal archival tool for content the user purchased. Do not distribute activation bytes, vouchers, auth files, or decrypted content.
- Audible’s terms may prohibit downloading/decryption; that is the user’s call. This plan uses the user’s own credentials/device registration, not account‑access circumvention.
- `mp4v2` is MPL 1.1 and `AAXtoMP3` is WTFPL. The new product will not link or copy them; behaviour is reimplemented from the ISO BMFF/QuickTime format and FFmpeg’s published `mov.c` logic (LGPL). Do not copy GPL/MPL code into a differently licensed product.
- The AAX fixed key constant is part of FFmpeg’s published `mov.c`; keep it as a commented constant. Never bundle user activation bytes.

---

## 14. Decisions / next steps

Recommended defaults, pending your confirmation:

1. **Stack:** Go + Wails v3 (native window, in‑memory IPC). Alternative: Rust + Tauri v2 if you prefer Rust; CI for macOS.
2. **Audible client:** ours, no `audible-cli`, no SDK.
3. **Media:** ours; ffmpeg only as a test oracle.
4. **Output:** single `.m4b`; template `{author}/{series|}/{title}/{title}` (configurable).
5. **Source policy:** trash after verification; retention setting.
6. **v1 scope:** skip podcasts, PDFs, annotations; no per‑chapter split.

Immediate actions:

1. Confirm Go+Wails vs Rust+Tauri.
2. Pick 2–3 real books: one AAX, one AAXC, one with many chapters and a large cover.
3. Run M0 (media spike) before any UI work.
4. In parallel, create the Wails v3 app skeleton and prove a cross‑built Windows and macOS artifact from this Linux box.
5. Then M2 (client) and M3 (media) in parallel.

If you choose Rust/Tauri, the milestones, protocol, crypto, and media sections stay the same; only the shell and language of the client change.

---

## 16. Progress log

### 2026‑11‑15 — stack confirmed: Go + Wails v3

- Wails v3.0.0 CLI installed and `wails3 doctor` reports ready.
- Local Linux build uses the **GTK3 legacy tag** (`-tags gtk3`) because this box has WebKit2GTK 4.1 but not WebKitGTK 6.0. `wails3 build -tags gtk3` produces a 10.8 MB native binary.
- Wails' Windows/macOS cross‑builds use its **Docker cross image**; the Docker daemon is currently stopped. Starting it enables `wails3 build GOOS=darwin` / `GOOS=windows`; otherwise use a CI matrix. The macOS `.app` is cross‑compiled; DMG still needs macOS tooling.
- Native shell scaffolded at `desktop/` (module `audiliberate/desktop`, `replace audiliberate => ..`), with a `SystemService.Info()` binding and an embedded status dashboard. No HTTP server, no ports.

### M0 media spike — done

- Downloaded a real AAX fixture with the bundled CLI: `B00NHY4AF2` *FREE: Mitosis: A Reckoners Story*, 29.7 MB, 63 min, 82,668 AAC samples, 5 chapters, 500×500 embedded cover.
- `cmd/aaxdecrypt` (pure Go) parses the MP4 box tree, walks `stsz`/`stsc`/`stco`, derives the AAX key/IV from `adrm` + activation bytes (checksum verified), decrypts each sample with AES‑128‑CBC (IV reset per sample), rewrites `aavd`→`mp4a`, neutralizes `adrm`/`aabd`, and sets `ftyp` to `M4B `.
- **Verification:** decoded PCM MD5 of the Go output equals the ffmpeg reference exactly (`555ab162e348b1d8ec7067e862588ae7`). Chapters, cover, and tags survive.
- AAXC sample path verified with a synthetic fixture: encrypt → `cmd/mkaaxc` → decrypt → **byte‑identical** round trip.
- Voucher decrypt (`SHA256(device_type+serial+customer_id+asin)` → AES‑128‑CBC) implemented with a unit test.
- Cover note: Amazon returns **500×500** for the `_SL1215_` URLs on every candidate tested; 1215 is not currently available for these titles. The pipeline should request the largest available size and embed whatever it gets.

### AAXC — solved with a fresh device registration

Root cause: the bundled auth file was registered with the **old 3.56.2 profile** (32‑char serial). The current Audible client uses app `4.60`, iOS `26.2`, software `46000856`, and a **40‑char alphanumeric serial**. The old device still authenticates library and AAX requests, but the license service refuses per‑file AAXC vouchers:

```
License not granted to customer [<customer-id>] for asin [...]
RequesterEligibility / Membership — “Customer is not part of any plans”
CustomerThrottled / Ownership — “Customer id [...] being throttled”
RequesterEligibility / Client — “Client does not have access to asin”
```

`cmd/audiblelogin` now implements the full external‑browser PKCE registration:

- `-mode start` builds the Amazon sign‑in URL with the current device profile.
- `-mode finish -response '<maplanding URL>'` exchanges the code at `/auth/register`, writes an audible‑cli‑compatible auth file, and refreshes activation bytes.

With a fresh device:

- `audibleprobe -license -asin B00QU3YIQS` returned a real voucher and AAXC URL.
- `audibleprobe -download-aaxc` downloaded **71,693,075 bytes**.
- `aaxdecrypt -voucher ...` produced a playable M4B with **8 real chapter titles**, cover, and tags.
- The same book's AAX decodes to the **identical PCM MD5**: `2e4e5c0f4dde5d846ad551681b4430de`.

This is the general onboarding path for any user: import an existing auth file, or register a new device. The per‑file license request, voucher decrypt, and AAXC sample decrypt are all implemented in `internal/audible` + `internal/aax`.

### M2 (partial) — in‑house Audible client proved

`cmd/audibleprobe` uses only our `internal/audible` package (no audible-cli, no Python):

- `-list` signs `GET /1.0/library` with RSA‑SHA256 `x-adp-*` headers and paginates the full library: **573 items**.
- `-download-aax -asin B00NHY4AF2` requests the CDN URL via signed `HEAD /FionaCDEServiceEngine/FSDownloadContent`, follows the `Location`, streams to `.part`, and renames: **31,098,175 bytes**.
- The downloaded file decrypts with `cmd/aaxdecrypt` and its decoded PCM MD5 is still `555ab162e348b1d8ec7067e862588ae7` — identical to the ffmpeg reference.
- `-license -asin B00QU3YIQS` reproduces the same AAXC denial, including all four reasons, so the client is sending the same request as audible-cli.

What remains for M2: website‑cookie refresh, player‑token/activation‑bytes refresh, multipart handling, and the download queue/state machine.

Multipart books: `GET /1.0/library?parent_asin=<asin>` returns `AudioPart` children, each with its own ASIN and `available_codecs`. `B0CC6J6XD2` exposes at least six ~10–14 h parts. The pipeline must expand a `MultiPartBook` parent into child ASINs before licensing/downloading; output is one M4B per part (merge later if desired).

### Fixture inventory (local, not committed)

| Purpose | Candidate |
|---|---|
| AAX | `B00NHY4AF2` *FREE: Mitosis: A Reckoners Story* — downloaded to `/tmp/opencode/probe/aax/` |
| AAXC | `B00QU3YIQS` *The Snow Queen* — real voucher, 71,693,075-byte `.aaxc`, decrypted M4B matches AAX PCM MD5 |
| Many chapters | `B0CC6J6XD2` *The Path of Ascension: Books 1–3.5* — 124 chapters, 4,202 min, 500×500 cover |
| Large cover | best observed is 500×500; no 1215 variant returned |

### M4/M5 (partial) — headless pipeline + native UI

`cmd/audiliberate` is the end-to-end pipeline:

- `list [-parts] [-limit N]` — library + multipart children.
- `run -asin <asin[,asin]> | -all [-since YYYY-MM-DD] [-dry-run] [-prefer best|aaxc|aax]` — license → download → decrypt → verify → move.
- `verify -file book.m4b` — brand, duration, samples, chapters, cover, size.

Verified:

- `B00QU3YIQS` via AAXC: 74.1 min, 8 chapters, cover, 71,693,075 bytes; decoded PCM MD5 `2e4e5c0f…` matches AAX.
- `B00NHY4AF2` via AAX: 64.0 min, 5 chapters, cover, 31,098,175 bytes.
- Re-running skips the existing output.
- `B0CC6J6XD2` dry run expands to 6 parts with `Part 01..06` names.
- Windows-safe component sanitization (`:`, `/`, reserved names, trailing dots).
- State file records per-ASIN status, path, mode, bytes, duration, chapters, cover.

The Wails v3 UI (`desktop/`) is wired to the same engine:

- **Now** — auth status, library/staging/prefer, Run all / Dry run / Stop, live progress, log.
- **Library** — 570 items, multipart expansion, status badges, selection, per-row Open, filter.
- **Settings** — native file/folder pickers, prefer/marketplace, naming template, PKCE device login and auth import.

Screenshot smoke test passed on this Linux box (GTK3/WebKit2GTK 4.1). Next UI work: per-book progress event details, cancel/resume UX, schedule, and packaging.

### DB, incremental sync, reconciliation, merged multipart

- **SQLite** (`modernc.org/sqlite`, pure Go) at `~/.config/audiliberate/audiliberate.db` (0600). Tables: `auth`, `books`, `parts`, `meta`, `runs`, `unmatched_files`.
- **Auth is in the DB.** `audiliberate auth import -auth audible.json` is a one-time migration; the app no longer reads `~/.audible` after import. Login (`cmd/audiblelogin` / UI) writes the device directly to the DB. The DB is the source of truth; `~/.audible` is import-only.
- **Incremental sync:** `books` + `last_library_sync`; `store.Sync` asks Audible only for `purchased_after` the last sync minus a 7-day overlap. Multipart children are fetched on demand and cached in `parts` (ASIN, index, runtime, codecs), not re-pulled every run.
- **Reconciliation:** `store.Reconcile` walks the library, matches by embedded ASIN, then by path, then by normalized title+author; marks missing files. Path matching means existing outputs are linked without re-downloading.
- **Merged multipart:** the primary path is the **parent ASIN AAXC**, which Audible now issues as one whole-book file. Verified on `B01GW3N7IU` *The Book of Enoch*: 234,755,808-byte AAXC → one 224 MB M4B, 242.9 min, 109 chapters, cover. If the parent fails, the pipeline expands child parts and merges them with **mp4ff** into one M4B; the fallback was also verified (243.3 min, 110 chapters, cover).
- **mp4ff** (`github.com/Eyevinn/mp4ff`, MIT) is the muxer: progressive MP4, lazy mdat, sample tables, QuickTime text chapters, `tref/chap`, `ilst`/`meta`, `chpl`, `covr`. Our `internal/merge` only concatenates samples/chapters and maps metadata; it does not hand-roll MP4 boxes.
- **Metadata on merge:** title, subtitle, authors, narrators, series, publisher, description, copyright, genre, date, cover, ASIN, parent ASIN, series part, source. Chapters are carried with part offsets; cover falls back to the first part if the API cover is unavailable.
- **Verified DB flow:** auth import → full sync (573 items) → `run -asin B00QU3YIQS` (AAXC, 74.1 min, 8 chapters) → rerun skips → multipart dry-run expands 6 parts → `reconcile` links by path (1 scanned, 1 linked, 0 missing).

### Scheduling, packaging, Forgejo, merge fallback — done

- **Scheduler + tray + autostart + daemon:** `internal/schedule` (DST-safe
  daily/interval math), `desktop/scheduler.go`, tray menu, close-to-tray,
  Wails autostart with `--hidden`, and `audiliberate daemon` for NAS/systemd.
  Docs: `docs/SCHEDULER.md`. Defaults: nightly 03:30, catch-up, close-to-tray.
- **Packaging/CI:** `.github/workflows/build.yml` (CLI six-target matrix,
  Linux/Windows/macOS desktop, release job), `scripts/packaging/`,
  `docs/PACKAGING.md`; local tar.gz/DEB verified, AppImage best-effort.
- **Forgejo:** `.forgejo/workflows/ci.yml` (development vet/tests/CLI
  cross-builds, plus a `v*`-tag `release` job that publishes the six CLI
  archives), `.forgejo/workflows/publish-github.yml` (manual bump/tag/repo
  squash-publish, which also tags the same version here),
  `scripts/publish-to-github.sh`, `docs/FORGEJO.md`. Publishing is one-way:
  Forgejo squashes the tree and pushes the tag to GitHub; GitHub builds the
  desktop apps and publishes the full release, while Forgejo publishes its own
  CLI release for the same tag. Nothing writes back to Forgejo. `v0.1.0` is
  published at
  https://github.com/crueber/audiliberate/releases/tag/v0.1.0 with the 13
  CLI assets; the GitHub publish adds the desktop packages.
  Checksums verified after download.
- **Merge fallback:** real forced-parts run on `B01GW3N7IU` produced one
  231,714,074-byte M4B, 243.26 min, 110 chapters, cover, clean ffmpeg decode.
  Fixed two muxer defects: multiple non-empty `mdat` boxes and 64-bit mdat
  header offset math. `internal/merge/merge_test.go` added. Docs:
  `docs/MERGE-FALLBACK.md`.
- **Final verification:** `go vet ./...`, `go test ./... -count=1`,
  `go build ./...`, `desktop: go vet/test -tags gtk3`, and
  `wails3 build -tags gtk3` all pass; Forgejo/GitHub YAML and publish scripts
  pass syntax checks.

### Repo state

```
go.mod                                  module audiliberate
cmd/aaxdecrypt/                         M0 AAX/AAXC decrypt spike
cmd/mkaaxc/                             synthetic AAXC fixture builder
cmd/audibleprobe/                       in-house client probe (library / AAX / AAXC)
cmd/audiblelogin/                       PKCE external-browser registration + activation bytes
cmd/audiliberate/                       headless pipeline (run/list/verify)
internal/mp4/                           box tree + sample table walker + duration
internal/aax/                           key derivation, sample decrypt, voucher
internal/decrypt/                       reusable AAX/AAXC → M4B + structural result
internal/merge/                         mp4ff-based multipart concatenation + metadata/chapters
internal/store/                         SQLite auth, books, parts, sync, reconcile
internal/pipeline/                      DB → license → download → decrypt → merge → verify → move
internal/audible/                       auth, signing, library, children, AAX, AAXC license, login
desktop/                                Wails v3 native app (module audiliberate/desktop)
desktop/frontend/                       embedded dashboard (Vite/TS, no runtime framework)
.gitignore                              secrets, media, vendored/build output
```

`go test ./...`, `go build ./...`, and the Wails Linux build all pass.
