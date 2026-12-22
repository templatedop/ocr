package response

import (
	"customer-service/core/domain"
	"customer-service/core/port"
	"encoding/json"
	"time"
)

type PolicyCustomerMappingData struct {
	PolicyNumber    string  `json:"policy_number"`
	CustomerID      int64   `json:"customer_id"`
	IsActive        bool    `json:"is_active"`
	ProductType     string  `json:"product_type,omitempty"`
	ProductName     string  `json:"product_name,omitempty"`
	SumAssured      float64 `json:"sum_assured,omitempty"`
	Premium         float64 `json:"premium,omitempty"`
	PolicyStatus    string  `json:"policy_status,omitempty"`
	ProductCategory string  `json:"product_category,omitempty"`
	Registered      bool    `json:"registered"`
	Error           string  `json:"error,omitempty"`
}

type PolicyCustomerMappingBatchData struct {
	Total      int                         `json:"total"`
	Successful int                         `json:"successful"`
	Failed     int                         `json:"failed"`
	Results    []PolicyCustomerMappingData `json:"results"`
}

type PolicyCustomerMappingResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PolicyCustomerMappingBatchData `json:"data"`
}

func NewPolicyCustomerMappingResponse(results []PolicyCustomerMappingData, failed int) *PolicyCustomerMappingResponse {
	return &PolicyCustomerMappingResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data: PolicyCustomerMappingBatchData{
			Total:      len(results),
			Successful: len(results) - failed,
			Failed:     failed,
			Results:    results,
		},
	}
}

type PolicyDetails struct {
	PolicyNumber string  `json:"policy_number"`
	SumAssured   float64 `json:"sum_assured"`
	PolicyStatus string  `json:"policy_status"`
	AgentCode    string  `json:"agent_code"`
}

type PolicyCustomerMappingDetailsResult struct {
	CustomerID           int64           `json:"customer_id"`
	CustomerName         string          `json:"customer_name"`
	AggregatedSumAssured float64         `json:"aggregated_sum_assured"`
	Policies             []PolicyDetails `json:"policy_details"`
}

type PolicyCustomerMappingDetailsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PolicyCustomerMappingDetailsResult `json:"data"`
}

func NewPolicyCustomerMappingDetailsResponse(results []domain.PolicyMapping, customerName string) *PolicyCustomerMappingDetailsResponse {

	var sum float64
	var policies []PolicyDetails
	var customerID int64

	if len(results) > 0 {
		customerID = results[0].CustomerID
	}
	for _, r := range results {
		sum += r.SumAssured
		var agentCode string
		if r.AgentCode != nil {
			agentCode = *r.AgentCode
		}
		policies = append(policies, PolicyDetails{
			PolicyNumber: r.PolicyNumber,
			SumAssured:   r.SumAssured,
			PolicyStatus: r.PolicyStatus,
			AgentCode:    agentCode,
		})
	}
	return &PolicyCustomerMappingDetailsResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: PolicyCustomerMappingDetailsResult{
			CustomerID:           customerID,
			CustomerName:         customerName,
			AggregatedSumAssured: sum,
			Policies:             policies,
		},
	}
}

type CustomerByPolicyData struct {
	PolicyNumber    string   `json:"policy_number"`
	CustomerID      int64    `json:"customer_id"`
	IsActive        bool     `json:"is_active"`
	ProductType     *string  `json:"product_type,omitempty"`
	ProductName     *string  `json:"product_name,omitempty"`
	SumAssured      *float64 `json:"sum_assured,omitempty"`
	Premium         *float64 `json:"premium,omitempty"`
	PolicyStatus    *string  `json:"policy_status,omitempty"`
	ProductCategory *string  `json:"product_category,omitempty"`
}

type CustomerByPolicyResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CustomerByPolicyData `json:"data"`
}

func NewCustomerByPolicyResponse(d domain.PolicyCustomerLookup) *CustomerByPolicyResponse {
	return &CustomerByPolicyResponse{
		StatusCodeAndMessage: port.FetchSuccess, // or whatever status const you use
		Data: CustomerByPolicyData{
			PolicyNumber:    d.PolicyNumber,
			CustomerID:      d.CustomerID,
			IsActive:        d.IsActive,
			ProductType:     d.ProductType,
			ProductName:     d.ProductName,
			SumAssured:      d.SumAssured,
			Premium:         d.Premium,
			PolicyStatus:    d.PolicyStatus,
			ProductCategory: d.ProductCategory,
		},
	}
}

type UpdateCustomerPolicyData struct {
	PolicyNumber string `json:"policy_number"`
	CustomerID   int64  `json:"customer_id"`
}

type PolicyMappingUpdateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      UpdateCustomerPolicyData `json:"data"`
}

func NewPolicyMappingUpdateResponse(customerID int64, policyNumber string) *PolicyMappingUpdateResponse {
	return &PolicyMappingUpdateResponse{
		StatusCodeAndMessage: port.UpdateSuccess, // or whatever status const you use
		Data: UpdateCustomerPolicyData{
			PolicyNumber: policyNumber,
			CustomerID:   customerID,
		},
	}
}

// resp/policy_customer_mapping.go

// Existing PolicyCustomerMappingDetailsResponse and
// NewPolicyCustomerMappingDetailsResponse stay exactly as you have them.

type AddressDetails struct {
	AddressType string `json:"address_type"`
	Line1       string `json:"address_line1"`
	Line2       string `json:"address_line2"`
	Village     string `json:"village"`
	Mandal      string `json:"mandal"`
	District    string `json:"district"`
	City        string `json:"city"`
	State       string `json:"state"`
	Pincode     string `json:"pincode"`
	Country     string `json:"country"`
}

type Employment struct {
	Occupation          string     `db:"occupation"`
	PAODDOCode          *string    `db:"pao_ddo_code"`
	Organization        *string    `db:"organization"`
	Designation         *string    `db:"designation"`
	DateOfEntry         *time.Time `db:"date_of_entry"`
	SuperiorDesignation *string    `db:"superior_designation"`
	MonthlyIncome       *float64   `db:"monthly_income"`
	AnnualIncome        *float64   `db:"annual_income"`
	Qualification       *string    `db:"qualification"`
}

type AdditionalInfo struct {
	MarksOfId1              *string         `db:"marks_of_id_1"`
	MarksOfId2              *string         `db:"marks_of_id_2"`
	NumChildren             *int            `db:"num_children"`
	DateLastDelivery        *time.Time      `db:"date_last_delivery"`
	ExpectedMonthOfDelivery *string         `db:"expected_month_of_delivery"`
	MothersName             *string         `db:"mothers_name"`
	ParentsPolicyNumber     *string         `db:"parents_policy_number"`
	AgeProofType            *string         `db:"age_proof_type"`
	PolicyTakenUnder        *string         `db:"policy_taken_under"`
	HUFDetails              json.RawMessage `db:"huf_details"`
	MWPADetails             json.RawMessage `db:"mwpa_details"`
}

type Preference struct {
	PreferenceKey   string `db:"preference_key"`
	PreferenceValue string `db:"preference_value"`
}

type BankAccountDetails struct {
	BankID              int64   `json:"bank_id"`
	AccountNumber       string  `json:"account_number"`
	AccountNumberMasked string  `json:"account_number_masked"`
	IFSCCode            string  `json:"ifsc_code"`
	BankName            string  `json:"bank_name"`
	BranchName          *string `json:"branch_name"`
	AccountType         string  `json:"account_type"`
	Purpose             string  `json:"purpose"`
	IsPrimary           bool    `json:"is_primary"`
	IsActive            bool    `json:"is_active"`
}

type CustomerBasicDetails struct {
	CustomerID     int64  `json:"customer_id"`
	CustomerNumber string `json:"customer_number"`
	Salutation     string `json:"salutation"`
	FisrtName      string `json:"first_name"`
	MiddleName     string `json:"middle_name"`
	LastName       string `json:"last_name"`
	//CustomerName   string         `json:"customer_name"`
	DateOfBirth         string               `json:"date_of_birth"`
	Gender              string               `json:"gender"`
	MaritalStatus       string               `json:"marital_status"`
	FatherName          string               `json:"father_name"`
	HusbandName         string               `json:"husband_name"`
	InsuredProposerSame bool                 `json:"is_insured_proposer_same"`
	KycStatus           string               `json:"kyc_status"`
	CustomerStatus      string               `json:"customer_status"`
	Mobile              string               `json:"mobile"`
	Email               string               `json:"email"`
	ReferenceKey        string               `json:"reference_key"`
	Ekyc                bool                 `json:"ekyc"`
	EkycSource          string               `json:"ekyc_source"`
	PAN                 string               `json:"pan"`
	Aadhaar             string               `json:"aadhaar_number"`
	Channel             string               `json:"channel"`
	PhotoBase64         string               `json:"photo_base64"`
	PhotoUploadSource   string               `json:"photo_upload_source"`
	Address             []AddressDetails     `json:"address"`
	Employment          Employment           `json:"employment"`
	BankDetails         []BankAccountDetails `json:"bank_details"`
	// AdditionalInfo AdditionalInfo   `json:"additionalInfo"`
	// Preference     Preference       `json:"preference"`
}

type CustomerSearchResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
}

type PolicyDetailItem struct {
	PolicyNumber       string     `json:"policy_number"`
	CreatedAt          time.Time  `json:"created_at"`
	ProductType        *string    `json:"product_type"`
	ProductName        *string    `json:"product_name"`
	SumAssured         float64    `json:"sum_assured"`
	Premium            *float64   `json:"premium"`
	PolicyStatus       string     `json:"policy_status"`
	LastSignalReceived *string    `json:"last_signal_received,omitempty"`
	MaturityDate       *time.Time `json:"maturity_date"`
	OldCustomerID      *int64     `json:"old_customer_id"`
	PaymentMode        *string    `json:"payment_mode"`
	PaymentFrequency   *string    `json:"payment_frequency"`
	AgentCode          string     `json:"agent_code"`
	ProductCategory    *string    `json:"product_category"`
	CreatedBy          *string    `json:"created_by"`
	UpdatedBy          *string    `json:"updated_by"`
}

// Inner data — what goes inside the "data" key
type PolicyCustomerMappingFullDetailsResult struct {
	Customer             CustomerBasicDetails `json:"customer"`
	AggregatedSumAssured float64              `json:"aggregated_sum_assured"`
	PolicyDetails        []PolicyDetailItem   `json:"policy_details"`
}

// Full envelope — matches the shape of your other responses
type PolicyCustomerMappingFullDetailsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      PolicyCustomerMappingFullDetailsResult `json:"data"`
}

type CustomerSearchListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      []PolicyCustomerMappingFullDetailsResult `json:"data"`
}

type RequestCustomerSearchOTPResult struct {
	OTPReferenceID string
	ExpiresAt      time.Time
}

type RequestCustomerSearchOTPResponse struct {
	RequestID      string    `json:"request_id"`
	TicketNumber   string    `json:"ticket_number"`
	OTPReferenceID string    `json:"otp_reference_id"`
	CustomerID     *int64    `json:"customer_id,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
}

type VerifyCustomerSearchOTPResponse struct {
	RequestID  string `json:"request_id"`
	CustomerID *int64 `json:"customer_id,omitempty"`
	Verified   bool   `json:"verified"`
	Message   string `json:"message"`
}

func BuildPolicyCustomerMappingFullDetailsResult(
	cust domain.CustomerWithContactAddress,
	mappings []domain.PolicyMapping,
	photoBase64 string,
	photoUploadSource string,
) PolicyCustomerMappingFullDetailsResult {
	customerNumber := ""
	if cust.CustomerNumber != nil {
		customerNumber = *cust.CustomerNumber
	}

	gender := ""
	if cust.Gender != nil {
		gender = *cust.Gender
	}

	policies := make([]PolicyDetailItem, 0, len(mappings))
	var aggregate float64
	for _, m := range mappings {
		var agentCode string
		if m.AgentCode != nil {
			agentCode = *m.AgentCode
		}

		var lastSignalReceived *string
		if m.LastSignalReceived != nil {
			lastSignalReceived = m.LastSignalReceived
		}

		policies = append(policies, PolicyDetailItem{
			PolicyNumber:       m.PolicyNumber,
			CreatedAt:          m.CreatedAt,
			ProductType:        m.ProductType,
			ProductName:        m.ProductName,
			SumAssured:         m.SumAssured,
			Premium:            m.Premium,
			PolicyStatus:       m.PolicyStatus,
			LastSignalReceived: lastSignalReceived,
			MaturityDate:       m.MaturityDate,
			OldCustomerID:      m.OldCustomerID,
			PaymentMode:        m.PaymentMode,
			PaymentFrequency:   m.PaymentFrequency,
			AgentCode:          agentCode,
			ProductCategory:    m.ProductCategory,
			CreatedBy:          m.CreatedBy,
			UpdatedBy:          m.UpdatedBy,
		})
		aggregate += m.SumAssured
	}

	addresses := make([]AddressDetails, 0, len(cust.Addresses))
	for _, addr := range cust.Addresses {
		addresses = append(addresses, AddressDetails{
			AddressType: addr.AddressType,
			Line1:       addr.AddressLine1,
			Line2:       addr.AddressLine2,
			Village:     addr.Village,
			Mandal:      addr.Mandal,
			District:    addr.District,
			City:        addr.City,
			State:       addr.State,
			Pincode:     addr.Pincode,
			Country:     addr.Country,
		})
	}
	employment := Employment{
		Occupation:          cust.Occupation,
		PAODDOCode:          cust.PAODDOCode,
		Organization:        cust.Organization,
		Designation:         cust.Designation,
		DateOfEntry:         cust.DateOfEntry,
		SuperiorDesignation: cust.SuperiorDesignation,
		MonthlyIncome:       cust.MonthlyIncome,
		AnnualIncome:        cust.AnnualIncome,
		Qualification:       cust.Qualification,
	}

	bankAccounts := make([]BankAccountDetails, 0, len(cust.BankAccounts))
	for _, ba := range cust.BankAccounts {
		bankAccounts = append(bankAccounts, BankAccountDetails{
			BankID:              ba.BankID,
			AccountNumber:       ba.AccountNumber,
			AccountNumberMasked: ba.AccountNumberMasked,
			IFSCCode:            ba.IFSCCode,
			BankName:            ba.BankName,
			BranchName:          ba.BranchName,
			AccountType:         ba.AccountType,
			Purpose:             ba.Purpose,
			IsPrimary:           ba.IsPrimary,
			IsActive:            ba.IsActive,
		})
	}

	return PolicyCustomerMappingFullDetailsResult{
		Customer: CustomerBasicDetails{
			CustomerID:          cust.CustomerID,
			CustomerNumber:      customerNumber,
			Salutation:          PtrToStr(cust.Salutation),
			FisrtName:           cust.FirstName,
			MiddleName:          cust.MiddleName,
			LastName:            cust.LastName,
			MaritalStatus:       PtrToStr(cust.MaritalStatus),
			FatherName:          PtrToStr(cust.FatherName),
			HusbandName:         PtrToStr(cust.HusbandName),
			DateOfBirth:         cust.DateOfBirth.Format("2006-01-02"),
			Gender:              gender,
			InsuredProposerSame: cust.InsuredProposerSame,
			KycStatus:           cust.KycStatus,
			CustomerStatus:      cust.CustomerStatus,
			Mobile:              cust.Mobile,
			Email:               cust.Email,
			ReferenceKey:        cust.ReferenceKey,
			Ekyc:                cust.Ekyc,
			EkycSource:          cust.EkycSource,
			PAN:                 cust.PAN,
			Aadhaar:             cust.Aadhaar,
			Channel:             PtrToStr(cust.Channel),
			PhotoBase64:         photoBase64,
			PhotoUploadSource:   photoUploadSource,
			Address:             addresses,
			Employment:          employment,
			BankDetails:         bankAccounts,
		},
		AggregatedSumAssured: aggregate,
		PolicyDetails:        policies,
	}
}

func NewPolicyCustomerMappingFullDetailsResponse(
	cust domain.CustomerWithContactAddress,
	mappings []domain.PolicyMapping,
	photoBase64 string,
	photoUploadSource string,
) *PolicyCustomerMappingFullDetailsResponse {
	result := BuildPolicyCustomerMappingFullDetailsResult(cust, mappings, photoBase64, photoUploadSource)
	return &PolicyCustomerMappingFullDetailsResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 result,
	}
}

func NewCustomerSearchListResponse(items []PolicyCustomerMappingFullDetailsResult) *CustomerSearchListResponse {
	return &CustomerSearchListResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 items,
	}
}

func PtrToStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
