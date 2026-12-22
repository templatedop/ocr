package handler

import (
	"strings"

	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	resp "customer-service/handler/response"
)

// ─────────────────────────────────────────────────────────────────────────────
// Customer search for the UI — POST /v1/customer/search (plain path only).
//
// Same search as SearchCustomer, with the result shaped for the UI form, which
// treats the name and address_line1 / city / state / pincode as mandatory.
// The first two shapings below apply to eKYC customers ONLY; a non-eKYC
// customer's name and addresses are returned exactly as stored:
//
//   - eKYC customer: first_name holds the full name ("First Middle Last",
//     blanks skipped); middle_name and last_name are returned empty.
//   - eKYC customer: address fallback, within the same address only (never
//     from another of the customer's addresses): address_line1 <- address_line2
//     <- village; city <- district <- mandal. A field with nothing to fall back
//     on stays blank.
//   - eKYC customer: a COMMUNICATION address still missing any of
//     address_line1 / city / state / pincode is left out of the response.
//   - a customer left with no address gets one entry with empty fields, so the
//     UI always has an object. No value is made up.
//
// Only the response is changed, after the shared builder ran: the /cp, /ap,
// /cg and /crm search routes, GET /customer/mobile, GET /customer/search/:id
// and the policy mapping details endpoints are not affected.
// ─────────────────────────────────────────────────────────────────────────────

// SearchCustomerForUI handles POST /v1/customer/search.
func (h *PolicyMappingHandler) SearchCustomerForUI(sctx *serverRoute.Context, req CustomerSearchRequest) (*resp.CustomerSearchListResponse, error) {
	out, err := h.SearchCustomer(sctx, req)
	if err != nil || out == nil {
		return out, err
	}
	for i := range out.Data {
		shapeSearchResultForUI(&out.Data[i])
	}
	return out, nil
}

// shapeSearchResultForUI applies the full-name and address fallbacks above.
func shapeSearchResultForUI(r *resp.PolicyCustomerMappingFullDetailsResult) {
	c := &r.Customer

	if c.Ekyc {
		// eKYC only: full name in first_name.
		var parts []string
		for _, p := range []string{c.FisrtName, c.MiddleName, c.LastName} {
			if p = strings.TrimSpace(p); p != "" {
				parts = append(parts, p)
			}
		}
		c.FisrtName = strings.Join(parts, " ")
		c.MiddleName = ""
		c.LastName = ""

		// eKYC only: fallbacks within each address only.
		for i := range c.Address {
			a := &c.Address[i]
			fillBlank(&a.Line1, a.Line2, a.Village)
			fillBlank(&a.City, a.District, a.Mandal)
		}

		// eKYC: drop an incomplete COMMUNICATION address.
		kept := c.Address[:0]
		for _, a := range c.Address {
			if strings.EqualFold(strings.TrimSpace(a.AddressType), "COMMUNICATION") && !hasMandatoryAddressFields(a) {
				continue
			}
			kept = append(kept, a)
		}
		c.Address = kept
	}
	if len(c.Address) == 0 {
		c.Address = []resp.AddressDetails{{}}
	}
}

// hasMandatoryAddressFields reports whether address_line1, city, state and
// pincode are all filled.
func hasMandatoryAddressFields(a resp.AddressDetails) bool {
	for _, v := range []string{a.Line1, a.City, a.State, a.Pincode} {
		if strings.TrimSpace(v) == "" {
			return false
		}
	}
	return true
}

// fillBlank sets *dst to the first non-blank candidate when *dst is blank.
func fillBlank(dst *string, candidates ...string) {
	if strings.TrimSpace(*dst) != "" {
		return
	}
	for _, c := range candidates {
		if strings.TrimSpace(c) != "" {
			*dst = strings.TrimSpace(c)
			return
		}
	}
}
