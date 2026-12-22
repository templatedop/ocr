// Package response contains HTTP response DTOs for OTP endpoints.
//
// Phase 2: OTP (CORE-005..010)
// Mirrors handler/response/address_change.go pattern.
package response

import (
	"customer-service/core/port"
	"time"
)

// VerifyOTPResponse is the generic response returned after successful
// OTP verification for any service request.
type VerifyOTPResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      VerifyOTPData `json:"data"`
}

// ResendOTPResponse is the generic resend otp funcitonality
// OTP resend for any service request.
type ResendOTPResponse struct {
	RequestID      string    `json:"request_id"`
	OTPReferenceID string    `json:"otp_reference_id"`
	ExpiresAt      time.Time `json:"expires_at"`
	Message        string    `json:"message"`
}

// GenericSendOTPResponse is the response returned after generating and sending a generic OTP.
type GenericSendOTPResponse struct {
	RequestID      string    `json:"request_id"`
	TicketNumber   string    `json:"ticket_number,omitempty"`
	OTPReferenceID string    `json:"otp_reference_id"`
	MobileNumber   string    `json:"mobile_number"`
	CustomerID     *int64    `json:"customer_id,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
	Message        string    `json:"message"`
}

// GenericVerifyOTPResponse is the response returned after verifying a generic OTP.
type GenericVerifyOTPResponse struct {
	RequestID    string `json:"request_id,omitempty"`
	MobileNumber string `json:"mobile_number,omitempty"`
	CustomerID   *int64 `json:"customer_id,omitempty"`
	Verified     bool   `json:"verified"`
	Message      string `json:"message"`
}

