package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// beimspolicyissue client — office lookup.
//
//	GET {baseurl}/office?office_id={office_id}
//
// baseurl is `beimspolicyissue.baseurl` (ends in /v1). Backs the portal
// wrapper GET /v1/office (handler/policy_issue_office.go). The upstream reply
// is a flat object (no `data` key), so decodeUpstreamEnvelope hands back the
// whole body as Data.
// ─────────────────────────────────────────────────────────────────────────────

const (
	defaultPolicyIssueBaseURL = "https://dev.cept.gov.in/beimspolicyissue/v1"
	// The dev office lookup has been seen taking ~10s, so allow more than the
	// 15s used by the other reference-data clients.
	defaultPolicyIssueTimeout = 20 * time.Second
)

// PolicyIssueClient calls the beimspolicyissue office endpoint.
type PolicyIssueClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewPolicyIssueClient constructs the client from beimspolicyissue configuration.
func NewPolicyIssueClient(baseURL string, timeout time.Duration) *PolicyIssueClient {
	if timeout <= 0 {
		timeout = defaultPolicyIssueTimeout
	}
	baseURL = EnsureAPIVersion(baseURL) // code appends only /office
	if baseURL == "" {
		baseURL = defaultPolicyIssueBaseURL
	}
	return &PolicyIssueClient{BaseURL: baseURL, HTTPClient: newPooledHTTPClient(timeout)}
}

// GetOffice returns the office record (office, HO, division and circle) for an
// office ID.
func (c *PolicyIssueClient) GetOffice(ctx context.Context, officeID int64) (*UpstreamEnvelope, error) {
	v := url.Values{}
	v.Set("office_id", strconv.FormatInt(officeID, 10))
	return getUpstreamJSON(ctx, c.HTTPClient, "beimspolicyissue", "office",
		c.BaseURL+"/office?"+v.Encode())
}
