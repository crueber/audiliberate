// Command mkaaxc builds a synthetic AAXC fixture from a decrypted M4B for
// testing the AAXC sample-decryption path without touching the live license
// endpoint.
package main

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strings"

	"audiliberate/internal/mp4"
)

func main() {
	in := flag.String("in", "", "input decrypted .m4b")
	out := flag.String("out", "", "output synthetic .aaxc")
	keyHex := flag.String("key", "000102030405060708090a0b0c0d0e0f", "AES-128 key (hex)")
	ivHex := flag.String("iv", "101112131415161718191a1b1c1d1e1f", "AES-128 IV (hex)")
	flag.Parse()
	if *in == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: mkaaxc -in book.m4b -out book.aaxc")
		os.Exit(2)
	}

	key, err := decode(*keyHex)
	if err != nil {
		fatal(err)
	}
	iv, err := decode(*ivHex)
	if err != nil {
		fatal(err)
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
		fatal(fmt.Errorf("not an MP4"))
	}
	audio := mp4.Track(moov, data, "soun")
	if audio == nil {
		fatal(fmt.Errorf("no audio track"))
	}
	stbl := audio.Find("stbl")
	samples, err := mp4.Samples(data, stbl)
	if err != nil {
		fatal(err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		fatal(err)
	}
	for _, s := range samples {
		n := (s.Size / 16) * 16
		if n == 0 {
			continue
		}
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(data[s.Offset:s.Offset+n], data[s.Offset:s.Offset+n])
	}

	copy(data[ftyp.Offset+8:ftyp.Offset+12], []byte("aaxc"))

	if err := os.WriteFile(*out, data, 0o644); err != nil {
		fatal(err)
	}
	fmt.Printf("wrote %s: %d samples, key=%s iv=%s\n", *out, len(samples), hex.EncodeToString(key), hex.EncodeToString(iv))
}

func decode(s string) ([]byte, error) {
	s = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "0x")
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, err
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
