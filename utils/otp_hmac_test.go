package utils

import (
	"strings"
	"testing"
)

func TestOTPHMAC(t *testing.T) {
	secret := []byte(strings.Repeat("s", MinOTPHMACSecretLen))
	h := HashOTPHMAC(secret, "req-1", "123456")

	if len(h) != 64 {
		t.Fatalf("expected 64 hex chars (fits VARCHAR(64)), got %d", len(h))
	}
	if !CompareOTPHMAC(secret, "req-1", "123456", h) {
		t.Error("correct OTP should match")
	}
	if CompareOTPHMAC(secret, "req-1", "654321", h) {
		t.Error("wrong OTP must not match")
	}
	if CompareOTPHMAC(secret, "req-2", "123456", h) {
		t.Error("hash must be bound to the request id")
	}
	if CompareOTPHMAC([]byte(strings.Repeat("x", MinOTPHMACSecretLen)), "req-1", "123456", h) {
		t.Error("hash must depend on the secret")
	}
	if h == HashOTP("123456") {
		t.Error("HMAC must differ from the plain SHA-256")
	}
}
