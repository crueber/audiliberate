package aax

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"testing"
)

func TestDecryptVoucherRoundTrip(t *testing.T) {
	const (
		deviceType   = "A2CZJZGLK2JJVM"
		deviceSerial = "1826E8F9CCF1430F87E4B59106FB192E"
		customerID   = "A1234567890ABCDEFG"
		asin         = "B00NHY4AF2"
		wantKey      = "00112233445566778899aabbccddeeff"
		wantIV       = "ffeeddccbbaa99887766554433221100"
	)

	plain, err := json.Marshal(Voucher{Key: wantKey, IV: wantIV})
	if err != nil {
		t.Fatal(err)
	}
	// Audible pads the JSON with NULs to the AES block size.
	if rem := len(plain) % aes.BlockSize; rem != 0 {
		plain = append(plain, make([]byte, aes.BlockSize-rem)...)
	}

	digest := sha256.Sum256([]byte(deviceType + deviceSerial + customerID + asin))
	block, err := aes.NewCipher(digest[:16])
	if err != nil {
		t.Fatal(err)
	}
	enc := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, digest[16:32]).CryptBlocks(enc, plain)
	voucherB64 := base64.StdEncoding.EncodeToString(enc)

	got, err := DecryptVoucher(voucherB64, deviceType, deviceSerial, customerID, asin)
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != wantKey || got.IV != wantIV {
		t.Fatalf("got key=%q iv=%q, want key=%q iv=%q", got.Key, got.IV, wantKey, wantIV)
	}

	// A different ASIN must not decrypt to the same voucher.
	if _, err := DecryptVoucher(voucherB64, deviceType, deviceSerial, customerID, "B00QU3YIQS"); err == nil {
		t.Fatal("expected wrong-ASIN decryption to fail")
	}
}

func TestDeriveKeysRejectsBadActivation(t *testing.T) {
	// adrm with a valid-looking layout but an all-zero blob will not match
	// the checksum for these activation bytes.
	adrm := bytes.Repeat([]byte{0}, 88)
	if _, _, err := DeriveKeys(adrm, []byte{0xde, 0xad, 0xbe, 0xef}); err == nil {
		t.Fatal("expected checksum mismatch")
	}
}
