// Package handler — SBI e-Mandate (NPCI e-NACH) request payloads
// (migration 038). Split into its own file, like request_payment.go, to stay
// inside the 500-line-per-file rule.
package handler

import "customer-service/core/dto"

// EnachInitiateRequest is the JSON body of POST /v1/enach/mandate/initiate.
//
// Embeds dto.EnachInitiateRequest so the HTTP shape and the value the activity
// validates are the same type — no re-mapping between layers.
//
// Field-level `validate` tags give fast, cheap rejection at the edge. They are
// NOT the real enforcement: domain.ValidateMandateInput re-checks everything
// server-side, including the cross-field rules (amount_type vs which amount is
// present, SeqTp vs Frqcy, date ordering) that tags cannot express.
type EnachInitiateRequest struct {
	dto.EnachInitiateRequest
}

// EnachResponseRequest is the body our Next.js return-URL route relays.
//
// Deliberately just the two opaque values SBI posts. The route handler holds no
// key and decrypts nothing (plan §7.3); everything meaningful is inside encdata
// and is validated here, in the backend, after decryption.
//
// This endpoint is NOT customer-authenticated: SBI's cross-site POST does not
// carry SameSite=Lax session cookies, so the transaction is identified by the
// ref_no found inside the decrypted, checksum-verified payload — never by a
// session. Authenticity comes from the AES key and the MD5 checksum, both of
// which only SBI and this service hold.
type EnachResponseRequest struct {
	MerchantCode string `json:"merchant_code" validate:"omitempty,max=30"`
	EncData      string `json:"encdata" validate:"required"`
}

// EnachVerifyRequest is the body of POST /v1/enach/mandate/verify — an
// on-demand Double Verification / status enquiry, used by the status page's
// polling loop.
type EnachVerifyRequest struct {
	RefNo string `json:"ref_no" validate:"required,min=1,max=50"`
}

// EnachListRequest is the query for GET /v1/enach/mandates.
type EnachListRequest struct {
	CustomerID   int64   `form:"customer_id" validate:"required,gt=0"`
	Status       *string `form:"status" validate:"omitempty,max=24"`
	PolicyNumber *string `form:"policy_number" validate:"omitempty,max=50"`
	// RegisteredOnly restricts the list to mandates that are actually live
	// (SUCCESS + VERIFIED) — what the mandate register screen wants.
	RegisteredOnly *bool `form:"registered_only"`
	Limit          *int  `form:"limit" validate:"omitempty,gt=0,lte=200"`
}

// EnachGetRequest is the path parameter for GET /v1/enach/mandate/{ref_no}.
type EnachGetRequest struct {
	RefNo string `uri:"ref_no" validate:"required,min=1,max=50"`
}
