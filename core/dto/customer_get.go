package dto

import "time"

type CustomerGetInput struct {
	LookupType      string   `json:"lookup_type"`
	CustomerID      string   `json:"customer_id,omitempty"`
	CustomerNumber  string   `json:"customer_number,omitempty"`
	IncludeSections []string `json:"include_sections"`
}

type CustomerGetOutput struct {
	CustomerID     string              `json:"customer_id"`
	CustomerNumber string              `json:"customer_number"`
	Identity       CustomerIdentityOut `json:"identity"`
	// Documents           DocumentRefsOut        `json:"documents"`
	Flags              CustomerFlagsOut       `json:"flags"`
	Addresses          []AddressOut           `json:"addresses,omitempty"`
	Contacts           []ContactOut           `json:"contacts,omitempty"`
	Employment         *EmploymentOut         `json:"employment,omitempty"`
	BankAccounts       []BankAccountOut       `json:"bank_accounts,omitempty"`
	PaymentInstruments []PaymentInstrumentOut `json:"payment_instruments,omitempty"`
	Policies           []PolicyOut            `json:"policies,omitempty"`
	AdditionalInfo     *AdditionalInfoOut     `json:"additional_info,omitempty"`
	Preferences        map[string]string      `json:"preferences,omitempty"`
	Roles              []RoleOut              `json:"roles,omitempty"`
	Status             string                 `json:"status"`
	Version            int                    `json:"version"`
	CreatedAt          string                 `json:"created_at"`
	UpdatedAt          string                 `json:"updated_at"`
}

type CustomerIdentityOut struct {
	FirstName   string `json:"first_name"`
	MiddleName  string `json:"middle_name,omitempty"`
	LastName    string `json:"last_name"`
	DOB         string `json:"date_of_birth"`
	Gender      string `json:"gender"`
	Nationality string `json:"nationality"`
	// CountryOfResidence  string `json:"country_of_residence"`
	MaritalStatus       string `json:"marital_status,omitempty"`
	Salutation          string `json:"salutation,omitempty"`
	FatherName          string `json:"father_name,omitempty"`
	HusbandName         string `json:"husband_name,omitempty"`
	InsuredProposerSame bool   `json:"is_insured_proposer_same"`
	CreatedBy           int64  `json:"created_by,omitempty"`
	// AadhaarMasked       string `json:"aadhaar_masked,omitempty"`
	// PANNumber           string `json:"pan_number,omitempty"`
	EIAID      string `json:"eia_id,omitempty"`
	CKYCNumber string `json:"ckyc_number,omitempty"`
	GCIFId     string `json:"gcif_id,omitempty"`
}

type DocumentRefsOut struct {
	AadhaarMasked string `json:"aadhaar_masked,omitempty"`
	PANNumber     string `json:"pan_number,omitempty"`
	EIAID         string `json:"eia_id,omitempty"`
	CKYCNumber    string `json:"ckyc_number,omitempty"`
	GCIFId        string `json:"gcif_id,omitempty"`
}

type CustomerFlagsOut struct {
	KYCStatus *string `json:"kyc_status"`
	KYCLevel  *string `json:"kyc_level,omitempty"`
	AMLStatus *string `json:"aml_status"`
	FraudFlag *string `json:"fraud_flag"`
}

type AddressOut struct {
	AddressID     string `json:"address_id"`
	AddressType   string `json:"address_type"`
	Line1         string `json:"address_line1"`
	Line2         string `json:"address_line2,omitempty"`
	Village       string `json:"village,omitempty"`
	Mandal        string `json:"mandal,omitempty"`
	City          string `json:"city"`
	District      string `json:"district"`
	State         string `json:"state"`
	Country       string `json:"country"`
	PinCode       string `json:"pincode"`
	Version       int    `json:"version"`
	IsActive      bool   `json:"is_active"`
	EffectiveFrom string `json:"effective_from"`
	EffectiveTo   string `json:"effective_to,omitempty"`
}

type ContactOut struct {
	ContactID    string `json:"contact_id"`
	ContactType  string `json:"contact_type"`
	ContactValue string `json:"contact_value"`
	IsPrimary    bool   `json:"is_primary"`
	IsVerified   bool   `json:"is_verified"`
	IsActive     bool   `json:"is_active"`
}

type EmploymentOut struct {
	EmploymentID        string  `json:"employment_id"`
	Occupation          string  `json:"occupation"`
	PAODDOCode          string  `json:"pao_ddo_code,omitempty"`
	Organization        string  `json:"organization,omitempty"`
	Designation         string  `json:"designation,omitempty"`
	DateOfEntry         string  `json:"date_of_entry,omitempty"`
	SuperiorDesignation string  `json:"superior_designation,omitempty"`
	MonthlyIncome       float64 `json:"monthly_income,omitempty"`
	Qualification       string  `json:"qualification,omitempty"`
	IsActive            bool    `json:"is_active"`
}

type BankAccountOut struct {
	BankID              string `json:"bank_id"`
	AccountNumberMasked string `json:"account_number_masked"`
	IFSCCode            string `json:"ifsc_code"`
	BankName            string `json:"bank_name"`
	BranchName          string `json:"branch_name,omitempty"`
	AccountType         string `json:"account_type"`
	Purpose             string `json:"purpose"`
	IsPrimary           bool   `json:"is_primary"`
	IsActive            bool   `json:"is_active"`
}

type PaymentInstrumentOut struct {
	ID               string  `json:"payment_id"`
	BankAccountID    string  `json:"bank_account_id"`
	InstrumentType   string  `json:"instrument_type"`
	MandateReference string  `json:"mandate_reference"`
	MaxAmount        float64 `json:"max_amount"`
	Frequency        string  `json:"frequency"`
	StartDate        string  `json:"start_date"`
	EndDate          string  `json:"end_date,omitempty"`
	Status           string  `json:"status"`
}

type PolicyOut struct {
	PolicyNumber     string  `json:"policy_number"`
	CustomerID       int64   `json:"customer_id"`
	IsActive         bool    `json:"is_active"`
	ProductType      string  `json:"product_type"`
	ProductName      string  `json:"product_name"`
	SumAssured       float64 `json:"sum_assured"`
	Premium          float64 `json:"premium"`
	PolicyStatus     string  `json:"policy_status"`
	MaturityDate     string  `json:"maturity_date"`
	OldCustomerID    int64   `json:"old_customer_id"`
	PaymentMode      string  `json:"payment_mode"`
	PaymentFrequency string  `json:"payment_frequency"`
	ProductCategory  string  `json:"product_category"`
	CreatedBy        string  `json:"created_by"`
	UpdatedBy        string  `json:"updated_by"`
}

type AdditionalInfoOut struct {
	MarksOfId1              string `json:"marks_of_id_1,omitempty"`
	MarksOfId2              string `json:"marks_of_id_2,omitempty"`
	NumChildren             *int   `json:"num_children,omitempty"`
	DateLastDelivery        string `json:"date_last_delivery,omitempty"`
	ExpectedMonthOfDelivery string `json:"expected_month_of_delivery,omitempty"`
	MothersName             string `json:"mothers_name,omitempty"`
	ParentsPolicyNumber     string `json:"parents_policy_number,omitempty"`
	AgeProofType            string `json:"age_proof_type,omitempty"`
	PolicyTakenUnder        string `json:"policy_taken_under,omitempty"`
	HUFDetails              string `json:"huf_details,omitempty"`
	MWPADetails             string `json:"mwpa_details,omitempty"`
}

type RoleOut struct {
	RoleID          string  `json:"role_id"`
	CustomerID      string  `json:"customer_id"`
	RoleType        string  `json:"role_type"`
	PolicyID        string  `json:"policy_id"`
	EffectiveFrom   string  `json:"effective_from"`
	EffectiveTo     string  `json:"effective_to,omitempty"`
	IsActive        bool    `json:"is_active"`
	Relationship    string  `json:"relationship,omitempty"`
	SharePercentage float64 `json:"share_percentage,omitempty"`
}

type VerifyCustomerDetailsResult struct {
	RequestID      string     `json:"request_id,omitempty"`
	TicketNumber   string     `json:"ticket_number,omitempty"`
	CustomerID     int64      `json:"customer_id"`
	CustomerName   string     `json:"customer_name"`
	CustomerEmail  string     `json:"customer_email"`
	OTPReferenceID string     `json:"otp_reference_id,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
}

