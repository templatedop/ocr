package response

import "customer-service/core/port"

// AadhaarOTPGenData is the payload returned by the Aadhaar OTP-gen wrapper.
// It surfaces the fields from the upstream UIDAI AUA/KUA otp-gen response that
// are useful to the caller (the UI). Demographic data is never returned here.
type AadhaarOTPGenData struct {
	// Status is the upstream status flag (e.g. "SUCCESS").
	Status string `json:"status"`
	// UIDType echoes the identifier type used (e.g. "UID").
	UIDType string `json:"uid_type,omitempty"`
	// Code is the upstream request correlation code.
	Code string `json:"code,omitempty"`
	// Txn is the UIDAI transaction id required for the subsequent otp-kyc call.
	Txn string `json:"txn"`
	// Ts is the upstream timestamp of OTP generation.
	Ts string `json:"ts,omitempty"`
	// MaskedMobile is the masked mobile number the OTP was sent to.
	MaskedMobile string `json:"masked_mobile,omitempty"`
	// MaskedEmail is the masked email the OTP was sent to.
	MaskedEmail string `json:"masked_email,omitempty"`
}

// AadhaarOTPGenResponse is the top-level wrapper response for OTP generation.
type AadhaarOTPGenResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      AadhaarOTPGenData `json:"data"`
}

// NewAadhaarOTPGenResponse constructs a successful OTP-gen wrapper response.
func NewAadhaarOTPGenResponse(d AadhaarOTPGenData) *AadhaarOTPGenResponse {
	return &AadhaarOTPGenResponse{
		StatusCodeAndMessage: port.OTPSuccess,
		Data:                 d,
	}
}

// AadhaarOTPKYCData is the eKYC payload returned after successful OTP verification.
// BR-NFS-010: demographic fields that must never be persisted (dob, photo, careOf)
// are intentionally excluded from this contract.
type AadhaarOTPKYCData struct {
	ReferenceKey    string  `json:"referenceKey,omitempty"`
	Photo           string  `json:"photo,omitempty"`
	Name            string  `json:"name,omitempty"`
	Gender          string  `json:"gender,omitempty"`
	DateOfBirth     string  `json:"dob,omitempty"`
	CareOf          string  `json:"careOf"`
	House           string  `json:"house,omitempty"`
	Street          string  `json:"street,omitempty"`
	LandMark        string  `json:"landMark"`
	Locality        string  `json:"locality,omitempty"`
	VillageTownCity string  `json:"villageTownCity,omitempty"`
	District        string  `json:"district,omitempty"`
	SubDistrict     string  `json:"subDistrict"`
	State           string  `json:"state,omitempty"`
	Country         *string `json:"country"`
	Pincode         string  `json:"pincode,omitempty"`
	PostOffice      string  `json:"postOffice,omitempty"`
	Skey            string  `json:"skey,omitempty"`
}

// AadhaarOTPKYCResponse is the top-level wrapper response for OTP verification (eKYC).
type AadhaarOTPKYCResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      AadhaarOTPKYCData `json:"data"`
}

// NewAadhaarOTPKYCResponse constructs a successful otp-kyc wrapper response.
func NewAadhaarOTPKYCResponse(d AadhaarOTPKYCData) *AadhaarOTPKYCResponse {
	return &AadhaarOTPKYCResponse{
		StatusCodeAndMessage: port.OTPAuthSuccess,
		Data:                 d,
	}
}
