package response

import "customer-service/core/port"

// CustomerDOBGenderMatchData is the payload of POST /v1/customer/dob-gender/match.
type CustomerDOBGenderMatchData struct {
	CustomerID int64 `json:"customer_id"`
	// Matched is true only when both the date of birth and the gender match
	// the customer's record.
	Matched bool `json:"matched"`
}

// CustomerDOBGenderMatchResponse is the response of the DOB + gender match.
type CustomerDOBGenderMatchResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CustomerDOBGenderMatchData `json:"data"`
}

// NewCustomerDOBGenderMatchResponse builds the 200 response.
func NewCustomerDOBGenderMatchResponse(customerID int64, matched bool) *CustomerDOBGenderMatchResponse {
	status := port.FetchSuccess
	if matched {
		status.Message = "date of birth and gender match the customer's record"
	} else {
		status.Message = "date of birth and gender do not match the customer's record"
	}
	return &CustomerDOBGenderMatchResponse{
		StatusCodeAndMessage: status,
		Data:                 CustomerDOBGenderMatchData{CustomerID: customerID, Matched: matched},
	}
}
