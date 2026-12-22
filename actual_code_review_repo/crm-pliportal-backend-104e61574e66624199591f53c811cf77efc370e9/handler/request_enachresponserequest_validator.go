// Hand-written to match govalid's generated contract — see
// request_enachinitiaterequest_validator.go for why.
package handler

import (
	"errors"
	"unicode/utf8"

	govalid "gitlab.cept.gov.in/it-2.0-common/n-api-validation"
	govaliderrors "gitlab.cept.gov.in/it-2.0-common/n-api-validation/validation/errors"
)

var (
	// ErrNilEnachResponseRequest is returned when the EnachResponseRequest is nil.
	ErrNilEnachResponseRequest = errors.New("input EnachResponseRequest is nil")

	// ErrEnachResponseRequestEncDataRequiredValidation is returned when the EncData is required but not provided.
	ErrEnachResponseRequestEncDataRequiredValidation = govaliderrors.ValidationError{Reason: "field EncData is required", Path: "EnachResponseRequest.EncData", Type: "required"}

	// ErrEnachResponseRequestMerchantCodeMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 30.
	ErrEnachResponseRequestMerchantCodeMaxLengthValidation = govaliderrors.ValidationError{Reason: "field MerchantCode must have a maximum length of 30", Path: "EnachResponseRequest.MerchantCode", Type: "maxlength"}
)

// ValidateEnachResponseRequest performs the structural validation for
// POST /v1/enach/mandate/response.
//
// Deliberately minimal: everything of substance is inside the encrypted
// encdata, and it is validated by decrypting it and verifying the MD5 checksum
// in the activity. Nothing in this request body is trusted (see the trust model
// in enach_response.go).
func ValidateEnachResponseRequest(t *EnachResponseRequest) error {
	if t == nil {
		return ErrNilEnachResponseRequest
	}

	var errs govaliderrors.ValidationErrors

	if t.EncData == "" {
		err := ErrEnachResponseRequestEncDataRequiredValidation
		// The ciphertext is not echoed back into the error.
		errs = append(errs, err)
	}

	if utf8.RuneCountInString(t.MerchantCode) > 30 {
		err := ErrEnachResponseRequestMerchantCodeMaxLengthValidation
		err.Value = t.MerchantCode
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

var _ govalid.Validator = (*EnachResponseRequest)(nil)

// Validate implements govalid.Validator.
func (t *EnachResponseRequest) Validate() error {
	return ValidateEnachResponseRequest(t)
}
