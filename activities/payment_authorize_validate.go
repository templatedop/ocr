package activities

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Collection types beimscollections accepts on /v1/collections/authorize.
const (
	collectionInitial     = "INITIAL"
	collectionRenewal     = "RENEWAL"
	collectionLoanPartial = "LOAN_PARTIAL"
	collectionLoanFull    = "LOAN_FULL"
)

// renewalAmountFields must be present and numeric on a RENEWAL item. base_amount
// is checked separately (it must be > 0); every field here must be >= 0.
var renewalAmountFields = []string{
	"advance_amount", "first_year_preimium", "renewal_amount", "rebate_amount",
	"cgst_amount", "sgst_amount", "late_fee",
}

// normalizeAndValidateAuthorizeItem enforces the verified beimscollections
// contract for ONE item, by collection_type, and normalises the few fields the
// contract fixes. It runs after the server-owned fields (payment_method,
// net_banking_ref, channel, bank, offices) are set, so a refusal here means the
// client built the item wrongly — retrying the same row can never fix it, and
// finding out now costs nothing, whereas IMS refusing the batch happens AFTER
// the customer has paid.
//
//   - INITIAL      first premium, identified by proposal_number.
//   - RENEWAL      identified by policy_number; the full premium breakdown.
//   - LOAN_PARTIAL / LOAN_FULL
//     identified by policy_number; slim shape — loan_principal +
//     loan_interest = total_payable, no premium breakdown.
//
// index is the item's position, used only in the error text.
func normalizeAndValidateAuthorizeItem(index int, it map[string]any) error {
	ct, _ := it["collection_type"].(string)
	ct = strings.ToUpper(strings.TrimSpace(ct))
	switch ct {
	case collectionInitial, collectionRenewal, collectionLoanPartial, collectionLoanFull:
		it["collection_type"] = ct
	default:
		return fmt.Errorf("authorize_items[%d] has unsupported collection_type %q (want INITIAL, RENEWAL, LOAN_PARTIAL or LOAN_FULL)", index, ct)
	}

	for _, k := range []string{"channel_code", "created_by", "office_id", "payment_method", "net_banking_ref"} {
		if blankAny(it[k]) {
			return fmt.Errorf("authorize_items[%d] (%s) is missing %s", index, ct, k)
		}
	}

	total, ok := toFloat(it["total_payable"])
	if !ok || total <= 0 {
		return fmt.Errorf("authorize_items[%d] (%s) needs a total_payable greater than 0", index, ct)
	}

	if ct == collectionInitial {
		if blankAny(it["proposal_number"]) {
			return fmt.Errorf("authorize_items[%d] (INITIAL) is missing proposal_number", index)
		}
		// IMS answers 422 "ProductCode is required for INITIAL authorize" without it.
		if n, ok := wholeNumber(it["product_code"]); !ok || n <= 0 {
			return fmt.Errorf("authorize_items[%d] (INITIAL) needs a numeric product_code", index)
		}
		it["product_code"], _ = wholeNumber(it["product_code"])
	} else if blankAny(it["policy_number"]) {
		return fmt.Errorf("authorize_items[%d] (%s) is missing policy_number", index, ct)
	}

	switch ct {
	case collectionRenewal:
		if err := validateRenewalItem(index, it); err != nil {
			return err
		}
	case collectionLoanPartial, collectionLoanFull:
		if err := validateLoanItem(index, ct, it, total); err != nil {
			return err
		}
	}
	return nil
}

func validateRenewalItem(index int, it map[string]any) error {
	if base, ok := toFloat(it["base_amount"]); !ok || base <= 0 {
		return fmt.Errorf("authorize_items[%d] (RENEWAL) needs a base_amount greater than 0", index)
	}
	for _, k := range renewalAmountFields {
		if v, ok := toFloat(it[k]); !ok || v < 0 {
			return fmt.Errorf("authorize_items[%d] (RENEWAL) needs %s as a number >= 0", index, k)
		}
	}
	return nil
}

func validateLoanItem(index int, ct string, it map[string]any, total float64) error {
	principal, okP := toFloat(it["loan_principal"])
	interest, okI := toFloat(it["loan_interest"])
	if !okP || principal < 0 {
		return fmt.Errorf("authorize_items[%d] (%s) needs loan_principal as a number >= 0", index, ct)
	}
	if !okI || interest < 0 {
		return fmt.Errorf("authorize_items[%d] (%s) needs loan_interest as a number >= 0", index, ct)
	}
	if math.Abs(principal+interest-total) > authorizeAmountTolerance {
		return fmt.Errorf("authorize_items[%d] (%s) loan_principal %.2f + loan_interest %.2f does not equal total_payable %.2f", index, ct, principal, interest, total)
	}
	if blankAny(it["expected_status"]) {
		it["expected_status"] = "ACTIVE"
	}
	return nil
}

// wholeNumber reads v as an integer that fits int32, the width IMS binds.
func wholeNumber(v any) (int, bool) {
	var f float64
	switch n := v.(type) {
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil {
			return 0, false
		}
		f = parsed
	default:
		parsed, ok := toFloat(v)
		if !ok {
			return 0, false
		}
		f = parsed
	}
	if f != math.Trunc(f) || f > math.MaxInt32 || f < math.MinInt32 {
		return 0, false
	}
	return int(f), true
}
