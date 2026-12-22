// Package response — Policy Assignment / Re-assignment journey responses
// (migration 045).
package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
)

// AssignmentData is the payload returned by the assignment endpoints. Step
// mirrors the workflow's get_2fa_step query so the portal can drive the two
// OTP screens from a single confirm endpoint, exactly like the billing change:
//
//	WAITING_MOBILE_OTP → WAITING_EMAIL_OTP → APPLYING → COMPLETED | FAILED
type AssignmentData struct {
	RequestID      string `json:"request_id"`
	TicketNumber   string `json:"ticket_number"`
	RequestType    string `json:"request_type"`
	AssignmentType string `json:"assignment_type"`
	PolicyNumber   string `json:"policy_number"`
	AssigneeName   string `json:"assignee_name,omitempty"`
	Status         string `json:"status"`
	Step           string `json:"step"`
	// OTPSentTo is the masked destination of the OTP the customer is currently
	// being asked for (mobile for factor 1, email for factor 2). Empty once
	// both factors are done.
	OTPSentTo string `json:"otp_sent_to,omitempty"`
	// PolicyMgmtReference is the identifier Policy Management returned once
	// the assignment was applied (best-effort, may be empty).
	PolicyMgmtReference string `json:"policy_mgmt_reference,omitempty"`
	Message             string `json:"message"`
}

// AssignmentResponse is the top-level response for the assignment endpoints
// (initiate / confirm / status).
type AssignmentResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      AssignmentData `json:"data"`
}

// NewAssignmentResponse builds the response from the service request row and
// the workflow step. envelope selects the HTTP envelope (CreateSuccess for
// initiate, Success for confirm / status).
func NewAssignmentResponse(
	envelope port.StatusCodeAndMessage,
	sr *domain.ServiceRequest,
	assignmentType, assigneeName, step, otpSentTo, pmReference, message string,
) *AssignmentResponse {
	policy := ""
	if sr.PolicyNumber != nil {
		policy = *sr.PolicyNumber
	}
	return &AssignmentResponse{
		StatusCodeAndMessage: envelope,
		Data: AssignmentData{
			RequestID:           sr.RequestID,
			TicketNumber:        sr.TicketNumber,
			RequestType:         sr.RequestType,
			AssignmentType:      assignmentType,
			PolicyNumber:        policy,
			AssigneeName:        assigneeName,
			Status:              sr.Status,
			Step:                step,
			OTPSentTo:           otpSentTo,
			PolicyMgmtReference: pmReference,
			Message:             message,
		},
	}
}
