package response

import (
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/core/port"
	"fmt"
	"time"
)

// type CustomerDetailFetchResponse struct {
// 	port.StatusCodeAndMessage `json:",inline"`
// 	Data                      CustomerDetailResponse `json:"data"`
// }

// type CustomerDetailResponse struct {
// 	CustomerID     int64  `json:"customer_id"`
// 	CustomerNumber string `json:"customer_number"`
// 	FirstName      string `json:"first_name"`
// 	MiddleName     string `json:"middle_name"`
// 	LastName       string `json:"last_name"`
// 	DateOfBirth    string `json:"date_of_birth"`
// 	Gender         string `json:"gender"`
// 	KYCStatus      string `json:"kyc_status"`
// 	CustomerStatus string `json:"customer_status"`
// }

// func NewCustomerDetailResponse(c domain.Customer) *CustomerDetailFetchResponse {
// 	return &CustomerDetailFetchResponse{
// 		StatusCodeAndMessage: port.FetchSuccess,
// 		Data: CustomerDetailResponse{
// 			CustomerID:     c.CustomerID,
// 			CustomerNumber: c.CustomerNumber,
// 			FirstName:      c.FirstName,
// 			MiddleName:     *c.MiddleName,
// 			LastName:       c.LastName,
// 			DateOfBirth:    c.DOB.String(),
// 			Gender:         c.Gender,
// 			KYCStatus:      *c.KYCStatus,
// 			CustomerStatus: c.Status,
// 		},
// 	}

// }

type ServiceRequestDetailFetchResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      ServiceRequestDetailResponse `json:"data"`
}

type ServiceRequestDetailResponse struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	PolicyNumber string `json:"policy_number"`
	RequestType  string `json:"request_type"`
	AuthMethod   string `json:"auth_method"`
	Status       string `json:"status"`
	CustomerID   int64  `json:"customer_id"`
}

func NewServiceRequestDetailResponse(c domain.ServiceRequest) *ServiceRequestDetailFetchResponse {
	return &ServiceRequestDetailFetchResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: ServiceRequestDetailResponse{
			RequestID:    c.RequestID,
			TicketNumber: c.TicketNumber,
			PolicyNumber: *c.PolicyNumber,
			RequestType:  c.RequestType,
			AuthMethod:   c.AuthMethod,
			Status:       c.Status,
			CustomerID:   c.CustomerID,
		},
	}

}

type ServiceRequestListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	port.MetaDataResponse     `json:",inline"`
	Data                      []ServiceRequestResponse `json:"data"`
}

type ServiceRequestResponse struct {
	RequestID       string     `json:"request_id"`
	TicketNumber    string     `json:"ticket_number" `
	CustomerID      int64      `json:"customer_id"`
	PolicyNumber    *string    `json:"policy_number"`
	RequestType     string     `json:"request_type"`
	AuthMethod      string     `json:"auth_method"`
	Status          string     `json:"status"`
	InitiatedBy     int64      `json:"initiated_by"`
	AssignedTo      *int64     `json:"assigned_to"`
	ApprovedBy      *int64     `json:"approved_by"`
	CreatedAt       time.Time  `json:"created_at" `
	ApprovalDate    *time.Time `json:"approval_date"`
	SLADeadline     *time.Time `json:"sla_deadline"`
	RejectionReason *string    `json:"rejection_reason,omitempty"`
}

func NewServiceRequestResponses(r []domain.ServiceRequest, total int) ServiceRequestListResponse {
	data := make([]ServiceRequestResponse, 0, len(r))
	for _, req := range r {
		data = append(data, ServiceRequestResponse{
			RequestID:       req.RequestID,
			TicketNumber:    req.TicketNumber,
			CustomerID:      req.CustomerID,
			PolicyNumber:    req.PolicyNumber,
			RequestType:     req.RequestType,
			AuthMethod:      req.AuthMethod,
			Status:          req.Status,
			InitiatedBy:     req.InitiatedBy,
			AssignedTo:      req.AssignedTo,
			ApprovedBy:      req.ApprovedBy,
			CreatedAt:       req.CreatedAt,
			ApprovalDate:    req.ApprovalDate,
			SLADeadline:     req.SLADeadline,
			RejectionReason: req.RejectionReason,
		})
	}

	return ServiceRequestListResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		MetaDataResponse: port.MetaDataResponse{
			TotalRecordsCount: total,
		},
		Data: data,
	}
}

type CreateCustomerResponse struct {
	Status           string                 `json:"status"`
	Message          string                 `json:"message"`
	CustomerID       *int64                 `json:"customer_id,omitempty"`
	MatchesFound     int                    `json:"matches_found,omitempty"`
	MatchedCustomers []MatchedCustomerMatch `json:"matched_customers,omitempty"`
	// PhotoUploaded reports whether the customer photo reached ECMS; set only
	// when a customer was created/updated. Warnings explains why it was skipped.
	PhotoUploaded *bool    `json:"photo_uploaded,omitempty"`
	Warnings      []string `json:"warnings,omitempty"`
}

type MatchedCustomerMatch struct {
	CustomerID     string   `json:"customer_id"`
	CustomerNumber string   `json:"customer_number,omitempty"`
	FirstName      string   `json:"first_name,omitempty"`
	MiddleName     string   `json:"middle_name,omitempty"`
	LastName       string   `json:"last_name,omitempty"`
	DOB            string   `json:"dob,omitempty"`
	Score          int      `json:"score"`
	MatchedFields  []string `json:"matched_fields,omitempty"`
	Recommendation string   `json:"recommendation,omitempty"`
}

type CustomerCreate struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CreateCustomerResponse `json:"data"`
}

func NewCustomerCreateResponse(c dto.CustomerCreateOutput) *CustomerCreate {

	resp := CreateCustomerResponse{
		Status:  c.Status,
		Message: "success",
	}

	// CREATED CASE
	if c.Status == "ACTIVE" || c.Status == "CREATED" {
		resp.Message = "Customer created successfully"
		if c.Action == "UPDATE" {
			resp.Message = "Customer updated successfully"
		}
		resp.CustomerID = &c.CustomerID
	}

	// DUPLICATE CASE
	if c.Status == "DUPLICATE" {
		matches := make([]MatchedCustomerMatch, 0, len(c.DedupWarnings))

		for _, m := range c.DedupWarnings {
			matches = append(matches, MatchedCustomerMatch{
				CustomerID:     m.ExistingCustomerID,
				CustomerNumber: m.ExistingCustomerNumber,
				Score:          m.Score,
				MatchedFields:  m.MatchedFields,
				Recommendation: m.Recommendation,
			})
		}

		resp.Message = "Duplicate customers found"
		resp.MatchesFound = len(c.DedupWarnings)
		resp.MatchedCustomers = matches
	}

	// DEDUP FAILED CASE — the duplicate check could not be completed, so the
	// customer was deliberately not created. Safe to retry.
	if c.Status == "DEDUP_FAILED" {
		resp.Message = "duplicate check could not be completed; customer not created. Please retry."
	}

	// ALREADY EKYC CASE
	if c.Status == "ALREADY_EKYC" {
		resp.Message = fmt.Sprintf("already ekyc done for the customer id %d", c.CustomerID)
		resp.CustomerID = &c.CustomerID
	}

	// EXISTING CUSTOMER CASE — aadhaar/pan already on file; return that customer
	// instead of blocking, so the caller can continue against the existing record.
	if c.Status == "EXISTING" {
		resp.Message = "existing customer found"
		resp.CustomerID = &c.CustomerID
		resp.MatchesFound = len(c.DedupWarnings)
		matches := make([]MatchedCustomerMatch, 0, len(c.DedupWarnings))
		for _, m := range c.DedupWarnings {
			matches = append(matches, MatchedCustomerMatch{
				CustomerID:     m.ExistingCustomerID,
				CustomerNumber: m.ExistingCustomerNumber,
				Score:          m.Score,
				MatchedFields:  m.MatchedFields,
				Recommendation: m.Recommendation,
			})
		}
		resp.MatchedCustomers = matches
	}

	status := port.CreateSuccess
	if c.Action == "UPDATE" {
		status = port.UpdateSuccess
	}
	if c.Status == "DUPLICATE" {
		status = port.StatusCodeAndMessage{
			StatusCode: 409,
			Message:    "duplicate customer found; customer not created",
			Success:    false,
		}
	}
	if c.Status == "DEDUP_FAILED" {
		status = port.StatusCodeAndMessage{
			StatusCode: 503,
			Message:    "duplicate check could not be completed; customer not created",
			Success:    false,
		}
	}
	if c.Status == "ALREADY_EKYC" {
		status = port.StatusCodeAndMessage{
			StatusCode: 409,
			Message:    fmt.Sprintf("already ekyc done for the customer id %d", c.CustomerID),
			Success:    false,
		}
	}
	if c.Status == "EXISTING" {
		status = port.StatusCodeAndMessage{
			StatusCode: 200,
			Message:    "existing customer found",
			Success:    true,
		}
	}

	return &CustomerCreate{
		StatusCodeAndMessage: status,
		Data:                 resp,
	}
}

func NewDedupByNameAndDOBResponse(matches []dto.DedupMatch) *DedupByNameAndDOBResponse {
	var respMatches []MatchedCustomerMatch
	for _, m := range matches {
		respMatches = append(respMatches, MatchedCustomerMatch{
			CustomerID:     m.ExistingCustomerID,
			CustomerNumber: m.ExistingCustomerNumber,
			FirstName:      m.FirstName,
			MiddleName:     m.MiddleName,
			LastName:       m.LastName,
			DOB:            m.DOB,
			Score:          m.Score,
			MatchedFields:  m.MatchedFields,
			Recommendation: m.Recommendation,
		})
	}

	return &DedupByNameAndDOBResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: 200,
			Message:    "success",
			Success:    true,
		},
		MatchesFound: len(respMatches),
		Matches:      respMatches,
	}
}

type CustomerContactCreateData struct {
	Status       string `json:"status"`
	Message      string `json:"message"`
	CustomerID   int64  `json:"customer_id"`
	ContactValue string `json:"contact_value,omitempty"`
}

type DedupByNameAndDOBResponse struct {
	port.StatusCodeAndMessage
	MatchesFound int                    `json:"matches_found"`
	Matches      []MatchedCustomerMatch `json:"matches"`
}

type CustomerContactCreateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CustomerContactCreateData `json:"data"`
}

func NewCustomerContactCreateResponse(c dto.CustomerContactOutput, action string) *CustomerContactCreateResponse {

	var contactValue string

	if c.Contact != nil {
		contactValue = c.Contact.ContactValue
	}

	message := "Contact created successfully"
	if action == "UPDATE" {
		message = "Contact updated successfully"
	}

	return &CustomerContactCreateResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data: CustomerContactCreateData{
			Status:       "SUCCESS",
			Message:      message,
			CustomerID:   c.CustomerID,
			ContactValue: contactValue,
		},
	}
}

type VerifyCustomerDetailsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      *dto.VerifyCustomerDetailsResult `json:"data"`
}

func NewVerifyCustomerDetailsResponse(result *dto.VerifyCustomerDetailsResult, message string) *VerifyCustomerDetailsResponse {
	if message == "" {
		message = "data retrieved successfully"
	}
	return &VerifyCustomerDetailsResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: 200,
			Success:    true,
			Message:    message,
		},
		Data: result,
	}
}

type GetCustomerPhotoData struct {
	PhotoBase64       string `json:"photo_base64"`
	PhotoUploadSource string `json:"photo_upload_source"`
}

type GetCustomerPhotoResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      GetCustomerPhotoData `json:"data"`
}

func NewGetCustomerPhotoResponse(photoBase64 string, photoUploadSource string) *GetCustomerPhotoResponse {
	return &GetCustomerPhotoResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: GetCustomerPhotoData{
			PhotoBase64:       photoBase64,
			PhotoUploadSource: photoUploadSource,
		},
	}
}

type VerifyCustomerOTPData struct {
	RequestID  string `json:"request_id"`
	CustomerID int64  `json:"customer_id"`
	IsVerified bool   `json:"is_verified"`
	Message    string `json:"message"`
}

type VerifyCustomerOTPResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      VerifyCustomerOTPData `json:"data"`
}

func NewVerifyCustomerOTPResponse(requestID string, customerID int64, isVerified bool, message string) *VerifyCustomerOTPResponse {
	return &VerifyCustomerOTPResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: VerifyCustomerOTPData{
			RequestID:  requestID,
			CustomerID: customerID,
			IsVerified: isVerified,
			Message:    message,
		},
	}
}

