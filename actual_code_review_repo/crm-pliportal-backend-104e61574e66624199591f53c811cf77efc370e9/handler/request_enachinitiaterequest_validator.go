// Hand-written to match govalid's generated contract.
//
// The server rejects any request DTO that does not implement
// govalid.Validator ("request must implement Validator.Validate()"), and the
// govalid code generator was not run for the e-NACH types. This file is
// therefore written BY HAND in exactly the shape govalid emits — same filename
// convention, same exported symbol names, same error types — so that re-running
// govalid overwrites it cleanly rather than colliding with a second definition
// of Validate().
//
// Scope: STRUCTURAL checks only — required, length, and closed value sets.
// The cross-field rules (amount_type vs which amount is present, SeqTp vs
// Frqcy, date ordering, IFSC format, the NPCI frequency set) live in
// domain.ValidateMandateInput, which runs inside the activity and is the real
// enforcement point. Duplicating them here would mean two places to keep in
// step; this layer exists only to reject obvious junk before a workflow starts.
package handler

import (
	"errors"
	"unicode/utf8"

	govalid "gitlab.cept.gov.in/it-2.0-common/n-api-validation"
	govaliderrors "gitlab.cept.gov.in/it-2.0-common/n-api-validation/validation/errors"
)

var (
	// ErrNilEnachInitiateRequest is returned when the EnachInitiateRequest is nil.
	ErrNilEnachInitiateRequest = errors.New("input EnachInitiateRequest is nil")

	// ErrEnachInitiateRequestCustomerIDRequiredValidation is returned when the CustomerID is required but not provided.
	ErrEnachInitiateRequestCustomerIDRequiredValidation = govaliderrors.ValidationError{Reason: "field CustomerID is required", Path: "EnachInitiateRequest.CustomerID", Type: "required"}

	// ErrEnachInitiateRequestCustomerIDGTValidation is the error returned when the value of the field is less than 0.
	ErrEnachInitiateRequestCustomerIDGTValidation = govaliderrors.ValidationError{Reason: "field CustomerID must be greater than 0", Path: "EnachInitiateRequest.CustomerID", Type: "gt"}

	// ErrEnachInitiateRequestAmountTypeRequiredValidation is returned when the AmountType is required but not provided.
	ErrEnachInitiateRequestAmountTypeRequiredValidation = govaliderrors.ValidationError{Reason: "field AmountType is required", Path: "EnachInitiateRequest.AmountType", Type: "required"}

	// ErrEnachInitiateRequestAmountTypeOneOfValidation is the error returned when AmountType is outside the permitted set.
	ErrEnachInitiateRequestAmountTypeOneOfValidation = govaliderrors.ValidationError{Reason: "field AmountType must be F (fixed) or M (maximum)", Path: "EnachInitiateRequest.AmountType", Type: "oneof"}

	// ErrEnachInitiateRequestFirstColltnDtRequiredValidation is returned when the FirstColltnDt is required but not provided.
	ErrEnachInitiateRequestFirstColltnDtRequiredValidation = govaliderrors.ValidationError{Reason: "field FirstColltnDt is required", Path: "EnachInitiateRequest.FirstColltnDt", Type: "required"}

	// ErrEnachInitiateRequestDebtorNameRequiredValidation is returned when the DebtorName is required but not provided.
	ErrEnachInitiateRequestDebtorNameRequiredValidation = govaliderrors.ValidationError{Reason: "field DebtorName is required", Path: "EnachInitiateRequest.DebtorName", Type: "required"}

	// ErrEnachInitiateRequestDebtorNameMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 40.
	ErrEnachInitiateRequestDebtorNameMaxLengthValidation = govaliderrors.ValidationError{Reason: "field DebtorName must have a maximum length of 40", Path: "EnachInitiateRequest.DebtorName", Type: "maxlength"}

	// ErrEnachInitiateRequestDebtorAccNoRequiredValidation is returned when the DebtorAccNo is required but not provided.
	ErrEnachInitiateRequestDebtorAccNoRequiredValidation = govaliderrors.ValidationError{Reason: "field DebtorAccNo is required", Path: "EnachInitiateRequest.DebtorAccNo", Type: "required"}

	// ErrEnachInitiateRequestDebtorAccNoMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 35.
	ErrEnachInitiateRequestDebtorAccNoMaxLengthValidation = govaliderrors.ValidationError{Reason: "field DebtorAccNo must have a maximum length of 35", Path: "EnachInitiateRequest.DebtorAccNo", Type: "maxlength"}

	// ErrEnachInitiateRequestDebtorBankIFSCRequiredValidation is returned when the DebtorBankIFSC is required but not provided.
	ErrEnachInitiateRequestDebtorBankIFSCRequiredValidation = govaliderrors.ValidationError{Reason: "field DebtorBankIFSC is required", Path: "EnachInitiateRequest.DebtorBankIFSC", Type: "required"}

	// ErrEnachInitiateRequestDebtorBankIFSCLenValidation is the error returned when DebtorBankIFSC is not exactly 11 characters.
	ErrEnachInitiateRequestDebtorBankIFSCLenValidation = govaliderrors.ValidationError{Reason: "field DebtorBankIFSC must be exactly 11 characters", Path: "EnachInitiateRequest.DebtorBankIFSC", Type: "len"}

	// ErrEnachInitiateRequestAccountTypeRequiredValidation is returned when the AccountType is required but not provided.
	ErrEnachInitiateRequestAccountTypeRequiredValidation = govaliderrors.ValidationError{Reason: "field AccountType is required", Path: "EnachInitiateRequest.AccountType", Type: "required"}

	// ErrEnachInitiateRequestAccountTypeOneOfValidation is the error returned when AccountType is outside the permitted set.
	ErrEnachInitiateRequestAccountTypeOneOfValidation = govaliderrors.ValidationError{Reason: "field AccountType must be SAVINGS or CURRENT", Path: "EnachInitiateRequest.AccountType", Type: "oneof"}

	// ErrEnachInitiateRequestCustomerEmailRequiredValidation is returned when the CustomerEmail is required but not provided.
	ErrEnachInitiateRequestCustomerEmailRequiredValidation = govaliderrors.ValidationError{Reason: "field CustomerEmail is required", Path: "EnachInitiateRequest.CustomerEmail", Type: "required"}

	// ErrEnachInitiateRequestCustomerEmailMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 40.
	ErrEnachInitiateRequestCustomerEmailMaxLengthValidation = govaliderrors.ValidationError{Reason: "field CustomerEmail must have a maximum length of 40", Path: "EnachInitiateRequest.CustomerEmail", Type: "maxlength"}

	// ErrEnachInitiateRequestCustomerMobileRequiredValidation is returned when the CustomerMobile is required but not provided.
	ErrEnachInitiateRequestCustomerMobileRequiredValidation = govaliderrors.ValidationError{Reason: "field CustomerMobile is required", Path: "EnachInitiateRequest.CustomerMobile", Type: "required"}

	// ErrEnachInitiateRequestCustomerMobileLenValidation is the error returned when CustomerMobile is not exactly 10 digits.
	ErrEnachInitiateRequestCustomerMobileLenValidation = govaliderrors.ValidationError{Reason: "field CustomerMobile must be exactly 10 digits", Path: "EnachInitiateRequest.CustomerMobile", Type: "len"}

	// ErrEnachInitiateRequestConsentGivenRequiredValidation is returned when consent has not been given.
	//
	// Consent is not a formality here: the customer is authorising a REAL Re. 1
	// debit plus a recurring mandate against their bank account. It must be
	// explicitly true and is never inferred.
	ErrEnachInitiateRequestConsentGivenRequiredValidation = govaliderrors.ValidationError{Reason: "field ConsentGiven must be true — the customer must authorise the mandate and the Re. 1 registration charge", Path: "EnachInitiateRequest.ConsentGiven", Type: "required"}

	// ErrEnachInitiateRequestPolicyNumberMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 50.
	ErrEnachInitiateRequestPolicyNumberMaxLengthValidation = govaliderrors.ValidationError{Reason: "field PolicyNumber must have a maximum length of 50", Path: "EnachInitiateRequest.PolicyNumber", Type: "maxlength"}

	// ErrEnachInitiateRequestSeqTpMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 4.
	ErrEnachInitiateRequestSeqTpMaxLengthValidation = govaliderrors.ValidationError{Reason: "field SeqTp must have a maximum length of 4", Path: "EnachInitiateRequest.SeqTp", Type: "maxlength"}

	// ErrEnachInitiateRequestFrqcyMaxLengthValidation is the error returned when the length of the field exceeds the maximum of 4.
	ErrEnachInitiateRequestFrqcyMaxLengthValidation = govaliderrors.ValidationError{Reason: "field Frqcy must have a maximum length of 4", Path: "EnachInitiateRequest.Frqcy", Type: "maxlength"}
)

// ValidateEnachInitiateRequest performs the structural validation for
// POST /v1/enach/mandate/initiate.
func ValidateEnachInitiateRequest(t *EnachInitiateRequest) error {
	if t == nil {
		return ErrNilEnachInitiateRequest
	}

	var errs govaliderrors.ValidationErrors

	if t.CustomerID == 0 {
		err := ErrEnachInitiateRequestCustomerIDRequiredValidation
		err.Value = t.CustomerID
		errs = append(errs, err)
	} else if !(t.CustomerID > 0) {
		err := ErrEnachInitiateRequestCustomerIDGTValidation
		err.Value = t.CustomerID
		errs = append(errs, err)
	}

	if t.AmountType == "" {
		err := ErrEnachInitiateRequestAmountTypeRequiredValidation
		err.Value = t.AmountType
		errs = append(errs, err)
	} else if t.AmountType != "F" && t.AmountType != "M" {
		err := ErrEnachInitiateRequestAmountTypeOneOfValidation
		err.Value = t.AmountType
		errs = append(errs, err)
	}

	if t.FirstColltnDt == "" {
		err := ErrEnachInitiateRequestFirstColltnDtRequiredValidation
		err.Value = t.FirstColltnDt
		errs = append(errs, err)
	}

	if t.DebtorName == "" {
		err := ErrEnachInitiateRequestDebtorNameRequiredValidation
		err.Value = t.DebtorName
		errs = append(errs, err)
	} else if utf8.RuneCountInString(t.DebtorName) > 40 {
		err := ErrEnachInitiateRequestDebtorNameMaxLengthValidation
		err.Value = t.DebtorName
		errs = append(errs, err)
	}

	if t.DebtorAccNo == "" {
		err := ErrEnachInitiateRequestDebtorAccNoRequiredValidation
		// Deliberately NOT echoing the account number into the error value.
		errs = append(errs, err)
	} else if utf8.RuneCountInString(t.DebtorAccNo) > 35 {
		err := ErrEnachInitiateRequestDebtorAccNoMaxLengthValidation
		// Same: a validation error must not leak the account number (plan §9.4).
		errs = append(errs, err)
	}

	if t.DebtorBankIFSC == "" {
		err := ErrEnachInitiateRequestDebtorBankIFSCRequiredValidation
		err.Value = t.DebtorBankIFSC
		errs = append(errs, err)
	} else if utf8.RuneCountInString(t.DebtorBankIFSC) != 11 {
		err := ErrEnachInitiateRequestDebtorBankIFSCLenValidation
		err.Value = t.DebtorBankIFSC
		errs = append(errs, err)
	}

	if t.AccountType == "" {
		err := ErrEnachInitiateRequestAccountTypeRequiredValidation
		err.Value = t.AccountType
		errs = append(errs, err)
	} else if t.AccountType != "SAVINGS" && t.AccountType != "CURRENT" {
		err := ErrEnachInitiateRequestAccountTypeOneOfValidation
		err.Value = t.AccountType
		errs = append(errs, err)
	}

	if t.CustomerEmail == "" {
		err := ErrEnachInitiateRequestCustomerEmailRequiredValidation
		err.Value = t.CustomerEmail
		errs = append(errs, err)
	} else if utf8.RuneCountInString(t.CustomerEmail) > 40 {
		err := ErrEnachInitiateRequestCustomerEmailMaxLengthValidation
		err.Value = t.CustomerEmail
		errs = append(errs, err)
	}

	if t.CustomerMobile == "" {
		err := ErrEnachInitiateRequestCustomerMobileRequiredValidation
		err.Value = t.CustomerMobile
		errs = append(errs, err)
	} else if utf8.RuneCountInString(t.CustomerMobile) != 10 {
		err := ErrEnachInitiateRequestCustomerMobileLenValidation
		err.Value = t.CustomerMobile
		errs = append(errs, err)
	}

	if !t.ConsentGiven {
		err := ErrEnachInitiateRequestConsentGivenRequiredValidation
		err.Value = t.ConsentGiven
		errs = append(errs, err)
	}

	if utf8.RuneCountInString(t.PolicyNumber) > 50 {
		err := ErrEnachInitiateRequestPolicyNumberMaxLengthValidation
		err.Value = t.PolicyNumber
		errs = append(errs, err)
	}

	if utf8.RuneCountInString(t.SeqTp) > 4 {
		err := ErrEnachInitiateRequestSeqTpMaxLengthValidation
		err.Value = t.SeqTp
		errs = append(errs, err)
	}

	if utf8.RuneCountInString(t.Frqcy) > 4 {
		err := ErrEnachInitiateRequestFrqcyMaxLengthValidation
		err.Value = t.Frqcy
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

var _ govalid.Validator = (*EnachInitiateRequest)(nil)

// Validate implements govalid.Validator.
func (t *EnachInitiateRequest) Validate() error {
	return ValidateEnachInitiateRequest(t)
}
