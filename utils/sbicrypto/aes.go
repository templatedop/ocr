// Package sbicrypto implements the SBI e-Mandate (NPCI e-NACH) site-to-site
// wire format: AES-encrypted, MD5-checksummed, pipe-delimited request strings.
//
// Derived from the SRGD's normative .NET sample (Annexure III) — see
// docs/ENACH_Registration_Implementation_Plan.md §4.2:
//
//	Algorithm  AES / Rijndael
//	Mode       CBC
//	Padding    PKCS7 (PKCS5)
//	Key size   128 bits
//	Block size 128 bits
//	Key        first 16 bytes of <Merchant_code>.key (zero-padded if shorter)
//	IV         the SAME 16 bytes as the key
//	Encoding   UTF-8 plaintext -> base64 ciphertext
//
// IV = key is unusual and weak by modern standards, but it is what the bank's
// reference implementation does; deviating from it produces a payload SBI
// cannot decrypt. Do not "improve" it without a signed change from SBI.
//
// NOTHING in this package logs. Callers must never log key material, the
// plaintext request string (it carries the debtor account number) or the
// derived key — see the plan §9.2/§9.4 and MaskAccount in mask.go.
package sbicrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
)

// KeySize is the AES key/IV/block length in bytes mandated by the SRGD.
const KeySize = 16

var (
	// ErrEmptyKey is returned when no merchant key material was supplied.
	ErrEmptyKey = errors.New("sbicrypto: merchant key is empty")

	// ErrCiphertextLength is returned when the ciphertext is not a whole
	// number of AES blocks (or is empty) — a corrupted or truncated payload.
	ErrCiphertextLength = errors.New("sbicrypto: ciphertext is not a multiple of the AES block size")

	// ErrPadding is returned when PKCS7 unpadding fails. In practice this
	// means the wrong key was used, so the message deliberately does not
	// echo any part of the plaintext.
	ErrPadding = errors.New("sbicrypto: invalid PKCS7 padding (wrong key or corrupted payload)")
)

// DeriveKey normalises raw merchant key material to the 16 bytes the SRGD's
// reference implementation uses: the first 16 bytes, zero-padded on the right
// if the file is shorter. The same 16 bytes are used as the IV.
//
// The returned slice is a copy, so callers may zero their own buffer.
func DeriveKey(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, ErrEmptyKey
	}
	key := make([]byte, KeySize)
	copy(key, raw)
	return key, nil
}

// EncryptAESCBC encrypts plaintext with AES-128-CBC (IV = key) and PKCS7
// padding, returning standard base64. This is the `encdata` value posted to
// SBI alongside merchant_code.
func EncryptAESCBC(plaintext string, rawKey []byte) (string, error) {
	key, err := DeriveKey(rawKey)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("sbicrypto: new cipher: %w", err)
	}

	padded := pkcs7Pad([]byte(plaintext), block.BlockSize())
	out := make([]byte, len(padded))

	// IV = key, per the SRGD reference implementation.
	cipher.NewCBCEncrypter(block, key).CryptBlocks(out, padded)

	return base64.StdEncoding.EncodeToString(out), nil
}

// DecryptAESCBC reverses EncryptAESCBC. Used on SBI's registration response
// and Double Verification response payloads.
//
// A decrypt failure must be treated as fail-closed by the caller: never read
// `status` from a payload that would not decrypt or whose checksum does not
// verify (plan §9.7).
func DecryptAESCBC(encoded string, rawKey []byte) (string, error) {
	key, err := DeriveKey(rawKey)
	if err != nil {
		return "", err
	}

	ciphertext, err := decodeBase64(encoded)
	if err != nil {
		return "", err
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("sbicrypto: new cipher: %w", err)
	}

	if len(ciphertext) == 0 || len(ciphertext)%block.BlockSize() != 0 {
		return "", ErrCiphertextLength
	}

	out := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, key).CryptBlocks(out, ciphertext)

	unpadded, err := pkcs7Unpad(out, block.BlockSize())
	if err != nil {
		return "", err
	}
	return string(unpadded), nil
}

// decodeBase64 accepts both standard and raw (unpadded) base64, since bank
// gateways are inconsistent about trailing '=' when the payload travels
// through a form POST.
func decodeBase64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	b, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("sbicrypto: decode base64: %w", err)
	}
	return b, nil
}

// pkcs7Pad appends 1..blockSize padding bytes, each equal to the pad length.
// A full block is added when the input is already block-aligned, as PKCS7
// requires (and as the .NET sample produces).
func pkcs7Pad(b []byte, blockSize int) []byte {
	padLen := blockSize - (len(b) % blockSize)
	out := make([]byte, 0, len(b)+padLen)
	out = append(out, b...)
	for i := 0; i < padLen; i++ {
		out = append(out, byte(padLen))
	}
	return out
}

// pkcs7Unpad validates and strips PKCS7 padding. Every padding byte is
// checked, not just the last one, so a wrong key is far more likely to be
// reported as an error than to yield silent garbage.
func pkcs7Unpad(b []byte, blockSize int) ([]byte, error) {
	if len(b) == 0 || len(b)%blockSize != 0 {
		return nil, ErrCiphertextLength
	}
	padLen := int(b[len(b)-1])
	if padLen == 0 || padLen > blockSize || padLen > len(b) {
		return nil, ErrPadding
	}
	for _, c := range b[len(b)-padLen:] {
		if int(c) != padLen {
			return nil, ErrPadding
		}
	}
	return b[:len(b)-padLen], nil
}
