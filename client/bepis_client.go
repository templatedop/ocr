package client

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// bepis client — employee / advisor details.
//
//	GET {baseurl}/advisor-emp-details/{employee_id}
//
// baseurl is `bepis.baseurl` (ends in /v1). Used by the billing-change (pay
// recovery) journey to validate the employee ID a customer enters.
// ─────────────────────────────────────────────────────────────────────────────

const (
	defaultBepisBaseURL = "https://dev.cept.gov.in/bepis/v1"
	defaultBepisTimeout = 15 * time.Second
)

// BepisClient calls the bepis employee-details endpoint.
type BepisClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewBepisClient constructs the client from bepis configuration.
func NewBepisClient(baseURL string, timeout time.Duration) *BepisClient {
	if timeout <= 0 {
		timeout = defaultBepisTimeout
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultBepisBaseURL
	}
	return &BepisClient{BaseURL: baseURL, HTTPClient: newPooledHTTPClient(timeout)}
}

// GetAdvisorEmpDetails returns the employee/advisor record for an employee ID.
func (c *BepisClient) GetAdvisorEmpDetails(ctx context.Context, employeeID string) (*UpstreamEnvelope, error) {
	return getUpstreamJSON(ctx, c.HTTPClient, "bepis", "advisor-emp-details",
		c.BaseURL+"/advisor-emp-details/"+url.PathEscape(employeeID))
}
