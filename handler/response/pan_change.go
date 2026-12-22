// Package response — manual PAN change responses (migration 063).
//
//	CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
//
// Data entry and QC reuse the shared DataEntryResponse / QCReviewResponse DTOs;
// initiation and the approval decision have their own payloads.
package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
)

// PANChangeSummary is the before/after view of a PAN change, shown to the QC
// reviewer and the approver so they can check the PAN against the uploaded PAN
// card without a second call.
type PANChangeSummary struct {
	OldPANMasked        *string `json:"old_pan_masked,omitempty"`
	NewPAN              string  `json:"new_pan"`
	NewPANMasked        string  `json:"new_pan_masked"`
	PANValidationStatus string  `json:"pan_validation_status"`
	AppliedAt           *string `json:"applied_at,omitempty"`
}

// BuildPANChangeSummary builds the summary from the change detail (nil-safe).
func BuildPANChangeSummary(d *domain.PANChangeDetail) *PANChangeSummary {
	if d == nil {
		return nil
	}
	s := &PANChangeSummary{
		OldPANMasked:        d.OldPANMasked,
		NewPAN:              d.NewPAN,
		NewPANMasked:        d.NewPANMasked,
		PANValidationStatus: d.PANValidationStatus,
	}
	if d.AppliedAt != nil {
		t := d.AppliedAt.Format("2006-01-02T15:04:05Z07:00")
		s.AppliedAt = &t
	}
	return s
}

// ─── initiate ────────────────────────────────────────────────────────────────

// PANChangeInitiateData is the payload returned when a manual PAN change
// request is opened.
type PANChangeInitiateData struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	RequestType  string `json:"request_type"`
	AuthMethod   string `json:"auth_method"`
	Channel      string `json:"channel"`
	Status       string `json:"status"`
	// SLADeadline is the date by which QC and approval must complete.
	SLADeadline *string `json:"sla_deadline,omitempty"`
	// DocumentsReceived counts the documents attached at indexing (CP channel).
	DocumentsReceived int               `json:"documents_received"`
	PANDetail         *PANChangeSummary `json:"pan_detail,omitempty"`
	// NextStep describes what happens next (data entry, or QC for CP).
	NextStep string `json:"next_step"`
	Message  string `json:"message"`
}

// PANChangeInitiateResponse is the top-level initiation response.
type PANChangeInitiateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PANChangeInitiateData `json:"data"`
}

// NewPANChangeInitiateResponse constructs the initiation response.
func NewPANChangeInitiateResponse(
	sr *domain.ServiceRequest,
	detail *domain.PANChangeDetail,
	slaDeadline *string,
	documentsReceived int,
	nextStep string,
) *PANChangeInitiateResponse {
	if nextStep == "" {
		nextStep = "Awaiting data entry."
	}
	return &PANChangeInitiateResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data: PANChangeInitiateData{
			RequestID:         sr.RequestID,
			TicketNumber:      sr.TicketNumber,
			RequestType:       sr.RequestType,
			AuthMethod:        sr.AuthMethod,
			Channel:           sr.Channel,
			Status:            sr.Status,
			SLADeadline:       slaDeadline,
			DocumentsReceived: documentsReceived,
			PANDetail:         BuildPANChangeSummary(detail),
			NextStep:          nextStep,
			Message:           "PAN change request created.",
		},
	}
}

// ─── approval ────────────────────────────────────────────────────────────────

// PANChangeApproveData is the payload returned on an approval decision.
type PANChangeApproveData struct {
	RequestID    string            `json:"request_id"`
	TicketNumber string            `json:"ticket_number"`
	Decision     string            `json:"decision"`
	NewStatus    string            `json:"new_status"`
	ProcessedAt  string            `json:"processed_at"`
	Message      string            `json:"message"`
	PANDetail    *PANChangeSummary `json:"pan_detail,omitempty"`
}

// PANChangeApproveResponse is the top-level approval response.
type PANChangeApproveResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PANChangeApproveData `json:"data"`
}

// NewPANChangeApproveResponse constructs the approval response.
func NewPANChangeApproveResponse(requestID, ticketNumber, decision, newStatus, processedAt string) *PANChangeApproveResponse {
	var msg string
	switch decision {
	case "APPROVE":
		msg = "PAN change request approved. The new PAN is being applied."
	case "REJECT":
		msg = "PAN change request rejected."
	case "SEND_BACK":
		msg = "PAN change request sent back for missing documents."
	default:
		msg = "Approval decision processed."
	}
	return &PANChangeApproveResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: PANChangeApproveData{
			RequestID:    requestID,
			TicketNumber: ticketNumber,
			Decision:     decision,
			NewStatus:    newStatus,
			ProcessedAt:  processedAt,
			Message:      msg,
		},
	}
}
