// Package client — beimscollections outbound client.
//
// Used by AuthorizeCollectionActivity (see docs/PMTGW_Backend_Implementation.md
// §6) to call POST /v1/collections/authorize with payment_method=ONLINE once
// PMTGW's callback confirms a payment final_status=SUCCESS — the same call the
// CASH path already makes from the frontend
// (authorizeInitialCollection, src/services/purchase-policy/purchase-policy-data-entry-service.js),
// now made server-side so it can be idempotency-guarded against a retried
// activity / redelivered callback (§9).
//
// Request shape (field names, string-typed IDs, and the single-element ARRAY
// body) mirrors that frontend implementation exactly — this is the ground
// truth for the real beimscollections contract, not the PMTGW integration doc.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"
	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

// CollectionsClient calls beimscollections.
type CollectionsClient struct {
	BaseURL    string
	HTTPClient *http.Client
	// LogRequest logs the authorize request body (beimscollections.logrequest). The body
	// carries policy numbers and amounts, so it is switched on only in dev and test.
	LogRequest bool
}

// NewCollectionsClient constructs the client from the `beimscollections` config block.
func NewCollectionsClient(baseURL string, timeout time.Duration) *CollectionsClient {
	return &CollectionsClient{
		BaseURL:    StripAPIVersion(baseURL), // code appends /v1/collections/...
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

// AuthorizeCollectionRequest mirrors authorizeInitialCollection's payload
// exactly (snake_case, string-typed office_id/created_by, amount under
// total_payable). PaymentMethod is fixed to "ONLINE" for the PMTGW path.
type AuthorizeCollectionRequest struct {
	ProposalNumber  string `json:"proposal_number"`
	CollectionType  string `json:"collection_type"` // "INITIAL"
	PaymentMethod   string `json:"payment_method"`  // "ONLINE" for the PMTGW path.
	ChannelCode     string `json:"channel_code"`
	ProductCategory string `json:"product_category"`
	// ProductCode is REQUIRED by beimscollections for an INITIAL authorize and is
	// bound as int32 (422 "ProductCode is required for INITIAL authorize").
	ProductCode  int     `json:"product_code"`
	TotalPayable float64 `json:"total_payable"`
	OfficeID     string  `json:"office_id"`
	CreatedBy    string  `json:"created_by"`
	Remarks      string  `json:"remarks"`
	PolicyType   string  `json:"policy_type"`
	ShiftNo      string  `json:"shift_no"`
	CounterNo    string  `json:"counter_no"`

	// TransactionID is NOT part of the beimscollections payload — used only to
	// set an outbound Idempotency-Key header (§9's belt-and-suspenders on top
	// of the DB-level ClaimAuthorize guard).
	TransactionID string `json:"-"`
}

// NewAuthorizeCollectionRequest builds the request from the typed values
// AuthorizeCollectionActivity resolves (office/created-by as int64), applying
// the same string-conversion and defaulting rules as
// authorizeInitialCollection (officeId/createdBy -> "" when zero,
// policy_type defaults to "PLI").
func NewAuthorizeCollectionRequest(proposalNumber string, totalPayable float64, officeID, createdBy int64, productCategory string, productCode int, policyType, transactionID string) AuthorizeCollectionRequest {
	officeIDStr := ""
	if officeID != 0 {
		officeIDStr = strconv.FormatInt(officeID, 10)
	}
	createdByStr := ""
	if createdBy != 0 {
		createdByStr = strconv.FormatInt(createdBy, 10)
	}
	if policyType == "" {
		policyType = "PLI"
	}
	return AuthorizeCollectionRequest{
		ProposalNumber:  proposalNumber,
		CollectionType:  "INITIAL",
		PaymentMethod:   "ONLINE",
		ChannelCode:     "CP",
		ProductCategory: productCategory,
		ProductCode:     productCode,
		TotalPayable:    totalPayable,
		OfficeID:        officeIDStr,
		CreatedBy:       createdByStr,
		Remarks:         "Payment authorized via PMTGW callback",
		PolicyType:      policyType,
		ShiftNo:         "",
		CounterNo:       "",
		TransactionID:   transactionID,
	}
}

// AuthorizeCollectionResponse is the raw beimscollections response, stored
// verbatim into payment_transaction.authorize_response for audit (§9).
type AuthorizeCollectionResponse struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// AuthorizeCollection calls POST {baseurl}/v1/collections/authorize with a
// single-element array body, matching authorizeInitialCollection's
// `api.post(endpoint, [payload])` call exactly.
func (c *CollectionsClient) AuthorizeCollection(ctx context.Context, req AuthorizeCollectionRequest) (*AuthorizeCollectionResponse, error) {
	payload, err := json.Marshal([]AuthorizeCollectionRequest{req})
	if err != nil {
		return nil, fmt.Errorf("marshal authorize collection request: %w", err)
	}

	url := c.BaseURL + "/v1/collections/authorize"

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(payload))
	if err != nil {
		return nil, fmt.Errorf("create authorize collection request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	// Best-effort idempotency key in addition to the DB-level guard (§9).
	if req.TransactionID != "" {
		httpReq.Header.Set("Idempotency-Key", req.TransactionID)
	}

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "CollectionsClient.AuthorizeCollection: call failed proposal=%s: %v", req.ProposalNumber, err)
		return nil, fmt.Errorf("beimscollections authorize call failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	log.Info(ctx, "CollectionsClient.AuthorizeCollection proposal=%s status=%d response=%s", req.ProposalNumber, resp.StatusCode, string(body))

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("beimscollections authorize returned status=%d response=%s", resp.StatusCode, string(body))
	}

	var out AuthorizeCollectionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode authorize collection response: %w", err)
	}
	if !out.Success {
		return nil, fmt.Errorf("beimscollections authorize responded success=false: %s", string(body))
	}
	return &out, nil
}

// ─── Multi-item authorize (first premium + renewal / loan) ─────────────────

// AuthorizeItemOutcome is one item of a beimscollections authorize response,
// read on its own because the outer envelope can say success while an item
// failed (success_count / failure_count).
type AuthorizeItemOutcome struct {
	Index   int
	Success bool
	Data    json.RawMessage
	Error   string
}

// AuthorizeResult is the parsed outcome of one AuthorizeItems call. Raw is the
// response body exactly as beimscollections sent it; it is what gets stored, so
// fields this struct does not model are never lost.
type AuthorizeResult struct {
	StatusCode int
	Raw        json.RawMessage
	Success    bool
	Message    string
	// Items is empty when the response carries no per-item breakdown; the
	// envelope's Success then stands for every item sent.
	Items []AuthorizeItemOutcome
}

// AuthorizeHTTPError is returned when beimscollections answers with a non-2xx
// status or a body that cannot be used. Body is kept verbatim so the caller can
// persist what IMS actually said instead of only an error string.
type AuthorizeHTTPError struct {
	StatusCode int
	Body       []byte
	Reason     string
}

func (e *AuthorizeHTTPError) Error() string {
	return fmt.Sprintf("beimscollections authorize: %s (status=%d response=%s)", e.Reason, e.StatusCode, string(e.Body))
}

// AuthorizeItems POSTs {baseurl}/v1/collections/authorize with the given items
// as the request array — the same call for a first-premium item and for renewal
// or loan items. idempotencyKey is sent as the Idempotency-Key header: because
// beimscollections keys idempotency per item, the caller sends ONE item per call
// under that item's own UUID (activities.authorizeItemIdempotencyKey),
// unchanged across attempts, so a request it has already booked is recognised.
func (c *CollectionsClient) AuthorizeItems(ctx context.Context, items []map[string]any, idempotencyKey string) (*AuthorizeResult, error) {
	payload, err := json.Marshal(items)
	if err != nil {
		return nil, fmt.Errorf("marshal authorize collection items: %w", err)
	}

	if c.LogRequest {
		log.Info(ctx, "CollectionsClient.AuthorizeItems request key=%s items=%d body=%s", idempotencyKey, len(items), string(payload))
	}

	// API Security SOP 3.6: no call without x-user-id. The activity puts the item's
	// user_id on the context (withRequestUserID); beimscollections compares it with the body.
	if uid, ok := ctx.Value(constants.RequestUserIDContextKey).(string); !ok || uid == "" {
		return nil, errors.New("x-user-id not found in context")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/collections/authorize", bytes.NewBuffer(payload))
	if err != nil {
		return nil, fmt.Errorf("create authorize collection request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		httpReq.Header.Set("Idempotency-Key", idempotencyKey)
	}

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "CollectionsClient.AuthorizeItems: call failed key=%s: %v", idempotencyKey, err)
		return nil, fmt.Errorf("beimscollections authorize call failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	log.Info(ctx, "CollectionsClient.AuthorizeItems key=%s items=%d status=%d response=%s", idempotencyKey, len(items), resp.StatusCode, string(body))

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusAccepted {
		return nil, &AuthorizeHTTPError{StatusCode: resp.StatusCode, Body: body, Reason: "non-success HTTP status"}
	}
	out, err := ParseAuthorizeResponse(resp.StatusCode, body)
	if err != nil {
		return nil, &AuthorizeHTTPError{StatusCode: resp.StatusCode, Body: body, Reason: err.Error()}
	}
	return out, nil
}

// ParseAuthorizeResponse reads a beimscollections authorize body. The frontend
// that already calls this API accepts three shapes, so all three are read here:
//
//   - an ARRAY of per-item results;
//   - an object with the per-item list in "items" or "data.items";
//   - an object with no per-item list (a single item), where the envelope's own
//     success stands for the item.
//
// An item — or the envelope — succeeded when success is true, or when success
// is absent, no error is present, and any status_code is 2xx.
func ParseAuthorizeResponse(statusCode int, body []byte) (*AuthorizeResult, error) {
	out := &AuthorizeResult{StatusCode: statusCode, Raw: json.RawMessage(body)}
	trimmed := bytes.TrimSpace(body)

	if len(trimmed) > 0 && trimmed[0] == '[' {
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, fmt.Errorf("decode authorize collection response: %w", err)
		}
		out.Items = authorizeOutcomes(arr)
		if len(out.Items) == 0 {
			return nil, fmt.Errorf("responded with an empty result list")
		}
		out.Success = true
		for _, it := range out.Items {
			if !it.Success {
				out.Success = false
				break
			}
		}
		return out, nil
	}

	var env struct {
		Success    *bool             `json:"success"`
		StatusCode *int              `json:"status_code"`
		Message    string            `json:"message"`
		Error      json.RawMessage   `json:"error"`
		Data       json.RawMessage   `json:"data"`
		Items      []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("decode authorize collection response: %w", err)
	}

	rawItems := env.Items
	if len(rawItems) == 0 && len(env.Data) > 0 {
		var inner struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(env.Data, &inner); err == nil {
			rawItems = inner.Items
		} else {
			var arr []json.RawMessage
			if json.Unmarshal(env.Data, &arr) == nil {
				rawItems = arr
			}
		}
	}

	out.Message = env.Message
	out.Success = authorizeOK(env.Success, env.StatusCode, len(env.Error) > 0)
	out.Items = authorizeOutcomes(rawItems)

	// Without a per-item list the envelope is all there is: a failed envelope
	// means nothing was recorded.
	if len(out.Items) == 0 && !out.Success {
		return nil, fmt.Errorf("responded success=false")
	}
	return out, nil
}

// authorizeOK applies the success rule shared by items and the envelope.
func authorizeOK(success *bool, statusCode *int, hasError bool) bool {
	if success != nil {
		return *success
	}
	if hasError {
		return false
	}
	return statusCode == nil || (*statusCode >= 200 && *statusCode < 300)
}

// authorizeOutcomes reads each raw item on its own. An item with no data field
// keeps its whole body as Data, so receipt fields sitting at the item's root
// are not lost.
func authorizeOutcomes(rawItems []json.RawMessage) []AuthorizeItemOutcome {
	var outcomes []AuthorizeItemOutcome
	for position, raw := range rawItems {
		var it struct {
			Index      *int            `json:"index"`
			Success    *bool           `json:"success"`
			StatusCode *int            `json:"status_code"`
			Message    string          `json:"message"`
			Data       json.RawMessage `json:"data"`
			Error      json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(raw, &it); err != nil {
			outcomes = append(outcomes, AuthorizeItemOutcome{Index: position, Error: "unreadable item in response"})
			continue
		}
		idx := position
		if it.Index != nil {
			idx = *it.Index
		}
		oc := AuthorizeItemOutcome{Index: idx, Data: it.Data}
		if len(oc.Data) == 0 {
			oc.Data = raw
		}
		oc.Success = authorizeOK(it.Success, it.StatusCode, len(it.Error) > 0)
		if !oc.Success {
			oc.Error = authorizeErrorText(it.Error, it.Message)
		}
		outcomes = append(outcomes, oc)
	}
	return outcomes
}

// authorizeErrorText reads an item's failure reason from error.message, a bare
// error string, or message, in that order.
func authorizeErrorText(errField json.RawMessage, message string) string {
	if len(errField) > 0 {
		var obj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(errField, &obj) == nil && obj.Message != "" {
			return obj.Message
		}
		var s string
		if json.Unmarshal(errField, &s) == nil && s != "" {
			return s
		}
	}
	if message != "" {
		return message
	}
	return "could not record payment"
}

// CollectionStatusItem is one collection beimscollections holds for a
// net_banking_ref. Raw is the item exactly as received; it is what gets stored
// as the item's data, so receipt fields this struct does not model are kept.
type CollectionStatusItem struct {
	Status         string          `json:"status"`
	TransactionID  int64           `json:"transaction_id"`
	TransactionRef string          `json:"transaction_ref"`
	PolicyNumber   string          `json:"policy_number"`
	CollectionType string          `json:"collection_type"`
	TotalPayable   float64         `json:"total_payable"`
	ReceiptNumber  string          `json:"receipt_number"`
	ReceiptID      int64           `json:"receipt_id"`
	CreatedAt      string          `json:"created_at"`
	Raw            json.RawMessage `json:"-"`
}

// CollectionStatus is the answer of GET /v1/collections/status.
type CollectionStatus struct {
	Found          bool
	NetBankingRef  string
	TotalCollected float64
	Items          []CollectionStatusItem
}

// ParseCollectionStatus reads the status body. A body without an explicit
// data.found flag is an error, never "not found": "could not tell" and "never
// booked" must not look the same, because the second one allows a second booking.
func ParseCollectionStatus(body []byte) (*CollectionStatus, error) {
	var env struct {
		Success *bool `json:"success"`
		Data    struct {
			Found          *bool             `json:"found"`
			NetBankingRef  string            `json:"net_banking_ref"`
			TotalCollected float64           `json:"total_collected"`
			Items          []json.RawMessage `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &env); err != nil {
		return nil, fmt.Errorf("decode collection status response: %w", err)
	}
	if env.Success != nil && !*env.Success {
		return nil, fmt.Errorf("collection status reported success=false")
	}
	if env.Data.Found == nil {
		return nil, fmt.Errorf("collection status response has no data.found flag")
	}
	out := &CollectionStatus{Found: *env.Data.Found, NetBankingRef: env.Data.NetBankingRef, TotalCollected: env.Data.TotalCollected}
	for _, raw := range env.Data.Items {
		var it CollectionStatusItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return nil, fmt.Errorf("decode collection status item: %w", err)
		}
		it.Raw = raw
		out.Items = append(out.Items, it)
	}
	return out, nil
}

// GetCollectionStatus asks beimscollections which collections it holds for a
// net_banking_ref (we send <transaction_id>-<indent_id> there). Read-only and safe to
// repeat. Any non-200 answer or unreadable body is an error: the caller must
// treat that as "unknown", not as "not booked".
func (c *CollectionsClient) GetCollectionStatus(ctx context.Context, netBankingRef string) (*CollectionStatus, error) {
	endpoint := c.BaseURL + "/v1/collections/status?net_banking_ref=" + url.QueryEscape(netBankingRef)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create collection status request: %w", err)
	}
	forwardUserID(ctx, httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "CollectionsClient.GetCollectionStatus: call failed ref=%s: %v", netBankingRef, err)
		return nil, fmt.Errorf("beimscollections status call failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	log.Info(ctx, "CollectionsClient.GetCollectionStatus ref=%s status=%d response=%s", netBankingRef, resp.StatusCode, string(body))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("beimscollections status: HTTP %d: %s", resp.StatusCode, string(body))
	}
	return ParseCollectionStatus(body)
}
