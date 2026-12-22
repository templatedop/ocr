package handler

import (
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/mail"
	"strconv"
	"strings"
	"time"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"

	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/core/port"
)

// ─────────────────────────────────────────────────────────────────────────────
// Address Change Request DTOs
// Phase 1 — CORE-001..004
// ─────────────────────────────────────────────────────────────────────────────

// InitiateAddressChangeRequest is the request body for CORE-001.
// FR-NFS-001 (Aadhaar path), FR-NFS-002 (Manual path), FR-NFS-010 (Multi-channel)
// BR-NFS-001 (AADHAAR → immediate), BR-NFS-002 (MANUAL → PENDING_APPROVAL)
// BR-NFS-005 (only INSURED role handled here), BR-NFS-011 (ticket number generation)
// BR-NFS-015 (AADHAAR only from Portal/Mobile)
// VR-NFS-001..005 (address field validations), VR-NFS-011..013, VR-NFS-015 (duplicate check)
// WF-NFS-001 (Aadhaar), WF-NFS-002 (Manual)
type InitiateAddressChangeRequest struct {
	// CustomerID is the unique identifier of the customer initiating the address change.
	// VR-NFS-015: used for duplicate check.
	CustomerID int64 `form:"customer_id" validate:"required,gt=0"`

	// AuthMethod determines the verification path.
	// BR-NFS-001: AADHAAR → immediate; BR-NFS-002: MANUAL → CPC approval.
	// VR-NFS-011: must be AADHAAR or MANUAL.
	AuthMethod string `form:"auth_method" validate:"required,oneof=AADHAAR MANUAL"`

	// Required for MANUAL; ignored for AADHAAR
	NewAddress *NewAddressPayload `json:",inline" form:"new_address,omitempty"`
	// Channel is the originating channel.
	// VR-NFS-012: must be one of the configured channels.
	// BR-NFS-015: AADHAAR only allowed from Portal and Mobile (and WEBSITE/AA).
	Channel string `form:"channel" json:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`

	// OfficeID is the 8-digit office code for the servicing post office/circle (optional).
	OfficeID     *int64                  `form:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
}

type NewAddressPayload struct {
	AddressUpdateFor string `json:"address_update_for" form:"address_update_for" validate:"required,oneof=INSURED PROPOSER ASSIGNEE TRUSTEE"`
	AddressType      string `json:"address_type" form:"address_type" validate:"required,oneof=COMMUNICATION PERMANENT OFFICIAL"`

	NewAddressLine1 string  `json:"new_address_line1" form:"new_address_line1" validate:"required,min=1,max=200"`
	NewAddressLine2 *string `json:"new_address_line2,omitempty" form:"new_address_line2,omitempty" validate:"omitempty,max=200"`
	NewVillage      *string `json:"new_village,omitempty" form:"new_village,omitempty" validate:"omitempty,max=100"`
	NewTaluka       *string `json:"new_taluka,omitempty" form:"new_taluka,omitempty" validate:"omitempty,max=100"`

	NewCity     string `json:"new_city" form:"new_city" validate:"required,min=1,max=100"`
	NewDistrict string `json:"new_district" form:"new_district" validate:"required,min=1,max=100"`
	NewState    string `json:"new_state" form:"new_state" validate:"required,min=1,max=50"`
	NewPincode  string `json:"new_pincode" form:"new_pincode" validate:"required,len=6,numeric"`
}

// ToDomain converts the HTTP request into the domain ServiceRequest + AddressChangeDetail pair.
func (r InitiateAddressChangeRequest) ToDomain() (domain.ServiceRequest, domain.AddressChangeDetail) {
	sr := domain.ServiceRequest{
		CustomerID:  r.CustomerID,
		RequestType: "ADDRESS_CHANGE",
		AuthMethod:  r.AuthMethod,
		Channel:     r.Channel,
		OfficeID:    r.OfficeID,
		Status:      "CREATED",
	}

	addr := domain.AddressChangeDetail{}

	if r.AuthMethod == "MANUAL" && r.NewAddress != nil {
		addr.AddressUpdateFor = r.NewAddress.AddressUpdateFor
		addr.AddressType = r.NewAddress.AddressType
		addr.NewAddressLine1 = r.NewAddress.NewAddressLine1
		addr.NewAddressLine2 = r.NewAddress.NewAddressLine2
		addr.NewVillage = r.NewAddress.NewVillage
		addr.NewTaluka = r.NewAddress.NewTaluka
		addr.NewCity = r.NewAddress.NewCity
		addr.NewDistrict = r.NewAddress.NewDistrict
		addr.NewState = r.NewAddress.NewState
		addr.NewPincode = r.NewAddress.NewPincode
	} else if r.AuthMethod == "AADHAAR" {
		addr.AddressUpdateFor = "INSURED"
		addr.AddressType = "PERMANENT"
		addr.NewAddressLine1 = "PENDING_AADHAAR_VERIFICATION"
		addr.NewCity = "PENDING"
		addr.NewDistrict = "PENDING"
		addr.NewState = "PENDING"
		addr.NewPincode = "000000"
	}

	return sr, addr
}

type ResendOTPRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; the acting user id (IMS user / customer id), used
	// for the .UserId() security check.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// VerifyOTPRequest is the request body + path param for CORE-002.
// FR-NFS-001: Aadhaar OTP verification step.
// BR-NFS-001: successful OTP → status immediately COMPLETED.
// WF-NFS-001: signal "otp_submitted" sent to the running Temporal workflow.
type VerifyOTPRequest struct {
	// RequestID is the path parameter identifying the service request.
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; honoured only when the request's channel is IMS
	// (the IMS user acting). Otherwise — CP and every other channel — the
	// customer id is recorded. Written to service_request.updated_by.
	UpdatedBy *int64 `json:"updated_by,omitempty"`

	// OTPCode is the 6-digit numeric OTP entered by the customer.
	OTPCode string `json:"otp_code" validate:"required,len=6,numeric"`

	// TxnID is optional and no longer required from the client. The UIDAI txn is
	// resolved server-side: the workflow uses the txn returned by otp-gen.
	TxnID string `json:"txn_id,omitempty" validate:"omitempty,max=100"`
}

// ConfirmChangeRequest is the request body + path param for confirming an Aadhaar change
type ConfirmChangeRequest struct {
	RequestID    string `uri:"request_id" validate:"required,min=1,max=50"`
	TwoFactorOTP string `json:"two_factor_otp" validate:"required,len=6,numeric"`

	// UpdatedBy is optional; honoured only when the request's channel is IMS
	// (the IMS user acting). Otherwise — CP and every other channel — the
	// customer id is recorded. Written to service_request.updated_by.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// CancelChangeRequest is the request body + path param for cancelling an Aadhaar change
type CancelChangeRequest struct {
	RequestID    string `uri:"request_id" validate:"required,min=1,max=50"`
	TwoFactorOTP string `json:"two_factor_otp" validate:"required,len=6,numeric"`

	// UpdatedBy is optional; honoured only when the request's channel is IMS
	// (the IMS user acting). Otherwise — CP and every other channel — the
	// customer id is recorded. Written to service_request.updated_by.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// WithdrawChangeRequest is the path param for a customer manually withdrawing an
// Aadhaar address change while it is awaiting 2FA confirmation. No 2FA OTP is
// required — the customer is abandoning their own in-flight request.
type WithdrawChangeRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; used when the request's channel is IMS (the IMS
	// user withdrawing). CP always records the customer id.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// SubmitAddressChangeRequest is the request body + path param for CORE-003.
// FR-NFS-002: Manual path — finalise submission after document upload.
// BR-NFS-002: moves request to PENDING_APPROVAL, SLA clock starts.
// BR-NFS-012: valid transition CREATED → PENDING_APPROVAL.
// VR-NFS-009 (file size), VR-NFS-010 (mime type) — validated during DM upload phase.
// WF-NFS-002: workflow transitions to wait for approval_decision signal.
type SubmitAddressChangeRequest struct {
	// RequestID is the path parameter identifying the service request.
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UploadedDocuments lists document IDs already uploaded via the DM API.
	// At least one document is required (Address Proof is mandatory per ERR-NFS-ANC-004).
	UploadedDocuments []string `json:"uploaded_documents" validate:"required,min=1,dive,min=1,max=50"`

	// Declaration confirms the customer has acknowledged the declaration statement.
	Declaration bool `json:"declaration" validate:"required"`

	// SubmittedBy is the user/agent ID submitting the request.
	// SubmittedBy string `json:"submitted_by,omitempty" validate:"omitempty,min=1,max=50"`
	SubmittedBy string `json:"submitted_by" validate:"required,min=1,max=50"`
}

// ApproveAddressChangeRequest is the request body + path param for CORE-004.
// FR-NFS-002, FR-NFS-006, FR-NFS-008, FR-NFS-011.
// BR-NFS-002: CPC approval required for manual path.
// BR-NFS-003: on APPROVE → address propagated to downstream services.
// BR-NFS-004: address versioning — new version created on APPROVE.
// BR-NFS-012: IN_PROGRESS → COMPLETED / REJECTED / PENDING_DOCUMENTS.
// BR-NFS-016: audit log created (action_type = APPROVED / REJECTED).
// WF-NFS-002: signal "approval_decision" sent to the running workflow.
// ERR-NFS-SR-004: only assigned CPC or supervisory CPC can act.
// ERR-NFS-SR-005: rejection_reason is mandatory when decision=REJECT.
type ApproveAddressChangeRequest struct {
	// RequestID is the path parameter identifying the service request.
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// Decision is the CPC decision on the address change request.
	// BR-NFS-012: must be APPROVE, REJECT, or SEND_BACK.
	// SEND_BACK (migration 053) requires missing_documents.
	Decision string `json:"decision" validate:"required,oneof=APPROVE REJECT SEND_BACK"`

	// ApprovedBy is the CPC user ID submitting the decision.
	ApprovedBy int64 `json:"approved_by" validate:"required"`

	// Remarks are optional general remarks from the CPC officer.
	Remarks *string `json:"remarks,omitempty" validate:"omitempty,max=1000"`

	// RejectionReason is mandatory when Decision=REJECT (ERR-NFS-SR-005).
	RejectionReason *string `json:"rejection_reason,omitempty" validate:"omitempty,max=1000"`

	// MissingDocuments lists the document types the CPC is requesting when Decision=SEND_BACK.
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Name Change Request DTOs
// Phase 2 — CORE-005..010
// ─────────────────────────────────────────────────────────────────────────────

// NewNamePayload carries the desired new name for a manual name change request.
// VR-NFS-006: first_name max 100 chars.
// VR-NFS-007: last_name max 100 chars.
// VR-NFS-008: salutation ∈ {Mr, Mrs, Ms, Shri, Smt, Dr}.
// BR-NFS-010 / VR-NFS-014: date_of_birth field intentionally absent.
type NewNamePayload struct {
	Salutation string  `json:"salutation" validate:"required,oneof=Mr Mrs Ms Shri Smt Dr"` // VR-NFS-008
	FirstName  string  `json:"first_name" validate:"required,max=100"`                     // VR-NFS-006
	MiddleName *string `json:"middle_name,omitempty"`
	LastName   string  `json:"last_name,omitempty" validate:"omitempty,max=100"` // VR-NFS-007 (optional)
}

// InitiateNameChangeRequest is the request payload for CORE-005.
// BR-NFS-010 / VR-NFS-014: date_of_birth is intentionally absent.
// VR-NFS-015: Duplicate check for pending NAME_CHANGE request (handled in activity).
// BR-NFS-015: AADHAAR only from Portal and Mobile channels.
// WF-NFS-003 (AADHAAR) / WF-NFS-004 (MANUAL)
type InitiateNameChangeRequest struct {
	CustomerID int64 `form:"customer_id" validate:"required,gt=0"`
	//PolicyNumber *string         `form:"policy_number,omitempty"`
	AuthMethod string          `form:"auth_method" validate:"required,oneof=AADHAAR MANUAL"`
	NewName    *NewNamePayload `json:",inline" form:"new_name,omitempty"` // required for MANUAL; ignored for AADHAAR
	// Channel      string          `json:"channel" validate:"required"`
	Channel string `form:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`

	OfficeID     *int64                  `form:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
}

// ToDomain converts the request to domain ServiceRequest + NameChangeDetail.
// BR-NFS-010: DOB is never set here.
func (r *InitiateNameChangeRequest) ToDomain(ticketNumber string, slaDeadline domain.SLADeadline) (*domain.ServiceRequest, *domain.NameChangeDetail) {
	sr := domain.ServiceRequest{
		CustomerID: r.CustomerID,
		//PolicyNumber: r.PolicyNumber,
		RequestType:  "NAME_CHANGE",
		TicketNumber: ticketNumber,
		Status:       "CREATED",
		AuthMethod:   r.AuthMethod,
		Channel:      r.Channel,
	}
	if r.OfficeID != nil {
		sr.OfficeID = r.OfficeID
	}

	detail := domain.NameChangeDetail{
		RequestID:        sr.RequestID, // ❌ sr.RequestID is empty here — UUID not yet generated
		PoliciesAffected: 0,
	}
	// TODO Fix: Set RequestID after the DB insert returns the generated ID, not in ToDomain().

	if r.AuthMethod == "MANUAL" && r.NewName != nil {
		detail.NewSalutation = &r.NewName.Salutation
		detail.NewFirstName = &r.NewName.FirstName
		detail.NewMiddleName = r.NewName.MiddleName
		detail.NewLastName = &r.NewName.LastName
	}

	return &sr, &detail
}

// VerifyNameOTPRequest is the request payload for CORE-006.
// Signals WF-NFS-003 with "otp_submitted" signal.
// FR-NFS-004: Aadhaar-based name change — OTP step.
type VerifyNameOTPRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
	OTPCode   string `json:"otp_code" validate:"required,len=6,numeric"`
	// TxnID is optional and no longer required from the client. The UIDAI txn is
	// resolved server-side: the workflow uses the txn returned by otp-gen.
	TxnID string `json:"txn_id,omitempty"`
}

// SubmitNameChangeRequest is the request payload for CORE-007.
// Signals WF-NFS-004 with "documents_submitted" signal.
// BR-NFS-008: At least ONE of the following document types is required.
// FR-NFS-005: Manual name change — document submission step.
type SubmitNameChangeRequest struct {
	RequestID         string   `uri:"request_id" validate:"required,uuid"`
	UploadedDocuments []string `json:"uploaded_documents" validate:"required,min=1,dive,uuid"` // document_upload IDs BR-NFS-008
	Declaration       bool     `json:"declaration" validate:"required"`
	SubmittedBy       string   `json:"submitted_by" validate:"required"`
}

// Validate checks BR-NFS-008 — at least ONE required document type must be present.--duplicate
// func (r *SubmitNameChangeRequest) Validate() error {
// 	if len(r.UploadedDocuments) == 0 {
// 		return fmt.Errorf("at least one document required (BR-NFS-008)")
// 	}
// 	if !r.Declaration {
// 		return fmt.Errorf("declaration must be accepted to submit documents")
// 	}
// 	return nil
// }

// ApproveNameChangeRequest is the request payload for CORE-008.
// Signals WF-NFS-004 with "approval_decision" signal.
// BR-NFS-009: On APPROVE, UpdateNameData activity publishes customer.name.updated event.
type ApproveNameChangeRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,uuid"`
	Decision         string   `json:"decision" validate:"required,oneof=APPROVE REJECT SEND_BACK"`
	ApprovedBy       int64    `json:"approved_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty"`
	RejectionReason  *string  `json:"rejection_reason,omitempty"`  // required when Decision=REJECT
	MissingDocuments []string `json:"missing_documents,omitempty"` // required when Decision=SEND_BACK (migration 053)
}

// DocumentsReceivedRequest is the payload for
// POST /nfs/requests/{request_id}/documents-received (migration 053).
// ReceivedDocuments lists the document types received in this call; the request
// stays in PENDING_DOCUMENTS until every pending document is received.
type DocumentsReceivedRequest struct {
	RequestID         string   `uri:"request_id" validate:"required,uuid"`
	ReceivedDocuments []string `json:"received_documents" validate:"required"`
	ReceivedBy        int64    `json:"received_by" validate:"required"`
	Remarks           *string  `json:"remarks,omitempty"`
}

// ListMissingDocumentsRequest is the path for
// GET /nfs/requests/{request_id}/missing-documents (migration 053).
type ListMissingDocumentsRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
}

// QCReviewAddressChangeRequest is the request payload for the address change QC
// review endpoint (intermediate quality check).
// Signals WF-NFS-002 with the "qc_decision" signal.
// FORWARD  → request moves to PENDING_APPROVAL (approver pass).
// SEND_BACK → request moves to PENDING_DOCUMENTS; on re-submission it returns to QC.
type QCReviewAddressChangeRequest struct {
	// RequestID is the path parameter identifying the service request.
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// Decision is the QC decision: FORWARD or SEND_BACK.
	Decision string `json:"decision" validate:"required,oneof=FORWARD SEND_BACK"`

	// ReviewedBy is the QC user ID submitting the decision.
	ReviewedBy int64 `json:"reviewed_by" validate:"required"`

	// Remarks are optional notes from the QC reviewer (required context when SEND_BACK).
	Remarks *string `json:"remarks,omitempty" validate:"omitempty,max=1000"`

	// MissingDocuments lists the document types / data-entry fixes requested when
	// Decision=SEND_BACK.
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// QCReviewNameChangeRequest is the request payload for the name change QC review
// endpoint (intermediate quality check).
// Signals WF-NFS-004 with the "qc_decision" signal.
type QCReviewNameChangeRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,uuid"`
	Decision         string   `json:"decision" validate:"required,oneof=FORWARD SEND_BACK"`
	ReviewedBy       int64    `json:"reviewed_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty"`
	MissingDocuments []string `json:"missing_documents,omitempty"` // required when Decision=SEND_BACK
}

// ─────────────────────────────────────────────────────────────────────────────
// Data-Entry Request DTOs (manual NFS journeys)
// PUT /nfs/{name|address}-change/{request_id}/data-entry
//
// Multipart/form-data. The operator selects the servicing office and uploads the
// supporting document(s) that were indexed at initiation. The handler resolves
// the Head Office (ho_office_id) from the office-details API, stores it, uploads
// the documents to ECMS, and signals the workflow to advance to PENDING_QC.
// ─────────────────────────────────────────────────────────────────────────────

// NameChangeDataEntryRequest is the multipart payload for the name-change
// data-entry step. The optional new_* fields let the operator correct the
// captured name; when omitted the name captured at initiation is retained.
type NameChangeDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// Optional operator edits to the captured name (data-entry corrections).
	NewSalutation *string `form:"new_salutation,omitempty"`
	NewFirstName  *string `form:"new_first_name,omitempty"`
	NewMiddleName *string `form:"new_middle_name,omitempty"`
	NewLastName   *string `form:"new_last_name,omitempty"`
	Description   *string `form:"description,omitempty"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// AddressChangeDataEntryRequest is the multipart payload for the address-change
// data-entry step. The optional new_* fields let the operator correct the
// captured address; when omitted the address captured at initiation is retained.
type AddressChangeDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// Optional operator edits to the captured address (data-entry corrections).
	NewAddressLine1 *string `form:"new_address_line1,omitempty"`
	NewAddressLine2 *string `form:"new_address_line2,omitempty"`
	NewVillage      *string `form:"new_village,omitempty"`
	NewTaluka       *string `form:"new_taluka,omitempty"`
	NewCity         *string `form:"new_city,omitempty"`
	NewDistrict     *string `form:"new_district,omitempty"`
	NewState        *string `form:"new_state,omitempty"`
	NewPincode      *string `form:"new_pincode,omitempty"`
	Description     *string `form:"description,omitempty"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// MergeDataEntryRequest is the multipart payload for the customer-merge
// data-entry step. The optional new_* / items fields let the operator correct the
// captured merge details and secondary CIDs during data entry.
type MergeDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// Optional operator edits to the captured merge details (data-entry corrections).
	NewPrimaryPolicyNumber        *string            `form:"new_primary_policy_number,omitempty"`
	NewProductType                *string            `form:"new_product_type,omitempty"`
	NewJointLifeInsured           *string            `form:"new_joint_life_insured,omitempty"`
	NewAttributeOverrideConfirmed *bool              `form:"new_attribute_override_confirmed,omitempty"`
	NewItems                      []MergeItemPayload `json:"new_items,omitempty"`
	NewItemsRaw                   string             `form:"new_items,omitempty" json:"-"`
	Description                   *string            `form:"description,omitempty"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// WithdrawRequest is the request payload for CORE-009.
// Starts WF-NFS-005 (Withdrawal Workflow).
// BR-NFS-013: Eligible statuses — CREATED, PENDING_DOCUMENTS, PENDING_APPROVAL only.
type WithdrawRequest struct {
	RequestID        string  `uri:"request_id" validate:"required,uuid"`
	WithdrawalReason string  `json:"withdrawal_reason" validate:"required"`
	RequestedBy      string  `json:"requested_by" validate:"required"`
	Channel          *string `json:"channel,omitempty"`
}

// ConfirmWithdrawal2FARequest is the request payload for confirming a withdrawal using a single OTP (sequentially)
type ConfirmWithdrawal2FARequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
	OTP       string `json:"otp" validate:"required,len=6,numeric"`

	// UpdatedBy is the acting user id, compared against the authenticated
	// token (security rollout, 2026-11).
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// WithdrawByTicketRequest is the request payload for withdrawing a service request by ticket number.
type WithdrawByTicketRequest struct {
	TicketNumber     string  `uri:"ticket_number" validate:"required"`
	WithdrawalReason string  `json:"withdrawal_reason" validate:"required"`
	RequestedBy      string  `json:"requested_by" validate:"required"`
	Channel          *string `json:"channel,omitempty"`

	// UpdatedBy is the acting user id, compared against the authenticated
	// token (security rollout, 2026-11).
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// ConfirmWithdrawal2FAByTicketRequest is the request payload for confirming a withdrawal by ticket number using a single OTP.
type ConfirmWithdrawal2FAByTicketRequest struct {
	TicketNumber string `uri:"ticket_number" validate:"required"`
	OTP          string `json:"otp" validate:"required,len=6,numeric"`

	// UpdatedBy is the acting user id, compared against the authenticated
	// token (security rollout, 2026-11).
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// RequestMissingDocumentsRequest is the request payload for CORE-010.
// BR-NFS-014: Generates a secure upload link (7-day expiry, max 3 attempts).
// Status transition: IN_PROGRESS → PENDING_DOCUMENTS.
type RequestMissingDocumentsRequest struct {
	RequestID         string   `uri:"request_id" validate:"required,uuid"`
	MissingDocuments  []string `json:"missing_documents" validate:"required,min=1"`
	MessageToCustomer string   `json:"message_to_customer" validate:"required"`
	RequestedBy       string   `json:"requested_by" validate:"required"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Document Management Request DTOs
// Phase 3 — DM-001..005
// ─────────────────────────────────────────────────────────────────────────────

// UploadDocumentRequest carries metadata for a document upload.
// VR-NFS-009: max file size 5 MB.
// VR-NFS-010: allowed MIME types — application/pdf, image/jpeg, image/png.
type UploadDocumentRequest struct {
	RequestID string                  `form:"request_id" validate:"required,uuid"`
	File      []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	// DocumentType is one type per file, paired by index (file[i] ↔ document_type[i]).
	// Repeat the form field once per file to upload several documents of different
	// types in a single call. Supplying exactly one document_type with multiple files
	// applies that single type to every file.
	DocumentType []string `form:"document_type" validate:"required,min=1,dive,required"`
	Description  *string  `form:"description,omitempty"`
	UploadedBy   string   `form:"uploaded_by" validate:"required"`
	Channel      string   `form:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`
}

// GetDocumentMetadataRequest retrieves metadata for a specific uploaded document.
type GetDocumentMetadataRequest struct {
	DocumentID string `uri:"document_id" validate:"required,uuid"`
}

// DownloadDocumentRequest returns the actual file bytes for a document.
// Access control: customer can download their own; CPC can download any for review.
type DownloadDocumentRequest struct {
	DocumentID string `uri:"document_id" validate:"required,uuid"`
}

type UploadToMinioRequest struct {
	FolderPath string                  `form:"folder_path" validate:"required"`
	File       []*multipart.FileHeader `form:"file"        validate:"required,min=1"`
}

type DownloadFromMinioRequest struct {
	FolderPath string `form:"folder_path" validate:"required"`
	FileName   string `form:"file_name"   validate:"required"`
}

// DeleteDocumentRequest deletes a document upload.
// Only allowed when associated request is in CREATED status.
type DeleteDocumentRequest struct {
	DocumentID string `uri:"document_id" validate:"required,uuid"`
	UserID     int64  `json:"user_id,omitempty" form:"user_id,omitempty" query:"user_id,omitempty"`
}

// SecureUploadDocumentRequest handles the unauthenticated secure upload via token.
// BR-NFS-014: secure link expires in 7 days, max 3 attempts.
// Status transition: PENDING_DOCUMENTS → PENDING_APPROVAL.
type SecureUploadDocumentRequest struct {
	Token        string  `uri:"token" validate:"required"`
	DocumentType string  `form:"document_type" validate:"required"`
	Description  *string `form:"description,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// CPC Operations Request DTOs
// Phase 3 — CPC-001..006
// ─────────────────────────────────────────────────────────────────────────────

// GetCPCQueueRequest returns the work queue for CPC staff with SLA color indicators.
// SLA status: GREEN (<50% elapsed), AMBER (50-80% elapsed), RED (>80% elapsed / breached).
type GetCPCQueueRequest struct {
	Status       *string `form:"status"`
	RequestType  *string `form:"request_type"`
	SLAStatus    *string `form:"sla_status"`
	AssignedToMe *string `form:"assigned_to"`
	OfficeID     *int64  `form:"office_id"`
	Page         *int    `form:"page"`
	PageSize     *int    `form:"page_size"`
}

// GetCPCQueueStatsRequest returns summary stats for a CPC office queue.
type GetCPCQueueStatsRequest struct {
	OfficeID *int64 `form:"office_id"`
}

// AssignRequestRequest assigns a request to a specific CPC officer.
// BR-NFS-002: CPC assignment based on customer's servicing office.
type AssignRequestRequest struct {
	RequestID  string  `uri:"request_id" validate:"required,uuid"`
	AssignedTo string  `json:"assigned_to" validate:"required"`
	Reason     *string `json:"reason,omitempty"`
}

// CPCRejectRequest rejects an NFS request through the CPC rejection path.
// BR-NFS-012: IN_PROGRESS → REJECTED.
// ERR-NFS-SR-005: rejection_reason is mandatory.
type CPCRejectRequest struct {
	RequestID           string  `uri:"request_id" validate:"required,uuid"`
	RejectionReason     string  `json:"rejection_reason" validate:"required"` // mandatory — ERR-NFS-SR-005
	RejectionReasonCode *string `json:"rejection_reason_code,omitempty"`
	RejectedBy          string  `json:"rejected_by" validate:"required"`
}

// CPCSendBackRequest is an alias for requesting missing documents via CPC.
// BR-NFS-014: 7-day link expiry, max 3 attempts.
// Status: IN_PROGRESS → PENDING_DOCUMENTS.
type CPCSendBackRequest struct {
	RequestID         string   `uri:"request_id" validate:"required,uuid"`
	MissingDocuments  []string `json:"missing_documents" validate:"required,min=1"`
	MessageToCustomer string   `json:"message_to_customer" validate:"required"`
	RequestedBy       string   `json:"requested_by" validate:"required"`
}

// GetSLADashboardRequest returns SLA performance metrics for a given office/period.
type GetSLADashboardRequest struct {
	OfficeID  *int64  `form:"office_id"`
	SLAStatus *string `form:"sla_status"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Lookup & Validation Request DTOs
// Phase 3 — LU-001..008, VA-001..003
// ─────────────────────────────────────────────────────────────────────────────

// ListStatesRequest contains query params for LU-001.
type ListStatesRequest struct {
	ActiveOnly *bool `form:"active_only"` // default: true
}

// ValidatePincodeRequest validates a 6-digit pincode and optionally checks the claimed state.
// VR-NFS-001: pincode must be 6 numeric digits.
// BR-NFS-006: pincode-state mapping validated against India Post master table.
type ValidatePincodeRequest struct {
	Pincode string  `uri:"pincode" validate:"required,len=6,numeric"`
	State   *string `form:"state"`
}

// ListAddressTypesRequest has no fields (static list).
// Returns: PERMANENT, COMMUNICATION, BOTH
type ListAddressTypesRequest struct{}

// ListSalutationsRequest has no fields (static list).
// Returns: {Mr, Mrs, Ms, Shri, Smt, Dr} — VR-NFS-008
type ListSalutationsRequest struct{}

// ListDocumentTypesRequest returns document types for a given NFS request type.
// request_type: ADDRESS_CHANGE or NAME_CHANGE
type ListDocumentTypesRequest struct {
	RequestType string `uri:"request_type" validate:"required,oneof=ADDRESS_CHANGE NAME_CHANGE"`
}

// ListOfficesRequest returns CPC offices filtered by type and circle code.
type ListOfficesRequest struct {
	Type       *string `form:"type"`
	CircleCode *string `form:"circle_code"`
}

// ListChannelsRequest has no fields (static list).
// Returns: Portal, Mobile, Branch, Satellite (VR-NFS-016)
type ListChannelsRequest struct{}

// ListStatusReasonsRequest returns pre-defined reason codes for a given action type.
type ListStatusReasonsRequest struct {
	ActionType *string `form:"action_type"` // REJECT, SEND_BACK, WITHDRAW
}

// ValidateAddressRequest checks address fields for compliance.
// VR-NFS-001: valid Indian pincode.
// VR-NFS-002: state not empty, matches India state list.
// VR-NFS-003: address_line_1 not empty, max 150 chars.
// VR-NFS-004: city not empty, max 100 chars.
// VR-NFS-005: district not empty, max 100 chars.
// BR-NFS-006: pincode-state mismatch → validation error.
type ValidateAddressFieldsRequest struct {
	AddressLine1 string  `json:"address_line1" validate:"required,max=150"` // VR-NFS-003
	AddressLine2 *string `json:"address_line2,omitempty"`
	Village      *string `json:"village,omitempty"`
	Taluka       *string `json:"taluka,omitempty"`
	City         string  `json:"city" validate:"required,max=100"`          // VR-NFS-004
	District     string  `json:"district" validate:"required,max=100"`      // VR-NFS-005
	State        string  `json:"state" validate:"required"`                 // VR-NFS-002
	Pincode      string  `json:"pincode" validate:"required,len=6,numeric"` // VR-NFS-001
}

// ValidateNameFieldsRequest validates name fields for compliance.
// VR-NFS-006: first_name — alphabets and spaces only, max 100 chars.
// VR-NFS-007: last_name — alphabets and spaces only, max 100 chars.
// VR-NFS-008: salutation — {Mr, Mrs, Ms, Shri, Smt, Dr}.
// VR-NFS-014: date_of_birth MUST NOT be present (BR-NFS-010 — immutable).
type ValidateNameFieldsRequest struct {
	Salutation *string `json:"salutation,omitempty" validate:"omitempty,oneof=Mr Mrs Ms Shri Smt Dr"` // VR-NFS-008
	FirstName  *string `json:"first_name,omitempty" validate:"omitempty,max=100"`                     // VR-NFS-006
	MiddleName *string `json:"middle_name,omitempty"`
	LastName   *string `json:"last_name,omitempty" validate:"omitempty,max=100"` // VR-NFS-007
	// NOTE: date_of_birth field intentionally absent — VR-NFS-014 / BR-NFS-010
}

// DuplicateCheckRequest checks for a pending active request.
// VR-NFS-015: only one active request of a given type per customer.
type DuplicateCheckRequest struct {
	CustomerID  int64  `uri:"customer_id" validate:"required,gt=0"`
	RequestType string `uri:"request_type" validate:"required,oneof=ADDRESS_CHANGE NAME_CHANGE"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Status & Tracking Request DTOs
// Phase 3 — ST-001..005
// ─────────────────────────────────────────────────────────────────────────────

// GetRequestDetailRequest contains path + query params for ST-001.
// include_documents: appends document list to response.
// include_audit: appends audit trail to response (for CPC/admin use).
type GetRequestDetailRequest struct {
	RequestID        string `uri:"request_id" validate:"required,uuid"`
	IncludeDocuments *bool  `form:"include_documents"`
	IncludeAudit     *bool  `form:"include_audit"`
}

// GetRequestDetailByTicketRequest contains path + query params for fetching by ticket.
type GetRequestDetailByTicketRequest struct {
	TicketNumber     string `uri:"ticket_number" validate:"required"`
	IncludeDocuments *bool  `form:"include_documents"`
	IncludeAudit     *bool  `form:"include_audit"`
}

// GetRequestLetterByTicketRequest contains path params for fetching letter generation data by ticket.
type GetRequestLetterByTicketRequest struct {
	TicketNumber string `uri:"ticket_number" validate:"required"`
}

// GetTimelineRequest returns audit log history for a request.
// FR-NFS-008: Audit trail.
type GetTimelineRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
}

// GetReceiptRequest returns a PDF receipt for a completed/acknowledged request.
// FR-NFS-004/005: acknowledgment receipt generation.
type GetReceiptRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
}

// ListCustomerRequestsRequest returns paginated list of requests for a customer.
// BATCH: 2-query BATCH — count + paginated rows.
type ListCustomerRequestsRequest struct {
	CustomerID  int64   `uri:"customer_id" validate:"required,gt=0"`
	RequestType *string `form:"request_type"` // ADDRESS_CHANGE | NAME_CHANGE
	Status      *string `form:"status"`
	Page        *int    `form:"page"`
	PageSize    *int    `form:"page_size"`
}

// ListPolicyRequestsRequest returns paginated list of requests for a policy.
// BATCH: 2-query BATCH — count + paginated rows.
type ListPolicyRequestsRequest struct {
	PolicyNumber string  `uri:"policy_number" validate:"required"`
	RequestType  *string `form:"request_type"` // ADDRESS_CHANGE | NAME_CHANGE
	Status       *string `form:"status"`
	Page         *int    `form:"page"`
	PageSize     *int    `form:"page_size"`
}

// GetRequestDocumentsRequest returns documents for a specific request.
type GetRequestDocumentsRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
}

// ListOfficeRequestsRequest returns paginated NFS requests for a servicing
// office, filtered by status (and optionally request_type).
// BATCH: 2-query BATCH — count + paginated rows.
type ListOfficeRequestsRequest struct {
	OfficeID    int64   `uri:"office_id" validate:"required,min=10000000,max=99999999"`
	Status      *string `form:"status" validate:"omitempty"`
	RequestType *string `form:"request_type" validate:"omitempty"`
	Page        *int    `form:"page"`
	PageSize    *int    `form:"page_size"`
}

// ListHOOfficeRequestsRequest returns paginated NFS requests for a Head Office,
// filtered by status (and optionally request_type).
// BATCH: 2-query BATCH — count + paginated rows.
type ListHOOfficeRequestsRequest struct {
	HOOfficeID  int64   `uri:"ho_office_id" validate:"required,min=10000000,max=99999999"`
	Status      *string `form:"status" validate:"omitempty"`
	RequestType *string `form:"request_type" validate:"omitempty"`
	Page        *int    `form:"page"`
	PageSize    *int    `form:"page_size"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Mobile Change Request DTOs
// ─────────────────────────────────────────────────────────────────────────────

// InitiateMobileChangeRequest is the request payload for mobile change initiation.
// WF-NFS-006: OTP-based mobile number change.
type InitiateMobileChangeRequest struct {
	CustomerID      int64   `json:"customer_id" validate:"required,gt=0"`
	PolicyNumber    *string `json:"policy_number,omitempty" validate:"omitempty,min=1,max=30"`
	NewMobileNumber string  `json:"new_mobile_number" validate:"required,len=10,numeric"`
	Channel         string  `json:"channel" validate:"required,oneof=Portal Mobile PostOffice CallCenter AgentPortal IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`
	OfficeID        *int64  `json:"office_id" validate:"omitempty,min=10000000,max=99999999"`

	VerificationMethod string `json:"verification_method" validate:"required,oneof=MOBILE EMAIL"` // NEW

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `json:"created_by,omitempty"`
}

// VerifyMobileOTPRequest is the request payload for mobile change OTP verification.
type VerifyMobileOTPRequest struct {
	RequestID string `uri:"request_id" validate:"required"`
	OTPCode   string `json:"otp_code" validate:"required,len=6,numeric"`
	TxnID     string `json:"txn_id" validate:"required"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Email Change Request DTOs
// ─────────────────────────────────────────────────────────────────────────────

// InitiateEmailChangeRequest is the request payload for email change initiation.
// WF-NFS-007: OTP-based email change.
type InitiateEmailChangeRequest struct {
	CustomerID   int64   `json:"customer_id" validate:"required,gt=0"`
	PolicyNumber *string `json:"policy_number,omitempty" validate:"omitempty,min=1,max=30"`
	NewEmail     string  `json:"new_email" validate:"required,email,max=255"`
	Channel      string  `json:"channel" validate:"required,oneof=Portal Mobile PostOffice CallCenter AgentPortal IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`
	OfficeID     *int64  `json:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`

	VerificationMethod string `json:"verification_method" validate:"required,oneof=MOBILE EMAIL"` // NE

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `json:"created_by,omitempty"`
}

// VerifyEmailOTPRequest is the request payload for email change OTP verification.
type VerifyEmailOTPRequest struct {
	RequestID string `uri:"request_id" validate:"required"`
	OTPCode   string `json:"otp_code" validate:"required,len=6,numeric"`
	TxnID     string `json:"txn_id" validate:"required"`
}

// GetCustomerIDURi is to fetch the customer details using customer id
type GetCustomerIDUri struct {
	CustomerID int64 `uri:"customer_id" validate:"required"`
}

// GetRequestIDURi is to fetch the request details using request id
type GetRequestIDUri struct {
	RequestID string `uri:"request_id" validate:"required"`
}

type ListServiceRequest struct {
	CustomerID   int64  `form:"customer_id"   validate:"required"`
	TicketNumber string `form:"ticket_number" validate:"omitempty"`
	StartDate    string `form:"start_date" validate:"omitempty"`
	EndDate      string `form:"end_date" validate:"omitempty"`
	RequestID    string `form:"request_id" validate:"omitempty"`
	Status       string `form:"status" validate:"omitempty,oneof=CREATED PENDING_DOCUMENTS PENDING_APPROVAL IN_PROGRESS COMPLETED REJECTED WITHDRAWN DOCUMENTS_EXPIRED"`
}

type PolicyIssueAddress struct {
	AddressType string      `json:"address_type"`
	Line1       string      `json:"address_line1"`
	Line2       string      `json:"address_line2"`
	Village     string      `json:"village"`
	Mandal      string      `json:"mandal"`
	City        string      `json:"city"`
	District    string      `json:"district"`
	State       string      `json:"state"`
	Country     string      `json:"country"`
	Pincode     interface{} `json:"pincode"` // Using interface{} to handle both int and string
}

type PolicyIssueBankAccount struct {
	AccountNumberMasked    string `json:"account_number_masked"`
	AccountNumber          string `json:"account_number"` // May be empty
	AccountNumberEncrypted string `json:"account_number_encrypted,omitempty"`
	IFSCCode               string `json:"ifsc_code"`
	BankName               string `json:"bank_name"`
	BranchName             string `json:"branch_name"`
	AccountType            string `json:"account_type"`
	Purpose                string `json:"purpose"`
	IsPrimary              bool   `json:"is_primary"`
}

type PolicyIssueEmployment struct {
	Occupation          string  `json:"occupation"`
	PAODDOCode          string  `json:"pao_ddo_code"`
	Organization        string  `json:"organization"`
	Designation         string  `json:"designation"`
	SuperiorDesignation string  `json:"superior_designation"`
	AnnualIncome        float64 `json:"annual_income"`
	Qualification       string  `json:"qualification"`
}

// PolicyCustomerMappingItem represents a single policy-customer mapping in a batch.
type PolicyCustomerMappingItem struct {
	PolicyNumber     string                   `json:"policy_number" validate:"required,min=1,max=30"`
	CustomerID       int64                    `json:"customer_id" validate:"required,gt=0"`
	IsActive         *bool                    `json:"is_active,omitempty"`
	ProductType      string                   `json:"product_type,omitempty"`
	ProductName      string                   `json:"product_name,omitempty"`
	SumAssured       float64                  `json:"sum_assured,omitempty"`
	Premium          float64                  `json:"premium,omitempty"`
	PolicyStatus     string                   `json:"policy_status,omitempty"`
	ProductCategory  string                   `json:"product_category,omitempty"`
	MaturityDate     *string                  `json:"maturity_date,omitempty"`
	PaymentMode      *string                  `json:"payment_mode,omitempty"`
	PaymentFrequency *string                  `json:"payment_frequency,omitempty"`
	Addresses        []PolicyIssueAddress     `json:"addresses,omitempty"`
	BankAccounts     []PolicyIssueBankAccount `json:"bank_accounts,omitempty"`
	Employment       *PolicyIssueEmployment   `json:"employment,omitempty"`
}

// RegisterPolicyCustomerMappingRequest is called by Policy Management after a
// policy number is issued for a customer.
type RegisterPolicyCustomerMappingRequest struct {
	Mappings PolicyCustomerMappingItem `json:"mappings" validate:"required,min=1,dive"`
}

type GetPolicyCustomerMapping struct {
	CustomerID int64 `uri:"customer_id" validate:"required,gt=0"`
}

type GetCustomerByPolicyNumber struct {
	PolicyNumber string `uri:"policy_number" validate:"required"`
}

// handler/policy_mapping.go (or wherever your request types live)

type DedupByNameAndDOBRequest struct {
	FirstName string `json:"first_name" validate:"required"`
	LastName  string `json:"last_name,omitempty"`
	DOB       string `json:"dob" validate:"required"` // format YYYY-MM-DD
}

type GetPolicyCustomerMappingWithDetails struct {
	CustomerID int64 `uri:"customer_id" validate:"required"`
}

// GetCustomerProfile is the URI request for the customer profile summary API.
type GetCustomerProfile struct {
	CustomerID int64 `uri:"customer_id" validate:"required,gt=0"`
}

// GetMyPoliciesRequest is the URI request for the "Get My Policies" aggregator.
// The customer's active policy numbers are read from policy_customer_mapping and
// each policy's live details (premium, paid_to_date, status) are fetched from
// the Policy Management service to compute premium arrears server-side.
type GetMyPoliciesRequest struct {
	CustomerID int64 `uri:"customer_id" validate:"required,gt=0"`
}

// GetPolicySummaryByPolicyNumberRequest is the URI request for policy summary by policy number.
type GetPolicySummaryByPolicyNumberRequest struct {
	PolicyNumber string `uri:"policy_number" validate:"required"`
}

type PolicyCustomerMappingFullItem struct {
	PolicyNumber     string  `json:"policy_number" validate:"required"`
	CustomerID       int64   `json:"customer_id" validate:"required"`
	IsActive         bool    `json:"is_active,omitempty"`
	ProductType      string  `json:"product_type,omitempty"`
	ProductName      string  `json:"product_name,omitempty"`
	SumAssured       float64 `json:"sum_assured" validate:"required"`
	Premium          float64 `json:"premium" validate:"required"`
	PolicyStatus     string  `json:"policy_status,omitempty"`
	MaturityDate     string  `json:"maturity_date" validate:"required"`
	OldCustomerID    int64   `json:"old_customer_id,omitempty"`
	PaymentMode      string  `json:"payment_mode,omitempty"`
	PaymentFrequency string  `json:"payment_frequency,omitempty"`
	Signal           string  `json:"signal"`
}

// CreateCustomerIdentityRequest is the /customer/create payload.
//
// Source records the channel the eKYC was performed through and is mandatory
// whenever Ekyc is true. EAADHAR is the Aadhaar OTP flow via the UIDAI vault
// and always carries a ReferenceKey; DIGILOCKER is the DigiLocker e-Aadhaar
// pull, whose response has no reference key at all, so ReferenceKey is empty
// on that path. See core/constants.EKYCSource* and validateEKYCSourceFields.
type CreateCustomerIdentityRequest struct {
	IdempotencyKey string                  `json:"idempotency_key" validate:"required"`
	ProductType    string                  `json:"product_type" validate:"required,oneof=PLI RPLI"`
	Identity       CustomerIdentity        `json:"identity" validate:"required"`
	Documents      *CustomerDocument       `json:"documents,omitempty"`
	Addresses      []AddressRequest        `json:"addresses" validate:"required"`
	Contacts       []ContactRequest        `json:"contacts" validate:"required"`
	Consents       []ConsentInput          `json:"consents,omitempty" validate:"omitempty,dive"`
	Channel        string                  `json:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`
	ReferenceKey   string                  `json:"reference_key,omitempty"`
	Ekyc           *bool                   `json:"ekyc"`
	Source         string                  `json:"source,omitempty" validate:"omitempty,oneof=DIGILOCKER EAADHAR"`
	CustomerID     *int64                  `json:"customer_id,omitempty"`
	File           []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType   string                  `json:"document_type,omitempty" form:"document_type" validate:"omitempty"`
	// FileBase64 lets a single JSON request carry the document inline (base64),
	// so customer create + ECMS upload happen in one call. FileName is optional.
	FileBase64 string `json:"file_base64,omitempty"`
	FileName   string `json:"file_name,omitempty"`
	// PhotoBase64 carries the customer's photo inline (base64 JPEG), pushed to
	// ECMS as a dedicated PHOTO document alongside customer creation. Populated
	// from the Aadhaar eKYC verify response's photo field when Ekyc is true, or
	// from a manual upload when Ekyc is false/skipped. Independent of
	// File/FileBase64, which carry generic proof documents.
	PhotoBase64 string `json:"photo_base64" validate:"required"`
	AuditFields
}

// CreateCustomerWithDocumentRequest is the multipart/form-data entry point for
// creating a customer together with a document in a single call. The framework
// only form-binds flat structs (no nested objects), so the full create payload
// is carried as a JSON string in `data` and decoded by the handler, while the
// document arrives in `file`.
type CreateCustomerWithDocumentRequest struct {
	Data string                  `form:"data" json:"-"`
	File []*multipart.FileHeader `form:"file" json:"-"`

	// CreatedBy is the acting user id, compared against the authenticated token (security rollout, 2026-11).
	CreatedBy string `json:"created_by,omitempty" form:"created_by"`
}

type AuditFields struct {
	CreatedBy  *int64 `json:"created_by,omitempty"`
	UpdatedBy  *int64 `json:"updated_by,omitempty"`
	ApprovedBy *int64 `json:"approved_by,omitempty"`
}

type CreateCustomerContact struct {
	CustomerID   int64  `json:"customer_id" validate:"required"`
	ContactType  string `json:"contact_type" validate:"required,oneof=MOBILE EMAIL LANDLINE ALTERNATE_MOBILE WORK_EMAIL"`
	ContactValue string `json:"contact_value" validate:"required,min=1,max=100"`
	IsPrimary    bool   `json:"is_primary" validate:"required"`
}

type CustomerIdentity struct {
	Salutation          string `json:"salutation,omitempty" validate:"omitempty,oneof=MR MRS MS DR"`
	FirstName           string `json:"first_name" validate:"required,min=1,max=100"`
	MiddleName          string `json:"middle_name,omitempty" validate:"omitempty,max=100"`
	LastName            string `json:"last_name,omitempty" validate:"omitempty,max=100"`
	DOB                 string `json:"date_of_birth" validate:"required,datetime=2006-01-02"`
	Gender              string `json:"gender" validate:"required,oneof=MALE FEMALE OTHER"`
	Nationality         string `json:"nationality,omitempty" validate:"omitempty,min=2,max=50"`
	MaritalStatus       string `json:"marital_status,omitempty" validate:"omitempty,oneof=SINGLE MARRIED DIVORCED WIDOWED"`
	FatherName          string `json:"father_name,omitempty" validate:"omitempty,max=200"`
	HusbandName         string `json:"husband_name,omitempty" validate:"omitempty,max=200"`
	InsuredProposerSame bool   `json:"is_insured_proposer_same" validate:"required"`
}

type CustomerDocument struct {
	AadhaarHash   string `json:"aadhaar_hash,omitempty" validate:"omitempty,len=64"`
	PANHash       string `json:"pan_hash,omitempty" validate:"omitempty,len=64"`
	AadhaarMasked string `json:"aadhaar_masked,omitempty" validate:"omitempty,len=12"`
	PANNumber     string `json:"pan_number,omitempty" validate:"omitempty,len=10"`
	Aadhaar       string `json:"aadhaar,omitempty" validate:"omitempty,len=12"`
	PAN           string `json:"pan,omitempty" validate:"omitempty,len=10"`
}

type CustomerAddress struct {
	AddressType  string `json:"address_type" validate:"required,oneof=COMMUNICATION PERMANENT EMPLOYER"`
	Line1        string `json:"address_line1" validate:"required,min=1,max=200"`
	Line2        string `json:"address_line2,omitempty" validate:"omitempty,max=200"`
	Village      string `json:"village,omitempty" validate:"omitempty,max=100"`
	Mandal       string `json:"mandal,omitempty" validate:"omitempty,max=100"`
	City         string `json:"city" validate:"required,min=1,max=100"`
	District     string `json:"district" validate:"required,min=1,max=100"`
	State        string `json:"state" validate:"required,min=1,max=50"`
	Country      string `json:"country" validate:"required,min=2,max=50"`
	PinCode      string `json:"pincode" validate:"required,len=6"`
	VersionID    int    `json:"version_id,omitempty"`
	ChangeReason string `json:"change_reason,omitempty" validate:"omitempty,max=500"`
}

type CustomerContact struct {
	ContactType  string `json:"contact_type" validate:"required,oneof=MOBILE EMAIL LANDLINE ALTERNATE_MOBILE WORK_EMAIL"`
	ContactValue string `json:"contact_value" validate:"required,min=1,max=100"`
	IsPrimary    bool   `json:"is_primary" validate:"required"`
}

type PreferenceInput struct {
	Key   string `json:"key" validate:"required,min=1,max=50"`
	Value string `json:"value" validate:"required,min=1,max=200"`
}

// CreateCustomerFullRequest - comprehensive customer creation with all details.
//
// Ekyc/Source/ReferenceKey follow the same contract as
// CreateCustomerIdentityRequest: ReferenceKey exists only on the EAADHAR path,
// so it cannot be unconditionally required here.
type CreateCustomerFullRequest struct {
	ProductType  string                  `json:"product_type" validate:"required"`
	Identity     CustomerIdentityRequest `json:"identity"     validate:"required"`
	Documents    *DocumentRefsRequest    `json:"documents,omitempty"`
	Contacts     []ContactRequest        `json:"contacts,omitempty"     validate:"dive"`
	Addresses    []AddressRequest        `json:"addresses,omitempty"    validate:"dive"`
	Employment   *EmploymentRequest      `json:"employment,omitempty"`
	ReferenceKey string                  `json:"reference_key,omitempty"`
	Ekyc         bool                    `json:"ekyc"`
	Source       string                  `json:"source,omitempty" validate:"omitempty,oneof=DIGILOCKER EAADHAR"`
	CustomerID   *int64                  `json:"customer_id,omitempty"`
	AuditFields
}

type CustomerIdentityRequest struct {
	Salutation    string `json:"salutation,omitempty"`
	FirstName     string `json:"first_name"      validate:"required"`
	MiddleName    string `json:"middle_name,omitempty"`
	LastName      string `json:"last_name,omitempty"`
	DOB           string `json:"dob"             validate:"required"`
	Gender        string `json:"gender"          validate:"required"`
	Nationality   string `json:"nationality,omitempty"`
	MaritalStatus string `json:"marital_status,omitempty"`
	FatherName    string `json:"father_name,omitempty"`
	HusbandName   string `json:"husband_name,omitempty"`
}

type DocumentRefsRequest struct {
	Aadhaar        string `json:"aadhaar,omitempty"`
	AadhaarHash    string `json:"aadhaar_hash,omitempty"`
	AadhaarMasked  string `json:"aadhaar_masked,omitempty"`
	PAN            string `json:"pan,omitempty"`
	PANHash        string `json:"pan_hash,omitempty"`
	PANMasked      string `json:"pan_masked,omitempty"`
	Passport       string `json:"passport,omitempty"`
	PassportHash   string `json:"passport_hash,omitempty"`
	PassportMasked string `json:"passport_masked,omitempty"`
	ReferenceKey   string `json:"reference_key,omitempty"`
	Ekyc           bool   `json:"ekyc"`
}

type ContactRequest struct {
	ContactType  string `json:"contact_type"   validate:"required,oneof=MOBILE EMAIL"`
	ContactValue string `json:"contact_value"  validate:"required"`
	IsPrimary    bool   `json:"is_primary"`
}

type AddressRequest struct {
	AddressType  string `json:"address_type" validate:"required,oneof=PERMANENT COMMUNICATION OFFICE"`
	AddressLine1 string `json:"address_line1" validate:"required"`
	AddressLine2 string `json:"address_line2,omitempty"`
	Village      string `json:"village,omitempty"`
	Mandal       string `json:"mandal,omitempty"`
	District     string `json:"district,omitempty"`
	City         string `json:"city,omitempty"`
	State        string `json:"state,omitempty"`
	Pincode      string `json:"pincode" validate:"required,len=6"`
	Country      string `json:"country,omitempty"`
}

type EmploymentRequest struct {
	Occupation          string  `json:"occupation" validate:"required"`
	PAODDOCode          string  `json:"pao_ddo_code,omitempty"`
	Organization        string  `json:"organization,omitempty"`
	Designation         string  `json:"designation,omitempty"`
	DateOfEntry         string  `json:"date_of_entry,omitempty"`
	SuperiorDesignation string  `json:"superior_designation,omitempty"`
	MonthlyIncome       float64 `json:"monthly_income,omitempty"`
	Qualification       string  `json:"qualification,omitempty"`
}

// ═════════════════════════════════════════════════════════════════
// Document upload primitive (used inside KYC payload)
// ═════════════════════════════════════════════════════════════════

type DocumentUpload struct {
	DocumentType string `json:"document_type" validate:"required"`
	FileName     string `json:"file_name" validate:"required,max=255"`
	MimeType     string `json:"mime_type" validate:"required,oneof=image/jpeg image/png application/pdf"`
	FileBase64   string `json:"file_base64" validate:"required"`
}

type KYCInput struct {
	IDProof      DocumentUpload `json:"id_proof" validate:"required"`
	AddressProof DocumentUpload `json:"address_proof" validate:"required"`
}

// ═════════════════════════════════════════════════════════════════
// Customer identity (nested in CustomerCreateRequest)
// ═════════════════════════════════════════════════════════════════

type CustomerIdentityInput struct {
	FirstName             string `json:"first_name" validate:"required,min=1,max=100"`
	MiddleName            string `json:"middle_name,omitempty" validate:"omitempty,max=100"`
	LastName              string `json:"last_name,omitempty" validate:"omitempty,max=100"`
	DOB                   string `json:"date_of_birth" validate:"required,datetime=2006-01-02"`
	Gender                string `json:"gender" validate:"required,oneof=MALE FEMALE OTHER"`
	Nationality           string `json:"nationality,omitempty" validate:"omitempty,min=2,max=50"`
	MaritalStatus         string `json:"marital_status,omitempty" validate:"omitempty,oneof=SINGLE MARRIED DIVORCED WIDOWED"`
	Salutation            string `json:"salutation,omitempty" validate:"omitempty,oneof=MR MRS MS DR"`
	FatherName            string `json:"father_name,omitempty" validate:"omitempty,max=200"`
	HusbandName           string `json:"husband_name,omitempty" validate:"omitempty,max=200"`
	EIAID                 string `json:"eia_id,omitempty" validate:"omitempty,min=1,max=50"`
	CKYCNumber            string `json:"ckyc_number,omitempty" validate:"omitempty,min=1,max=50"`
	GCIFId                string `json:"gcif_id,omitempty" validate:"omitempty,min=1,max=50"`
	IsInsuredProposerSame bool   `json:"is_insured_proposer_same" validate:"required"`
}

type DocumentRefsInput struct {
	AadhaarHash   string `json:"aadhaar_hash,omitempty" validate:"omitempty,len=64"`
	PANHash       string `json:"pan_hash,omitempty" validate:"omitempty,len=64"`
	AadhaarMasked string `json:"aadhaar_masked,omitempty" validate:"omitempty,len=12"`
	PANNumber     string `json:"pan_number,omitempty" validate:"omitempty,len=10"`
	Aadhaar       string `json:"aadhaar,omitempty" validate:"omitempty,len=12"`
	PAN           string `json:"pan,omitempty" validate:"omitempty,len=10"`
}

type AddressInput struct {
	AddressType  string `json:"address_type" validate:"required,oneof=COMMUNICATION PERMANENT EMPLOYER"`
	Line1        string `json:"address_line1" validate:"required,min=1,max=200"`
	Line2        string `json:"address_line2,omitempty" validate:"omitempty,max=200"`
	Village      string `json:"village,omitempty" validate:"omitempty,max=100"`
	Mandal       string `json:"mandal,omitempty" validate:"omitempty,max=100"`
	City         string `json:"city" validate:"required,min=1,max=100"`
	District     string `json:"district" validate:"required,min=1,max=100"`
	State        string `json:"state" validate:"required,min=1,max=50"`
	Country      string `json:"country" validate:"required,min=2,max=50"`
	PinCode      string `json:"pincode" validate:"required,len=6"`
	ChangeReason string `json:"change_reason,omitempty" validate:"omitempty,max=500"`
}

type ContactInput struct {
	ContactType  string `json:"contact_type" validate:"required,oneof=MOBILE EMAIL LANDLINE ALTERNATE_MOBILE WORK_EMAIL"`
	ContactValue string `json:"contact_value" validate:"required,min=1,max=100"`
	IsPrimary    bool   `json:"is_primary"`
}

// ConsentInput captures a single consent given (or refused) at onboarding.
// A DATA_PROCESSING consent with Granted=true is mandatory to onboard.
type ConsentInput struct {
	ConsentType string `json:"consent_type" validate:"required,oneof=DATA_PROCESSING KYC_AADHAAR COMM_MARKETING"`
	Granted     bool   `json:"granted"`
	// NoticeVersion is stamped server-side from the active consent_notice; any
	// client-supplied value is overwritten and can be omitted.
	NoticeVersion string `json:"notice_version,omitempty" validate:"omitempty,max=20"`
	Purpose       string `json:"purpose,omitempty" validate:"omitempty,max=500"`
	CapturedBy    string `json:"captured_by,omitempty" validate:"omitempty,max=100"`
}

// ═════════════════════════════════════════════════════════════════
// Top-level customer create request
// ═════════════════════════════════════════════════════════════════

type CreateCustomerRequest struct {
	IdempotencyKey string                `json:"idempotency_key" validate:"required,min=1,max=100"`
	ProductType    string                `json:"product_type" validate:"required,oneof=PLI RPLI"`
	Identity       CustomerIdentityInput `json:"identity" validate:"required"`
	Documents      *DocumentRefsInput    `json:"documents,omitempty"`
	KYC            KYCInput              `json:"kyc" validate:"required"`
	Addresses      []AddressInput        `json:"addresses" validate:"required,min=1,dive"`
	Contacts       []ContactInput        `json:"contacts" validate:"required,min=1,dive"`
}

// ═════════════════════════════════════════════════════════════════
// CPC workflow status poll
// ═════════════════════════════════════════════════════════════════

type WorkflowStatusUri struct {
	WorkflowID string `uri:"workflow_id" validate:"required"`
}

// ═════════════════════════════════════════════════════════════════
// CPC application — list, fetch, approve, reject
// ═════════════════════════════════════════════════════════════════

type ListCPCApplicationsParams struct {
	port.MetadataRequest
	Status string `form:"status" validate:"omitempty,oneof=PENDING_REVIEW APPROVED REJECTED EXPIRED CANCELLED"`
}

type CPCApplicationIDUri struct {
	ID int64 `uri:"id" validate:"required"`
}

type ApproveCPCApplicationRequest struct {
	ID          int64  `uri:"id" validate:"required"`
	ReviewedBy  int64  `json:"reviewed_by" validate:"required"`
	ReviewNotes string `json:"review_notes,omitempty" validate:"omitempty,max=1000"`
}

type RejectCPCApplicationRequest struct {
	ID              int64  `uri:"id" validate:"required"`
	ReviewedBy      int64  `json:"reviewed_by" validate:"required"`
	RejectionReason string `json:"rejection_reason" validate:"required,max=500"`
	ReviewNotes     string `json:"review_notes,omitempty" validate:"omitempty,max=1000"`
}

// ═════════════════════════════════════════════════════════════════
// Aadhaar OTP Generation — wrapper over UIDAI AUA/KUA otp-gen
// Upstream: POST {aadhaar.baseurl}/otp-gen
// ═════════════════════════════════════════════════════════════════

// GenerateAadhaarOTPRequest is the request payload for the Aadhaar OTP-gen wrapper.
// It mirrors the upstream {"uidType":"uid","uid":"<12-digit>"} contract.
type GenerateAadhaarOTPRequest struct {
	// UID is the 12-digit Aadhaar number (or VID when UIDType is "vid").
	UID string `json:"uid" validate:"required,numeric,min=12,max=16"`
	// UIDType selects the identifier type; defaults to "uid" when empty.
	UIDType string `json:"uidType,omitempty" validate:"omitempty,oneof=uid vid UID VID"`
	UserID  int64  `json:"user_id,omitempty"`
}

// VerifyAadhaarOTPKYCRequest is the request payload for the Aadhaar otp-kyc wrapper.
// It mirrors the upstream contract: uid + otp + txn (+ consent) -> eKYC payload.
type VerifyAadhaarOTPKYCRequest struct {
	// UID is the 12-digit Aadhaar number (or VID when UIDType is "vid").
	UID string `json:"uid" validate:"required,numeric,min=12,max=16"`
	// UIDType selects the identifier type; defaults to "uid" when empty.
	UIDType string `json:"uidType,omitempty" validate:"omitempty,oneof=uid vid UID VID"`
	// OTP is the 6-digit one-time password delivered to the registered mobile/email.
	OTP string `json:"otp" validate:"required,len=6,numeric"`
	// Txn is the transaction id returned by the otp-gen step.
	Txn string `json:"txn" validate:"required"`
	// Consent records the customer's explicit consent; must be true to proceed.
	Consent *bool `json:"consent,omitempty"`
	// ConsentText overrides the default consent text recorded with UIDAI (optional).
	ConsentText string `json:"consentText,omitempty" validate:"omitempty,max=1000"`
	UserID      int64  `json:"user_id,omitempty"`
}

//ecms upload

// type DocumentStoreUploadRequest struct {
// 	ObjectID         int64                 `form:"object_id" json:"object_id" validate:"required"`
// 	TransactionID    string                `form:"transaction_id" json:"transaction_id" validate:"required"`
// 	ServiceName      string                `form:"service_name" json:"service_name" validate:"required"`
// 	DocumentType     domain.DocumentType   `form:"document_type" json:"document_type,omitempty" validate:"required"`
// 	DocumentCategory string                `form:"document_category" json:"document_category,omitempty" validate:"required"`
// 	OwnerID          int64                 `form:"owner_id" json:"owner_id" validate:"required"`
// 	File             *multipart.FileHeader `form:"file" json:"-" validate:"required"`
// }

type DocumentStoreUploadRequest struct {
	FolderPath       string                  `form:"folder_path" json:"folder_path,omitempty"`
	CustomerID       int64                   `form:"customer_id" validate:"required"`
	Files            []*multipart.FileHeader `form:"file" json:"-"`
	ModuleName       string                  `form:"module_name" json:"module_name,omitempty" validate:"required"`
	RequestID        string                  `form:"request_id,omitempty" json:"request_id,omitempty"`
	DocumentType     string                  `form:"document_type" json:"document_type,omitempty" validate:"required"`
	DocumentCategory string                  `form:"document_category" json:"document_category,omitempty" validate:"required"`
	Remarks          string                  `form:"remarks,omitempty" json:"remarks,omitempty"`
	UploadedBy       int64                   `form:"uploaded_by" json:"uploaded_by,omitempty" validate:"required"`
}

type DocumentStoreDownloadRequest struct {
	FolderPath         string                     `json:"folder_path,omitempty" form:"folder_path"`
	FileName           string                     `json:"file_name,omitempty" form:"file_name"`
	DocumentID         string                     `json:"document_id,omitempty" form:"document_id"`
	ModuleName         string                     `json:"module_name" form:"module_name" validate:"omitempty"`
	RequestID          string                     `json:"request_id" form:"request_id" validate:"required"`
	CustomerID         int64                      `json:"customer_id,omitempty" form:"customer_id" validate:"omutempty"`
	DocumentType       string                     `json:"document_type,omitempty" form:"document_type"`
	DocumentCategory   string                     `json:"document_category,omitempty" form:"document_category"`
	DocCategoryIndexID int32                      `json:"doc_category_index_id,omitempty" form:"doc_category_index_id"`
	ObjectPath         string                     `json:"object_path,omitempty" form:"object_path"`
	Files              []MinioDownloadFileRequest `json:"files,omitempty" form:"files"`
	UserID             int64                      `json:"user_id,omitempty" form:"user_id"`
}

type MinioDownloadFileRequest struct {
	FolderPath         string `json:"folder_path,omitempty"`
	FileName           string `json:"file_name,omitempty"`
	DocumentID         string `json:"document_id,omitempty"`
	ModuleName         string `json:"module_name" validate:"required"`
	RequestID          string `json:"request_id,omitempty"`
	CustomerID         int64  `json:"customer_id,omitempty"`
	DocumentType       string `json:"document_type,omitempty"`
	DocumentCategory   string `json:"document_category,omitempty"`
	DocCategoryIndexID int32  `json:"doc_category_index_id,omitempty"`
	ObjectPath         string `json:"object_path,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Customer ID (CID) Merge / Unmerge Request DTOs
// FR-CIDM-001..007. Ticket prefixes PSMCI (merge), PSUMCI (unmerge).
// ─────────────────────────────────────────────────────────────────────────────

// InitiateCidMergeRequest is the body for POST /nfs/cid-merge/initiate.
// BR-CIDM-001: primary CID must be an insured customer.
// Channel PORTAL/WEBSITE/AA → Aadhaar OTP path; IMSCPC/IMS/CP/AP/DAK_SEWA → manual maker-checker.
type InitiateCidMergeRequest struct {
	CustomerID                 int64              `form:"customer_id,omitempty" json:"customer_id,omitempty"`
	PrimaryCustomerID          int64              `form:"primary_customer_id" json:"primary_customer_id" validate:"required,gt=0"`
	Channel                    string             `form:"channel" json:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`
	AuthMethod                 string             `form:"auth_method" json:"auth_method" validate:"required,oneof=AADHAAR MANUAL"`
	ProductType                *string            `form:"product_type,omitempty" json:"product_type,omitempty" validate:"omitempty,max=20"`
	PrimaryPolicyNumber        *string            `form:"primary_policy_number,omitempty" json:"primary_policy_number,omitempty" validate:"omitempty,max=30"`
	Items                      []MergeItemPayload `json:"items,omitempty"`
	ItemsRaw                   string             `form:"items,omitempty" json:"-"`
	JointLifeInsured           *string            `form:"joint_life_insured,omitempty" json:"joint_life_insured,omitempty" validate:"omitempty,oneof=INSURED_1 INSURED_2"`
	AttributeOverrideConfirmed bool               `form:"attribute_override_confirmed,omitempty" json:"attribute_override_confirmed,omitempty"`
	OfficeID                   *int64             `form:"office_id,omitempty" json:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`
	InitiatedBy                int64              `form:"initiated_by,omitempty" json:"initiated_by,omitempty" validate:"omitempty,gt=0"`

	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty"`
}

// SearchMergeCandidatesRequest is the query for GET /nfs/cid-merge/candidates.
// BR-CIDM-015 scoring — Aadhaar 40 / PAN 35 / name 15 / DOB 10.
type SearchMergeCandidatesRequest struct {
	PrimaryCustomerID int64   `form:"primary_customer_id" validate:"required,gt=0"`
	Query             *string `form:"query" validate:"omitempty,max=100"`
	By                *string `form:"by" validate:"omitempty,oneof=AADHAAR PAN POLICY NAME CID"`
}

// MergeItemPayload represents a single secondary CID to merge.
type MergeItemPayload struct {
	SecondaryCustomerID int64   `json:"secondary_customer_id" validate:"required,gt=0"`
	MatchedCriteria     *string `json:"matched_criteria,omitempty" validate:"omitempty,max=200"`
	MatchScore          *int    `json:"match_score,omitempty" validate:"omitempty,min=0,max=100"`
}

// AddMergeItemRequest is the body for POST /nfs/cid-merge/{request_id}/items.
type AddMergeItemRequest struct {
	RequestID string             `uri:"request_id" validate:"required,uuid"`
	Items     []MergeItemPayload `json:"items" validate:"required,min=1"`
}

// RemoveMergeItemRequest is the path for DELETE /nfs/cid-merge/{request_id}/items/{item_id}.
type RemoveMergeItemRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
	ItemID    string `uri:"item_id" validate:"required,uuid"`
}

// CidVerifyOTPRequest is the body for the merge/unmerge verify-otp endpoints.
type CidVerifyOTPRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
	OTPRef    string `json:"otp_ref" validate:"omitempty,max=100"`
	OTP       string `json:"otp" validate:"required,len=6,numeric"`

	// UpdatedBy is optional; honoured only when the request's channel is IMS
	// (the IMS user acting). Otherwise — CP and every other channel — the
	// customer id is recorded. Written to service_request.updated_by.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// SubmitMergeRequest is the path for POST /nfs/cid-merge/{request_id}/submit.
type SubmitMergeRequest struct {
	RequestID    string                  `uri:"request_id" validate:"required,uuid"`
	SubmittedBy  int64                   `form:"submitted_by,omitempty" validate:"omitempty,gt=0"`
	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType []string                `form:"document_type" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty"`
	Declaration  bool                    `form:"declaration" validate:"required"`
}

// CidDecisionRequest is the body for the merge/unmerge approve endpoints.
type CidDecisionRequest struct {
	RequestID  string  `uri:"request_id" validate:"required,uuid"`
	Decision   string  `json:"decision" validate:"required,oneof=APPROVE REJECT REDIRECT SEND_BACK"`
	Remarks    *string `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	Rationale  *string `json:"rationale,omitempty" validate:"omitempty,max=1000"`
	ApprovedBy int64   `json:"approved_by,omitempty" validate:"omitempty,gt=0"`
	// MissingDocuments is required for SEND_BACK / REDIRECT (missing-documents
	// send-back, migration 053).
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// QCReviewCidRequest is the body for the CID merge/unmerge QC review endpoint
// (POST /nfs/cid/{request_id}/qc-review). It signals the running CID workflow with
// the qc_decision signal. FORWARD advances the request to PENDING_APPROVAL;
// SEND_BACK returns it to PENDING_DOCUMENTS (missing_documents is then required).
// FR-CIDM-002/003/007/013, BR-CIDM-004/011.
type QCReviewCidRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,uuid"`
	Decision         string   `json:"decision" validate:"required,oneof=FORWARD SEND_BACK"`
	ReviewedBy       int64    `json:"reviewed_by" validate:"required,gt=0"`
	Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

type UnmergeItemPayload struct {
	OriginalMergeRequestID string `json:"original_merge_request_id" validate:"required,uuid"`
	SecondaryCID           int64  `json:"secondary_cid" validate:"required,gt=0"`
}

// InitiateCidUnmergeRequest is the body for POST /nfs/cid-unmerge/initiate.
// FR-CIDM-005. Reason captured here.
type InitiateCidUnmergeRequest struct {
	PrimaryCustomerID   int64                `form:"primary_customer_id" json:"primary_customer_id" validate:"required,gt=0"`
	Channel             string               `form:"channel" json:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA PORTAL"`
	AuthMethod          string               `form:"auth_method" json:"auth_method" validate:"required,oneof=AADHAAR MANUAL"`
	PrimaryPolicyNumber *string              `form:"primary_policy_number,omitempty" json:"primary_policy_number,omitempty" validate:"omitempty,max=30"`
	MergedList          []UnmergeItemPayload `json:"merged_list"`
	MergedListRaw       string               `form:"merged_list,omitempty" json:"-"`
	ReasonCode          string               `form:"reason_code" json:"reason_code" validate:"required,oneof=DATA_ENTRY_ERROR WRONG_MERGE CUSTOMER_REQUEST OTHER"`
	ReasonText          *string              `form:"reason_text,omitempty" json:"reason_text,omitempty" validate:"omitempty,max=1000"`
	OfficeID            *int64               `form:"office_id,omitempty" json:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`
	InitiatedBy         int64                `form:"initiated_by,omitempty" json:"initiated_by,omitempty" validate:"omitempty,gt=0"`

	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty"`
}

// UnmergeDataEntryRequest is the multipart payload for the customer-unmerge
// data-entry step.
type UnmergeDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID               int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File                   []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType           string                  `form:"document_type" validate:"required"`
	UploadedBy             string                  `form:"uploaded_by" validate:"required"`
	NewPrimaryPolicyNumber *string                 `form:"new_primary_policy_number,omitempty"`
	NewReasonCode          *string                 `form:"new_reason_code,omitempty" validate:"omitempty,oneof=DATA_ENTRY_ERROR WRONG_MERGE CUSTOMER_REQUEST OTHER"`
	NewReasonText          *string                 `form:"new_reason_text,omitempty" validate:"omitempty,max=1000"`
	NewMergedList          []UnmergeItemPayload    `json:"new_merged_list,omitempty"`
	NewMergedListRaw       string                  `form:"new_merged_list,omitempty" json:"-"`
	Description            *string                 `form:"description,omitempty"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// EvaluateUnmergeEligibilityRequest is the path for POST /nfs/cid-unmerge/{request_id}/eligibility.
type EvaluateUnmergeEligibilityRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
	UserID    int64  `json:"user_id,omitempty" form:"user_id,omitempty"`
}

// SubmitUnmergeRequest is the body for POST /nfs/cid-unmerge/{request_id}/submit.
type SubmitUnmergeRequest struct {
	RequestID    string                  `uri:"request_id" validate:"required,uuid"`
	ReasonCode   *string                 `form:"reason_code,omitempty" validate:"omitempty,oneof=DATA_ENTRY_ERROR WRONG_MERGE CUSTOMER_REQUEST OTHER"`
	ReasonText   *string                 `form:"reason_text,omitempty" validate:"omitempty,max=1000"`
	SubmittedBy  int64                   `form:"submitted_by,omitempty" validate:"omitempty,gt=0"`
	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType []string                `form:"document_type" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty"`
	Declaration  bool                    `form:"declaration" validate:"required"`
}

// MyCidsRequest is the query for GET /portal/cid/my-cids.
// BR-CIDM-017 / FR-CIDM-010/012: the customer id is resolved from the
// authenticated portal session (X-Customer-Id header) and must never be trusted
// from the query string. The optional form field is retained only as a
// development fallback when no authenticated customer is present.
type MyCidsRequest struct {
	CustomerID int64 `form:"customer_id" validate:"omitempty,gt=0"`
}

// GetMergedListRequest is the request for GET merged list endpoints.
type GetMergedListRequest struct {
	CustomerID        int64 `uri:"customer_id" form:"customer_id" validate:"omitempty,gt=0"`
	PrimaryCustomerID int64 `form:"primary_customer_id" validate:"omitempty,gt=0"`
}

// GetCustomerIDURi is to fetch the customer details using customer id
type RequestCustomerSearchOTPRequest struct {
	MobileNumber string `json:"mobile_number" validate:"required,len=10,numeric"`
	UserID       int64  `json:"user_id,omitempty"`
}

type VerifyCustomerSearchOTPRequest struct {
	RequestID   string `json:"request_id" validate:"required,uuid4"`
	OTP         string `json:"otp" validate:"required,len=6,numeric"`
	RequestType string `json:"request_type" validate:"required"`
	UserID      int64  `json:"user_id,omitempty"`
}

// GenericSendOTPRequest is the request payload for generic OTP sending by mobile number.
type GenericSendOTPRequest struct {
	MobileNumber string `json:"mobile_number" validate:"required,len=10,numeric"`
	UserID       int64  `json:"user_id,omitempty" form:"user_id,omitempty"`
}

// GenericVerifyOTPRequest is the request payload for generic OTP verification.
// Accepts MobileNumber, RequestID, or both, along with the 6-digit OTP.
type GenericVerifyOTPRequest struct {
	MobileNumber string `json:"mobile_number" form:"mobile_number"`
	RequestID    string `json:"request_id" form:"request_id"`
	OTP          string `json:"otp" form:"otp" validate:"required,len=6,numeric"`
	UserID       int64  `json:"user_id,omitempty" form:"user_id,omitempty"`
}

// GetCustomerIDURi is to fetch the customer details using customer id
type GetCustomerIDByMobileUri struct {
	MobileNumber string `uri:"mobile_number" validate:"required,len=10,numeric"`
}
type GetCustomerByRequestURI struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`
}

// CustomerSearchRequest is the payload for POST /v1/customer/search
// Supporting search by customer_id, dob, name+dob, mobile, aadhaar, pan, email
type CustomerSearchRequest struct {
	CustomerID    any    `json:"customer_id,omitempty" form:"customer_id" query:"customer_id"`
	MobileNumber  string `json:"mobile_number,omitempty" form:"mobile_number" query:"mobile_number"`
	Mobile        string `json:"mobile,omitempty" form:"mobile" query:"mobile"`
	Email         string `json:"email,omitempty" form:"email" query:"email"`
	EmailID       string `json:"email_id,omitempty" form:"email_id" query:"email_id"`
	AadhaarNumber string `json:"aadhaar_number,omitempty" form:"aadhaar_number" query:"aadhaar_number"`
	Aadhaar       string `json:"aadhaar,omitempty" form:"aadhaar" query:"aadhaar"`
	Aadhar        string `json:"aadhar,omitempty" form:"aadhar" query:"aadhar"`
	PANNumber     string `json:"pan_number,omitempty" form:"pan_number" query:"pan_number"`
	PAN           string `json:"pan,omitempty" form:"pan" query:"pan"`
	FirstName     string `json:"first_name,omitempty" form:"first_name" query:"first_name"`
	LastName      string `json:"last_name,omitempty" form:"last_name" query:"last_name"`
	Name          string `json:"name,omitempty" form:"name" query:"name"`
	DOB           string `json:"dob,omitempty" form:"dob" query:"dob"`
	DateOfBirth   string `json:"date_of_birth,omitempty" form:"date_of_birth" query:"date_of_birth"`
	UserID        int64  `json:"user_id,omitempty" form:"user_id,omitempty" query:"user_id,omitempty"`
}

func (r *CustomerSearchRequest) GetCustomerID() int64 {
	switch v := r.CustomerID.(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	case string:
		id, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		return id
	case json.Number:
		id, _ := v.Int64()
		return id
	}
	return 0
}

func (r *CustomerSearchRequest) GetMobile() string {
	if r.MobileNumber != "" {
		return strings.TrimSpace(r.MobileNumber)
	}
	return strings.TrimSpace(r.Mobile)
}

func (r *CustomerSearchRequest) GetEmail() string {
	if r.Email != "" {
		return strings.TrimSpace(r.Email)
	}
	return strings.TrimSpace(r.EmailID)
}

func (r *CustomerSearchRequest) GetAadhaar() string {
	if r.AadhaarNumber != "" {
		return strings.TrimSpace(r.AadhaarNumber)
	}
	if r.Aadhaar != "" {
		return strings.TrimSpace(r.Aadhaar)
	}
	return strings.TrimSpace(r.Aadhar)
}

func (r *CustomerSearchRequest) GetPAN() string {
	if r.PANNumber != "" {
		return strings.TrimSpace(r.PANNumber)
	}
	return strings.TrimSpace(r.PAN)
}

func (r *CustomerSearchRequest) GetFirstName() string {
	return strings.TrimSpace(r.FirstName)
}

func (r *CustomerSearchRequest) GetLastName() string {
	return strings.TrimSpace(r.LastName)
}

func (r *CustomerSearchRequest) GetFullName() string {
	if r.Name != "" {
		return strings.TrimSpace(r.Name)
	}
	fn := strings.TrimSpace(r.FirstName)
	ln := strings.TrimSpace(r.LastName)
	if fn != "" || ln != "" {
		return strings.TrimSpace(fn + " " + ln)
	}
	return ""
}

func (r *CustomerSearchRequest) GetDOB() string {
	if r.DOB != "" {
		return strings.TrimSpace(r.DOB)
	}
	return strings.TrimSpace(r.DateOfBirth)
}

func (r *CustomerSearchRequest) Validate() error {
	customerID := r.GetCustomerID()
	mobile := r.GetMobile()
	email := r.GetEmail()
	pan := r.GetPAN()
	aadhaar := r.GetAadhaar()
	firstName := r.GetFirstName()
	fullName := r.GetFullName()
	dob := r.GetDOB()

	hasCustomerID := customerID > 0
	hasMobile := mobile != ""
	hasEmail := email != ""
	hasPAN := pan != ""
	hasAadhaar := aadhaar != ""
	hasDOB := dob != ""
	hasName := firstName != "" || fullName != ""

	if !hasCustomerID && !hasMobile && !hasEmail && !hasPAN && !hasAadhaar && !hasDOB && !hasName {
		return &apierrors.AppError{
			Code:    400,
			Message: "at least one valid search criterion is required: customer_id, dob/date_of_birth, mobile_number, email, pan_number, aadhaar_number, or name",
		}
	}

	if dob != "" {
		if _, err := time.Parse("2006-01-02", dob); err != nil {
			return &apierrors.AppError{
				Code:    422,
				Message: "date_of_birth format must be YYYY-MM-DD",
			}
		}
	}

	return nil
}

// VerifyCustomerDetailsRequest is the body of POST /v1/customer/verify — step
// two of customer portal registration.
//
// The handler runs the policy match itself (beimspolicymgmt POST
// /v1/common/policies/verify, with policy_number + user_id + date_of_birth +
// mobile + user_email) before any OTP is created, and refuses with 422 unless
// it matches. PolicyNumber and DateOfBirth are only used for that check; the
// rest is the identity the Keycloak account will be created from and the
// mobile the OTP goes to.
//
// The identity fields mirror the role-management CreatePLICustomerUser
// contract so the payload can be stashed and replayed verbatim once the OTP
// has been verified (see CustomerHandler.VerifyCustomerOTP).
//
// UserName is optional and advisory: the handler resolves the customer's name
// from customer_master and uses that for account creation, because a
// client-supplied display name for a Keycloak account is spoofable.
type VerifyCustomerDetailsRequest struct {
	UserID    string `json:"user_id" validate:"required,numeric"`
	UserName  string `json:"user_name" validate:"omitempty,max=255"`
	UserEmail string `json:"user_email" validate:"required,email,max=255"`
	Realm     string `json:"realm" validate:"omitempty,max=64"`
	Mobile    string `json:"mobile" validate:"required,numeric,len=10"`
	// Used only for the policy match that gates the OTP. Also checked in the
	// handler, because the generated validator predates these fields.
	PolicyNumber string `json:"policy_number" validate:"required,max=30"`
	DateOfBirth  string `json:"date_of_birth" validate:"required,max=10"` // yyyy-mm-dd
}

type VerifyCustomerOTPRequest struct {
	RequestID string `json:"request_id" validate:"required,uuid4"`
	OTP       string `json:"otp" validate:"required,len=6,numeric"`
	UserID    int64  `json:"user_id,omitempty"`
}

type ResendCustomerOTPRequest struct {
	RequestID string `json:"request_id" validate:"required,uuid4"`
}

type GetCustomerPhotoRequest struct {
	CustomerID int64 `uri:"customer_id" validate:"required"`
}

//ecms system documents upload and download

type UploadSystemDocumentRequest struct {
	UniqueCode  string                  `form:"unique_code,omitempty" validate:"omitempty"`
	DisplayName string                  `form:"display_name" validate:"required"`
	File        []*multipart.FileHeader `form:"file" validate:"required"`
	CreatedBy   string                  `form:"created_by,omitempty" json:"created_by,omitempty"`
}

type GetSystemDocumentbyID struct {
	DocumentID string `uri:"document_id" validate:"required"`
	UserID     int64  `json:"user_id,omitempty" form:"user_id,omitempty" query:"user_id,omitempty"`
}

type HOOfficeRoleRequest struct {
	OfficeID    int64    `json:"office_id" validate:"required,min=10000000,max=99999999"`
	Status      *string  `json:"status" validate:"omitempty"`
	RequestType *string  `json:"request_type" validate:"omitempty"`
	Page        *int     `json:"page"`
	PageSize    *int     `json:"page_size"`
	RoleName    []string `json:"rolename" validate:"required"`
	UserID      int64    `json:"user_id,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Bank Detail Request DTOs (Bank Detail NFS journey — migration 030).
//
// A single request_type (BANK_DETAIL_CHANGE) carries an operation flag driving
// three actions through the manual workflow
// (CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED):
//
//	ADD        — add a new bank account
//	UPDATE     — update an existing bank account's details
//	DEACTIVATE — make an existing bank account inactive
// ─────────────────────────────────────────────────────────────────────────────

// BankDetailPayload carries the desired bank-account values for ADD / UPDATE.
type BankDetailPayload struct {
	// AccountNumber is the plaintext account number; it is encrypted + masked
	// server-side (BR-CUST-004) and never persisted in the clear.
	AccountNumber string  `json:"account_number" form:"account_number" validate:"required,min=4,max=30,numeric"`
	IFSCCode      string  `json:"ifsc_code" form:"ifsc_code" validate:"required,len=11"`
	BankName      string  `json:"bank_name" form:"bank_name" validate:"required,min=1,max=100"`
	BranchName    *string `json:"branch_name,omitempty" form:"branch_name,omitempty" validate:"omitempty,max=100"`
	AccountType   string  `json:"account_type" form:"account_type" validate:"required,oneof=SAVINGS CURRENT POSB IPPB"`
	Purpose       string  `json:"purpose" form:"purpose" validate:"required,oneof=PAYOUT PREMIUM_COLLECTION BOTH"`
	IsPrimary     *bool   `json:"is_primary,omitempty" form:"is_primary,omitempty"`
}

// InitiateBankDetailRequest is the multipart payload that opens a bank-detail
// request. The bank-detail journey is MANUAL only (data entry + QC + approval).
type InitiateBankDetailRequest struct {
	CustomerID int64 `form:"customer_id" validate:"required,gt=0"`

	// AuthMethod selects the journey:
	//   MANUAL  → data entry → QC → approval (ManualBankDetailChangeWorkflow)
	//   AADHAAR → eKYC two-factor (Aadhaar OTP + Email OTP), applied immediately
	//             (EKYCBankDetailChangeWorkflow). Requires prior eKYC.
	// Defaults to MANUAL when omitted.
	AuthMethod string `form:"auth_method" validate:"omitempty,oneof=AADHAAR MANUAL"`

	// Operation selects the action. VR: ADD | UPDATE | DEACTIVATE.
	Operation string `form:"operation" validate:"required,oneof=ADD UPDATE DEACTIVATE"`

	// Channel is the originating channel. Indexing == request creation; CP uploads
	// documents at creation and skips data-entry, IMSCPC (and other channels)
	// upload at the data-entry stage.
	Channel string `form:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`

	// OfficeID is the 8-digit servicing office code (required — manual journey).
	OfficeID *int64 `form:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`

	// BankAccountID targets an existing account; required for UPDATE / DEACTIVATE.
	BankAccountID *int64 `form:"bank_account_id,omitempty" validate:"omitempty,gt=0"`

	// BankDetail carries the new values; required for ADD / UPDATE.
	BankDetail *BankDetailPayload `json:",inline" form:"bank_detail,omitempty"`

	// DeactivationReason is captured when Operation=DEACTIVATE.
	DeactivationReason *string `form:"deactivation_reason,omitempty" validate:"omitempty,max=500"`

	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty"`
}

// ToDomain converts the HTTP request into the domain ServiceRequest +
// BankDetailChangeDetail pair.
func (r InitiateBankDetailRequest) ToDomain() (domain.ServiceRequest, domain.BankDetailChangeDetail) {
	authMethod := r.AuthMethod
	if authMethod == "" {
		authMethod = "MANUAL"
	}
	sr := domain.ServiceRequest{
		CustomerID:  r.CustomerID,
		RequestType: "BANK_DETAIL_CHANGE",
		AuthMethod:  authMethod,
		Channel:     r.Channel,
		OfficeID:    r.OfficeID,
		Status:      "CREATED",
	}

	d := domain.BankDetailChangeDetail{
		Operation:          r.Operation,
		BankAccountID:      r.BankAccountID,
		DeactivationReason: r.DeactivationReason,
	}

	if (r.Operation == "ADD" || r.Operation == "UPDATE") && r.BankDetail != nil {
		d.NewAccountNumberPlain = r.BankDetail.AccountNumber
		d.NewIFSCCode = &r.BankDetail.IFSCCode
		d.NewBankName = &r.BankDetail.BankName
		d.NewBranchName = r.BankDetail.BranchName
		d.NewAccountType = &r.BankDetail.AccountType
		d.NewPurpose = &r.BankDetail.Purpose
		d.NewIsPrimary = r.BankDetail.IsPrimary
	}

	return sr, d
}

// BankDetailDataEntryRequest is the multipart payload for the bank-detail
// data-entry step (office selection + supporting document upload). The optional
// new_* fields let the operator correct the captured values.
type BankDetailDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// Optional operator edits (data-entry corrections) for ADD / UPDATE.
	NewAccountNumber *string `form:"new_account_number,omitempty"`
	NewIFSCCode      *string `form:"new_ifsc_code,omitempty"`
	NewBankName      *string `form:"new_bank_name,omitempty"`
	NewBranchName    *string `form:"new_branch_name,omitempty"`
	NewAccountType   *string `form:"new_account_type,omitempty"`
	NewPurpose       *string `form:"new_purpose,omitempty"`
	Description      *string `form:"description,omitempty"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// QCReviewBankDetailRequest is the JSON payload for the bank-detail QC review.
// Signals the workflow with the qc_decision signal.
type QCReviewBankDetailRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,min=1,max=50"`
	Decision         string   `json:"decision" validate:"required,oneof=FORWARD SEND_BACK REJECT"`
	ReviewedBy       int64    `json:"reviewed_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// ConfirmBankDetail2FARequest is the JSON payload for submitting a single OTP in
// the eKYC two-factor flow (sequential). The handler first tries the email-OTP
// update (confirm_change) and falls back to the Aadhaar-OTP update (submit_otp),
// mirroring ConfirmWithdrawal2FA.
type ConfirmBankDetail2FARequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`
	OTP       string `json:"otp" validate:"required,len=6,numeric"`

	// UpdatedBy is optional; honoured only when the request's channel is IMS
	// (the IMS user acting). Otherwise — CP and every other channel — the
	// customer id is recorded. Written to service_request.updated_by.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// ApproveBankDetailRequest is the JSON payload for the bank-detail approval.
// Signals the workflow with the approval_decision signal.
type ApproveBankDetailRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,min=1,max=50"`
	Decision         string   `json:"decision" validate:"required,oneof=APPROVE REJECT SEND_BACK"`
	ApprovedBy       int64    `json:"approved_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	RejectionReason  *string  `json:"rejection_reason,omitempty" validate:"omitempty,max=1000"`
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// ─── Form 121 / UIN (migration 035) ────────────────────────────────────────
//
// The Form 121 journey follows the same MANUAL data-entry → QC → approval
// state machine as bank-detail (§ above), issuing a UIN on approval instead
// of applying an account change. See
// docs/Form121_UIN_Customer_Portal_Implementation.md.

// InitiateForm121Request is the multipart payload that opens a Form 121
// declaration request. TAN is frontend-supplied but is validated server-side
// against the configured allowlist (tds.allowedtans) before it can enter a
// UIN — see activities.ValidateTAN and Form121Handler.InitiateForm121.
type InitiateForm121Request struct {
	CustomerID *int64  `form:"customer_id,omitempty" validate:"omitempty,gt=0"`
	AgentCode  *string `form:"agent_code,omitempty"  validate:"omitempty,min=1,max=50"`

	// EmployeeID is the payroll employee id; required when declarant_type is
	// EMPLOYEE. The declared PAN must match the PAN payroll holds for it
	// (bepayroll GET /v1/bank-details/{employee_id}) — see verifyEmployeePAN.
	EmployeeID *int64 `form:"employee_id,omitempty" validate:"omitempty,gt=0"`

	// TaxYear is the FY this declaration covers, e.g. "202627" for FY 2026-27.
	TaxYear string `form:"tax_year" validate:"required,len=6,numeric"`

	// PANNumber is the declarant's PAN. Together with TaxYear and TAN it forms
	// the uniqueness key (migration 051): one Form 121 / UIN per PAN per tax
	// year per deductor TAN. The same PAN may file against a different TAN in
	// the same tax year (Part A field 11). A PAN whose existing UIN belongs to
	// a different customer_id is rejected at initiation as a duplicate-CID
	// signal.
	PANNumber string `form:"pan_number" validate:"required,len=10"`

	DeclarantType string `form:"declarant_type" validate:"required,oneof=POLICY_HOLDER AGENT EMPLOYEE"`

	// TAN is the deductor TAN supplied by the frontend. Part of the
	// uniqueness key with PANNumber and TaxYear (051). Validated structurally
	// at initiation; the tds.allowedtans allowlist check is NOT wired yet —
	// see the GAP note on domain.ValidateTAN.
	TAN string `form:"tan" validate:"required,len=10"`

	// DDOOfficeID is the "office_id" of the betaxation deductor record the
	// TAN was resolved from (the DDO's own office, not OfficeID below).
	// Optional — channels that do not resolve the TAN this way omit it.
	// Persisted on the declaration and copied to uin_registry (056).
	DDOOfficeID *int64 `form:"ddo_office_id,omitempty" validate:"omitempty,gt=0"`

	// Channel is the originating channel. Indexing == request creation; CP
	// uploads documents at creation and skips data-entry, IMSCPC (and other
	// channels) upload at the data-entry stage — same taxonomy as bank-detail.
	Channel string `form:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// OfficeID is the 8-digit servicing office code (required for the manual
	// journey; validated in the handler, matching bank-detail's convention).
	OfficeID *int64 `form:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`

	// ─── Part A: details of the declarant ───────────────────────────────────

	// Field 1 — full name, no abbreviations (Note 1).
	DeclarantName string `form:"declarant_name" validate:"required,min=2,max=200"`

	// Field 2 — address. Note 2 mandates all eight components; none is
	// optional, so all eight are `required`. addr_pin_code is validated as six
	// digits only for an Indian address (see ToDomain / Address.Validate).
	AddrCountry          string `form:"addr_country"             validate:"required,max=100"`
	AddrFlatDoorBuilding string `form:"addr_flat_door_building" validate:"required,max=200"`
	AddrRoadStreetBlock  string `form:"addr_road_street_block"  validate:"required,max=200"`
	AddrPINCode          string `form:"addr_pin_code"           validate:"required,max=10"`
	AddrPostOffice       string `form:"addr_post_office"        validate:"required,max=100"`
	AddrAreaLocality     string `form:"addr_area_locality"      validate:"required,max=100"`
	AddrDistrict         string `form:"addr_district"           validate:"required,max=100"`
	AddrState            string `form:"addr_state"              validate:"required,max=100"`

	// Field 4 — Status (Note 3). INDIVIDUAL_RESIDENT = resident individual
	// under s.393(6) [Table Sl. No. 1]; OTHER = any person, not being a
	// company / firm / such individual, under [Table Sl. No. 2].
	// Orthogonal to DeclarantType (POLICY_HOLDER / AGENT), which is the
	// business relationship, not a tax status.
	DeclarantStatus string `form:"declarant_status" validate:"required,oneof=INDIVIDUAL_RESIDENT OTHER"`

	// Field 5 — Residential status (Note 4): (i) Resident,
	// (ii) Non-resident, (iii) Resident but not ordinarily resident.
	ResidentialStatus string `form:"residential_status" validate:"required,oneof=RESIDENT NON_RESIDENT RESIDENT_NOT_ORDINARILY_RESIDENT"`

	// Field 5(a) — age 60 or more at any time during the tax year. The client
	// supplies the date of birth; the FLAG is computed server-side
	// (domain.IsSeniorCitizenForTaxYear) and never accepted from the client,
	// because it gates the Note 11 threshold exemption.
	DateOfBirth string `form:"date_of_birth" validate:"required,datetime=2006-01-02"`

	// Fields 6 and 7.
	EmailID            string `form:"email_id"             validate:"required,email,max=255"`
	ContactCountryCode string `form:"contact_country_code" validate:"required,max=5"`
	ContactNumber      string `form:"contact_number"       validate:"required,min=6,max=15,numeric"`

	// ─── Part A: details of income ──────────────────────────────────────────

	// Field 9 — nature of income, one of the seven heads in Note 5 (A–G).
	NatureOfIncome string `form:"nature_of_income" validate:"required,oneof=A B C D E F G"`

	// Field 10 — estimated income for which this declaration is made.
	EstimatedIncomeOfDecl *float64 `form:"estimated_income_of_decl" validate:"required,min=0"`

	// Fields 11(a) and 11(b) — other Form 121s already filed this tax year
	// (Note 6). Both default to zero; they must be zero together or non-zero
	// together (enforced in ToDomain and by chk_form121_prior_form_counts).
	PriorForm121Count  int     `form:"prior_form121_count,omitempty"  validate:"omitempty,min=0"`
	PriorForm121Amount float64 `form:"prior_form121_amount,omitempty" validate:"omitempty,min=0"`

	// Field 12 is NOT accepted from the client — it is field 10 + field 11(b),
	// computed by the database as a generated column.

	// Field 13 — estimated total income of the tax year, computed after
	// Chapter VIII deductions, house-property loss set-off and the section 156
	// rebate (Note 10).
	EstimatedTotalIncome *float64 `form:"estimated_total_income" validate:"required,min=0"`

	// Field 14 — ITR filed for the previous two tax years, as a JSON array of
	// at most two objects:
	//   [{"sl_no":1,"tax_year":"202526","acknowledgment_number":"123456789012345","returned_income":250000}]
	// Multipart cannot carry a repeating group natively; a JSON string keeps
	// the whole group in one field rather than inventing indexed form keys.
	PriorITRsJSON string `form:"prior_itrs,omitempty" validate:"omitempty,max=2000"`

	// ─── Declaration block (foot of Part A) ─────────────────────────────────

	// Declaration confirms the customer has acknowledged the declaration
	// statement; must be true to submit (matches the existing NFS convention).
	Declaration      bool   `form:"declaration" validate:"required"`
	DeclarationPlace string `form:"declaration_place" validate:"required,max=100"`
	DeclarationDate  string `form:"declaration_date"  validate:"required,datetime=2006-01-02"`

	// ─── Part B ─────────────────────────────────────────────────────────────

	// Field 18 — date the declaration was received. Determines the quarter the
	// UIN is reported under (Note 8), so it is required and must not default
	// to "today": a form received at a counter on 28 June and indexed on
	// 3 July belongs to Q1.
	DeclarationReceivedDate string `form:"declaration_received_date" validate:"required,datetime=2006-01-02"`

	// Supporting documents at creation (optional except for CP — enforced in
	// the handler, mirroring InitiateBankDetailRequest).
	File         []*multipart.FileHeader `form:"file,omitempty"`
	DocumentType string                  `form:"document_type,omitempty"`
	UploadedBy   string                  `form:"uploaded_by,omitempty"`

	// CreatedBy is the acting user id, compared against the authenticated
	// token (security rollout, 2026-11).
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`
}

// ToDomain maps the request into the ServiceRequest + Form121Declaration
// domain objects, mirroring InitiateBankDetailRequest.ToDomain().
//
// Unlike the other NFS journeys this one returns an error, because Form 121
// carries cross-field rules from the Notes to the form that struct tags
// cannot express: the Note 2 address completeness check, the Note 6
// count/amount pairing, the Note 3 + Note 4 status/residency coherence, the
// Part A field 14 group, and the server-side derivation of field 5(a).
//
// Field 12 (aggregate) is deliberately not set here — it is a generated
// column and is read back from the database after the insert.
func (r InitiateForm121Request) ToDomain() (domain.ServiceRequest, domain.Form121Declaration, error) {
	var zeroSR domain.ServiceRequest
	var zeroDecl domain.Form121Declaration

	var custID int64
	if r.CustomerID != nil {
		custID = *r.CustomerID
	}
	// employee_id is only meaningful for an EMPLOYEE declaration; a stray value
	// on any other declarant type is not persisted.
	var employeeID *int64
	if r.DeclarantType == "EMPLOYEE" && r.EmployeeID != nil && *r.EmployeeID > 0 {
		employeeID = r.EmployeeID
	}

	var initBy int64
	if r.CustomerID != nil && *r.CustomerID > 0 {
		initBy = *r.CustomerID
	} else if employeeID != nil {
		initBy = *employeeID
	}
	createdBy := ""
	if r.CustomerID != nil && *r.CustomerID > 0 {
		createdBy = fmt.Sprintf("%d", *r.CustomerID)
	} else if employeeID != nil {
		createdBy = strconv.FormatInt(*employeeID, 10)
	} else if r.AgentCode != nil {
		createdBy = *r.AgentCode
	}

	sr := domain.ServiceRequest{
		CustomerID:  custID,
		AgentCode:   r.AgentCode,
		InitiatedBy: initBy,
		CreatedBy:   createdBy,
		RequestType: "FORM_121_DECLARATION",
		AuthMethod:  "MANUAL",
		Channel:     r.Channel,
		OfficeID:    r.OfficeID,
		Status:      "CREATED",
	}

	// Field-level checks that the generated validator does not perform.
	//
	// IMPORTANT: handler/request_initiateform121request_validator.go is
	// GENERATED by n-api-validation (govalid) and must be regenerated after
	// any change to this struct. That generator silently drops tags it does
	// not understand, and in this repo it emits nothing at all for `oneof`
	// ranges on new fields, `min=`/`max=` on numerics, `datetime=`, `email`,
	// or nil-checks on pointers — verify by reading the generated file.
	//
	// Rather than depend on that, every rule Form 121 actually needs is
	// enforced here, where it runs unconditionally and surfaces as a 422
	// instead of a constraint violation (500) at INSERT time.
	if err := r.validateForm121Fields(); err != nil {
		return zeroSR, zeroDecl, err
	}

	// Note 2 — all eight address components.
	addr := domain.Address{
		Country:          strings.TrimSpace(r.AddrCountry),
		FlatDoorBuilding: strings.TrimSpace(r.AddrFlatDoorBuilding),
		RoadStreetBlock:  strings.TrimSpace(r.AddrRoadStreetBlock),
		PINCode:          strings.TrimSpace(r.AddrPINCode),
		PostOffice:       strings.TrimSpace(r.AddrPostOffice),
		AreaLocality:     strings.TrimSpace(r.AddrAreaLocality),
		District:         strings.TrimSpace(r.AddrDistrict),
		State:            strings.TrimSpace(r.AddrState),
	}
	if err := addr.Validate(); err != nil {
		return zeroSR, zeroDecl, err
	}

	// Note 3 + Note 4 — a declarant claiming Sl. No. 1 status must be a
	// resident. Mirrors chk_form121_status_residency_coherent.
	if r.DeclarantStatus == domain.DeclarantStatusIndividualResident &&
		r.ResidentialStatus != domain.ResidentialStatusResident {
		return zeroSR, zeroDecl, fmt.Errorf(
			"declarant_status %s requires residential_status RESIDENT (Note 3 / Note 4), got %s",
			r.DeclarantStatus, r.ResidentialStatus)
	}

	// Note 6 — earlier forms and their aggregate amount travel together.
	if (r.PriorForm121Count == 0) != (r.PriorForm121Amount == 0) {
		return zeroSR, zeroDecl, fmt.Errorf(
			"prior_form121_count and prior_form121_amount must both be zero or both be non-zero (Note 6): got count=%d amount=%.2f",
			r.PriorForm121Count, r.PriorForm121Amount)
	}

	dob, err := time.Parse("2006-01-02", r.DateOfBirth)
	if err != nil {
		return zeroSR, zeroDecl, fmt.Errorf("invalid date_of_birth: %w", err)
	}
	// Field 5(a) is derived, never trusted from the client — it gates the
	// Note 11 threshold exemption.
	isSenior, err := domain.IsSeniorCitizenForTaxYear(dob, r.TaxYear)
	if err != nil {
		return zeroSR, zeroDecl, err
	}

	declDate, err := time.Parse("2006-01-02", r.DeclarationDate)
	if err != nil {
		return zeroSR, zeroDecl, fmt.Errorf("invalid declaration_date: %w", err)
	}
	receivedDate, err := time.Parse("2006-01-02", r.DeclarationReceivedDate)
	if err != nil {
		return zeroSR, zeroDecl, fmt.Errorf("invalid declaration_received_date: %w", err)
	}
	if receivedDate.Before(declDate) {
		return zeroSR, zeroDecl, fmt.Errorf(
			"declaration_received_date (%s) cannot precede declaration_date (%s)",
			r.DeclarationReceivedDate, r.DeclarationDate)
	}
	// Note 8 — the received date must fall inside the tax year being declared,
	// otherwise the UIN would be reported in a quarter of the wrong year.
	validFrom, validTo, err := domain.TaxYearBounds(r.TaxYear)
	if err != nil {
		return zeroSR, zeroDecl, err
	}
	if receivedDate.Before(validFrom) || receivedDate.After(validTo) {
		return zeroSR, zeroDecl, fmt.Errorf(
			"declaration_received_date %s falls outside tax year %s (%s to %s)",
			r.DeclarationReceivedDate, r.TaxYear,
			validFrom.Format("2006-01-02"), validTo.Format("2006-01-02"))
	}

	// Part A field 14.
	priorITRs, err := r.parsePriorITRs()
	if err != nil {
		return zeroSR, zeroDecl, err
	}
	if err := domain.ValidatePriorITRs(priorITRs, r.TaxYear); err != nil {
		return zeroSR, zeroDecl, err
	}

	declarantName := strings.TrimSpace(r.DeclarantName)
	natureOfIncome := strings.ToUpper(strings.TrimSpace(r.NatureOfIncome))
	declStatus := r.DeclarantStatus
	resStatus := r.ResidentialStatus
	emailID := strings.TrimSpace(r.EmailID)
	countryCode := strings.TrimSpace(r.ContactCountryCode)
	contactNumber := strings.TrimSpace(r.ContactNumber)
	declPlace := strings.TrimSpace(r.DeclarationPlace)

	decl := domain.Form121Declaration{
		CustomerID:    r.CustomerID,
		AgentCode:     r.AgentCode,
		EmployeeID:    employeeID,
		TaxYear:       r.TaxYear,
		DeclarantType: r.DeclarantType,

		DeclarantName:     &declarantName,
		Address:           addr,
		DeclarantStatus:   &declStatus,
		ResidentialStatus: &resStatus,
		DateOfBirth:       &dob,
		IsSeniorCitizen:   isSenior,

		EmailID:            &emailID,
		ContactCountryCode: &countryCode,
		ContactNumber:      &contactNumber,

		NatureOfIncome:        &natureOfIncome,
		EstimatedIncomeOfDecl: r.EstimatedIncomeOfDecl,
		PriorForm121Count:     r.PriorForm121Count,
		PriorForm121Amount:    r.PriorForm121Amount,
		EstimatedTotalIncome:  r.EstimatedTotalIncome,
		PriorITRs:             priorITRs,

		DeclarationAccepted: r.Declaration,
		DeclarationPlace:    &declPlace,
		DeclarationDate:     &declDate,

		DeclarationReceivedDate: &receivedDate,
	}

	return sr, decl, nil
}

// validateForm121Fields enforces the Part A / Part B field rules that the
// generated validator does not cover. See the call site in ToDomain for why
// this exists rather than relying on the struct tags alone.
func (r InitiateForm121Request) validateForm121Fields() error {
	if n := len(strings.TrimSpace(r.DeclarantName)); n < 2 || n > 200 {
		return fmt.Errorf("declarant_name must be 2-200 characters (Note 1: full name, no abbreviations)")
	}

	// Field 4 (Note 3).
	switch r.DeclarantStatus {
	case domain.DeclarantStatusIndividualResident, domain.DeclarantStatusOther:
	default:
		return fmt.Errorf("declarant_status must be one of %v, got %q",
			domain.ValidDeclarantStatuses, r.DeclarantStatus)
	}

	// Field 5 (Note 4).
	switch r.ResidentialStatus {
	case domain.ResidentialStatusResident,
		domain.ResidentialStatusNonResident,
		domain.ResidentialStatusResidentNotOrdinarilyResident:
	default:
		return fmt.Errorf("residential_status must be one of %v, got %q",
			domain.ValidResidentialStatuses, r.ResidentialStatus)
	}

	// Field 9 (Note 5).
	if !domain.ValidNatureOfIncome(r.NatureOfIncome) {
		return fmt.Errorf("nature_of_income must be one of the seven heads in Note 5 (A-G), got %q", r.NatureOfIncome)
	}

	// Field 6.
	if _, err := mail.ParseAddress(strings.TrimSpace(r.EmailID)); err != nil {
		return fmt.Errorf("email_id is not a valid email address: %w", err)
	}

	// Field 7.
	if strings.TrimSpace(r.ContactCountryCode) == "" {
		return fmt.Errorf("contact_country_code is required")
	}
	num := strings.TrimSpace(r.ContactNumber)
	if len(num) < 6 || len(num) > 15 {
		return fmt.Errorf("contact_number must be 6-15 digits, got %d", len(num))
	}
	for _, c := range num {
		if c < '0' || c > '9' {
			return fmt.Errorf("contact_number must contain digits only, got %q", r.ContactNumber)
		}
	}

	// Fields 10 and 13 are required amounts — the generated validator does not
	// nil-check pointers, so an omitted field would otherwise be stored NULL.
	if r.EstimatedIncomeOfDecl == nil {
		return fmt.Errorf("estimated_income_of_decl is required (Part A field 10)")
	}
	if *r.EstimatedIncomeOfDecl < 0 {
		return fmt.Errorf("estimated_income_of_decl cannot be negative")
	}
	if r.EstimatedTotalIncome == nil {
		return fmt.Errorf("estimated_total_income is required (Part A field 13)")
	}
	if *r.EstimatedTotalIncome < 0 {
		return fmt.Errorf("estimated_total_income cannot be negative")
	}

	// Fields 11(a) and 11(b).
	if r.PriorForm121Count < 0 {
		return fmt.Errorf("prior_form121_count cannot be negative")
	}
	if r.PriorForm121Amount < 0 {
		return fmt.Errorf("prior_form121_amount cannot be negative")
	}

	// Field 13 "including the income mentioned in column 12" — the estimated
	// total income cannot be less than the aggregate declared under it.
	aggregate := domain.AggregateDeclaredIncome(r.EstimatedIncomeOfDecl, r.PriorForm121Amount)
	if *r.EstimatedTotalIncome < aggregate {
		return fmt.Errorf(
			"estimated_total_income (%.2f, field 13) cannot be less than the aggregate declared income (%.2f, field 12 = field 10 + field 11(b)), which it must include",
			*r.EstimatedTotalIncome, aggregate)
	}

	if strings.TrimSpace(r.DeclarationPlace) == "" {
		return fmt.Errorf("declaration_place is required")
	}

	// uploaded_by is written to document_upload.uploaded_by,
	// document_upload.created_by and audit_log.performed_by, all of which
	// migration 020 converted from UUID to BIGINT. The field is a plain string
	// on the wire with no struct tag the generated validator understands, so
	// without this check a value like "user@example.com" reaches Postgres and
	// comes back as SQLSTATE 22P02, which n-api-errors reports as the
	// unactionable 422 "Data Exception". Reject it here, by name.
	if err := validateUploadedBy(r.UploadedBy); err != nil {
		return err
	}

	return nil
}

// validateUploadedBy checks that an uploaded_by value is a positive numeric
// user ID. An empty value is valid — callers fall back to customer_id.
//
// Shared by the initiation and data-entry paths, both of which persist the
// value into BIGINT columns (see migration 020).
func validateUploadedBy(uploadedBy string) error {
	v := strings.TrimSpace(uploadedBy)
	if v == "" {
		return nil
	}
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fmt.Errorf(
			"uploaded_by must be the numeric user ID, got %q — an email address or username is not accepted; omit the field to default to customer_id",
			uploadedBy)
	}
	if id <= 0 {
		return fmt.Errorf("uploaded_by must be a positive numeric user ID, got %q", uploadedBy)
	}
	return nil
}

// parsePriorITRs decodes the Part A field 14 JSON array. An empty field is
// valid — the form does not require the declarant to have filed an ITR.
func (r InitiateForm121Request) parsePriorITRs() ([]domain.Form121PriorITR, error) {
	raw := strings.TrimSpace(r.PriorITRsJSON)
	if raw == "" {
		return nil, nil
	}
	var rows []domain.Form121PriorITR
	// DisallowUnknownFields, not json.Unmarshal: encoding/json silently drops
	// keys it does not recognise, so a misspelled field name ("ack_number"
	// instead of "acknowledgment_number") used to be accepted and stored as
	// NULL — the caller believed the data was saved and the shape checks below
	// never ran. A typo in the payload is now a named 422.
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		return nil, fmt.Errorf(
			"prior_itrs is not a valid Part A field 14 array: %w. Each entry accepts sl_no, tax_year, acknowledgment_number and returned_income",
			err)
	}
	if len(rows) > 2 {
		return nil, fmt.Errorf("prior_itrs accepts at most 2 entries (Part A field 14), got %d", len(rows))
	}
	// Shape-check here so a malformed entry is a 422 rather than a
	// chk_prior_itr_* constraint violation (500) at INSERT time.
	for i := range rows {
		row := &rows[i]
		if len(row.TaxYear) != 6 || !allDigits(row.TaxYear) {
			return nil, fmt.Errorf("prior_itrs[%d].tax_year must be 6 digits like \"202526\", got %q", i, row.TaxYear)
		}
		if row.AcknowledgmentNumber != nil {
			ack := strings.TrimSpace(*row.AcknowledgmentNumber)
			if len(ack) != 15 || !allDigits(ack) {
				return nil, fmt.Errorf("prior_itrs[%d].acknowledgment_number must be 15 digits, got %q", i, ack)
			}
			row.AcknowledgmentNumber = &ack
		}
		if row.ReturnedIncome != nil && *row.ReturnedIncome < 0 {
			return nil, fmt.Errorf("prior_itrs[%d].returned_income cannot be negative", i)
		}
	}
	return rows, nil
}

// allDigits reports whether s is non-empty and contains only ASCII digits.
func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Form121DataEntryRequest is the multipart payload for the Form 121
// data-entry step, mirroring BankDetailDataEntryRequest.
type Form121DataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// QCForm121Request is the JSON payload for the Form 121 QC review. Signals
// the workflow with the qc_decision signal.
type QCForm121Request struct {
	RequestID        string   `uri:"request_id" validate:"required,min=1,max=50"`
	Decision         string   `json:"decision" validate:"required,oneof=FORWARD SEND_BACK"`
	ReviewedBy       int64    `json:"reviewed_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// ApproveForm121Request is the JSON payload for the Form 121 approval.
// Signals the workflow with the approval_decision signal. UIN issuance (or
// the duplicate-CID failure path, §6.5) happens asynchronously in the
// workflow after this signal is sent — see Form121ApproveResponse.
type ApproveForm121Request struct {
	RequestID        string   `uri:"request_id" validate:"required,min=1,max=50"`
	Decision         string   `json:"decision" validate:"required,oneof=APPROVE REJECT SEND_BACK"`
	ApprovedBy       int64    `json:"approved_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	RejectionReason  *string  `json:"rejection_reason,omitempty" validate:"omitempty,max=1000"`
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// GetForm121Request fetches a Form 121 declaration by request id.
type GetForm121Request struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`
}

// GetCustomerUINRequest fetches a customer's active UIN. TaxYear defaults to
// the current Indian financial year (domain.TaxYearFor(time.Now())) when
// omitted.
type GetCustomerUINRequest struct {
	CustomerID int64  `uri:"customer_id" validate:"required,gt=0"`
	TaxYear    string `form:"tax_year,omitempty" validate:"omitempty,len=6,numeric"`
}

// GetAgentUINRequest fetches an agent's active UIN. TaxYear defaults to
// the current Indian financial year (domain.TaxYearFor(time.Now())) when
// omitted.
type GetAgentUINRequest struct {
	AgentCode string `uri:"agent_code" validate:"required,min=1,max=50"`
	TaxYear   string `form:"tax_year,omitempty" validate:"omitempty,len=6,numeric"`
}

// GetPolicyUINRequest resolves a policy to the UIN of the customer who holds
// it — used by PSWD to populate the UIN placeholder on sanctioned letters.
type GetPolicyUINRequest struct {
	PolicyNumber string `uri:"policy_number" validate:"required"`
	TaxYear      string `form:"tax_year,omitempty" validate:"omitempty,len=6,numeric"`
}

// GetBEIMSOfficeRequest — query of GET /v1/office (beimspolicyissue office
// lookup wrapper, handler/policy_issue_office.go).
type GetBEIMSOfficeRequest struct {
	OfficeID int64 `form:"office_id" validate:"required"`
}

// CheckUINByPANAndOfficeRequest queries UIN existence for a PAN and Office ID.
// OfficeID is used to lookup the deductor TAN via betaxation service.
type CheckUINByPANAndOfficeRequest struct {
	PAN      string `form:"pan" validate:"required"`
	OfficeID int64  `form:"office_id" validate:"required"`
	TaxYear  string `form:"tax_year,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Payment Gateway (PMTGW) Request DTOs
// ─────────────────────────────────────────────────────────────────────────────

// PaymentIndentRequest is the JSON body of POST /v1/payment/sbiepay-indent.
type PaymentIndentRequest struct {
	ApplicationID   int64              `json:"application_id" validate:"required"`
	TransactionID   string             `json:"transaction_id" validate:"required,max=30"`
	TransactionNote string             `json:"transaction_note" validate:"required,max=255"`
	FacilityID      string             `json:"facility_id" validate:"required,max=50"`
	UserID          string             `json:"user_id" validate:"required,max=50"`
	Pincode         string             `json:"pincode,omitempty"`
	GatewayParams   *dto.GatewayParams `json:"gateway_params,omitempty"`
	AppParams       map[string]any     `json:"app_params,omitempty"`
	ProductID       string             `json:"product_id" validate:"required,max=100"`
	AccountHead     map[string]string  `json:"account_head,omitempty"`
	Amount          string             `json:"amount" validate:"required"`
	GSTBreakup      string             `json:"gstbreakup,omitempty"`
	AuthType        string             `json:"authtype,omitempty" validate:"omitempty,oneof=CUSTOM PASSWORD BIOMETRIC OTP"`
	Platform        string             `json:"platform" validate:"required,oneof=INTERNAL EXTERNAL MOBILE WEB KIOSK"`
	NetworkAddress  string             `json:"network_address,omitempty"`
	Gateway         string             `json:"gateway" validate:"required,oneof=SBIEPAY SBIPOS SBIDQR"`
	PaymentChannel  string             `json:"payment_channel" validate:"required,oneof=UPI CARD NB NETBANKING NEFT ALL"`
	// DQR added for Section 6.2 (payment_mode = DQR when gateway = SBIDQR).
	// Mirrored in dto.IndentCreateRequest, the generated validator, and the
	// chk_payment_txn_payment_mode CHECK (migration 041).
	PaymentMode string `json:"payment_mode" validate:"required,oneof=BQR UPI UPIN CC DC NB NEFT DQR ALL"`
}

// ToDTO converts PaymentIndentRequest to dto.IndentCreateRequest.
func (r PaymentIndentRequest) ToDTO() dto.IndentCreateRequest {
	pincode := r.Pincode
	if pincode == "" && r.GatewayParams != nil && r.GatewayParams.Pincode != "" {
		pincode = r.GatewayParams.Pincode
	}
	return dto.IndentCreateRequest{
		ApplicationID:   r.ApplicationID,
		TransactionID:   r.TransactionID,
		TransactionNote: r.TransactionNote,
		FacilityID:      r.FacilityID,
		UserID:          r.UserID,
		Pincode:         pincode,
		GatewayParams:   r.GatewayParams,
		AppParams:       r.AppParams,
		ProductID:       r.ProductID,
		AccountHead:     r.AccountHead,
		Amount:          r.Amount,
		GSTBreakup:      r.GSTBreakup,
		AuthType:        r.AuthType,
		Platform:        r.Platform,
		NetworkAddress:  r.NetworkAddress,
		Gateway:         r.Gateway,
		PaymentChannel:  r.PaymentChannel,
		PaymentMode:     r.PaymentMode,
	}
}

// PaymentStatusCheckRequest is the JSON body of POST /v1/payment/sbiepay-status-check.
type PaymentStatusCheckRequest struct {
	TransactionID string `json:"transaction_id" validate:"required,max=30"`
	IndentID      string `json:"indent_id" validate:"required,max=30"`
	UserID        int64  `json:"user_id,omitempty"`
}

// ─── Section 5 / 7 — service rendered + refund assessment ───────────────────

// PaymentServiceRenderedRequest is the JSON body of
// POST /v1/payment/service-rendered.
//
// This is the write that ARMS an auto-refund: PMTGW streams rows where
// final_status = SUCCESS and service_rendered_status = FALSE. The application
// team calls this once it knows whether the service behind a collection was
// actually delivered.
type PaymentServiceRenderedRequest struct {
	TransactionID string `json:"transaction_id" validate:"required,max=30"`
	IndentID      string `json:"indent_id" validate:"required,max=30"`
	// RENDERED / NOT_RENDERED / PARTIAL. PARTIAL is refund-eligible, so it maps
	// to service_rendered_status = false.
	ServiceRenderedState string `json:"service_rendered_state" validate:"required,oneof=RENDERED NOT_RENDERED PARTIAL"`
	// How much of the collection was actually delivered. Required in practice
	// for PARTIAL — without it there is nothing to compute a partial refund
	// from and the whole collection is treated as refundable.
	ServiceRenderedAmount *float64 `json:"service_rendered_amount,omitempty"`
	ReferenceNumber       string   `json:"reference_number,omitempty"`
	Remarks               string   `json:"remarks,omitempty"`
}

// ToDTO converts PaymentServiceRenderedRequest to dto.ServiceRenderedRequest.
func (r PaymentServiceRenderedRequest) ToDTO() dto.ServiceRenderedRequest {
	return dto.ServiceRenderedRequest{
		TransactionID:         r.TransactionID,
		IndentID:              r.IndentID,
		ServiceRenderedState:  r.ServiceRenderedState,
		ServiceRenderedAmount: r.ServiceRenderedAmount,
		ReferenceNumber:       r.ReferenceNumber,
		Remarks:               r.Remarks,
	}
}

// PaymentRefundAssessmentRequest is the JSON body of
// POST /v1/payment/refund-assessment — this team's refund proposal.
//
// Section 7 allows one proposal plus exactly ONE subsequent attempt. Set
// subsequent = true for the latter; it is accepted only once the PG has
// actually processed the first refund, and its type can only be PARTIAL.
type PaymentRefundAssessmentRequest struct {
	TransactionID    string  `json:"transaction_id" validate:"required,max=30"`
	IndentID         string  `json:"indent_id" validate:"required,max=30"`
	IsRefundEligible bool    `json:"is_refund_eligible"`
	RefundType       string  `json:"refund_type,omitempty" validate:"omitempty,oneof=FULL PARTIAL"`
	RefundAmount     float64 `json:"refund_amount,omitempty"`
	RefundRemarks    string  `json:"refund_remarks,omitempty"`
	Subsequent       bool    `json:"subsequent,omitempty"`
}

// ToDTO converts PaymentRefundAssessmentRequest to dto.RefundAssessmentRequest.
func (r PaymentRefundAssessmentRequest) ToDTO() dto.RefundAssessmentRequest {
	return dto.RefundAssessmentRequest{
		TransactionID:    r.TransactionID,
		IndentID:         r.IndentID,
		IsRefundEligible: r.IsRefundEligible,
		RefundType:       r.RefundType,
		RefundAmount:     r.RefundAmount,
		RefundRemarks:    r.RefundRemarks,
		Subsequent:       r.Subsequent,
	}
}

// PaymentRefundStreamRequest is the JSON body of POST
// /v1/payment/refund-stream — read-only. Returns the Section 7 records due to
// be published to the PG, in the PG's own field names.
type PaymentRefundStreamRequest struct {
	Limit int `json:"limit,omitempty" validate:"omitempty,max=1000"`
}

// PaymentRefundStreamAckRequest is the JSON body of POST
// /v1/payment/refund-stream-ack — stamps streamed_to_pg_at so the next
// refund-stream read skips these rows.
type PaymentRefundStreamAckRequest struct {
	TransactionID string `json:"transaction_id" validate:"required,max=30"`
	IndentID      string `json:"indent_id" validate:"required,max=30"`
}

// PaymentCallbackRequest is the JSON body PMTGW POSTs to /v1/payment/callback.
// final_status also accepts FAIL and ABORT: that is what PMTGW actually sends for a
// failed / cancelled payment (seen in its status-check answers); ToDTO maps them to FAILED.
type PaymentCallbackRequest struct {
	ApplicationID              int64  `json:"application_id" validate:"required"`
	TransactionID              string `json:"transaction_id" validate:"required,max=30"`
	IndentID                   string `json:"indent_id" validate:"required,max=30"`
	FinalStatus                string `json:"final_status" validate:"required,oneof=SUCCESS FAILED PENDING FAIL ABORT"`
	SubStatus                  string `json:"sub_status,omitempty"`
	StatusDescription          string `json:"status_description,omitempty"`
	TransactionProcessedAmount string `json:"transaction_processed_amount,omitempty"`
	RRN                        string `json:"rrn,omitempty"`
	ARN                        string `json:"arn,omitempty"`
	BankTransactionID          string `json:"bank_transaction_id,omitempty"`
	CIN                        string `json:"cin,omitempty"`
	SharedSecret               string `json:"shared_secret,omitempty"`
	UserID                     int64  `json:"user_id,omitempty"`

	// Section 3 fields the callback carries. Optional and unvalidated — the
	// generated validator only walks tagged fields, so these need no
	// regeneration to be accepted.
	IndentStatusDetails    string `json:"indent_status_details,omitempty"`
	InterimStatus          string `json:"interim_status,omitempty"`
	Currency               string `json:"currency,omitempty"`
	ReferenceNumber        string `json:"reference_number,omitempty"`
	TransactionProcessedAt string `json:"transaction_processed_at,omitempty"`
	IndentUpdatedAt        string `json:"indent_updated_at,omitempty"`
}

// ToDTO converts PaymentCallbackRequest to dto.CallbackPayload.
func (r PaymentCallbackRequest) ToDTO() dto.CallbackPayload {
	return dto.CallbackPayload{
		ApplicationID:              r.ApplicationID,
		TransactionID:              r.TransactionID,
		IndentID:                   r.IndentID,
		FinalStatus:                dto.NormalizeFinalStatus(r.FinalStatus),
		SubStatus:                  r.SubStatus,
		StatusDescription:          r.StatusDescription,
		TransactionProcessedAmount: r.TransactionProcessedAmount,
		RRN:                        r.RRN,
		ARN:                        r.ARN,
		BankTransactionID:          r.BankTransactionID,
		CIN:                        r.CIN,
		SharedSecret:               r.SharedSecret,
		IndentStatusDetails:        r.IndentStatusDetails,
		InterimStatus:              r.InterimStatus,
		Currency:                   r.Currency,
		ReferenceNumber:            r.ReferenceNumber,
		TransactionProcessedAt:     r.TransactionProcessedAt,
		IndentUpdatedAt:            r.IndentUpdatedAt,
	}
}

// ─── Billing Method / Billing Frequency change (migration 044) ─────────────
//
// The customer-portal billing changes are fronted by this service and gated
// behind a sequential mobile-OTP → email-OTP two-factor step before the
// payload is forwarded to Policy Management (docs/BILLING_CHANGE_2FA.md).

// InitiateBillingChangeRequest is the JSON payload that opens a billing method
// or billing frequency change request. The Policy Management contract fields
// are accepted as-is so the handler can forward them unchanged after 2FA.
type InitiateBillingChangeRequest struct {
	CustomerID int64 `json:"customer_id" validate:"required,gt=0"`

	// ChangeType selects the journey: BILLING_METHOD | BILLING_FREQUENCY.
	ChangeType string `json:"change_type" validate:"required,oneof=BILLING_METHOD BILLING_FREQUENCY"`

	// PolicyNumber is the policy the change applies to. Must be mapped to the
	// customer in policy_customer_mapping.
	PolicyNumber string `json:"policy_number" validate:"required,min=1,max=30"`

	// Channel is the originating channel (CP for the customer portal).
	Channel string `json:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`

	// RequestedMethod is required for BILLING_METHOD: CASH | PAY_RECOVERY.
	RequestedMethod string `json:"requested_method,omitempty" validate:"omitempty,oneof=CASH PAY_RECOVERY"`

	// PayRecoveryCategory is the pay-recovery category (Policy Management enum
	// pay_recovery_category_enum): DOP | SP_GROUP | OTHER. Optional; forwarded
	// only with requested_method=PAY_RECOVERY.
	PayRecoveryCategory string `json:"pay_recovery_category,omitempty" validate:"omitempty,oneof=DOP SP_GROUP OTHER"`

	// RequestedFrequency is required for BILLING_FREQUENCY.
	RequestedFrequency string `json:"requested_frequency,omitempty" validate:"omitempty,oneof=MONTHLY QUARTERLY HALF_YEARLY YEARLY"`

	// Policy Management pass-through fields (optional; forwarded when set).
	OrganizationName string  `json:"organization_name,omitempty" validate:"omitempty,max=50"`
	EmployeeID       *int64  `json:"employee_id,omitempty" validate:"omitempty,gt=0"`
	GroupCode        string  `json:"group_code,omitempty" validate:"omitempty,max=30"`
	EmployerCode     string  `json:"employer_code,omitempty" validate:"omitempty,max=30"`
	IndexingOfficeID *int64  `json:"indexing_office_id,omitempty" validate:"omitempty,gt=0"`
	CPCOfficeID      *int64  `json:"cpc_office_id,omitempty" validate:"omitempty,gt=0"`
	Pincode          string  `json:"pincode,omitempty" validate:"omitempty,len=6,numeric"`
	Remarks          *string `json:"remarks,omitempty" validate:"omitempty,max=1000"`
}

// ConfirmBillingChangeRequest submits the OTP for the step currently in
// progress (mobile first, then email). One endpoint serves both factors.
type ConfirmBillingChangeRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`
	OTP       string `json:"otp" validate:"required,len=6,numeric"`

	// UpdatedBy is optional; honoured only when the request's channel is IMS
	// (the IMS user acting). Otherwise — CP and every other channel — the
	// customer id is recorded. Written to service_request.updated_by.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// BillingChangeStatusRequest reads the request status + 2FA step.
type BillingChangeStatusRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`
}

// ─── Policy Assignment / Re-assignment (migration 045) ─────────────────────
//
// The customer-portal assignment / re-assignment submission is fronted by this
// service and gated behind the same sequential mobile-OTP → email-OTP two-factor
// step as the billing journey before the payload is forwarded to Policy
// Management POST /api/v1/assignments (docs/ASSIGNMENT_2FA.md).
//
// The request body is the Policy Management contract the portal used to post
// directly (request_meta / policy_details / service_data / documents /
// assignee_* / assignment_type) plus the top-level customer_id and channel this
// service needs. The handler re-stamps request_meta (service_type,
// request_channel, created_by, timestamp) from the validated fields and
// forwards the rest unchanged after 2FA.

// AssignmentRequestMeta mirrors Policy Management's request_meta object.

// InitiateAssignmentRequest is the JSON payload that opens a policy assignment
// / re-assignment request.
type InitiateAssignmentRequest struct {
	CustomerID int64 `json:"customer_id" validate:"required,gt=0"`

	// Channel is the originating channel (CP for the customer portal). Defaults
	// to CP when omitted.
	Channel string `json:"channel,omitempty" validate:"omitempty,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	RequestMeta   AssignmentRequestMeta   `json:"request_meta"`
	PolicyDetails AssignmentPolicyDetails `json:"policy_details"`
	ServiceData   AssignmentServiceData   `json:"service_data"`
	Documents     []AssignmentDocument    `json:"documents"`

	MissingDocumentFlag bool     `json:"missing_document_flag"`
	MissingDocuments    []string `json:"missing_documents"`

	// AssignmentType selects the variant: ABSOLUTE | REASSIGNMENT.
	AssignmentType string `json:"assignment_type" validate:"required,oneof=ABSOLUTE REASSIGNMENT"`
	AssigneeName   string `json:"assignee_name" validate:"required,min=1,max=100"`
	// AssigneeType is individual | company | trust | bank (case-insensitive;
	// forwarded lower-cased as Policy Management expects).
	AssigneeType string `json:"assignee_type" validate:"required,oneof=individual company trust bank"`
	AssignorID   string `json:"assignor_id,omitempty" validate:"omitempty,max=50"`
	AssigneeID   string `json:"assignee_id,omitempty" validate:"omitempty,max=50"`
}

// ConfirmAssignmentRequest submits the OTP for the step currently in progress
// (mobile first, then email). One endpoint serves both factors.
type ConfirmAssignmentRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`
	OTP       string `json:"otp" validate:"required,len=6,numeric"`

	// UpdatedBy is optional; honoured only when the request's channel is IMS
	// (the IMS user acting). Otherwise — CP and every other channel — the
	// customer id is recorded. Written to service_request.updated_by.
	UpdatedBy *int64 `json:"updated_by,omitempty"`
}

// AssignmentStatusRequest reads the request status + 2FA step.
type AssignmentStatusRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`
}

// ─── Policy Assignment / Re-assignment (migration 045) ─────────────────────
//
// The customer-portal assignment / re-assignment submission is fronted by this
// service and gated behind the same sequential mobile-OTP → email-OTP two-factor
// step as the billing journey before the payload is forwarded to Policy
// Management POST /api/v1/assignments (docs/ASSIGNMENT_2FA.md).
//
// The request body is the Policy Management contract the portal used to post
// directly (request_meta / policy_details / service_data / documents /
// assignee_* / assignment_type) plus the top-level customer_id and channel this
// service needs. The handler re-stamps request_meta (service_type,
// request_channel, created_by, timestamp) from the validated fields and
// forwards the rest unchanged after 2FA.

// AssignmentRequestMeta mirrors Policy Management's request_meta object.
type AssignmentRequestMeta struct {
	// ServiceType is derived from assignment_type (ASSIGNMENT | REASSIGNMENT);
	// a value sent by the caller is overwritten.
	ServiceType      string `json:"service_type,omitempty"`
	RequestChannel   string `json:"request_channel,omitempty"`
	CreatedBy        int64  `json:"created_by,omitempty"`
	OfficeID         *int64 `json:"office_id,omitempty"`
	OfficeName       string `json:"office_name,omitempty"`
	IndexingOfficeID *int64 `json:"indexing_office_id,omitempty"`
	Timestamp        string `json:"timestamp,omitempty"`
	Remarks          string `json:"remarks,omitempty"`
}

// AssignmentPolicyDetails mirrors Policy Management's policy_details object.
type AssignmentPolicyDetails struct {
	PolicyNumber string `json:"policy_number"`
	CustomerID   string `json:"customer_id,omitempty"`
	CustomerName string `json:"customer_name,omitempty"`
	ProductName  string `json:"product_name,omitempty"`
}

// AssignmentServiceData mirrors Policy Management's service_data object.
type AssignmentServiceData struct {
	RequestedAmount float64 `json:"requested_amount"`
	Purpose         string  `json:"purpose,omitempty"`
}

// AssignmentDocument mirrors one entry of Policy Management's documents array.
type AssignmentDocument struct {
	DocumentID   string `json:"document_id,omitempty"`
	DocumentType string `json:"document_type,omitempty"`
	Submitted    bool   `json:"submitted"`
	Status       string `json:"status,omitempty"`
}

type InitiateManualMobileChangeRequest struct {
	CustomerID   int64   `form:"customer_id" validate:"required,gt=0"`
	PolicyNumber *string `form:"policy_number,omitempty" validate:"omitempty,min=1,max=30"`

	// NewMobileNumber is the 10-digit number requested by the customer. The
	// data-entry operator may correct it before QC.
	NewMobileNumber string `form:"new_mobile_number" validate:"required,len=10,numeric"`

	// Channel is the originating channel. CP uploads documents at creation and
	// skips data-entry; IMSCPC (and the others) upload at the data-entry stage.
	Channel string `form:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`

	// OfficeID is the 8-digit servicing office code (required — manual journey).
	OfficeID *int64 `form:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`

	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty" validate:"omitempty,max=500"`
}

// ToDomain converts the HTTP request into the domain ServiceRequest +
// MobileChangeDetail pair, mirroring InitiateBankDetailRequest.ToDomain().
func (r InitiateManualMobileChangeRequest) ToDomain() (domain.ServiceRequest, domain.MobileChangeDetail) {
	sr := domain.ServiceRequest{
		CustomerID:   r.CustomerID,
		PolicyNumber: r.PolicyNumber,
		RequestType:  "MOBILE_CHANGE",
		AuthMethod:   "MANUAL",
		Channel:      r.Channel,
		OfficeID:     r.OfficeID,
		Status:       "CREATED",
	}
	d := domain.MobileChangeDetail{
		NewMobileNumber: r.NewMobileNumber,
	}
	return sr, d
}

// InitiateManualEmailChangeRequest is the multipart payload that opens a manual
// (no-OTP) email-change request.
type InitiateManualEmailChangeRequest struct {
	CustomerID   int64   `form:"customer_id" validate:"required,gt=0"`
	PolicyNumber *string `form:"policy_number,omitempty" validate:"omitempty,min=1,max=30"`

	// NewEmail is the address requested by the customer. The data-entry operator
	// may correct it before QC.
	NewEmail string `form:"new_email" validate:"required,email,max=255"`

	Channel string `form:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`

	OfficeID *int64 `form:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`

	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty" validate:"omitempty,max=500"`
}

// ToDomain converts the HTTP request into the domain ServiceRequest +
// EmailChangeDetail pair.
func (r InitiateManualEmailChangeRequest) ToDomain() (domain.ServiceRequest, domain.EmailChangeDetail) {
	sr := domain.ServiceRequest{
		CustomerID:   r.CustomerID,
		PolicyNumber: r.PolicyNumber,
		RequestType:  "EMAIL_CHANGE",
		AuthMethod:   "MANUAL",
		Channel:      r.Channel,
		OfficeID:     r.OfficeID,
		Status:       "CREATED",
	}
	d := domain.EmailChangeDetail{
		NewEmail: r.NewEmail,
	}
	return sr, d
}

// ─────────────────────────────────────────────────────────────────────────────
// Data entry
// ─────────────────────────────────────────────────────────────────────────────

// ManualMobileChangeDataEntryRequest is the multipart payload for the mobile
// data-entry step (office selection + supporting documents). The optional
// new_mobile_number lets the operator correct the value captured at indexing.
type ManualMobileChangeDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// NewMobileNumber, when supplied, replaces the captured value.
	NewMobileNumber *string `form:"new_mobile_number,omitempty" validate:"omitempty,len=10,numeric"`
	Description     *string `form:"description,omitempty" validate:"omitempty,max=500"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// ManualEmailChangeDataEntryRequest is the multipart payload for the email
// data-entry step. The optional new_email lets the operator correct the value
// captured at indexing.
type ManualEmailChangeDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,min=1,max=50"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// NewEmail, when supplied, replaces the captured value.
	NewEmail    *string `form:"new_email,omitempty" validate:"omitempty,email,max=255"`
	Description *string `form:"description,omitempty" validate:"omitempty,max=500"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// QC review / approval (shared by the mobile and email journeys)
// ─────────────────────────────────────────────────────────────────────────────

// QCReviewContactChangeRequest is the JSON payload for the QC review of a
// manual mobile / email change. Signals the workflow with qc_decision.
type QCReviewContactChangeRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,min=1,max=50"`
	Decision         string   `json:"decision" validate:"required,oneof=FORWARD SEND_BACK"`
	ReviewedBy       int64    `json:"reviewed_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// ApproveContactChangeRequest is the JSON payload for the approval of a manual
// mobile / email change. Signals the workflow with approval_decision.
type ApproveContactChangeRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,min=1,max=50"`
	Decision         string   `json:"decision" validate:"required,oneof=APPROVE REJECT"`
	ApprovedBy       int64    `json:"approved_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
	RejectionReason  *string  `json:"rejection_reason,omitempty" validate:"omitempty,max=1000"`
	MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Manual PAN Change (migration 063)
// CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
// CP uploads documents at indexing (data entry skipped); IMS / IMSCPC and the
// other channels upload them at the data-entry stage.
// ─────────────────────────────────────────────────────────────────────────────

// InitiateManualPANChangeRequest is the multipart payload that opens a manual
// PAN change request (indexing).
type InitiateManualPANChangeRequest struct {
	CustomerID   int64   `form:"customer_id" validate:"required,gt=0"`
	PolicyNumber *string `form:"policy_number,omitempty" validate:"omitempty,min=1,max=30"`

	// NewPAN is the PAN requested by the customer (format AAAAA9999A). The
	// data-entry operator may correct it before QC.
	NewPAN string `form:"new_pan" validate:"required,len=10"`

	// Channel is the originating channel. CP uploads documents at creation and
	// skips data entry; IMS / IMSCPC (and the others) upload at data entry.
	Channel string `form:"channel" validate:"required,oneof=IMSCPC IMS CP AP DAK_SEWA WEBSITE AA"`

	// CreatedBy is optional; honoured only for channel=IMS, where it is the IMS
	// user id persisted as created_by (service_request + detail). Other channels
	// keep created_by = customer id.
	CreatedBy *int64 `form:"created_by,omitempty" json:"created_by,omitempty"`

	// OfficeID is the 8-digit servicing office code (required — manual journey).
	OfficeID *int64 `form:"office_id,omitempty" validate:"omitempty,min=10000000,max=99999999"`

	File         []*multipart.FileHeader `form:"file" validate:"omitempty"`
	DocumentType string                  `form:"document_type" validate:"omitempty"`
	UploadedBy   string                  `form:"uploaded_by" validate:"omitempty"`
	Description  *string                 `form:"description,omitempty" validate:"omitempty,max=500"`
}

// ToDomain converts the HTTP request into the domain ServiceRequest +
// PANChangeDetail pair.
func (r InitiateManualPANChangeRequest) ToDomain() (domain.ServiceRequest, domain.PANChangeDetail) {
	sr := domain.ServiceRequest{
		CustomerID:   r.CustomerID,
		PolicyNumber: r.PolicyNumber,
		RequestType:  domain.PANChangeRequestType,
		AuthMethod:   "MANUAL",
		Channel:      r.Channel,
		OfficeID:     r.OfficeID,
		Status:       "CREATED",
	}
	d := domain.PANChangeDetail{
		NewPAN:              domain.NormalizePAN(r.NewPAN),
		PANValidationStatus: domain.PANValidationNotValidated,
	}
	return sr, d
}

// PANChangeDataEntryRequest is the multipart payload for the PAN change
// data-entry step (office selection + supporting documents). The optional
// new_pan lets the operator correct the PAN captured at indexing.
type PANChangeDataEntryRequest struct {
	RequestID string `uri:"request_id" validate:"required,uuid"`

	// UpdatedBy is optional; honoured when the request's channel is IMS (the IMS
	// user doing data entry). CP records the customer id; other channels
	// uploaded_by. Written to service_request.updated_by + audit performed_by.
	UpdatedBy *int64 `form:"updated_by,omitempty" json:"updated_by,omitempty"`

	OfficeID     int64                   `form:"office_id" validate:"required,min=10000000,max=99999999"`
	File         []*multipart.FileHeader `form:"file" validate:"required,min=1"`
	DocumentType string                  `form:"document_type" validate:"required"`
	UploadedBy   string                  `form:"uploaded_by" validate:"required"`

	// NewPAN, when supplied, replaces the PAN captured at indexing.
	NewPAN      *string `form:"new_pan,omitempty" validate:"omitempty,len=10"`
	Description *string `form:"description,omitempty" validate:"omitempty,max=500"`

	// MissingDocuments lists the documents the customer has not yet provided
	// (comma-separated or repeated field); remarks are optional operator notes.
	MissingDocuments []string `form:"missing_documents,omitempty"`
	Remarks          *string  `form:"remarks,omitempty"`
}

// QCReviewPANChangeRequest is the JSON payload for the QC review of a manual
// PAN change. Signals the workflow with qc_decision.
// FORWARD → PENDING_APPROVAL; SEND_BACK → PENDING_DOCUMENTS (missing_documents required).
type QCReviewPANChangeRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,uuid"`
	Decision         string   `json:"decision" validate:"required,oneof=FORWARD SEND_BACK"`
	ReviewedBy       int64    `json:"reviewed_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty"`
	MissingDocuments []string `json:"missing_documents,omitempty"` // required when Decision=SEND_BACK
}

// ApprovePANChangeRequest is the JSON payload for the approval of a manual PAN
// change. Signals the workflow with approval_decision.
// APPROVE → COMPLETED (PAN applied); REJECT → REJECTED (rejection_reason
// required); SEND_BACK → PENDING_DOCUMENTS (missing_documents required).
type ApprovePANChangeRequest struct {
	RequestID        string   `uri:"request_id" validate:"required,uuid"`
	Decision         string   `json:"decision" validate:"required,oneof=APPROVE REJECT SEND_BACK"`
	ApprovedBy       int64    `json:"approved_by" validate:"required"`
	Remarks          *string  `json:"remarks,omitempty"`
	RejectionReason  *string  `json:"rejection_reason,omitempty"`  // required when Decision=REJECT
	MissingDocuments []string `json:"missing_documents,omitempty"` // required when Decision=SEND_BACK
}

// PaymentTransactionListRequest is the query-string body for
// GET /v1/payment/transactions.
type PaymentTransactionListRequest struct {
	UserID string `form:"user_id" validate:"required"`
	// Month is "YYYY-MM", e.g. "2026-12".  Defaults to the current IST month
	// when omitted.
	Month string `form:"month" validate:"omitempty,len=7"`
}

// AccountInquiryRequest — path of GET /v1/crm/core-banking/accounts/:account_number.
// AccountNumber must be 9 to 18 digits (matches the frontend contract).
type AccountInquiryRequest struct {
	AccountNumber string `uri:"account_number" validate:"required,numeric,min=9,max=18"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Customer details update — PUT /v1/policyissue/customer/editdetails
// Customer contact update — PUT /v1/policyissue/customer/editcontact
// ─────────────────────────────────────────────────────────────────────────────

// UpdateCustomerDetailsRequest is the body of PUT /v1/policyissue/customer/editdetails
// (name, date of birth, gender, Aadhaar, PAN; mobile and e-mail go to
// editcontact).
//
// A blank edited_* value counts as not sent. What is written depends on the
// flags (see handler/customer_details_update.go):
//
//   - is_dob_editable false (or Policy Issue says not editable) -> nothing is
//     changed;
//   - eKYC false -> every edited_* field sent is upserted;
//   - eKYC true  -> only edited_pan is upserted; any other field sent is
//     ignored with a warning.
//
// eKYC is taken from customer_core.customer_identity, not from ekyc_flag; the
// flag is only compared with the record and a warning is returned when they
// differ. edited_name is the full name: first word -> first_name, last word ->
// last_name, any words between -> middle_name (a one-word name clears middle
// and last name).
type UpdateCustomerDetailsRequest struct {
	CustomerID    string `json:"customer_id" validate:"required"`
	IsDOBEditable *bool  `json:"is_dob_editable" validate:"required"`
	EKYCFlag      string `json:"ekyc_flag,omitempty"` // true/false (also Y/N, 1/0)
	EditedName    string `json:"edited_name,omitempty"`
	EditedAadhar  string `json:"edited_aadhar,omitempty"`
	EditedPAN     string `json:"edited_pan,omitempty"`
	EditedDOB     string `json:"edited_dob,omitempty"`    // YYYY-MM-DD
	EditedGender  string `json:"edited_gender,omitempty"` // MALE, FEMALE or OTHER
	// UpdatedBy is the caller's user id (route UserId); recorded as updated_by.
	UpdatedBy string `json:"updated_by,omitempty"`
}

// UpdateCustomerContactRequest is the body of PUT /v1/policyissue/customer/editcontact
// (mobile and e-mail). Same gate as editdetails: is_dob_editable false, or
// Policy Issue saying not editable, changes nothing. eKYC does not restrict
// these fields; ekyc_flag is only compared with the record.
type UpdateCustomerContactRequest struct {
	CustomerID    string `json:"customer_id" validate:"required"`
	IsDOBEditable *bool  `json:"is_dob_editable" validate:"required"`
	EKYCFlag      string `json:"ekyc_flag,omitempty"` // true/false (also Y/N, 1/0)
	EditedMobile  string `json:"edited_mobile,omitempty"`
	EditedEmail   string `json:"edited_email,omitempty"`
	// UpdatedBy is the caller's user id (route UserId); recorded as updated_by.
	UpdatedBy string `json:"updated_by,omitempty"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Customer DOB + gender match — POST /v1/customer/dob-gender/match
// ─────────────────────────────────────────────────────────────────────────────

// MatchCustomerDOBGenderRequest is the body of POST /v1/customer/dob-gender/match.
// The reply says whether both the date of birth (YYYY-MM-DD) and the gender
// match the customer's record.
type MatchCustomerDOBGenderRequest struct {
	CustomerID  int64  `json:"customer_id" validate:"required"`
	DateOfBirth string `json:"date_of_birth" validate:"required"`
	Gender      string `json:"gender" validate:"required"`
	// UserID is the caller (route UserId).
	UserID int64 `json:"user_id,omitempty"`
}
