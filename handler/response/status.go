// Package response contains HTTP response DTOs for status and tracking endpoints.
//
// Phase 3: Supporting Endpoints
// ST-001..005 response types.
package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
	"time"
)

// ─── ST-001: GET /nfs/requests/:request_id ───────────────────────────────────

// RequestDetailDocumentItem is a document attached to a request.
type RequestDetailDocumentItem struct {
	DocumentID         string `json:"document_id"`
	DocumentType       string `json:"document_type"`
	FileName           string `json:"file_name"`
	FileSizeBytes      int64  `json:"file_size_bytes"`
	VerificationStatus string `json:"verification_status"` // PENDING, VERIFIED, REJECTED
	UploadedAt         string `json:"uploaded_at"`
}

// AuditTrailItem is a single audit log entry.
type AuditTrailItem struct {
	ActionType  string  `json:"action_type"`
	PerformedBy string  `json:"performed_by"`
	PerformedAt string  `json:"performed_at"`
	OldValue    *string `json:"old_value,omitempty"`
	NewValue    *string `json:"new_value,omitempty"`
	Notes       *string `json:"notes,omitempty"`
}

// StageHistoryItem represents a single workflow stage in the service request lifecycle.
type StageHistoryItem struct {
	Stage       string `json:"stage"`
	Status      string `json:"status"`
	StartedAt   string `json:"started_at"`
	CompletedAt string `json:"completed_at"`
	ProcessedBy any    `json:"processed_by"`
	Remarks     string `json:"remarks"`
}

// RequestDetailData is the payload for ST-001.
// BATCH: service_request + type-specific detail (address or name) in single round-trip.
type RequestDetailData struct {
	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	CustomerID   int64   `json:"customer_id"`
	PolicyNumber *string `json:"policy_number,omitempty"`
	RequestType  string  `json:"request_type"`
	Status       string  `json:"status"`
	CurrentStage *string `json:"current_stage,omitempty"`
	AuthMethod   string  `json:"auth_method"`
	Channel      string  `json:"channel"`
	OfficeID     *int64  `json:"office_id,omitempty"`
	HOOfficeID   *int64  `json:"ho_office_id,omitempty"`
	SLADeadline  *string `json:"sla_deadline,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`

	SubmittedAt          *string            `json:"submitted_at,omitempty"`
	IndexingOfficeID     *int64             `json:"indexing_office_id,omitempty"`
	IndexingOfficeName   *string            `json:"indexing_office_name,omitempty"`
	PolicyHolderName     *string            `json:"policy_holder_name,omitempty"`
	StageHistory         []StageHistoryItem `json:"stage_history,omitempty"`
	AllDocumentsComplete *bool              `json:"all_documents_complete,omitempty"`
	QCDecision           *string            `json:"qc_decision,omitempty"`
	QCRemarks            *string            `json:"qc_remarks,omitempty"`
	ApprovalDecision     *string            `json:"approval_decision,omitempty"`
	ApprovalRemarks      *string            `json:"approval_remarks,omitempty"`

	// Type-specific sub-objects (one will be populated based on request_type)
	AddressDetail *AddressDetailSummary    `json:"address_detail,omitempty"`
	NameDetail    *NameDetailSummary       `json:"name_detail,omitempty"`
	MobileDetail  *MobileDetailSummary     `json:"mobile_detail,omitempty"`
	EmailDetail   *EmailDetailSummary      `json:"email_detail,omitempty"`
	BankDetail    *BankDetailChangeSummary `json:"bank_detail,omitempty"`
	MergeDetail   *MergeDetailSummary      `json:"merge_detail,omitempty"`
	UnmergeDetail *UnmergeDetailSummary    `json:"unmerge_detail,omitempty"`
	Form121Detail *Form121DetailSummary    `json:"form_121_detail,omitempty"`
	PANDetail     *PANChangeSummary        `json:"pan_detail,omitempty"`
	// Optional includes
	Documents  []RequestDetailDocumentItem `json:"documents,omitempty"`
	AuditTrail []AuditTrailItem            `json:"audit_trail,omitempty"`
}

// RequestDetailResponse is the top-level success response for ST-001.
type RequestDetailResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      RequestDetailData `json:"data"`
}

// AddressDetailSummary is a summary of address change detail fields.
type AddressDetailSummary struct {
	AddressType     string  `json:"address_type"`
	NewAddressLine1 string  `json:"new_address_line1"`
	NewAddressLine2 *string `json:"new_address_line2"`
	NewVillage      *string `json:"new_village"`
	NewTaluka       *string `json:"new_taluka"`
	NewCity         string  `json:"new_city"`
	NewDistrict     string  `json:"new_district"`
	NewState        string  `json:"new_state"`
	NewPincode      string  `json:"new_pincode"`
}

// BuildAddressDetailSummary constructs an AddressDetailSummary from the domain model.
func BuildAddressDetailSummary(detail *domain.AddressChangeDetail) *AddressDetailSummary {
	if detail == nil {
		return nil
	}
	return &AddressDetailSummary{
		AddressType:     detail.AddressType,
		NewAddressLine1: detail.NewAddressLine1,
		NewAddressLine2: detail.NewAddressLine2,
		NewVillage:      detail.NewVillage,
		NewTaluka:       detail.NewTaluka,
		NewCity:         detail.NewCity,
		NewDistrict:     detail.NewDistrict,
		NewState:        detail.NewState,
		NewPincode:      detail.NewPincode,
	}
}

// NameDetailSummary is a summary of name change detail fields.
// BR-NFS-010: DOB fields intentionally absent.
type NameDetailSummary struct {
	OldName          string `json:"old_name,omitempty"` // "old_salutation old_first_name old_last_name"
	NewName          string `json:"new_name"`           // "new_salutation new_first_name new_middle_name new_last_name"
	Salutation       string `json:"salutation,omitempty"`
	FirstName        string `json:"first_name,omitempty"`
	MiddleName       string `json:"middle_name,omitempty"`
	LastName         string `json:"last_name,omitempty"`
	PoliciesAffected int    `json:"policies_affected"`
}

type MobileDetailSummary struct {
	OldMobileNumber string `json:"old_mobile_number"`
	NewMobileNumber string `json:"new_mobile_number"`
}

type EmailDetailSummary struct {
	OldEmailID string `json:"old_email_id"`
	NewEmailID string `json:"new_email_id"`
}

type BankDetailChangeSummary struct {
	Operation              string  `json:"operation"`
	OldAccountNumberMasked *string `json:"old_account_number_masked,omitempty"`
	NewAccountNumberMasked *string `json:"new_account_number_masked,omitempty"`
	OldIFSCCode            *string `json:"old_ifsc_code,omitempty"`
	NewIFSCCode            *string `json:"new_ifsc_code,omitempty"`
	OldBankName            *string `json:"old_bank_name,omitempty"`
	NewBankName            *string `json:"new_bank_name,omitempty"`
	OldBranchName          *string `json:"old_branch_name,omitempty"`
	NewBranchName          *string `json:"new_branch_name,omitempty"`
}

// ─── Letter Generation Response DTOs (Old & New Split JSON) ──────────────────

type LetterAddressData struct {
	AddressLine1 string  `json:"address_line1"`
	AddressLine2 *string `json:"address_line2,omitempty"`
	Village      *string `json:"village,omitempty"`
	Taluka       *string `json:"taluka,omitempty"`
	City         string  `json:"city"`
	District     string  `json:"district"`
	State        string  `json:"state"`
	Pincode      string  `json:"pincode"`
}

type LetterAddressDetail struct {
	AddressType string             `json:"address_type"`
	OldData     *LetterAddressData `json:"old_data"`
	NewData     *LetterAddressData `json:"new_data"`
}

type LetterNameData struct {
	Name       string  `json:"name"`
	Salutation *string `json:"salutation,omitempty"`
	FirstName  string  `json:"first_name"`
	MiddleName *string `json:"middle_name,omitempty"`
	LastName   *string `json:"last_name,omitempty"`
}

type LetterNameDetail struct {
	OldData          *LetterNameData `json:"old_data"`
	NewData          *LetterNameData `json:"new_data"`
	PoliciesAffected int             `json:"policies_affected"`
}

type LetterBankData struct {
	AccountNumberMasked *string `json:"account_number_masked"`
	IFSCCode            *string `json:"ifsc_code"`
	BankName            *string `json:"bank_name"`
	BranchName          *string `json:"branch_name"`
}

type LetterBankDetail struct {
	Operation string          `json:"operation"`
	OldData   *LetterBankData `json:"old_data"`
	NewData   *LetterBankData `json:"new_data"`
}

type LetterData struct {
	RequestID     string               `json:"request_id"`
	TicketNumber  string               `json:"ticket_number"`
	CustomerID    int64                `json:"customer_id"`
	CustomerName  *string              `json:"customer_name,omitempty"`
	PolicyNumber  *string              `json:"policy_number,omitempty"`
	RequestType   string               `json:"request_type"`
	Status        string               `json:"status"`
	AuthMethod    string               `json:"auth_method"`
	Channel       string               `json:"channel"`
	OfficeID      *int64               `json:"office_id,omitempty"`
	HOOfficeID    *int64               `json:"ho_office_id,omitempty"`
	SLADeadline   *string              `json:"sla_deadline,omitempty"`
	ApprovalDate  *string              `json:"approval_date,omitempty"`
	CreatedAt     string               `json:"created_at"`
	UpdatedAt     string               `json:"updated_at"`
	AddressDetail *LetterAddressDetail `json:"address_detail,omitempty"`
	NameDetail    *LetterNameDetail    `json:"name_detail,omitempty"`
	MobileDetail  *MobileDetailSummary `json:"mobile_detail,omitempty"`
	EmailDetail   *EmailDetailSummary  `json:"email_detail,omitempty"`
	BankDetail    *LetterBankDetail    `json:"bank_detail,omitempty"`
	MergeDetail   *MergeDetailSummary  `json:"merge_detail,omitempty"`
	UnmergeDetail *UnmergeDetailSummary`json:"unmerge_detail,omitempty"`
	Form121Detail *Form121DetailSummary`json:"form_121_detail,omitempty"`
	PANDetail     *PANChangeSummary    `json:"pan_detail,omitempty"`
}

type LetterDataResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      LetterData `json:"data"`
}

type MergeItemSummary struct {
	SecondaryCustomerID int64   `json:"secondary_customer_id"`
	MatchedCriteria     *string `json:"matched_criteria,omitempty"`
	MatchScore          *int    `json:"match_score,omitempty"`
}

type MergeDetailSummary struct {
	PrimaryCustomerID          int64              `json:"primary_customer_id"`
	PrimaryPolicyNumber        *string            `json:"primary_policy_number,omitempty"`
	AttributeOverrideConfirmed bool               `json:"attribute_override_confirmed"`
	AutoApproved               bool               `json:"auto_approved"`
	Items                      []MergeItemSummary `json:"items,omitempty"`
}

type UnmergeItemSummary struct {
	OriginalMergeRequestID string `json:"original_merge_request_id"`
	SecondaryCID           int64  `json:"secondary_cid"`
}

type UnmergeDetailSummary struct {
	PrimaryCustomerID      int64                `json:"primary_customer_id"`
	PrimaryPolicyNumber    *string              `json:"primary_policy_number,omitempty"`
	OriginalMergeRequestID *string              `json:"original_merge_request_id,omitempty"`
	ReasonCode             string               `json:"reason_code"`
	MergedItems            []UnmergeItemSummary `json:"merged_items,omitempty"`
}

type Form121DetailSummary struct {
	DeclarationID           string                   `json:"declaration_id"`
	TaxYear                 string                   `json:"tax_year"`
	PANNumber               string                   `json:"pan_number"`
	TAN                     string                   `json:"tan"`
	DeclarantType           string                   `json:"declarant_type"`
	DeclarantName           *string                  `json:"declarant_name,omitempty"`
	Address                 *domain.Address          `json:"address,omitempty"`
	DeclarantStatus         *string                  `json:"declarant_status,omitempty"`
	ResidentialStatus       *string                  `json:"residential_status,omitempty"`
	DateOfBirth             *string                  `json:"date_of_birth,omitempty"`
	IsSeniorCitizen         bool                     `json:"is_senior_citizen"`
	EmailID                 *string                  `json:"email_id,omitempty"`
	ContactCountryCode      *string                  `json:"contact_country_code,omitempty"`
	ContactNumber           *string                  `json:"contact_number,omitempty"`
	NatureOfIncome          *string                  `json:"nature_of_income,omitempty"`
	NatureOfIncomeLabel     string                   `json:"nature_of_income_label,omitempty"`
	EstimatedIncomeOfDecl   *float64                 `json:"estimated_income_of_decl,omitempty"`
	PriorForm121Count       int                      `json:"prior_form121_count"`
	PriorForm121Amount      float64                  `json:"prior_form121_amount"`
	AggregateDeclaredIncome float64                  `json:"aggregate_declared_income"`
	EstimatedTotalIncome    *float64                 `json:"estimated_total_income,omitempty"`
	PriorITRs               []domain.Form121PriorITR `json:"prior_itrs,omitempty"`
	DeclarationAccepted     bool                     `json:"declaration_accepted"`
	DeclarationPlace        *string                  `json:"declaration_place,omitempty"`
	DeclarationDate         *string                  `json:"declaration_date,omitempty"`
	UIN                     *string                  `json:"uin,omitempty"`
	DeclarationReceivedDate *string                  `json:"declaration_received_date,omitempty"`
	Quarter                 *string                  `json:"quarter,omitempty"`
	VerifiedByName          *string                  `json:"verified_by_name,omitempty"`
	VerifiedByPAN           *string                  `json:"verified_by_pan,omitempty"`
	VerificationPlace       *string                  `json:"verification_place,omitempty"`
	VerificationDate        *string                  `json:"verification_date,omitempty"`
	SubmittedAt             *string                  `json:"submitted_at,omitempty"`
}

// BuildForm121DetailSummary constructs a Form121DetailSummary from the domain model.
func BuildForm121DetailSummary(detail *domain.Form121Declaration) *Form121DetailSummary {
	if detail == nil {
		return nil
	}
	var submittedAt *string
	if detail.SubmittedAt != nil {
		s := detail.SubmittedAt.Format("2006-01-02T15:04:05Z07:00")
		submittedAt = &s
	}
	var addr *domain.Address
	if detail.Address != (domain.Address{}) {
		a := detail.Address
		addr = &a
	}
	var natureLabel string
	if detail.NatureOfIncome != nil {
		natureLabel = domain.NatureOfIncomeLabels[*detail.NatureOfIncome]
	}

	var dobStr *string
	if detail.DateOfBirth != nil {
		s := detail.DateOfBirth.Format("2006-01-02")
		dobStr = &s
	}
	var declDateStr *string
	if detail.DeclarationDate != nil {
		s := detail.DeclarationDate.Format("2006-01-02")
		declDateStr = &s
	}
	var declRecDateStr *string
	if detail.DeclarationReceivedDate != nil {
		s := detail.DeclarationReceivedDate.Format("2006-01-02")
		declRecDateStr = &s
	}
	var verDateStr *string
	if detail.VerificationDate != nil {
		s := detail.VerificationDate.Format("2006-01-02")
		verDateStr = &s
	}

	return &Form121DetailSummary{
		DeclarationID:           detail.DeclarationID,
		TaxYear:                 detail.TaxYear,
		PANNumber:               detail.PANNumber,
		TAN:                     detail.TAN,
		DeclarantType:           detail.DeclarantType,
		DeclarantName:           detail.DeclarantName,
		Address:                 addr,
		DeclarantStatus:         detail.DeclarantStatus,
		ResidentialStatus:       detail.ResidentialStatus,
		DateOfBirth:             dobStr,
		IsSeniorCitizen:         detail.IsSeniorCitizen,
		EmailID:                 detail.EmailID,
		ContactCountryCode:      detail.ContactCountryCode,
		ContactNumber:           detail.ContactNumber,
		NatureOfIncome:          detail.NatureOfIncome,
		NatureOfIncomeLabel:     natureLabel,
		EstimatedIncomeOfDecl:   detail.EstimatedIncomeOfDecl,
		PriorForm121Count:       detail.PriorForm121Count,
		PriorForm121Amount:      detail.PriorForm121Amount,
		AggregateDeclaredIncome: detail.AggregateDeclaredIncome,
		EstimatedTotalIncome:    detail.EstimatedTotalIncome,
		PriorITRs:               detail.PriorITRs,
		DeclarationAccepted:     detail.DeclarationAccepted,
		DeclarationPlace:        detail.DeclarationPlace,
		DeclarationDate:         declDateStr,
		UIN:                     detail.UIN,
		DeclarationReceivedDate: declRecDateStr,
		Quarter:                 detail.Quarter,
		VerifiedByName:          detail.VerifiedByName,
		VerifiedByPAN:           detail.VerifiedByPAN,
		VerificationPlace:       detail.VerificationPlace,
		VerificationDate:        verDateStr,
		SubmittedAt:             submittedAt,
	}
}

// ─── ST-002: GET /nfs/requests/:request_id/timeline ──────────────────────────

// TimelineData is the payload for ST-002.
// FR-NFS-008: Audit trail history in chronological order.
type TimelineData struct {
	RequestID    string           `json:"request_id"`
	TicketNumber string           `json:"ticket_number"`
	Timeline     []AuditTrailItem `json:"timeline"`
}

// TimelineResponse is the top-level success response for ST-002.
type TimelineResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      TimelineData `json:"data"`
}

// ─── ST-003: GET /nfs/requests/:request_id/receipt ───────────────────────────

// ReceiptData is the payload for ST-003.
// Binary PDF returned with Content-Type: application/pdf.
// This struct conveys metadata if JSON is requested, but typically the handler
// writes PDF bytes directly to the response writer.
type ReceiptData struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	ReceiptURL   string `json:"receipt_url"`
	GeneratedAt  string `json:"generated_at"`
}

// ReceiptResponse is the top-level success response for ST-003.
type ReceiptResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ReceiptData `json:"data"`
}

// ─── ST-004: GET /nfs/customers/:customer_id/requests ────────────────────────

// CustomerRequestSummary is a single row in the paginated customer request list.
type CustomerRequestSummary struct {
	RequestID    string  `json:"request_id"`
	Source       string  `json:"source"`
	PolicyNumber string  `json:"policy_number"`
	TicketNumber string  `json:"ticket_number"`
	RequestType  string  `json:"request_type"`
	Status       string  `json:"status"`
	AuthMethod   string  `json:"auth_method"`
	Channel      string  `json:"channel"`
	SLADeadline  *string `json:"sla_deadline,omitempty"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	IsWithdrawal bool    `json:"is_withdrawal"`
	IsSentBack   bool    `json:"is_sent_back"`

	AddressDetail *AddressDetailSummary    `json:"address_detail,omitempty"`
	NameDetail    *NameDetailSummary       `json:"name_detail,omitempty"`
	MobileDetail  *MobileDetailSummary     `json:"mobile_detail,omitempty"`
	EmailDetail   *EmailDetailSummary      `json:"email_detail,omitempty"`
	BankDetail    *BankDetailChangeSummary `json:"bank_detail,omitempty"`
	MergeDetail   *MergeDetailSummary      `json:"merge_detail,omitempty"`
	UnmergeDetail *UnmergeDetailSummary    `json:"unmerge_detail,omitempty"`
	Form121Detail *Form121DetailSummary    `json:"form_121_detail,omitempty"`
}

// ListCustomerRequestsData is the payload for ST-004.
// BATCH: count + rows in single round-trip.
type ListCustomerRequestsData struct {
	CustomerID int64                    `json:"customer_id"`
	Total      int                      `json:"total"`
	Page       int                      `json:"page"`
	PageSize   int                      `json:"page_size"`
	Requests   []CustomerRequestSummary `json:"requests"`
}

// ListCustomerRequestsResponse is the top-level success response for ST-004.
type ListCustomerRequestsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ListCustomerRequestsData `json:"data"`
}

// NewListCustomerRequestsResponse constructs the ST-004 response.
func NewListCustomerRequestsResponse(customerID int64, total, page, pageSize int, requests []CustomerRequestSummary) *ListCustomerRequestsResponse {
	return &ListCustomerRequestsResponse{
		StatusCodeAndMessage: port.ListSuccess,
		Data: ListCustomerRequestsData{
			CustomerID: customerID,
			Total:      total,
			Page:       page,
			PageSize:   pageSize,
			Requests:   requests,
		},
	}
}

// ListPolicyRequestsData is the payload for listing requests by policy.
type ListPolicyRequestsData struct {
	PolicyNumber string                   `json:"policy_number"`
	Total        int                      `json:"total"`
	Page         int                      `json:"page"`
	PageSize     int                      `json:"page_size"`
	Requests     []CustomerRequestSummary `json:"requests"`
}

// ListPolicyRequestsResponse is the top-level success response.
type ListPolicyRequestsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ListPolicyRequestsData `json:"data"`
}

// NewListPolicyRequestsResponse constructs the response.
func NewListPolicyRequestsResponse(policyNumber string, total, page, pageSize int, requests []CustomerRequestSummary) *ListPolicyRequestsResponse {
	return &ListPolicyRequestsResponse{
		StatusCodeAndMessage: port.ListSuccess,
		Data: ListPolicyRequestsData{
			PolicyNumber: policyNumber,
			Total:        total,
			Page:         page,
			PageSize:     pageSize,
			Requests:     requests,
		},
	}
}

// ─── GET /v1/office/:office_id/requests ──────────────────────────────────────

// OfficeRequestSummary is a single row in the paginated office request list.
type OfficeRequestSummary struct {
	RequestID          string  `json:"Service_request_id"`
	CustomerID         int64   `json:"customer_id"`
	CustomerName       string  `json:"policy_holder_name"`
	PolicyNumber       string  `json:"Policy_number"`
	TicketNumber       string  `json:"ticket_number"`
	RequestType        string  `json:"request_type"`
	Status             string  `json:"Stage_name"`
	AuthMethod         string  `json:"auth_method"`
	Channel            string  `json:"channel"`
	IndexingOfficeID   *int64  `json:"Indexing_office_id"`
	IndexingOfficeName string  `json:"indexing_office_name"`
	SLADeadline        *string `json:"sla_deadline,omitempty"`
	CreatedAt          string  `json:"Created_date"`
	UpdatedAt          string  `json:"updated_at"`

	AddressDetail *AddressDetailSummary    `json:"address_detail,omitempty"`
	NameDetail    *NameDetailSummary       `json:"name_detail,omitempty"`
	MobileDetail  *MobileDetailSummary     `json:"mobile_detail,omitempty"`
	EmailDetail   *EmailDetailSummary      `json:"email_detail,omitempty"`
	BankDetail    *BankDetailChangeSummary `json:"bank_detail,omitempty"`
	MergeDetail   *MergeDetailSummary      `json:"merge_detail,omitempty"`
	UnmergeDetail *UnmergeDetailSummary    `json:"unmerge_detail,omitempty"`
	Form121Detail *Form121DetailSummary    `json:"form_121_detail,omitempty"`
}

// ListOfficeRequestsData is the payload for the office request list.
// BATCH: count + rows in single round-trip.
type ListOfficeRequestsData struct {
	OfficeID int64                  `json:"office_id"`
	Status   string                 `json:"status,omitempty"`
	Total    int                    `json:"total"`
	Page     int                    `json:"page"`
	PageSize int                    `json:"page_size"`
	Requests []OfficeRequestSummary `json:"requests"`
}

// ListOfficeRequestsResponse is the top-level success response for the office list.
type ListOfficeRequestsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ListOfficeRequestsData `json:"data"`
}

// NewListOfficeRequestsResponse constructs the office request list response.
func NewListOfficeRequestsResponse(officeID int64, status string, total, page, pageSize int, requests []OfficeRequestSummary) *ListOfficeRequestsResponse {
	return &ListOfficeRequestsResponse{
		StatusCodeAndMessage: port.ListSuccess,
		Data: ListOfficeRequestsData{
			OfficeID: officeID,
			Status:   status,
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			Requests: requests,
		},
	}
}

// ─── ST-005: GET /nfs/requests/:request_id/documents ─────────────────────────

// RequestDocumentsData is the payload for ST-005.
type RequestDocumentsData struct {
	RequestID string                      `json:"request_id"`
	Documents []RequestDetailDocumentItem `json:"documents"`
	Total     int                         `json:"total"`
}

// RequestDocumentsResponse is the top-level success response for ST-005.
type RequestDocumentsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      RequestDocumentsData `json:"data"`
}

// NewRequestDocumentsResponse constructs the ST-005 response.
func NewRequestDocumentsResponse(requestID string, docs []RequestDetailDocumentItem) *RequestDocumentsResponse {
	return &RequestDocumentsResponse{
		StatusCodeAndMessage: port.ListSuccess,
		Data: RequestDocumentsData{
			RequestID: requestID,
			Documents: docs,
			Total:     len(docs),
		},
	}
}

type CustomerDetailFetchResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CustomerDetailResponse `json:"data"`
}

type CustomerDetailResponse struct {
	CustomerID     int64                `json:"customer_id"`
	CustomerNumber string               `json:"customer_number"`
	FirstName      string               `json:"first_name"`
	MiddleName     string               `json:"middle_name"`
	LastName       string               `json:"last_name"`
	DateOfBirth    string               `json:"date_of_birth"`
	Gender         string               `json:"gender"`
	KYCStatus      string               `json:"kyc_status"`
	CustomerStatus string               `json:"customer_status"`
	Mobile         string               `json:"mobile"`
	Email          string               `json:"email"`
	ReferenceKey   string               `json:"reference_key"`
	Ekyc           bool                 `json:"ekyc"`
	EkycSource     string               `json:"ekyc_source"`
	PAN            string               `json:"pan"`
	AadhaarNumber  string               `json:"aadhaar_number"`
	Channel        string               `json:"channel"`
	Addresses      []domain.Addresses   `json:"addresses"`
	BankDetails    []BankAccountDetails `json:"bank_details"`
	UINData        *UINData             `json:"uin_data,omitempty"`
}

func NewCustomerDetailResponse(c domain.CustomerWithContactAddress, uinData *UINData) *CustomerDetailFetchResponse {
	custNum := ""
	if c.CustomerNumber != nil {
		custNum = *c.CustomerNumber
	}
	gender := ""
	if c.Gender != nil {
		gender = *c.Gender
	}
	channel := ""
	if c.Channel != nil {
		channel = *c.Channel
	}

	banks := make([]BankAccountDetails, 0, len(c.BankAccounts))
	for _, b := range c.BankAccounts {
		banks = append(banks, BankAccountDetails{
			BankID:              b.BankID,
			AccountNumber:       b.AccountNumber,
			AccountNumberMasked: b.AccountNumberMasked,
			IFSCCode:            b.IFSCCode,
			BankName:            b.BankName,
			BranchName:          b.BranchName,
			AccountType:         b.AccountType,
			Purpose:             b.Purpose,
			IsPrimary:           b.IsPrimary,
			IsActive:            b.IsActive,
		})
	}

	return &CustomerDetailFetchResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: CustomerDetailResponse{
			CustomerID:     c.CustomerID,
			CustomerNumber: custNum,
			FirstName:      c.FirstName,
			MiddleName:     c.MiddleName,
			LastName:       c.LastName,
			DateOfBirth:    c.DateOfBirth.String(),
			Gender:         gender,
			KYCStatus:      c.KycStatus,
			CustomerStatus: c.CustomerStatus,
			Mobile:         c.Mobile,
			Email:          c.Email,
			ReferenceKey:   c.ReferenceKey,
			Ekyc:           c.Ekyc,
			EkycSource:     c.EkycSource,
			PAN:            c.PAN,
			AadhaarNumber:  c.Aadhaar,
			Channel:        channel,
			Addresses:      c.Addresses,
			BankDetails:    banks,
			UINData:        uinData,
		},
	}
}

// strPtr is a local helper (shared between response helpers).
func strPtr(s string) *string { return &s }

// FormatTime formats a time.Time as RFC3339.
func FormatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }
