// Package response — Billing Method / Frequency change journey responses
// (migration 044).
package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
)

// BillingChangeData is the payload returned by the billing change endpoints.
// Step mirrors the workflow's get_2fa_step query so the portal can drive the
// two OTP screens from a single confirm endpoint:
//
//	WAITING_MOBILE_OTP → WAITING_EMAIL_OTP → APPLYING → COMPLETED | FAILED
type BillingChangeData struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	RequestType  string `json:"request_type"`
	ChangeType   string `json:"change_type"`
	PolicyNumber string `json:"policy_number"`
	Status       string `json:"status"`
	Step         string `json:"step"`
	// OTPSentTo is the masked destination of the OTP the customer is currently
	// being asked for (mobile for factor 1, email for factor 2). Empty once
	// both factors are done.
	OTPSentTo string `json:"otp_sent_to,omitempty"`
	// PolicyMgmtReference is the identifier Policy Management returned once
	// the change was applied (best-effort, may be empty).
	PolicyMgmtReference string `json:"policy_mgmt_reference,omitempty"`
	Message             string `json:"message"`
}

// BillingChangeResponse is the top-level response for the billing change
// endpoints (initiate / confirm / status).
type BillingChangeResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      BillingChangeData `json:"data"`
}

// NewBillingChangeResponse builds the response from the service request row and
// the workflow step. envelope selects the HTTP envelope (CreateSuccess for
// initiate, Success for confirm / status).
func NewBillingChangeResponse(
	envelope port.StatusCodeAndMessage,
	sr *domain.ServiceRequest,
	changeType, step, otpSentTo, pmReference, message string,
) *BillingChangeResponse {
	policy := ""
	if sr.PolicyNumber != nil {
		policy = *sr.PolicyNumber
	}
	return &BillingChangeResponse{
		StatusCodeAndMessage: envelope,
		Data: BillingChangeData{
			RequestID:           sr.RequestID,
			TicketNumber:        sr.TicketNumber,
			RequestType:         sr.RequestType,
			ChangeType:          changeType,
			PolicyNumber:        policy,
			Status:              sr.Status,
			Step:                step,
			OTPSentTo:           otpSentTo,
			PolicyMgmtReference: pmReference,
			Message:             message,
		},
	}
}
