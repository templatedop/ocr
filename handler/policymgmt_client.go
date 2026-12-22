package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	apiclient "customer-service/client"
)

// ─────────────────────────────────────────────────────────────────────────────
// Policy Management (beimspolicymgmt) outbound client.
//
// The "Get My Policies" aggregator takes policy numbers from
// customer_core.policy_customer_mapping and fetches the live, authoritative
// policy details (paid_to_date, premium, status, ...) from the Policy
// Management service so premium arrears are computed server-side against fresh
// data — never from a client/session snapshot.
// ─────────────────────────────────────────────────────────────────────────────

const (
	defaultPolicyMgmtBaseURL = "$IMSPOLICYMGMT"
	policyMgmtAPIVersion     = "/v1"
	pathPolicyDetails        = "/policies/"
	pathPolicySearch         = "/common/policies/search"
	defaultPolicyMgmtTimeout = 15 * time.Second
)

// PolicySearchRequest is the payload sent to POST /common/policies/search.
type PolicySearchRequest struct {
	PolicyNumber     string `json:"policy_number"`
	AadhaarNo        string `json:"aadhaar_no"`
	PANNo            string `json:"pan_no"`
	DateOfBirth      string `json:"date_of_birth"`
	CustomerID       string `json:"customer_id"`
	MobileNumber     string `json:"mobile_number"`
	EmailID          string `json:"emailID"`
	PolicyHolderName string `json:"policyholdername"`
}

// PolicySearchItem represents a single policy returned in data[] from POST /common/policies/search.
type PolicySearchItem struct {
	PolicyNumber          string     `json:"policy_number"`
	AadhaarNumber         string     `json:"aadhaar_number"`
	PANNumber             string     `json:"pan_number"`
	PolicyHolderFirstName string     `json:"policy_holder_first_name"`
	PolicyHolderDOB       *time.Time `json:"policyholder_dob"`
	CustomerID            int64      `json:"customer_id"`
	SumAssured            float64    `json:"sum_assured"`
	ProductCode           any        `json:"product_code"`
	CurrentPremium        float64    `json:"current_premium"`
	BillingFrequency      string     `json:"billing_frequency"`
	BillingMethod         string     `json:"billing_method"`
	AcceptanceDate        *time.Time `json:"acceptance_date"`
	MaturityDate          *time.Time `json:"maturity_date"`
	HasActiveLoan         bool       `json:"has_active_loan"`
	PolicyStatus          string     `json:"policy_status"`
	PremiumDueDate        *time.Time `json:"premium_due_date"`
	BonusAccrued          *float64   `json:"bonus_accrued"`
	NomineeName           *string    `json:"nominee_name"`
	NomineeRelationship   *string    `json:"nominee_relationship"`
}

type policySearchEnvelope struct {
	StatusCode      int                `json:"status_code"`
	StatusCodeCamel int                `json:"statusCode"`
	Success         *bool              `json:"success"`
	Message         string             `json:"message"`
	Data            []PolicySearchItem `json:"data"`
}

// PolicyMgmtDetails is the subset of the Policy Management policy-details
// response consumed by the aggregator.
type PolicyMgmtDetails struct {
	PolicyNumber     string     `json:"policy_number"`
	ProductType      string     `json:"product_type"`
	SumAssured       float64    `json:"sum_assured"`
	CurrentPremium   float64    `json:"current_premium"`
	BillingFrequency string     `json:"billing_frequency"`
	BillingMethod    string     `json:"billing_method"`
	CurrentStatus    string     `json:"current_status"`
	PaidToDate       *time.Time `json:"paid_to_date"`
	MaturityDate     *time.Time `json:"maturity_date"`
	AcceptanceDate   *time.Time `json:"acceptance_date"`
}

// policyMgmtEnvelope mirrors the outer response shape of the policy-details API.
type policyMgmtEnvelope struct {
	StatusCode int    `json:"statusCode"`
	Success    bool   `json:"success"`
	Message    string `json:"message"`
	Data       struct {
		PolicyDetails PolicyMgmtDetails `json:"policy_details"`
	} `json:"data"`
}

// policyFetchResult carries the outcome of a single per-policy fetch. Err is set
// when the live lookup failed (e.g. policy-number format mismatch → 404), so the
// caller can fall back to the mapping's cached values.
type policyFetchResult struct {
	PolicyNumber string
	Details      *PolicyMgmtDetails
	Err          error
}

func policyMgmtHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultPolicyMgmtTimeout
	}
	return &http.Client{Timeout: timeout}
}

func resolvePolicyMgmtBaseURL(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = defaultPolicyMgmtBaseURL
	}
	base = strings.TrimRight(base, "/")
	// Rancher supplies only the host/context (e.g. .../beimspolicymgmt); the API
	// version prefix is added here so both forms of IMSPOLICYMGMT work.
	if !strings.HasSuffix(base, policyMgmtAPIVersion) {
		base += policyMgmtAPIVersion
	}
	return base
}

// fetchPolicyDetails calls GET {baseURL}/policies/{policy_number} and returns the
// parsed subset. The policy number is passed through as stored in the mapping;
// a non-2xx (typically 404 on a format mismatch) surfaces as an error so the
// caller can fall back to cached mapping data.
func fetchPolicyDetails(ctx context.Context, client *http.Client, baseURL, policyNumber string) (*PolicyMgmtDetails, error) {
	url := resolvePolicyMgmtBaseURL(baseURL) + pathPolicyDetails + strings.TrimSpace(policyNumber)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("fetchPolicyDetails: create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetchPolicyDetails: HTTP GET failed for %s: %w", policyNumber, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("fetchPolicyDetails: policy %s returned status %d", policyNumber, resp.StatusCode)
	}

	var env policyMgmtEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("fetchPolicyDetails: decode response for %s: %w", policyNumber, err)
	}
	if !env.Success {
		return nil, fmt.Errorf("fetchPolicyDetails: policy %s not successful: %s", policyNumber, env.Message)
	}
	details := env.Data.PolicyDetails
	return &details, nil
}

// fetchPoliciesConcurrently fans out one fetchPolicyDetails call per policy
// number in parallel, keeping token/CORS concerns server-side. Failed fetches
// are returned with Err set (not dropped) so the caller can fall back to cached
// mapping values and still include the policy in the response.
func fetchPoliciesConcurrently(ctx context.Context, client *http.Client, baseURL string, policyNumbers []string) map[string]policyFetchResult {
	results := make(map[string]policyFetchResult, len(policyNumbers))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, pn := range policyNumbers {
		pn := strings.TrimSpace(pn)
		if pn == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			details, err := fetchPolicyDetails(ctx, client, baseURL, pn)
			if err != nil {
				log.Error(ctx, "fetchPoliciesConcurrently: %v", err)
			}
			mu.Lock()
			results[pn] = policyFetchResult{PolicyNumber: pn, Details: details, Err: err}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return results
}

// SearchPoliciesByCustomerID calls POST {baseURL}/common/policies/search with the given customer_id.
func SearchPoliciesByCustomerID(ctx context.Context, client *http.Client, baseURL string, customerID int64) ([]PolicySearchItem, error) {
	url := resolvePolicyMgmtBaseURL(baseURL) + pathPolicySearch

	reqPayload := PolicySearchRequest{
		CustomerID:       strconv.FormatInt(customerID, 10),
		PolicyNumber:     "",
		AadhaarNo:        "",
		PANNo:            "",
		DateOfBirth:      "",
		MobileNumber:     "",
		EmailID:          "",
		PolicyHolderName: "",
	}

	bodyBytes, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, fmt.Errorf("SearchPoliciesByCustomerID: marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("SearchPoliciesByCustomerID: create request: %w", err)
	}
	apiclient.ForwardUserID(ctx, req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("SearchPoliciesByCustomerID: HTTP POST failed for customer %d: %w", customerID, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("SearchPoliciesByCustomerID: customer %d returned status %d", customerID, resp.StatusCode)
	}

	var env policySearchEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("SearchPoliciesByCustomerID: decode response for customer %d: %w", customerID, err)
	}
	if env.Success != nil && !*env.Success {
		return nil, fmt.Errorf("SearchPoliciesByCustomerID: customer %d search failed: %s", customerID, env.Message)
	}

	return env.Data, nil
}
