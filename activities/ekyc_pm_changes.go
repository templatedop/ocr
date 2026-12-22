package activities

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"go.temporal.io/sdk/activity"

	"customer-service/core/dto"
	"customer-service/repo/postgres"
)

// EKYCPMChangesInput is the input of EKYCChangesForPM.
type EKYCPMChangesInput struct {
	CustomerID int64                   `json:"customer_id"`
	Input      dto.CustomerCreateInput `json:"input"`
}

// EKYCPMChangesResult is what an eKYC update would change in Policy
// Management's copy of the customer. Payload holds the NEW values of the changed
// parts only (EKYC_UPDATE outcome_payload); it is empty when nothing changed.
// Previous values are never returned, so they stay out of workflow history.
type EKYCPMChangesResult struct {
	Changed      bool            `json:"changed"`
	ChangedParts []string        `json:"changed_parts,omitempty"` // name, address:PERMANENT
	Payload      json.RawMessage `json:"payload,omitempty"`
}

// EKYCChangesForPM compares the eKYC request with the customer's current data
// and returns only the parts that differ. Run it BEFORE UpdateCustomerMaster /
// UpdateCustomerDetails; afterwards the stored data already equals the request.
func (a *Activities) EKYCChangesForPM(ctx context.Context, in EKYCPMChangesInput) (*EKYCPMChangesResult, error) {
	st, err := a.customerRepo.GetEKYCComparableState(ctx, in.CustomerID)
	if err != nil {
		return nil, fmt.Errorf("EKYCChangesForPM: %w", err)
	}
	payload, parts := DiffEKYCPMPayload(BuildEKYCPMPayload(in.Input), st)
	res := &EKYCPMChangesResult{Changed: len(parts) > 0, ChangedParts: parts}
	if res.Changed {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("EKYCChangesForPM: marshal: %w", err)
		}
		res.Payload = raw
	}
	activity.GetLogger(ctx).Info("EKYCChangesForPM", "customer_id", in.CustomerID, "changed_parts", parts)
	return res, nil
}

// BuildEKYCPMPayload builds the full EKYC_UPDATE outcome_payload from the eKYC
// request — the same values UpdateCustomerMaster / UpdateCustomerDetails write:
//
//	salutation, first_name, middle_name, last_name
//	addresses: [{address_type, address_line1, address_line2, city, district, state, pincode}]
//
// An eKYC update changes only the name and the PERMANENT address, so nothing
// else (contacts, PAN, other address types) is included.
//
// Only the PERMANENT address is included: it is the only address an eKYC
// update changes. Pure function: safe in workflow code.
func BuildEKYCPMPayload(input dto.CustomerCreateInput) map[string]interface{} {
	p := map[string]interface{}{}

	if id := input.Identity; strings.TrimSpace(id.FirstName) != "" {
		p["salutation"] = strings.TrimSpace(id.Salutation)
		p["first_name"] = strings.TrimSpace(id.FirstName)
		p["middle_name"] = strings.TrimSpace(id.MiddleName)
		p["last_name"] = strings.TrimSpace(id.LastName)
	}

	// One entry per address type; a later entry of the same type wins, as it
	// does in UpdateCustomerDetails.
	var order []string
	byType := map[string]map[string]interface{}{}
	for _, a := range input.Addresses {
		t := strings.ToUpper(strings.TrimSpace(a.AddressType))
		if t != "PERMANENT" {
			continue
		}
		addr := map[string]interface{}{
			"address_type":  t,
			"address_line1": a.Line1,
			"address_line2": a.Line2,
			"city":          a.City,
			"district":      a.District,
			"state":         a.State,
		}
		if pin, err := strconv.Atoi(strings.TrimSpace(a.PinCode)); err == nil {
			addr["pincode"] = pin
		}
		if _, seen := byType[t]; !seen {
			order = append(order, t)
		}
		byType[t] = addr
	}
	if len(order) > 0 {
		addrs := make([]map[string]interface{}, 0, len(order))
		for _, t := range order {
			addrs = append(addrs, byType[t])
		}
		p["addresses"] = addrs
	}

	return p
}

// DiffEKYCPMPayload keeps only the parts of a BuildEKYCPMPayload payload that
// differ from the stored state, and names them. Text compares trimmed and
// case-insensitive; the PAN compares by hash.
//
//   - name: all four name keys go together when any one differs (PM clears a
//     missing middle / last name, so a partial set would wipe them).
//   - address: per address type; an address with no stored row of that type
//     counts as changed.
func DiffEKYCPMPayload(full map[string]interface{}, st *postgres.EKYCComparableState) (map[string]interface{}, []string) {
	out := map[string]interface{}{}
	var parts []string
	str := func(k string) string { s, _ := full[k].(string); return s }

	if _, ok := full["first_name"]; ok {
		if !same(str("salutation"), st.Salutation) || !same(str("first_name"), st.FirstName) ||
			!same(str("middle_name"), st.MiddleName) || !same(str("last_name"), st.LastName) {
			for _, k := range []string{"salutation", "first_name", "middle_name", "last_name"} {
				out[k] = full[k]
			}
			parts = append(parts, "name")
		}
	}

	if addrs, ok := full["addresses"].([]map[string]interface{}); ok {
		var changed []map[string]interface{}
		for _, a := range addrs {
			t, _ := a["address_type"].(string)
			s := func(k string) string { v, _ := a[k].(string); return v }
			pin := ""
			if v, ok := a["pincode"].(int); ok {
				pin = strconv.Itoa(v)
			}
			cur, exists := st.Addresses[t]
			if !exists || !same(s("address_line1"), cur.Line1) || !same(s("address_line2"), cur.Line2) ||
				!same(s("city"), cur.City) || !same(s("district"), cur.District) ||
				!same(s("state"), cur.State) || !same(pin, cur.PinCode) {
				changed = append(changed, a)
				parts = append(parts, "address:"+t)
			}
		}
		if len(changed) > 0 {
			out["addresses"] = changed
		}
	}

	return out, parts
}

// same compares two stored text values trimmed and case-insensitively.
func same(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
