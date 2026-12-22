package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	apiclient "customer-service/client"
)

// ─────────────────────────────────────────────────────────────────────────────
// Policy Services (beimspolicyservices) outbound client for bonus calculation.
// ─────────────────────────────────────────────────────────────────────────────

const (
	pathPolicyServicesCalculateBonus = "/calculate-bonus"
	defaultPolicyServicesTimeout     = 15 * time.Second
)

// PolicyServicesBonusData represents the data payload returned by
// GET /beimspolicyservices/v1/calculate-bonus?policy_number={policy_number}.
type PolicyServicesBonusData struct {
	PolicyNumber  string  `json:"policy_number"`
	ProductCode   string  `json:"product_code"`
	PolicyCode    string  `json:"policy_code"`
	SumAssured    float64 `json:"sum_assured"`
	InceptionDate string  `json:"inception_date"`
	MaturityDate  string  `json:"maturity_date"`
	PaidToDate    string  `json:"paid_to_date"`
	IsPaidUp      bool    `json:"is_paid_up"`
	AccruedBonus  float64 `json:"accrued_bonus"`
	TerminalBonus float64 `json:"terminal_bonus"`
	TotalBonus    float64 `json:"total_bonus"`
}

type policyServicesBonusEnvelope struct {
	StatusCode int                     `json:"status_code"`
	Success    bool                    `json:"success"`
	Message    string                  `json:"message"`
	Data       PolicyServicesBonusData `json:"data"`
}

type policyServicesBonusFetchResult struct {
	PolicyNumber string
	Data         *PolicyServicesBonusData
	Err          error
}

func policyServicesHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultPolicyServicesTimeout
	}
	return &http.Client{Timeout: timeout}
}

// resolvePolicyServicesBaseURL requires an explicit, non-empty base URL from
// config and normalizes it with a trailing /v1 so both .../beimspolicyservices
// and .../beimspolicyservices/v1 work consistently.
func resolvePolicyServicesBaseURL(base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return "", fmt.Errorf("policyservices base URL is not configured (set policyservices.baseurl)")
	}
	return apiclient.EnsureAPIVersion(base), nil
}

func buildCalculateBonusURL(baseURL, policyNumber string) (string, error) {
	base, err := resolvePolicyServicesBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(base + pathPolicyServicesCalculateBonus)
	if err != nil {
		return "", fmt.Errorf("parse calculate-bonus URL: %w", err)
	}
	q := u.Query()
	q.Set("policy_number", strings.TrimSpace(policyNumber))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func fetchPolicyServicesBonusDetails(ctx context.Context, client *http.Client, baseURL, policyNumber string) (*PolicyServicesBonusData, error) {
	pn := strings.TrimSpace(policyNumber)
	if pn == "" {
		return nil, fmt.Errorf("fetchPolicyServicesBonusDetails: policy_number is required")
	}

	reqURL, err := buildCalculateBonusURL(baseURL, pn)
	if err != nil {
		return nil, fmt.Errorf("fetchPolicyServicesBonusDetails: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("fetchPolicyServicesBonusDetails: create request: %w", err)
	}
	apiclient.ForwardUserID(ctx, req)
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetchPolicyServicesBonusDetails: HTTP GET failed for %s: %w", pn, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("fetchPolicyServicesBonusDetails: policy %s returned status %d", pn, resp.StatusCode)
	}

	var env policyServicesBonusEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		return nil, fmt.Errorf("fetchPolicyServicesBonusDetails: decode response for %s: %w", pn, err)
	}

	if env.StatusCode != 200 || !env.Success {
		return nil, fmt.Errorf("fetchPolicyServicesBonusDetails: policy %s not successful (status_code=%d): %s", pn, env.StatusCode, env.Message)
	}

	return &env.Data, nil
}

func fetchPolicyServicesBonusConcurrently(ctx context.Context, client *http.Client, baseURL string, policyNumbers []string) map[string]policyServicesBonusFetchResult {
	results := make(map[string]policyServicesBonusFetchResult, len(policyNumbers))
	seen := make(map[string]struct{}, len(policyNumbers))
	var mu sync.Mutex
	var wg sync.WaitGroup

	for _, rawPN := range policyNumbers {
		pn := strings.TrimSpace(rawPN)
		if pn == "" {
			continue
		}
		if _, ok := seen[pn]; ok {
			continue
		}
		seen[pn] = struct{}{}

		wg.Add(1)
		go func(policyNo string) {
			defer wg.Done()
			data, err := fetchPolicyServicesBonusDetails(ctx, client, baseURL, policyNo)
			if err != nil {
				log.Error(ctx, "fetchPolicyServicesBonusConcurrently: %v", err)
			}
			mu.Lock()
			results[policyNo] = policyServicesBonusFetchResult{PolicyNumber: policyNo, Data: data, Err: err}
			mu.Unlock()
		}(pn)
	}
	wg.Wait()
	return results
}
