package dto

import "encoding/json"

type AuditFields struct {
	CreatedBy  *int64 `json:"created_by,omitempty"`
	UpdatedBy  *int64 `json:"updated_by,omitempty"`
	ApprovedBy *int64 `json:"approved_by,omitempty"`
}

type CustomerCreateBatchInput struct {
	CustomerID int64               `json:"customer_id"`
	Input      CustomerCreateInput `json:"input"`
}

type CustomerCreateInput struct {
	IdempotencyKey string                `json:"idempotency_key" validate:"required,min=1,max=100"`
	ProductType    string                `json:"product_type" validate:"required,oneof=PLI RPLI"`
	Identity       CustomerIdentityInput `json:"identity" validate:"required"`
	Documents      *DocumentRefsInput    `json:"documents,omitempty"`
	Addresses      []AddressInput        `json:"addresses" validate:"required,min=1,dive"`
	Contacts       []ContactInput        `json:"contacts" validate:"required,min=1,dive"`
	Employment     *EmploymentInput      `json:"employment,omitempty"`
	BankAccounts   []BankAccountInput    `json:"bank_accounts,omitempty" validate:"dive"`
	AdditionalInfo *AdditionalInfoInput  `json:"additional_info,omitempty"`
	Preferences    []PreferenceInput     `json:"preferences,omitempty" validate:"dive"`
	Consents       []ConsentInput        `json:"consents,omitempty" validate:"dive"`
	Channel        string                `json:"channel,omitempty" validate:"omitempty,oneof=CPC AGENT MOBILE WEBSITE"`
	// ReferenceKey is the UIDAI vault handle produced by the Aadhaar OTP eKYC
	// flow. Only the EAADHAR source produces one — a DigiLocker e-Aadhaar
	// response carries no reference key, so this stays empty there.
	ReferenceKey string `json:"reference_key,omitempty" validate:"omitempty,min=1,max=100"`
	EKYC         bool   `json:"ekyc"`
	// Source is the eKYC channel: EAADHAR (Aadhaar OTP via UIDAI vault) or
	// DIGILOCKER (DigiLocker e-Aadhaar). Set whenever EKYC is true.
	Source     string `json:"source,omitempty" validate:"omitempty,oneof=DIGILOCKER EAADHAR"`
	CustomerID *int64 `json:"customer_id,omitempty"`
	// ECMS document and photo payloads for post-create activity upload
	FileBase64   string `json:"file_base64,omitempty"`
	FileName     string `json:"file_name,omitempty"`
	DocumentType string `json:"document_type,omitempty"`
	PhotoBase64  string `json:"photo_base64,omitempty"`
}

type CustomerIdentityInput struct {
	FirstName           string `json:"first_name" validate:"required,min=1,max=100"`
	MiddleName          string `json:"middle_name,omitempty" validate:"omitempty,max=100"`
	LastName            string `json:"last_name,omitempty" validate:"omitempty,max=100"`
	DOB                 string `json:"date_of_birth" validate:"required,datetime=2006-01-02"`
	Gender              string `json:"gender" validate:"required,oneof=MALE FEMALE OTHER"`
	Nationality         string `json:"nationality,omitempty" validate:"omitempty,min=2,max=50"`
	MaritalStatus       string `json:"marital_status,omitempty" validate:"omitempty,oneof=SINGLE MARRIED DIVORCED WIDOWED"`
	Salutation          string `json:"salutation,omitempty" validate:"omitempty,oneof=MR MRS MS DR"`
	FatherName          string `json:"father_name,omitempty" validate:"omitempty,max=200"`
	HusbandName         string `json:"husband_name,omitempty" validate:"omitempty,max=200"`
	EIAID               string `json:"eia_id,omitempty" validate:"omitempty,min=1,max=50"`
	CKYCNumber          string `json:"ckyc_number,omitempty" validate:"omitempty,min=1,max=50"`
	GCIFId              string `json:"gcif_id,omitempty" validate:"omitempty,min=1,max=50"`
	InsuredProposerSame bool   `json:"is_insured_proposer_same" validate:"required"`
	AuditFields
}

type DocumentRefsInput struct {
	AadhaarHash   string `json:"aadhaar_hash,omitempty" validate:"omitempty,len=64"`
	PANHash       string `json:"pan_hash,omitempty" validate:"omitempty,len=64"`
	AadhaarMasked string `json:"aadhaar_masked,omitempty" validate:"omitempty,len=12"`
	PANMasked     string `json:"pan_masked,omitempty" validate:"omitempty,len=10"`
	PANNumber     string `json:"pan_number,omitempty" validate:"omitempty,len=10"`
	Aadhaar       string `json:"aadhaar,omitempty" validate:"omitempty,len=12"`
	PAN           string `json:"pan,omitempty" validate:"omitempty,len=10"`
	AuditFields
}

type AddressInput struct {
	AddressType string `json:"address_type" validate:"required,oneof=COMMUNICATION PERMANENT EMPLOYER"`

	Line1        string `json:"address_line1" validate:"required,min=1,max=200"`
	Line2        string `json:"address_line2,omitempty" validate:"omitempty,max=200"`
	Village      string `json:"village,omitempty" validate:"omitempty,max=100"`
	Mandal       string `json:"mandal,omitempty" validate:"omitempty,max=100"`
	City         string `json:"city" validate:"required,min=1,max=100"`
	District     string `json:"district" validate:"required,min=1,max=100"`
	State        string `json:"state" validate:"required,min=1,max=50"`
	Country      string `json:"country" validate:"required,min=2,max=50"`
	PinCode      string `json:"pincode" validate:"required,len=6"`
	VersionID    int    `json:"version_id,omitempty"`
	ChangeReason string `json:"change_reason,omitempty" validate:"omitempty,max=500"`
	AuditFields
}

type ContactInput struct {
	ContactType  string `json:"contact_type" validate:"required,oneof=MOBILE EMAIL LANDLINE ALTERNATE_MOBILE WORK_EMAIL"`
	ContactValue string `json:"contact_value" validate:"required,min=1,max=100"`
	IsPrimary    bool   `json:"is_primary" validate:"required"`
	AuditFields
}

type EmploymentInput struct {
	Occupation          string        `json:"occupation" validate:"required,oneof=CENTRAL_GOVT STATE_GOVT PSU RAILWAY BANK TELECOM CONTRACTUAL JOINT_VENTURE DEFENCE PARA_MILITARY_FORCE COOPERATIVE_SOCIETY DEEMED_UNIVERSITY_EDUCATIONAL_INSTITUTION OTHER"`
	PAODDOCode          string        `json:"pao_ddo_code,omitempty" validate:"omitempty,min=1,max=50"`
	Organization        string        `json:"organization,omitempty" validate:"omitempty,max=200"`
	Designation         string        `json:"designation,omitempty" validate:"omitempty,max=100"`
	DateOfEntry         string        `json:"date_of_entry,omitempty" validate:"omitempty,datetime=2006-01-02"`
	SuperiorDesignation string        `json:"superior_designation,omitempty" validate:"omitempty,max=100"`
	MonthlyIncome       float64       `json:"monthly_income,omitempty" validate:"omitempty,min=0"`
	AnnualIncome        float64       `json:"-"` // set only by the Policy Issue path (stored as received); not part of the create-customer request
	Qualification       string        `json:"qualification,omitempty" validate:"omitempty,oneof=POST_GRADUATE GRADUATE DIPLOMA SENIOR_SECONDARY_EDUCATION HIGH_SCHOOL MIDDLE_CLASS PRIMARY_EDUCATION ILLITERATE OTHER"`
	EmployerAddress     *AddressInput `json:"employer_address,omitempty"`
	AuditFields
}

type BankAccountInput struct {
	AccountNumber string `json:"account_number" validate:"required,min=9,max=18"`
	IFSCCode      string `json:"ifsc_code" validate:"required,len=11"`
	BankName      string `json:"bank_name" validate:"required,min=1,max=100"`
	BranchName    string `json:"branch_name,omitempty" validate:"omitempty,max=100"`
	AccountType   string `json:"account_type" validate:"required,oneof=SAVINGS CURRENT SALARY NRE NRO"`
	Purpose       string `json:"purpose" validate:"required,oneof=PREMIUM_PAYMENT CLAIM_SETTLEMENT REFUND"`
	IsPrimary     bool   `json:"is_primary" validate:"required"`
	AuditFields
}

type AdditionalInfoInput struct {
	MarksOfId1              string          `json:"marks_of_id_1,omitempty" validate:"omitempty,max=100"`
	MarksOfId2              string          `json:"marks_of_id_2,omitempty" validate:"omitempty,max=100"`
	NumChildren             *int            `json:"num_children,omitempty" validate:"omitempty,min=0,max=20"`
	DateLastDelivery        string          `json:"date_last_delivery,omitempty" validate:"omitempty,datetime=2006-01-02"`
	ExpectedMonthOfDelivery string          `json:"expected_month_of_delivery,omitempty" validate:"omitempty,max=20"`
	MothersName             string          `json:"mothers_name,omitempty" validate:"omitempty,max=100"`
	ParentsPolicyNumber     string          `json:"parents_policy_number,omitempty" validate:"omitempty,max=50"`
	AgeProofType            string          `json:"age_proof_type,omitempty" validate:"omitempty,oneof=BIRTH_CERTIFICATE SCHOOL_CERTIFICATE PASSPORT AADHAAR"`
	PolicyTakenUnder        string          `json:"policy_taken_under,omitempty" validate:"omitempty,oneof=HUF MWPA"`
	HUFDetails              json.RawMessage `db:"huf_details"`
	MWPADetails             json.RawMessage `db:"mwpa_details"`
	AuditFields
}

type PreferenceInput struct {
	Key   string `json:"key" validate:"required,min=1,max=50"`
	Value string `json:"value" validate:"required,min=1,max=200"`
	AuditFields
}

type CustomerCreateOutput struct {
	CustomerID int64 `json:"customer_id"`
	// CustomerNumber string       `json:"customer_number"`
	Status        string       `json:"status"`
	Action        string       `json:"action,omitempty"`
	KycReqID      string       `json:"kyc_req_id,omitempty"`
	DedupWarnings []DedupMatch `json:"dedup_warnings,omitempty"`
	CreatedAt     string       `json:"created_at"`
	PhotoUploaded *bool        `json:"photo_uploaded,omitempty"`
	Warnings      []string     `json:"warnings,omitempty"`
}

// CustomerECMSUploadInput is the input for the UploadCustomerDocumentsECMS activity.
type CustomerECMSUploadInput struct {
	CustomerID        int64  `json:"customer_id"`
	KycReqID          string `json:"kyc_req_id,omitempty"`
	IdempotencyKey    string `json:"idempotency_key,omitempty"`
	IsEKYC            bool   `json:"is_ekyc"`
	DocumentType      string `json:"document_type,omitempty"`
	FileName          string `json:"file_name,omitempty"`
	FileBase64        string `json:"file_base64,omitempty"`
	PhotoBase64       string `json:"photo_base64,omitempty"`
	PhotoUploadSource string `json:"photo_upload_source,omitempty"`
	CreatedBy         *int64 `json:"created_by,omitempty"`
}

// CustomerECMSUploadOutput is the output from the UploadCustomerDocumentsECMS activity.
type CustomerECMSUploadOutput struct {
	DocumentUploaded bool   `json:"document_uploaded"`
	PhotoUploaded    bool   `json:"photo_uploaded"`
	DocumentError    string `json:"document_error,omitempty"`
	PhotoError       string `json:"photo_error,omitempty"`
}
