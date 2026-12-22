package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
	"encoding/json"
)

// ─── CPC application summary (list view) ──────────────────────────

type CPCApplicationSummaryResponse struct {
	ApplicationID     int64  `json:"application_id"`
	ApplicationNumber string `json:"application_number"`
	Status            string `json:"status"`
	ProductType       string `json:"product_type"`
	FirstName         string `json:"first_name"`
	LastName          string `json:"last_name,omitempty"`
	DateOfBirth       string `json:"date_of_birth"`
	AadhaarMasked     string `json:"aadhaar_masked,omitempty"`
	PANMasked         string `json:"pan_masked,omitempty"`
	SubmittedAt       string `json:"submitted_at"`
	DecisionDeadline  string `json:"decision_deadline"`
}

func NewCPCApplicationSummaryResponse(d domain.CPCApplication) CPCApplicationSummaryResponse {
	r := CPCApplicationSummaryResponse{
		ApplicationID:     d.ApplicationID,
		ApplicationNumber: d.ApplicationNumber,
		Status:            d.Status,
		ProductType:       d.ProductType,
		FirstName:         d.FirstName,
		DateOfBirth:       d.DateOfBirth.Format("2006-01-02"),
		SubmittedAt:       d.SubmittedAt.Format("2006-01-02 15:04:05"),
		DecisionDeadline:  d.DecisionDeadline.Format("2006-01-02 15:04:05"),
	}
	if d.LastName != nil {
		r.LastName = *d.LastName
	}
	if d.AadhaarMasked != nil {
		r.AadhaarMasked = *d.AadhaarMasked
	}
	if d.PANMasked != nil {
		r.PANMasked = *d.PANMasked
	}
	return r
}

func NewCPCApplicationSummaryListResponse(data []domain.CPCApplication) []CPCApplicationSummaryResponse {
	res := make([]CPCApplicationSummaryResponse, 0, len(data))
	for _, d := range data {
		res = append(res, NewCPCApplicationSummaryResponse(d))
	}
	return res
}

// ─── CPC application detail view ─────────────────────────────────

type CPCApplicationDetailResponse struct {
	CPCApplicationSummaryResponse
	Payload                  json.RawMessage `json:"payload"`
	IDProofObjectKey         string          `json:"id_proof_object_key"`
	IDProofDocumentType      string          `json:"id_proof_document_type"`
	IDProofFileName          string          `json:"id_proof_file_name"`
	IDProofMimeType          string          `json:"id_proof_mime_type"`
	AddressProofObjectKey    string          `json:"address_proof_object_key"`
	AddressProofDocumentType string          `json:"address_proof_document_type"`
	AddressProofFileName     string          `json:"address_proof_file_name"`
	AddressProofMimeType     string          `json:"address_proof_mime_type"`
	WorkflowID               string          `json:"workflow_id"`
	ReviewNotes              string          `json:"review_notes,omitempty"`
	RejectionReason          string          `json:"rejection_reason,omitempty"`
}

func NewCPCApplicationDetailResponse(d domain.CPCApplication) CPCApplicationDetailResponse {
	r := CPCApplicationDetailResponse{
		CPCApplicationSummaryResponse: NewCPCApplicationSummaryResponse(d),
		Payload:                       d.Payload,
		IDProofObjectKey:              d.IDProofObjectKey,
		IDProofDocumentType:           d.IDProofDocumentType,
		IDProofFileName:               d.IDProofFileName,
		IDProofMimeType:               d.IDProofMimeType,
		AddressProofObjectKey:         d.AddressProofObjectKey,
		AddressProofDocumentType:      d.AddressProofDocumentType,
		AddressProofFileName:          d.AddressProofFileName,
		AddressProofMimeType:          d.AddressProofMimeType,
		WorkflowID:                    d.WorkflowID,
	}
	if d.ReviewNotes != nil {
		r.ReviewNotes = *d.ReviewNotes
	}
	if d.RejectionReason != nil {
		r.RejectionReason = *d.RejectionReason
	}
	return r
}

// ─── Operation-specific envelopes ────────────────────────────────

type CPCApplicationsListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	port.MetaDataResponse     `json:",inline"`
	Data                      []CPCApplicationSummaryResponse `json:"data"`
}

type CPCApplicationFetchResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CPCApplicationDetailResponse `json:"data"`
}

type CPCApplicationActionResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ActionData `json:"data"`
}

type ActionData struct {
	ApplicationID int64  `json:"application_id"`
	Status        string `json:"status"`
	Message       string `json:"message"`
}
