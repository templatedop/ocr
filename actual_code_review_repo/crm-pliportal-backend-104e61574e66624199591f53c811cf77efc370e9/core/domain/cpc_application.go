package domain

import (
	"encoding/json"
	"time"
)

// CPCApplication — pending application awaiting CPC operator review
type CPCApplication struct {
	ApplicationID     int64     `json:"application_id" db:"application_id"`
	ApplicationNumber string    `json:"application_number" db:"application_number"`
	IdempotencyKey    string    `json:"idempotency_key" db:"idempotency_key"`
	WorkflowID        string    `json:"workflow_id" db:"workflow_id"`
	WorkflowRunID     string    `json:"workflow_run_id" db:"workflow_run_id"`
	Status            string    `json:"status" db:"status"`
	ProductType       string    `json:"product_type" db:"product_type"`

	FirstName     string    `json:"first_name" db:"first_name"`
	MiddleName    *string   `json:"middle_name,omitempty" db:"middle_name"`
	LastName      *string   `json:"last_name,omitempty" db:"last_name"`
	DateOfBirth   time.Time `json:"date_of_birth" db:"date_of_birth"`
	Gender        string    `json:"gender" db:"gender"`
	AadhaarMasked *string   `json:"aadhaar_masked,omitempty" db:"aadhaar_masked"`
	PANMasked     *string   `json:"pan_masked,omitempty" db:"pan_masked"`

	Payload json.RawMessage `json:"payload" db:"payload"`

	IDProofObjectKey         string  `json:"id_proof_object_key" db:"id_proof_object_key"`
	IDProofDocumentType      string  `json:"id_proof_document_type" db:"id_proof_document_type"`
	IDProofFileName          string  `json:"id_proof_file_name" db:"id_proof_file_name"`
	IDProofMimeType          string  `json:"id_proof_mime_type" db:"id_proof_mime_type"`
	IDProofSizeBytes         *int    `json:"id_proof_size_bytes,omitempty" db:"id_proof_size_bytes"`
	AddressProofObjectKey    string  `json:"address_proof_object_key" db:"address_proof_object_key"`
	AddressProofDocumentType string  `json:"address_proof_document_type" db:"address_proof_document_type"`
	AddressProofFileName     string  `json:"address_proof_file_name" db:"address_proof_file_name"`
	AddressProofMimeType     string  `json:"address_proof_mime_type" db:"address_proof_mime_type"`
	AddressProofSizeBytes    *int    `json:"address_proof_size_bytes,omitempty" db:"address_proof_size_bytes"`

	CustomerID       *int64     `json:"customer_id,omitempty" db:"customer_id"`
	ReviewedBy       *int64     `json:"reviewed_by,omitempty" db:"reviewed_by"`
	ReviewedAt       *time.Time `json:"reviewed_at,omitempty" db:"reviewed_at"`
	ReviewNotes      *string    `json:"review_notes,omitempty" db:"review_notes"`
	RejectionReason  *string    `json:"rejection_reason,omitempty" db:"rejection_reason"`
	SubmittedAt      time.Time  `json:"submitted_at" db:"submitted_at"`
	DecisionDeadline time.Time  `json:"decision_deadline" db:"decision_deadline"`
	CreatedAt        time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at" db:"updated_at"`
}
