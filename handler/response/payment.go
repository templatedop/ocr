// Package response — PMTGW payment gateway responses (migration 032).
package response

import (
	"customer-service/core/dto"
	"customer-service/core/port"
)

// PaymentIndentData is the payload returned when an indent is created.
// Field names match the frontend's existing CREATE_INDENT_URL_SBI contract
// (response.data.indent_id / response.data.transaction_id) — no frontend
// change needed for this shape, per docs/PMTGW_Frontend_Implementation.md §1.
type PaymentIndentData struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
	Amount        string `json:"amount"`
	Status        string `json:"status"`
	// QRString is present only for gateway = SBIDQR (Section 6.3): a
	// base64-encoded signed UPI QR payload. There is no checkout redirect for
	// DQR, so the client base64-decodes this to a upi:// intent string and
	// renders it as a QR for the customer to scan. Omitted for every redirect
	// gateway, so the existing SBIEPAY response shape is unchanged.
	QRString string `json:"qr_string,omitempty"`
}

// PaymentIndentResponse is the top-level response for POST /v1/payment/sbiepay-indent.
type PaymentIndentResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PaymentIndentData `json:"data"`
}

// NewPaymentIndentResponse constructs the indent-creation response. qrString
// is empty for every gateway except SBIDQR.
func NewPaymentIndentResponse(transactionID, indentID, amount, status, qrString string) *PaymentIndentResponse {
	return &PaymentIndentResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data: PaymentIndentData{
			TransactionID: transactionID,
			IndentID:      indentID,
			Amount:        amount,
			Status:        status,
			QRString:      qrString,
		},
	}
}

// PaymentStatusCheckResponse is the top-level response for POST
// /v1/payment/sbiepay-status-check. The nested "status" object matches the
// frontend's existing polling code (reads response.data.status.final_status),
// per docs/PMTGW_Frontend_Implementation.md §2.3 — no frontend change needed.
type PaymentStatusCheckResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      dto.StatusCheckResponse `json:"data"`
}

// NewPaymentStatusCheckResponse constructs the status-check response.
func NewPaymentStatusCheckResponse(data dto.StatusCheckResponse) *PaymentStatusCheckResponse {
	return &PaymentStatusCheckResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 data,
	}
}

// PaymentCallbackAckResponse is the top-level response for the inbound PMTGW
// callback — persist + ACK only, returned synchronously and fast, per the
// integration doc's explicit instruction against heavy App/DB logic in the
// callback handler.
type PaymentCallbackAckResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      dto.CallbackAckResponse `json:"data"`
}

// NewPaymentCallbackAckResponse constructs the callback ACK response.
func NewPaymentCallbackAckResponse(ackStatus, ackTime string) *PaymentCallbackAckResponse {
	return &PaymentCallbackAckResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{StatusCode: 200, Success: true, Message: "callback acknowledged"},
		Data: dto.CallbackAckResponse{
			CallbackAckStatus: ackStatus,
			CallbackAckTime:   ackTime,
		},
	}
}

// ─── Section 5 / 7 — service rendered + refund assessment ───────────────────

// PaymentServiceRenderedData echoes back what was recorded, so the caller can
// see the derived boolean rather than having to re-derive it. PARTIAL maps to
// service_rendered_status = false, which is what PMTGW keys its auto-refund
// off — surfacing it here makes that mapping visible at the call site.
type PaymentServiceRenderedData struct {
	TransactionID         string `json:"transaction_id"`
	IndentID              string `json:"indent_id"`
	ServiceRenderedState  string `json:"service_rendered_state"`
	ServiceRenderedStatus bool   `json:"service_rendered_status"`
}

// PaymentServiceRenderedResponse is the response for POST /v1/payment/service-rendered.
type PaymentServiceRenderedResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PaymentServiceRenderedData `json:"data"`
}

// NewPaymentServiceRenderedResponse constructs the service-rendered response.
func NewPaymentServiceRenderedResponse(transactionID, indentID, state string, rendered bool) *PaymentServiceRenderedResponse {
	return &PaymentServiceRenderedResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: PaymentServiceRenderedData{
			TransactionID:         transactionID,
			IndentID:              indentID,
			ServiceRenderedState:  state,
			ServiceRenderedStatus: rendered,
		},
	}
}

// PaymentRefundAssessmentData echoes the recorded proposal.
type PaymentRefundAssessmentData struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
	// Subsequent is true when this recorded the one additional attempt
	// Section 7 permits rather than the first proposal.
	Subsequent       bool    `json:"subsequent"`
	IsRefundEligible bool    `json:"is_refund_eligible"`
	RefundType       string  `json:"refund_type,omitempty"`
	RefundAmount     float64 `json:"refund_amount,omitempty"`
}

// PaymentRefundAssessmentResponse is the response for POST /v1/payment/refund-assessment.
type PaymentRefundAssessmentResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PaymentRefundAssessmentData `json:"data"`
}

// NewPaymentRefundAssessmentResponse constructs the refund-assessment response.
func NewPaymentRefundAssessmentResponse(data PaymentRefundAssessmentData) *PaymentRefundAssessmentResponse {
	return &PaymentRefundAssessmentResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data:                 data,
	}
}

// PaymentRefundStreamData wraps the Section 7 records due to be published to
// PMTGW. Field names inside each record are the PG's (appid, service_tran_id,
// trans_amount, channel_type, pay_mode, trans_status …), not ours — see
// dto.NewRefundStreamRecord.
type PaymentRefundStreamData struct {
	Count   int                      `json:"count"`
	Records []dto.RefundStreamRecord `json:"records"`
}

// PaymentRefundStreamResponse is the response for POST /v1/payment/refund-stream.
type PaymentRefundStreamResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PaymentRefundStreamData `json:"data"`
}

// NewPaymentRefundStreamResponse constructs the refund-stream response.
func NewPaymentRefundStreamResponse(records []dto.RefundStreamRecord) *PaymentRefundStreamResponse {
	if records == nil {
		// Marshal as [] rather than null — a consumer looping over the result
		// should not have to special-case an empty stream.
		records = []dto.RefundStreamRecord{}
	}
	return &PaymentRefundStreamResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 PaymentRefundStreamData{Count: len(records), Records: records},
	}
}

// PaymentRefundStreamAckData confirms streamed_to_pg_at was stamped.
type PaymentRefundStreamAckData struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
	Streamed      bool   `json:"streamed"`
}

// PaymentRefundStreamAckResponse is the response for POST /v1/payment/refund-stream-ack.
type PaymentRefundStreamAckResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PaymentRefundStreamAckData `json:"data"`
}

// NewPaymentRefundStreamAckResponse constructs the stream-ack response.
func NewPaymentRefundStreamAckResponse(transactionID, indentID string) *PaymentRefundStreamAckResponse {
	return &PaymentRefundStreamAckResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: PaymentRefundStreamAckData{
			TransactionID: transactionID,
			IndentID:      indentID,
			Streamed:      true,
		},
	}
}

// ─── Transaction list (GET /v1/payment/transactions) ────────────────────────

// PaymentTxnListItem is one row in the transaction list response.
// DisplayStatus is derived server-side so the frontend never has to combine
// four fields itself.  Possible values:
//
//   SUCCESS          — final_status=SUCCESS + authorize_success=true
//   REFUND_INITIATED — final_status=SUCCESS + is_refund_eligible=true + is_refund_processed=false
//   REFUNDED         — final_status=SUCCESS + is_refund_processed=true
//   FAILED           — final_status=FAILED
//   PENDING          — anything else (payment still in-flight or unknown)
//
// PolicyOrProposalNumber is the identifier shown to the user:
//   - policy_number if present and non-empty.
//   - proposal_number otherwise (first-premium / new business).
//   - For multi-policy payments, identifiers from all items are joined with ", ".
type PaymentTxnListItem struct {
	TransactionID          string  `json:"transaction_id"`
	IndentID               string  `json:"indent_id,omitempty"`
	Amount                 float64 `json:"amount"`
	TransactionNote        string  `json:"transaction_note"`
	DisplayStatus          string  `json:"display_status"`
	FinalStatus            string  `json:"final_status,omitempty"`
	PolicyOrProposalNumber string  `json:"policy_or_proposal_number,omitempty"`
	RefundType             string  `json:"refund_type,omitempty"`
	RefundAmount           float64 `json:"refund_amount,omitempty"`
	CreatedAt              string  `json:"created_at"` // RFC3339
	UpdatedAt              string  `json:"updated_at"` // RFC3339
}

// PaymentTxnListData wraps the list + a count.
type PaymentTxnListData struct {
	Month string               `json:"month"`
	Count int                  `json:"count"`
	Items []PaymentTxnListItem `json:"items"`
}

// PaymentTxnListResponse is the top-level response for
// GET /v1/payment/transactions.
type PaymentTxnListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PaymentTxnListData `json:"data"`
}

// NewPaymentTxnListResponse constructs the list response.
func NewPaymentTxnListResponse(month string, items []PaymentTxnListItem) *PaymentTxnListResponse {
	if items == nil {
		items = []PaymentTxnListItem{}
	}
	return &PaymentTxnListResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: PaymentTxnListData{
			Month: month,
			Count: len(items),
			Items: items,
		},
	}
}
