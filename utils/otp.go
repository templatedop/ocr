package utils

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"math/big"
	"sync/atomic"
)

const (
	otpLength = 6
)

// fixedOTP holds a non-random OTP value to hand out instead of generating
// one, for environments (test/training) where a predictable OTP is wanted.
// Empty (the zero value) means "disabled" - GenerateOTP falls back to its
// normal cryptographically random path. Set once at startup via SetFixedOTP;
// never set it from anything other than config read at bootstrap, and never
// in prod/sit/dev configs.
var fixedOTP atomic.Value // holds string

func init() {
	fixedOTP.Store("")
}

// SetFixedOTP overrides GenerateOTP to always return value instead of a
// random OTP. Pass an empty string to restore normal random generation.
// Intended to be called once at startup from config (otp.fixedvalue),
// scoped to test/training environments only.
func SetFixedOTP(value string) {
	fixedOTP.Store(value)
}

// FixedOTPEnabled reports whether a fixed OTP is configured (test/training
// environments), where the SMS/mail gateways are often not wired up and the
// customer is expected to type the fixed value.
func FixedOTPEnabled() bool {
	v, _ := fixedOTP.Load().(string)
	return v != ""
}

// GenerateOTP generates a 6-digit numeric OTP. It returns the fixed value
// set via SetFixedOTP when one is configured (test/training envs); otherwise
// it generates a cryptographically secure random 6-digit OTP.
func GenerateOTP() (string, error) {
	if v, _ := fixedOTP.Load().(string); v != "" {
		return v, nil
	}

	otp := make([]byte, otpLength)

	for i := 0; i < otpLength; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", fmt.Errorf("GENERATE_OTP_FAILED: %w", err)
		}
		otp[i] = byte('0' + n.Int64())
	}

	return string(otp), nil
}

// HashOTP returns the SHA256 hash of the OTP as a hex string.
func HashOTP(otp string) string {
	hash := sha256.Sum256([]byte(otp))
	return hex.EncodeToString(hash[:])
}

// CompareOTP hashes the supplied OTP and compares it with the stored hash
// using constant-time comparison to prevent timing attacks.
func CompareOTP(otp string, storedHash string) bool {
	inputHash := HashOTP(otp)

	return subtle.ConstantTimeCompare(
		[]byte(inputHash),
		[]byte(storedHash),
	) == 1
}

// MinOTPHMACSecretLen is the minimum accepted length (bytes) of the HMAC secret.
const MinOTPHMACSecretLen = 32

// HashOTPHMAC returns hex(HMAC-SHA256(secret, requestID|otp)).
//
// Unlike HashOTP (plain SHA-256), a 6-digit OTP cannot be brute-forced offline
// from a leaked table without the server-side secret, and binding the request
// ID means a hash copied from one row is useless on another.
func HashOTPHMAC(secret []byte, requestID, otp string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte(requestID))
	m.Write([]byte{'|'})
	m.Write([]byte(otp))
	return hex.EncodeToString(m.Sum(nil))
}

// CompareOTPHMAC recomputes the HMAC and compares it with the stored hash in
// constant time.
func CompareOTPHMAC(secret []byte, requestID, otp, storedHash string) bool {
	return subtle.ConstantTimeCompare(
		[]byte(HashOTPHMAC(secret, requestID, otp)),
		[]byte(storedHash),
	) == 1
}
