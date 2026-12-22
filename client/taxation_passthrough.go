package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// GetDeductorsByOfficeRaw calls GET {taxation.baseurl}/deductor/by-office?office_id=
// and returns the envelope with `data` (the deductor list) untouched.
//
// GetDeductorByOffice (taxation_client.go) picks one ACTIVE record for the UIN
// flow; this variant backs the portal wrapper GET /v1/deductor/by-office, whose
// caller (Form 121) reads the whole list itself.
func (c *TaxationClient) GetDeductorsByOfficeRaw(ctx context.Context, officeID int64) (*UpstreamEnvelope, error) {
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	v := url.Values{}
	v.Set("office_id", strconv.FormatInt(officeID, 10))
	return getUpstreamJSON(ctx, httpClient, "betaxation", "deductor/by-office",
		c.BaseURL+"/deductor/by-office?"+v.Encode())
}
