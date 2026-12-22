package sbicrypto

import "strings"

// MaskAccount reduces an account number to its last 4 digits, prefixed with
// 'X' for the remaining length — "987654321012" becomes "XXXXXXXX1012".
//
// Required before any decrypted payload or request string is written to
// enach_api_log, an API response, or a log line (plan §9.4).
func MaskAccount(acc string) string {
	acc = strings.TrimSpace(acc)
	if acc == "" {
		return ""
	}
	if len(acc) <= 4 {
		return strings.Repeat("X", len(acc))
	}
	return strings.Repeat("X", len(acc)-4) + acc[len(acc)-4:]
}

// Last4 returns the trailing 4 characters of an account number, or the whole
// string when shorter. Stored in enach_mandate.debtor_acc_last4 for display.
func Last4(acc string) string {
	acc = strings.TrimSpace(acc)
	if len(acc) <= 4 {
		return acc
	}
	return acc[len(acc)-4:]
}

// sensitiveFields are the pipe-string field names whose values must be masked
// before the string is persisted or logged. Matching is tolerant of the
// space/underscore/case variations described in Lookup.
var sensitiveFields = []string{
	"Debtor AccNo",
	"debtor_acc_no",
	"Creditor AccNo",
	"creditor_acc_no",
}

// MaskPipeString returns a copy of a pipe-delimited request/response string
// with every sensitive account field masked, preserving field order so the
// masked copy remains readable next to the original wire format.
//
// The result is for HUMANS AND AUDIT ONLY — its checksum will no longer verify,
// which is intentional: a masked copy must never be mistaken for something
// re-sendable to the bank.
func MaskPipeString(s string) string {
	fields, _ := ParsePipeString(s)
	for i, f := range fields {
		if isSensitive(f.Name) {
			fields[i].Value = MaskAccount(f.Value)
		}
	}
	return BuildPipeString(fields)
}

func isSensitive(name string) bool {
	n := normaliseName(name)
	for _, s := range sensitiveFields {
		if normaliseName(s) == n {
			return true
		}
	}
	return false
}
