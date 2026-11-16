#!/bin/bash

TRASH=/home/crueber/downloads/audible-trash
DL_DIR=/home/crueber/downloads/audible

rm -rf $DL_DIR/*
rm -rf $TRASH/*

# Move files to done folder
#mv "$DL_DIR"/*voucher "$TRASH" 2>/dev/null || true
#mv "$DL_DIR"/*json "$TRASH" 2>/dev/null || true  
#mv "$DL_DIR"/*jpg "$TRASH" 2>/dev/null || true
