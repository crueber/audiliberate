# Contributing to Audiliberate

Thank you for contributing! All contributors are expected to follow [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md), review [SECURITY.md](SECURITY.md) for sensitive issues, and check [AGENTS.md](AGENTS.md) for non-negotiable architectural decisions.

## Getting Started

1. Clone the repository and enter the workspace:
   ```bash
   git clone https://github.com/crueber/audiliberate.git
   cd audiliberate
   ```
2. Verify your Go toolchain (`go.mod`) and optional Node/Wails v3 tooling if working on `desktop/`.

## Local Safety Rules

- **Never test against your real database or library.** Do not point development runs or tests at `~/.config/audiliberate/audiliberate.db` (Linux), `~/Library/Application Support/audiliberate/audiliberate.db` (macOS), or `%AppData%\audiliberate\audiliberate.db` (Windows). Use temporary directories (`t.TempDir()` in tests, or `/tmp/...` for manual runs).
- **Never commit secrets, databases, or media.** `.gitignore` excludes `.env`, `.audible/`, `.authcode`, `*.db`, and audio files (`*.aax`, `*.aaxc`, `*.m4b`, `*.m4a`, `*.mp3`). Keep synthetic test fixtures minimal and self-contained (such as `cmd/mkaaxc`).

## Verification & Testing

Run the full repository gate before opening a pull request:

```bash
make check
```

`make check` runs `fmt-check`, `lint`, `test`, `repo-check`, and `product-check`.

For desktop module tests directly inside `desktop/`:

```bash
# macOS / Windows
cd desktop && CGO_ENABLED=0 go test -tags purego -count=1 ./...

# Linux (WebKit2GTK 4.1)
cd desktop && CGO_ENABLED=0 go test -tags purego,gtk3 -count=1 ./...
```

## Commit Style

- Write focused, vertical-slice commits where each commit builds and passes tests.
- Use clear, changelog-style commit subjects (imperative or past-action summary, e.g., `Add ...`, `Fix ...`, `Document ...`).
- Do not include `WIP`, `fixup!`, or AI/author attribution trailers in commit messages.

## Pull Request Expectations

- Keep PRs scoped to a single feature, fix, or documentation update.
- Ensure `make check` and the relevant `desktop/` tests pass after your final edit.
- Update documentation or ADRs in `docs/DECISIONS/` when changing architecture, security boundaries, or build behavior.
- Fill out `.github/PULL_REQUEST_TEMPLATE.md` completely.
