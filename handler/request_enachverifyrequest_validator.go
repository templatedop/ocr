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
	// ErrNilEnachVerifyRequest is returned when the EnachVerifyRequest is nil.
	ErrNilEnachVerifyRequest = errors.New("input EnachVerifyRequest is nil")

	// ErrEnachVerifyRequestRefNoRequiredValidation is returned when the RefNo is required but not provided.
	ErrEnachVerifyRequestRefNoRequiredValidation = govaliderrors.ValidationError{Reason: "field RefNo is required", Path: "EnachVerifyRequest.RefNo", Type: "required"}

	// ErrEnachVerifyRequestRefNoMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 50.
	ErrEnachVerifyRequestRefNoMaxLengthValidation = govaliderrors.ValidationError{Reason: "field RefNo must have a maximum length of 50", Path: "EnachVerifyRequest.RefNo", Type: "maxlength"}
)

// ValidateEnachVerifyRequest performs the structural validation for
// POST /v1/enach/mandate/verify.
func ValidateEnachVerifyRequest(t *EnachVerifyRequest) error {
	if t == nil {
		return ErrNilEnachVerifyRequest
	}

	var errs govaliderrors.ValidationErrors

	if t.RefNo == "" {
		err := ErrEnachVerifyRequestRefNoRequiredValidation
		err.Value = t.RefNo
		errs = append(errs, err)
	} else if utf8.RuneCountInString(t.RefNo) > 50 {
		err := ErrEnachVerifyRequestRefNoMaxLengthValidation
		err.Value = t.RefNo
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

var _ govalid.Validator = (*EnachVerifyRequest)(nil)

// Validate implements govalid.Validator.
func (t *EnachVerifyRequest) Validate() error {
	return ValidateEnachVerifyRequest(t)
}
