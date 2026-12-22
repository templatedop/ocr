package workflows

import "customer-service/core/dto"

// PaymentIndentWorkflowInput is the input for PaymentIndentWorkflow — a thin
// wrapper around the Indent Creation request so the handler can start the
// workflow synchronously and read back {indent_id, transaction_id}.
type PaymentIndentWorkflowInput struct {
	Request dto.IndentCreateRequest `json:"request"`
}

// PaymentIndentWorkflowResult is returned to the handler.
type PaymentIndentWorkflowResult struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
	Amount        string `json:"amount"`
	Status        string `json:"status"`
	// QRString is non-empty only for gateway = SBIDQR (Section 6.3).
	QRString string `json:"qr_string,omitempty"`
}

// PaymentCallbackWorkflowInput is the input for PaymentCallbackWorkflow. The
// context AuthorizeCollectionActivity needs (proposal_number, product_category,
// office_id, created_by) is NOT threaded through here — it is resolved by the
// activity itself from the payment_transaction row's app_params (captured at
// indent-creation time, see the frontend doc's Payment Step section for where
// those values come from). This keeps the callback handler thin: persist +
// ACK only, per the integration doc's explicit instruction, with no DB lookup
// beyond starting the workflow.
type PaymentCallbackWorkflowInput struct {
	Payload dto.CallbackPayload `json:"payload"`
}

// PaymentCallbackWorkflowResult is the outcome of PaymentPersistCallbackWorkflow.
type PaymentCallbackWorkflowResult struct {
	TransactionID     string `json:"transaction_id"`
	IndentID          string `json:"indent_id"`
	FinalStatus       string `json:"final_status"`
	CallbackAckStatus string `json:"callback_ack_status"`
	CallbackAckTime   string `json:"callback_ack_time"`
}

// PaymentAuthorizeWorkflowInput is the input for PaymentAuthorizeWorkflow —
// started (NOT awaited) by the callback handler when final_status == SUCCESS,
// decoupling the beimscollections authorize call, with its own Temporal
// retries, from the inbound webhook's response time.
type PaymentAuthorizeWorkflowInput struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
}

// PaymentAuthorizeWorkflowResult is the outcome of PaymentAuthorizeWorkflow.
type PaymentAuthorizeWorkflowResult struct {
	TransactionID string `json:"transaction_id"`
	Authorized    bool   `json:"authorized"`
}

// PaymentStatusCheckWorkflowInput is the input for PaymentStatusCheckWorkflow
// — the EXCEPTIONAL fallback used only when a row is still
// INITIATED/no-final-status past a configurable age (see handler §7). Never
// used on the routine polling path.
type PaymentStatusCheckWorkflowInput struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
}
