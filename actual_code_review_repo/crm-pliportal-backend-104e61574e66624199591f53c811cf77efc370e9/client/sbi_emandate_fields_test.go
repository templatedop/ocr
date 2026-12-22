package client

import (
	"strings"
	"testing"

	"customer-service/core/domain"
	"customer-service/utils/sbicrypto"
)

func baseParams() EnachMandateRequestParams {
	return EnachMandateRequestParams{
		RefNo:          "PLIEN20260817000123",
		ID:             "123456789012345678",
		UtilCode:       "123456789012345678",
		UtilName:       "DOP PLI",
		CatCode:        "U004",
		CatDesc:        "Insurance Premium",
		CreditorName:   "Department of Posts - PLI",
		CreditorAccNo:  "123456789012345678",
		Amount:         "1",
		AmountType:     domain.EnachAmountTypeMaximum,
		SeqTp:          domain.EnachSeqTypeRecurring,
		Frqcy:          "MNTH",
		FrstColltnDt:   "2026-09-01+05:30",
		MaxAmt:         "2500.00",
		DebtorName:     "A B Kumar",
		DebtorAccNo:    "987654321012",
		DebtorIFSC:     "SBIN0005678",
		AccountType:    domain.EnachAccountTypeSavings,
		CustomerEmail:  "a.kumar@example.com",
		CustomerMobile: "9876543210",
	}
}

func names(t *testing.T) map[string]string {
	t.Helper()
	n, err := EnachFieldNames("")
	if err != nil {
		t.Fatalf("EnachFieldNames: %v", err)
	}
	return n
}

// The checksum is computed over the concatenated string exactly as sent, so the
// field ORDER is part of the contract with SBI. This test is what fails if
// someone reorders BuildEnachMandateFields for readability.
func TestBuildMandateFieldsOrder(t *testing.T) {
	fields := BuildEnachMandateFields(baseParams(), names(t))

	got := make([]string, 0, len(fields))
	for _, f := range fields {
		got = append(got, f.Name)
	}

	want := []string{
		"ref_no", "amount", "amount_type", "ID", "UtilCode", "CatCode", "CatDesc", "Name",
		"SeqTp", "Frqcy", "FrstColltnDt", "FnlColltnDt", "MaxAmt",
		"Debtor Name", "Debtor AccNo", "Debtor Bank IFSC", "Creditor Name", "Creditor AccNo",
		"Customer email address", "Customer phone/mobile no", "Account Type",
		"Utility Name",
	}

	if len(got) != len(want) {
		t.Fatalf("field count = %d, want %d\ngot:  %v\nwant: %v", len(got), len(want), got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("field %d = %q, want %q", i, got[i], want[i])
		}
	}
}

// merchant_code is posted in clear beside encdata and is EXCLUDED from the
// checksum (plan §4.1). Including it would invalidate every request.
func TestMerchantCodeNeverInPipeString(t *testing.T) {
	s := sbicrypto.BuildPipeString(BuildEnachMandateFields(baseParams(), names(t)))
	if strings.Contains(strings.ToLower(s), "merchant_code") {
		t.Errorf("merchant_code must not appear in the checksummed request string: %s", s)
	}
}

// FnlColltnDt is sent EMPTY rather than omitted, because blank carries the
// documented meaning "debit until cancelled".
func TestBlankFinalCollectionDateIsSent(t *testing.T) {
	s := sbicrypto.BuildPipeString(BuildEnachMandateFields(baseParams(), names(t)))
	if !strings.Contains(s, "FnlColltnDt=|") {
		t.Errorf("expected an empty FnlColltnDt segment to be present: %s", s)
	}
}

// Exactly one of ColltnAmt / MaxAmt applies, per amount_type.
func TestOnlyTheApplicableAmountIsSent(t *testing.T) {
	maxParams := baseParams()
	s := sbicrypto.BuildPipeString(BuildEnachMandateFields(maxParams, names(t)))
	if strings.Contains(s, "ColltnAmt=") {
		t.Errorf("ColltnAmt must not be sent for amount_type=M: %s", s)
	}
	if !strings.Contains(s, "MaxAmt=2500.00") {
		t.Errorf("MaxAmt missing: %s", s)
	}

	fixed := baseParams()
	fixed.AmountType = domain.EnachAmountTypeFixed
	fixed.MaxAmt = ""
	fixed.ColltnAmt = "1250.50"
	s = sbicrypto.BuildPipeString(BuildEnachMandateFields(fixed, names(t)))
	if strings.Contains(s, "MaxAmt=") {
		t.Errorf("MaxAmt must not be sent for amount_type=F: %s", s)
	}
	if !strings.Contains(s, "ColltnAmt=1250.50") {
		t.Errorf("ColltnAmt missing: %s", s)
	}
}

// Frqcy is mandatory for RCUR and meaningless for a one-off mandate.
func TestFrequencyOmittedForOneOff(t *testing.T) {
	p := baseParams()
	p.SeqTp = domain.EnachSeqTypeOneOff
	p.Frqcy = "MNTH" // set but must not be sent

	s := sbicrypto.BuildPipeString(BuildEnachMandateFields(p, names(t)))
	if strings.Contains(s, "Frqcy=") {
		t.Errorf("Frqcy must not be sent for a one-off mandate: %s", s)
	}
}

func TestReturnURLOnlyWhenEnabled(t *testing.T) {
	p := baseParams()
	p.ReturnURL = "https://dev.cept.gov.in/pli-customer/api/enach/return"

	p.IncludeReturnURL = false
	if s := sbicrypto.BuildPipeString(BuildEnachMandateFields(p, names(t))); strings.Contains(s, "returnurl=") {
		t.Errorf("returnurl must be omitted when IncludeReturnURL is false: %s", s)
	}

	p.IncludeReturnURL = true
	if s := sbicrypto.BuildPipeString(BuildEnachMandateFields(p, names(t))); !strings.Contains(s, "returnurl=https://") {
		t.Errorf("returnurl missing when IncludeReturnURL is true")
	}
}

func TestOptionalUtilNameOmittedWhenBlank(t *testing.T) {
	p := baseParams()
	p.UtilName = ""
	if s := sbicrypto.BuildPipeString(BuildEnachMandateFields(p, names(t))); strings.Contains(s, "Utility Name=") {
		t.Errorf("blank Utility Name should be omitted: %s", s)
	}
}

// ─── Double Verification request shapes (SRGD Tables 10 and 11) ─────────────

func TestDVFieldsTable10WithResponse(t *testing.T) {
	fields := BuildEnachDVFields("PLIEN1", "123456789012345", "1.00", names(t))
	if len(fields) != 3 {
		t.Fatalf("Table 10 shape should carry 3 fields, got %d: %+v", len(fields), fields)
	}
	if fields[0].Name != "sbi_ref_no" {
		t.Errorf("sbi_ref_no must come first in the Table 10 shape: %+v", fields)
	}
}

func TestDVFieldsTable11NoResponse(t *testing.T) {
	// The reconciler's case: no browser response was ever received.
	fields := BuildEnachDVFields("PLIEN1", "", "1.00", names(t))
	if len(fields) != 2 {
		t.Fatalf("Table 11 shape should carry 2 fields, got %d: %+v", len(fields), fields)
	}
	for _, f := range fields {
		if f.Name == "sbi_ref_no" {
			t.Error("sbi_ref_no must be absent from the Table 11 shape")
		}
	}
}

// ─── field-name overrides (plan §11.1) ─────────────────────────────────────

func TestFieldNameOverride(t *testing.T) {
	n, err := EnachFieldNames("debtor_acc_no=DebtorAccNo, debtor_ifsc=DebtorBankIFSC")
	if err != nil {
		t.Fatalf("EnachFieldNames: %v", err)
	}
	if n[EnachFieldDebtorAccNo] != "DebtorAccNo" {
		t.Errorf("override not applied: %q", n[EnachFieldDebtorAccNo])
	}
	if n[EnachFieldDebtorIFSC] != "DebtorBankIFSC" {
		t.Errorf("override not applied: %q", n[EnachFieldDebtorIFSC])
	}
	// Untouched keys keep their defaults.
	if n[EnachFieldRefNo] != "ref_no" {
		t.Errorf("unrelated field changed: %q", n[EnachFieldRefNo])
	}

	// The override must actually reach the wire.
	p := baseParams()
	s := sbicrypto.BuildPipeString(BuildEnachMandateFields(p, n))
	if !strings.Contains(s, "DebtorAccNo=987654321012") {
		t.Errorf("overridden wire name not used: %s", s)
	}
	if strings.Contains(s, "Debtor AccNo=") {
		t.Errorf("default wire name still present after override: %s", s)
	}
}

// A typo in a deployment config must fail loudly, not silently do nothing —
// that is how a "we corrected the field name" change quietly fails to apply.
func TestFieldNameOverrideRejectsUnknownKey(t *testing.T) {
	if _, err := EnachFieldNames("debtor_account=DebtorAccNo"); err == nil {
		t.Error("expected an error for an unknown logical field key")
	}
	if _, err := EnachFieldNames("debtor_acc_no"); err == nil {
		t.Error("expected an error for a malformed pair")
	}
	if _, err := EnachFieldNames("debtor_acc_no="); err == nil {
		t.Error("expected an error for an empty wire name")
	}
	// Empty and whitespace-only overrides are fine — they just mean "defaults".
	if _, err := EnachFieldNames("   "); err != nil {
		t.Errorf("blank override should be accepted: %v", err)
	}
	if _, err := EnachFieldNames("debtor_acc_no=X,,"); err != nil {
		t.Errorf("trailing empty segments should be tolerated: %v", err)
	}
}

// A built request string must always carry a verifiable checksum.
func TestBuiltRequestChecksumVerifies(t *testing.T) {
	plain := sbicrypto.AppendChecksum(sbicrypto.BuildPipeString(BuildEnachMandateFields(baseParams(), names(t))))
	if !sbicrypto.VerifyChecksum(plain) {
		t.Error("a freshly built request string failed its own checksum verification")
	}
}
