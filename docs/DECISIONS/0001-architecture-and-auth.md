# ADR 0001: Pure-Go Architecture, Local Auth Storage, and Scope Boundaries

- **Status:** Accepted
- **Date:** 2026-12-15
- **Owners:** Christopher Rueber (`@crueber`)

## Context

Audiliberate replaces brittle shell scripts wrapping `audible-cli`, Python, FFmpeg, and `mp4v2` with a self-contained desktop app and headless CLI. Adopting a clean repository governance baseline also requires explicitly documenting how Audiliberate handles at-rest secret storage, user accounts, agent/MCP interfaces, and macOS code signing.

## Decisions

### 1. Pure-Go Media & Audible Stack with Zero Localhost Ports

- **Audible client (`internal/audible`):** Owned in-house using Go's `net/http` and `crypto/*` (PKCE OAuth + RSA-SHA256 signing). No third-party Audible downloader or Python runtime.
- **Media pipeline (`internal/aax`, `internal/mp4`, `internal/decrypt`, `internal/merge`):** AES-128-CBC decryption and `github.com/Eyevinn/mp4ff` muxing execute entirely in Go. No runtime FFmpeg or `mp4v2` subprocesses.
- **Database (`internal/store`):** Embedded pure-Go SQLite via `modernc.org/sqlite`. The DB is the sole runtime source of truth; `~/.audible/audible.json` is an import-only migration path.
- **Desktop shell (`desktop/`):** Wails v3.1.0 with `github.com/ebitengine/purego` (`CGO_ENABLED=0`) communicating with the embedded OS webview over in-memory IPC. No localhost HTTP server or listening TCP ports are opened.

### 2. Owner-Approved Exception to Baseline Invariant #5 (No Extra Encryption at Rest)

- **Baseline rule:** Encrypt sensitive auth material at rest using OS keyrings or user-supplied passphrases.
- **Decision (Owner-Approved Exception):** Audiliberate stores OAuth tokens, RSA device private keys, and activation bytes in its local SQLite database (`audiliberate.db`) at file mode `0600` inside a `0700` per-user directory, with **no** keyring, AES wrapper, or passphrase encryption layered on top.
- **Rationale:**
  - Keeps headless CLI and unattended NAS/daemon workflows (`audiliberate daemon`) operational without interactive passphrase prompts or fragile cross-platform desktop keyring dependencies.
  - Matches the OS filesystem trust boundary (`0700` dir + `0600` DB and `-wal`/`-shm` sidecars) on single-user workstations and servers.
  - This decision is non-negotiable in `AGENTS.md`; contributors must not add keyring or passphrase encryption.

### 3. AI-Instructions §14 (OIDC Accounts) — N/A

- Audiliberate is a single-user local client. It does not host user accounts, store passwords, issue sessions, or operate an identity provider.
- Authentication operates solely as a local PKCE OAuth client against Amazon/Audible endpoints via an isolated ephemeral native WebView (`desktop/authwindow*.go`) or the `cmd/audiblelogin` CLI helper.

### 4. AI-Instructions §15 (Agent Surfaces / MCP) — Deferred

- Programmatic and headless workflows are served by `cmd/audiliberate` over the shared `internal/store` and `internal/pipeline` packages.
- An MCP server (Tier 4) is explicitly deferred and out of scope for `1.x`.

### 5. Ad-Hoc macOS Signing

- macOS universal `.dmg` builds are ad-hoc signed (`identity: "-"`, pure-Go `applesign` / `dmg`) rather than notarized with a paid Apple Developer account.
- First-launch Gatekeeper bypass instructions (`System Settings → Privacy & Security → Open Anyway` or `xattr -d com.apple.quarantine`) and an optional sponsorship link are documented in `README.md` and `docs/OPERATIONS.md`.

## Consequences

- Cross-platform CLI and desktop (`macOS` DMG + `Linux` AppImage) releases build reproducibly with `CGO_ENABLED=0`.
- Security hardening focuses on OS file permissions (`0700`/`0600`), isolated ephemeral auth WebView navigation rules, SSRF validation on outbound fetches, ASIN/path-traversal guards, and URL query token redaction (`RedactURLError`).
