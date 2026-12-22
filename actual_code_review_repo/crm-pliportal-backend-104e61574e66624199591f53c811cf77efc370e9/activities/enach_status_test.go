package activities

import (
	"testing"

	"customer-service/core/domain"
)

// A MISMATCH blocks a mandate from ever being reported as registered and
// demands manual intervention, so it must fire only on a genuine contradiction.
func TestEnachStatusesAgree(t *testing.T) {
	cases := []struct {
		name    string
		browser string
		dv      string
		agree   bool
	}{
		// The same claim at two stages.
		{"provisional success then verified success", domain.EnachStatusResponseReceived, domain.EnachStatusSuccess, true},
		{"success and success", domain.EnachStatusSuccess, domain.EnachStatusSuccess, true},

		// Both definitive negatives; who declined is not the question.
		{"failed then rejected", domain.EnachStatusFailed, domain.EnachStatusRejected, true},
		{"rejected then failed", domain.EnachStatusRejected, domain.EnachStatusFailed, true},

		// The real contradictions — the only cases that may be a MISMATCH.
		{"browser success, bank says failed", domain.EnachStatusResponseReceived, domain.EnachStatusFailed, false},
		{"browser success, bank says rejected", domain.EnachStatusResponseReceived, domain.EnachStatusRejected, false},
		{"browser failed, bank says success", domain.EnachStatusFailed, domain.EnachStatusSuccess, false},

		// The bank has not answered yet: contradicts nothing.
		{"dv pending against success", domain.EnachStatusResponseReceived, domain.EnachStatusPending, true},
		{"dv pending against failed", domain.EnachStatusFailed, domain.EnachStatusPending, true},

		// An unrecognised bank status maps to PENDING, so the browser response
		// was itself indecisive. Double Verification is what resolves it — this
		// is a normal flow and must NOT be flagged for manual intervention.
		{"indecisive browser, bank says failed", domain.EnachStatusPending, domain.EnachStatusFailed, true},
		{"indecisive browser, bank says success", domain.EnachStatusPending, domain.EnachStatusSuccess, true},
		{"both indecisive", domain.EnachStatusPending, domain.EnachStatusPending, true},
		{"redirected with no response yet", domain.EnachStatusRedirected, domain.EnachStatusSuccess, true},
	}

	for _, tc := range cases {
		if got := enachStatusesAgree(tc.browser, tc.dv); got != tc.agree {
			t.Errorf("%s: enachStatusesAgree(%s, %s) = %t, want %t",
				tc.name, tc.browser, tc.dv, got, tc.agree)
		}
	}
}

// The status mapper must never turn an unknown bank status into a registered
// mandate, nor write it off as a failure — the customer may have been debited.
func TestEnachMapBankStatus(t *testing.T) {
	cases := map[string]string{
		"Success":              domain.EnachStatusResponseReceived,
		"SUCCESS":              domain.EnachStatusResponseReceived,
		"Transaction Accepted": domain.EnachStatusResponseReceived,
		"Failure":              domain.EnachStatusFailed,
		"FAILED":               domain.EnachStatusFailed,
		"Declined by bank":     domain.EnachStatusFailed,
		"Rejected by customer": domain.EnachStatusRejected,
		"CANCELLED":            domain.EnachStatusRejected,
		"Pending":              domain.EnachStatusPending,
		"In Process":           domain.EnachStatusPending,
		"Initiated":            domain.EnachStatusPending,
		"":                     domain.EnachStatusPending,
		"WHO KNOWS":            domain.EnachStatusPending,
		"42":                   domain.EnachStatusPending,
	}
	for in, want := range cases {
		if got := enachMapBankStatus(in); got != want {
			t.Errorf("enachMapBankStatus(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestEnachNormaliseAuthMode(t *testing.T) {
	if got := enachNormaliseAuthMode("Net Banking"); got == nil || *got != "NETBANKING" {
		t.Errorf("net banking = %v", got)
	}
	if got := enachNormaliseAuthMode("DEBIT CARD"); got == nil || *got != "DEBITCARD" {
		t.Errorf("debit card = %v", got)
	}
	if got := enachNormaliseAuthMode("aadhar"); got == nil || *got != "AADHAAR" {
		t.Errorf("aadhaar = %v", got)
	}
	// Unknown and empty must be nil, not a value that would violate the
	// auth_mode CHECK constraint and abort the UPDATE recording the outcome.
	if got := enachNormaliseAuthMode("carrier pigeon"); got != nil {
		t.Errorf("unknown auth mode should be nil, got %v", *got)
	}
	if got := enachNormaliseAuthMode(""); got != nil {
		t.Errorf("empty auth mode should be nil, got %v", *got)
	}
}
