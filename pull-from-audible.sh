#!/bin/bash

# ensure ~/.audible/ exists by copying from current dir if not present
dst="$HOME/.audible/"
mkdir -p "$HOME/.audible"
if [[ ! -f "$dst/config.toml" ]]; then
  cp ./config.toml "$dst"
fi
if [[ ! -f "$dst/audible.json" ]]; then
  cp ./audible.json "$dst"
fi

# Check if .latestpull file exists, if not create it and set the initial value to $YESTERDAY
if [ ! -f .latestpull ]; then
  YESTERDAY=$(date -v-1d +%Y-%m-%dT%H:%M:%SZ)
  echo "$YESTERDAY" > .latestpull
fi

if date -v+1d >/dev/null 2>&1; then
  # BSD date (macOS)
  TOMORROW=$(date -v+1d -u +%Y-%m-%dT%H:%M:%SZ)
else
  # GNU date (Linux)
  TOMORROW=$(date -u -d "tomorrow" +%Y-%m-%dT%H:%M:%SZ)
fi

DL_DIR=/home/crueber/downloads/audible
LAST_RUN=$(cat .latestpull)

mkdir -p "$DL_DIR"
echo "Last Run: $LAST_RUN"
echo "End Date: $TOMORROW"

./audible download \
 --start-date "$LAST_RUN" \
 --end-date "$TOMORROW" \
 --all \
 --timeout 60 \
 --aax-fallback \
 --ignore-podcasts \
 --cover \
 --cover-size 1215 \
 --chapter \
 --ignore-errors \
 --no-confirm \
 --output-dir "$DL_DIR" \
 --jobs 3

# Update the .latestpull file with tomorrow's date for next script run
cp -f .latestpull .latestpull.bak
echo "$TOMORROW" > .latestpull
