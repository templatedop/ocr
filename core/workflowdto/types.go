package workflowdto

import "encoding/json"

// ═════════════════════════════════════════════════════════════════
// Workflow input — passed to CustomerOnboardingWorkflow
// (Mirror of CreateCustomerRequest but lives in workflow package
// to keep workflow code independent of HTTP layer)
// ═════════════════════════════════════════════════════════════════

type CustomerCreateInput struct {
	IdempotencyKey string             `json:"idempotency_key"`
	ProductType    string             `json:"product_type"`
	Identity       IdentityInput      `json:"identity"`
	Documents      *DocumentRefsInput `json:"documents,omitempty"`
	KYC            KYCInput           `json:"kyc"`
	Addresses      []AddressInput     `json:"addresses"`
	Contacts       []ContactInput     `json:"contacts"`
	ReferenceKey   string             `json:"reference_key,omitempty"`
	EKYC           bool               `json:"ekyc"`
	Source         string             `json:"source,omitempty"`
	CustomerID     *int64             `json:"customer_id,omitempty"`
}

type IdentityInput struct {
	FirstName             string `json:"first_name"`
	MiddleName            string `json:"middle_name,omitempty"`
	LastName              string `json:"last_name"`
	DOB                   string `json:"date_of_birth"`
	Gender                string `json:"gender"`
	Nationality           string `json:"nationality,omitempty"`
	MaritalStatus         string `json:"marital_status,omitempty"`
	Salutation            string `json:"salutation,omitempty"`
	FatherName            string `json:"father_name,omitempty"`
	HusbandName           string `json:"husband_name,omitempty"`
	EIAID                 string `json:"eia_id,omitempty"`
	CKYCNumber            string `json:"ckyc_number,omitempty"`
	GCIFId                string `json:"gcif_id,omitempty"`
	IsInsuredProposerSame bool   `json:"is_insured_proposer_same"`
}

type DocumentRefsInput struct {
	AadhaarHash   string `json:"aadhaar_hash,omitempty"`
	PANHash       string `json:"pan_hash,omitempty"`
	AadhaarMasked string `json:"aadhaar_masked,omitempty"`
	PANNumber     string `json:"pan_number,omitempty"`
	Aadhaar       string `json:"aadhaar,omitempty"`
	PAN           string `json:"pan,omitempty"`
}

type AddressInput struct {
	AddressType  string `json:"address_type"`
	Line1        string `json:"address_line1"`
	Line2        string `json:"address_line2,omitempty"`
	Village      string `json:"village,omitempty"`
	Mandal       string `json:"mandal,omitempty"`
	City         string `json:"city"`
	District     string `json:"district"`
	State        string `json:"state"`
	Country      string `json:"country"`
	PinCode      string `json:"pincode"`
	ChangeReason string `json:"change_reason,omitempty"`
}

type ContactInput struct {
	ContactType  string `json:"contact_type"`
	ContactValue string `json:"contact_value"`
	IsPrimary    bool   `json:"is_primary"`
}

type DocumentUpload struct {
	DocumentType string `json:"document_type"`
	FileName     string `json:"file_name"`
	MimeType     string `json:"mime_type"`
	FileBase64   string `json:"file_base64"`
}

type KYCInput struct {
	IDProof      DocumentUpload `json:"id_proof"`
	AddressProof DocumentUpload `json:"address_proof"`
}

// ═════════════════════════════════════════════════════════════════
// Dedup
// ═════════════════════════════════════════════════════════════════

type DedupInput struct {
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	DOB         string `json:"date_of_birth"`
	Aadhaar     string `json:"aadhaar,omitempty"`
	PAN         string `json:"pan,omitempty"`
	AadhaarHash string `json:"aadhaar_hash,omitempty"`
	PANHash     string `json:"pan_hash,omitempty"`
}

type DedupOutput struct {
	MatchesFound int          `json:"matches_found"`
	Matches      []DedupMatch `json:"matches,omitempty"`
}

type DedupMatch struct {
	CustomerID     int64    `json:"customer_id"`
	CustomerNumber string   `json:"customer_number,omitempty"`
	FirstName      string   `json:"first_name"`
	LastName       string   `json:"last_name"`
	DOB            string   `json:"date_of_birth"`
	MatchedFields  []string `json:"matched_fields"`
	MatchScore     float64  `json:"match_score,omitempty"`
}

// ═════════════════════════════════════════════════════════════════
// MinIO upload result + staging input/output
// ═════════════════════════════════════════════════════════════════

type KYCUploadResult struct {
	IDProofKey       string `json:"id_proof_key"`
	IDProofSize      int    `json:"id_proof_size"`
	AddressProofKey  string `json:"address_proof_key"`
	AddressProofSize int    `json:"address_proof_size"`
}

type StageCPCApplicationInput struct {
	IdempotencyKey   string              `json:"idempotency_key"`
	WorkflowID       string              `json:"workflow_id"`
	WorkflowRunID    string              `json:"workflow_run_id"`
	Payload          CustomerCreateInput `json:"payload"`
	UploadResult     KYCUploadResult     `json:"upload_result"`
	DecisionDeadline string              `json:"decision_deadline"`
}

type StageCPCApplicationOutput struct {
	ApplicationID     int64  `json:"application_id"`
	ApplicationNumber string `json:"application_number"`
}

// ═════════════════════════════════════════════════════════════════
// Customer creation (passed to CreateCustomerMaster / CreateCustomerDetails)
// ═════════════════════════════════════════════════════════════════

type CustomerCreateBatchInput struct {
	CustomerID int64               `json:"customer_id"`
	Input      CustomerCreateInput `json:"input"`
}

// ═════════════════════════════════════════════════════════════════
// Signals (CPC operator → workflow)
// ═════════════════════════════════════════════════════════════════

const (
	SignalCPCApprove = "cpc_approve"
	SignalCPCReject  = "cpc_reject"
)

type CPCApproveSignal struct {
	ReviewedBy  int64  `json:"reviewed_by"`
	ReviewNotes string `json:"review_notes,omitempty"`
}

type CPCRejectSignal struct {
	ReviewedBy      int64  `json:"reviewed_by"`
	RejectionReason string `json:"rejection_reason"`
	ReviewNotes     string `json:"review_notes,omitempty"`
}

// ═════════════════════════════════════════════════════════════════
// Update + Query
// ═════════════════════════════════════════════════════════════════

const (
	UpdateAwaitStaged = "await_staged"
	QueryInitialState = "get_initial_state"
)

// InitialState — returned via Update to HTTP caller after dedup/staging
type InitialState struct {
	Status            string       `json:"status"`
	ApplicationID     int64        `json:"application_id,omitempty"`
	ApplicationNumber string       `json:"application_number,omitempty"`
	DedupMatches      []DedupMatch `json:"dedup_matches,omitempty"`
}

// ═════════════════════════════════════════════════════════════════
// Final workflow output
// ═════════════════════════════════════════════════════════════════

type CustomerOnboardingOutput struct {
	Status            string          `json:"status"`
	ApplicationID     int64           `json:"application_id,omitempty"`
	ApplicationNumber string          `json:"application_number,omitempty"`
	CustomerID        int64           `json:"customer_id,omitempty"`
	DedupMatches      []DedupMatch    `json:"dedup_matches,omitempty"`
	RejectionReason   string          `json:"rejection_reason,omitempty"`
	Extra             json.RawMessage `json:"extra,omitempty"`
	CompletedAt       string          `json:"completed_at"`
}
