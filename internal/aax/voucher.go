package aax

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// Voucher is the decrypted AAXC license voucher.
type Voucher struct {
	Key string `json:"key"`
	IV  string `json:"iv"`
}

// DecryptVoucher reproduces Audible's voucher encryption:
//
//	buf    = device_type + device_serial_number + customer_id + asin
//	digest = SHA256(buf)
//	key    = digest[0:16], iv = digest[16:32]
//	plain  = AES-128-CBC-decrypt(base64(voucher), key, iv, no padding)
//
// The plaintext is JSON, optionally padded with NUL bytes.
func DecryptVoucher(voucherB64, deviceType, deviceSerial, customerID, asin string) (*Voucher, error) {
	digest := sha256.Sum256([]byte(deviceType + deviceSerial + customerID + asin))
	block, err := aes.NewCipher(digest[:16])
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(voucherB64)
	if err != nil {
		return nil, fmt.Errorf("voucher: bad base64: %w", err)
	}
	if len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("voucher: ciphertext length %d is not a multiple of %d", len(raw), aes.BlockSize)
	}
	plain := make([]byte, len(raw))
	cipher.NewCBCDecrypter(block, digest[16:32]).CryptBlocks(plain, raw)
	plain = bytes.TrimRight(plain, "\x00")

	var v Voucher
	if err := json.Unmarshal(plain, &v); err != nil {
		return nil, fmt.Errorf("voucher: bad JSON: %w", err)
	}
	if v.Key == "" || v.IV == "" {
		return nil, fmt.Errorf("voucher: missing key or iv")
	}
	return &v, nil
}
