package workflows

import "strings"

// decidedByOr returns the user who confirmed / cancelled the request (captured
// from the confirm, cancel or OTP-submit update payload's updated_by), or
// fallback when none was sent. The HTTP layer resolves updated_by as: the IMS
// user for channel=IMS, otherwise the customer id — so fallback only applies to
// payloads from older callers.
func decidedByOr(decidedBy, fallback string) string {
	if strings.TrimSpace(decidedBy) != "" {
		return decidedBy
	}
	return fallback
}
