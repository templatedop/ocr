package domain

import (
	"fmt"
	"strings"
	"time"
)

// MissingDocumentItem is one row of the missing-documents table shown to office users
// (customer_core.missing_document_request, one row per requested document).
type MissingDocumentItem struct {
	MissingDocID       string     `json:"missing_doc_id" db:"missing_doc_id"`
	DocumentType       string     `json:"document_type" db:"document_type"`
	DocumentName       string     `json:"document_name" db:"-"`
	Status             string     `json:"status" db:"status"`
	Stage              *string    `json:"stage,omitempty" db:"stage"`
	Round              int        `json:"round" db:"round"`
	RequestedBy        *string    `json:"requested_by,omitempty" db:"requested_by"`
	RequestedAt        time.Time  `json:"requested_at" db:"requested_at"`
	ReceivedAt         *time.Time `json:"received_at,omitempty" db:"received_at"`
	ReceivedVia        *string    `json:"received_via,omitempty" db:"received_via"`
	ReceivedDocumentID *string    `json:"received_document_id,omitempty" db:"received_document_id"`
	ReminderCount      int        `json:"reminder_count" db:"reminder_count"`
	LastReminderAt     *time.Time `json:"last_reminder_at,omitempty" db:"last_reminder_at"`
	CloseReason        *string    `json:"close_reason,omitempty" db:"close_reason"`
	// ReceivedType is the document actually received when it differs from the one
	// requested (e.g. PASSPORT for ADDRESS_PROOF).
	ReceivedType *string `json:"received_type,omitempty" db:"received_type"`
	// AcceptedDocumentTypes lists the documents that satisfy this row when it is a
	// category such as ADDRESS_PROOF (any one of them is enough).
	AcceptedDocumentTypes []string `json:"accepted_document_types,omitempty" db:"-"`
}

// NFSDocType is a document type that can be requested from the customer as a
// missing document on a name change or address change request. The values match
// customer_core.pli_customer_document_type_enum.
type NFSDocType string

const (
	DocTypeGazetteNotification         NFSDocType = "GAZETTE_NOTIFICATION"
	DocTypeNewspaperNotification       NFSDocType = "NEWSPAPER_NOTIFICATION"
	DocTypeNameChangeApplicationForm   NFSDocType = "NAME_CHANGE_APPLICATION_FORM"
	DocTypeAddressProof                NFSDocType = "ADDRESS_PROOF"
	DocTypeRentalAgreement             NFSDocType = "RENTAL_AGREEMENT"
	DocTypeAddressChangeApplicationFrm NFSDocType = "ADDRESS_CHANGE_APPLICATION_FORM"
)

// Address proof documents (Address Change SOP, item 2: self-attested copy of any
// one of the following). Any one of them satisfies ADDRESS_PROOF. Items 2.1 and
// 2.6 are split so the record shows which document was given.
const (
	DocTypeAadhaarCard                   NFSDocType = "AADHAAR_CARD"                        // 2.1 Aadhaar Card
	DocTypeVoterID                       NFSDocType = "VOTER_ID"                            // 2.1 Voter Id
	DocTypePassport                      NFSDocType = "PASSPORT"                            // 2.2 Passport
	DocTypeDrivingLicence                NFSDocType = "DRIVING_LICENCE"                     // 2.3 Driving Licence
	DocTypeRationCard                    NFSDocType = "RATION_CARD"                         // 2.4 Ration Card
	DocTypeGovtAccommodationAllotment    NFSDocType = "GOVT_ACCOMMODATION_ALLOTMENT_LETTER" // 2.5 Allotment letter of Govt. Accommodation
	DocTypeElectricityBill               NFSDocType = "ELECTRICITY_BILL"                    // 2.6 Electricity Bill
	DocTypeWaterBill                     NFSDocType = "WATER_BILL"                          // 2.6 Water Bill
	DocTypeCompetentAuthorityCertificate NFSDocType = "COMPETENT_AUTHORITY_CERTIFICATE"     // 2.7 Certificate issued by Competent Authority
)

// Bank detail change, customer ID merge / unmerge and Form 121 documents.
const (
	DocTypeCancelledCheque             NFSDocType = "CANCELLED_CHEQUE"
	DocTypeBankPassbook                NFSDocType = "BANK_PASSBOOK"
	DocTypeBankStatement               NFSDocType = "BANK_STATEMENT"
	DocTypeBankDetailChangeApplication NFSDocType = "BANK_DETAIL_CHANGE_APPLICATION_FORM"
	DocTypeMergingForm                 NFSDocType = "MERGING_FORM"
	DocTypeCIDMergeApplicationForm     NFSDocType = "CID_MERGE_APPLICATION_FORM"
	DocTypeUnmergeForm                 NFSDocType = "UNMERGE_FORM"
	DocTypeUnmergingForm               NFSDocType = "UNMERGING_FORM"
	DocTypeOriginalMergeFormCopy       NFSDocType = "ORIGINAL_MERGE_FORM_COPY"
	DocTypeCIDUnmergeApplicationForm   NFSDocType = "CID_UNMERGE_APPLICATION_FORM"
	DocTypePolicyBond                  NFSDocType = "POLICY_BOND"
	DocTypePANCard                     NFSDocType = "PAN_CARD"
	DocTypeIdentityProof               NFSDocType = "IDENTITY_PROOF"
	DocTypeForm121Declaration          NFSDocType = "FORM_121_DECLARATION"
	DocTypePANChangeApplicationForm    NFSDocType = "PAN_CHANGE_APPLICATION_FORM"
)

// AddressProofDocTypes are the documents accepted as ADDRESS_PROOF, in SOP order.
var AddressProofDocTypes = []NFSDocType{
	DocTypeAadhaarCard,
	DocTypeVoterID,
	DocTypePassport,
	DocTypeDrivingLicence,
	DocTypeRationCard,
	DocTypeGovtAccommodationAllotment,
	DocTypeElectricityBill,
	DocTypeWaterBill,
	DocTypeCompetentAuthorityCertificate,
}

// Missing-document row statuses (customer_core.missing_document_request.status).
const (
	MissingDocStatusPending   = "PENDING"
	MissingDocStatusReceived  = "RECEIVED"
	MissingDocStatusExpired   = "EXPIRED"
	MissingDocStatusCancelled = "CANCELLED"
)

// NFSDocRule describes which documents a request type needs.
//
//   - AllOf: every listed document is required.
//   - AnyOf: from each group, any one document is enough. When one document of a
//     group is received, the other pending documents of the same group are closed.
//   - Optional: may be requested, but is never required on its own.
//   - Accepts: for a category document (e.g. ADDRESS_PROOF), the specific documents
//     that satisfy it. The category is what QC / the approver request; any one of
//     its accepted documents (or the category itself) may be uploaded and confirmed.
type NFSDocRule struct {
	AllOf    []NFSDocType
	AnyOf    [][]NFSDocType
	Optional []NFSDocType
	Accepts  map[NFSDocType][]NFSDocType
}

// NFSDocRules holds the document rule per request type.
//
// NAME_CHANGE follows the Name Change SOP (F. No. 25-04/SOP/2020-LI): the
// application form (Annexure-I) is always required, plus a Gazette notification
// OR a newspaper notification.
//
// ADDRESS_CHANGE follows the Address Change SOP: an address proof is required,
// which may be any one of AddressProofDocTypes (self-attested copy).
var NFSDocRules = map[string]NFSDocRule{
	"NAME_CHANGE": {
		AllOf: []NFSDocType{DocTypeNameChangeApplicationForm},
		AnyOf: [][]NFSDocType{{DocTypeGazetteNotification, DocTypeNewspaperNotification}},
	},
	"ADDRESS_CHANGE": {
		AllOf:    []NFSDocType{DocTypeAddressProof},
		Optional: []NFSDocType{DocTypeRentalAgreement, DocTypeAddressChangeApplicationFrm},
		Accepts:  map[NFSDocType][]NFSDocType{DocTypeAddressProof: AddressProofDocTypes},
	},
	// Bank proof: any one of a cancelled cheque, the passbook or a bank statement.
	"BANK_DETAIL_CHANGE": {
		AnyOf:    [][]NFSDocType{{DocTypeCancelledCheque, DocTypeBankPassbook, DocTypeBankStatement}},
		Optional: []NFSDocType{DocTypeBankDetailChangeApplication},
	},
	// Merging form is mandatory (FR-CIDM-002); the rest may be requested.
	"MERGE_CUSTOMER_ID": {
		AllOf: []NFSDocType{DocTypeMergingForm},
		Optional: []NFSDocType{DocTypeCIDMergeApplicationForm, DocTypePolicyBond, DocTypeAadhaarCard,
			DocTypePANCard, DocTypeIdentityProof, DocTypeAddressProof},
	},
	// Unmerge form (UNMERGE_FORM or UNMERGING_FORM — the same form) and the copy of
	// the original merge form are mandatory; the rest may be requested.
	"UNMERGE_CUSTOMER_ID": {
		AllOf: []NFSDocType{DocTypeOriginalMergeFormCopy},
		AnyOf: [][]NFSDocType{{DocTypeUnmergeForm, DocTypeUnmergingForm}},
		Optional: []NFSDocType{DocTypeCIDUnmergeApplicationForm, DocTypePolicyBond, DocTypeAadhaarCard,
			DocTypePANCard, DocTypeIdentityProof, DocTypeAddressProof},
	},
	"FORM_121_DECLARATION": {
		AllOf:    []NFSDocType{DocTypeForm121Declaration},
		Optional: []NFSDocType{DocTypePANCard},
	},
	// Manual PAN change (migration 063): a copy of the new PAN card is required;
	// the application form and an identity proof may be requested.
	"PAN_CHANGE": {
		AllOf:    []NFSDocType{DocTypePANCard},
		Optional: []NFSDocType{DocTypePANChangeApplicationForm, DocTypeIdentityProof},
	},
}

// NFSDocLabels are the readable names used in emails.
var NFSDocLabels = map[NFSDocType]string{
	DocTypeGazetteNotification:         "Gazette Notification",
	DocTypeNewspaperNotification:       "Newspaper Notification",
	DocTypeNameChangeApplicationForm:   "Name Change Application Form",
	DocTypeAddressProof:                "Address Proof",
	DocTypeRentalAgreement:             "Rental Agreement",
	DocTypeAddressChangeApplicationFrm: "Address Change Application Form",

	DocTypeAadhaarCard:                   "Aadhaar Card",
	DocTypeVoterID:                       "Voter ID",
	DocTypePassport:                      "Passport",
	DocTypeDrivingLicence:                "Driving Licence",
	DocTypeRationCard:                    "Ration Card",
	DocTypeGovtAccommodationAllotment:    "Allotment letter of Govt. Accommodation",
	DocTypeElectricityBill:               "Electricity Bill",
	DocTypeWaterBill:                     "Water Bill",
	DocTypeCompetentAuthorityCertificate: "Certificate issued by Competent Authority",

	DocTypeCancelledCheque:             "Cancelled Cheque",
	DocTypeBankPassbook:                "Bank Passbook",
	DocTypeBankStatement:               "Bank Statement",
	DocTypeBankDetailChangeApplication: "Bank Detail Change Application Form",
	DocTypeMergingForm:                 "Merging Form",
	DocTypeCIDMergeApplicationForm:     "Customer ID Merge Application Form",
	DocTypeUnmergeForm:                 "Unmerge Form",
	DocTypeUnmergingForm:               "Unmerging Form",
	DocTypeOriginalMergeFormCopy:       "Copy of the Original Merge Form",
	DocTypeCIDUnmergeApplicationForm:   "Customer ID Unmerge Application Form",
	DocTypePolicyBond:                  "Policy Bond",
	DocTypePANCard:                     "PAN Card",
	DocTypeIdentityProof:               "Identity Proof",
	DocTypeForm121Declaration:          "Form 121 Declaration",
	DocTypePANChangeApplicationForm:    "PAN Change Application Form",
}

// AllowedNFSDocTypes returns every document type that may be requested for the
// given request type.
func AllowedNFSDocTypes(requestType string) []NFSDocType {
	rule, ok := NFSDocRules[requestType]
	if !ok {
		return nil
	}
	out := append([]NFSDocType{}, rule.AllOf...)
	for _, group := range rule.AnyOf {
		out = append(out, group...)
	}
	out = append(out, rule.Optional...)
	return out
}

// IsAllowedNFSDocType reports whether docType may be requested for requestType.
func IsAllowedNFSDocType(requestType, docType string) bool {
	for _, t := range AllowedNFSDocTypes(requestType) {
		if string(t) == docType {
			return true
		}
	}
	return false
}

// NFSDocAlternatives returns the other document types in the same AnyOf group
// as docType (empty when docType has no alternatives).
func NFSDocAlternatives(requestType, docType string) []string {
	rule, ok := NFSDocRules[requestType]
	if !ok {
		return nil
	}
	for _, group := range rule.AnyOf {
		inGroup := false
		for _, t := range group {
			if string(t) == docType {
				inGroup = true
				break
			}
		}
		if !inGroup {
			continue
		}
		var alts []string
		for _, t := range group {
			if string(t) != docType {
				alts = append(alts, string(t))
			}
		}
		return alts
	}
	return nil
}

// NFSDocAcceptedTypes returns the specific documents that satisfy docType when it
// is a category (e.g. the address proofs for ADDRESS_PROOF); nil otherwise.
func NFSDocAcceptedTypes(requestType, docType string) []string {
	rule, ok := NFSDocRules[requestType]
	if !ok {
		return nil
	}
	accepted := rule.Accepts[NFSDocType(docType)]
	if len(accepted) == 0 {
		return nil
	}
	out := make([]string, len(accepted))
	for i, t := range accepted {
		out[i] = string(t)
	}
	return out
}

// NFSDocAcceptedUploads returns the upload types that satisfy docType: the type
// itself plus, for a category, every accepted document.
func NFSDocAcceptedUploads(requestType, docType string) []string {
	return append([]string{docType}, NFSDocAcceptedTypes(requestType, docType)...)
}

// NFSDocCategory returns the category that docType satisfies (ADDRESS_PROOF for
// PASSPORT), or "" when docType is not an accepted document of any category.
func NFSDocCategory(requestType, docType string) string {
	rule, ok := NFSDocRules[requestType]
	if !ok {
		return ""
	}
	for category, accepted := range rule.Accepts {
		for _, t := range accepted {
			if string(t) == docType {
				return string(category)
			}
		}
	}
	return ""
}

// NFSDocMatchType returns the requested document type that docType answers: its
// category for an accepted document, otherwise docType itself.
func NFSDocMatchType(requestType, docType string) string {
	if c := NFSDocCategory(requestType, docType); c != "" {
		return c
	}
	return docType
}

// ScanMatchesReceived reports whether an uploaded scan of scanType answers a
// missing-document row already recorded as received at the post office.
//
//   - The requested type itself always matches (ADDRESS_PROOF, GAZETTE_NOTIFICATION).
//   - A row received as a specific document (PASSPORT for ADDRESS_PROOF, a newspaper
//     notification for a gazette row) also takes a scan of that document.
//   - A category row received generically (ADDRESS_PROOF) takes any of its accepted
//     documents.
func ScanMatchesReceived(requestType, scanType, rowDocType, rowReceivedType string) bool {
	if scanType == rowDocType {
		return true
	}
	if rowReceivedType != "" && rowReceivedType != rowDocType {
		return scanType == rowReceivedType
	}
	return NFSDocCategory(requestType, scanType) == rowDocType
}

// AllowedNFSUploadTypes returns every document type that may be uploaded or
// confirmed for the request type: the requestable types plus the specific
// documents accepted for each category.
func AllowedNFSUploadTypes(requestType string) []string {
	var out []string
	for _, t := range AllowedNFSDocTypes(requestType) {
		out = append(out, string(t))
		out = append(out, NFSDocAcceptedTypes(requestType, string(t))...)
	}
	return out
}

// IsAllowedNFSUploadType reports whether docType may be uploaded or confirmed for
// requestType.
func IsAllowedNFSUploadType(requestType, docType string) bool {
	return IsAllowedNFSDocType(requestType, docType) || NFSDocCategory(requestType, docType) != ""
}

// ValidateNFSDocTypes checks the document types of a send-back: the list must not
// be empty, every value must be requestable for the request type and no value may
// repeat. A specific document such as PASSPORT is not requestable; the category
// (ADDRESS_PROOF) is requested and the customer chooses which proof to give.
// It returns the upper-cased, de-duplicated list in the order given.
func ValidateNFSDocTypes(requestType string, docTypes []string) ([]string, error) {
	return validateNFSDocList(requestType, docTypes, false)
}

// ValidateNFSReceivedDocTypes checks the document types confirmed as received. It
// also accepts a specific document for a category (PASSPORT for ADDRESS_PROOF),
// but not two entries that answer the same category.
func ValidateNFSReceivedDocTypes(requestType string, docTypes []string) ([]string, error) {
	return validateNFSDocList(requestType, docTypes, true)
}

func validateNFSDocList(requestType string, docTypes []string, allowAccepted bool) ([]string, error) {
	if len(docTypes) == 0 {
		return nil, fmt.Errorf("at least one document type is required")
	}
	seen := make(map[string]string, len(docTypes)) // match type -> value given
	out := make([]string, 0, len(docTypes))
	var invalid, hints []string
	for _, raw := range docTypes {
		d := strings.ToUpper(strings.TrimSpace(raw))
		allowed := IsAllowedNFSDocType(requestType, d)
		if !allowed && allowAccepted {
			allowed = NFSDocCategory(requestType, d) != ""
		}
		if !allowed {
			invalid = append(invalid, raw)
			if c := NFSDocCategory(requestType, d); c != "" {
				hints = append(hints, fmt.Sprintf("%s is accepted as %s; request %s and the customer may give any one of the accepted documents", d, c, c))
			}
			continue
		}
		match := NFSDocMatchType(requestType, d)
		if prev, dup := seen[match]; dup {
			if prev == d {
				return nil, fmt.Errorf("document type %s is listed more than once", d)
			}
			return nil, fmt.Errorf("%s and %s both answer %s; list only one of them", prev, d, match)
		}
		seen[match] = d
		out = append(out, d)
	}
	if len(invalid) > 0 {
		var allowed []string
		if allowAccepted {
			allowed = AllowedNFSUploadTypes(requestType)
		} else {
			for _, t := range AllowedNFSDocTypes(requestType) {
				allowed = append(allowed, string(t))
			}
		}
		msg := fmt.Sprintf("invalid document type(s) %s for %s; allowed: %s",
			strings.Join(invalid, ", "), requestType, strings.Join(allowed, ", "))
		if len(hints) > 0 {
			msg += " (" + strings.Join(hints, "; ") + ")"
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return out, nil
}

// NFSDocLabel returns the readable name of a document type.
func NFSDocLabel(docType string) string {
	if l, ok := NFSDocLabels[NFSDocType(docType)]; ok {
		return l
	}
	return docType
}
