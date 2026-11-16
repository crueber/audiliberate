# Packaging and releases

Audiliberate ships two things:

- **`audiliberate`** — the headless sync/download/decrypt/merge CLI. Pure Go,
  builds with `CGO_ENABLED=0` for all six OS/arch combinations.
- **`audiliberate.app` / `.exe` / Linux desktop app** — the Wails v3 GUI. It links
  the platform webview, so each OS is built and packaged on its own runner.

Nothing here needs Docker to *use*. Docker is only an optional way to
cross-compile the desktop binary from the wrong host; it cannot produce a
signed Windows installer, a signed/notarized macOS app, or a DMG.

## Artifact matrix

| Platform | CLI | Desktop |
| --- | --- | --- |
| Linux amd64/arm64 | `.tar.gz` | `.tar.gz`, `.deb`, optional `.AppImage` |
| Windows amd64/arm64 | `.zip` | `.zip` (exe), NSIS `-installer.exe` |
| macOS amd64/arm64 | `.tar.gz` | `.zip` containing `.app`, optional `.dmg` |

Release archives are named:

```
audiliberate_<version>_<os>_<arch>.tar.gz             # CLI, linux/darwin
audiliberate_<version>_windows_<arch>.zip             # CLI
audiliberate-desktop_<version>_linux_<arch>.tar.gz    # desktop bundle
audiliberate_<version>_<arch>.deb                     # desktop DEB
audiliberate-desktop_<version>_linux_<arch>.AppImage  # desktop, best effort
audiliberate-desktop_<version>_windows_amd64.zip      # desktop exe
audiliberate-desktop_<version>_windows_amd64_installer.exe
audiliberate-desktop_<version>_macos_arm64.zip        # contains audiliberate.app
audiliberate-desktop_<version>_macos_arm64.dmg        # CI, best effort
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
ldflags (`main.version`, `main.commit`, `main.date`). The CLI does not yet
declare those variables; the flags become live as soon as it does. VCS
metadata is still inspectable with `go version -m bin/audiliberate`.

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

### Package locally

```bash
scripts/packaging/build-desktop.sh              # tar.gz + DEB
MAKE_APPIMAGE=1 scripts/packaging/build-desktop.sh
TAGS= scripts/packaging/build-desktop.sh        # GTK4 build
```

Outputs are in `dist/desktop/`. The tar.gz contains the binary, a `.desktop`
file, a 1024×1024 icon, `README.md`, and this document.

`wails3 task linux:create:appimage` downloads `linuxdeploy` on first use and
executes it with `--appimage-extract-and-run`, so FUSE is not required in CI.
AppImage creation is treated as best effort.

**DMG creation is macOS-only.** Wails' `darwin:create:dmg` task is tagged
`platforms: [darwin]`, and the tool needs `hdiutil`/Finder. Do not expect a
usable DMG from a Linux build.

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
| `desktop-linux` | `ubuntu-24.04` | GTK3/WebKit2GTK 4.1 deps, `wails3 build -tags gtk3`, tar.gz + DEB + AppImage |
| `desktop-windows` | `windows-latest` | Go/Node/Wails/NSIS, `wails3 build`, zip exe, NSIS installer |
| `desktop-macos` | `macos-14` | Go/Node/Wails, `.app`, zip, optional DMG/sign/notarize |
| `release` | `ubuntu-latest` | on `v*` tags only: collects artifacts, writes `SHA256SUMS`, publishes the GitHub release |

Version stamping:

- CLI: git-describe value in `-ldflags -X main.version/main.commit`.
- Linux DEB: `VERSION`/`GOARCH` exported to nfpm.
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
   - `tar xzf ... && ./audiliberate-desktop_*/audiliberate` starts the GUI and shows
     no terminal output.
   - `sudo apt install ./audiliberate_<version>_amd64.deb` resolves GTK3/
     WebKit2GTK deps; launch from the app menu; `audiliberate` is on `PATH`.
   - If present, `chmod +x *.AppImage && ./*.AppImage` launches without FUSE.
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
