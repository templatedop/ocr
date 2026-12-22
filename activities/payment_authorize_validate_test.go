package activities

import (
	"strings"
	"testing"
)

// renewalItem is the verified beimscollections RENEWAL item (see
// docs/PMTGW_Backend_Implementation.md §10a-contract) for one policy.
func renewalItem(policy string, total float64) map[string]any {
	return map[string]any{
		"channel_code": "CP", "collection_type": "RENEWAL",
		"base_amount": total, "advance_amount": 0.0, "first_year_preimium": total,
		"excess_premium": 0.0, "renewal_amount": total, "rebate_amount": 0.0,
		"cgst_amount": 0.0, "sgst_amount": 0.0, "late_fee": 0.0, "arrears_amount": 0.0,
		"total_payable": total, "office_id": "21300001", "circle_office_id": "21300001",
		"created_by": "10036042", "payment_method": "ONLINE",
		"net_banking_ref": "NBK", "net_banking_bank": "SBI",
		"remarks": "Renewal", "policy_number": policy,
		"agent_code": nil, "sp_group_id": nil,
		"from_month": "2026-08-01", "to_month": "2026-08-31",
	}
}

// loanItem is the verified LOAN_PARTIAL / LOAN_FULL item.
func loanItem(ct string, principal, interest float64) map[string]any {
	return map[string]any{
		"channel_code": "CP", "collection_type": ct, "created_by": "10041060",
		"expected_status": "ACTIVE", "loan_interest": interest, "loan_principal": principal,
		"office_id": "41280001", "payment_method": "ONLINE",
		"net_banking_ref": "PMUAUOWJ7M54Q", "net_banking_bank": "SBI",
		"policy_number": "PLI-2026-568910", "total_payable": principal + interest,
	}
}

func initialItem() map[string]any {
	return map[string]any{
		"channel_code": "CP", "collection_type": "INITIAL", "proposal_number": "PLI-2026-00000851",
		"product_code": "1001", "total_payable": 2500.0, "office_id": "21300001",
		"created_by": "10036042", "payment_method": "ONLINE", "net_banking_ref": "NBK",
	}
}

func TestValidate_VerifiedPayloadsPass(t *testing.T) {
	for name, it := range map[string]map[string]any{
		"renewal":      renewalItem("PLI-2026-568910", 2500),
		"loan partial": loanItem("LOAN_PARTIAL", 0, 100),
		"loan full":    loanItem("LOAN_FULL", 900, 100),
		"initial":      initialItem(),
	} {
		if err := normalizeAndValidateAuthorizeItem(0, it); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestValidate_UnsupportedCollectionType(t *testing.T) {
	it := renewalItem("A", 10)
	it["collection_type"] = "LOAN" // the old frontend value; IMS knows LOAN_PARTIAL / LOAN_FULL
	if err := normalizeAndValidateAuthorizeItem(0, it); err == nil || !strings.Contains(err.Error(), "unsupported collection_type") {
		t.Fatalf("got %v", err)
	}
	if err := normalizeAndValidateAuthorizeItem(0, map[string]any{}); err == nil {
		t.Fatal("missing collection_type must fail")
	}
}

func TestValidate_Common(t *testing.T) {
	for _, k := range []string{"channel_code", "created_by", "office_id", "payment_method", "net_banking_ref", "policy_number"} {
		it := loanItem("LOAN_PARTIAL", 0, 100)
		delete(it, k)
		if err := normalizeAndValidateAuthorizeItem(0, it); err == nil {
			t.Fatalf("missing %s must fail", k)
		}
	}
	it := loanItem("LOAN_PARTIAL", 0, 100)
	it["total_payable"] = 0.0
	if err := normalizeAndValidateAuthorizeItem(0, it); err == nil {
		t.Fatal("total_payable 0 must fail")
	}
}

func TestValidate_Renewal(t *testing.T) {
	it := renewalItem("A", 10)
	it["base_amount"] = 0.0
	if err := normalizeAndValidateAuthorizeItem(0, it); err == nil {
		t.Fatal("base_amount must be > 0")
	}
	for _, k := range renewalAmountFields {
		bad := renewalItem("A", 10)
		bad[k] = -1.0
		if err := normalizeAndValidateAuthorizeItem(0, bad); err == nil {
			t.Fatalf("%s < 0 must fail", k)
		}
		missing := renewalItem("A", 10)
		delete(missing, k)
		if err := normalizeAndValidateAuthorizeItem(0, missing); err == nil {
			t.Fatalf("missing %s must fail", k)
		}
	}
	// agent_code, sp_group_id and product_code are NOT policed on a renewal: IMS
	// accepted both the null form and the live-verified one (agent_code set,
	// product_code "WLA"), so they pass through untouched.
	ok := renewalItem("A", 10)
	ok["agent_code"], ok["sp_group_id"], ok["product_code"] = "501", "12001", "WLA"
	if err := normalizeAndValidateAuthorizeItem(0, ok); err != nil {
		t.Fatal(err)
	}
	if ok["agent_code"] != "501" || ok["sp_group_id"] != "12001" || ok["product_code"] != "WLA" {
		t.Fatalf("renewal pass-through fields were altered: %v", ok)
	}
}

func TestValidate_Loan(t *testing.T) {
	it := loanItem("LOAN_PARTIAL", 50, 100)
	it["total_payable"] = 100.0 // 50 + 100 != 100
	if err := normalizeAndValidateAuthorizeItem(0, it); err == nil || !strings.Contains(err.Error(), "does not equal total_payable") {
		t.Fatalf("got %v", err)
	}
	neg := loanItem("LOAN_FULL", 10, 5)
	neg["loan_principal"] = -10.0
	neg["total_payable"] = -5.0
	if err := normalizeAndValidateAuthorizeItem(0, neg); err == nil {
		t.Fatal("negative principal must fail")
	}
	missing := loanItem("LOAN_PARTIAL", 0, 100)
	delete(missing, "loan_interest")
	if err := normalizeAndValidateAuthorizeItem(0, missing); err == nil {
		t.Fatal("missing loan_interest must fail")
	}
	d := loanItem("LOAN_PARTIAL", 0, 100)
	delete(d, "expected_status")
	if err := normalizeAndValidateAuthorizeItem(0, d); err != nil || d["expected_status"] != "ACTIVE" {
		t.Fatalf("expected_status must default to ACTIVE: %v %v", err, d["expected_status"])
	}
}

func TestValidate_Initial(t *testing.T) {
	it := initialItem()
	delete(it, "proposal_number")
	if err := normalizeAndValidateAuthorizeItem(0, it); err == nil {
		t.Fatal("proposal_number required")
	}
	it = initialItem()
	it["product_code"] = ""
	if err := normalizeAndValidateAuthorizeItem(0, it); err == nil {
		t.Fatal("product_code required for INITIAL")
	}
	it = initialItem()
	if err := normalizeAndValidateAuthorizeItem(0, it); err != nil || it["product_code"] != 1001 {
		t.Fatalf("numeric string product_code becomes int: %v %#v", err, it["product_code"])
	}
}

// The user's verified LOAN_PARTIAL payload, end to end through buildAuthorizeItems:
// the server still owns payment_method and net_banking_ref.
func TestBuildItems_LoanPartialVerifiedPayload(t *testing.T) {
	it := loanItem("LOAN_PARTIAL", 0, 100)
	it["net_banking_ref"] = "client-supplied"
	items, err := buildAuthorizeItems(authorizeAppParams{AuthorizeItems: []map[string]any{it}}, txnFor(), 100, "T1", "IND1")
	if err != nil || len(items) != 1 {
		t.Fatalf("err=%v items=%v", err, items)
	}
	if items[0]["net_banking_ref"] != "T1-IND1" || items[0]["payment_method"] != "ONLINE" || items[0]["loan_interest"] != 100.0 {
		t.Fatalf("bad item %v", items[0])
	}
}

func TestBuildItems_ValidationFailureStopsBeforeIMS(t *testing.T) {
	it := loanItem("LOAN_PARTIAL", 50, 100)
	it["total_payable"] = 100.0
	if _, err := buildAuthorizeItems(authorizeAppParams{AuthorizeItems: []map[string]any{it}}, txnFor(), 100, "T1", "I1"); err == nil {
		t.Fatal("an item that breaks the contract must fail before IMS is called")
	}
}
