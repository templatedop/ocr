package domain

import (
	"testing"
	"time"
)

func f(v float64) *float64 { return &v }

// baseInput is a valid recurring, maximum-amount mandate.
func baseInput() EnachMandateInput {
	return EnachMandateInput{
		CustomerID:     101,
		PolicyNumber:   "PLI0001234567",
		AmountType:     EnachAmountTypeMaximum,
		SeqTp:          EnachSeqTypeRecurring,
		Frqcy:          "MNTH",
		FirstColltnDt:  time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
		MaxAmt:         f(2500),
		DebtorName:     "A B Kumar",
		DebtorAccNo:    "987654321012",
		DebtorBankIFSC: "sbin0005678",
		AccountType:    EnachAccountTypeSavings,
		CustomerEmail:  "a.kumar@example.com",
		CustomerMobile: "9876543210",
	}
}

var now = time.Date(2026, 8, 17, 10, 30, 0, 0, time.UTC)

func TestValidateMandateInputHappyPath(t *testing.T) {
	got, err := ValidateMandateInput(baseInput(), 0, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.DebtorBankIFSC != "SBIN0005678" {
		t.Errorf("IFSC not normalised: %q", got.DebtorBankIFSC)
	}
	if got.FirstColltnDt.Hour() != 0 {
		t.Errorf("first collection date not truncated to day: %v", got.FirstColltnDt)
	}
}

func TestValidateMandateInputRejections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*EnachMandateInput)
	}{
		{"no customer", func(i *EnachMandateInput) { i.CustomerID = 0 }},
		{"bad IFSC format", func(i *EnachMandateInput) { i.DebtorBankIFSC = "SBI00005678" }},
		{"short IFSC", func(i *EnachMandateInput) { i.DebtorBankIFSC = "SBIN000567" }},
		{"empty IFSC", func(i *EnachMandateInput) { i.DebtorBankIFSC = "" }},
		{"empty account", func(i *EnachMandateInput) { i.DebtorAccNo = "" }},
		{"account too long", func(i *EnachMandateInput) { i.DebtorAccNo = "123456789012345678901234567890123456" }},
		{"account with punctuation", func(i *EnachMandateInput) { i.DebtorAccNo = "9876-5432" }},
		{"empty debtor name", func(i *EnachMandateInput) { i.DebtorName = "  " }},
		{"debtor name too long", func(i *EnachMandateInput) {
			i.DebtorName = "ABCDEFGHIJABCDEFGHIJABCDEFGHIJABCDEFGHIJX" // 41
		}},
		{"bad account type", func(i *EnachMandateInput) { i.AccountType = "NRE" }},
		{"missing email", func(i *EnachMandateInput) { i.CustomerEmail = "" }},
		{"malformed email", func(i *EnachMandateInput) { i.CustomerEmail = "not-an-email" }},
		{"email too long", func(i *EnachMandateInput) {
			i.CustomerEmail = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa@example.com" // >40
		}},
		{"short mobile", func(i *EnachMandateInput) { i.CustomerMobile = "98765432" }},
		{"non-numeric mobile", func(i *EnachMandateInput) { i.CustomerMobile = "98765abcde" }},
		{"bad seq type", func(i *EnachMandateInput) { i.SeqTp = "MNTH" }},
		{"recurring without frequency", func(i *EnachMandateInput) { i.Frqcy = "" }},
		{"invalid frequency", func(i *EnachMandateInput) { i.Frqcy = "MONTHLY" }},
		{"bad amount type", func(i *EnachMandateInput) { i.AmountType = "X" }},
		{"maximum without max_amt", func(i *EnachMandateInput) { i.MaxAmt = nil }},
		{"maximum with zero max_amt", func(i *EnachMandateInput) { i.MaxAmt = f(0) }},
		{"both amounts supplied", func(i *EnachMandateInput) { i.ColltnAmt = f(100) }},
		{"fixed without colltn_amt", func(i *EnachMandateInput) {
			i.AmountType = EnachAmountTypeFixed
			i.MaxAmt = nil
		}},
		{"zero first date", func(i *EnachMandateInput) { i.FirstColltnDt = time.Time{} }},
		{"first date in the past", func(i *EnachMandateInput) {
			i.FirstColltnDt = time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
		}},
		{"final before first", func(i *EnachMandateInput) {
			d := time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)
			i.FnlColltnDt = &d
		}},
	}

	for _, tc := range cases {
		in := baseInput()
		tc.mutate(&in)
		if _, err := ValidateMandateInput(in, 0, now); err == nil {
			t.Errorf("%s: expected a validation error, got none", tc.name)
		}
	}
}

func TestFixedAmountTypeAccepted(t *testing.T) {
	in := baseInput()
	in.AmountType = EnachAmountTypeFixed
	in.MaxAmt = nil
	in.ColltnAmt = f(1250.50)

	if _, err := ValidateMandateInput(in, 0, now); err != nil {
		t.Fatalf("fixed-amount mandate rejected: %v", err)
	}
}

func TestOneOffMandateNeedsNoFrequency(t *testing.T) {
	in := baseInput()
	in.SeqTp = EnachSeqTypeOneOff
	in.Frqcy = ""

	if _, err := ValidateMandateInput(in, 0, now); err != nil {
		t.Fatalf("one-off mandate rejected: %v", err)
	}
}

func TestSeqTypeDefaultsToRecurring(t *testing.T) {
	in := baseInput()
	in.SeqTp = ""

	got, err := ValidateMandateInput(in, 0, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.SeqTp != EnachSeqTypeRecurring {
		t.Errorf("seq_tp default = %q, want %q", got.SeqTp, EnachSeqTypeRecurring)
	}
}

func TestMinFirstCollectionLeadTime(t *testing.T) {
	in := baseInput()
	in.FirstColltnDt = now.AddDate(0, 0, 2)

	// A 5-day NPCI presentment lead time must reject a date 2 days out...
	if _, err := ValidateMandateInput(in, 5, now); err == nil {
		t.Error("expected the lead-time rule to reject a date 2 days out")
	}
	// ...and accept one 5 days out.
	in.FirstColltnDt = now.AddDate(0, 0, 5)
	if _, err := ValidateMandateInput(in, 5, now); err != nil {
		t.Errorf("lead-time rule rejected a compliant date: %v", err)
	}
	// Zero disables the rule entirely (the figure is still open with SBI).
	in.FirstColltnDt = now
	if _, err := ValidateMandateInput(in, 0, now); err != nil {
		t.Errorf("lead-time rule applied when disabled: %v", err)
	}
}

func TestDeriveOnUsOffUs(t *testing.T) {
	if got := DeriveOnUsOffUs("SBIN0005678"); got != EnachOnUs {
		t.Errorf("SBI IFSC classified as %q", got)
	}
	if got := DeriveOnUsOffUs("sbin0005678"); got != EnachOnUs {
		t.Errorf("lowercase SBI IFSC classified as %q", got)
	}
	if got := DeriveOnUsOffUs("HDFC0001234"); got != EnachOffUs {
		t.Errorf("non-SBI IFSC classified as %q", got)
	}
}

func TestFormatEnachDate(t *testing.T) {
	// SRGD Table 6 wants 16 characters: 2026-09-01+05:30.
	got := FormatEnachDate(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	if got != "2026-09-01+05:30" {
		t.Errorf("FormatEnachDate = %q, want 2026-09-01+05:30", got)
	}
	if len(got) != 16 {
		t.Errorf("formatted date is %d chars, SRGD specifies 16", len(got))
	}

	// A late-evening UTC timestamp must not roll the date forward when the
	// +05:30 offset is written.
	got = FormatEnachDate(time.Date(2026, 9, 1, 23, 45, 0, 0, time.UTC))
	if got != "2026-09-01+05:30" {
		t.Errorf("late-evening date shifted: %q", got)
	}

	if FormatEnachDate(time.Time{}) != "" {
		t.Error("zero time should format as empty (blank FnlColltnDt = until cancelled)")
	}
}

func TestFormatEnachAmount(t *testing.T) {
	cases := map[float64]string{1: "1.00", 2500: "2500.00", 1250.5: "1250.50", 0.05: "0.05"}
	for in, want := range cases {
		if got := FormatEnachAmount(in); got != want {
			t.Errorf("FormatEnachAmount(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestIsMandateRegistered(t *testing.T) {
	// The whole point of the predicate: SUCCESS alone is not enough.
	if IsMandateRegistered(EnachStatusSuccess, EnachVerificationNotVerified) {
		t.Error("SUCCESS without VERIFIED must not count as registered")
	}
	if IsMandateRegistered(EnachStatusSuccess, EnachVerificationMismatch) {
		t.Error("a MISMATCH must never count as registered")
	}
	if IsMandateRegistered(EnachStatusResponseReceived, EnachVerificationVerified) {
		t.Error("a provisional browser response must not count as registered")
	}
	if !IsMandateRegistered(EnachStatusSuccess, EnachVerificationVerified) {
		t.Error("SUCCESS + VERIFIED must count as registered")
	}
}

func TestIsEnachTerminal(t *testing.T) {
	terminal := []string{EnachStatusSuccess, EnachStatusFailed, EnachStatusExpired, EnachStatusRejected}
	for _, s := range terminal {
		if !IsEnachTerminal(s) {
			t.Errorf("%s should be terminal", s)
		}
	}
	nonTerminal := []string{EnachStatusInitiated, EnachStatusRedirected, EnachStatusResponseReceived, EnachStatusPending}
	for _, s := range nonTerminal {
		if IsEnachTerminal(s) {
			t.Errorf("%s should not be terminal", s)
		}
	}
}

func TestFrequencyCodeSet(t *testing.T) {
	if len(EnachFrequencies) != 9 {
		t.Errorf("expected the 9 NPCI frequency codes, got %d", len(EnachFrequencies))
	}
	for _, code := range []string{"ADHO", "INDA", "DAIL", "WEEK", "MNTH", "QURT", "MIAN", "YEAR", "BIMN"} {
		if !IsValidEnachFrequency(code) {
			t.Errorf("%s missing from the frequency set", code)
		}
	}
	if IsValidEnachFrequency("MONTH") {
		t.Error("MONTH is not an NPCI code and must be rejected")
	}
}
