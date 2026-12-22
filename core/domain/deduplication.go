package domain

import (
	"encoding/json"
	"time"
)

type DeduplicationConfig struct {
	ID           int       `db:"id"`
	MatchField   string    `db:"match_field"`
	MatchMethod  string    `db:"match_method"`
	ScoreWeight  int       `db:"score_weight"`
	IsEnabled    bool      `db:"is_enabled"`
	Threshold    *float64  `db:"threshold"`
	Description  *string   `db:"description"`
	CreatedAt    time.Time `db:"created_at"`
	UpdatedAt    time.Time `db:"updated_at"`
}

type DeduplicationResult struct {
	ID                     int64      `db:"id"`
	EventID                string     `db:"event_id"`
	InputFirstName         *string    `db:"input_first_name"`
	InputLastName          *string    `db:"input_last_name"`
	InputDOB               *time.Time `db:"input_dob"`
	// InputAadhaarMasked     *string    `db:"input_aadhaar_masked"`
	// InputPANNumber         *string    `db:"input_pan_number"`
	MatchesFound           int        `db:"matches_found"`
	HighestScore           int        `db:"highest_score"`
	Recommendation         string          `db:"recommendation"`
	MatchedCustomerID      *string         `db:"matched_customer_id"`
	MatchedCustomerNumber  *string         `db:"matched_customer_number"`
	MatchedFields          []string        `db:"matched_fields"`
	MatchDetails           json.RawMessage `db:"match_details"`
	CheckDurationMs        *int            `db:"check_duration_ms"`
	ErrorMessage           *string    `db:"error_message"`
	CreatedAt              time.Time  `db:"created_at"`
}
