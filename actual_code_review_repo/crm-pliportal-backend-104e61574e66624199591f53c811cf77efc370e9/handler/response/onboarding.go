package response

import (
	"customer-service/core/port"
)

// ─── DedupMatch — found duplicate customer in dedup result ───────

type DedupMatchResponse struct {
	CustomerID     int64    `json:"customer_id"`
	CustomerNumber string   `json:"customer_number,omitempty"`
	FirstName      string   `json:"first_name"`
	LastName       string   `json:"last_name"`
	DOB            string   `json:"date_of_birth"`
	MatchedFields  []string `json:"matched_fields"`
	MatchScore     float64  `json:"match_score,omitempty"`
}

// ─── Onboarding "initial state" — returned to HTTP caller ─────────
// Status values: DUPLICATES_FOUND | PENDING_CPC | PROCESSING | DEDUP_FAILED | UPLOAD_FAILED | STAGING_FAILED

type CustomerOnboardingResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      OnboardingData `json:"data"`
}

type OnboardingData struct {
	Status            string               `json:"status"`
	WorkflowID        string               `json:"workflow_id"`
	ApplicationID     int64                `json:"application_id,omitempty"`
	ApplicationNumber string               `json:"application_number,omitempty"`
	DedupMatches      []DedupMatchResponse `json:"dedup_matches,omitempty"`
	Message           string               `json:"message,omitempty"`
}

// ─── Workflow status (poll endpoint) ─────────────────────────────

type WorkflowStatusResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      OnboardingData `json:"data"`
}
