package domain

import "time"

// LeadOTP is an OTP request for the customer lead journey. Unlike
// OTPVerification it is not tied to a service request / ticket.
type LeadOTP struct {
	OTPID        string    `db:"otp_id"`
	RequestID    string    `db:"request_id"`
	MobileNumber string    `db:"mobile_number"`
	OTPHash      string    `db:"otp_hash"`
	MaxAttempts  int       `db:"max_attempts"`
	ExpiresAt    time.Time `db:"expires_at"`
}

// LeadOTPCreateOutcome is the result of CreateOTPRateLimited.
type LeadOTPCreateOutcome string

const (
	LeadOTPCreated     LeadOTPCreateOutcome = "CREATED"
	LeadOTPCooldown    LeadOTPCreateOutcome = "COOLDOWN"     // an OTP was sent very recently
	LeadOTPRateLimited LeadOTPCreateOutcome = "RATE_LIMITED" // too many OTPs in the window
)

// CustomerLead is the applicant detail captured after OTP verification.
type CustomerLead struct {
	LeadID             string    `db:"lead_id"`
	RequestID          string    `db:"request_id"`
	IsDefencePersonnel bool      `db:"is_defence_personnel"`
	Gender             string    `db:"gender"`
	Name               string    `db:"name"`
	MobileNumber       string    `db:"mobile_number"`
	DOB                time.Time `db:"dob"`
	Pincode            string    `db:"pincode"`
	IsRural            bool      `db:"is_rural"`
}

// LeadVerifyOutcome is the result of an OTP verification attempt.
type LeadVerifyOutcome string

const (
	LeadVerified       LeadVerifyOutcome = "VERIFIED"
	LeadOTPNotFound    LeadVerifyOutcome = "NOT_FOUND"
	LeadOTPExpired     LeadVerifyOutcome = "EXPIRED_OR_USED"
	LeadMobileMismatch LeadVerifyOutcome = "MOBILE_MISMATCH"
	LeadOTPInvalid     LeadVerifyOutcome = "INVALID"
	LeadOTPLocked      LeadVerifyOutcome = "LOCKED"
)

// LeadVerifyResult is returned by CustomerLeadRepository.VerifyAndCreateLead.
type LeadVerifyResult struct {
	Outcome      LeadVerifyOutcome
	AttemptsLeft int    // meaningful for LeadOTPInvalid
	LeadID       string // set for LeadVerified
}
