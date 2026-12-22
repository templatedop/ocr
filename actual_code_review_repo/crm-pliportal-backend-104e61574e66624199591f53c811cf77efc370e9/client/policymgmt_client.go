package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"
	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

// ─────────────────────────────────────────────────────────────────────────────
// Policy Management (beimspolicymgmt) outbound client — billing change apply.
//
// The customer-portal billing method / frequency changes used to be posted by
// the browser straight to Policy Management. They are now fronted by this
// service (docs/BILLING_CHANGE_2FA.md): the request is created here, gated by a
// sequential mobile-OTP → email-OTP two-factor step, and ONLY THEN forwarded to
// the same Policy Management endpoints by the ApplyBillingChange activity.
// The read-side "Get My Policies" aggregator has its own helper in
// handler/policymgmt_client.go; this client is the write side.
//
// The policy assignment / re-assignment journey (docs/ASSIGNMENT_2FA.md,
// migration 045) reuses the same client: SubmitAssignment forwards the
// portal's payload to POST /api/v1/assignments after the same two-factor gate.
// ─────────────────────────────────────────────────────────────────────────────

const (
	// BillingChangeTypeMethod / BillingChangeTypeFrequency select the Policy
	// Management endpoint the payload is forwarded to.
	BillingChangeTypeMethod    = "BILLING_METHOD"
	BillingChangeTypeFrequency = "BILLING_FREQUENCY"

	pathBillingMethodChange    = "/service-requests/billing-method"
	pathBillingFrequencyChange = "/service-requests/billing-frequency"

	// pathAssignments is the Policy Management assignment endpoint. Unlike the
	// billing endpoints it is NOT under the /v1 prefix the configured baseurl
	// carries (…/beimspolicymgmt/v1) but under …/beimspolicymgmt/api/v1, so
	// assignmentEndpoint strips a trailing /v1 before appending it.
	pathAssignments = "/api/v1/assignments"
)

// PolicyMgmtClient posts service requests to the Policy Management service.
type PolicyMgmtClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewPolicyMgmtClient constructs the client from the policymgmt config block.
// baseURL is the common prefix (e.g. https://host/beimspolicymgmt/v1).
func NewPolicyMgmtClient(baseURL string, timeout time.Duration) *PolicyMgmtClient {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &PolicyMgmtClient{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

// BillingChangeResponse is the subset of the Policy Management response that
// this service records against the NFS request (audit + completion message).
type BillingChangeResponse struct {
	StatusCode int             `json:"status_code"`
	Success    bool            `json:"success"`
	Message    string          `json:"message"`
	Data       json.RawMessage `json:"data,omitempty"`
	// HTTPStatus is the transport status; kept separate from the envelope's
	// status_code which some services omit.
	HTTPStatus int `json:"-"`
}

// pmEnvelope tolerates both the camelCase and snake_case envelope spellings
// used across the IT 2.0 services.
type pmEnvelope struct {
	StatusCode      int             `json:"status_code"`
	StatusCodeCamel int             `json:"statusCode"`
	Success         *bool           `json:"success"`
	Message         string          `json:"message"`
	Error           any             `json:"error"`
	Data            json.RawMessage `json:"data,omitempty"`
}

// BillingChangeError is returned when Policy Management rejects the change
// (non-2xx or success=false). It carries the upstream message so the workflow
// can surface it to the customer without retrying a deterministic rejection.
type BillingChangeError struct {
	HTTPStatus int
	Message    string
	// Journey is the human label used in Error() ("billing change" when empty,
	// "assignment" for the assignment journey).
	Journey string
}

func (e *BillingChangeError) Error() string {
	return fmt.Sprintf("policy management rejected %s (status %d): %s", e.label(), e.HTTPStatus, e.Message)
}

// label names the journey in the error text (billing change by default so the
// existing log / audit wording is unchanged).
func (e *BillingChangeError) label() string {
	if e.Journey != "" {
		return e.Journey
	}
	return "billing change"
}

// PolicyMgmtResponse / PolicyMgmtError are the journey-neutral names for the
// same envelope and rejection types, used by the assignment journey.
type (
	PolicyMgmtResponse = BillingChangeResponse
	PolicyMgmtError    = BillingChangeError
)

// billingChangePath maps the change type to its Policy Management endpoint.
func billingChangePath(changeType string) (string, error) {
	switch changeType {
	case BillingChangeTypeMethod:
		return pathBillingMethodChange, nil
	case BillingChangeTypeFrequency:
		return pathBillingFrequencyChange, nil
	default:
		return "", fmt.Errorf("unsupported billing change type %q", changeType)
	}
}

// normalizeBillingPayload makes the field types match Policy Management's
// billing request binding: created_by is a string and pincode a number. A
// request parked before this fix carries created_by as a number (and pincode
// as a string), which Policy Management rejects as "Malformed request". A
// payload that is not a JSON object is returned unchanged.
func normalizeBillingPayload(payload json.RawMessage) json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil || body == nil {
		return payload
	}
	changed := false
	if n, ok := body["created_by"].(json.Number); ok {
		body["created_by"] = n.String()
		changed = true
	}
	if s, ok := body["pincode"].(string); ok {
		if pin, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && pin > 0 {
			body["pincode"] = pin
		} else {
			delete(body, "pincode")
		}
		changed = true
	}
	if !changed {
		return payload
	}
	out, err := json.Marshal(body)
	if err != nil {
		return payload
	}
	return out
}

// SubmitBillingChange forwards the already-validated billing payload to Policy
// Management. payload is the exact JSON body captured at initiation (the same
// contract the portal used to send directly), so no re-mapping happens here.
func (c *PolicyMgmtClient) SubmitBillingChange(
	ctx context.Context,
	changeType string,
	payload json.RawMessage,
) (*BillingChangeResponse, error) {
	if c.BaseURL == "" {
		return nil, fmt.Errorf("policy management base URL is not configured")
	}
	path, err := billingChangePath(changeType)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		return nil, fmt.Errorf("billing change payload is empty")
	}
	payload = normalizeBillingPayload(payload)

	endpoint := c.BaseURL
	if !strings.HasSuffix(endpoint, "/v1") {
		endpoint += "/v1"
	}
	endpoint += path

	// API Security SOP 3.6: both billing routes declare .UserId("created_by"), so
	// x-user-id must equal the body's created_by. A Temporal activity has no inbound
	// x-user-id; the value comes from the body being sent. No id, no call.
	userID, err := payloadUserID(payload, "created_by")
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, constants.RequestUserIDContextKey, userID)

	return c.postServiceRequest(ctx, endpoint, "billing change", changeType+" change", payload)
}

// assignmentEndpoint builds …/beimspolicymgmt/api/v1/assignments from the
// configured baseurl (…/beimspolicymgmt or …/beimspolicymgmt/v1).
func (c *PolicyMgmtClient) assignmentEndpoint() string {
	return strings.TrimSuffix(c.BaseURL, "/v1") + pathAssignments
}

// SubmitAssignment forwards the policy assignment / re-assignment payload
// captured at initiation to Policy Management (POST /api/v1/assignments) once
// both OTP factors have passed. The payload is the exact body the portal used
// to send directly (request_meta, policy_details, service_data, documents,
// assignee_* and assignment_type), so no re-mapping happens here.
func (c *PolicyMgmtClient) SubmitAssignment(
	ctx context.Context,
	payload json.RawMessage,
) (*PolicyMgmtResponse, error) {
	if c.BaseURL == "" {
		return nil, fmt.Errorf("policy management base URL is not configured")
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		return nil, fmt.Errorf("assignment payload is empty")
	}
	payload = normalizeAssignmentPayload(payload)
	// API Security SOP 3.6: Policy Management declares request_meta.created_by as
	// this route's user id (.UserId("request_meta.created_by")) and answers 401/403
	// unless x-user-id equals it. A Temporal activity has no inbound x-user-id, so
	// the value is taken from the body being sent and put on the context, where
	// postServiceRequest's forwardUserID reads it. No id, no call.
	userID, err := assignmentUserID(payload)
	if err != nil {
		return nil, err
	}
	ctx = context.WithValue(ctx, constants.RequestUserIDContextKey, userID)
	return c.postServiceRequest(ctx, c.assignmentEndpoint(), "assignment", "assignment", payload)
}

// normalizeAssignmentPayload makes an assignment body parked before Policy
// Management switched to numeric party ids bind: assignor_id / assignee_id
// become numbers (a non-numeric assignor_id falls back to request_meta.created_by,
// a non-numeric assignee_id is dropped so Policy Management generates one), and
// a missing_documents list of strings becomes document objects. A payload that
// already has the right types, or is not a JSON object, is returned unchanged.
func normalizeAssignmentPayload(payload json.RawMessage) json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil || body == nil {
		return payload
	}
	changed := false
	partyID := func(v any) (json.Number, bool) {
		s, ok := v.(string)
		if !ok {
			return "", false
		}
		if id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && id > 0 {
			return json.Number(strconv.FormatInt(id, 10)), true
		}
		return "", false
	}
	if v, ok := body["assignor_id"].(string); ok {
		if n, ok := partyID(v); ok {
			body["assignor_id"] = n
		} else if meta, ok := body["request_meta"].(map[string]any); ok && meta["created_by"] != nil {
			body["assignor_id"] = meta["created_by"]
		}
		changed = true
	}
	if v, ok := body["assignee_id"].(string); ok {
		if n, ok := partyID(v); ok {
			body["assignee_id"] = n
		} else {
			delete(body, "assignee_id")
		}
		changed = true
	}
	if list, ok := body["missing_documents"].([]any); ok {
		docs := make([]any, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				if s = strings.TrimSpace(s); s != "" {
					docs = append(docs, map[string]any{"document_type": s, "submitted": false, "status": "MISSING"})
				}
				changed = true
				continue
			}
			docs = append(docs, item)
		}
		body["missing_documents"] = docs
	}
	if !changed {
		return payload
	}
	out, err := json.Marshal(body)
	if err != nil {
		return payload
	}
	return out
}

// assignmentUserID returns request_meta.created_by from an assignment payload.
func assignmentUserID(payload json.RawMessage) (string, error) {
	return payloadUserID(payload, "request_meta", "created_by")
}

// payloadUserID returns the user id Policy Management declares for a route
// (.UserId("<path>")) from the body about to be sent, as a string; the value is
// a number in the body. The x-user-id header must equal it (API Security SOP 3).
func payloadUserID(payload json.RawMessage, path ...string) (string, error) {
	var node any
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	if err := dec.Decode(&node); err != nil {
		return "", fmt.Errorf("policy management payload is not readable: %w", err)
	}
	for _, key := range path {
		m, ok := node.(map[string]any)
		if !ok {
			node = nil
			break
		}
		node = m[key]
	}
	var id string
	switch v := node.(type) {
	case json.Number:
		id = v.String()
	case string:
		id = strings.TrimSpace(v)
	}
	if id == "" || id == "0" {
		return "", fmt.Errorf("x-user-id not available: payload has no %s", strings.Join(path, "."))
	}
	return id, nil
}

// postServiceRequest POSTs payload to endpoint and normalises the IT 2.0
// envelope. journey labels the rejection error / logs; what describes the call
// in the "Submitting …" log line.
func (c *PolicyMgmtClient) postServiceRequest(
	ctx context.Context,
	endpoint, journey, what string,
	payload json.RawMessage,
) (*BillingChangeResponse, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("failed to create %s request: %w", journey, err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	log.Info(ctx, "Submitting %s to policy management at %s", what, endpoint)

	forwardUserID(httpReq.Context(), httpReq)
	// Policy Management's mesh policy rejects anonymous POSTs with 403
	// "RBAC: access denied"; forward the customer's token captured at the
	// confirming OTP call (see WithForwardedAuthorization).
	if auth, ok := ctx.Value(forwardedAuthKey{}).(string); ok && auth != "" {
		httpReq.Header.Set("Authorization", auth)
	}
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "%s HTTP request failed: %v", journey, err)
		return nil, fmt.Errorf("policy management service unavailable: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return nil, fmt.Errorf("failed to read %s response: %w", journey, err)
	}

	var env pmEnvelope
	if len(bytes.TrimSpace(bodyBytes)) > 0 {
		if err := json.Unmarshal(bodyBytes, &env); err != nil {
			log.Error(ctx, "failed to unmarshal %s response (%s): %v", journey, string(bodyBytes), err)
			if resp.StatusCode >= 400 {
				return nil, &BillingChangeError{HTTPStatus: resp.StatusCode, Message: strings.TrimSpace(string(bodyBytes)), Journey: journey}
			}
			return nil, fmt.Errorf("invalid response from policy management (status %d): %s", resp.StatusCode, string(bodyBytes))
		}
	}

	statusCode := env.StatusCode
	if statusCode == 0 {
		statusCode = env.StatusCodeCamel
	}
	if statusCode == 0 {
		statusCode = resp.StatusCode
	}
	message := env.Message
	if message == "" && env.Error != nil {
		switch v := env.Error.(type) {
		case string:
			message = v
		case map[string]any:
			if msg, ok := v["message"].(string); ok {
				message = msg
			}
		}
	}
	success := resp.StatusCode < 400
	if env.Success != nil {
		success = success && *env.Success
	}

	if !success {
		log.Error(ctx, "%s rejected by policy management (status %d): %s", journey, resp.StatusCode, string(bodyBytes))
		if message == "" {
			message = fmt.Sprintf("policy management returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
		} else if env.Error != nil {
			errBytes, _ := json.Marshal(env.Error)
			if len(errBytes) > 0 && string(errBytes) != "{}" && string(errBytes) != "null" {
				message = fmt.Sprintf("%s: %s", message, string(errBytes))
			}
		}
		return nil, &BillingChangeError{HTTPStatus: resp.StatusCode, Message: message, Journey: journey}
	}

	return &BillingChangeResponse{
		StatusCode: statusCode,
		Success:    true,
		Message:    message,
		Data:       env.Data,
		HTTPStatus: resp.StatusCode,
	}, nil
}
