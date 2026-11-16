# Forgejo CI and publishing to GitHub

Audiliberate is developed on Forgejo. Data flows one way: Forgejo is the source
of truth and the manual publish workflow pushes a squashed tree and a tag to
GitHub. Nothing on GitHub ever writes back to Forgejo.

| | Forgejo | GitHub |
| --- | --- | --- |
| Role | source of truth, CLI releases | mirror, desktop releases |
| CI | `.forgejo/workflows/ci.yml` — vet, tests, build, six-target CLI cross-build, release | `.github/workflows/build.yml` — CLI matrix, desktop Linux/Windows/macOS, release assets |
| Triggers | push to `main`, PR, `v*` tags | push to `main`/`master`, PR, `v*` tags, manual |
| Publishes releases | yes, on `v*` tags: the six CLI archives | yes, on `v*` tags: CLI + desktop apps |

Every `v*` tag ends up on both hosts, but the asset lists differ because the
build machines differ: the Forgejo container can only build the headless CLI,
while the GitHub runners also have GTK/WebKit, NSIS and Xcode for the desktop
app. So the Forgejo release is the CLI, the GitHub release is the same CLI plus
the Linux, Windows and macOS desktop packages, and neither release claims
anything about the other host's assets.

## Forgejo CI (`ci.yml`)

Runs in a `docker` runner job inside `golang:1.27` (pinned by digest). There are
no JavaScript actions: the job image has no node, so the source is fetched by
the workflow-level `CHECKOUT` shell snippet using plain `git` and the token
Forgejo supplies (`secrets.GITHUB_TOKEN`). Every step is a Go or shell command.

| Job | Needs | What it does |
| --- | --- | --- |
| `test` | — | `go vet ./...`, `go test ./... -count=1`, `go build ./...` |
| `cli-cross` | `test` | `CGO_ENABLED=0` builds of `./cmd/audiliberate` for linux/darwin/windows × amd64/arm64 |
| `release` | `test` | on a `v*` tag only: packages the six CLI archives and attaches them to the Forgejo release |

`go build ./...` covers the CLI and every `internal/` package. The Wails app in
`desktop/` is a separate Go module and is **not** built here: it links GTK +
WebKit on Linux, WebView2/NSIS on Windows, and AppKit on macOS, so no single
container can build it. Those binaries are built on the GitHub runners that
install the toolchains, and never travel back to Forgejo.

The `release` job runs `scripts/packaging/build-cli.sh` with `VERSION` set to
the tag and uploads `dist/cli/*.tar.gz`, `dist/cli/*.zip`, the uncompressed
binaries in `dist/cli/raw/` and `SHA256SUMS` (13 assets) through the Forgejo
API. The job is idempotent: it deletes any release already using that tag and
creates a fresh one, so re-pushing a tag never leaves stale assets behind. It
also fails if fewer than 13 assets were uploaded.

To publish a release by pushing a tag straight to this repository:

```bash
git tag -a v0.1.0 -m "Release v0.1.0"
git push origin refs/tags/v0.1.0
```

That release is complete on its own (CLI only). Running the normal flow below
adds the desktop apps to it.

## One-way publishing

There is no GitHub → Forgejo step and no Forgejo credential stored on GitHub.
The publish workflow is the only writer to GitHub; the Forgejo repository is
never written to by anyone but its own maintainers and CI.

Both hosts end up with the same tag, because the publish workflow computes the
version once and pushes it to GitHub and to Forgejo. Their asset lists differ
only in what each build farm can produce — CLI on both, desktop packages on
GitHub — and each release's notes describe its own contents.

## Publish workflow (`publish-github.yml`)

Forgejo → **Actions** → **publish to github** → **Run workflow**.

| Input | Type | Meaning |
| --- | --- | --- |
| `bump` | choice `patch`/`minor`/`major`/`none` | which part of the highest `vX.Y.Z` goes up; lower parts reset |
| `tag` | string, optional | exact tag to publish when `bump` is `none` (e.g. `v0.1.0`) |
| `repo` | string | target GitHub repo, default `crueber/audiliberate` |

The version is computed from the highest `vX.Y.Z` tag on **both** this
repository and the GitHub target, then the chosen bump is applied (`none`
uses the typed tag verbatim). With no tag anywhere, the first bump produces
`v0.0.1`.

The workflow checks out the full history (`actions/checkout@v4` with
`fetch-depth: 0` and tags), then runs:

```bash
./scripts/publish-to-github.sh --repo "$TARGET" --version "$VERSION" --apply
```

It then tags the same version on this repository and pushes the tag, which
starts the `release` job in `ci.yml`. One button therefore produces both
releases: GitHub builds the desktop apps and the CLI and publishes the GitHub
release, while Forgejo publishes its own CLI release for the same tag.

### Required secret

Store this under Forgejo → repository settings → Actions → Secrets:

| Secret | Value |
| --- | --- |
| `PUBLISH_GITHUB_TOKEN` | GitHub PAT with `repo` **and** `workflow` on the target repository |

`workflow` is required because the publish commit contains
`.github/workflows/build.yml`. The token is read from the environment by the
script and handed to `git` through `GIT_ASKPASS`; it is never placed on a
command line or written into the published tree.

## The publish script

`scripts/publish-to-github.sh` is safe to run locally in plan mode:

```bash
# plan only - prints the commit it would create, pushes nothing
./scripts/publish-to-github.sh --repo crueber/audiliberate --version v0.1.0

# the real thing
GITHUB_TOKEN=... ./scripts/publish-to-github.sh --repo crueber/audiliberate --version v0.1.0 --apply
```

Plan mode exports the tree and builds the squash commit in a temporary
directory, then exits before any push. It still reads the published history
(`git clone` of the target's `main`) so it can list the commits being squashed
and find the previous `Source-Commit`; that read is the only network access in
plan mode.

The script must run from a git checkout (`git archive HEAD` is what gets
published), so commit or stash first. A dirty tree is refused unless
`--allow-dirty` is passed.

### What the published tree contains

Kept:

- the Go source (`cmd/`, `internal/`), `desktop/`, `scripts/packaging/`
- `.github/workflows/build.yml`, the GitHub release pipeline (tag trigger and
  `softprops/action-gh-release`)
- the docs, including this file

Removed:

- `.forgejo/` — Forgejo is development only
- `docs/plans/` — internal planning notes
- `scripts/publish-to-github.sh` — the publishing tool itself
- any `scripts/publish/` templates, if they are ever added

Rewritten so no private-host reference survives (the script's header lists the
exact patterns):

| From | To |
| --- | --- |
| developer checkout paths under the private host | `~/dev/` |
| private clone URLs (ssh, non-standard port) | `https://github.com/` |
| private host URLs and package homepages | `github.com/<owner>/<repo>` |
| any bare private host | `github.com` |
| `us.<private>.audiliberate` bundle/product identifiers | `us.<owner>.audiliberate` |
| private-domain `noreply@` address | `noreply@users.noreply.github.com` |

The script refuses to publish (exit 4) if any private-host reference remains,
if `.github/workflows/build.yml` is missing, or if a removed path is still
present.

### One squash commit per publish

The published repository is a distribution channel, not a development repo.
Each publish produces exactly one commit on top of GitHub `main`, listing the
development commits since the previous publish and ending with a trailer:

```
Source-Commit: <full sha> (<branch>)
```

The next publish reads that trailer to know where to start. Work in progress,
reverts and scratch commits stay on Forgejo. The branch push is a normal
fast-forward, never a force. If nothing changed since the last publish, no
commit is created and only a new tag is pushed.

### Push order matters

The branch is pushed first, then the tag, in two separate pushes. GitHub
registers `.github/workflows/` from the default branch, so a tag arriving in
the same push as a first-publish branch fires the tag event before the
workflow exists: the tag lands, nothing runs, and the release is silently
empty. The tag push also deletes the tag first, so a re-published version is a
fresh *created* event and its release job runs again instead of inheriting the
old assets.

### Exit codes

| Code | Meaning |
| --- | --- |
| 0 | planned or published |
| 2 | usage error (bad arguments, not a git checkout) |
| 3 | working tree is dirty |
| 4 | transform failed (private-host gate, missing workflow, leftover path) |
| 5 | push failed |

## Release flow end to end

1. Forgejo CI is green on `main`.
2. Run **publish to github** with a bump (or an exact tag).
3. The script squashes the tree to GitHub `main`, then pushes the tag.
4. The workflow tags the same version here and pushes it.
5. GitHub Actions runs `.github/workflows/build.yml` for the `v*` tag: CLI
   archives for six targets, Linux/Windows/macOS desktop packages, a
   `SHA256SUMS` manifest, and the GitHub release.
6. Forgejo CI runs the `release` job for the same tag: six CLI archives, the
   raw binaries and `SHA256SUMS` on the Forgejo release.
7. Signing and notarization only run when the corresponding GitHub secrets
   exist; see `docs/PACKAGING.md`.

Steps 3 and 4 are the only writes to GitHub; nothing is pushed back to
Forgejo.

## Troubleshooting

- **"working tree is dirty"** — commit or stash. The published tree is
  `git archive HEAD`; uncommitted work would be silently dropped otherwise.
- **"these files still reference the private estate"** — a new file carries a
  host, address or bundle identifier the rewrite table does not cover. Add a
  rule to `scripts/publish-to-github.sh` rather than editing the published copy.
- **"PUBLISH_GITHUB_TOKEN is not set"** — add the secret to the Forgejo
  repository; the workflow checks before touching the tree.
- **"push failed"** — someone pushed to GitHub `main` while the workflow ran.
  Re-run the publish; it rebuilds the squash commit from the current tree.
- **A tag exists but no release appeared** — check that the tag was pushed
  after the branch (the script does this) and that GitHub Actions ran for the
  tag; the Forgejo workflow does not run it.
- **A Forgejo tag exists but no Forgejo release appeared** — the `release` job
  ran before the tag reached Forgejo, or its asset upload failed. Re-push the
  tag (`git push origin --delete refs/tags/vX.Y.Z && git push origin vX.Y.Z`)
  or run the job again; an existing release for the tag is replaced.
- **The two releases differ** — expected in one direction: the GitHub release
  adds the desktop packages, which this container cannot build. The tag and the
  CLI archives are the same on both.
