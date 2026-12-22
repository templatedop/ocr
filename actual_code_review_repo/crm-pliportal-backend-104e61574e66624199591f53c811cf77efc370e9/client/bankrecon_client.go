package client

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// bebankreconciliation client — CDDO bank master (IFSC -> bank / branch).
//
//	GET {baseurl}/cddo-bankmaster/{ifsc_code}
//
// baseurl is `bebankreconciliation.baseurl` (ends in /v1).
// ─────────────────────────────────────────────────────────────────────────────

const (
	defaultBankReconBaseURL = "https://dev.cept.gov.in/bebankreconciliation/v1"
	defaultBankReconTimeout = 15 * time.Second
	bankReconServiceName    = "bebankreconciliation"
)

// BankReconClient calls the bebankreconciliation bank-master endpoint.
type BankReconClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewBankReconClient constructs the client from bebankreconciliation configuration.
func NewBankReconClient(baseURL string, timeout time.Duration) *BankReconClient {
	if timeout <= 0 {
		timeout = defaultBankReconTimeout
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultBankReconBaseURL
	}
	return &BankReconClient{
		BaseURL:    baseURL,
		HTTPClient: newPooledHTTPClient(timeout),
	}
}

// GetCDDOBankByIFSC looks up bank and branch for an IFSC code. The caller is
// expected to pass a normalised (trimmed, upper-case) code.
func (c *BankReconClient) GetCDDOBankByIFSC(ctx context.Context, ifscCode string) (*UpstreamEnvelope, error) {
	return getUpstreamJSON(ctx, c.HTTPClient, bankReconServiceName, "cddo-bankmaster",
		c.BaseURL+"/cddo-bankmaster/"+url.PathEscape(ifscCode))
}
