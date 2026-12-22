package dto

type CustomerUpdateFlagInput struct {
	CustomerID string `json:"customer_id"`
	FlagType   string `json:"flag_type"`
	NewValue   string `json:"new_value"`
	KYCLevel   string `json:"kyc_level,omitempty"`
	Reason     string `json:"reason"`
	Source     string `json:"source"`
}

type CustomerUpdateFlagOutput struct {
	CustomerID string `json:"customer_id"`
	FlagType   string `json:"flag_type"`
	OldValue   string `json:"old_value"`
	NewValue   string `json:"new_value"`
	UpdatedAt  string `json:"updated_at"`
}
