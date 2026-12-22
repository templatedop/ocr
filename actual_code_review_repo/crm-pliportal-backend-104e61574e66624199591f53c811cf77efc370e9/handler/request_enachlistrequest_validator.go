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
	// ErrNilEnachListRequest is returned when the EnachListRequest is nil.
	ErrNilEnachListRequest = errors.New("input EnachListRequest is nil")

	// ErrEnachListRequestCustomerIDRequiredValidation is returned when the CustomerID is required but not provided.
	ErrEnachListRequestCustomerIDRequiredValidation = govaliderrors.ValidationError{Reason: "field CustomerID is required", Path: "EnachListRequest.CustomerID", Type: "required"}

	// ErrEnachListRequestCustomerIDGTValidation is the error returned when the value of the field is less than 0.
	ErrEnachListRequestCustomerIDGTValidation = govaliderrors.ValidationError{Reason: "field CustomerID must be greater than 0", Path: "EnachListRequest.CustomerID", Type: "gt"}

	// ErrEnachListRequestStatusMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 24.
	ErrEnachListRequestStatusMaxLengthValidation = govaliderrors.ValidationError{Reason: "field Status must have a maximum length of 24", Path: "EnachListRequest.Status", Type: "maxlength"}

	// ErrEnachListRequestPolicyNumberMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 50.
	ErrEnachListRequestPolicyNumberMaxLengthValidation = govaliderrors.ValidationError{Reason: "field PolicyNumber must have a maximum length of 50", Path: "EnachListRequest.PolicyNumber", Type: "maxlength"}

	// ErrEnachListRequestLimitGTValidation is the error returned when Limit is not greater than 0.
	ErrEnachListRequestLimitGTValidation = govaliderrors.ValidationError{Reason: "field Limit must be greater than 0", Path: "EnachListRequest.Limit", Type: "gt"}

	// ErrEnachListRequestLimitLTEValidation is the error returned when Limit exceeds 200.
	ErrEnachListRequestLimitLTEValidation = govaliderrors.ValidationError{Reason: "field Limit must be less than or equal to 200", Path: "EnachListRequest.Limit", Type: "lte"}
)

// ValidateEnachListRequest performs the structural validation for
// GET /v1/enach/mandates.
func ValidateEnachListRequest(t *EnachListRequest) error {
	if t == nil {
		return ErrNilEnachListRequest
	}

	var errs govaliderrors.ValidationErrors

	if t.CustomerID == 0 {
		err := ErrEnachListRequestCustomerIDRequiredValidation
		err.Value = t.CustomerID
		errs = append(errs, err)
	} else if !(t.CustomerID > 0) {
		err := ErrEnachListRequestCustomerIDGTValidation
		err.Value = t.CustomerID
		errs = append(errs, err)
	}

	if t.Status != nil && utf8.RuneCountInString(*t.Status) > 24 {
		err := ErrEnachListRequestStatusMaxLengthValidation
		err.Value = *t.Status
		errs = append(errs, err)
	}

	if t.PolicyNumber != nil && utf8.RuneCountInString(*t.PolicyNumber) > 50 {
		err := ErrEnachListRequestPolicyNumberMaxLengthValidation
		err.Value = *t.PolicyNumber
		errs = append(errs, err)
	}

	if t.Limit != nil {
		if *t.Limit <= 0 {
			err := ErrEnachListRequestLimitGTValidation
			err.Value = *t.Limit
			errs = append(errs, err)
		} else if *t.Limit > 200 {
			err := ErrEnachListRequestLimitLTEValidation
			err.Value = *t.Limit
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

var _ govalid.Validator = (*EnachListRequest)(nil)

// Validate implements govalid.Validator.
func (t *EnachListRequest) Validate() error {
	return ValidateEnachListRequest(t)
}
