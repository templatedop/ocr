package domain

import "time"

// CustomerKYC — KYC verification record for an approved customer
type CustomerKYC struct {
	KYCID                    int64      `json:"kyc_id" db:"kyc_id"`
	CustomerID               int64      `json:"customer_id" db:"customer_id"`
	ApplicationID            int64      `json:"application_id" db:"application_id"`
	Status                   string     `json:"status" db:"status"`
	IDProofObjectKey         string     `json:"id_proof_object_key" db:"id_proof_object_key"`
	IDProofDocumentType      string     `json:"id_proof_document_type" db:"id_proof_document_type"`
	IDProofFileName          string     `json:"id_proof_file_name" db:"id_proof_file_name"`
	IDProofMimeType          string     `json:"id_proof_mime_type" db:"id_proof_mime_type"`
	AddressProofObjectKey    string     `json:"address_proof_object_key" db:"address_proof_object_key"`
	AddressProofDocumentType string     `json:"address_proof_document_type" db:"address_proof_document_type"`
	AddressProofFileName     string     `json:"address_proof_file_name" db:"address_proof_file_name"`
	AddressProofMimeType     string     `json:"address_proof_mime_type" db:"address_proof_mime_type"`
	ReviewedBy               *int64     `json:"reviewed_by,omitempty" db:"reviewed_by"`
	ReviewedAt               *time.Time `json:"reviewed_at,omitempty" db:"reviewed_at"`
	ReviewNotes              *string    `json:"review_notes,omitempty" db:"review_notes"`
	CreatedAt                time.Time  `json:"created_at" db:"created_at"`
	UpdatedAt                time.Time  `json:"updated_at" db:"updated_at"`
}
