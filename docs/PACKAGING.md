# Packaging and releases

Audiliberate ships two things:

- **`audiliberate`** — the headless sync/download/decrypt/merge CLI. Pure Go,
  builds with `CGO_ENABLED=0` for all six OS/arch combinations.
- **`audiliberate.app` / `.dmg` / `.AppImage` / `.exe`** — the Wails v3.1.0 GUI
  built with `purego` (`CGO_ENABLED=0`). Both macOS Universal `.dmg` (via pure-Go
  `github.com/leaanthony/dmg` + `applesign`) and Linux `.AppImage` (via pure-Go
  `appimage.CreateNative` + SquashFS) build directly on Linux Forgejo inside the
  pinned `golang:1.27` container without Xcode, `hdiutil`, FUSE, or `linuxdeploy`.

## Artifact matrix

| Platform | CLI | Desktop |
| --- | --- | --- |
| Linux amd64/arm64 | `.tar.gz` (`audiliberate_*`) | `.AppImage` (pure-Go SquashFS), `.tar.gz` (+ `install-desktop.sh`), `.pkg.tar.zst`, `.deb`, `.rpm` (`amd64` / `x86_64`) |
| Windows amd64/arm64 | `.zip` | `.zip` (exe), NSIS `-installer.exe` |
| macOS universal (arm64 + amd64) | `.tar.gz` | `.dmg` (pure-Go universal + ad-hoc signed, built on Linux or macOS) |

Release archives are named:

```
audiliberate_<version>_<os>_<arch>.tar.gz                        # CLI, linux/darwin
audiliberate_<version>_windows_<arch>.zip                        # CLI
audiliberate-desktop_<version>_linux_amd64.AppImage              # desktop Linux AppImage
audiliberate-desktop_<version>_linux_amd64.tar.gz                # desktop tarball + install-desktop.sh
audiliberate-desktop_<version>_linux_amd64.deb                   # Debian / Ubuntu desktop package
audiliberate-desktop_<version>_linux_x86_64.rpm                  # Fedora / RHEL desktop package
audiliberate-desktop_<version>_linux_x86_64.pkg.tar.zst          # Arch / Omarchy desktop package
audiliberate-desktop_<version>_windows_amd64.zip                 # desktop exe
audiliberate-desktop_<version>_windows_amd64_installer.exe
audiliberate-desktop_<version>_macos_universal.dmg               # universal macOS DMG
```

`<version>` is `git describe --tags --always --dirty` with the leading `v`
removed, or `dev` outside a git checkout. Every release also gets a
`SHA256SUMS` file generated after all artifacts are collected.

## CLI: cross-build locally

```bash
scripts/packaging/build-cli.sh

ls dist/cli/
# audiliberate_<version>_linux_amd64.tar.gz ... (six targets)
# SHA256SUMS
```

The script sets `CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`, and version
ldflags (`main.version`, `main.commit`, `main.date`). VCS metadata is also
inspectable with `go version -m bin/audiliberate`.

Overrides: `VERSION=... COMMIT=... OUT_DIR=... scripts/packaging/build-cli.sh`.

## Linux desktop

### GTK4 + WebKitGTK 6.0 (default, modern)

Wails v3 builds against GTK4/WebKitGTK 6.0 unless the `gtk3` tag is supplied.
Use this on distributions that ship the 6.0 stack:

```bash
sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev
cd desktop
wails3 build              # no -tags
```

The installed `.deb` then needs the GTK4 runtime packages. Edit the GTK4 block
at the bottom of `desktop/build/linux/nfpm/nfpm.yaml` and swap it in.

### GTK3 + WebKit2GTK 4.1 (`-tags gtk3`, broad compatibility)

This box and Ubuntu 24.04's default Wails instructions use the older stack.
It works on more machines, including ones that do not have WebKitGTK 6.0:

```bash
sudo apt install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev
cd desktop
wails3 build -tags gtk3
```

CI uses `-tags gtk3` deliberately. The default `nfpm.yaml` depends on
`libgtk-3-0` + `libwebkit2gtk-4.1-0`.

### Package locally (pure Go, Linux & macOS)

```bash
scripts/packaging/build-desktop.sh
```

`desktop/wails.yaml` defines `macos` (`darwin/universal` `.dmg` via `purego`) and
`linux` (`linux/amd64` `.AppImage` via `purego` + `gtk3` + `appimage.CreateNative`).
On Linux, `scripts/packaging/build-desktop.sh` produces the macOS Universal `.dmg`,
the Linux `.AppImage`, and the portable Linux desktop `.tar.gz` (bundling
`scripts/install-desktop.sh`, `audiliberate.desktop`, and `hicolor` SVG + PNG
icons) in `dist/desktop/` with `SHA256SUMS`. Set `MAKE_LINUX_PKGS=1` on Linux or
macOS (with `nfpm` installed) to also generate native `.pkg.tar.zst`, `.deb`, and
`.rpm` packages from `desktop/build/linux/nfpm/nfpm.yaml`.

No `linuxdeploy`, FUSE, `hdiutil`, or Xcode is needed for Forgejo Linux builds.
GitHub's `desktop-macos` job also runs on `ubuntu-latest`, using pure-Go
Wails v3.1.0 (`purego`) with ad-hoc bundle signing (`identity: "-"` / `sign: true`).

## Windows desktop

Build on Windows:

```powershell
cd desktop
wails3 build
wails3 task windows:create:nsis:installer
# bin\audiliberate.exe
# bin\audiliberate-amd64-installer.exe
```

`wails3 build` produces a `windowsgui` binary (no console window). The NSIS
task downloads the WebView2 **bootstrapper** (`MicrosoftEdgeWebview2Setup.exe`,
a few MB) and embeds it. At install time, if the WebView2 runtime is missing,
the installer runs the bootstrapper silently. That step needs internet access.

Offline installs:

- Windows 11 and recent Windows 10 images normally already contain WebView2.
- For a fully offline installer, download Microsoft's **Evergreen Standalone
  Installer** for the target architecture and place it as
  `desktop/build/windows/nsis/MicrosoftEdgeWebview2Setup.exe` before calling
  `makensis`. The standalone installer accepts the same `/silent /install`
  switches used by `wails_tools.nsh`. Do not commit it; Wails regenerates and
  overwrites the bootstrapper, so do the replacement immediately before the
  installer build.
- ARM64 installers need the ARM64 WebView2 runtime; the NSIS project supports
  one or both architectures via `-DARG_WAILS_AMD64_BINARY` /
  `-DARG_WAILS_ARM64_BINARY`.

Signing uses Authenticode (`signtool`) with a base64-encoded PFX in CI. Without
the secret the exe/installer are unsigned; SmartScreen may warn until the
binary builds reputation.

## macOS desktop

Build and bundle on macOS:

```bash
cd desktop
wails3 task package              # bin/audiliberate.app, ad-hoc signed
wails3 task darwin:package:dmg   # bin/audiliberate.dmg
```

The `.app` is ad-hoc signed by the Wails task. That is enough to run locally,
but **not** enough to distribute without Gatekeeper warnings. For distribution:

1. Sign with a **Developer ID Application** certificate, hardened runtime:
   `codesign --force --deep --options runtime --timestamp --sign "Developer ID Application: ..." audiliberate.app`
2. Notarize with `notarytool submit ... --wait` using an App Store Connect API
   key or an app-specific password.
3. Staple: `xcrun stapler staple audiliberate.app`.
4. Zip with `ditto -c -k --sequesterRsrc --keepParent`, or build the DMG on
   macOS.

Users who download an unsigned/ad-hoc build can bypass once with right-click →
Open, or `xattr -dr com.apple.quarantine /Applications/audiliberate.app`, but
that is a workaround, not a release process.

The minimum deployment target is 12.0 (set in
`desktop/build/darwin/Taskfile.yml`). The CI runners are Apple Silicon; the
release artifact is arm64. Intel Macs need an amd64 or universal build on a
Mac (Wails has `darwin:package:universal`, which uses `lipo`).

The bundle identifier is `us.crueber.audiliberate` (in
`desktop/build/config.yml` and `desktop/build/darwin/Info.plist`). Change both
if you fork; the Developer ID and notarization credentials must belong to the
same Apple team. The Windows MSIX metadata uses the same identifier and
`CN=Audiliberate` as a placeholder publisher — set it to the certificate
subject before publishing an MSIX.

## CI: `.github/workflows/build.yml`

Triggers: pushes to `main`/`master`, tags `v*`, pull requests, and manual dispatch.
Go modules and npm are cached through `actions/setup-go` and
`actions/setup-node` using `go.sum`, `desktop/go.sum`, and
`desktop/frontend/package-lock.json`.

| Job | Runner | What it does |
| --- | --- | --- |
| `test` | `ubuntu-latest` | `go test ./...`, `go build ./...` |
| `cli` | `ubuntu-latest` × 6 | cross-builds each OS/arch with `CGO_ENABLED=0`, archives, uploads |
| `desktop-linux` | `ubuntu-24.04` | GTK3/WebKit2GTK 4.1 deps, `wails3` + `nfpm`, AppImage + tarball + `.deb`/`.rpm`/`.pkg.tar.zst` |
| `desktop-windows` | `windows-latest` | Go/Node/Wails/NSIS, `wails3 build`, zip exe, NSIS installer |
| `desktop-macos` | `ubuntu-latest` | Go/Node/Wails pure-Go universal `.app` (`.zip`) + ad-hoc signed `.dmg` |
| `release` | `ubuntu-latest` | on `v*` tags only: collects artifacts, writes `SHA256SUMS`, publishes the GitHub release |

Version stamping:

- CLI: git-describe value in `-ldflags -X main.version/main.commit`.
- Linux desktop packages: `PKG_VERSION`/`GOARCH`/`NFPM_STAGE_DIR` exported to `nfpm`.
- Windows: `desktop/build/windows/info.json` is rewritten in the runner.
- macOS: `CFBundleShortVersionString`/`CFBundleVersion` are rewritten in
  `Info.plist` before the app bundle is created.
- Source defaults stay at `0.1.0`; release builds can differ without editing
  tracked metadata.

PR builds never require signing secrets. Each desktop job resolves
`HAS_WINDOWS_CERT` / `HAS_MACOS_CERT` / `HAS_NOTARIZATION` from the secrets
context once and guards the signing steps with those flags, so a fork or a
contributor without secrets still gets unsigned artifacts instead of a failed
build.

### Required secrets (optional, never committed)

| Secret | Used for |
| --- | --- |
| `WINDOWS_CERTIFICATE` | base64-encoded Authenticode PFX |
| `WINDOWS_CERTIFICATE_PASSWORD` | PFX password |
| `MACOS_CERTIFICATE` | base64-encoded Developer ID Application `.p12` |
| `MACOS_CERTIFICATE_PASSWORD` | `.p12` password |
| `MACOS_SIGNING_IDENTITY` | e.g. `Developer ID Application: Name (TEAMID)` |
| `MACOS_KEYCHAIN_PASSWORD` | temporary keychain password in CI |
| `APPLE_ID` | notarization Apple ID |
| `APPLE_APP_PASSWORD` | app-specific password for notarization |
| `APPLE_TEAM_ID` | Apple Developer Team ID |

Store these in GitHub → Settings → Secrets and variables → Actions. Do not put
certificates, passwords, `.p12`/`.pfx` files, or notarization credentials in the
repository. `.gitignore` already excludes DBs, media, and auth material.

## Clean-VM test checklist

Do this on a fresh VM (no Go, no Node, no Wails, no dev libraries) before
calling a release good:

1. Download the artifact and check `sha256sum -c SHA256SUMS` (or
   `shasum -a 256 -c`).
2. **Linux**
   - `scripts/install-desktop.sh` (or `curl -fsSL https://raw.githubusercontent.com/crueber/audiliberate/main/scripts/install-desktop.sh | sh`) verifies `SHA256SUMS`, installs `~/.local/bin/audiliberate-desktop`, SVG/PNG icons, and `~/.local/share/applications/audiliberate.desktop` with an absolute `Exec=` path (appears in Walker `Super + Space`).
   - `sudo pacman -U audiliberate-desktop_<version>_linux_x86_64.pkg.tar.zst` (Arch/Omarchy), `sudo apt install ./audiliberate-desktop_<version>_linux_amd64.deb` (Debian/Ubuntu), or `sudo dnf install ./audiliberate-desktop_<version>_linux_x86_64.rpm` (Fedora) installs `/usr/bin/audiliberate-desktop`, icons, and launcher entry.
   - `chmod +x *.AppImage && ./*.AppImage` launches without FUSE.
   - Settings → register/import auth, run one short book, verify the `.m4b`.
3. **Windows 11**
   - Unzip and run `audiliberate.exe`; no console window.
   - Run the NSIS installer on a machine **without** WebView2 (or remove it);
     the bootstrapper installs the runtime, or fails clearly when offline.
   - Settings → register/import auth, run one book, verify.
   - Uninstall removes the app but leaves `%APPDATA%\audiliberate` user data.
4. **macOS 14+**
   - Unzip, move `audiliberate.app` to `/Applications`, launch.
   - Unsigned: confirm the documented Gatekeeper bypass. Signed: confirm no
     warning and `spctl --assess --type execute` accepts the app.
   - If notarized: `xcrun stapler validate audiliberate.app`.
   - Settings → register/import auth, run one book, verify.
5. Confirm the app writes only `~/.config/audiliberate/` and
   `~/.cache/audiliberate/` (Linux), `%APPDATA%\audiliberate` and
   `%LOCALAPPDATA%\audiliberate` (Windows), or
   `~/Library/Application Support/audiliberate` and
   `~/Library/Caches/audiliberate` (macOS), with the DB at mode `0600` on Unix.
6. Re-run an incremental sync and confirm completed books are skipped.
