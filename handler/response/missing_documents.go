package response

// Responses for the missing-documents send-back endpoints (migration 053).

import (
	"customer-service/core/domain"
	"customer-service/core/port"
)

// MissingDocumentsListData is returned by GET /nfs/requests/{request_id}/missing-documents.
type MissingDocumentsListData struct {
	RequestID      string                       `json:"request_id"`
	TicketNumber   string                       `json:"ticket_number"`
	Status         string                       `json:"status"`
	DocumentStatus *string                      `json:"document_status,omitempty"`
	Pending        []string                     `json:"pending"`
	AwaitingUpload []string                     `json:"awaiting_upload"`
	Documents      []domain.MissingDocumentItem `json:"documents"`
}

// MissingDocumentsListResponse wraps MissingDocumentsListData.
type MissingDocumentsListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      MissingDocumentsListData `json:"data"`
}

// NewMissingDocumentsListResponse builds the list response.
func NewMissingDocumentsListResponse(sr *domain.ServiceRequest, items []domain.MissingDocumentItem) *MissingDocumentsListResponse {
	if items == nil {
		items = []domain.MissingDocumentItem{}
	}
	pending := []string{}
	awaiting := []string{}
	latestRound := 0
	for _, it := range items {
		if it.Round > latestRound {
			latestRound = it.Round
		}
	}
	for _, it := range items {
		switch {
		case it.Status == domain.MissingDocStatusPending:
			pending = append(pending, it.DocumentType)
		case it.Status == domain.MissingDocStatusReceived && it.ReceivedDocumentID == nil && it.Round == latestRound:
			// received at the post office, scan not yet uploaded in data entry
			label := it.DocumentType
			if it.ReceivedType != nil && *it.ReceivedType != "" {
				label = *it.ReceivedType
			}
			awaiting = append(awaiting, label)
		}
	}
	return &MissingDocumentsListResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: MissingDocumentsListData{
			RequestID:      sr.RequestID,
			TicketNumber:   sr.TicketNumber,
			Status:         sr.Status,
			DocumentStatus: sr.DocumentStatus,
			Pending:        pending,
			AwaitingUpload: awaiting,
			Documents:      items,
		},
	}
}

// DocumentsReceivedData is returned by POST /nfs/requests/{request_id}/documents-received.
type DocumentsReceivedData struct {
	RequestID      string   `json:"request_id"`
	TicketNumber   string   `json:"ticket_number"`
	Status         string   `json:"status"`
	DocumentStatus string   `json:"document_status"`
	Received       []string `json:"received"`
	Closed         []string `json:"closed_as_alternative,omitempty"`
	Pending        []string `json:"pending"`
	AwaitingUpload []string `json:"awaiting_upload"`
	ReadyForReview bool     `json:"ready_for_review"`
	Message        string   `json:"message"`
}

// DocumentsReceivedResponse wraps DocumentsReceivedData.
type DocumentsReceivedResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      DocumentsReceivedData `json:"data"`
}

// NewDocumentsReceivedResponse builds the response of documents-received and of the
// CP portal upload.
//
//   - something still pending: stays PENDING_DOCUMENTS / DOCUMENTS_MISSING;
//   - toDataEntry: all received at a post office → DATA_ENTRY_IN_PROGRESS, where the
//     scans are uploaded before QC;
//   - readyForReview: all received with their scans (CP portal) → back for review.
func NewDocumentsReceivedResponse(requestID, ticketNumber string, received, closed, pending, awaitingUpload []string, toDataEntry, readyForReview bool) *DocumentsReceivedResponse {
	if received == nil {
		received = []string{}
	}
	if pending == nil {
		pending = []string{}
	}
	if awaitingUpload == nil {
		awaitingUpload = []string{}
	}
	d := DocumentsReceivedData{
		RequestID:      requestID,
		TicketNumber:   ticketNumber,
		Status:         "PENDING_DOCUMENTS",
		DocumentStatus: domain.DocumentStatusMissing,
		Received:       received,
		Closed:         closed,
		Pending:        pending,
		AwaitingUpload: awaitingUpload,
		ReadyForReview: readyForReview,
		Message:        "Documents recorded. The request stays in PENDING_DOCUMENTS until every pending document is received.",
	}
	switch {
	case len(pending) > 0:
	case toDataEntry:
		d.Status = "DATA_ENTRY_IN_PROGRESS"
		d.DocumentStatus = domain.DocumentStatusReceived
		d.Message = "All missing documents received. The request has moved to data entry: upload their scans there to send it to quality check."
	default:
		d.DocumentStatus = domain.DocumentStatusReceived
		d.Message = "All missing documents received and uploaded. The request has been returned for review."
	}
	return &DocumentsReceivedResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data:                 d,
	}
}
