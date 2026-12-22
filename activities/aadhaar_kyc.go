// Package activities — shared AUA/KUA (UIDAI) HTTP helpers for the Aadhaar-based NFS flows.
//
// Flow shared by Aadhaar address change (WF-NFS-001) and Aadhaar name change (WF-NFS-003):
//
//	reference_key (customer_identity) -> vault by-reference-key -> UID -> otp-gen -> otp-kyc
//
// BR-NFS-010: demographic fields that must never be persisted (dob, photo, careOf) are not
// modelled here.
package activities

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// AUA/KUA base URL — captured from config key "aadhaar.baseurl". The three
// endpoint paths below are appended to it. Falls back to defaultAadhaarBaseURL
// when the config value is empty.
const (
	defaultAadhaarBaseURL = "https://dopauth.indiapost.gov.in/api/aua-kua"

	pathAadhaarVaultUID = "/vault/uid/by-reference-key"
	pathAadhaarOTPGen   = "/otp-gen"
	pathAadhaarOTPKYC   = "/otp-kyc"

	defaultAadhaarConsentText = "I hereby consent to the use of my Aadhaar details for the purpose of identity verification and update."

	defaultAadharClientId  = "darpan"
	defaultAadharSecretKey = "DOPAUAUVeduks6i5sK05MfeIQzJ4fFigbpwe03T21NNzSYzZ4JJRlpAoVznshvFm"
)

// resolveAadhaarBaseURL returns the configured Aadhaar AUA/KUA base URL with any
// trailing slash trimmed, or the default base URL when base is empty.
func resolveAadhaarBaseURL(base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = defaultAadhaarBaseURL
	}
	return strings.TrimRight(base, "/")
}

// AadhaarKYCResponse is the subset of the AUA/KUA otp-kyc response consumed by NFS flows.
type AadhaarKYCResponse struct {
	ReferenceKey    string `json:"referenceKey"`
	Name            string `json:"name"`
	House           string `json:"house"`
	Street          string `json:"street"`
	LandMark        string `json:"landMark"`
	Locality        string `json:"locality"`
	VillageTownCity string `json:"villageTownCity"`
	District        string `json:"district"`
	SubDistrict     string `json:"subDistrict"`
	State           string `json:"state"`
	Country         string `json:"country"`
	Pincode         string `json:"pincode"`
	PostOffice      string `json:"postOffice"`
}

var defaultAadhaarClient = &http.Client{
	Timeout: 60 * time.Second,
	Transport: &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 20,
		IdleConnTimeout:     90 * time.Second,
		TLSHandshakeTimeout: 15 * time.Second,
	},
}

func aadhaarHTTPClient() *http.Client {
	return defaultAadhaarClient
}

// resolveAadhaarUID exchanges a vault reference_key for the customer's UID.
// GET {vaultURL}/{referenceKey} -> { "uid": "<uid>" }
func resolveAadhaarUID(ctx context.Context, baseURL, clientID, clientSecret, referenceKey string) (string, error) {
	url := resolveAadhaarBaseURL(baseURL) + pathAadhaarVaultUID + "/" + referenceKey

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("resolveAadhaarUID: create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	if clientID != "" {
		req.Header.Set("client_id", clientID)
		req.Header.Set("client-id", clientID)
	}
	if clientSecret != "" {
		req.Header.Set("client_secret", clientSecret)
		req.Header.Set("client-secret", clientSecret)
	}

	resp, err := aadhaarHTTPClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("resolveAadhaarUID: HTTP GET failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("resolveAadhaarUID: API returned status %d", resp.StatusCode)
	}

	var out struct {
		UID string `json:"uid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("resolveAadhaarUID: decode response: %w", err)
	}
	if out.UID == "" {
		return "", fmt.Errorf("resolveAadhaarUID: empty uid in vault response")
	}
	return out.UID, nil
}

// generateAadhaarOTP calls otp-gen for a UID and returns the UIDAI txn id.
func generateAadhaarOTP(ctx context.Context, baseURL, clientID, clientSecret, uid string) (string, error) {
	otpGenURL := resolveAadhaarBaseURL(baseURL) + pathAadhaarOTPGen

	payload, err := json.Marshal(map[string]string{"uidType": "uid", "uid": uid})
	if err != nil {
		return "", fmt.Errorf("generateAadhaarOTP: marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, otpGenURL, bytes.NewBuffer(payload))
	if err != nil {
		return "", fmt.Errorf("generateAadhaarOTP: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	if clientID != "" {
		req.Header.Set("client_id", clientID)
		req.Header.Set("client-id", clientID)
	}
	if clientSecret != "" {
		req.Header.Set("client_secret", clientSecret)
		req.Header.Set("client-secret", clientSecret)
	}

	resp, err := aadhaarHTTPClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("generateAadhaarOTP: HTTP POST failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("generateAadhaarOTP: API returned status %d", resp.StatusCode)
	}

	var out struct {
		Status  string      `json:"status"`
		Txn     string      `json:"txn"`
		Err     interface{} `json:"err"`
		ErrDesc string      `json:"errDesc"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("generateAadhaarOTP: decode response: %w", err)
	}
	if out.Status != "SUCCESS" {
		return "", fmt.Errorf("generateAadhaarOTP: API error: %v - %s", out.Err, out.ErrDesc)
	}
	return out.Txn, nil
}

// verifyAadhaarOTPKYC calls otp-kyc with uid+otp+txn and returns the demographic payload.
func verifyAadhaarOTPKYC(ctx context.Context, baseURL, clientID, clientSecret, uid, otp, txn, consentText string) (*AadhaarKYCResponse, error) {
	otpKycURL := resolveAadhaarBaseURL(baseURL) + pathAadhaarOTPKYC
	if consentText == "" {
		consentText = defaultAadhaarConsentText
	}

	payload, err := json.Marshal(map[string]interface{}{
		"uid":         uid,
		"uidType":     "uid",
		"otp":         otp,
		"txn":         txn,
		"consent":     true,
		"consentText": consentText,
	})
	if err != nil {
		return nil, fmt.Errorf("verifyAadhaarOTPKYC: marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, otpKycURL, bytes.NewBuffer(payload))
	if err != nil {
		return nil, fmt.Errorf("verifyAadhaarOTPKYC: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	clientID = strings.TrimSpace(clientID)
	clientSecret = strings.TrimSpace(clientSecret)
	if clientID != "" {
		req.Header.Set("client_id", clientID)
		req.Header.Set("client-id", clientID)
	}
	if clientSecret != "" {
		req.Header.Set("client_secret", clientSecret)
		req.Header.Set("client-secret", clientSecret)
	}

	resp, err := aadhaarHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("verifyAadhaarOTPKYC: HTTP POST failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("verifyAadhaarOTPKYC: API returned status %d", resp.StatusCode)
	}

	var out AadhaarKYCResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("verifyAadhaarOTPKYC: decode response: %w", err)
	}
	return &out, nil
}

// joinNonEmpty joins the trimmed, non-empty parts with sep.
func joinNonEmpty(sep string, parts ...string) string {
	var nonEmpty []string
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			nonEmpty = append(nonEmpty, s)
		}
	}
	return strings.Join(nonEmpty, sep)
}
