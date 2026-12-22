package dto

type DedupMatch struct {
	ExistingCustomerID     string   `json:"existing_customer_id"`
	ExistingCustomerNumber string   `json:"existing_customer_number"`
	Score                  int      `json:"score"`
	MatchedFields          []string `json:"matched_fields"`
	Recommendation         string   `json:"recommendation"`
	FirstName              string   `json:"first_name,omitempty"`
	MiddleName             string   `json:"middle_name,omitempty"`
	LastName               string   `json:"last_name,omitempty"`
	DOB                    string   `json:"dob,omitempty"`
}

type DedupInput struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	DOB       string `json:"date_of_birth"`
	Aadhaar   string `json:"aadhaar,omitempty"`
	PAN       string `json:"pan,omitempty"`

	AadhaarHash string `json:"aadhaar_hash,omitempty"`
	PANHash     string `json:"pan_hash,omitempty"`
}

type DedupOutput struct {
	MatchesFound   int          `json:"matches_found"`
	HighestScore   int          `json:"highest_score"`
	Recommendation string       `json:"recommendation"`
	Matches        []DedupMatch `json:"matches"`
}
