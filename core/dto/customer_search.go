package dto

import "customer-service/core/domain"

type CustomerSearchInput struct {
	QueryText     string `json:"query_text,omitempty"`
	Name          string `json:"name,omitempty"`
	Mobile        string `json:"mobile,omitempty"`
	PANNumber     string `json:"pan_number,omitempty"`
	AadhaarMasked string `json:"aadhaar_masked,omitempty"`
	Email         string `json:"email,omitempty"`
	Page          int    `json:"page"`
	PageSize      int    `json:"page_size"`
}

type CustomerSearchOutput struct {
	Results    []CustomerSearchResult `json:"results"`
	TotalCount int                    `json:"total_count"`
	Page       int                    `json:"page"`
	PageSize   int                    `json:"page_size"`
}

type CustomerSearchResult struct {
	CustomerID     string `json:"customer_id"`
	CustomerNumber string `json:"customer_number"`
	FirstName      string `json:"first_name"`
	MiddleName     string `json:"middle_name,omitempty"`
	LastName       string `json:"last_name"`
	DOB            string `json:"date_of_birth"`
	Gender         string `json:"gender"`
	Mobile         string `json:"mobile,omitempty"`
	Email          string `json:"email,omitempty"`
	KYCStatus      *string `json:"kyc_status"`
	Status         string `json:"customer_status"`
	CreatedAt      string `json:"created_at"`
}

type CustomerExistsInput struct {
	LookupBy string `json:"lookup_by"`
	Value    string `json:"value"`
}

type CustomerExistsOutput struct {
	Found          bool   `json:"found"`
	CustomerID     string `json:"customer_id,omitempty"`
	CustomerNumber string `json:"customer_number,omitempty"`
}

type CustomerBulkLookupInput struct {
	CustomerIDs []string `json:"customer_ids"`
}

type CustomerBulkLookupOutput struct {
	Customers []domain.CustomerMaster `json:"customers"`
}
