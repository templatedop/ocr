// Package client — PMTGW (unified Payment Gateway) outbound client.
// See docs/PMTGW_Backend_Implementation.md §5.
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

	"customer-service/core/dto"
)

// PMTGWClient calls the PMTGW Indent Creation and Status Check APIs. Same
// shape as SMSClient — one HTTP client, config-driven, no encryption here
// (see §8: indent_id encryption for the checkout redirect happens in the
// frontend, not this backend).
type PMTGWClient struct {
	BaseURL       string
	CheckoutURL   string
	APIKey        string
	ApplicationID int64
	HTTPClient    *http.Client
}

// NewPMTGWClient constructs the client from the `pmtgw` config block.
func NewPMTGWClient(baseURL, checkoutURL, apiKey string, applicationID int64, timeout time.Duration) *PMTGWClient {
	return &PMTGWClient{
		BaseURL:       baseURL,
		CheckoutURL:   checkoutURL,
		APIKey:        apiKey,
		ApplicationID: applicationID,
		HTTPClient:    &http.Client{Timeout: timeout},
	}
}

// CreateIndent calls the PMTGW Indent Creation API. Returns the raw
// indent_id on success — the caller (CreateIndentActivity) is responsible for
// persisting INITIATED/CREATED/FAILED transitions around this call.
func (c *PMTGWClient) CreateIndent(ctx context.Context, req dto.IndentCreateRequest) (*dto.IndentCreateResponse, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal indent create request: %w", err)
	}

	url := c.BaseURL + "/indent/unified"

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(payload))
	if err != nil {
		return nil, fmt.Errorf("create indent request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-API-Key", c.APIKey)

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "PMTGWClient.CreateIndent: call failed txn=%s: %v", req.TransactionID, err)
		return nil, fmt.Errorf("PMTGW indent create call failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	log.Info(ctx, "PMTGWClient.CreateIndent txn=%s status=%d response=%s", req.TransactionID, resp.StatusCode, string(body))

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("PMTGW indent create returned status=%d response=%s", resp.StatusCode, string(body))
	}

	var envelope struct {
		dto.IndentCreateResponse
		Data struct {
			IndentID          string `json:"indent_id"`
			Amount            any    `json:"amount"`
			IndentStatus      string `json:"indent_status"`
			IndentCreatedDate string `json:"indent_created_date"`
			// DQR only (Section 6.3) — base64-encoded signed UPI QR payload.
			QRString string `json:"qr_string"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode indent create response: %w", err)
	}

	indentID := envelope.Data.IndentID
	if indentID == "" {
		indentID = envelope.IndentID
	}
	if indentID == "" {
		return nil, fmt.Errorf("PMTGW indent create response missing indent_id: %s", string(body))
	}

	status := envelope.Data.IndentStatus
	if status == "" {
		status = envelope.Status
	}

	amountStr := req.Amount
	if envelope.Data.Amount != nil {
		amountStr = fmt.Sprintf("%v", envelope.Data.Amount)
	} else if envelope.IndentAmount != "" {
		amountStr = envelope.IndentAmount
	}

	qrString := envelope.Data.QRString
	if qrString == "" {
		qrString = envelope.QRString
	}
	if req.Gateway == "SBIDQR" && qrString == "" {
		// A DQR indent with no QR is unusable: there is no checkout page to
		// fall back to, so the customer has nothing to scan. Fail here rather
		// than returning an indent the caller cannot render.
		return nil, fmt.Errorf("PMTGW DQR indent create response missing qr_string: %s", string(body))
	}

	out := dto.IndentCreateResponse{
		TransactionID: req.TransactionID,
		IndentID:      indentID,
		IndentAmount:  amountStr,
		Status:        NormaliseIndentStatus(status),
		QRString:      qrString,
	}
	return &out, nil
}

// NormaliseIndentStatus maps PMTGW's human-readable indent_status ("Created",
// "Signed QR Generated") onto the values chk_payment_txn_indent_status accepts
// (migrations 032, 041). Anything unrecognised becomes CREATED: the PG issued
// an indent_id, so the customer can pay against it, and refusing to store a
// status we did not anticipate would throw that away.
func NormaliseIndentStatus(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "SIGNED QR GENERATED", "SIGNED_QR_GENERATED", "QR GENERATED":
		return "SIGNED_QR_GENERATED"
	case "FAILED":
		return "FAILED"
	default:
		return "CREATED"
	}
}

// CheckTransactionStatus calls the PMTGW Status Check API directly. Per the
// integration doc this must NOT be polled routinely — it is only ever called
// from CheckTransactionStatusActivity, which is used exclusively by the
// reconciliation job / the exceptional fallback in the sbiepay-status-check
// handler (see docs/PMTGW_Backend_Implementation.md §7).
func (c *PMTGWClient) CheckTransactionStatus(ctx context.Context, transactionID, indentID string) (*dto.StatusCheckResponse, error) {
	reqBody := dto.StatusCheckRequest{TransactionID: transactionID, IndentID: indentID}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal status check request: %w", err)
	}

	// Per the PG integration doc (§3): POST {baseurl}/check-transaction-status/unified
	url := c.BaseURL + "/check-transaction-status/unified"

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(payload))
	if err != nil {
		return nil, fmt.Errorf("create status check request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("X-API-Key", c.APIKey)

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "PMTGWClient.CheckTransactionStatus: call failed txn=%s indent=%s: %v", transactionID, indentID, err)
		return nil, fmt.Errorf("PMTGW status check call failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	log.Info(ctx, "PMTGWClient.CheckTransactionStatus txn=%s indent=%s status=%d response=%s", transactionID, indentID, resp.StatusCode, string(body))

	// PMTGW returns 202 (success:true, status_code:202, "request accepted for
	// processing") when the status check itself is still in flight, with
	// status.interim_status set and final_status empty. That is a legitimate
	// not-final-yet response, not a failure, so it is parsed the same as 200 --
	// only a genuine 4xx/5xx from the gateway is treated as an error here.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("PMTGW status check returned status=%d response=%s", resp.StatusCode, string(body))
	}

	return ParseStatusCheckResponse(body, transactionID, indentID)
}

// pmtgwText turns a PMTGW JSON value into text. PMTGW sends null, "NA" or a
// number where the integration document shows a string; all of null, "" and
// "NA" mean "no value".
func pmtgwText(v any) string {
	switch t := v.(type) {
	case string:
		s := strings.TrimSpace(t)
		if strings.EqualFold(s, "NA") || strings.EqualFold(s, "N/A") || strings.EqualFold(s, "null") {
			return ""
		}
		return s
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return ""
	}
}

// ParseStatusCheckResponse reads a PMTGW status-check body.
//
// The live gateway nests the answer under "data" in five groups:
//
//	data.indent_details {transaction_id, indent_id, ...}
//	data.amount         {indent_amount, transaction_processed_amount, currency}
//	data.status         {indent_status, interim_status, final_status, sub_status, status_description}
//	data.identifiers    {rrn, arn, bank_transaction_id, cin}
//	data.timestamps     {...}
//
// Only data.status used to be read, so the identifiers and the processed amount
// never reached payment_transaction (rrn, bank_transaction_id, reference_number
// and transaction_processed_amount were NULL on every row settled by a status
// check). The flat shape the integration document shows (identifiers inside
// "status", ids at the top) is still accepted. final_status is returned as PMTGW
// sent it; dto.NormalizeFinalStatus maps it.
func ParseStatusCheckResponse(body []byte, transactionID, indentID string) (*dto.StatusCheckResponse, error) {
	type nested struct {
		dto.StatusCheckResponse
		IndentDetails struct {
			TransactionID any `json:"transaction_id"`
			IndentID      any `json:"indent_id"`
		} `json:"indent_details"`
		Amount struct {
			ProcessedAmount any `json:"transaction_processed_amount"`
		} `json:"amount"`
		Identifiers struct {
			RRN               any `json:"rrn"`
			ARN               any `json:"arn"`
			BankTransactionID any `json:"bank_transaction_id"`
			CIN               any `json:"cin"`
		} `json:"identifiers"`
	}
	var env struct {
		nested
		Data *nested `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode status check response: %w", err)
	}

	src := &env.nested
	if env.Data != nil {
		src = env.Data
	}
	out := src.StatusCheckResponse

	// "NA" is PMTGW's "no value" inside the status group too.
	st := &out.Status
	for _, f := range []*string{&st.SubStatus, &st.StatusDescription, &st.RRN, &st.ARN, &st.BankTransactionID, &st.CIN, &st.ProcessedAmount} {
		*f = pmtgwText(*f)
	}
	fill := func(dst *string, v any) {
		if *dst == "" {
			*dst = pmtgwText(v)
		}
	}
	fill(&st.RRN, src.Identifiers.RRN)
	fill(&st.ARN, src.Identifiers.ARN)
	fill(&st.BankTransactionID, src.Identifiers.BankTransactionID)
	fill(&st.CIN, src.Identifiers.CIN)
	fill(&st.ProcessedAmount, src.Amount.ProcessedAmount)
	fill(&out.TransactionID, src.IndentDetails.TransactionID)
	fill(&out.IndentID, src.IndentDetails.IndentID)

	if out.TransactionID == "" {
		out.TransactionID = transactionID
	}
	if out.IndentID == "" {
		out.IndentID = indentID
	}
	return &out, nil
}
