package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// This file holds the pure, stateless UIN/TAN/PAN helpers used by the Form 121
// journey. They live in core/domain (rather than activities or repo/postgres)
// specifically so both repo/postgres/form_121.go (which composes the UIN
// inside the IssueUIN transaction) and activities/uin.go + the handler
// (which validate TAN/PAN before a request is even created) can call them
// without an import cycle — activities already imports repo/postgres, so
// repo/postgres cannot import activities.

// uinPattern validates the composed 26-character UIN:
//
//	'D' + 9-digit sequence + 6-digit tax year + 10-char TAN (4 letters, 5
//	digits, 1 letter). Per Notification No. 01/CPC (TDS)/2026.
var uinPattern = regexp.MustCompile(`^D\d{9}\d{6}[A-Z]{4}\d{5}[A-Z]$`)

// tanPattern validates TAN structure: 4 letters, 5 digits, 1 letter.
var tanPattern = regexp.MustCompile(`^[A-Z]{4}\d{5}[A-Z]$`)

// panPattern validates PAN structure: 5 letters, 4 digits, 1 letter.
var panPattern = regexp.MustCompile(`^[A-Z]{5}\d{4}[A-Z]$`)

// ComposeUIN builds the 26-character UIN from an allocated sequence number,
// tax year, and TAN. Validates the composed result (not just the inputs) —
// the TAN arrives from the client and the tax year from a helper; a
// malformed value in either would otherwise silently produce a structurally
// invalid UIN that then becomes a primary key.
func ComposeUIN(seq int64, taxYear, tan string) (string, error) {
	if seq < 1 || seq > 999999999 {
		return "", fmt.Errorf("uin sequence out of range: %d", seq)
	}
	if len(taxYear) != 6 {
		return "", fmt.Errorf("tax_year must be 6 characters, got %q", taxYear)
	}
	uin := fmt.Sprintf("D%09d%s%s", seq, taxYear, strings.ToUpper(tan))
	if !uinPattern.MatchString(uin) {
		return "", fmt.Errorf("composed uin failed validation: %q", uin)
	}
	return uin, nil
}

// ValidateTAN checks the STRUCTURE of a TAN only (4 letters, 5 digits,
// 1 letter) and returns the upper-cased, trimmed value.
//
// GAP — the allowlist check is NOT performed here any more.
// Design decision 4 (§0) and §6.2 require the client-supplied TAN to be
// checked against tds.allowedtans before it can enter a UIN, because the
// pattern alone accepts any well-formed TAN belonging to some other deductor
// entirely, and the TAN is baked into the 26-character UIN primary key.
// Right now nothing performs that check:
//   - Form121Handler.allowedTANs() reads the config but has no caller;
//   - activities.ValidateTAN still takes an `allowed []string` and discards it.
// Restore by taking `allowed []string` here again and calling
// h.allowedTANs() at the handler, or drop the config key and the design
// decision deliberately. Do not leave it half-wired.
func ValidateTAN(tan string) (string, error) {
	t := strings.ToUpper(strings.TrimSpace(tan))
	if !tanPattern.MatchString(t) {
		return "", fmt.Errorf("tan is not a valid TAN format")
	}
	return t, nil
}

// ValidatePAN checks PAN structure (5 letters, 4 digits, 1 letter). Returns
// the upper-cased, trimmed PAN on success. Unlike TAN, PAN has no allowlist —
// it identifies the declarant, not a fixed set of deductors.
func ValidatePAN(pan string) (string, error) {
	p := strings.ToUpper(strings.TrimSpace(pan))
	if !panPattern.MatchString(p) {
		return "", fmt.Errorf("pan is not a valid PAN format")
	}
	return p, nil
}
