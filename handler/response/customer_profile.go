package response

import (
	"strings"

	"customer-service/core/domain"
	"customer-service/core/port"
)

type UserDetail struct {
	CustomerID    int64   `json:"customer_id"`
	Name          string  `json:"name"`
	Email         string  `json:"email"`
	Mobile        string  `json:"mobile"`
	RegisteredFor string  `json:"registered_for"`
	TotalPolicies int     `json:"total_policies"`
	SumAssured    float64 `json:"sum_assured"`
	Address       string  `json:"address"`
	DateOfBirth   string  `json:"date_of_birth"`
}

// CustomerProfileData is the customer profile summary payload.
type CustomerProfileData struct {
	UserDetails []UserDetail `json:"UserDetails"`
}

// CustomerProfileResponse is the envelope for the customer profile API.
type CustomerProfileResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CustomerProfileData `json:"data"`
}

// NewCustomerProfileResponse builds a profile summary from the customer record
// and its active policy mappings. registered_for is hardcoded to "PLI_Customer".
// total_policies and sum_assured are aggregated over the supplied (active) mappings.
func NewCustomerProfileResponse(
	cust domain.CustomerWithContactAddress,
	mappings []domain.PolicyMapping,
) *CustomerProfileResponse {

	nameParts := []string{cust.FirstName}
	if cust.MiddleName != "" {
		nameParts = append(nameParts, cust.MiddleName)
	}
	if cust.LastName != "" {
		nameParts = append(nameParts, cust.LastName)
	}

	var sumAssured float64
	for _, m := range mappings {
		sumAssured += m.SumAssured
	}

	var address string
	if len(cust.Addresses) > 0 {
		addr := cust.Addresses[0]
		var parts []string
		if addr.AddressLine1 != "" {
			parts = append(parts, addr.AddressLine1)
		}
		if addr.AddressLine2 != "" {
			parts = append(parts, addr.AddressLine2)
		}
		if addr.Village != "" {
			parts = append(parts, addr.Village)
		}
		if addr.City != "" {
			parts = append(parts, addr.City)
		}
		if addr.District != "" {
			parts = append(parts, addr.District)
		}
		if addr.State != "" {
			parts = append(parts, addr.State)
		}
		if addr.Pincode != "" {
			parts = append(parts, addr.Pincode)
		}
		address = strings.Join(parts, ", ")
	}

	dob := ""
	if !cust.DateOfBirth.IsZero() {
		dob = cust.DateOfBirth.Format("2006-01-02")
	}

	return &CustomerProfileResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: CustomerProfileData{
			UserDetails: []UserDetail{
				{
					CustomerID:    cust.CustomerID,
					Name:          strings.Join(nameParts, " "),
					Address:       address,
					DateOfBirth:   dob,
					Email:         cust.Email,
					Mobile:        cust.Mobile,
					RegisteredFor: "PLI_Customer",
					TotalPolicies: len(mappings),
					SumAssured:    sumAssured,
				},
			},
		},
	}
}
