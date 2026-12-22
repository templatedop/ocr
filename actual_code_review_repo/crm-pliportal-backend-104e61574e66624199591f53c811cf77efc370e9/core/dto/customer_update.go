package dto

type CustomerUpdateIdentityInput struct {
	CustomerID string            `json:"customer_id"`
	Version    int               `json:"version"`
	Updates    map[string]string `json:"updates"`
	Reason     string            `json:"reason"`
	ApprovedBy string            `json:"approved_by"`
}

type CustomerUpdateIdentityOutput struct {
	CustomerID string `json:"customer_id"`
	Version    int    `json:"version"`
	UpdatedAt  string `json:"updated_at"`
}

type CustomerUpdateDocRefsInput struct {
	CustomerID    string `json:"customer_id"`
	AadhaarMasked string `json:"aadhaar_masked,omitempty"`
	PANNumber     string `json:"pan_number,omitempty"`
	EIAID         string `json:"eia_id,omitempty"`
	CKYCNumber    string `json:"ckyc_number,omitempty"`
	GCIFId        string `json:"gcif_id,omitempty"`
	Reason        string `json:"reason"`
	ApprovedBy    string `json:"approved_by"`
}

type CustomerUpdateDocRefsOutput struct {
	CustomerID string `json:"customer_id"`
	UpdatedAt  string `json:"updated_at"`
}
