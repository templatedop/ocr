package constants

import (
	"strings"
	"time"
)

const (
	TemplateCustomerRegistration                     = "1077575250003469781"
	TemplateAddressChangeOTP                         = "1007749218955298738"
	TemplateAddressChangeSuccess                     = "1007212217103480395"
	TemplateAddressChangeAdditionalDocumentsRequired = "1007841180925848043"
	TemplateAddressChangeRejected                    = "1007631055384896190"
	TemplateAddressChangeWithdrawalSuccess           = "1007765390718326867"
	TemplateNameChangeOTP                            = "1007191286808418046"
	TemplateNameChangeSuccess                        = "1007172573230076265"
	TemplateNameChangeAdditionalDocumentsRequired    = "1007823254602140209"
	TemplateNameChangeRejected                       = "1007660637463278208"
	TemplateNameChangeWithdrawalSuccess              = "1007357491763824123"
	TemplateMobileChangeOTP                          = "1007369726365468378"
	TemplateMobileChangeSuccess                      = "1007957142869682077"
	TemplateEmailChangeOTP                           = "1007710250205660913"
	TemplateEmailChangeSuccess                       = "1007269099772615289"
	TemplateCustomerSearchOTP                        = "Template ID will be shared"
	TemplateCustomerSearchSuccess                    = "1077575250003469781"
	TemplateCustomerAlreadyExists                    = "1077375660000598134"
	TemplateBimaSewaRegistrationOTP                  = "1077072480067503491"
	// TemplateForm121UINIssued — DLT template ID for the Form 121 "UIN issued"
	// SMS. Pending registration; the text to register is in
	// activities/form_121_notify_templates.go. Overridable per environment via
	// tds.uinissuedsmstemplateid. While this holds the placeholder (and the
	// config key is empty) NotifyUINIssued skips the SMS and sends email only.
	TemplateForm121UINIssued = "Template ID will be shared"
	// TemplateBillingChangeOTP — DLT template ID for the billing method /
	// frequency change 2FA OTP SMS. Pending registration; while it holds the
	// placeholder value Send2FAOTP falls back to the approved mobile-change OTP
	// template text so the SMS still passes DLT (see docs/BILLING_CHANGE_2FA.md).
	TemplateBillingChangeOTP = "Template ID will be shared"
	// TemplateAssignmentOTP — DLT template ID for the policy assignment /
	// re-assignment 2FA OTP SMS. Pending registration; while it holds the
	// placeholder value Send2FAOTP falls back to the approved mobile-change OTP
	// template text so the SMS still passes DLT (see docs/ASSIGNMENT_2FA.md).
	TemplateAssignmentOTP = "Template ID will be shared"
	// TemplatePlaceholder is the sentinel used for DLT templates not yet issued.
	TemplatePlaceholder = "Template ID will be shared"
)

const (
	RequestTypeCustomerSearch = "CUSTOMER_SEARCH"
	OTPPurposeCustomerSearch  = "CUSTOMER_SEARCH"
	OTPDeliverySMS            = "SMS"
	OTPDeliveryEMAIL          = "EMAIL"
	OTPValidity               = 15 * time.Minute
	OTPMaxAttempts            = 3
	MaxOTPGenerations         = 5
	OTPResendCooldown         = 30 * time.Second
	// OTPSMSStatusSuccess marks an otp_verification row as successfully
	// delivered over SMS. GetLatestSuccessfulOTP's WHERE clause requires this
	// value for delivery_type='SMS' rows, so every SMS OTP save path must set it.
	OTPSMSStatusSuccess    = "SUCCESS"
	RequestStatusCreated   = "CREATED"
	RequestStatusCompleted = "COMPLETED"
)

// Customer lead capture via mobile OTP (migration 047) — no service request.
const (
	// TemplateCustomerLeadOTP — INTERIM: uses the approved BIMA SEWA registration
	// OTP template (same as VerifyCustomerDetails in handler/customer.go) because
	// the customer-search OTP DLT template (TemplateCustomerSearchOTP) is still
	// pending. The SMS wording in handler/customer_lead.go (leadOTPSMSFormat)
	// MUST stay identical to that template. Swap both together once the
	// customer-search / lead template is issued.
	TemplateCustomerLeadOTP = TemplateBimaSewaRegistrationOTP

	// LeadOTPMaxRequests is the maximum OTP requests per mobile number within
	// LeadOTPRequestWindow.
	LeadOTPMaxRequests   = 3
	LeadOTPRequestWindow = 10 * time.Minute
)

const (
	RequestTypeNameChange           = "NAME_CHANGE"
	RequestTypeAddressChange        = "ADDRESS_CHANGE"
	RequestTypeMobileChange         = "MOBILE_CHANGE"
	RequestTypeEmailChange          = "EMAIL_CHANGE"
	RequestTypeBankDetailChange     = "BANK_DETAIL_CHANGE"
	RequestTypeMergeCustomerID      = "MERGE_CUSTOMER_ID"
	RequestTypeUnmergeCustomerID    = "UNMERGE_CUSTOMER_ID"
	RequestTypeCustomerVerification = "CUSTOMER_VERIFICATION"
	OTPPurposeCustomerVerification  = "CUSTOMER_VERIFICATION"
)

// Billing change NFS journeys (migration 044). Both are gated by a sequential
// mobile-OTP → email-OTP two-factor step and then applied in Policy Management.
const (
	RequestTypeBillingMethodChange    = "BILLING_METHOD_CHANGE"
	RequestTypeBillingFrequencyChange = "BILLING_FREQUENCY_CHANGE"
)

// Policy assignment / re-assignment NFS journey (migration 045). One request
// type for both variants; gated by the same sequential mobile-OTP → email-OTP
// two-factor step and then applied in Policy Management (/api/v1/assignments).
const (
	RequestTypePolicyAssignment = "POLICY_ASSIGNMENT"
)

// Common missing-documents SMS templates (migration 053). One set shared by every
// request type (name/address change and financial requests) and every channel:
// the request type and the place to submit are DLT variables.
//
// DLT IDs are pending registration. While a constant holds TemplatePlaceholder,
// SendMissingDocNotification skips the SMS and sends the email only.
//
// The message formats below MUST stay identical to the registered DLT text
// (each %s / %d is one {#var#}). Each variable value must be <= 30 characters.
//
// Each SMS must stay within 160 characters (one SMS segment) once the variables
// are filled in. Worst case with a 12-character name (SMSName), a 14-character
// request label (SMSShortRequestTypeLabel), a 2-digit count, a 23-character ticket
// number, the longest action (SMSActionPortalOrPostOffice) and a dd-mm-yyyy date:
// required 159, reminder 160, closed 158.
const (
	TemplateDocumentsRequired             = TemplatePlaceholder
	TemplateDocumentsReminder             = TemplatePlaceholder
	TemplateRequestClosedDocsNotReceived  = TemplatePlaceholder
	SMSDocumentsRequiredFormat            = "Dear %s, %d document(s) needed for %s request %s. %s by %s or it closes. -INDIAPOST"
	SMSDocumentsReminderFormat            = "Reminder %s, %d document(s) due for %s request %s. %s by %s or it closes. -INDIAPOST"
	SMSRequestClosedDocsNotReceivedFormat = "Dear %s, your %s request %s is closed as documents were not received by %s. Please apply afresh. -INDIAPOST"
	SMSDeadlineDateFormat                 = "02-01-2006"
	SMSSubmitPlacePortal                  = "on the PLI customer portal"
	SMSSubmitPlacePostOffice              = "at your nearest post office"
	SMSSubmitPlacePortalOrPostOffice      = "on the PLI customer portal or at your nearest post office"
	SMSActionPostOffice                   = "Submit at post office"
	SMSActionPortalOrPostOffice           = "Upload on portal/post office"
	MissingDocsDefaultReminderDays        = 3
	MissingDocsDefaultExpiryDays          = 7
	MissingDocNotificationRequested       = "REQUESTED"
	MissingDocNotificationReminder        = "REMINDER"
	MissingDocNotificationAutoWithdrawn   = "AUTO_WITHDRAWN"
	MissingDocsConfigReminderDays         = "nfs.missing_docs.reminder_days"
	MissingDocsConfigExpiryDays           = "nfs.missing_docs.expiry_days"
)

// RequestTypeSMSLabel is the request-type variable used in the common SMS
// templates. Add financial request types here with the codes their services use.
var RequestTypeSMSLabel = map[string]string{
	"NAME_CHANGE":          "name change",
	"ADDRESS_CHANGE":       "address change",
	"MOBILE_CHANGE":        "mobile number change",
	"EMAIL_CHANGE":         "email change",
	"BANK_DETAIL_CHANGE":   "bank details change",
	"MERGE_CUSTOMER_ID":    "customer ID merge",
	"UNMERGE_CUSTOMER_ID":  "customer ID unmerge",
	"FORM_121_DECLARATION": "Form 121 declaration",
	"PAN_CHANGE":           "PAN change",
}

// RequestTypeSMSShortLabel holds the shorter request-type labels used in the SMS
// (160-character limit); the email keeps the full RequestTypeSMSLabel wording.
var RequestTypeSMSShortLabel = map[string]string{
	"NAME_CHANGE":          "name change",
	"ADDRESS_CHANGE":       "address change",
	"MOBILE_CHANGE":        "mobile change",
	"EMAIL_CHANGE":         "email change",
	"BANK_DETAIL_CHANGE":   "bank change",
	"MERGE_CUSTOMER_ID":    "CID merge",
	"UNMERGE_CUSTOMER_ID":  "CID unmerge",
	"FORM_121_DECLARATION": "Form 121",
	"PAN_CHANGE":           "PAN change",
}

// SMSShortRequestTypeLabel returns the short SMS label for a request type.
func SMSShortRequestTypeLabel(requestType string) string {
	if l, ok := RequestTypeSMSShortLabel[requestType]; ok {
		return l
	}
	return "service"
}

// SMSNameMaxLen is the longest customer name placed in the missing-documents SMS.
const SMSNameMaxLen = 12

// SMSName returns the first word of the name, cut to SMSNameMaxLen characters,
// so the SMS stays within 160 characters.
func SMSName(name string) string {
	f := strings.Fields(name)
	if len(f) == 0 {
		return "Customer"
	}
	r := []rune(f[0])
	if len(r) > SMSNameMaxLen {
		r = r[:SMSNameMaxLen]
	}
	return string(r)
}

// SMSRequestTypeLabel returns the SMS label for a request type.
func SMSRequestTypeLabel(requestType string) string {
	if l, ok := RequestTypeSMSLabel[requestType]; ok {
		return l
	}
	return "service"
}

// IsPortalChannel reports whether the request came through the customer portal,
// where the customer can upload the missing documents online as well.
func IsPortalChannel(channel string) bool {
	return strings.EqualFold(channel, "CP") || strings.EqualFold(channel, "Portal")
}

// SMSSubmitPlace returns where the email tells the customer to submit missing
// documents: the customer portal as well as the nearest post office for portal
// requests, otherwise the nearest post office.
func SMSSubmitPlace(channel string) string {
	if IsPortalChannel(channel) {
		return SMSSubmitPlacePortalOrPostOffice
	}
	return SMSSubmitPlacePostOffice
}

// SMSSubmitAction is the short action phrase of the missing-documents SMS
// (160-character limit): upload online or at a post office for portal requests,
// otherwise submit at a post office.
func SMSSubmitAction(channel string) string {
	if IsPortalChannel(channel) {
		return SMSActionPortalOrPostOffice
	}
	return SMSActionPostOffice
}
