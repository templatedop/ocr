// Package response — Bank Detail NFS journey responses (migration 030).
package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
)

// BankDetailInitiateData is the payload returned when a bank-detail request is
// initiated.
type BankDetailInitiateData struct {
	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	RequestType  string  `json:"request_type"`
	Operation    string  `json:"operation"`
	Status       string  `json:"status"`
	SLADeadline  *string `json:"sla_deadline,omitempty"`
	Message      string  `json:"message"`
}

// BankDetailInitiateResponse is the top-level response for bank-detail initiation.
type BankDetailInitiateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      BankDetailInitiateData `json:"data"`
}

// NewBankDetailInitiateResponse constructs the bank-detail initiation response.
// message describes the next step for the caller and varies by flow (data entry,
// QC review for CP, or two-factor authentication for the eKYC journey). When
// empty it defaults to the data-entry message.
func NewBankDetailInitiateResponse(sr *domain.ServiceRequest, operation string, slaDeadline *string, message string) *BankDetailInitiateResponse {
	if message == "" {
		message = "Bank detail request created. Awaiting data entry."
	}
	return &BankDetailInitiateResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data: BankDetailInitiateData{
			RequestID:    sr.RequestID,
			TicketNumber: sr.TicketNumber,
			RequestType:  sr.RequestType,
			Operation:    operation,
			Status:       sr.Status,
			SLADeadline:  slaDeadline,
			Message:      message,
		},
	}
}

// BankDetailApproveData is the payload returned on a bank-detail approval decision.
type BankDetailApproveData struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	Decision     string `json:"decision"`
	NewStatus    string `json:"new_status"`
	ProcessedAt  string                   `json:"processed_at"`
	Message      string                   `json:"message"`
	BankDetail   *BankDetailChangeSummary `json:"bank_detail,omitempty"`
}

// BankDetailApproveResponse is the top-level response for bank-detail approval.
type BankDetailApproveResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      BankDetailApproveData `json:"data"`
}

// NewBankDetailApproveResponse constructs the bank-detail approval response.
func NewBankDetailApproveResponse(requestID, ticketNumber, newStatus, decision, processedAt string) *BankDetailApproveResponse {
	var msg string
	switch decision {
	case "APPROVE":
		msg = "Bank detail request approved and applied."
	case "REJECT":
		msg = "Bank detail request rejected."
	default:
		msg = "Approval decision processed."
	}
	return &BankDetailApproveResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: BankDetailApproveData{
			RequestID:    requestID,
			TicketNumber: ticketNumber,
			Decision:     decision,
			NewStatus:    newStatus,
			ProcessedAt:  processedAt,
			Message:      msg,
		},
	}
}
