// Package handler provides HTTP handlers for the Customer NFS service.
// Handler: AadhaarOTPHandler — thin wrapper over the UIDAI AUA/KUA otp-gen endpoint.
//
// AO-001: POST /aadhaar/otp-gen — generates an Aadhaar OTP for a given UID/VID.
//
// This wrapper exists so the portal/UI can trigger OTP generation through this
// service (consistent auth, logging, CORS and error envelope) instead of calling
// the upstream UIDAI endpoint directly. It returns the upstream txn id plus the
// masked mobile/email so the UI can show where the OTP was sent. No demographic
// data is requested or returned here (BR-NFS-010).
package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/core/port"
	resp "customer-service/handler/response"
)

const (
	pathOTPGen        = "/otp-gen"
	pathOTPKYC        = "/otp-kyc"
	aadhaarOTPTimeout = 60 * time.Second

	// maxAadhaarResponseBytes caps how much of an upstream response is read
	// before decoding, so a proxy error page cannot be slurped whole.
	maxAadhaarResponseBytes = 1 << 20

	// defaultAadhaarConsentText is recorded with UIDAI when the caller omits one.
	defaultAadhaarConsentText = "I hereby consent to the use of my Aadhaar details for the purpose of identity verification and update."
)

// errAadhaarNotConfigured marks a failure caused by missing configuration
// rather than by the upstream gateway, so the handler can answer 500 (our
// deployment is wrong) instead of 502 (the gateway is unreachable).
//
// There are deliberately NO built-in defaults for the base URL or the AUA/KUA
// credentials. The previous defaults ("darpan" plus a secret baked into this
// file, and a base URL on a different host than every configs/*.yaml) meant a
// container that failed to load its config did not fail — it silently
// authenticated as a different AUA against a different host, which is
// indistinguishable from the outside from a credentials rejection. Missing
// configuration must be loud.
var errAadhaarNotConfigured = errors.New("aadhaar gateway is not configured")

// AadhaarOTPHandler wraps the upstream UIDAI otp-gen endpoint.
type AadhaarOTPHandler struct {
	*serverHandler.Base

	cfg    *config.Config
	client *http.Client
}

// NewAadhaarOTPHandler constructs the handler and wires dependencies via Uber FX.
func NewAadhaarOTPHandler(cfg *config.Config) *AadhaarOTPHandler {
	base := serverHandler.New("AadhaarOTP").
		SetPrefix("/v1").
		AddPrefix("")
	return &AadhaarOTPHandler{
		Base:   base,
		cfg:    cfg,
		client: newAadhaarHTTPClient(),
	}
}

// newAadhaarHTTPClient mirrors the client the NFS Aadhaar activities use
// (activities/aadhaar_kyc.go), deliberately including its *unset* Proxy field.
//
// http.DefaultTransport — what &http.Client{Timeout: ...} falls back to — sets
// Proxy: http.ProxyFromEnvironment, so it routes through HTTPS_PROXY whenever
// the container defines one. The DOP gateway is an internal host: if it is not
// in NO_PROXY, that proxy cannot reach it and every call from this handler
// fails, while the activities path (explicit Transport, Proxy nil) connects
// directly and succeeds. That asymmetry is invisible locally, where no proxy
// env var is set. An explicit Transport here removes the variable.
func newAadhaarHTTPClient() *http.Client {
	return &http.Client{
		Timeout: aadhaarOTPTimeout,
		Transport: &http.Transport{
			// Proxy intentionally unset (nil) — connect directly.
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 20,
			IdleConnTimeout:     90 * time.Second,
			TLSHandshakeTimeout: 15 * time.Second,
		},
	}
}

// readAadhaarResponse applies the HTTP status check both call sites used to
// skip, then decodes the body into out.
//
// Previously the response went straight into json.Decode regardless of status,
// so a 401 or a proxy's error page was parsed as if it were the success
// payload: otp-gen surfaced it as a misleading 422 "generation failed", and
// otp-kyc (empty status, empty err) passed its failure check and returned 200
// with a blank referenceKey. The status now leads.
//
// Only error bodies (>=400) are quoted back — a successful otp-kyc body carries
// demographics and must never reach a log or an error string (BR-NFS-010).
func readAadhaarResponse(httpResp *http.Response, label string, out any) error {
	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxAadhaarResponseBytes))
	if err != nil {
		return fmt.Errorf("%s: reading response (status %d): %w", label, httpResp.StatusCode, err)
	}
	if httpResp.StatusCode >= 400 {
		return fmt.Errorf("%s: gateway returned status %d: %s", label, httpResp.StatusCode, errorBodySnippet(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s: gateway returned status %d with a body that is not the expected JSON (%d bytes)",
			label, httpResp.StatusCode, len(body))
	}
	return nil
}

// errorBodySnippet collapses an upstream error body to one short line.
func errorBodySnippet(body []byte) string {
	s := strings.Join(strings.Fields(string(body)), " ")
	if s == "" {
		return "<empty body>"
	}
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// Routes registers the Aadhaar OTP-gen wrapper route.
func (h *AadhaarOTPHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/aadhaar/otp-gen", h.GenerateOTP).Name("Generate Aadhaar OTP").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPGen(h.cfg)),
		serverRoute.POST("/cp/aadhaar/otp-gen", h.GenerateOTP).Name("Generate Aadhaar OTP (CP)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPGen(h.cfg)),
		serverRoute.POST("/ap/aadhaar/otp-gen", h.GenerateOTP).Name("Generate Aadhaar OTP (AP)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPGen(h.cfg)),
		serverRoute.POST("/cg/aadhaar/otp-gen", h.GenerateOTP).Name("Generate Aadhaar OTP (CG)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPGen(h.cfg)),
		serverRoute.POST("/crm/aadhaar/otp-gen", h.GenerateOTP).Name("Generate Aadhaar OTP").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPGen(h.cfg)),
		serverRoute.POST("/aadhaar/otp-kyc", h.VerifyOTPKYC).Name("Verify Aadhaar OTP (eKYC)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPKYC(h.cfg)),
		serverRoute.POST("/cp/aadhaar/otp-kyc", h.VerifyOTPKYC).Name("Verify Aadhaar OTP (eKYC) (CP)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPKYC(h.cfg)),
		serverRoute.POST("/ap/aadhaar/otp-kyc", h.VerifyOTPKYC).Name("Verify Aadhaar OTP (eKYC) (AP)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPKYC(h.cfg)),
		serverRoute.POST("/cg/aadhaar/otp-kyc", h.VerifyOTPKYC).Name("Verify Aadhaar OTP (eKYC) (CG)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPKYC(h.cfg)),
		serverRoute.POST("/crm/aadhaar/otp-kyc", h.VerifyOTPKYC).Name("Verify Aadhaar OTP (eKYC)").UserId("user_id").
			RateLimit("10").
			DependsOn(port.AadhaarOTPKYC(h.cfg)),
	}
}

// upstreamOTPGenResponse mirrors the raw UIDAI AUA/KUA otp-gen response.
type upstreamOTPGenResponse struct {
	Status       string `json:"status"`
	UIDType      string `json:"uidType"`
	Code         string `json:"code"`
	Err          string `json:"err"`
	ErrDesc      string `json:"errDesc"`
	Txn          string `json:"txn"`
	Ts           string `json:"ts"`
	MaskedMobile string `json:"maskedMobile"`
	MaskedEmail  string `json:"maskedEmail"`
}

// GenerateOTP handles POST /v1/aadhaar/otp-gen.
// It forwards the request to the upstream otp-gen endpoint and returns the
// transaction id and masked contact info in the standard response envelope.
func (h *AadhaarOTPHandler) GenerateOTP(
	sctx *serverRoute.Context,
	req GenerateAadhaarOTPRequest,
) (*resp.AadhaarOTPGenResponse, error) {
	uidType := strings.TrimSpace(req.UIDType)
	if uidType == "" {
		uidType = "uid"
	}

	out, err := h.callOTPGen(sctx.Ctx, req.UID, uidType)
	if err != nil {
		// A misconfigured deployment is our fault, not the gateway's: answer
		// 500 and name the missing key instead of blaming the upstream.
		if errors.Is(err, errAadhaarNotConfigured) {
			log.Error(sctx.Ctx, "GenerateOTP: %v", err)
			return nil, &apierrors.AppError{Code: 500, Message: err.Error()}
		}
		log.Error(sctx.Ctx, "GenerateOTP: upstream call failed: %v", err)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: fmt.Sprintf("failed to reach Aadhaar OTP service: %v", err),
		}
	}

	if !strings.EqualFold(out.Status, "SUCCESS") {
		msg := strings.TrimSpace(out.ErrDesc)
		if msg == "" {
			msg = "Aadhaar OTP generation failed"
		}
		log.Error(sctx.Ctx, "GenerateOTP: upstream returned non-success: status=%s err=%s desc=%s", out.Status, out.Err, out.ErrDesc)
		return nil, &apierrors.AppError{Code: 422, Message: msg}
	}

	return resp.NewAadhaarOTPGenResponse(resp.AadhaarOTPGenData{
		Status:       out.Status,
		UIDType:      out.UIDType,
		Code:         out.Code,
		Txn:          out.Txn,
		Ts:           out.Ts,
		MaskedMobile: out.MaskedMobile,
		MaskedEmail:  out.MaskedEmail,
	}), nil
}

// callOTPGen performs the upstream POST {baseurl}/otp-gen request.
func (h *AadhaarOTPHandler) callOTPGen(ctx context.Context, uid, uidType string) (*upstreamOTPGenResponse, error) {
	base, err := h.resolveBaseURL()
	if err != nil {
		return nil, err
	}
	clientID, clientSecret, err := h.aadhaarCredentials()
	if err != nil {
		return nil, err
	}
	url := base + pathOTPGen

	payload, err := json.Marshal(map[string]string{"uidType": uidType, "uid": uid})
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	setAadhaarAuthHeaders(httpReq, clientID, clientSecret)

	httpResp, err := h.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("otp-gen: POST %s: %w", url, err)
	}
	defer httpResp.Body.Close()

	var out upstreamOTPGenResponse
	if err := readAadhaarResponse(httpResp, "otp-gen", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// upstreamOTPKYCResponse mirrors the raw UIDAI AUA/KUA otp-kyc response.
// BR-NFS-010: dob/photo/careOf are intentionally not modelled and never read.
type upstreamOTPKYCResponse struct {
	Status          string  `json:"status"`
	Err             string  `json:"err"`
	ErrDesc         string  `json:"errDesc"`
	ReferenceKey    string  `json:"referenceKey"`
	Photo           string  `json:"photo"`
	Name            string  `json:"name"`
	Gender          string  `json:"gender"`
	DOB             string  `json:"dob"`
	CareOf          string  `json:"careOf"`
	House           string  `json:"house"`
	Street          string  `json:"street"`
	LandMark        string  `json:"landMark"`
	Locality        string  `json:"locality"`
	VillageTownCity string  `json:"villageTownCity"`
	District        string  `json:"district"`
	SubDistrict     string  `json:"subDistrict"`
	State           string  `json:"state"`
	Country         *string `json:"country"`
	Pincode         string  `json:"pincode"`
	PostOffice      string  `json:"postOffice"`
	Skey            string  `json:"skey"`
}

// VerifyOTPKYC handles POST /v1/aadhaar/otp-kyc.
// It forwards uid+otp+txn (with consent) to the upstream otp-kyc endpoint and
// returns the eKYC demographic payload. No demographic data is persisted here.
func (h *AadhaarOTPHandler) VerifyOTPKYC(
	sctx *serverRoute.Context,
	req VerifyAadhaarOTPKYCRequest,
) (*resp.AadhaarOTPKYCResponse, error) {
	// Consent is mandatory and must be explicitly true.
	if req.Consent == nil || !*req.Consent {
		return nil, &apierrors.AppError{Code: 422, Message: "consent is required and must be true"}
	}

	uidType := strings.TrimSpace(req.UIDType)
	if uidType == "" {
		uidType = "uid"
	}

	consentText := strings.TrimSpace(req.ConsentText)
	if consentText == "" {
		consentText = strings.TrimSpace(h.cfg.GetString("aadhaar.consenttext"))
	}
	if consentText == "" {
		consentText = defaultAadhaarConsentText
	}

	out, err := h.callOTPKYC(sctx.Ctx, req.UID, uidType, req.OTP, req.Txn, consentText)
	if err != nil {
		if errors.Is(err, errAadhaarNotConfigured) {
			log.Error(sctx.Ctx, "VerifyOTPKYC: %v", err)
			return nil, &apierrors.AppError{Code: 500, Message: err.Error()}
		}
		log.Error(sctx.Ctx, "VerifyOTPKYC: upstream call failed: %v", err)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: fmt.Sprintf("failed to reach Aadhaar eKYC service: %v", err),
		}
	}

	// Upstream may signal failure either via a status flag or an error description.
	if (out.Status != "" && !strings.EqualFold(out.Status, "SUCCESS")) || strings.TrimSpace(out.Err) != "" {
		msg := strings.TrimSpace(out.ErrDesc)
		if msg == "" {
			msg = "Aadhaar OTP verification failed"
		}
		log.Error(sctx.Ctx, "VerifyOTPKYC: upstream returned failure: status=%s err=%s desc=%s", out.Status, out.Err, out.ErrDesc)
		return nil, &apierrors.AppError{Code: 422, Message: msg}
	}

	// A 200 with no referenceKey is not a successful eKYC. Without this the
	// handler would hand the caller an envelope of blank demographics and let
	// it be persisted as a verified identity.
	if strings.TrimSpace(out.ReferenceKey) == "" {
		log.Error(sctx.Ctx, "VerifyOTPKYC: upstream returned no referenceKey (status=%s)", out.Status)
		return nil, &apierrors.AppError{Code: 502, Message: "Aadhaar eKYC response contained no reference key"}
	}

	return resp.NewAadhaarOTPKYCResponse(resp.AadhaarOTPKYCData{
		ReferenceKey:    out.ReferenceKey,
		Photo:           out.Photo,
		Name:            out.Name,
		Gender:          out.Gender,
		DateOfBirth:     out.DOB,
		CareOf:          out.CareOf,
		House:           out.House,
		Street:          out.Street,
		LandMark:        out.LandMark,
		Locality:        out.Locality,
		VillageTownCity: out.VillageTownCity,
		District:        out.District,
		SubDistrict:     out.SubDistrict,
		State:           out.State,
		Country:         out.Country,
		Pincode:         out.Pincode,
		PostOffice:      out.PostOffice,
		Skey:            out.Skey,
	}), nil
}

// callOTPKYC performs the upstream POST {baseurl}/otp-kyc request.
func (h *AadhaarOTPHandler) callOTPKYC(ctx context.Context, uid, uidType, otp, txn, consentText string) (*upstreamOTPKYCResponse, error) {
	base, err := h.resolveBaseURL()
	if err != nil {
		return nil, err
	}
	clientID, clientSecret, err := h.aadhaarCredentials()
	if err != nil {
		return nil, err
	}
	url := base + pathOTPKYC

	payload, err := json.Marshal(map[string]interface{}{
		"uid":         uid,
		"uidType":     uidType,
		"otp":         otp,
		"txn":         txn,
		"consent":     true,
		"consentText": consentText,
	})
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	setAadhaarAuthHeaders(httpReq, clientID, clientSecret)

	httpResp, err := h.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("otp-kyc: POST %s: %w", url, err)
	}
	defer httpResp.Body.Close()

	var out upstreamOTPKYCResponse
	if err := readAadhaarResponse(httpResp, "otp-kyc", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// resolveBaseURL returns the configured Aadhaar base URL (trailing slash
// trimmed), or errAadhaarNotConfigured when the config value is empty.
func (h *AadhaarOTPHandler) resolveBaseURL() (string, error) {
	base := strings.TrimSpace(h.cfg.GetString("aadhaar.baseurl"))
	if base == "" {
		return "", fmt.Errorf("%w: aadhaar.baseurl is empty", errAadhaarNotConfigured)
	}
	return strings.TrimRight(base, "/"), nil
}

// aadhaarCredentials returns the configured AUA/KUA identity, or
// errAadhaarNotConfigured naming every key that is missing.
func (h *AadhaarOTPHandler) aadhaarCredentials() (clientID, clientSecret string, err error) {
	clientID = strings.TrimSpace(h.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret = strings.TrimSpace(h.cfg.GetString("aadhaar.aadharsecretkey"))

	var missing []string
	if clientID == "" {
		missing = append(missing, "aadhaar.aadharclientid")
	}
	if clientSecret == "" {
		missing = append(missing, "aadhaar.aadharsecretkey")
	}
	if len(missing) > 0 {
		return "", "", fmt.Errorf("%w: %s not set", errAadhaarNotConfigured, strings.Join(missing, " and "))
	}
	return clientID, clientSecret, nil
}

// setAadhaarAuthHeaders applies the AUA/KUA identity to an upstream request.
// Both spellings are sent because the gateway has accepted either historically.
func setAadhaarAuthHeaders(httpReq *http.Request, clientID, clientSecret string) {
	httpReq.Header.Set("client_id", clientID)
	httpReq.Header.Set("client-id", clientID)
	httpReq.Header.Set("client_secret", clientSecret)
	httpReq.Header.Set("client-secret", clientSecret)
}
