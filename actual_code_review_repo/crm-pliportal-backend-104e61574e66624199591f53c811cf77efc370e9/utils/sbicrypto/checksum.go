package sbicrypto

import (
	"crypto/md5" // #nosec G501 — mandated by the SRGD wire format, not used as a security primitive.
	"encoding/hex"
	"strings"
)

// ChecksumField is the parameter name SBI expects the MD5 digest under.
const ChecksumField = "checkSum"

// MD5Hex returns the lowercase hex MD5 digest of s.
//
// MD5 is cryptographically broken and is used here ONLY because the SRGD wire
// format mandates it (§4.1 step 2). It is an integrity marker inside an
// AES-encrypted envelope, not a security control on its own. Do not reuse this
// helper for anything outside the SBI e-Mandate wire format.
func MD5Hex(s string) string {
	sum := md5.Sum([]byte(s)) // #nosec G401 — see above.
	return hex.EncodeToString(sum[:])
}

// EqualChecksum compares two checksum values case-insensitively. SBI's own
// samples are lowercase, but responses have been observed in upper case, and a
// case mismatch must not be reported as tampering.
func EqualChecksum(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
