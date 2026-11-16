#!/bin/bash

dst="$HOME/.audible/"
mkdir -p "$HOME/.audible"
if [[ ! -f "$dst/config.toml" ]]; then
  cp ./config.toml "$dst"
fi
if [[ ! -f "$dst/audible.json" ]]; then
  cp ./audible.json "$dst"
fi

DL_DIR=/home/crueber/downloads/audible

audible download \
 --timeout 60 \
 --aax-fallback \
 --ignore-podcasts \
 --cover \
 --cover-size 1215 \
 --chapter \
 --ignore-errors \
 --no-confirm \
 --output-dir "$DL_DIR" \
 --jobs 3 \
 "$@"
