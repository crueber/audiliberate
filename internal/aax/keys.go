// Package aax derives Audible AAX/AAXC keys and decrypts audio samples.
package aax

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"encoding/hex"
	"fmt"

	"audiliberate/internal/mp4"
)

// fixedKey is the constant published in FFmpeg's libavformat/mov.c.
var fixedKey = mustHex("77214d4b196a87cd520045fd20a51d67")

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

// DeriveKeys reproduces FFmpeg's mov_read_adrm derivation for AAX.
//
// adrm is the payload of the adrm box (not including its box header).
// activationBytes is the 4-byte value from the Audible auth file/.authcode.
func DeriveKeys(adrm, activationBytes []byte) (key, iv []byte, err error) {
	if len(activationBytes) != 4 {
		return nil, nil, fmt.Errorf("aax: activation bytes must be 4 bytes, got %d", len(activationBytes))
	}
	// adrm layout: [8:64] = 56-byte DRM blob, [68:88] = 20-byte SHA-1 checksum.
	if len(adrm) < 88 {
		return nil, nil, fmt.Errorf("aax: adrm payload too short (%d)", len(adrm))
	}
	blob := adrm[8:64]
	fileChecksum := adrm[68:88]

	sha := sha1.New()
	sha.Write(fixedKey)
	sha.Write(activationBytes)
	intermediateKey := sha.Sum(nil) // 20 bytes

	sha.Reset()
	sha.Write(fixedKey)
	sha.Write(intermediateKey)
	sha.Write(activationBytes)
	intermediateIV := sha.Sum(nil) // 20 bytes

	sha.Reset()
	sha.Write(intermediateKey[:16])
	sha.Write(intermediateIV[:16])
	calculated := sha.Sum(nil) // 20 bytes
	if !bytes.Equal(calculated, fileChecksum) {
		return nil, nil, fmt.Errorf("aax: activation bytes do not match file checksum")
	}

	block, err := aes.NewCipher(intermediateKey[:16])
	if err != nil {
		return nil, nil, err
	}
	// FFmpeg decrypts DRM_BLOB_SIZE>>4 = 3 blocks; the trailing 8 bytes are
	// left untouched.
	plain := make([]byte, 56)
	copy(plain, blob)
	cipher.NewCBCDecrypter(block, intermediateIV[:16]).CryptBlocks(plain[:48], blob[:48])

	for i := 0; i < 4; i++ {
		if activationBytes[i] != plain[3-i] {
			return nil, nil, fmt.Errorf("aax: DRM blob did not decrypt with these activation bytes")
		}
	}

	fileKey := make([]byte, 16)
	copy(fileKey, plain[8:24])
	x := plain[26:42]

	sha.Reset()
	sha.Write(x)
	sha.Write(fileKey)
	sha.Write(fixedKey)
	fileIV := sha.Sum(nil)[:16]

	return fileKey, fileIV, nil
}

// DecryptSamples decrypts the first floor(size/16)*16 bytes of each sample
// in place, resetting the IV for every sample. Trailing bytes are not
// encrypted.
func DecryptSamples(samples []mp4.Sample, data, key, iv []byte) error {
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	for _, s := range samples {
		n := (s.Size / 16) * 16
		if n == 0 {
			continue
		}
		if s.Offset < 0 || s.Offset+n > int64(len(data)) {
			return fmt.Errorf("aax: sample out of range (offset %d size %d)", s.Offset, s.Size)
		}
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(data[s.Offset:s.Offset+n], data[s.Offset:s.Offset+n])
	}
	return nil
}
