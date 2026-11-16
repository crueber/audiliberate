#!/bin/bash

TRASH=/home/crueber/downloads/audible-trash
DL_DIR=/home/crueber/downloads/audible
AB_DIR=/mnt/media/audio/audiobooks/library
# /mnt/external/sync/audiobook

mkdir -p "$TRASH"
# Convert from Audible Proprietary Format to M4B
bash AAXtoMP3/AAXtoMP3 "$@" -e:m4b --target_dir "$AB_DIR" --complete_dir "$TRASH" "$DL_DIR"/*aax
bash AAXtoMP3/AAXtoMP3 "$@" -e:m4b --target_dir "$AB_DIR" --complete_dir "$TRASH" "$DL_DIR"/*aaxc
