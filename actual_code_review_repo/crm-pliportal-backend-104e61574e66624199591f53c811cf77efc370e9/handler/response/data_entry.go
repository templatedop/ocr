// Package response contains HTTP response DTOs for NFS endpoints.
//
// data_entry.go covers the manual data-entry step shared by the Name Change
// (WF-NFS-004) and Address Change (WF-NFS-002) journeys:
//
//	PUT /nfs/{name|address}-change/{request_id}/data-entry
//
// The operator selects the servicing office and uploads supporting documents.
// The step resolves the Head Office (ho_office_id) from the office-details API,
// persists it, and signals the workflow to advance the request to PENDING_QC.
package response

import "customer-service/core/port"

// DataEntryData is the payload returned on a successful data-entry call.
type DataEntryData struct {
	// RequestID identifies the request that data entry was performed on.
	RequestID string `json:"request_id"`
	// TicketNumber is the external reference for the request.
	TicketNumber string `json:"ticket_number"`
	// Status is the resulting state after data entry: PENDING_QC.
	Status string `json:"status"`
	// OfficeID is the 8-digit servicing office selected during data entry.
	OfficeID int64 `json:"office_id"`
	// HoOfficeID is the Head Office id resolved from the office-details API.
	HoOfficeID int64 `json:"ho_office_id"`
	// DocumentsReceived is the count of documents uploaded during data entry.
	DocumentsReceived int `json:"documents_received"`
	// MissingDocuments are the documents the operator recorded as still missing
	// at data entry (omitted when none).
	MissingDocuments []string `json:"missing_documents,omitempty"`
	// Remarks are the operator's data-entry remarks (omitted when none).
	Remarks string `json:"remarks,omitempty"`
	// Message provides a human-readable outcome.
	Message string `json:"message"`
}

// DataEntryResponse is the top-level response for the data-entry endpoints.
type DataEntryResponse struct {
	port.StatusCodeAndMessage
	Data DataEntryData `json:"data"`
}

// NewDataEntryResponse constructs the data-entry success response.
func NewDataEntryResponse(requestID, ticketNumber, status string, officeID, hoOfficeID int64, docCount int) *DataEntryResponse {
	return &DataEntryResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: DataEntryData{
			RequestID:         requestID,
			TicketNumber:      ticketNumber,
			Status:            status,
			OfficeID:          officeID,
			HoOfficeID:        hoOfficeID,
			DocumentsReceived: docCount,
			Message:           "Data entry completed. Documents submitted and request forwarded for QC review.",
		},
	}
}
