package response

import "time"

// RequestCustomerLeadOTPResponse is the data returned by
// POST /v1/customer/lead/otp/request. No ticket number: this journey does not
// create a service request.
type RequestCustomerLeadOTPResponse struct {
	RequestID      string    `json:"request_id"`
	OTPReferenceID string    `json:"otp_reference_id"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// VerifyCustomerLeadOTPResponse is the data returned by
// POST /v1/customer/lead/otp/verify.
type VerifyCustomerLeadOTPResponse struct {
	RequestID string `json:"request_id"`
	Verified  bool   `json:"verified"`
	LeadID    string `json:"lead_id"`
	Message   string `json:"message"`
}

// CreateCustomerLeadResponse is the data returned by POST /v1/customer/lead.
type CreateCustomerLeadResponse struct {
	LeadID  string `json:"lead_id"`
	Message string `json:"message"`
}
