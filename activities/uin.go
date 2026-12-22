// Package activities — UIN composition and TAN/PAN validation for the Form
// 121 journey. Thin wrappers over core/domain (see domain/uin_validation.go
// for the actual implementation and why it lives there — repo/postgres also
// needs these inside the IssueUIN transaction, and activities already
// imports repo/postgres, so the real logic can't live in this package
// without creating an import cycle). Kept here too so callers can reach them
// as activities.ComposeUIN / activities.ValidateTAN / activities.ValidatePAN,
// matching docs/Form121_UIN_Customer_Portal_Implementation.md §6.1/§6.2.
package activities

import "customer-service/core/domain"

// ComposeUIN builds the 26-character UIN. See domain.ComposeUIN.
func ComposeUIN(seq int64, taxYear, tan string) (string, error) {
	return domain.ComposeUIN(seq, taxYear, tan)
}

// ValidateTAN checks TAN structure. See domain.ValidateTAN.
//
// WARNING: `allowed` is currently IGNORED — domain.ValidateTAN no longer takes
// an allowlist, so this signature over-promises. See the GAP note on
// domain.ValidateTAN before relying on this for the §6.2 control.
func ValidateTAN(tan string, allowed []string) (string, error) {
	_ = allowed
	return domain.ValidateTAN(tan)
}

// ValidatePAN checks PAN structure. See domain.ValidatePAN.
func ValidatePAN(pan string) (string, error) {
	return domain.ValidatePAN(pan)
}
