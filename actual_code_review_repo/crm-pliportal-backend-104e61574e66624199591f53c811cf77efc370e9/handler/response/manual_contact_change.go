// Package response — MANUAL (no-OTP) Mobile Change / Email Change responses
// (migration 043).
//
// These cover the operator-assisted journey
//
//	CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
//
// The data-entry and QC steps reuse the shared DataEntryResponse and
// QCReviewResponse DTOs; only initiation and the approval decision need
// journey-specific payloads.
package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
)

// ContactChangeKindMobile / ContactChangeKindEmail label which contact the
// request changes, so a single set of DTOs serves both journeys.
const (
	ContactChangeKindMobile = "MOBILE"
	ContactChangeKindEmail  = "EMAIL"
)

// MobileChangeSummary is the before/after view of a mobile change, echoed to
// the QC reviewer and the approver so they can decide without a second call.
type MobileChangeSummary struct {
	OldMobileNumber *string `json:"old_mobile_number,omitempty"`
	NewMobileNumber string  `json:"new_mobile_number"`
}

// EmailChangeSummary is the before/after view of an email change.
type EmailChangeSummary struct {
	OldEmail *string `json:"old_email,omitempty"`
	NewEmail string  `json:"new_email"`
}

// ─── initiate ────────────────────────────────────────────────────────────────

// ManualContactChangeInitiateData is the payload returned when a manual mobile
// or email change request is opened.
type ManualContactChangeInitiateData struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	RequestType  string `json:"request_type"`
	// ContactType is MOBILE or EMAIL.
	ContactType string `json:"contact_type"`
	// AuthMethod is always MANUAL for this journey (operator-assisted); the NEW
	// contact is still OTP-verified at indexing.
	AuthMethod string `json:"auth_method"`
	Status     string `json:"status"`
	// NewValue echoes the requested new mobile number / email address.
	NewValue string `json:"new_value"`
	// SLADeadline is the date by which QC and approval must complete.
	SLADeadline *string `json:"sla_deadline,omitempty"`
	// DocumentsReceived counts the documents attached at indexing (CP channel).
	DocumentsReceived int `json:"documents_received"`
	// NextStep describes what the caller should do next.
	NextStep string `json:"next_step"`
	// OTPSent is true once the OTP to the new mobile / email was really issued.
	OTPSent bool   `json:"otp_sent"`
	Message string `json:"message"`
}

// ManualContactChangeInitiateResponse is the top-level initiation response.
type ManualContactChangeInitiateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ManualContactChangeInitiateData `json:"data"`
}

// NewManualContactChangeInitiateResponse constructs the initiation response.
// nextStep varies by channel: CP attaches documents at creation and goes
// straight to QC, every other channel waits for data entry. otpSent reports
// whether the OTP to the NEW mobile / email was confirmed as issued; it sets
// OTPSent and the message.
func NewManualContactChangeInitiateResponse(
	sr *domain.ServiceRequest,
	contactType string,
	newValue string,
	slaDeadline *string,
	documentsReceived int,
	nextStep string,
	otpSent bool,
) *ManualContactChangeInitiateResponse {
	if nextStep == "" {
		nextStep = "Request created. Awaiting data entry."
	}
	label, target := "Mobile change", "new mobile number"
	if contactType == ContactChangeKindEmail {
		label, target = "Email change", "new email address"
	}
	// The new contact is OTP-verified before data entry (manual journeys too).
	message := label + " request created. OTP sent to the " + target + "; verify it to continue."
	if !otpSent {
		message = label + " request created. The OTP to the " + target +
			" could not be confirmed as sent; if it does not arrive, use resend-otp, then verify it to continue."
	}
	return &ManualContactChangeInitiateResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data: ManualContactChangeInitiateData{
			RequestID:         sr.RequestID,
			TicketNumber:      sr.TicketNumber,
			RequestType:       sr.RequestType,
			ContactType:       contactType,
			AuthMethod:        sr.AuthMethod,
			Status:            sr.Status,
			NewValue:          newValue,
			SLADeadline:       slaDeadline,
			DocumentsReceived: documentsReceived,
			NextStep:          nextStep,
			OTPSent:           otpSent,
			Message:           message,
		},
	}
}

// ─── approval ────────────────────────────────────────────────────────────────

// ContactChangeApproveData is the payload returned on an approval decision for
// a manual mobile / email change.
type ContactChangeApproveData struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	ContactType  string `json:"contact_type"`
	Decision     string `json:"decision"`
	NewStatus    string `json:"new_status"`
	ProcessedAt  string `json:"processed_at"`
	Message      string `json:"message"`

	MobileDetail *MobileChangeSummary `json:"mobile_detail,omitempty"`
	EmailDetail  *EmailChangeSummary  `json:"email_detail,omitempty"`
}

// ContactChangeApproveResponse is the top-level approval response.
type ContactChangeApproveResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ContactChangeApproveData `json:"data"`
}

// NewContactChangeApproveResponse constructs the approval response. On APPROVE
// the workflow applies the change and versions the contact; on REJECT the
// request ends at REJECTED with the supplied reason.
func NewContactChangeApproveResponse(
	requestID, ticketNumber, contactType, decision, newStatus, processedAt string,
) *ContactChangeApproveResponse {
	label := "Mobile change"
	if contactType == ContactChangeKindEmail {
		label = "Email change"
	}
	var msg string
	switch decision {
	case "APPROVE":
		msg = label + " request approved and applied."
	case "REJECT":
		msg = label + " request rejected."
	default:
		msg = "Approval decision processed."
	}
	return &ContactChangeApproveResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: ContactChangeApproveData{
			RequestID:    requestID,
			TicketNumber: ticketNumber,
			ContactType:  contactType,
			Decision:     decision,
			NewStatus:    newStatus,
			ProcessedAt:  processedAt,
			Message:      msg,
		},
	}
}
