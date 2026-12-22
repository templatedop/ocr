package response

import "customer-service/core/port"

// CustomerDetailsUpdateData is the payload of PUT /v1/customer/:customer_id/details.
type CustomerDetailsUpdateData struct {
	CustomerID int64 `json:"customer_id"`
	// EKYC is the customer's eKYC flag on record (the one the rules used).
	EKYC          bool `json:"ekyc"`
	IsDOBEditable bool `json:"is_dob_editable"`
	// Updated is true when at least one field was written.
	Updated       bool     `json:"updated"`
	UpdatedFields []string `json:"updated_fields"`
	// IgnoredFields (request names, e.g. edited_name) were sent but not written (eKYC customer, or
	// is_dob_editable false).
	IgnoredFields []string `json:"ignored_fields"`
	Warnings      []string `json:"warnings"`
}

// CustomerDetailsUpdateResponse is the response of the customer details update.
type CustomerDetailsUpdateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CustomerDetailsUpdateData `json:"data"`
}

// NewCustomerDetailsUpdateResponse builds the 200 response. Nil lists are sent
// as [] so the client always gets arrays.
func NewCustomerDetailsUpdateResponse(message string, data CustomerDetailsUpdateData) *CustomerDetailsUpdateResponse {
	if data.UpdatedFields == nil {
		data.UpdatedFields = []string{}
	}
	if data.IgnoredFields == nil {
		data.IgnoredFields = []string{}
	}
	if data.Warnings == nil {
		data.Warnings = []string{}
	}
	status := port.UpdateSuccess
	status.Message = message
	return &CustomerDetailsUpdateResponse{StatusCodeAndMessage: status, Data: data}
}
