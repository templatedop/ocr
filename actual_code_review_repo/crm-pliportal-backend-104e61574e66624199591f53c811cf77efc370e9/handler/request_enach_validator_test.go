package handler

import (
	"testing"

	"customer-service/core/dto"
)

// postmanBody is the exact payload that produced
// "request must implement Validator.Validate()" before the validators existed.
func postmanBody() EnachInitiateRequest {
	return EnachInitiateRequest{dto.EnachInitiateRequest{
		CustomerID:     101,
		PolicyNumber:   "PLI0001234567",
		AmountType:     "M",
		SeqTp:          "RCUR",
		Frqcy:          "MNTH",
		FirstColltnDt:  "2026-09-17",
		FnlColltnDt:    "2028-08-18",
		MaxAmt:         "2500.00",
		DebtorName:     "A B Kumar",
		DebtorAccNo:    "987654321012",
		DebtorBankIFSC: "SBIN0005678",
		DebtorBankName: "State Bank of India",
		AccountType:    "SAVINGS",
		CustomerEmail:  "a.kumar@example.com",
		CustomerMobile: "9876543210",
		ConsentGiven:   true,
		Channel:        "PORTAL",
		CreatedBy:      "101",
	}}
}

func TestInitiateValidatorAcceptsValidRequest(t *testing.T) {
	req := postmanBody()
	if err := req.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
}

func TestInitiateValidatorRejections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*EnachInitiateRequest)
	}{
		{"no customer", func(r *EnachInitiateRequest) { r.CustomerID = 0 }},
		{"no consent", func(r *EnachInitiateRequest) { r.ConsentGiven = false }},
		{"bad amount_type", func(r *EnachInitiateRequest) { r.AmountType = "X" }},
		{"no amount_type", func(r *EnachInitiateRequest) { r.AmountType = "" }},
		{"no first collection date", func(r *EnachInitiateRequest) { r.FirstColltnDt = "" }},
		{"no debtor name", func(r *EnachInitiateRequest) { r.DebtorName = "" }},
		{"debtor name too long", func(r *EnachInitiateRequest) {
			r.DebtorName = "ABCDEFGHIJABCDEFGHIJABCDEFGHIJABCDEFGHIJX"
		}},
		{"no account number", func(r *EnachInitiateRequest) { r.DebtorAccNo = "" }},
		{"short IFSC", func(r *EnachInitiateRequest) { r.DebtorBankIFSC = "SBIN000567" }},
		{"bad account type", func(r *EnachInitiateRequest) { r.AccountType = "NRE" }},
		{"no email", func(r *EnachInitiateRequest) { r.CustomerEmail = "" }},
		{"9-digit mobile", func(r *EnachInitiateRequest) { r.CustomerMobile = "987654321" }},
	}
	for _, tc := range cases {
		req := postmanBody()
		tc.mutate(&req)
		if err := req.Validate(); err == nil {
			t.Errorf("%s: expected a validation error, got none", tc.name)
		}
	}
}

// A validation error must never echo the debtor's account number back to the
// caller — error payloads get logged and screenshotted (plan §9.4).
func TestValidationErrorsNeverLeakAccountNumber(t *testing.T) {
	req := postmanBody()
	req.DebtorAccNo = "9876543210123456789012345678901234567890" // too long
	err := req.Validate()
	if err == nil {
		t.Fatal("expected a length error")
	}
	if got := err.Error(); contains(got, "98765432101234") {
		t.Errorf("account number leaked into the validation error: %s", got)
	}
}

func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

func TestOtherEnachValidators(t *testing.T) {
	if err := (&EnachVerifyRequest{RefNo: "PLIEN20260818000001"}).Validate(); err != nil {
		t.Errorf("valid verify request rejected: %v", err)
	}
	if err := (&EnachVerifyRequest{}).Validate(); err == nil {
		t.Error("verify request with no ref_no should be rejected")
	}
	if err := (&EnachGetRequest{RefNo: "PLIEN20260818000001"}).Validate(); err != nil {
		t.Errorf("valid get request rejected: %v", err)
	}
	if err := (&EnachGetRequest{}).Validate(); err == nil {
		t.Error("get request with no ref_no should be rejected")
	}
	if err := (&EnachResponseRequest{EncData: "abc"}).Validate(); err != nil {
		t.Errorf("valid response relay rejected: %v", err)
	}
	if err := (&EnachResponseRequest{}).Validate(); err == nil {
		t.Error("response relay with no encdata should be rejected")
	}
	if err := (&EnachListRequest{CustomerID: 101}).Validate(); err != nil {
		t.Errorf("valid list request rejected: %v", err)
	}
	if err := (&EnachListRequest{}).Validate(); err == nil {
		t.Error("list request with no customer_id should be rejected")
	}
	over := 500
	if err := (&EnachListRequest{CustomerID: 101, Limit: &over}).Validate(); err == nil {
		t.Error("limit above 200 should be rejected")
	}
}
