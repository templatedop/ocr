package activities

import (
	"strings"
	"testing"

	"customer-service/core/dto"
)

func indentReq(txn, amount string, app map[string]any) dto.IndentCreateRequest {
	return dto.IndentCreateRequest{TransactionID: txn, Amount: amount, FacilityID: "OFF9", AppParams: app}
}

func firstPremiumParams() map[string]any {
	return map[string]any{
		"proposal_number": "PLI-2026-1", "product_category": "PLI", "product_code": 1004,
		"office_id": 7, "created_by": 3, "issue_ho_id": 21300001,
		"mobile_number": "9876543210",
	}
}

func TestValidateAuthorizeInputs_FirstPremium(t *testing.T) {
	if err := ValidateAuthorizeInputs(indentReq("T1", "500", firstPremiumParams())); err != nil {
		t.Fatalf("valid first premium refused: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(m map[string]any)
		want   string
	}{
		{"no proposal_number", func(m map[string]any) { delete(m, "proposal_number") }, "proposal_number"},
		{"no product_category", func(m map[string]any) { delete(m, "product_category") }, "proposal_number"},
		{"no product_code", func(m map[string]any) { delete(m, "product_code") }, "product_code"},
		{"no issue_ho_id", func(m map[string]any) { delete(m, "issue_ho_id") }, "issue_ho_id"},
		{"issue_ho_id zero", func(m map[string]any) { m["issue_ho_id"] = 0 }, "issue_ho_id"},
		{"issue_ho_id text", func(m map[string]any) { m["issue_ho_id"] = "abc" }, "issue_ho_id"},
	}
	for _, c := range cases {
		m := firstPremiumParams()
		c.mutate(m)
		err := ValidateAuthorizeInputs(indentReq("T1", "500", m))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want an error mentioning %q", c.name, err, c.want)
		}
	}

	// A numeric string is accepted, as at authorize time.
	m := firstPremiumParams()
	m["issue_ho_id"] = "21300001"
	if err := ValidateAuthorizeInputs(indentReq("T1", "500", m)); err != nil {
		t.Errorf("numeric string issue_ho_id refused: %v", err)
	}
}

func TestValidateAuthorizeInputs_AmountAndAppParams(t *testing.T) {
	for _, amt := range []string{"", "abc", "0", "-5"} {
		if err := ValidateAuthorizeInputs(indentReq("T1", amt, firstPremiumParams())); err == nil {
			t.Errorf("amount %q must be refused", amt)
		}
	}
	if err := ValidateAuthorizeInputs(indentReq("T1", "500", nil)); err == nil {
		t.Error("no app_params must be refused")
	}
}

func TestValidateAuthorizeInputs_Items(t *testing.T) {
	good := func() []any {
		a, b := renewalItem("A", 100.5), renewalItem("B", 49.5)
		a["issue_ho_id"], b["issue_ho_id"] = 21300001, 21300001
		return []any{a, b}
	}
	if err := ValidateAuthorizeInputs(indentReq("T1", "150", map[string]any{"authorize_items": good(), "mobile_number": "9876543210"})); err != nil {
		t.Fatalf("valid renewal items refused: %v", err)
	}
	// issue_ho_id may come from app_params for items that do not carry their own.
	items := []any{renewalItem("A", 150)}
	if err := ValidateAuthorizeInputs(indentReq("T1", "150", map[string]any{"authorize_items": items, "issue_ho_id": 21300001, "mobile_number": "9876543210"})); err != nil {
		t.Fatalf("app_params.issue_ho_id not used: %v", err)
	}
	// Totals that do not match the amount paid.
	if err := ValidateAuthorizeInputs(indentReq("T1", "151", map[string]any{"authorize_items": good()})); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("amount mismatch must be refused, got %v", err)
	}
	// No issue_ho_id anywhere.
	noHO := []any{renewalItem("A", 150)}
	if err := ValidateAuthorizeInputs(indentReq("T1", "150", map[string]any{"authorize_items": noHO})); err == nil || !strings.Contains(err.Error(), "issue_ho_id") {
		t.Errorf("missing issue_ho_id must be refused, got %v", err)
	}
	// A malformed item.
	bad := []any{map[string]any{"policy_number": "A"}}
	if err := ValidateAuthorizeInputs(indentReq("T1", "1", map[string]any{"authorize_items": bad})); err == nil {
		t.Error("malformed item must be refused")
	}
}

func TestValidateAuthorizeInputs_NetBankingRefLength(t *testing.T) {
	// 30-character transaction_id (the PMTGW maximum) + "-" + 20-character indent id = 51 > 50.
	long := strings.Repeat("T", 30)
	if err := ValidateAuthorizeInputs(indentReq(long, "500", firstPremiumParams())); err == nil || !strings.Contains(err.Error(), "net_banking_ref") {
		t.Errorf("a transaction_id that makes net_banking_ref exceed 50 must be refused, got %v", err)
	}
	if err := ValidateAuthorizeInputs(indentReq(strings.Repeat("T", 29), "500", firstPremiumParams())); err != nil {
		t.Errorf("29 characters fit and must pass: %v", err)
	}
}

func TestValidateAuthorizeInputs_Mobile(t *testing.T) {
	refused := map[string]any{
		"missing":       nil,
		"blank":         "",
		"spaces only":   "   ",
		"5 digits":      "98765",
		"starts with 5": "5876543210",
		"letters":       "98765abcde",
		"11 digits":     "98765432101",
		"landline":      "0224567890",
	}
	for name, v := range refused {
		m := firstPremiumParams()
		if v == nil {
			delete(m, "mobile_number")
		} else {
			m["mobile_number"] = v
		}
		err := ValidateAuthorizeInputs(indentReq("T1", "500", m))
		if err == nil || !strings.Contains(err.Error(), "mobile_number") {
			t.Errorf("%s: got %v, want a mobile_number error", name, err)
		}
	}
	for _, v := range []any{"9876543210", "+91 98765 43210", "098765 43210", "919876543210", "98765-43210", float64(9876543210)} {
		m := firstPremiumParams()
		m["mobile_number"] = v
		if err := ValidateAuthorizeInputs(indentReq("T1", "500", m)); err != nil {
			t.Errorf("%v must be accepted: %v", v, err)
		}
	}
}

func TestNormalizeMobile(t *testing.T) {
	for in, want := range map[string]string{
		"9876543210":      "9876543210",
		"+91 98765 43210": "9876543210",
		"098765 43210":    "9876543210",
		"919876543210":    "9876543210",
		"1234567890":      "",
		"":                "",
	} {
		if got := normalizeMobile(in); got != want {
			t.Errorf("normalizeMobile(%q) = %q, want %q", in, got, want)
		}
	}
}
