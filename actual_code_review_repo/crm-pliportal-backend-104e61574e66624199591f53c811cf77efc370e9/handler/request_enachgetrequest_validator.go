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
	// ErrNilEnachGetRequest is returned when the EnachGetRequest is nil.
	ErrNilEnachGetRequest = errors.New("input EnachGetRequest is nil")

	// ErrEnachGetRequestRefNoRequiredValidation is returned when the RefNo is required but not provided.
	ErrEnachGetRequestRefNoRequiredValidation = govaliderrors.ValidationError{Reason: "field RefNo is required", Path: "EnachGetRequest.RefNo", Type: "required"}

	// ErrEnachGetRequestRefNoMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 50.
	ErrEnachGetRequestRefNoMaxLengthValidation = govaliderrors.ValidationError{Reason: "field RefNo must have a maximum length of 50", Path: "EnachGetRequest.RefNo", Type: "maxlength"}
)

// ValidateEnachGetRequest performs the structural validation for
// GET /v1/enach/mandate/{ref_no}.
func ValidateEnachGetRequest(t *EnachGetRequest) error {
	if t == nil {
		return ErrNilEnachGetRequest
	}

	var errs govaliderrors.ValidationErrors

	if t.RefNo == "" {
		err := ErrEnachGetRequestRefNoRequiredValidation
		err.Value = t.RefNo
		errs = append(errs, err)
	} else if utf8.RuneCountInString(t.RefNo) > 50 {
		err := ErrEnachGetRequestRefNoMaxLengthValidation
		err.Value = t.RefNo
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

var _ govalid.Validator = (*EnachGetRequest)(nil)

// Validate implements govalid.Validator.
func (t *EnachGetRequest) Validate() error {
	return ValidateEnachGetRequest(t)
}
