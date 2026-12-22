// Package domain — PMTGW payment transaction (migration 032_payment_transactions.sql).
package domain

import (
	"encoding/json"
	"time"
)

// PaymentTransaction mirrors customer_core.payment_transaction — one row per
// indent, inserted before calling PMTGW (indent_status = INITIATED) so every
// attempt has a durable row. Uniquely identified by (TransactionID, IndentID).
//
// JSONB columns use json.RawMessage (pgx's native jsonb mapping), matching the
// convention already used for huf_details/mwpa_details/match_details elsewhere
// in this package.
type PaymentTransaction struct {
	ID int64 `db:"id"`

	// Indent Creation request fields.
	ApplicationID   int64           `db:"application_id"`
	TransactionID   string          `db:"transaction_id"`
	TransactionNote string          `db:"transaction_note"`
	FacilityID      string          `db:"facility_id"`
	UserID          string          `db:"user_id"`
	GWPincode       *string         `db:"gw_pincode"`
	GWCounterNumber *string         `db:"gw_counter_number"`
	GWShiftNumber   *string         `db:"gw_shift_number"`
	AppParams       json.RawMessage `db:"app_params"`
	ProductID       string          `db:"product_id"`
	AccountHead     json.RawMessage `db:"account_head"`
	GSTBreakup      *string         `db:"gstbreakup"`
	AuthType        *string         `db:"authtype"`
	Platform        string          `db:"platform"`
	NetworkAddress  *string         `db:"network_address"`
	Gateway         string          `db:"gateway"`
	PaymentChannel  string          `db:"payment_channel"`
	PaymentMode     string          `db:"payment_mode"`

	// Indent Creation response fields.
	IndentID        *string    `db:"indent_id"`
	IndentAmount    float64    `db:"indent_amount"`
	IndentStatus    string     `db:"indent_status"` // INITIATED | CREATED | SIGNED_QR_GENERATED | FAILED
	IndentCreatedAt *time.Time `db:"indent_created_at"`
	FailureReason   *string    `db:"failure_reason"`

	// DQR (Section 6). Base64-encoded signed UPI QR payload, present only when
	// Gateway == SBIDQR — there is no checkout redirect for DQR, the customer
	// scans this instead. Migration 041.
	QRString *string `db:"qr_string"`

	// Status Check / Callback response fields.
	TransactionProcessedAmount *float64   `db:"transaction_processed_amount"`
	Currency                   string     `db:"currency"`
	IndentStatusDetails        *string    `db:"indent_status_details"`
	InterimStatus              *string    `db:"interim_status"`
	FinalStatus                *string    `db:"final_status"` // SUCCESS | FAILED | PENDING
	SubStatus                  *string    `db:"sub_status"`
	StatusDescription          *string    `db:"status_description"`
	RRN                        *string    `db:"rrn"`
	ARN                        *string    `db:"arn"`
	BankTransactionID          *string    `db:"bank_transaction_id"`
	CIN                        *string    `db:"cin"`
	TransactionProcessedAt     *time.Time `db:"transaction_processed_at"`
	IndentUpdatedAt            *time.Time `db:"indent_updated_at"`

	// Callback acknowledgement.
	CallbackReceivedAt *time.Time `db:"callback_received_at"`
	CallbackAckStatus  *string    `db:"callback_ack_status"` // ACK
	CallbackAckTime    *time.Time `db:"callback_ack_time"`

	// Service Rendered Status Data Streaming (Section 5).
	ServiceRenderedStatus *bool      `db:"service_rendered_status"`
	ServiceRenderedAt     *time.Time `db:"service_rendered_at"`
	StreamedToPGAt        *time.Time `db:"streamed_to_pg_at"`

	// Refund streaming payload (Section 7 — migration 041).
	//
	// ServiceRenderedState is the 3-valued companion to the Section 5 boolean
	// above: RENDERED / NOT_RENDERED / PARTIAL. The boolean cannot express
	// PARTIAL, and PARTIAL is exactly what drives a partial refund, so both are
	// kept and SetServiceRendered writes them together.
	MobileNumber          *string  `db:"mobile_number"`
	EmailID               *string  `db:"email_id"`
	ReferenceNumber       *string  `db:"reference_number"`
	ServiceRenderedState  *string  `db:"service_rendered_state"`
	ServiceRenderedAmount *float64 `db:"service_rendered_amount"`

	// Refund eligibility — first attempt.
	EligibleRefundAmount      *float64   `db:"eligible_refund_amount"`
	PreviouslyRefundedAmount  float64    `db:"previously_refunded_amount"` // NOT NULL DEFAULT 0
	RemainingRefundableAmount *float64   `db:"remaining_refundable_amount"`
	IsRefundEligible          *bool      `db:"is_refund_eligible"`
	RefundType                *string    `db:"refund_type"` // FULL | PARTIAL
	RefundAmount              *float64   `db:"refund_amount"`
	RefundRemarks             *string    `db:"refund_remarks"`
	IsRefundProcessed         *bool      `db:"is_refund_processed"` // written back by PG
	RefundProcessedAt         *time.Time `db:"refund_processed_at"` // written back by PG

	// Refund eligibility — the ONE additional attempt Section 7 permits.
	IsSubsequentRefundEligible  *bool      `db:"is_subsequent_refund_eligible"`
	SubsequentRefundType        *string    `db:"subsequent_refund_type"` // PARTIAL
	SubsequentRefundAmount      *float64   `db:"subsequent_refund_amount"`
	SubsequentRefundRemarks     *string    `db:"subsequent_refund_remarks"`
	IsSubsequentRefundProcessed *bool      `db:"is_subsequent_refund_processed"` // written back by PG
	SubsequentRefundProcessedAt *time.Time `db:"subsequent_refund_processed_at"` // written back by PG

	// Idempotency (authorize columns — added by migration 033, see §9).
	//
	// AuthorizeStatus is a CLAIM, not an outcome: it goes NULL -> IN_PROGRESS
	// before beimscollections is called at all. AuthorizeSuccess below is the
	// outcome — read that to answer "was this collection actually authorized".
	AuthorizeStatus   *string         `db:"authorize_status"` // IN_PROGRESS | DONE | FAILED
	AuthorizedAt      *time.Time      `db:"authorized_at"`
	AuthorizeResponse json.RawMessage `db:"authorize_response"`

	// Authorize outcome + claim bookkeeping (migration 042).
	//
	// AuthorizeSuccess is TRUE only once beimscollections /v1/collections/authorize
	// has actually returned success (MarkAuthorizeDone). A SUCCESS payment with
	// AuthorizeSuccess false is one whose collection still needs authorizing —
	// the condition the status-check handler heals by starting
	// PaymentAuthorizeWorkflow.
	//
	// AuthorizeClaimedAt is when AuthorizeStatus was last set to IN_PROGRESS, so
	// a claim left behind by a worker that died can be recognised as stale and
	// taken over instead of locking the row forever.
	AuthorizeSuccess    bool       `db:"authorize_success"`
	AuthorizeWorkflowID *string    `db:"authorize_workflow_id"`
	AuthorizeClaimedAt  *time.Time `db:"authorize_claimed_at"`

	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
}

// PaymentGatewayAPILog mirrors customer_core.payment_gateway_api_log —
// insert-only raw request/response capture for every outbound PMTGW call and
// inbound callback.
type PaymentGatewayAPILog struct {
	ID              int64           `db:"id"`
	TransactionID   *string         `db:"transaction_id"`
	IndentID        *string         `db:"indent_id"`
	APIName         string          `db:"api_name"`  // INDENT_CREATE | STATUS_CHECK | CALLBACK
	Direction       string          `db:"direction"` // OUTBOUND | INBOUND
	HTTPStatus      *int            `db:"http_status"`
	RequestPayload  json.RawMessage `db:"request_payload"`
	ResponsePayload json.RawMessage `db:"response_payload"`
	ErrorMessage    *string         `db:"error_message"`
	CreatedAt       time.Time       `db:"created_at"`
}
