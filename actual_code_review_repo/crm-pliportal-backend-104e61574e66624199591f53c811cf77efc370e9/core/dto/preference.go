package dto

type CustomerPreferenceInput struct {
	Action      string            `json:"action"`
	CustomerID  string            `json:"customer_id"`
	Preferences map[string]string `json:"preferences,omitempty"`
}

type PreferenceOutput struct {
	CustomerID  string            `json:"customer_id"`
	Preferences map[string]string `json:"preferences,omitempty"`
	Status      string            `json:"status"`
}

type CustomerPreferenceOutput = PreferenceOutput
