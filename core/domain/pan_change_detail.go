package domain

import (
	"regexp"
	"strings"
	"time"
)

// PANChangeRequestType is the service_request.request_type of the manual PAN
// change journey (migration 063).
const PANChangeRequestType = "PAN_CHANGE"

// PAN validation status values (customer_core.pan_change_detail.pan_validation_status).
// Only NOT_VALIDATED is written today: validating the PAN against the Income Tax
// service is a later stage.
const (
	PANValidationNotValidated = "NOT_VALIDATED"
	PANValidationValid        = "VALID"
	PANValidationInvalid      = "INVALID"
	PANValidationError        = "ERROR"
)

// panFormat is the PAN structure: 5 letters, 4 digits, 1 letter.
var panFormat = regexp.MustCompile(`^[A-Z]{5}[0-9]{4}[A-Z]$`)

// NormalizePAN trims and upper-cases a PAN.
func NormalizePAN(pan string) string {
	return strings.ToUpper(strings.TrimSpace(pan))
}

// IsValidPANFormat reports whether pan (already normalised) has the PAN
// structure. It is a format check only, not a check that the PAN exists.
func IsValidPANFormat(pan string) bool {
	return panFormat.MatchString(pan)
}

// PANChangeDetail is the per-request snapshot of a manual PAN change
// (customer_core.pan_change_detail, one row per service_request).
//
// PAN values are kept in the same form as customer_core.customer_identity
// (pan_encrypted + pan_masked + pan_hash) so the approved values are copied to
// customer_identity unchanged.
type PANChangeDetail struct {
	DetailID  string `json:"detail_id" db:"detail_id"`
	RequestID string `json:"request_id" db:"request_id"`

	// PAN on file when the request was created (nil when the customer had none).
	OldPANEncrypted []byte  `json:"-" db:"old_pan_encrypted"`
	OldPANMasked    *string `json:"old_pan_masked,omitempty" db:"old_pan_masked"`

	// NewPAN is the requested PAN in plain text. It is filled when reading the
	// row back (decoded from new_pan_encrypted) and when creating it; the
	// repository derives the encrypted / masked / hash columns from it.
	NewPAN          string `json:"new_pan" db:"-"`
	NewPANEncrypted []byte `json:"-" db:"new_pan_encrypted"`
	NewPANMasked    string `json:"new_pan_masked" db:"new_pan_masked"`
	NewPANHash      string `json:"-" db:"new_pan_hash"`

	// Reserved for the PAN validation stage.
	PANValidationStatus string     `json:"pan_validation_status" db:"pan_validation_status"`
	PANValidatedAt      *time.Time `json:"pan_validated_at,omitempty" db:"pan_validated_at"`

	AppliedAt *time.Time `json:"applied_at,omitempty" db:"applied_at"`

	CreatedAt time.Time `json:"created_at" db:"created_at"`
	UpdatedAt time.Time `json:"updated_at" db:"updated_at"`
	CreatedBy string    `json:"created_by" db:"created_by"`
	UpdatedBy *string   `json:"updated_by,omitempty" db:"updated_by"`
	Version   int       `json:"version" db:"version"`
}
