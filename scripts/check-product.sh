#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

[ -s PRODUCT-CHECKLIST.md ] || fail "missing or empty PRODUCT-CHECKLIST.md"
if grep -Eq '(^|[^A-Za-z0-9_])TODO([^A-Za-z0-9_]|$)' PRODUCT-CHECKLIST.md; then
  fail "PRODUCT-CHECKLIST.md still contains TODO"
fi

pages_files=(
  "docs/index.html"
  "docs/404.html"
  "docs/robots.txt"
  "docs/sitemap.xml"
  "docs/site.webmanifest"
  "docs/favicon.svg"
  "docs/favicon.ico"
  "docs/apple-touch-icon.png"
  "docs/assets/icon.png"
  "docs/assets/icon-512.png"
  "docs/assets/social-preview.png"
  "assets/social/card.png"
)

for f in "${pages_files[@]}"; do
  [ -s "$f" ] || fail "missing or empty Pages/social file: $f"
done

check_max_bytes() {
  local file="$1"
  local limit="$2"
  local size
  size="$(wc -c < "$file" | tr -d '[:space:]')"
  if [ "$size" -gt "$limit" ]; then
    fail "$file exceeds byte budget ($size > $limit bytes)"
  fi
}

check_max_bytes "docs/assets/social-preview.png" 307200
check_max_bytes "assets/social/card.png" 307200
check_max_bytes "docs/assets/icon.png" 102400

title="$(tr '\r\n' '  ' < docs/index.html | sed -n 's/.*<title[^>]*>\([^<]*\)<\/title>.*/\1/p' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')"
[ -n "$title" ] || fail "docs/index.html missing <title>"
if [ "${#title}" -gt 60 ]; then
  fail "docs/index.html <title> exceeds 60 chars (${#title}): $title"
fi

required_index_tokens=(
  '<link rel="canonical"'
  'og:url'
  'og:title'
  'og:description'
  'og:image'
  'og:image:width'
  'og:image:height'
  'og:image:alt'
  'twitter:card'
  'twitter:title'
  'twitter:description'
  'twitter:image'
  'site.webmanifest'
  'apple-touch-icon'
  'favicon.ico'
  'favicon.svg'
)

for tok in "${required_index_tokens[@]}"; do
  grep -Fq "$tok" docs/index.html || fail "docs/index.html missing required metadata token: $tok"
done

grep -Fq "noindex" docs/404.html || fail "docs/404.html missing noindex"

check_html_tags() {
  local html="$1"
  local dir
  dir="$(dirname "$html")"

  # Extract each <tag ...> onto one line and inspect <img> and <link rel="stylesheet">
  local tags
  tags="$(tr '\r\n' '  ' < "$html" | awk '{ gsub(/</, "\n<"); print }')"

  while IFS= read -r tag; do
    case "$tag" in
      \<img[[:space:]]*|\<IMG[[:space:]]*)
        if ! printf '%s' "$tag" | grep -Eiq '[[:space:]]alt[[:space:]]*='; then
          fail "$html has <img> tag without alt=: $tag"
        fi
        src="$(printf '%s' "$tag" | sed -n -E 's/.*[[:space:]]src[[:space:]]*=[[:space:]]*["'\'']([^"'\'']+)["'\''].*/\1/p')"
        if [ -n "$src" ]; then
          case "$src" in
            http://*|https://*|//*|data:*) ;;
            /*)
              clean="${src%%\?*}"
              clean="${clean%%#*}"
              rel="${clean#/}"
              [ -s "docs/$rel" ] || [ -s "$dir/$rel" ] || fail "$html references missing image: $src"
              ;;
            *)
              clean="${src%%\?*}"
              clean="${clean%%#*}"
              clean="${clean#./}"
              [ -s "$dir/$clean" ] || fail "$html references missing local image: $src (checked $dir/$clean)"
              ;;
          esac
        fi
        ;;
      \<link[[:space:]]*|\<LINK[[:space:]]*)
        if printf '%s' "$tag" | grep -Eiq 'rel[[:space:]]*=[[:space:]]*["'\'']stylesheet["'\'']'; then
          href="$(printf '%s' "$tag" | sed -n -E 's/.*[[:space:]]href[[:space:]]*=[[:space:]]*["'\'']([^"'\'']+)["'\''].*/\1/p')"
          if [ -n "$href" ]; then
            case "$href" in
              http://*|https://*|//*|data:*) ;;
              /*)
                clean="${href%%\?*}"
                clean="${clean%%#*}"
                rel="${clean#/}"
                [ -s "docs/$rel" ] || [ -s "$dir/$rel" ] || fail "$html references missing stylesheet: $href"
                ;;
              *)
                clean="${href%%\?*}"
                clean="${clean%%#*}"
                clean="${clean#./}"
                [ -s "$dir/$clean" ] || fail "$html references missing local stylesheet: $href (checked $dir/$clean)"
                ;;
            esac
          fi
        fi
        ;;
    esac
  done <<< "$tags"
}

check_html_tags "docs/index.html"
check_html_tags "docs/404.html"

secret_regex='(ghp_|github_pat_|AKIA[0-9A-Z]{16}|BEGIN .*PRIVATE KEY)'
for dir in docs desktop/frontend/src; do
  if [ -d "$dir" ]; then
    if grep -rnIE "$secret_regex" "$dir" >/dev/null 2>&1; then
      fail "potential hardcoded secret pattern found under $dir"
    fi
  fi
done

echo "product-check: OK"
