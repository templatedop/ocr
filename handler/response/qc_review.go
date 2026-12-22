// Package response contains HTTP response DTOs for the NFS endpoints.
//
// QC review (intermediate quality check) responses for the manual Address Change
// (WF-NFS-002) and manual Name Change (WF-NFS-004) journeys. A QC reviewer either
// FORWARDs a request to the approver or SEND_BACKs it for additional documents /
// data-entry corrections.
package response

import "customer-service/core/port"

// QCReviewData is the payload returned on a successful QC review call.
type QCReviewData struct {
	// RequestID identifies the request the QC decision was made on.
	RequestID string `json:"request_id"`
	// TicketNumber is the human-readable ticket number.
	TicketNumber string `json:"ticket_number"`
	// Decision echoes the QC decision (FORWARD / SEND_BACK).
	Decision string `json:"decision"`
	// NewStatus reflects the resulting state: PENDING_APPROVAL (FORWARD) or
	// PENDING_DOCUMENTS (SEND_BACK).
	NewStatus string `json:"new_status"`
	// Message provides a human-readable outcome.
	Message string `json:"message"`

	AddressDetail *AddressDetailSummary    `json:"address_detail,omitempty"`
	NameDetail    *NameDetailSummary       `json:"name_detail,omitempty"`
	BankDetail    *BankDetailChangeSummary `json:"bank_detail,omitempty"`
	MergeDetail   *MergeDetailSummary      `json:"merge_detail,omitempty"`
	UnmergeDetail *UnmergeDetailSummary    `json:"unmerge_detail,omitempty"`
	Form121Detail *Form121DetailSummary    `json:"form_121_detail,omitempty"`
	// MobileDetail / EmailDetail carry the before/after contact values for the
	// manual (no-OTP) mobile and email change journeys (migration 043).
	MobileDetail *MobileChangeSummary `json:"mobile_detail,omitempty"`
	EmailDetail  *EmailChangeSummary  `json:"email_detail,omitempty"`
	// PANDetail carries the old / new PAN for the manual PAN change (migration 063).
	PANDetail *PANChangeSummary `json:"pan_detail,omitempty"`
}

// QCReviewResponse is the top-level response for the QC review endpoints.
type QCReviewResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      QCReviewData `json:"data"`
}

// NewQCReviewResponse builds the QC review response.
func NewQCReviewResponse(requestID, ticketNumber, decision, newStatus string) *QCReviewResponse {
	var msg string
	switch decision {
	case "FORWARD":
		msg = "Quality check passed. Request forwarded to the approver."
	case "SEND_BACK":
		msg = "Request sent back for additional documents or data-entry corrections."
	default:
		msg = "QC decision processed."
	}
	return &QCReviewResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: QCReviewData{
			RequestID:    requestID,
			TicketNumber: ticketNumber,
			Decision:     decision,
			NewStatus:    newStatus,
			Message:      msg,
		},
	}
}
