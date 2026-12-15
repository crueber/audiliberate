# Security Policy

## Supported Versions

| Version | Supported |
| --- | --- |
| `1.x` | Yes |
| `< 1.0` | No |

## Reporting a Vulnerability

**Do not report security vulnerabilities through public GitHub issues or pull requests.**

Please submit vulnerability reports privately via GitHub Security Advisories:

- <https://github.com/crueber/audiliberate/security/advisories/new>

Include a description of the issue, affected component or version, steps to reproduce, and any proof-of-concept details.

### Response Expectations

- Maintainers will acknowledge receipt of your report within **7 days**.
- After triage, we will provide an assessment, coordinate a fix timeline, and credit reporters in the advisory unless anonymity is requested.

## Local Security Model Summary

Audiliberate is a single-user local desktop application and CLI:

- **Amazon/Audible PKCE OAuth client:** Authentication runs directly against Amazon/Audible endpoints over HTTPS using PKCE + RSA-SHA256 request signing. Audiliberate does not host accounts, passwords, or an authentication server.
- **Database permissions (`0600` inside `0700`):** Device credentials, OAuth tokens, activation bytes, and library state are stored in a local SQLite database created with mode `0600` inside a `0700` configuration directory, with no extra keyring, AES, or passphrase encryption at rest per owner decision ([ADR 0001](docs/DECISIONS/0001-architecture-and-auth.md)).
- **Zero localhost ports:** The Wails v3 desktop UI communicates with the Go backend over in-memory IPC inside a native OS webview; no local HTTP server or listening TCP port is opened.
- **Isolated ephemeral in-app sign-in WebView:** On macOS and Linux GTK3, sign-in opens a dedicated ephemeral WebView window (`desktop/authwindow*.go`) with no shared cookies/storage, strict HTTPS trusted-host navigation rules (`audible.*` / `amazon.*`), and a read-only origin indicator.
- **SSRF & path-traversal protections:** Companion PDF and cover downloads enforce HTTPS public-IP validation (blocking private/link-local/multicast ranges and untrusted redirects, with size caps and PDF magic-byte verification), download URL errors redact query tokens (`RedactURLError`), and staged/destination paths validate ASINs and prevent directory traversal.
