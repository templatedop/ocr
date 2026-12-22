package port

import (
	"strings"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
)

// AadhaarOTPGen returns metadata for Aadhaar OTP generation downstream API.
func AadhaarOTPGen(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("aadhaar.baseurl") + "/otp-gen"
	}
	return serverRoute.Dependency{
		Name:        "Aadhaar OTP Gen",
		Type:        serverRoute.ExternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Generates OTP for Aadhaar authentication / eKYC",
	}
}

// AadhaarOTPKYC returns metadata for Aadhaar OTP eKYC downstream API.
func AadhaarOTPKYC(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("aadhaar.baseurl") + "/otp-kyc"
	}
	return serverRoute.Dependency{
		Name:        "Aadhaar OTP eKYC",
		Type:        serverRoute.ExternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Verifies Aadhaar OTP and fetches demographic eKYC profile",
	}
}

// AadhaarVaultByRefKey returns metadata for Aadhaar Vault UID retrieval.
func AadhaarVaultByRefKey(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("aadhaar.baseurl") + "/vault/uid/by-reference-key"
	}
	return serverRoute.Dependency{
		Name:        "Aadhaar Vault",
		Type:        serverRoute.ExternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Resolves Aadhaar number from reference key in Aadhaar vault",
	}
}

// MasterDataOfficeDetails returns metadata for Master Data office lookup downstream API.
func MasterDataOfficeDetails(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		base := cfg.GetString("bemasterdata.baseurl")
		path := cfg.GetString("bemasterdata.officedetailspath")
		if path == "" {
			path = "/offices2/get-office-details"
		}
		url = base + path
	}
	return serverRoute.Dependency{
		Name:        "bemasterdata",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Fetches postal office and head office details by office_id",
	}
}

// PolicyMgmtDetails returns metadata for Policy Management policy lookup downstream API.
func PolicyMgmtDetails(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = policyMgmtDepBase(cfg) + "/policies/{policy_number}"
	}
	return serverRoute.Dependency{
		Name:        "beimspolicymgmt",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Fetches live policy details, premium status and insured details",
	}
}

// PolicyMgmtVerify returns metadata for Policy Management policy verification downstream API.
func PolicyMgmtVerify(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = policyMgmtDepBase(cfg) + "/common/policies/verify"
	}
	return serverRoute.Dependency{
		Name:        "beimspolicymgmt",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Verifies policy ownership against customer ID, DOB, mobile and email",
	}
}

// PolicyMgmtVerify returns metadata for Policy Management policy verification downstream API.
func PolicyMgmtSearch(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = policyMgmtDepBase(cfg) + "/common/policies/search"
	}
	return serverRoute.Dependency{
		Name:        "beimspolicymgmt",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Search policy against customer ID, policy number, DOB, mobile and email etc",
	}
}

// PolicyMgmtBillingMethod returns metadata for the Policy Management billing-method
// change downstream API (client.PolicyMgmtClient.SubmitBillingChange, change type "method").
func PolicyMgmtBillingMethod(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = policyMgmtDepBase(cfg) + "/service-requests/billing-method"
	}
	return serverRoute.Dependency{
		Name:        "beimspolicymgmt",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Submits a billing method change service request after OTP confirmation",
	}
}

// PolicyMgmtBillingFrequency returns metadata for the Policy Management billing-frequency
// change downstream API (client.PolicyMgmtClient.SubmitBillingChange, change type "frequency").
func PolicyMgmtBillingFrequency(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = policyMgmtDepBase(cfg) + "/service-requests/billing-frequency"
	}
	return serverRoute.Dependency{
		Name:        "beimspolicymgmt",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Submits a billing frequency change service request after OTP confirmation",
	}
}

// PolicyMgmtAssignment returns metadata for the Policy Management assignment downstream API
// (client.PolicyMgmtClient.SubmitAssignment). Unlike the other routes this one is served at
// {baseurl without /v1}/api/v1/assignments, exactly as the client builds it.
func PolicyMgmtAssignment(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(cfg.GetString("policymgmt.baseurl")), "/"), "/v1") + "/api/v1/assignments"
	}
	return serverRoute.Dependency{
		Name:        "beimspolicymgmt",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Submits a policy assignment / re-assignment service request after OTP confirmation",
	}
}

// PMTGWCreateIndent returns metadata for Payment Gateway create indent downstream API.
func PMTGWCreateIndent(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("pmtgw.baseurl") + "/indent"
	}
	return serverRoute.Dependency{
		Name:        "pmtgw",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Creates payment indent with the payment gateway",
	}
}

// PMTGWStatusCheck returns metadata for Payment Gateway transaction status check downstream API.
func PMTGWStatusCheck(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("pmtgw.baseurl") + "/status"
	}
	return serverRoute.Dependency{
		Name:        "pmtgw",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Checks payment transaction status with payment gateway",
	}
}

// CollectionsAuthorize returns metadata for Collections authorize downstream API.
func CollectionsAuthorize(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		// Same URL the client calls: {baseurl}/v1/collections/authorize
		// (client.CollectionsClient.AuthorizeCollection).
		url = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(cfg.GetString("beimscollections.baseurl")), "/"), "/v1") + "/v1/collections/authorize"
	}
	return serverRoute.Dependency{
		Name:        "beimscollections",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Authorizes and books collection transaction in Collections service",
	}
}

// CollectionsStatus returns metadata for Collections status downstream API.
func CollectionsStatus(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		// Same URL the client calls: {baseurl}/v1/collections/status
		// (client.CollectionsClient.GetCollectionStatus).
		url = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(cfg.GetString("beimscollections.baseurl")), "/"), "/v1") + "/v1/collections/status"
	}
	return serverRoute.Dependency{
		Name:        "beimscollections",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Retrieves collection status by net banking reference from Collections service",
	}
}

// PolicyServicesCalculateBonus returns metadata for the Policy Services bonus calculation downstream API.
func PolicyServicesCalculateBonus(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		base := strings.TrimRight(strings.TrimSpace(cfg.GetString("policyservices.baseurl")), "/")
		if base != "" && !strings.HasSuffix(base, "/v1") {
			base += "/v1"
		}
		if base != "" {
			url = base + "/calculate-bonus?policy_number={policy_number}"
		}
	}
	return serverRoute.Dependency{
		Name:        "beimspolicyservices",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Calculates policy bonus (accrued/terminal/total) for policy summary views",
	}
}

// AgentVerification returns metadata for PLI Agent downstream API.
func AgentVerification(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("agent.baseurl") + "/agents/verify"
	}
	return serverRoute.Dependency{
		Name:        "pliagent",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Verifies PAN to agent mapping",
	}
}

// PayrollBankDetails returns metadata for Payroll employee bank details downstream API.
func PayrollBankDetails(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("payroll.baseurl") + "/bank-details/{employee_id}"
	}
	return serverRoute.Dependency{
		Name:        "bepayroll",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Verifies employee PAN and fetches salary bank details for Form 121",
	}
}

// TaxationDeductorDetails returns metadata for Taxation service downstream API.
func TaxationDeductorDetails(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("taxation.baseurl") + "/deductor/by-office?office_id={office_id}"
	}
	return serverRoute.Dependency{
		Name:        "betaxation",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Fetches TAN and deductor details by office ID for Form 121 UIN",
	}
}

// RoleMgmtCreateUser returns metadata for Role Management Keycloak provisioning downstream API.
func RoleMgmtCreateUser(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("client.external.rolemgmt.createplicustomeruser")
	}
	return serverRoute.Dependency{
		Name:        "beitrolemgmt",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Provisions customer login account in Keycloak via IDAM Role Management",
	}
}

// SMSGateway returns metadata for SMS notification gateway downstream API.
func SMSGateway(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("client.external.notification.sms.baseurl")
	}
	return serverRoute.Dependency{
		Name:        "bemsggateway",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Sends SMS notifications and OTP messages",
	}
}

// EmailGateway returns metadata for Email notification gateway downstream API.
func EmailGateway(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("client.external.notification.email.baseurl")
	}
	return serverRoute.Dependency{
		Name:        "bemailgateway",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Sends email notifications and OTP messages",
	}
}

// ECMSToken returns metadata for the ECMS authentication-token downstream API.
func ECMSToken(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("ecms.baseUrl") + "/item/token"
	}
	return serverRoute.Dependency{
		Name:        "ECMS Token",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Obtains the ECMS access token required before any document upload or retrieval",
	}
}

// ECMSDocumentUpload returns metadata for the ECMS document upload downstream API.
func ECMSDocumentUpload(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("ecms.baseUrl") + "/item/PLI/create"
	}
	return serverRoute.Dependency{
		Name:        "ECMS Document Upload",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Uploads customer KYC documents and photo to ECMS",
	}
}

// ECMSDocumentDownload returns metadata for the ECMS document retrieval (bitstream) downstream API.
func ECMSDocumentDownload(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("ecms.baseUrl") + "/item/PLI/retrieve/bitstream"
	}
	return serverRoute.Dependency{
		Name:        "ECMS Document Download",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Retrieves stored documents (bitstream) from ECMS",
	}
}

// SBIEMandateDV returns metadata for SBI e-Mandate Double Verification downstream API.
func SBIEMandateDV(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("enach.dvurl")
	}
	return serverRoute.Dependency{
		Name:        "SBI e-Mandate Double Verification",
		Type:        serverRoute.ExternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Verifies e-NACH mandate status server-to-server with SBI",
	}
}

// masterDataBaseURL returns bemasterdata.baseurl (shared by the office lookups).
func masterDataBaseURL(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.GetString("bemasterdata.baseurl")
}

// MasterDataOfficesLimitedDetails returns metadata for the bemasterdata
// offices-by-pincode API wrapped by GET /v1/offices/limited-details.
func MasterDataOfficesLimitedDetails(cfg *config.Config) serverRoute.Dependency {
	return serverRoute.Dependency{
		Name:        "bemasterdata",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         masterDataBaseURL(cfg) + "/offices/limited-details",
		Description: "Lists post offices serving a pincode",
	}
}

// MasterDataPincodeHO returns metadata for the bemasterdata pincode -> HO
// mapping API wrapped by GET /v1/offices/pincode-ho.
func MasterDataPincodeHO(cfg *config.Config) serverRoute.Dependency {
	return serverRoute.Dependency{
		Name:        "bemasterdata",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         masterDataBaseURL(cfg) + "/offices/pincode-ho",
		Description: "Resolves the serving office and head office (CPC) for a pincode",
	}
}

// MasterDataOfficeUrbanRural returns metadata for the bemasterdata office
// urban/rural API wrapped by GET /v1/offices2/urban-rural.
func MasterDataOfficeUrbanRural(cfg *config.Config) serverRoute.Dependency {
	return serverRoute.Dependency{
		Name:        "bemasterdata",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         masterDataBaseURL(cfg) + "/offices2/urban-rural",
		Description: "Returns the urban/rural classification of an office (PLI / RPLI eligibility)",
	}
}

// PolicyIssueOffice returns metadata for the beimspolicyissue office lookup
// API wrapped by GET /v1/office.
func PolicyIssueOffice(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(cfg.GetString("beimspolicyissue.baseurl")), "/"), "/v1") + "/v1/office"
	}
	return serverRoute.Dependency{
		Name:        "beimspolicyissue",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Fetches office, head office, division and circle details by office_id",
	}
}

// BankReconCDDOBankMaster returns metadata for the bebankreconciliation CDDO
// bank-master API wrapped by GET /v1/cddo-bankmaster/:ifsc_code.
func BankReconCDDOBankMaster(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("bebankreconciliation.baseurl") + "/cddo-bankmaster/{ifsc_code}"
	}
	return serverRoute.Dependency{
		Name:        "bebankreconciliation",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Resolves bank and branch name for an IFSC code from the CDDO bank master",
	}
}

// BepisAdvisorEmpDetails returns metadata for the bepis employee-details API
// wrapped by GET /v1/advisor-emp-details/:employee_id.
func BepisAdvisorEmpDetails(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("bepis.baseurl") + "/advisor-emp-details/{employee_id}"
	}
	return serverRoute.Dependency{
		Name:        "bepis",
		Type:        serverRoute.InternalAPI,
		Method:      "GET",
		URL:         url,
		Description: "Fetches employee / advisor details to validate an employee ID (pay recovery)",
	}
}

// PortalMailGateway returns metadata for the bemailgateway API used by the
// portal notification wrapper POST /v1/email-request.
func PortalMailGateway(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("mailgateway.baseurl") + "/email-request"
	}
	return serverRoute.Dependency{
		Name:        "bemailgateway",
		Type:        serverRoute.InternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Sends portal notification e-mails (policy issued, premium receipt with PDF)",
	}
}

// policyMgmtDepBase mirrors the handler's base URL resolution (trailing slash
// trimmed, /v1 appended when the deployed value omits it).
func policyMgmtDepBase(cfg *config.Config) string {
	b := strings.TrimRight(strings.TrimSpace(cfg.GetString("policymgmt.baseurl")), "/")
	if !strings.HasSuffix(b, "/v1") {
		b += "/v1"
	}
	return b
}

// FinacleAcctInq returns metadata for the Finacle Core Banking FIXML AcctInq
// service wrapped by GET /v1/core-banking/accounts/:account_number. Unlike
// the JSON reference-data wrappers above, Finacle has one endpoint
// (finacle.posturl) for every FIXML service request, selected by the request
// body rather than the URL.
func FinacleAcctInq(cfg *config.Config) serverRoute.Dependency {
	url := ""
	if cfg != nil {
		url = cfg.GetString("finacle.posturl")
	}
	return serverRoute.Dependency{
		Name:        "finacle",
		Type:        serverRoute.ExternalAPI,
		Method:      "POST",
		URL:         url,
		Description: "Finacle Core Banking FIXML account inquiry (AcctInq): balances, scheme and customer details for a CBS account",
	}
}
