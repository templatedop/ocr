package domain

import "time"

// CustomerConsent is one immutable row in the append-only consent ledger.
// A withdrawal is a new row with ConsentStatus = "WITHDRAWN"; existing rows
// are never mutated. See migration 027_customer_consent.sql.
type CustomerConsent struct {
	ID              int64     `db:"id"`
	CustomerID      int64     `db:"customer_id"`
	ConsentType     string    `db:"consent_type"`
	ConsentStatus   string    `db:"consent_status"`
	NoticeVersion   string    `db:"notice_version"`
	Purpose         string    `db:"purpose"`
	CapturedChannel string    `db:"captured_channel"`
	SourceIP        *string   `db:"source_ip"`
	CapturedBy      *string   `db:"captured_by"`
	ConsentedAt     time.Time `db:"consented_at"`
	CreatedAt       time.Time `db:"created_at"`
}

// Consent type constants.
const (
	ConsentTypeDataProcessing = "DATA_PROCESSING" // mandatory lawful-basis consent
	ConsentTypeKYCAadhaar     = "KYC_AADHAAR"
	ConsentTypeCommMarketing  = "COMM_MARKETING" // optional
)

// Consent status constants.
const (
	ConsentStatusGranted   = "GRANTED"
	ConsentStatusWithdrawn = "WITHDRAWN"
)
