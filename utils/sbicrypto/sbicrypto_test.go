package sbicrypto

import (
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

// ─── SRGD conformance (Annexure II) ────────────────────────────────────────
//
// The SRGD publishes this vector:
//
//	plaintext  "This message is encrypted"
//	ciphertext "J8FsLHLjrVONxE7TSy5YlyvBxhozr+/q2jGXMcZJlLI="
//
// but NOT the key it was produced with — the key arrives as the SBI-issued
// <Merchant_code>.key file (Phase 0 item 3 of the implementation plan). This
// test is therefore SKIPPED until that key is available, and is the single
// gate that must pass before go-live: plan §12 "Crypto utils pass the SRGD's
// published sample vectors".
//
// Run it with:
//
//	ENACH_SRGD_SAMPLE_KEY_FILE=/path/to/MERCHANT.key go test ./utils/sbicrypto/...
//
// or, for a key supplied as text rather than a file:
//
//	ENACH_SRGD_SAMPLE_KEY='<raw key bytes>' go test ./utils/sbicrypto/...
//
// A failure here means our key derivation (first 16 bytes, zero-padded,
// IV = key) does not match SBI's. Do NOT proceed to integration testing —
// per plan §4.2 this is the single most common cause of a failed go-live.
const (
	srgdSamplePlaintext  = "This message is encrypted"
	srgdSampleCiphertext = "J8FsLHLjrVONxE7TSy5YlyvBxhozr+/q2jGXMcZJlLI="
)

func srgdSampleKey(t *testing.T) []byte {
	t.Helper()
	if path := os.Getenv("ENACH_SRGD_SAMPLE_KEY_FILE"); path != "" {
		raw, err := os.ReadFile(path) // #nosec G304 — test-only, path supplied by the operator.
		if err != nil {
			t.Fatalf("reading ENACH_SRGD_SAMPLE_KEY_FILE %q: %v", path, err)
		}
		return raw
	}
	if inline := os.Getenv("ENACH_SRGD_SAMPLE_KEY"); inline != "" {
		return []byte(inline)
	}
	return nil
}

func TestSRGDSampleVector(t *testing.T) {
	key := srgdSampleKey(t)
	if key == nil {
		t.Skip("SBI merchant key not supplied (set ENACH_SRGD_SAMPLE_KEY_FILE or ENACH_SRGD_SAMPLE_KEY) — " +
			"this is the SRGD Annexure II conformance gate and MUST be run before go-live")
	}

	got, err := EncryptAESCBC(srgdSamplePlaintext, key)
	if err != nil {
		t.Fatalf("EncryptAESCBC: %v", err)
	}
	if got != srgdSampleCiphertext {
		t.Fatalf("SRGD Annexure II vector mismatch — key derivation does not match SBI's.\n got: %s\nwant: %s", got, srgdSampleCiphertext)
	}

	back, err := DecryptAESCBC(srgdSampleCiphertext, key)
	if err != nil {
		t.Fatalf("DecryptAESCBC: %v", err)
	}
	if back != srgdSamplePlaintext {
		t.Fatalf("decrypt mismatch: got %q want %q", back, srgdSamplePlaintext)
	}
}

// ─── known-answer tests (no bank credentials needed) ───────────────────────
//
// These pin the algorithm itself — AES-128-CBC, PKCS7, IV = key — against a
// fixed local key, so an accidental change to mode, padding or IV derivation
// fails the build even before the SBI key exists. The expected values were
// produced by an independent Go implementation of the SRGD parameters.

const localKey = "1234567890123456"

func TestEncryptKnownAnswer(t *testing.T) {
	const want = "/F2tn3uqgjhPVvNrMo5ZT0lf1sj2VzxiVxl/evLH8Es="

	got, err := EncryptAESCBC(srgdSamplePlaintext, []byte(localKey))
	if err != nil {
		t.Fatalf("EncryptAESCBC: %v", err)
	}
	if got != want {
		t.Errorf("ciphertext changed — AES mode/padding/IV derivation altered?\n got: %s\nwant: %s", got, want)
	}
}

func TestRoundTrip(t *testing.T) {
	cases := []string{
		"",
		"a",
		"0123456789abcde",  // 15 bytes — one byte of padding
		"0123456789abcdef", // 16 bytes — a full extra padding block
		"ref_no=PLIEN20260817000123|amount=1|amount_type=M|Debtor AccNo=987654321012",
		"unicode: ₹1 — मंडेट",
	}
	for _, pt := range cases {
		enc, err := EncryptAESCBC(pt, []byte(localKey))
		if err != nil {
			t.Fatalf("encrypt %q: %v", pt, err)
		}
		got, err := DecryptAESCBC(enc, []byte(localKey))
		if err != nil {
			t.Fatalf("decrypt %q: %v", pt, err)
		}
		if got != pt {
			t.Errorf("round trip: got %q want %q", got, pt)
		}
	}
}

func TestPaddingIsAlwaysAdded(t *testing.T) {
	// A block-aligned plaintext must grow by a whole block, per PKCS7.
	enc, err := EncryptAESCBC("0123456789abcdef", []byte(localKey))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(raw) != 32 {
		t.Errorf("expected 32 bytes of ciphertext for a 16-byte plaintext, got %d", len(raw))
	}
}

func TestShortKeyIsZeroPadded(t *testing.T) {
	short, err := DeriveKey([]byte("abc"))
	if err != nil {
		t.Fatalf("DeriveKey: %v", err)
	}
	if len(short) != KeySize {
		t.Fatalf("derived key length = %d, want %d", len(short), KeySize)
	}
	want := append([]byte("abc"), make([]byte, KeySize-3)...)
	if string(short) != string(want) {
		t.Errorf("short key not zero-padded: %v", short)
	}
}

func TestLongKeyIsTruncated(t *testing.T) {
	long, err := DeriveKey([]byte("0123456789abcdefEXTRA-IGNORED"))
	if err != nil {
		t.Fatalf("DeriveKey: %v", err)
	}
	if string(long) != "0123456789abcdef" {
		t.Errorf("long key not truncated to first 16 bytes: %q", string(long))
	}
}

func TestEmptyKeyRejected(t *testing.T) {
	if _, err := EncryptAESCBC("x", nil); err != ErrEmptyKey {
		t.Errorf("expected ErrEmptyKey, got %v", err)
	}
	if _, err := DecryptAESCBC("AAAA", []byte{}); err != ErrEmptyKey {
		t.Errorf("expected ErrEmptyKey, got %v", err)
	}
}

func TestWrongKeyFailsClosed(t *testing.T) {
	enc, err := EncryptAESCBC("ref_no=PLIEN1|status=Success", []byte(localKey))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	// A wrong key must produce an error the vast majority of the time (bad
	// PKCS7 padding). If it ever decrypts, it must not equal the plaintext.
	got, err := DecryptAESCBC(enc, []byte("6543210987654321"))
	if err == nil && got == "ref_no=PLIEN1|status=Success" {
		t.Fatal("wrong key produced the correct plaintext — impossible; check key handling")
	}
}

func TestMalformedCiphertext(t *testing.T) {
	// 5 bytes of base64-decoded data is not a whole AES block.
	enc := base64.StdEncoding.EncodeToString([]byte("12345"))
	if _, err := DecryptAESCBC(enc, []byte(localKey)); err != ErrCiphertextLength {
		t.Errorf("expected ErrCiphertextLength, got %v", err)
	}
	if _, err := DecryptAESCBC("!!!not base64!!!", []byte(localKey)); err == nil {
		t.Error("expected an error for non-base64 input")
	}
	if _, err := DecryptAESCBC("", []byte(localKey)); err == nil {
		t.Error("expected an error for empty ciphertext")
	}
}

// ─── checksum + pipe string ────────────────────────────────────────────────

func TestMD5Hex(t *testing.T) {
	if got := MD5Hex("abc"); got != "900150983cd24fb0d6963f7d28e17f72" {
		t.Errorf("MD5Hex(abc) = %s", got)
	}
	const s = "ref_no=PLIEN20260817000123|amount=1|amount_type=M|ID=123456789012345678"
	if got := MD5Hex(s); got != "f97e1a03440a13bd5f53d0d21bb28b3d" {
		t.Errorf("MD5Hex(sample) = %s", got)
	}
}

func TestBuildAndAppendChecksum(t *testing.T) {
	fields := []Field{
		{Name: "ref_no", Value: "PLIEN20260817000123"},
		{Name: "amount", Value: "1"},
		{Name: "FnlColltnDt", Value: ""}, // empty optional field is retained
	}
	base := BuildPipeString(fields)
	if base != "ref_no=PLIEN20260817000123|amount=1|FnlColltnDt=" {
		t.Fatalf("BuildPipeString = %q", base)
	}

	full := AppendChecksum(base)
	if !strings.HasPrefix(full, base+"|checkSum=") {
		t.Fatalf("AppendChecksum = %q", full)
	}
	if !VerifyChecksum(full) {
		t.Error("VerifyChecksum rejected a string we just built")
	}
}

func TestVerifyChecksumRejectsTampering(t *testing.T) {
	full := AppendChecksum("ref_no=PLIEN1|amount=1|status=Failure")

	// Flip Failure -> Success without recomputing the digest: exactly the
	// attack the checksum exists to catch (plan §9.7).
	tampered := strings.Replace(full, "status=Failure", "status=Success", 1)
	if VerifyChecksum(tampered) {
		t.Error("VerifyChecksum accepted a tampered payload")
	}

	// A payload with no checksum at all is NOT a pass.
	if VerifyChecksum("ref_no=PLIEN1|amount=1") {
		t.Error("VerifyChecksum accepted a payload with no checkSum segment")
	}
	if VerifyChecksum("") {
		t.Error("VerifyChecksum accepted an empty payload")
	}
}

func TestSplitChecksumUsesLastOccurrence(t *testing.T) {
	// A value containing the literal text must not shift the split point.
	s := "note=see|checkSum=fake|amount=1"
	full := AppendChecksum(s)
	base, sum, ok := SplitChecksum(full)
	if !ok {
		t.Fatal("SplitChecksum: not ok")
	}
	if base != s {
		t.Errorf("base = %q, want %q", base, s)
	}
	if sum != MD5Hex(s) {
		t.Errorf("checksum = %q", sum)
	}
	if !VerifyChecksum(full) {
		t.Error("VerifyChecksum failed on a payload whose value contains 'checkSum='")
	}
}

func TestParsePipeString(t *testing.T) {
	fields, values := ParsePipeString("sbi_ref_no=123456789012345|ref_no=PLIEN1|status=Success|status_desc=OK=fine|empty=")

	if len(fields) != 5 {
		t.Fatalf("expected 5 fields, got %d: %+v", len(fields), fields)
	}
	if fields[0].Name != "sbi_ref_no" || fields[0].Value != "123456789012345" {
		t.Errorf("field order/content wrong: %+v", fields[0])
	}
	// Only the first '=' delimits, so a value containing '=' survives.
	if values["status_desc"] != "OK=fine" {
		t.Errorf("status_desc = %q, want %q", values["status_desc"], "OK=fine")
	}
	if v, ok := values["empty"]; !ok || v != "" {
		t.Errorf("empty field not preserved: %q %v", v, ok)
	}
}

func TestLookupIsTolerant(t *testing.T) {
	_, values := ParsePipeString("Debtor AccNo=987654321012|Customer email address=a@b.c")

	for _, name := range []string{"Debtor AccNo", "debtor accno", "debtor_acc_no", "DEBTORACCNO"} {
		if v, ok := Lookup(values, name); !ok || v != "987654321012" {
			t.Errorf("Lookup(%q) = %q, %v", name, v, ok)
		}
	}
	if _, ok := Lookup(values, "nope"); ok {
		t.Error("Lookup found a field that does not exist")
	}
}

// ─── masking ───────────────────────────────────────────────────────────────

func TestMaskAccount(t *testing.T) {
	cases := map[string]string{
		"987654321012": "XXXXXXXX1012",
		"1234":         "XXXX",
		"12":           "XX",
		"":             "",
	}
	for in, want := range cases {
		if got := MaskAccount(in); got != want {
			t.Errorf("MaskAccount(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLast4(t *testing.T) {
	if got := Last4("987654321012"); got != "1012" {
		t.Errorf("Last4 = %q", got)
	}
	if got := Last4("12"); got != "12" {
		t.Errorf("Last4 short = %q", got)
	}
}

func TestMaskPipeStringHidesAccountNumbers(t *testing.T) {
	in := "ref_no=PLIEN1|Debtor Name=A B|Debtor AccNo=987654321012|Creditor AccNo=123456789012345678|amount=1"
	got := MaskPipeString(in)

	if strings.Contains(got, "987654321012") {
		t.Errorf("debtor account leaked into masked string: %s", got)
	}
	if strings.Contains(got, "123456789012345678") {
		t.Errorf("creditor account leaked into masked string: %s", got)
	}
	if !strings.Contains(got, "XXXXXXXX1012") {
		t.Errorf("expected masked debtor account, got: %s", got)
	}
	// Non-sensitive fields must survive untouched.
	if !strings.Contains(got, "ref_no=PLIEN1") || !strings.Contains(got, "Debtor Name=A B") {
		t.Errorf("masking damaged non-sensitive fields: %s", got)
	}
}
