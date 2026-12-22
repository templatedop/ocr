package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"
)

// RoleMgmtClient calls the IDAM role-management service that owns Keycloak
// account provisioning.
//
// Customer portal registration ends here: once the customer has proved
// ownership of the policy (policy verification) and of the mobile number
// (OTP), this service creates — or re-enables — the Keycloak user in the
// pli-customer realm so the customer can log in through IDAM.
type RoleMgmtClient struct {
	// CreatePLICustomerUserURL is the fully-qualified endpoint, not a base
	// URL: role-management exposes each operation under its own path and the
	// deployments do not share a common prefix worth assembling here.
	CreatePLICustomerUserURL string
	HTTPClient               *http.Client
}

// NewRoleMgmtClient constructs the client from the rolemgmt config block.
func NewRoleMgmtClient(createPLICustomerUserURL string, timeout time.Duration) *RoleMgmtClient {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &RoleMgmtClient{
		CreatePLICustomerUserURL: strings.TrimSpace(createPLICustomerUserURL),
		HTTPClient:               &http.Client{Timeout: timeout},
	}
}

// CreatePLICustomerUserRequest is the payload for CreatePLICustomerUser.
//
// Field names match the role-management contract exactly; user_id becomes the
// Keycloak username, so it carries the PLI Customer ID.
type CreatePLICustomerUserRequest struct {
	UserID       string `json:"user_id"`
	UserName     string `json:"user_name"`
	UserEmail    string `json:"user_email"`
	Realm        string `json:"realm"`
	MobileNumber string `json:"mobile_number"`
}

// CreatePLICustomerUserResponse is the role-management reply.
//
// On success Data is a plain string ("User Created/Enabled Successfully"). On
// a refusal role management relays what Keycloak said, and that has been seen
// as a string, as an object under data, and under an error key - so both are
// kept raw and read through ResponseMessage rather than typed.
type CreatePLICustomerUserResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Error   json.RawMessage `json:"error"`
}

// DataText is Data as text: the string itself when data is a JSON string,
// otherwise the raw JSON.
func (r *CreatePLICustomerUserResponse) DataText() string {
	return rawText(r.Data)
}

// RoleMgmtError is a refusal from role management (and, through it, from
// Keycloak). Message is what the service said - for example that a user with
// the same e-mail already exists - so the handler can show it to the customer
// instead of a generic line. Transport failures are NOT RoleMgmtErrors.
type RoleMgmtError struct {
	// StatusCode is the HTTP status role management answered with; 200 when
	// the refusal came inside a success=false envelope.
	StatusCode int
	// Message is the refusal reason, resolved by ResponseMessage.
	Message string
	// Body is the raw reply, for logs.
	Body string
}

func (e *RoleMgmtError) Error() string {
	return fmt.Sprintf("role management refused user creation (status %d): %s", e.StatusCode, e.Message)
}

// rawText renders a raw JSON value as text: an unquoted string for a JSON
// string, "" for null / empty, the JSON itself otherwise.
func rawText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return strings.TrimSpace(str)
	}
	return trimmed
}

// Keycloak / role-management error objects carry the human-readable reason
// under one of these keys ("errorMessage" is Keycloak's own, e.g. "User exists
// with same email"). Checked in order.
var errorMessageKeys = []string{"errorMessage", "message", "error_description", "error", "detail"}

// objectMessage pulls the reason out of a JSON object, or "" when raw is not
// an object or carries none of the known keys.
func objectMessage(raw json.RawMessage) string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	for _, key := range errorMessageKeys {
		if v, ok := obj[key]; ok {
			if text := rawText(v); text != "" {
				return text
			}
		}
	}
	return ""
}

// fieldErrorsMessage joins the per-field validation messages of a
// {"field_errors":[{"field":..,"message":..}]} error object, e.g.
// "user_email must be a valid email address". "" when there are none.
func fieldErrorsMessage(raw json.RawMessage) string {
	var obj struct {
		FieldErrors []struct {
			Message string `json:"message"`
		} `json:"field_errors"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return ""
	}
	var msgs []string
	for _, fe := range obj.FieldErrors {
		if m := strings.TrimSpace(fe.Message); m != "" {
			msgs = append(msgs, m)
		}
	}
	return strings.Join(msgs, "; ")
}

// isStatusText reports whether msg is only a bare HTTP status text
// ("Internal Server Error", "Bad Request", ...). Such an envelope message says
// nothing about WHY, so the real reason is looked for in error / data first.
func isStatusText(msg string) bool {
	for code := 400; code <= 599; code++ {
		if t := http.StatusText(code); t != "" && strings.EqualFold(msg, t) {
			return true
		}
	}
	return false
}

// ResponseMessage is the reason role management gave, in order of preference:
// the envelope message (unless it is a bare HTTP status text), the error value (string or object), the data value
// (string or object), else the raw body. Never empty when body is not.
func (r *CreatePLICustomerUserResponse) ResponseMessage(body []byte) string {
	if msg := fieldErrorsMessage(r.Error); msg != "" {
		return msg
	}
	if msg := strings.TrimSpace(r.Message); msg != "" && !isStatusText(msg) {
		return msg
	}
	if msg := objectMessage(r.Error); msg != "" {
		return msg
	}
	if msg := rawText(r.Error); msg != "" {
		return msg
	}
	if msg := objectMessage(r.Data); msg != "" {
		return msg
	}
	if msg := rawText(r.Data); msg != "" {
		return msg
	}
	if msg := strings.TrimSpace(r.Message); msg != "" {
		return msg
	}
	return strings.TrimSpace(string(body))
}

// CreatePLICustomerUser provisions (or re-enables) the customer's Keycloak
// account in the given realm.
//
// The call is treated as failed unless the service answers 2xx AND sets
// success=true: role-management reports business failures inside a 200
// envelope, so the HTTP status alone does not tell us the account exists.
func (c *RoleMgmtClient) CreatePLICustomerUser(
	ctx context.Context,
	req CreatePLICustomerUserRequest,
) (*CreatePLICustomerUserResponse, error) {
	if c.CreatePLICustomerUserURL == "" {
		return nil, fmt.Errorf("role management CreatePLICustomerUser URL is not configured")
	}

	rawBody, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal create PLI customer user request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(
		ctx, http.MethodPost, c.CreatePLICustomerUserURL, bytes.NewReader(rawBody),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create request for create PLI customer user: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	// user_email is deliberately not logged: it is the customer's contact
	// detail and the user_id is enough to trace the provisioning attempt.
	log.Info(ctx, "Calling CreatePLICustomerUser at %s for user_id=%s realm=%s",
		c.CreatePLICustomerUserURL, req.UserID, req.Realm)

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "CreatePLICustomerUser HTTP request failed: %v", err)
		return nil, fmt.Errorf("role management service unavailable: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("failed to read create PLI customer user response body: %w", err)
	}

	// Decode only the FIRST JSON value: role management has been seen to write
	// two envelopes back to back (e.g. a 422 followed by a 400), which
	// json.Unmarshal rejects as "invalid character '{' after top-level value"
	// and so hid the real reason.
	var result CreatePLICustomerUserResponse
	if err := json.NewDecoder(bytes.NewReader(bodyBytes)).Decode(&result); err != nil {
		log.Error(ctx, "failed to unmarshal CreatePLICustomerUser response (%s): %v", string(bodyBytes), err)
		return nil, fmt.Errorf(
			"invalid response from role management service (status %d): %s",
			resp.StatusCode, string(bodyBytes),
		)
	}

	// A refusal - non-2xx, or success=false inside a 200 - is returned as a
	// RoleMgmtError carrying the service's (Keycloak's) own reason, so the
	// handler can show the customer why, e.g. an e-mail already registered.
	if resp.StatusCode < 200 || resp.StatusCode > 299 || !result.Success {
		msg := result.ResponseMessage(bodyBytes)
		if msg == "" {
			msg = "user creation was not successful"
		}
		log.Error(ctx, "CreatePLICustomerUser refused for user_id=%s (status %d): %s",
			req.UserID, resp.StatusCode, string(bodyBytes))
		return &result, &RoleMgmtError{
			StatusCode: resp.StatusCode,
			Message:    msg,
			Body:       string(bodyBytes),
		}
	}

	log.Info(ctx, "CreatePLICustomerUser succeeded for user_id=%s: %s", req.UserID, result.DataText())
	return &result, nil
}
