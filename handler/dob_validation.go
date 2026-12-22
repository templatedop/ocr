package handler

import (
	"errors"
	"time"
)

// MaxCustomerAgeYears is the oldest customer accepted: a date of birth more
// than this many years in the past is rejected.
const MaxCustomerAgeYears = 110

// validateDOBRange rejects a date of birth that is in the future or older than
// MaxCustomerAgeYears. It only checks the range; the caller parses the date.
func validateDOBRange(dob time.Time) error {
	return validateDOBRangeAt(dob, time.Now())
}

// validateDOBRangeAt uses istZone (declared in notification_templates.go) so "today"
// matches the customer's calendar date in India whatever zone the server runs in.
func validateDOBRangeAt(dob, now time.Time) error {
	n := now.In(istZone)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
	d := time.Date(dob.Year(), dob.Month(), dob.Day(), 0, 0, 0, 0, time.UTC)

	if d.After(today) {
		return errors.New("date of birth cannot be in the future")
	}
	if d.Before(today.AddDate(-MaxCustomerAgeYears, 0, 0)) {
		return errors.New("date of birth cannot be more than 110 years ago")
	}
	return nil
}
