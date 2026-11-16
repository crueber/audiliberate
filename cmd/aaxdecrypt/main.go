// Command aaxdecrypt is the M0 spike: decrypt an Audible AAX file in place
// and turn it into a playable M4B container without ffmpeg.
package main

import (
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"audiliberate/internal/aax"
	"audiliberate/internal/mp4"
)

func main() {
	in := flag.String("in", "", "input .aax file")
	out := flag.String("out", "", "output .m4b file")
	abHex := flag.String("ab", "", "activation bytes as 8 hex chars")
	abFile := flag.String("ab-file", "", "file containing activation bytes (hex)")
	keyHex := flag.String("key", "", "AAXC AES-128 key as hex (skips adrm derivation)")
	ivHex := flag.String("iv", "", "AAXC AES-128 IV as hex")
	voucherPath := flag.String("voucher", "", "AAXC voucher JSON with key/iv hex")
	flag.Parse()

	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: aaxdecrypt -in book.aax -out book.m4b -ab-file .authcode")
		fmt.Fprintln(os.Stderr, "       aaxdecrypt -in book.aaxc -out book.m4b -key <32 hex> -iv <32 hex>")
		os.Exit(2)
	}

	if *voucherPath != "" {
		raw, err := os.ReadFile(*voucherPath)
		if err != nil {
			fatal(err)
		}
		var v struct {
			Key string `json:"key"`
			IV  string `json:"iv"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			fatal(err)
		}
		*keyHex, *ivHex = v.Key, v.IV
	}
	useRawKeys := *keyHex != "" || *ivHex != ""
	var ab []byte
	if !useRawKeys {
		var err error
		ab, err = loadActivationBytes(*abHex, *abFile)
		if err != nil {
			fatal(err)
		}
	}

	data, err := os.ReadFile(*in)
	if err != nil {
		fatal(err)
	}

	boxes, err := mp4.Parse(data)
	if err != nil {
		fatal(err)
	}
	ftyp := mp4.Top(boxes, "ftyp")
	moov := mp4.Top(boxes, "moov")
	if ftyp == nil || moov == nil {
		fatal(fmt.Errorf("not an MP4: ftyp=%v moov=%v", ftyp != nil, moov != nil))
	}

	audio := mp4.Track(moov, data, "soun")
	if audio == nil {
		fatal(fmt.Errorf("no audio track"))
	}
	stbl := audio.Find("stbl")
	stsd := audio.Find("stsd")
	if stbl == nil || stsd == nil {
		fatal(fmt.Errorf("no stbl/stsd"))
	}

	var entry, adrm, aabd *mp4.Box
	for _, b := range stsd.Children {
		switch b.Type {
		case "aavd", "mp4a", "enca":
			entry = b
		}
	}
	if entry == nil {
		fatal(fmt.Errorf("no audio sample entry in stsd"))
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
		fatal(err)
	}

	var key, iv []byte
	mode := "aax"
	if useRawKeys {
		mode = "aaxc"
		key, err = decodeKey(*keyHex)
		if err != nil {
			fatal(err)
		}
		iv, err = decodeKey(*ivHex)
		if err != nil {
			fatal(err)
		}
	} else {
		if adrm == nil {
			fatal(fmt.Errorf("no adrm box; not an AAX file"))
		}
		key, iv, err = aax.DeriveKeys(adrm.Payload(data), ab)
		if err != nil {
			fatal(err)
		}
	}
	if err := aax.DecryptSamples(samples, data, key, iv); err != nil {
		fatal(err)
	}

	// Patch the container in place (all replacements are the same length).
	copy(data[ftyp.Offset+8:ftyp.Offset+12], []byte("M4B "))
	if entry.Type != "mp4a" {
		copy(data[entry.Offset+4:entry.Offset+8], []byte("mp4a"))
	}
	if adrm != nil {
		copy(data[adrm.Offset+4:adrm.Offset+8], []byte("free"))
	}
	if aabd != nil {
		copy(data[aabd.Offset+4:aabd.Offset+8], []byte("free"))
	}

	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fatal(err)
	}

	fmt.Printf("input:   %s (%d bytes)\n", *in, len(data))
	fmt.Printf("mode:    %s\n", mode)
	fmt.Printf("audio:   %s, %d samples\n", entry.Type, len(samples))
	if mode == "aax" {
		fmt.Printf("adrm:    derived file key + IV, checksum OK\n")
	}
	fmt.Printf("output:  %s (M4B)\n", *out)
}

func loadActivationBytes(hexValue, file string) ([]byte, error) {
	if hexValue == "" && file == "" {
		return nil, fmt.Errorf("one of -ab or -ab-file is required")
	}
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		hexValue = strings.TrimSpace(string(b))
	}
	hexValue = strings.TrimPrefix(strings.ToLower(hexValue), "0x")
	ab, err := hex.DecodeString(hexValue)
	if err != nil {
		return nil, fmt.Errorf("bad activation bytes: %w", err)
	}
	if len(ab) != 4 {
		return nil, fmt.Errorf("activation bytes must be 4 bytes, got %d", len(ab))
	}
	return ab, nil
}

func decodeKey(s string) ([]byte, error) {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "0x")
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("bad hex key: %w", err)
	}
	if len(b) != 16 {
		return nil, fmt.Errorf("key/iv must be 16 bytes, got %d", len(b))
	}
	return b, nil
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
