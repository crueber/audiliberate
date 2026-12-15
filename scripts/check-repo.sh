#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

required_files=(
  "README.md"
  "AGENTS.md"
  "CONTRIBUTING.md"
  "SECURITY.md"
  "LICENSE"
  "CODE_OF_CONDUCT.md"
  "CHANGELOG.md"
  "NOTICE"
  "Makefile"
  ".editorconfig"
  ".gitattributes"
  ".env.example"
  "docs/ARCHITECTURE.md"
  "docs/OPERATIONS.md"
  "docs/DECISIONS/0001-architecture-and-auth.md"
  "docs/DECISIONS/0002-brand.md"
  ".github/CODEOWNERS"
  ".github/dependabot.yml"
  ".github/PULL_REQUEST_TEMPLATE.md"
  ".github/ISSUE_TEMPLATE/bug.yml"
  ".github/ISSUE_TEMPLATE/feature.yml"
)

for f in "${required_files[@]}"; do
  [ -s "$f" ] || fail "missing or empty required file: $f"
done

grep -Fq "MIT License" LICENSE || fail "LICENSE missing 'MIT License'"
grep -Fq "Christopher Rueber" LICENSE || fail "LICENSE missing 'Christopher Rueber'"

[ ! -e AGENT.md ] || fail "duplicate AGENT.md must not exist (use AGENTS.md)"

[ -s assets/brand/icon.svg ] || fail "missing or empty assets/brand/icon.svg"
[ -s assets/social/card.svg ] || fail "missing or empty assets/social/card.svg"
[ -s assets/social/card.png ] || fail "missing or empty assets/social/card.png"

for lock in go.sum desktop/go.sum desktop/frontend/package-lock.json; do
  [ -s "$lock" ] || fail "missing or empty lockfile: $lock"
done

required_headings=(
  "## Commands"
  "## Invariants"
  "## Working rules"
  "## Stop conditions"
  "## Definition of done"
  "## Report format"
)

for h in "${required_headings[@]}"; do
  grep -Eq "^${h}([[:space:]]|$)" AGENTS.md || fail "AGENTS.md missing required heading: $h"
done

check_workflow_jobs() {
  local wf="$1"
  grep -Eq '^jobs:[[:space:]]*(#.*)?$' "$wf" || fail "$wf missing top-level 'jobs:'"

  awk -v wf="$wf" '
    function check_job() {
      if (job != "") {
        if (!has_runs_on) {
          printf "FAIL: %s job '\''%s'\'' missing runs-on:\n", wf, job > "/dev/stderr"
          err = 1
        }
        if (!has_timeout) {
          printf "FAIL: %s job '\''%s'\'' missing timeout-minutes:\n", wf, job > "/dev/stderr"
          err = 1
        }
        if (!has_steps) {
          printf "FAIL: %s job '\''%s'\'' missing steps:\n", wf, job > "/dev/stderr"
          err = 1
        }
      }
    }
    BEGIN { in_jobs = 0; job = ""; job_count = 0; err = 0 }
    /^[[:space:]]*(#.*)?$/ { next }
    /^jobs:[[:space:]]*(#.*)?$/ { in_jobs = 1; next }
    in_jobs && /^[a-zA-Z0-9_.-]+:/ { check_job(); in_jobs = 0; job = ""; next }
    in_jobs && /^  [a-zA-Z0-9_.-]+:[[:space:]]*(#.*)?$/ {
      check_job()
      job = $1
      sub(/:.*/, "", job)
      job_count++
      has_runs_on = 0
      has_timeout = 0
      has_steps = 0
      next
    }
    in_jobs && job != "" && /^    runs-on:/ { has_runs_on = 1 }
    in_jobs && job != "" && /^    timeout-minutes:/ { has_timeout = 1 }
    in_jobs && job != "" && /^    steps:/ { has_steps = 1 }
    END {
      check_job()
      if (job_count == 0) {
        printf "FAIL: %s defines no jobs under jobs:\n", wf > "/dev/stderr"
        err = 1
      }
      exit err
    }
  ' "$wf" || exit 1
}

shopt -s nullglob
github_wfs=(.github/workflows/*.yml)
forgejo_wfs=(.forgejo/workflows/*.yml)
shopt -u nullglob

[ ${#github_wfs[@]} -gt 0 ] || fail "no workflow files found in .github/workflows/"

for wf in "${github_wfs[@]}" "${forgejo_wfs[@]}"; do
  [ -s "$wf" ] || fail "empty workflow file: $wf"
  check_workflow_jobs "$wf"
done

for wf in "${github_wfs[@]}"; do
  while IFS= read -r line; do
    ref="${line#*uses:}"
    ref="${ref%%#*}"
    ref="$(printf '%s' "$ref" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//' -e 's/^["'\'']//' -e 's/["'\'']$//')"
    if ! [[ "$ref" =~ @[0-9a-f]{40}$ ]]; then
      fail "$wf has unpinned action reference: $ref"
    fi
  done < <(grep -E '^[[:space:]]*(-[[:space:]]*)?uses:[[:space:]]*' "$wf" || true)
done

secret_regex='(ghp_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|-----BEGIN (RSA |EC |OPENSSH )?PRIVATE KEY-----)'

scan_files=()
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  while IFS= read -r f; do
    scan_files+=("$f")
  done < <(git ls-files)
else
  while IFS= read -r f; do
    scan_files+=("${f#./}")
  done < <(find . -maxdepth 4 -type f -not -path './.git/*' -not -path './desktop/frontend/node_modules/*')
fi

for f in "${scan_files[@]}"; do
  [ -f "$f" ] || continue
  case "$f" in
    scripts/check-repo.sh|scripts/check-product.sh|*_test.go) continue ;;
  esac
  if grep -IEq "$secret_regex" "$f" 2>/dev/null; then
    fail "potential secret pattern found in $f"
  fi
done

echo "repo-check: OK"
