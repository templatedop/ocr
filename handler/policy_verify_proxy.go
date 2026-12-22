package handler

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	utility "gitlab.cept.gov.in/it-2.0-common/api-utility"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	govalid "gitlab.cept.gov.in/it-2.0-common/n-api-validation"
	govaliderrors "gitlab.cept.gov.in/it-2.0-common/n-api-validation/validation/errors"

	apiclient "customer-service/client"
	"customer-service/core/port"
	resp "customer-service/handler/response"
)

// ─────────────────────────────────────────────────────────────────────────────
// Policy verification wrapper for portal registration (step 1 of 3).
//
//	POST /v1/common/policies/verify  ->  beimspolicymgmt POST /v1/common/policies/verify
//
// The portal matches policy_number + customer_id + date_of_birth +
// mobile_number + email_id against the policy record before CRM sends the
// registration OTP (POST /v1/customer/verify, step 2). The path mirrors the
// upstream one, so the frontend moves the call by switching only its axios
// client, and its access policy already classifies the path PUBLIC.
//
// The upstream verdict is forwarded unchanged: policy management answers
// business outcomes (POLICY_DETAILS_MISMATCH, EMAIL_MISMATCH, EMAIL_NOT_LINKED,
// ...) inside the body with data.matched / data.reason, and the portal maps
// those reasons to its own copy. Only transport and unreadable-response
// failures are turned into wrapper errors.
//
// Public (registration is pre-login) and rate limited like the other OTP-funnel
// routes. mobile_number, date_of_birth and email_id are PII and never logged.
// ─────────────────────────────────────────────────────────────────────────────

const (
	pathPolicyVerify        = "/common/policies/verify"
	policyVerifyRateLimit   = "5"
	policyVerifyServiceName = "policy verification service"
	// Upstream verdicts are small JSON envelopes; anything larger is not one.
	policyVerifyMaxBody = 64 << 10
)

var (
	pvMobileRe   = regexp.MustCompile(`^[0-9]{10}$`)
	pvNumericRe  = regexp.MustCompile(`^[0-9]{1,20}$`)
	pvPolicyNoRe = regexp.MustCompile(`^[A-Za-z0-9/-]{1,30}$`)
)

// PolicyVerifyProxyRequest — body of POST /v1/common/policies/verify. Field
// names match beimspolicymgmt's PolicyVerifyReq one-to-one.
type PolicyVerifyProxyRequest struct {
	PolicyNumber string `json:"policy_number" validate:"required"`
	MobileNumber string `json:"mobile_number" validate:"required"`
	DateOfBirth  string `json:"date_of_birth" validate:"required"` // yyyy-mm-dd
	CustomerID   string `json:"customer_id" validate:"required"`
	EmailID      string `json:"email_id" validate:"required"`
	UserID       int64  `json:"user_id,omitempty" form:"user_id,omitempty"`
}

var _ govalid.Validator = (*PolicyVerifyProxyRequest)(nil)

// Validate implements govalid.Validator (hand-written, same error shape as the
// generated validators). It only bounds the input; the match itself, and the
// detailed field checks, stay in policy management.
func (t *PolicyVerifyProxyRequest) Validate() error {
	if t == nil {
		return errors.New("input PolicyVerifyProxyRequest is nil")
	}
	const p = "PolicyVerifyProxyRequest."
	var errs govaliderrors.ValidationErrors
	check := func(field, value string, ok bool, reason string) {
		v := strings.TrimSpace(value)
		switch {
		case v == "":
			errs = append(errs, mdpErr("required", p+field, "field "+field+" is required", value))
		case !ok:
			errs = append(errs, mdpErr("format", p+field, reason, value))
		}
	}
	check("PolicyNumber", t.PolicyNumber, pvPolicyNoRe.MatchString(strings.TrimSpace(t.PolicyNumber)),
		"field PolicyNumber must be 1 to 30 letters, digits, '/' or '-'")
	check("MobileNumber", t.MobileNumber, pvMobileRe.MatchString(strings.TrimSpace(t.MobileNumber)),
		"field MobileNumber must be a 10 digit mobile number")
	check("DateOfBirth", t.DateOfBirth, len(strings.TrimSpace(t.DateOfBirth)) <= 10,
		"field DateOfBirth must be a date (yyyy-mm-dd)")
	check("CustomerID", t.CustomerID, pvNumericRe.MatchString(strings.TrimSpace(t.CustomerID)),
		"field CustomerID must be numeric")
	check("EmailID", t.EmailID, len(strings.TrimSpace(t.EmailID)) <= 255 && strings.Contains(t.EmailID, "@"),
		"field EmailID must be a valid e-mail address")
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// PolicyVerifyProxyHandler serves the policy verification wrapper.
type PolicyVerifyProxyHandler struct {
	*serverHandler.Base
	cfg *config.Config
}

// NewPolicyVerifyProxyHandler constructs the handler (wired via Uber FX).
func NewPolicyVerifyProxyHandler(cfg *config.Config) *PolicyVerifyProxyHandler {
	base := serverHandler.New("PolicyVerifyProxy").
		SetPrefix("/v1").
		AddPrefix("")
	return &PolicyVerifyProxyHandler{Base: base, cfg: cfg}
}

// Routes registers the wrapper route (base, /cp and /ap).
func (h *PolicyVerifyProxyHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST(pathPolicyVerify, h.VerifyPolicy).Name("Verify Policy for Registration (beimspolicymgmt)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(policyVerifyRateLimit).
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
		serverRoute.POST("/cp"+pathPolicyVerify, h.VerifyPolicy).Name("Verify Policy for Registration (beimspolicymgmt) (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(policyVerifyRateLimit).
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
		serverRoute.POST("/ap"+pathPolicyVerify, h.VerifyPolicy).Name("Verify Policy for Registration (beimspolicymgmt) (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(policyVerifyRateLimit).
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
		serverRoute.POST("/cg"+pathPolicyVerify, h.VerifyPolicy).Name("Verify Policy for Registration (beimspolicymgmt) (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(policyVerifyRateLimit).
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
	}
}

// policyVerifyEnvelope is the upstream response. beimspolicymgmt writes
// statusCode (camelCase); status_code is accepted too in case that changes.
type policyVerifyEnvelope struct {
	StatusCode      int             `json:"statusCode"`
	StatusCodeSnake int             `json:"status_code"`
	Success         *bool           `json:"success"`
	Message         string          `json:"message"`
	Data            json.RawMessage `json:"data"`
}

// policyVerifyOutcome is a usable verdict from beimspolicymgmt.
type policyVerifyOutcome struct {
	Status  int // upstream status_code; an upstream 5xx is reported as 502
	Success bool
	Message string
	Data    json.RawMessage
	Matched bool
	Reason  string
}

// signatureHeader is the Ed25519 signature header on our request and on policy
// management's reply.
const signatureHeader = "sig"

// callPolicyVerify runs POST {policymgmt.baseurl}/common/policies/verify.
// Used by the wrapper below and by POST /v1/customer/verify, which refuses to
// send a registration OTP unless this returns Matched=true.
//
// It returns an *apierrors.AppError only when no verdict could be obtained:
// 503 when policy management is unreachable, 502 when its reply is not a
// verdict envelope. Business outcomes (mismatch, email not linked, ...) come
// back as an outcome with Matched=false and Reason set.
//
// The request body is signed with security.client_private_key and sent in the
// "sig" header. Every reply must carry a "sig" that verifies with
// security.client_public_key before its verdict is trusted; an unsigned or
// badly signed reply is a 502.
func callPolicyVerify(sctx *serverRoute.Context, cfg *config.Config, in PolicyVerifyProxyRequest) (*policyVerifyOutcome, error) {
	payload, err := json.Marshal(PolicyVerifyProxyRequest{
		PolicyNumber: strings.TrimSpace(in.PolicyNumber),
		MobileNumber: strings.TrimSpace(in.MobileNumber),
		DateOfBirth:  strings.TrimSpace(in.DateOfBirth),
		CustomerID:   strings.TrimSpace(in.CustomerID),
		EmailID:      strings.ToLower(strings.TrimSpace(in.EmailID)),
		UserID:       in.UserID,
	})
	if err != nil {
		return nil, &apierrors.AppError{Code: 500, Message: "could not build the verification request"}
	}

	signingEnabled := cfg.GetBool("server.encrypt")
	var sig string
	// 1. Sign the outgoing payload.
	if signingEnabled {
		clientPK := cfg.GetString("security.client_private_key")
		validity := cfg.GetDuration("security.sign_options.validity")
		sig, err = utility.SignRequestPayload(payload, clientPK, validity)
		if err != nil {
			log.Error(sctx.Ctx, "callPolicyVerify: sign request payload: %v", err)
			return nil, &apierrors.AppError{Code: 500, Message: "could not sign the verification request"}
		}
	}

	baseURL := strings.TrimRight(resolvePolicyMgmtBaseURL(cfg.GetString("policymgmt.baseurl")), "/")
	baseURL = strings.TrimSuffix(baseURL, "/v1")
	url := baseURL + "/v1" + pathPolicyVerify
	httpReq, err := http.NewRequestWithContext(sctx.Ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		log.Error(sctx.Ctx, "callPolicyVerify: build request url=%s: %v", url, err)
		return nil, &apierrors.AppError{Code: 500, Message: "could not build the verification request"}
	}
	apiclient.ForwardUserID(sctx.Ctx, httpReq)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if signingEnabled {
		httpReq.Header.Set(signatureHeader, sig)
	}

	httpResp, err := policyMgmtHTTPClient(cfg.GetDuration("policymgmt.timeout")).Do(httpReq)
	if err != nil {
		log.Error(sctx.Ctx, "callPolicyVerify: policy_number=%s customer_id=%s url=%s: %v",
			in.PolicyNumber, in.CustomerID, url, err)
		return nil, &apierrors.AppError{Code: 503, Message: policyVerifyServiceName + " is unavailable — please retry"}
	}
	defer httpResp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(httpResp.Body, policyVerifyMaxBody))
	if err != nil {
		log.Error(sctx.Ctx, "callPolicyVerify: read response policy_number=%s: %v", in.PolicyNumber, err)
		return nil, &apierrors.AppError{Code: 502, Message: policyVerifyServiceName + " returned an unusable response"}
	}
	// 5. Verify response signature only when signing is enabled.
	if signingEnabled {
		// 2. Verify the response signature before trusting the verdict.
		responseSig := httpResp.Header.Get(signatureHeader)
		if responseSig == "" {
			log.Error(sctx.Ctx, "callPolicyVerify: response signature missing policy_number=%s http=%d body=%.300s",
				in.PolicyNumber, httpResp.StatusCode, string(body))
			return nil, &apierrors.AppError{Code: 502, Message: policyVerifyServiceName + " returned an unsigned response"}
		}
		clientPubKey := cfg.GetString("security.client_public_key")
		clockSkew := cfg.GetDuration("security.verify_options.clock_skew")
		if err := utility.VerifyResponseSignature(body, responseSig, clientPubKey, clockSkew); err != nil {
			log.Error(sctx.Ctx, "callPolicyVerify: response signature verification failed policy_number=%s http=%d: %v",
				in.PolicyNumber, httpResp.StatusCode, err)
			return nil, &apierrors.AppError{Code: 502, Message: policyVerifyServiceName + " returned an invalid response signature"}
		}
	}

	var env policyVerifyEnvelope
	if err := json.Unmarshal(body, &env); err != nil || (env.Success == nil && len(env.Data) == 0) {
		// Not a verdict envelope (gateway 404 page, HTML error, empty body).
		log.Error(sctx.Ctx, "callPolicyVerify: unusable response policy_number=%s http=%d url=%s body=%.300s",
			in.PolicyNumber, httpResp.StatusCode, url, string(body))
		return nil, &apierrors.AppError{Code: 502, Message: policyVerifyServiceName + " returned an unusable response"}
	}

	status := env.StatusCode
	if status == 0 {
		status = env.StatusCodeSnake
	}
	if status == 0 {
		status = httpResp.StatusCode
	}
	// An upstream 5xx (LOOKUP_FAILED) is the dependency's failure, not CRM's.
	if status >= 500 {
		status = http.StatusBadGateway
	}

	out := &policyVerifyOutcome{
		Status:  status,
		Success: env.Success != nil && *env.Success,
		Message: env.Message,
		Data:    env.Data,
	}
	var verdict struct {
		Matched bool   `json:"matched"`
		Reason  string `json:"reason"`
	}
	if json.Unmarshal(env.Data, &verdict) == nil {
		out.Matched = verdict.Matched
		out.Reason = verdict.Reason
	}
	// Only a 2xx, success=true, matched=true reply counts as a match.
	out.Matched = out.Matched && out.Success && status < 300

	log.Info(sctx.Ctx, "callPolicyVerify: policy_number=%s customer_id=%s url=%s status=%d matched=%t reason=%s",
		in.PolicyNumber, in.CustomerID, url, status, out.Matched, out.Reason)
	return out, nil
}

// VerifyPolicy handles POST /v1/common/policies/verify.
func (h *PolicyVerifyProxyHandler) VerifyPolicy(
	sctx *serverRoute.Context,
	req PolicyVerifyProxyRequest,
) (*resp.PolicyVerifyProxyResponse, error) {
	out, err := callPolicyVerify(sctx, h.cfg, req)
	if err != nil {
		return nil, err
	}
	return resp.NewPolicyVerifyProxyResponse(out.Status, out.Success, out.Message, out.Data), nil
}

// Customer-facing refusals for POST /v1/customer/verify, keyed by the
// beimspolicymgmt reason. Same wording the portal shows for step one.
var registrationPolicyRefusals = map[string]string{
	"POLICY_DETAILS_MISMATCH": "The policy details do not match our records. Please check the policy number, Customer ID, date of birth and mobile number.",
	"EMAIL_MISMATCH":          "The e-mail address does not match the one linked to this policy. Please enter the e-mail address registered against your policy.",
	"EMAIL_NOT_LINKED":        "No e-mail address is linked to this policy yet. Please get your e-mail address registered at your Post Office before creating a portal login.",
}

// requireRegistrationPolicyMatch is the backend gate in front of the
// registration OTP: policy management must match policy number, customer id,
// date of birth, mobile and e-mail before an OTP is created or sent, so the
// order policy check -> OTP -> OTP verify -> Keycloak cannot be skipped by
// calling /customer/verify directly.
func requireRegistrationPolicyMatch(sctx *serverRoute.Context, cfg *config.Config, req VerifyCustomerDetailsRequest) error {
	policyNumber := strings.TrimSpace(req.PolicyNumber)
	dob := strings.TrimSpace(req.DateOfBirth)
	if policyNumber == "" || dob == "" {
		return &apierrors.AppError{Code: 422, Message: "policy_number and date_of_birth are required"}
	}

	out, err := callPolicyVerify(sctx, cfg, PolicyVerifyProxyRequest{
		PolicyNumber: policyNumber,
		MobileNumber: req.Mobile,
		DateOfBirth:  dob,
		CustomerID:   req.UserID,
		EmailID:      req.UserEmail,
	})
	if err != nil {
		return err
	}
	if out.Matched {
		return nil
	}

	log.Warn(sctx.Ctx, "VerifyCustomerDetails: policy check refused customer_id=%s policy_number=%s status=%d reason=%s",
		req.UserID, policyNumber, out.Status, out.Reason)
	if msg, ok := registrationPolicyRefusals[out.Reason]; ok {
		return &apierrors.AppError{Code: 422, Message: msg}
	}
	if out.Status >= 500 {
		return &apierrors.AppError{Code: 502, Message: "We could not verify your policy details right now. Please try again."}
	}
	return &apierrors.AppError{
		Code:    422,
		Message: upstreamMessageOr(out.Message, "We could not verify these policy details. Please check them and try again."),
	}
}
