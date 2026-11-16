# Multipart merge fallback — proven on real child AudioParts

This document records the hardened fallback path for Audible `MultiPartBook`s:
when the whole-book parent AAXC is unavailable, download the child AAX parts,
decrypt them, and merge them into **one** M4B with `internal/merge` (mp4ff).

Tested book: **`B01GW3N7IU` — *The Book of Enoch* (Robert Bagley III, narrated
by Steve Cook), 2 parts, 242 min** (Audible runtime). Parent AAXC and child
parts are both available for this title, which makes it a good A/B comparison.

## Result at a glance

| | |
|---|---|
| Output | `The Book of Enoch.m4b` (one file) |
| Size | 231,714,070 bytes |
| Container duration | 14595.599 s (243.26 min) |
| `mvhd` duration | 14595.512 s |
| Audio | AAC-LC 44.1 kHz stereo, 628,580 samples, 127 kbps |
| Chapters | 110 (text track + `chpl`) |
| Cover | yes (`covr`, 45,474-byte JPEG) |
| Brand | `M4B ` (`M4B / M4A / mp42 / isom`) |
| Full decode | `ffmpeg -v error -i out.m4b -f null -` → exit 0, no output |
| mp4ff decode | one `moov`, one `mdat`, tracks `[soun text]` |
| Parent AAXC reference | 14571.110 s (242.85 min), 109 chapters, 234,755,808 bytes |

Duration delta vs. the parent master is **+24.49 s (+0.17 %)**, well inside the
2 % tolerance; see [Caveats](#caveats) for the part-boundary explanation.

## What changed

Code (all inside the assigned area):

- `internal/pipeline/pipeline.go`: new `Config.ForceParts bool`. When set, a
  `MultiPartBook` skips `tryParent` and goes straight to `partItems` →
  `processMultipart`. It is deliberately **not** a CLI flag; it exists for
  diagnostics and tests.
- `internal/merge/merge.go`: the merged file now uses **one `mdat`** (audio
  samples followed by chapter text samples) instead of two. Multiple `mdat`
  boxes are legal ISOBMFF, but many demuxers — including `mp4ff`'s own
  `mp4.DecodeFile` — reject a file with more than one non-empty `mdat`. Chapter
  `co64` offsets are now based on the end of the audio payload inside the same
  box. The `mdat` size is resolved (possible 64-bit header) before offsets are
  computed.
- `cmd/mergetest/main.go`: now a small harness with three subcommands:

  ```text
  mergetest merge OUT part1.m4b [part2.m4b ...]   # merge already-decrypted parts
  mergetest parts -db DB -asin ASIN -library DIR -work DIR [flags]
  mergetest inspect FILE                          # mp4ff box tree
  ```

  `parts` sets `Config.ForceParts` and runs the real pipeline. `inspect` uses
  `github.com/Eyevinn/mp4ff/boxtree` and was used for the box-tree evidence
  below.
- `internal/merge/merge_test.go`: deterministic synthetic test (two tiny parts,
  one audio + one text track each) asserting one audio track, one text track,
  sample-count/byte continuity, chapter titles and starts, `chpl`, `covr`,
  custom ASIN atom, and no leftover `.tmp` file.

No schema change, no new dependency, no `go mod tidy`.

## Test setup

The live DB and library were not touched. Everything ran on copies under
`/tmp/opencode`:

```bash
cp ~/.config/audiliberate/audiliberate.db /tmp/opencode/merge-fallback.db
chmod 600 /tmp/opencode/merge-fallback.db

mkdir -p /tmp/opencode/merge-fallback-lib /tmp/opencode/merge-fallback-work
```

Confirm the parts in the copied DB:

```bash
go run ./cmd/audiliberate list -db /tmp/opencode/merge-fallback.db -parts -limit 1000 \
  | grep -A2 B01GW3N7IU
```

```text
B01GW3N7IU   MultiPartBook  aax=AAX_44_128   new      The Book of Enoch — Robert Bagley III
  01 B01GW3N7S0   aax=AAX_44_128   1h
  02 B01GW3N81G   aax=AAX_44_128   2h
```

Stored part rows after the run (`store.PartItems` / `sqlite3`):

| Part | ASIN | Runtime | Decrypted size |
|---|---|---|---|
| 1 | `B01GW3N7S0` | 87.6 min (5258.372 s) | 84,765,865 bytes |
| 2 | `B01GW3N81G` | 155.6 min (9337.140 s) | 150,456,396 bytes |

## Forced-parts run

`ForceParts` skips the parent AAXC; each part still goes through the normal
`best` mode, which tries AAXC first (404) and falls back to AAX:

```bash
go run ./cmd/mergetest parts \
  -db /tmp/opencode/merge-fallback.db \
  -asin B01GW3N7IU \
  -library /tmp/opencode/merge-fallback-lib \
  -work /tmp/opencode/merge-fallback-work \
  -keep
```

Exact log:

```text
2026/11/15 21:39:07 [1/1] The Book of Enoch (multipart)
2026/11/15 21:39:07   forced parts mode: skipping whole-book parent AAXC
2026/11/15 21:39:07   part 1/2: B01GW3N7S0
2026/11/15 21:39:08   aaxc failed: audible: POST /1.0/content/B01GW3N7S0/licenserequest: HTTP 404: {"message":"Audio Part asins are no longer supported."}
2026/11/15 21:39:08   part 2/2: B01GW3N81G
2026/11/15 21:39:08   aaxc failed: audible: POST /1.0/content/B01GW3N81G/licenserequest: HTTP 404: {"message":"Audio Part asins are no longer supported."}
2026/11/15 21:39:09   done: .../The Book of Enoch.m4b (merged, 243.3 min, 110 chapters, cover=true)
status=done mode=merged path=... bytes=231714070 duration=14595.5s chapters=110 cover=true error=""
```

The DB copy records the result and both parts:

```text
books: B01GW3N7IU  done  merged  231714070  14595.5s  110 chapters  has_cover=1
parts: B01GW3N7S0  #1  done  84765865
       B01GW3N81G  #2  done  150456396
```

Exactly one file exists in the test library:

```bash
find /tmp/opencode/merge-fallback-lib -type f
```

```text
231714070 /tmp/opencode/merge-fallback-lib/Robert Bagley III/The Book of Enoch/The Book of Enoch.m4b
```

## Verification

### `audiliberate verify`

```bash
go run ./cmd/audiliberate verify \
  -file "/tmp/opencode/merge-fallback-lib/Robert Bagley III/The Book of Enoch/The Book of Enoch.m4b"
```

```text
brand=M4B  duration=14595.5s samples=628580 chapters=110 cover=true bytes=231714070
```

### ffprobe

```bash
ffprobe -v error -show_entries format=duration,size,bit_rate -show_entries \
  stream=index,codec_type,codec_name,nb_frames:stream_disposition=attached_pic \
  -of json out.m4b
```

```json
{"format": {"duration": "14595.599093", "size": "231714070", "bit_rate": "127004"}}
stream 0: aac   audio, 628580 frames
stream 1: bin_data (text chapter track), 110 samples
stream 2: mjpeg, attached_pic=1  (cover)
```

### Tags

```text
title         The Book of Enoch
album         The Book of Enoch
artist        Robert Bagley III
album_artist  Robert Bagley III
composer      Steve Cook            (narrator)
NARRATOR      Steve Cook
SUBTITLE      From the Apocrypha and Pseudepigrapha of the Old Testament
PUBLISHER     Rb3 Solutions, LLC
description   In this text, you will hear the word of God ...
copyright     ©2016 Robert Bagley (P)2026 Robert Bagley
genre         Audiobook
date          2016-06-13
ASIN          B01GW3N7IU
SOURCE        Audible
cover         yes
```

`PARENT_ASIN` is omitted for a parent-ASIN output by design (`ParentASIN ==
ASIN`); `SERIES`/`SERIES_PART` are omitted because this title has no series in
the Audible metadata.

### Box tree

`mergetest inspect` (mp4ff boxtree), abbreviated:

```text
[ftyp] size=32
[moov] size=2583143
  [trak] size=2531696              # audio track
    [tkhd] ... [tref/chap -> track 2]
    [mdia] [mdhd 44100] [hdlr soun]
      [minf] [stbl] [stsd mp4a] [stts] [stsc] [stsz] [co64]
  [trak] size=2670                 # chapter text track
    [tkhd]
    [mdia] [mdhd 1000] [hdlr text]
      [minf] [stbl] [stsd text] [stts] [stsc] [stsz] [co64]
  [udta] size=48661
    [meta]
      [hdlr mdir]
      [ilst]
        [covr] size=45474
    [chpl] size=2089              # 110 Nero chapters
[mdat] size=229130895              # single mdat
```

`mp4.DecodeFile` (mp4ff) also decodes the result:

```text
moov ok: tracks=[soun text]
  soun timescale=44100 duration=643665920 samples=628580
  text timescale=1000  duration=14595510  samples=110
```

### Full decode

```bash
ffmpeg -v error -i out.m4b -f null -
```

Exit code 0, empty stderr (12.7 s wall clock). The same check on a single-part
retag of the parent AAXC (`mergetest merge out.m4b parent.m4b`) also exits 0 and
keeps 109 chapters / 627,529 samples, so the single-`mdat` change does not
regress the primary path.

## Deterministic unit test

```bash
go test ./internal/merge -run TestM4BMergesTwoParts -v
```

```text
=== RUN   TestM4BMergesTwoParts
--- PASS: TestM4BMergesTwoParts (0.00s)
PASS
```

The test builds two synthetic parts at runtime (100×16-byte and 60×24-byte
"audio" samples, 2 + 1 chapters, text track, `co64`), merges them through the
real `M4B`, then re-decodes the output with mp4ff and checks:

- exactly one `soun` track and one `text` track;
- 160 audio samples and 100×16 + 60×24 concatenated bytes, with part 2 starting
  at the expected byte;
- chapter titles/`chpl` count and chapter 2 start offset;
- `udta/meta/ilst` with `covr`, `©nam`, and the custom `----` ASIN atom;
- no `.tmp` file left behind.

## Caveats

1. **Child AudioPart AAXC is gone.** `licenserequest` for an `AudioPart` ASIN
   returns HTTP 404 *"Audio Part asins are no longer supported."* The child
   path is therefore always AAX (`aax_44_128` for this title), not AAXC.
2. **Part chapter labels are per-part.** The children's own chapter tracks are
   generic: part 1 is `Chapter 1..56`, part 2 restarts at `Chapter 1..54`
   (110 total). The merged file preserves the source titles, so numbering
   restarts at the seam. The parent AAXC has the publisher's full 109-chapter
   authoring (Opening Credits, Introduction, Chapter 1..105, Conclusion,
   About the Author, End Credits). Renumbering or replacing child titles would
   mean inventing metadata; the fallback deliberately does not.
3. **+24.4 s vs. the parent master.** Part 1's final ~20 s is audio that does
   not correlate with the parent AAXC at the same position, and part 2's first
   ~24 s matches the parent at 5233.98 s (cross-correlation ≈ 0.94). This is
   consistent with the publisher's part break (extra part-boundary audio in the
   daisy-chain parts) rather than duplicated/missing book content. The merge
   concatenates the parts exactly as delivered. Detecting/trimming overlap
   would require decoding AAC at runtime, which the project forbids (no new
   dependencies, no external decoders).
4. **Different bitrate/master is fine.** Parent AAXC is 128 kbps and so are
   these parts, but the pipeline never requires identical bytes or MD5 between
   the parent and merged output; only duration/structure are checked.
5. **`ForceParts` is test-only.** There is no `audiliberate` CLI flag for it
   (that file is owned elsewhere). Use `cmd/mergetest parts`; it requires a DB
   path and refuses to invent one.
6. **Disk use.** With `-keep`, the work dir keeps both `.aax` and decrypted
   `.m4b` files (~670 MB for this book). Normal runs delete the work dir after
   writing the output.
7. **mp4ff header note.** `mdat.Size()` must be called before `HeaderSize()`
   when the payload could exceed 4 GiB, so a 64-bit `mdat` header is accounted
   for in chunk offsets. The real test file is 231 MB (32-bit header).
