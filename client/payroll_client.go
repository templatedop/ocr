// Package client — bepayroll outbound client.
//
// Used by the Form 121 EMPLOYEE journey (handler/form_121.go,
// verifyEmployeePAN): the PAN entered on the declaration is compared with the
// PAN payroll holds for the employee_id before the request is created.
//
//	GET {payroll.baseurl}/bank-details/{employee_id}
//	X-API-Key: {payroll.apikey}
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"
)

// ErrPayrollEmployeeNotFound is returned when payroll has no record for the
// employee_id: HTTP 404, or a 2xx response whose data array is empty.
var ErrPayrollEmployeeNotFound = errors.New("employee not found in payroll")

// PayrollClient calls the bepayroll service.
type PayrollClient struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

// NewPayrollClient constructs the client from the `payroll` config block.
//
// The transport connects DIRECTLY to in-cluster service names
// (*.svc.cluster.local, *.svc) and uses the environment proxy for everything
// else. With the default transport, an in-cluster payroll URL would be handed
// to the egress proxy (HTTP_PROXY), which cannot resolve cluster DNS — the
// Squid ERR_DNS_FAIL seen with the agent client on imstest.
func NewPayrollClient(baseURL, apiKey string, timeout time.Duration) *PayrollClient {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = func(r *http.Request) (*url.URL, error) {
		host := r.URL.Hostname()
		if strings.HasSuffix(host, ".svc.cluster.local") || strings.HasSuffix(host, ".svc") {
			return nil, nil // in-cluster service: never via the egress proxy
		}
		return http.ProxyFromEnvironment(r)
	}
	return &PayrollClient{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		APIKey:     apiKey,
		HTTPClient: &http.Client{Timeout: timeout, Transport: transport},
	}
}

// PayrollBankDetail is one element of data[] in the bank-details response.
type PayrollBankDetail struct {
	EmployeeID    int64  `json:"employee_id"`
	BankAccNo     string `json:"bank_acc_no"`
	IFSCCode      string `json:"ifsc_code"`
	IsActive      bool   `json:"is_active"`
	IsPOSB        bool   `json:"is_posb"`
	BankDetailsID int64  `json:"bank_details_id"`
	BankType      string `json:"bank_type"`
	BankName      string `json:"bank_name"`
	PANNumber     string `json:"pan_number"`
	MobileNo      string `json:"mobile_no"`
}

// PayrollBankDetailsResponse is the GET /bank-details/{employee_id} envelope.
type PayrollBankDetailsResponse struct {
	StatusCode int                 `json:"status_code"`
	Success    bool                `json:"success"`
	Message    string              `json:"message"`
	Name       string              `json:"name"`   // e.g. "PATTABIRAMAN M(10049912)"
	Office     string              `json:"office"` // e.g. "CEPT(41280001)"
	Post       string              `json:"post"`
	Data       []PayrollBankDetail `json:"data"`
}

// GetEmployeeBankDetails fetches the payroll bank-details record(s) for an
// employee. Returns ErrPayrollEmployeeNotFound when payroll has no record;
// any other error means the service could not be consulted.
func (c *PayrollClient) GetEmployeeBankDetails(ctx context.Context, employeeID int64) (*PayrollBankDetailsResponse, error) {
	if c.BaseURL == "" {
		return nil, fmt.Errorf("payroll service base URL is not configured (payroll.baseurl)")
	}

	endpoint := c.BaseURL
	if !strings.HasSuffix(endpoint, "/v1") {
		endpoint += "/v1"
	}
	endpoint += "/bank-details/" + strconv.FormatInt(employeeID, 10)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create payroll bank-details request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	if c.APIKey != "" {
		httpReq.Header.Set("X-API-Key", c.APIKey)
	}

	log.Info(ctx, "Calling payroll bank-details at %s for employee_id=%d", endpoint, employeeID)

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("payroll bank-details request failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("failed to read payroll bank-details response: %w", err)
	}

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrPayrollEmployeeNotFound
	}
	// Status is checked BEFORE decoding: a proxy or gateway error page is not
	// JSON, and decoding it first hides the real failure behind a parse error.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("payroll bank-details returned HTTP %d: %s", resp.StatusCode, payrollBodySnippet(body))
	}

	var out PayrollBankDetailsResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("invalid payroll bank-details response (HTTP %d): %w: %s", resp.StatusCode, err, payrollBodySnippet(body))
	}
	if len(out.Data) == 0 {
		return nil, ErrPayrollEmployeeNotFound
	}
	return &out, nil
}

// payrollBodySnippet trims a response body for error messages and logs.
func payrollBodySnippet(body []byte) string {
	const max = 300
	s := strings.TrimSpace(string(body))
	if len(s) > max {
		return s[:max] + "..."
	}
	return s
}
