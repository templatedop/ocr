package domain

import "time"

type OTPVerification struct {
	OTPID        string     `db:"otp_id"`
	RequestID    string     `db:"request_id"`
	CustomerID   int64      `db:"customer_id"`
	OTPHash      string     `db:"otp_hash"`
	DeliveryType string     `db:"delivery_type"`
	Purpose      string     `db:"purpose"`
	MobileNumber *string    `db:"mobile_number"`
	EmailAddress *string    `db:"email_address"`
	Attempts     int        `db:"attempts"`
	MaxAttempts  int        `db:"max_attempts"`
	IsVerified   bool       `db:"is_verified"`
	IsUsed       bool       `db:"is_used"`
	CreatedAt    time.Time  `db:"created_at"`
	ExpiresAt    time.Time  `db:"expires_at"`
	VerifiedAt   *time.Time `db:"verified_at"`
	SMSStatus    *string    `db:"sms_status"`
	SMSProvider  *string    `db:"sms_provider"`
	SMSMessageID *string    `db:"sms_message_id"`
	CreatedBy    int64      `db:"created_by"`
}
