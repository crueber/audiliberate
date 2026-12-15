// Package decrypt turns an Audible AAX/AAXC file into a playable M4B in one
// streaming pass: parse only moov, decrypt each encrypted audio sample in
// bounded memory, rewrite the sample entry and brand, and stream out atomically.
package decrypt

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"audiliberate/internal/aax"
	"audiliberate/internal/mp4"
)

// Mode selects the key source.
type Mode string

const (
	AAX  Mode = "aax"
	AAXC Mode = "aaxc"
)

// Result is a structural summary of the output.
type Result struct {
	Mode       Mode
	AudioType  string
	Samples    int
	Chapters   int
	Duration   float64
	HasCover   bool
	OutputSize int64
	Brand      string
}

type bytePatch struct {
	off  int64
	data []byte
}

// File decrypts inPath to outPath in bounded memory.
//
// For AAX, activationBytes must be the 4-byte activation value and the file
// must contain an adrm box. For AAXC, key and iv must be the 16-byte voucher
// values.
func File(inPath, outPath string, mode Mode, activationBytes, key, iv []byte) (*Result, error) {
	inFile, err := os.Open(inPath)
	if err != nil {
		return nil, err
	}
	defer inFile.Close()

	fi, err := inFile.Stat()
	if err != nil {
		return nil, err
	}
	fileSize := fi.Size()

	topBoxes, err := mp4.ScanTopLevel(inFile, fileSize)
	if err != nil {
		return nil, err
	}
	var ftypBox, moovBox *mp4.TopLevelBox
	for i := range topBoxes {
		b := &topBoxes[i]
		if b.Type == "ftyp" && ftypBox == nil {
			ftypBox = b
		} else if b.Type == "moov" && moovBox == nil {
			moovBox = b
		}
	}
	if ftypBox == nil || moovBox == nil {
		return nil, fmt.Errorf("decrypt: not an MP4 (ftyp=%v moov=%v)", ftypBox != nil, moovBox != nil)
	}
	if ftypBox.Size < ftypBox.Header+4 {
		return nil, fmt.Errorf("decrypt: truncated ftyp box")
	}
	ftypData, err := mp4.ReadBox(inFile, *ftypBox, 64<<10)
	if err != nil {
		return nil, err
	}

	const maxMoovSize = 128 << 20
	moovData, err := mp4.ReadBox(inFile, *moovBox, maxMoovSize)
	if err != nil {
		return nil, err
	}
	moovBoxes, err := mp4.Parse(moovData)
	if err != nil {
		return nil, err
	}
	moov := mp4.Top(moovBoxes, "moov")
	if moov == nil {
		return nil, fmt.Errorf("decrypt: failed to parse moov")
	}

	audio := mp4.Track(moov, moovData, "soun")
	if audio == nil {
		return nil, fmt.Errorf("decrypt: no audio track")
	}
	stbl := audio.Find("stbl")
	stsd := audio.Find("stsd")
	if stbl == nil || stsd == nil {
		return nil, fmt.Errorf("decrypt: no stbl/stsd")
	}

	var entry, adrm, aabd *mp4.Box
	for _, b := range stsd.Children {
		switch b.Type {
		case "aavd", "mp4a", "enca", "ec-3", "ac-4", "ac-3", "opus", "flac", "alac":
			if entry == nil {
				entry = b
			}
		}
	}
	if entry == nil {
		return nil, fmt.Errorf("decrypt: no supported audio sample entry")
	}
	for _, b := range entry.Children {
		switch b.Type {
		case "adrm":
			adrm = b
		case "aabd":
			aabd = b
		}
	}

	samples, err := mp4.Samples(moovData, stbl)
	if err != nil {
		return nil, err
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("decrypt: no audio samples")
	}
	for _, s := range samples {
		if s.Offset < 0 || s.Size < 0 || s.Offset+s.Size > fileSize {
			return nil, fmt.Errorf("decrypt: sample out of range (offset=%d size=%d file=%d)", s.Offset, s.Size, fileSize)
		}
	}

	switch mode {
	case AAX:
		if adrm == nil {
			return nil, fmt.Errorf("decrypt: AAX file has no adrm box")
		}
		key, iv, err = aax.DeriveKeys(adrm.Payload(moovData), activationBytes)
		if err != nil {
			return nil, err
		}
	case AAXC:
		if len(key) != 16 || len(iv) != 16 {
			return nil, fmt.Errorf("decrypt: AAXC requires a 16-byte key and IV")
		}
	default:
		return nil, fmt.Errorf("decrypt: unknown mode %q", mode)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	targetType := targetAudioType(entry, moovData)
	brand := "M4B "
	patches := []bytePatch{{off: ftypBox.Offset + ftypBox.Header, data: []byte(brand)}}
	patches = append(patches, ftypBrandPatches(ftypBox, ftypData)...)
	if entry.Type != targetType {
		patches = append(patches, bytePatch{off: moovBox.Offset + entry.Offset + 4, data: []byte(targetType)})
	}
	if adrm != nil {
		patches = append(patches, bytePatch{off: moovBox.Offset + adrm.Offset + 4, data: []byte("free")})
	}
	if aabd != nil {
		patches = append(patches, bytePatch{off: moovBox.Offset + aabd.Offset + 4, data: []byte("free")})
	}

	sortedSamples := append([]mp4.Sample(nil), samples...)
	sort.Slice(sortedSamples, func(i, j int) bool {
		return sortedSamples[i].Offset < sortedSamples[j].Offset
	})
	for i := 1; i < len(sortedSamples); i++ {
		if sortedSamples[i-1].Offset+sortedSamples[i-1].Size > sortedSamples[i].Offset {
			return nil, fmt.Errorf("decrypt: overlapping audio samples")
		}
	}

	if err := streamDecrypt(inFile, fileSize, outPath, sortedSamples, block, iv, patches); err != nil {
		return nil, err
	}

	res := &Result{
		Mode:       mode,
		AudioType:  targetType,
		Samples:    len(samples),
		HasCover:   moov.Find("covr") != nil,
		OutputSize: fileSize,
		Brand:      brand,
	}
	if dur, err := mp4.Duration(moovData, moov.Find("mvhd")); err == nil {
		res.Duration = dur
	}
	if text := mp4.Track(moov, moovData, "text"); text != nil {
		if ch, err := mp4.Samples(moovData, text.Find("stbl")); err == nil {
			res.Chapters = len(ch)
		}
	}
	return res, nil
}

func targetAudioType(entry *mp4.Box, moovData []byte) string {
	if entry.Type != "aavd" && entry.Type != "enca" {
		return entry.Type
	}
	if frma := entry.Find("frma"); frma != nil {
		if p := frma.Payload(moovData); len(p) == 4 && isFourCC(p) {
			return string(p)
		}
	}
	if entry.Find("dec3") != nil {
		return "ec-3"
	}
	if entry.Find("dac4") != nil {
		return "ac-4"
	}
	return "mp4a"
}

func ftypBrandPatches(ftypBox *mp4.TopLevelBox, ftypData []byte) []bytePatch {
	hasM4B, hasM4A := false, false
	for off := ftypBox.Header + 8; off+4 <= ftypBox.Size; off += 4 {
		switch string(ftypData[off : off+4]) {
		case "M4B ":
			hasM4B = true
		case "M4A ":
			hasM4A = true
		}
	}
	var patches []bytePatch
	for off := ftypBox.Header + 8; off+4 <= ftypBox.Size; off += 4 {
		b := string(ftypData[off : off+4])
		if b != "aaxc" && b != "aax " && b != "aax\x00" {
			continue
		}
		rep := "isom"
		if !hasM4B {
			rep = "M4B "
			hasM4B = true
		} else if !hasM4A {
			rep = "M4A "
			hasM4A = true
		}
		patches = append(patches, bytePatch{off: ftypBox.Offset + off, data: []byte(rep)})
	}
	return patches
}

func isFourCC(b []byte) bool {
	if len(b) != 4 {
		return false
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

func streamDecrypt(inFile io.ReaderAt, fileSize int64, outPath string, samples []mp4.Sample, block cipher.Block, iv []byte, patches []bytePatch) error {
	outDir := filepath.Dir(outPath)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(outDir, ".audiliberate-decrypt-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func(e error) error {
		f.Close()
		_ = os.Remove(tmp)
		return e
	}
	if err := f.Chmod(0o644); err != nil {
		return cleanup(err)
	}

	w := bufio.NewWriterSize(f, 1<<20)
	copyBuf := make([]byte, 1<<20)
	var sampleBuf []byte

	writeSpan := func(start, end int64) error {
		for pos := start; pos < end; {
			chunk := end - pos
			if chunk > int64(len(copyBuf)) {
				chunk = int64(len(copyBuf))
			}
			buf := copyBuf[:chunk]
			if _, err := inFile.ReadAt(buf, pos); err != nil {
				return err
			}
			applyPatches(buf, pos, patches)
			if _, err := w.Write(buf); err != nil {
				return err
			}
			pos += chunk
		}
		return nil
	}

	var pos int64
	for _, s := range samples {
		if s.Offset > pos {
			if err := writeSpan(pos, s.Offset); err != nil {
				return cleanup(err)
			}
		}
		if s.Size > 0 {
			if int64(cap(sampleBuf)) < s.Size {
				sampleBuf = make([]byte, s.Size)
			}
			buf := sampleBuf[:s.Size]
			if _, err := inFile.ReadAt(buf, s.Offset); err != nil {
				return cleanup(err)
			}
			n := (s.Size / 16) * 16
			if n > 0 {
				cipher.NewCBCDecrypter(block, iv).CryptBlocks(buf[:n], buf[:n])
			}
			applyPatches(buf, s.Offset, patches)
			if _, err := w.Write(buf); err != nil {
				return cleanup(err)
			}
		}
		pos = s.Offset + s.Size
	}
	if pos < fileSize {
		if err := writeSpan(pos, fileSize); err != nil {
			return cleanup(err)
		}
	}

	if err := w.Flush(); err != nil {
		return cleanup(err)
	}
	if err := f.Sync(); err != nil {
		return cleanup(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, outPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func applyPatches(buf []byte, bufStart int64, patches []bytePatch) {
	bufEnd := bufStart + int64(len(buf))
	for _, p := range patches {
		pEnd := p.off + int64(len(p.data))
		if pEnd <= bufStart || p.off >= bufEnd {
			continue
		}
		start := p.off
		if start < bufStart {
			start = bufStart
		}
		end := pEnd
		if end > bufEnd {
			end = bufEnd
		}
		copy(buf[start-bufStart:end-bufStart], p.data[start-p.off:end-p.off])
	}
}
