package dto

// ConsentInput is a single consent captured during onboarding.
// Granted=true records a GRANTED row; Granted=false records a WITHDRAWN row.
type ConsentInput struct {
	ConsentType   string `json:"consent_type" validate:"required,oneof=DATA_PROCESSING KYC_AADHAAR COMM_MARKETING"`
	Granted       bool   `json:"granted"`
	NoticeVersion string `json:"notice_version" validate:"required,min=1,max=20"`
	Purpose       string `json:"purpose,omitempty" validate:"omitempty,max=500"`
	SourceIP      string `json:"source_ip,omitempty" validate:"omitempty,max=45"`
	CapturedBy    string `json:"captured_by,omitempty" validate:"omitempty,max=100"`
}

// ConsentOutput is returned when reading current consent state.
type ConsentOutput struct {
	CustomerID int64             `json:"customer_id"`
	Consents   map[string]string `json:"consents"` // consent_type -> GRANTED/WITHDRAWN
}
