package domain

import (
	"encoding/json"
	"time"
)

type CustomerMaster struct {
	ID             int64     `db:"id"`
	CustomerID     string    `db:"customer_id"`
	CustomerNumber string    `db:"customer_number"`
	FirstName      string    `db:"first_name"`
	MiddleName     *string   `db:"middle_name"`
	LastName       string    `db:"last_name"`
	DOB            time.Time `db:"date_of_birth"`
	Gender         string    `db:"gender"`
	Nationality    string    `db:"nationality"`
	// CountryOfResidence  string    `db:"country_of_residence"`
	MaritalStatus       *string `db:"marital_status"`
	Salutation          *string `db:"salutation"`
	FatherName          *string `db:"father_name"`
	HusbandName         *string `db:"husband_name"`
	InsuredProposerSame bool    `db:"is_insured_proposer_same"`
	// AadhaarMasked       *string   `db:"aadhaar_masked"`
	// PANNumber           *string   `db:"pan_number"`
	EIAID      *string   `db:"eia_id"`
	CKYCNumber *string   `db:"ckyc_number"`
	GCIFId     *string   `db:"gcif_id"`
	KYCStatus  *string   `db:"kyc_status"`
	KYCLevel   *string   `db:"kyc_level"`
	AMLStatus  string    `db:"aml_status"`
	FraudFlag  string    `db:"fraud_flag"`
	Status     string    `db:"customer_status"`
	Version    int       `db:"version_id"`
	CreatedAt  time.Time `db:"created_at"`
	UpdatedAt  time.Time `db:"updated_at"`
	CreatedBy  *int64    `db:"created_by"`
}

type Customer struct {
	CustomerID     int64     `db:"customer_id"`
	CustomerNumber string    `db:"customer_number"`
	FirstName      string    `db:"first_name"`
	MiddleName     *string   `db:"middle_name"`
	LastName       string    `db:"last_name"`
	DOB            time.Time `db:"date_of_birth"`
	Gender         string    `db:"gender"`
	KYCStatus      *string   `db:"kyc_status"`
	Status         string    `db:"customer_status"`
}

type PolicyMapping struct {
	PolicyNumber     string     `db:"policy_number"`
	CustomerID       int64      `db:"customer_id"`
	IsActive         bool       `db:"is_active"`
	CreatedAt        time.Time  `db:"created_at"`
	ProductType      *string    `db:"product_type"`
	ProductName      *string    `db:"product_name"`
	SumAssured       float64    `db:"sum_assured"`
	Premium          *float64   `db:"premium"`
	CreatedBy        *string    `db:"created_by"`
	UpdatedBy        *string    `db:"updated_by"`
	LastSignalReceived *string    `db:"last_signal_received"`
	PolicyStatus     string     `db:"policy_status"`
	MaturityDate     *time.Time `db:"maturity_date"`
	OldCustomerID    *int64     `db:"old_customer_id"`
	PaymentMode      *string    `db:"payment_mode"`
	PaymentFrequency *string    `db:"payment_frequency"`
	AgentCode        *string    `db:"agent_code"`
	ProductCategory  *string    `db:"product_category"`
}

type CustomerWithContactAddress struct {
	CustomerID     int64     `db:"customer_id"`
	CustomerNumber *string   `db:"customer_number"`
	FirstName      string    `db:"first_name"`
	MiddleName     string    `db:"middle_name"`
	LastName            string    `db:"last_name"`
	DateOfBirth         time.Time `db:"date_of_birth"`
	Gender              *string   `db:"gender"`
	Salutation          *string   `db:"salutation"`
	MaritalStatus       *string   `db:"marital_status"`
	FatherName          *string   `db:"father_name"`
	HusbandName         *string   `db:"husband_name"`
	InsuredProposerSame bool      `db:"is_insured_proposer_same"`
	KycStatus           string    `db:"kyc_status"`
	CustomerStatus      string    `db:"customer_status"`
	Channel             *string   `db:"channel"`
	PhotoURL            *string   `db:"photo_url"`
	PhotoUploadSource   *string   `db:"photo_upload_source"`

	Mobile       string `db:"mobile"`
	Email        string `db:"email"`
	ReferenceKey string `db:"reference_key"`
	Ekyc         bool   `db:"ekyc"`
	EkycSource   string `db:"ekyc_source"`
	PAN          string `db:"pan"`
	Aadhaar      string `db:"aadhaar"`

	Addresses []Addresses `db:"addresses"`
	BankAccounts []CustomerBankAccount `db:"bank_accounts"`
	//employment details
	Occupation          string     `db:"occupation"`
	PAODDOCode          *string    `db:"pao_ddo_code"`
	Organization        *string    `db:"organization"`
	Designation         *string    `db:"designation"`
	DateOfEntry         *time.Time `db:"date_of_entry"`
	SuperiorDesignation *string    `db:"superior_designation"`
	MonthlyIncome       *float64   `db:"monthly_income"`
	AnnualIncome        *float64   `db:"annual_income"`
	Qualification       *string    `db:"qualification"`
	//Employment          Employment  `db:"employement"`

	//additional info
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

	//Preference
	PreferenceKey   string `db:"preference_key"`
	PreferenceValue string `db:"preference_value"`
}

type Addresses struct {
	AddressType  string `db:"address_type"`
	AddressLine1 string `db:"address_line1"`
	AddressLine2 string `db:"address_line2"`
	Village      string `db:"village"`
	Mandal       string `db:"mandal"`
	District     string `db:"district"`
	City         string `db:"city"`
	State        string `db:"state"`
	Pincode      string `db:"pincode"`
	Country      string `db:"country"`
}
