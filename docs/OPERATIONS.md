# Audiliberate Operations

This guide covers local data paths, database backup and migration, macOS first-launch handling, release checksum verification, and nightly test targets.

## Local Data Paths

Paths are derived from the OS user config and cache directories (`desktop/config.go`, `internal/pipeline/pipeline.go`):

| Platform | Database (`audiliberate.db`) | Config (`config.json`) | Staging / Work Cache | Default Library |
| --- | --- | --- | --- | --- |
| **macOS** | `~/Library/Application Support/audiliberate/audiliberate.db` | `~/Library/Application Support/audiliberate/config.json` | `~/Library/Caches/audiliberate/work` | `~/Audiobooks` |
| **Linux** | `~/.config/audiliberate/audiliberate.db` | `~/.config/audiliberate/config.json` | `~/.cache/audiliberate/work` | `~/Audiobooks` |
| **Windows** | `%AppData%\audiliberate\audiliberate.db` | `%AppData%\audiliberate\config.json` | `%LocalAppData%\audiliberate\work` | `%UserProfile%\Audiobooks` |

Permissions:
- Config directory is maintained at mode `0700`.
- `audiliberate.db`, `-wal`, and `-shm` sidecar files are maintained at mode `0600`.
- `config.json` and `*.voucher.json` staging files are written with mode `0600`.

## Database Backup & Restore

Because SQLite runs in WAL mode, stop Audiliberate (desktop app or headless daemon) before copying the database, or back it up with SQLite's `.backup` command so `-wal` frames are included cleanly:

```bash
# Safe online backup using sqlite3 CLI (if installed)
sqlite3 ~/.config/audiliberate/audiliberate.db ".backup '/tmp/audiliberate-backup.db'"

# Or stop Audiliberate first and copy the db + wal/shm files together
cp ~/.config/audiliberate/audiliberate.db* /path/to/backup/
```

To restore, stop Audiliberate, replace `audiliberate.db` (removing any stale `-wal`/`-shm` files if restoring from a `.backup` snapshot), and ensure permissions remain `0600`:

```bash
chmod 600 ~/.config/audiliberate/audiliberate.db
```

> **Development safety:** Never point tests or experimental builds at your real database. Copy it to `/tmp` or pass `-db /tmp/test.db` when running CLI checks.

## One-Time `~/.audible/audible.json` Import

Audiliberate uses the SQLite database as its sole runtime source of truth. If you already have an `audible-cli` auth file at `~/.audible/audible.json`, import it once and never depend on it again:

- **Desktop:** Open **Settings → Import audible.json**.
- **Headless CLI:**
  ```bash
  audiliberate auth import -auth ~/.audible/audible.json
  ```

After import, device credentials, OAuth tokens, and activation bytes live inside `audiliberate.db`.

## macOS First-Launch (Ad-Hoc Gatekeeper Notice)

macOS releases are ad-hoc signed rather than notarized with a paid Apple Developer ID. On first launch, macOS Gatekeeper may block the app from opening.

1. Try opening **Audiliberate.app** once from `/Applications`.
2. Open **System Settings → Privacy & Security**, scroll down to the security notice, and click **Open Anyway** once.

Alternatively, for a user-verified download, you can remove the quarantine extended attribute manually:

```bash
xattr -d com.apple.quarantine /Applications/Audiliberate.app
```

## Verifying Release Checksums (`SHA256SUMS`)

Every GitHub release publishes a `SHA256SUMS` manifest alongside the CLI archives and desktop installers. Download both the artifact and `SHA256SUMS`, then verify locally:

```bash
# macOS
shasum -a 256 -c SHA256SUMS --ignore-missing

# Linux
sha256sum -c SHA256SUMS --ignore-missing
```

```powershell
# Windows (PowerShell)
Get-FileHash .\audiliberate-desktop_<version>_windows_amd64_installer.exe -Algorithm SHA256
```

Compare the printed digest against the matching line in `SHA256SUMS` before installing or running.

## Application Updates

On startup (when enabled under **Settings → Check for application updates on startup**) or when clicking **Settings → Check for updates**, the desktop app performs a read-only HTTPS request to GitHub's latest release API (`api.github.com/repos/crueber/audiliberate/releases/latest`).

When a newer stable release is found:

- **One-click Update & Restart** (supported on writable macOS `.app` bundles, Linux `.AppImage` files, and Windows standalone executables): downloads the matching platform release archive over trusted GitHub HTTPS hosts, verifies it against the release's `SHA256SUMS` using constant-time SHA-256 comparison, replaces the running bundle/binary atomically, and relaunches Audiliberate.
- **Manual fallback** (e.g., `.pkg.tar.zst`, `.deb`, or `.rpm` system packages, user-local `~/.local/bin` installs via `install-desktop.sh`, DMG disk images not yet moved to `/Applications`, or read-only install directories): explains why in-app replacement isn't possible and offers a **Download** button that opens the verified GitHub Releases page.

## Nightly & Extended Checks

Contributors and CI can run extended test and benchmark suites via the `Makefile`:

```bash
make test-slow   # Extended / slow integration checks
make bench       # Go benchmark suite
make check       # Full PR gate: fmt-check, lint, test, repo-check, product-check
```
