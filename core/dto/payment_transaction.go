// Package dto — PMTGW payment gateway request/response shapes.
// See docs/PMTGW_Backend_Implementation.md and the source integration doc
// (PMTGW_Integration_Doc_09012025 — Indent Creation, Status Check, Callback).
package dto

import "encoding/json"

// IndentCreateRequest is the JSON body of POST /v1/payment/sbiepay-indent.
// Field names/casing mirror the PMTGW Indent Creation API request table so the
// payload built here maps 1:1 onto client.PMTGWClient.CreateIndent's outbound
// call — no re-shaping between the HTTP layer and the outbound client.
type IndentCreateRequest struct {
	ApplicationID   int64  `json:"application_id" validate:"required"`
	TransactionID   string `json:"transaction_id" validate:"required,max=30"`
	TransactionNote string `json:"transaction_note" validate:"required,max=255"`
	FacilityID      string `json:"facility_id" validate:"required,max=50"`
	UserID          string `json:"user_id" validate:"required,max=50"`
	Pincode         string `json:"pincode,omitempty"`

	// GatewayParams — SBIPOS-specific, optional for SBIEPAY.
	GatewayParams *GatewayParams `json:"gateway_params,omitempty"`

	// AppParams — free-form key/value bag specific to the calling app.
	AppParams map[string]any `json:"app_params,omitempty"`

	ProductID      string            `json:"product_id" validate:"required,max=100"`
	AccountHead    map[string]string `json:"account_head,omitempty"`
	Amount         string            `json:"amount" validate:"required"`
	GSTBreakup     string            `json:"gstbreakup,omitempty"`
	AuthType       string            `json:"authtype,omitempty" validate:"omitempty,oneof=CUSTOM PASSWORD BIOMETRIC OTP"`
	Platform       string            `json:"platform" validate:"required,oneof=INTERNAL EXTERNAL MOBILE WEB KIOSK"`
	NetworkAddress string            `json:"network_address,omitempty"`
	Gateway        string            `json:"gateway" validate:"required,oneof=SBIEPAY SBIPOS SBIDQR"`
	PaymentChannel string            `json:"payment_channel" validate:"required,oneof=UPI CARD NB NETBANKING NEFT ALL"`
	// DQR added for Section 6.2, which mandates payment_mode = DQR when
	// gateway = SBIDQR. Keep in sync with handler.PaymentIndentRequest and its
	// generated validator, and with the chk_payment_txn_payment_mode CHECK.
	PaymentMode string `json:"payment_mode" validate:"required,oneof=BQR UPI UPIN CC DC NB NEFT DQR ALL"`
}

// GatewayParams carries SBIPOS-specific fields; NULL/omitted for SBIEPAY.
type GatewayParams struct {
	Pincode       string `json:"pincode,omitempty"`
	CounterNumber string `json:"counter_number,omitempty"`
	ShiftNumber   string `json:"shift_number,omitempty"`
}

// IndentCreateResponse is what client.PMTGWClient.CreateIndent returns on a
// successful (HTTP 201) PMTGW response, and what POST
// /v1/payment/sbiepay-indent echoes back to the frontend.
type IndentCreateResponse struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
	IndentAmount  string `json:"amount"`
	Status        string `json:"status"`

	// QRString is set only for gateway = SBIDQR (Section 6.3): a base64-encoded
	// signed UPI QR payload. DQR has no checkout redirect — the caller
	// base64-decodes this to a upi:// intent string and renders it as a QR for
	// the customer to scan. Empty for every redirect gateway.
	QRString string `json:"qr_string,omitempty"`
}

// StatusCheckRequest is the JSON body of POST /v1/payment/sbiepay-status-check.
// Matches the frontend's existing CHECK_PAYMENT_STATUS_SBI contract.
type StatusCheckRequest struct {
	TransactionID string `json:"transaction_id" validate:"required,max=30"`
	IndentID      string `json:"indent_id" validate:"required,max=30"`
}

// StatusCheckResponse is the response for both the DB-backed common path and
// the exceptional live-PMTGW fallback (see handler §7). status mirrors the
// PMTGW Status Check API's shape so the frontend's existing polling code
// (which reads status.final_status) needs no change.
type StatusCheckResponse struct {
	TransactionID string       `json:"transaction_id"`
	IndentID      string       `json:"indent_id"`
	Status        StatusDetail `json:"status"`
	FailureReason string       `json:"failure_reason,omitempty"`

	// Authorize is the outcome of the backend's beimscollections authorize call
	// (first premium and renewal alike). Absent until the call has been tried.
	// The frontend keeps polling while final_status is SUCCESS and
	// authorize.success is false — the receipt numbers live here.
	Authorize *AuthorizeSummary `json:"authorize,omitempty"`
}

// AuthorizeSummary is the client-facing view of payment_transaction.authorize_response.
type AuthorizeSummary struct {
	Success  bool `json:"success"`
	Attempts int  `json:"attempts,omitempty"`
	// Reason says why the latest attempt failed, in words that carry no URL or
	// internal detail (the raw error stays in authorize_response.last_error).
	Reason string                 `json:"reason,omitempty"`
	Items  []AuthorizeItemSummary `json:"items,omitempty"`
}

// AuthorizeItemSummary is one authorised (or refused) collection item, in the
// order the items were sent.
type AuthorizeItemSummary struct {
	Index           int    `json:"index"`
	PolicyNumber    string `json:"policy_number,omitempty"`
	Success         bool   `json:"success"`
	ReceiptNumber   string `json:"receipt_number,omitempty"`
	ReceiptID       any    `json:"receipt_id,omitempty"`
	TransactionRef  string `json:"transaction_ref,omitempty"`
	TransactionDate string `json:"transaction_date,omitempty"`
	Status          string `json:"status,omitempty"`
	Error           string `json:"error,omitempty"`
}

// StoredAuthorize is the JSON written to payment_transaction.authorize_response.
// Items is indexed against the items sent (app_params.authorize_items, or the
// single first-premium item) so a retry can skip what is already recorded;
// LastResponse keeps the raw beimscollections body of the latest call verbatim.
type StoredAuthorize struct {
	Success  bool `json:"success"`
	Attempts int  `json:"attempts"`
	// TransportFailures counts attempts that got no answer from beimscollections
	// (timeout, unreachable). They do not advance Attempts, so the retry reuses the
	// same Idempotency-Key and IMS can recognise a request it already booked.
	TransportFailures int `json:"transport_failures,omitempty"`
	// NeedsReconciliation is set when beimscollections rejected the request as a
	// duplicate Idempotency-Key: the earlier request under that key WAS processed,
	// so whether the payment is booked is unknown. ClaimAuthorize refuses the row
	// until a person checks IMS, because retrying under a new key could book twice.
	NeedsReconciliation bool            `json:"needs_reconciliation,omitempty"`
	Items               []StoredItem    `json:"items"`
	LastResponse        json.RawMessage `json:"last_response,omitempty"`
	LastError           string          `json:"last_error,omitempty"`
}

// StoredItem is one item's outcome inside StoredAuthorize.
type StoredItem struct {
	Index        int             `json:"index"`
	PolicyNumber string          `json:"policy_number,omitempty"`
	Success      bool            `json:"success"`
	Data         json.RawMessage `json:"data,omitempty"`
	Error        string          `json:"error,omitempty"`
}

// StatusDetail is the nested "status" object of StatusCheckResponse.
type StatusDetail struct {
	IndentStatus      string `json:"indent_status,omitempty"`
	InterimStatus     string `json:"interim_status,omitempty"`
	FinalStatus       string `json:"final_status,omitempty"` // SUCCESS | FAILED | PENDING
	SubStatus         string `json:"sub_status,omitempty"`
	StatusDescription string `json:"status_description,omitempty"`
	RRN               string `json:"rrn,omitempty"`
	ARN               string `json:"arn,omitempty"`
	BankTransactionID string `json:"bank_transaction_id,omitempty"`
	CIN               string `json:"cin,omitempty"`
	ProcessedAmount   string `json:"transaction_processed_amount,omitempty"`
}

// CallbackPayload is the JSON body PMTGW POSTs to /v1/payment/callback. The
// handler validates the shared secret, persists this payload (PersistCallbackActivity)
// and returns {callback_ack_status, callback_ack_time} immediately — no heavy
// App/DB logic in the handler itself, per the integration doc.
type CallbackPayload struct {
	ApplicationID              int64  `json:"application_id" validate:"required"`
	TransactionID              string `json:"transaction_id" validate:"required,max=30"`
	IndentID                   string `json:"indent_id" validate:"required,max=30"`
	FinalStatus                string `json:"final_status" validate:"required,oneof=SUCCESS FAILED PENDING"`
	SubStatus                  string `json:"sub_status,omitempty"`
	StatusDescription          string `json:"status_description,omitempty"`
	TransactionProcessedAmount string `json:"transaction_processed_amount,omitempty"`
	RRN                        string `json:"rrn,omitempty"`
	ARN                        string `json:"arn,omitempty"`
	BankTransactionID          string `json:"bank_transaction_id,omitempty"`
	CIN                        string `json:"cin,omitempty"`
	SharedSecret               string `json:"shared_secret,omitempty"`

	// Section 3 fields the callback carries that were previously ignored. The
	// columns have existed since migration 032 and are read back on every
	// status check, but nothing wrote them, so they read NULL forever.
	IndentStatusDetails string `json:"indent_status_details,omitempty"`
	InterimStatus       string `json:"interim_status,omitempty"`
	Currency            string `json:"currency,omitempty"`
	ReferenceNumber     string `json:"reference_number,omitempty"`

	// The bank's own clocks (Section 3 "timestamps"). Stored verbatim when
	// present — reconciliation against the PG's records is worthless if both
	// sides record our receive-time instead of the bank's event time.
	// RFC3339 ("2024-01-15T10:32:15Z") or "YYYY-MM-DD HH:MM:SS"; anything
	// unparseable falls back to NOW(), the previous behaviour.
	TransactionProcessedAt string `json:"transaction_processed_at,omitempty"`
	IndentUpdatedAt        string `json:"indent_updated_at,omitempty"`
}

// CallbackAckResponse is the immediate 200 OK the callback handler returns —
// persist + ACK only; the AuthorizeCollectionActivity step continues in the
// workflow after this response is sent.
type CallbackAckResponse struct {
	CallbackAckStatus string `json:"callback_ack_status"`
	CallbackAckTime   string `json:"callback_ack_time"`
}

// ─── Section 5 / 7 — service rendered status and refund streaming ──────────

// ServiceRenderedRequest is the body of the endpoint an application team calls
// once it knows whether the service behind a payment was actually delivered.
// This is the write that arms an auto-refund: PG picks up rows where
// final_status = SUCCESS and service_rendered_status = FALSE.
type ServiceRenderedRequest struct {
	TransactionID string `json:"transaction_id" validate:"required,max=30"`
	IndentID      string `json:"indent_id" validate:"required,max=30"`
	// RENDERED / NOT_RENDERED / PARTIAL. PARTIAL is refund-eligible.
	ServiceRenderedState string `json:"service_rendered_state" validate:"required,oneof=RENDERED NOT_RENDERED PARTIAL"`
	// How much of the collected amount was actually delivered. Required in
	// practice for PARTIAL — without it there is no way to compute what to
	// refund, and the whole collection is treated as refundable.
	ServiceRenderedAmount *float64 `json:"service_rendered_amount,omitempty"`
	ReferenceNumber       string   `json:"reference_number,omitempty"`
	Remarks               string   `json:"remarks,omitempty"`
}

// RefundAssessmentRequest is this team's refund proposal for a transaction.
// Section 7 allows one proposal plus exactly one subsequent attempt; set
// Subsequent to true for the latter, which is only accepted once the first
// refund has actually been processed by the PG.
type RefundAssessmentRequest struct {
	TransactionID    string  `json:"transaction_id" validate:"required,max=30"`
	IndentID         string  `json:"indent_id" validate:"required,max=30"`
	IsRefundEligible bool    `json:"is_refund_eligible"`
	RefundType       string  `json:"refund_type,omitempty" validate:"omitempty,oneof=FULL PARTIAL"`
	RefundAmount     float64 `json:"refund_amount,omitempty"`
	RefundRemarks    string  `json:"refund_remarks,omitempty"`
	Subsequent       bool    `json:"subsequent,omitempty"`
}

// RefundStreamRecord is one row of the Section 7 payload streamed to the
// Payment Gateway over Kafka. Field names follow Section 7's column list
// verbatim (appid, service_tran_id, trans_amount, channel_type, pay_mode,
// trans_status, trans_date …) rather than this service's own column names —
// the PG consumes this shape, so it is the contract, and the mapping from
// payment_transaction lives in one place: NewRefundStreamRecord.
//
// No Kafka producer exists in this codebase yet (see
// docs/PMTGW_Backend_Implementation.md §10) — this type is the payload it
// will publish, and is already usable for a file/HTTP handoff in the meantime.
type RefundStreamRecord struct {
	AppID           int64   `json:"appid"`
	ServiceTranID   string  `json:"service_tran_id"`
	FacilityID      string  `json:"facility_id,omitempty"`
	TransAmount     float64 `json:"trans_amount"`
	Platform        string  `json:"platform,omitempty"`
	ProductID       string  `json:"product_id,omitempty"`
	Gateway         string  `json:"gateway,omitempty"`
	ChannelType     string  `json:"channel_type,omitempty"`
	PayMode         string  `json:"pay_mode,omitempty"`
	IndentID        string  `json:"indent_id,omitempty"`
	TransStatus     string  `json:"trans_status"`
	TransStatusDesc string  `json:"transaction_status_desc,omitempty"`

	TransDate              string `json:"trans_date"`
	TransactionProcessedAt string `json:"transaction_processed_at,omitempty"`

	ServiceRenderedStatus bool     `json:"service_rendered_status"`
	ServiceRenderedState  string   `json:"service_rendered_state,omitempty"`
	ServiceRenderedAmount *float64 `json:"service_rendered_amount,omitempty"`

	RRN               string `json:"rrn,omitempty"`
	ReferenceNumber   string `json:"reference_number,omitempty"`
	StatusDescription string `json:"status_description,omitempty"`

	CallbackAckStatus string `json:"callback_ack_status,omitempty"`
	CallbackAckTime   string `json:"callback_ack_time,omitempty"`

	MobileNumber string `json:"mobile_number,omitempty"`
	EmailID      string `json:"email_id,omitempty"`

	EligibleRefundAmount      *float64 `json:"eligible_refund_amount,omitempty"`
	PreviouslyRefundedAmount  float64  `json:"previously_refunded_amount"`
	RemainingRefundableAmount *float64 `json:"remaining_refundable_amount,omitempty"`

	IsRefundEligible  *bool    `json:"is_refund_eligible,omitempty"`
	RefundType        string   `json:"refund_type,omitempty"`
	RefundAmount      *float64 `json:"refund_amount,omitempty"`
	RefundRemarks     string   `json:"refund_remarks,omitempty"`
	IsRefundProcessed *bool    `json:"is_refund_processed,omitempty"`
	RefundProcessedAt string   `json:"refund_processed_at,omitempty"`

	IsSubsequentRefundEligible  *bool    `json:"is_subsequent_refund_eligible,omitempty"`
	SubsequentRefundType        string   `json:"subsequent_refund_type,omitempty"`
	SubsequentRefundAmount      *float64 `json:"subsequent_refund_amount,omitempty"`
	SubsequentRefundRemarks     string   `json:"subsequent_refund_remarks,omitempty"`
	IsSubsequentRefundProcessed *bool    `json:"is_subsequent_refund_processed,omitempty"`
	SubsequentRefundProcessedAt string   `json:"subsequent_refund_processed_at,omitempty"`
}
