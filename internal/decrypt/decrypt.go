// Package decrypt turns an Audible AAX/AAXC file into a playable M4B in one
// pass: parse the MP4 sample tables, decrypt each AAC sample, rewrite the
// sample entry, and set the M4B brand.
package decrypt

import (
	"fmt"
	"os"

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

// File decrypts inPath to outPath.
//
// For AAX, activationBytes must be the 4-byte activation value and the file
// must contain an adrm box. For AAXC, key and iv must be the 16-byte voucher
// values and the file must have the aaxc brand.
func File(inPath, outPath string, mode Mode, activationBytes, key, iv []byte) (*Result, error) {
	data, err := os.ReadFile(inPath)
	if err != nil {
		return nil, err
	}
	boxes, err := mp4.Parse(data)
	if err != nil {
		return nil, err
	}
	ftyp := mp4.Top(boxes, "ftyp")
	moov := mp4.Top(boxes, "moov")
	if ftyp == nil || moov == nil {
		return nil, fmt.Errorf("decrypt: not an MP4 (ftyp=%v moov=%v)", ftyp != nil, moov != nil)
	}
	audio := mp4.Track(moov, data, "soun")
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
		case "aavd", "mp4a", "enca":
			entry = b
		}
	}
	if entry == nil {
		return nil, fmt.Errorf("decrypt: no audio sample entry")
	}
	for _, b := range entry.Children {
		switch b.Type {
		case "adrm":
			adrm = b
		case "aabd":
			aabd = b
		}
	}

	samples, err := mp4.Samples(data, stbl)
	if err != nil {
		return nil, err
	}
	if len(samples) == 0 {
		return nil, fmt.Errorf("decrypt: no audio samples")
	}

	switch mode {
	case AAX:
		if adrm == nil {
			return nil, fmt.Errorf("decrypt: AAX file has no adrm box")
		}
		key, iv, err = aax.DeriveKeys(adrm.Payload(data), activationBytes)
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
	if err := aax.DecryptSamples(samples, data, key, iv); err != nil {
		return nil, err
	}

	brand := "M4B "
	copy(data[ftyp.Offset+8:ftyp.Offset+12], []byte(brand))
	if entry.Type != "mp4a" {
		copy(data[entry.Offset+4:entry.Offset+8], []byte("mp4a"))
	}
	if adrm != nil {
		copy(data[adrm.Offset+4:adrm.Offset+8], []byte("free"))
	}
	if aabd != nil {
		copy(data[aabd.Offset+4:aabd.Offset+8], []byte("free"))
	}

	if err := os.WriteFile(outPath, data, 0o644); err != nil {
		return nil, err
	}

	res := &Result{
		Mode:       mode,
		AudioType:  "mp4a",
		Samples:    len(samples),
		Chapters:   0,
		HasCover:   moov.Find("covr") != nil,
		OutputSize: int64(len(data)),
		Brand:      brand,
	}
	if dur, err := mp4.Duration(data, moov.Find("mvhd")); err == nil {
		res.Duration = dur
	}
	if text := mp4.Track(moov, data, "text"); text != nil {
		if ch, err := mp4.Samples(data, text.Find("stbl")); err == nil {
			res.Chapters = len(ch)
		}
	}
	return res, nil
}
