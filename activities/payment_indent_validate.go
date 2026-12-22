package activities

import (
	"encoding/json"
	"fmt"
	"strings"

	"customer-service/core/domain"
	"customer-service/core/dto"
)

// placeholderIndentID stands in for the PMTGW indent id while an indent request
// is validated: the indent does not exist yet. It has the length of a real one
// (20 characters), so the net_banking_ref length check still means something.
const placeholderIndentID = "00000000000000000000"

// ValidateAuthorizeInputs reports, BEFORE any indent exists, why a payment for
// req could not be booked in beimscollections once the customer has paid.
//
// AuthorizeCollectionActivity builds the collection items only after PMTGW has
// confirmed the money. Anything wrong with them at that point (no proposal
// number, no issue_ho_id, totals that do not add up, a malformed item) leaves a
// customer who has paid with nothing booked, and the only way out is a refund.
// Running the same builder here turns that into a refusal at the start, when it
// costs the customer nothing.
//
// It uses buildAuthorizeItems itself, so the two can never disagree about what is
// valid, and adds one rule that builder leaves to beimscollections: a CP
// collection needs a positive issue_ho_id (400 "issue_ho_id must be a positive
// integer for CP authorize"). app_params that cannot be read completely are
// treated the way the authorize step treats them: whatever did decode is used
// and the builder judges what is missing.
//
// It also requires a valid Indian mobile number in app_params.mobile_number
// (10 digits starting 6-9; +91 or a leading 0 is accepted). The number is where
// payment and refund SMS go, and a payment started without one can never tell the
// customer what happened to their money.
func ValidateAuthorizeInputs(req dto.IndentCreateRequest) error {
	amount, err := parseAmount(req.Amount)
	if err != nil {
		return fmt.Errorf("invalid amount %q: %w", req.Amount, err)
	}

	var p authorizeAppParams
	if raw, mErr := json.Marshal(req.AppParams); mErr == nil {
		_ = json.Unmarshal(raw, &p)
	}

	txn := &domain.PaymentTransaction{FacilityID: req.FacilityID}
	items, err := buildAuthorizeItems(p, txn, amount, req.TransactionID, placeholderIndentID)
	if err != nil {
		return err
	}

	for i, it := range items {
		channel, _ := it["channel_code"].(string)
		channel = strings.ToUpper(strings.TrimSpace(channel))
		if channel != "" && channel != "CP" {
			continue
		}
		if n, ok := wholeNumber(it["issue_ho_id"]); !ok || n <= 0 {
			return fmt.Errorf("collection item %d needs a positive issue_ho_id (the proposal's CPC office id), in the item or in app_params.issue_ho_id", i)
		}
	}

	if normalizeMobile(appParamString(req.AppParams, "mobile_number")) == "" {
		return fmt.Errorf("a valid 10-digit mobile_number is required in app_params (payment and refund updates are sent to it)")
	}
	return nil
}

// normalizeMobile returns the 10-digit Indian mobile number inside raw, or "" when
// there is none. Non-digits are dropped, then a 91 prefix (12 digits) or a leading
// 0 (11 digits) is removed; what is left must be 10 digits starting 6-9. The
// frontend applies the same rule (src/lib/mobile-number.js).
func normalizeMobile(raw string) string {
	var d strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			d.WriteRune(r)
		}
	}
	s := d.String()
	switch {
	case len(s) == 12 && strings.HasPrefix(s, "91"):
		s = s[2:]
	case len(s) == 11 && strings.HasPrefix(s, "0"):
		s = s[1:]
	}
	if len(s) == 10 && s[0] >= '6' && s[0] <= '9' {
		return s
	}
	return ""
}
