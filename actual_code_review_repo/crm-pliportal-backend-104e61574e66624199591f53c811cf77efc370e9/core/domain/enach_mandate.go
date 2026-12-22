// Package domain — SBI e-Mandate (NPCI e-NACH) registration
// (migration 038_enach_mandate.sql).
//
// See docs/ENACH_Registration_Implementation_Plan.md. Registration only:
// debit execution, amend and revoke are out of scope.
package domain

import (
	"encoding/json"
	"time"
)

// ─── status model (plan §6.5) ───────────────────────────────────────────────

// Mandate lifecycle statuses.
//
//	INITIATED ──► REDIRECTED ──► RESPONSE_RECEIVED ──► SUCCESS
//	    │              │                │           └─► FAILED
//	    │              │                └────────────► PENDING ──► SUCCESS / FAILED
//	    │              └── (no response, TAT elapsed) ─► PENDING (via reconciler)
//	    └── (encrypt/build failure) ───────────────────► FAILED
//	                                                     EXPIRED  (PENDING past max attempts)
//	                                                     REJECTED (customer rejected at SBI)
const (
	EnachStatusInitiated        = "INITIATED"
	EnachStatusRedirected       = "REDIRECTED"
	EnachStatusResponseReceived = "RESPONSE_RECEIVED"
	EnachStatusSuccess          = "SUCCESS"
	EnachStatusFailed           = "FAILED"
	EnachStatusPending          = "PENDING"
	EnachStatusExpired          = "EXPIRED"
	EnachStatusRejected         = "REJECTED"
)

// Verification statuses — orthogonal to the mandate status.
const (
	EnachVerificationNotVerified = "NOT_VERIFIED"
	EnachVerificationVerified    = "VERIFIED"
	EnachVerificationMismatch    = "MISMATCH"
)

// EnachTerminalStatuses are the statuses from which no further transition
// happens. A redelivered SBI response for a row in one of these is logged and
// ignored (plan §9.8).
var EnachTerminalStatuses = map[string]bool{
	EnachStatusSuccess:  true,
	EnachStatusFailed:   true,
	EnachStatusExpired:  true,
	EnachStatusRejected: true,
}

// IsEnachTerminal reports whether a status admits no further transition.
func IsEnachTerminal(status string) bool {
	return EnachTerminalStatuses[status]
}

// IsMandateRegistered is the ONLY predicate that may be used to tell a customer
// their mandate is live.
//
// Both halves are required by SRGD Part-II §II: the browser response is
// provisional, and "in case of parameters are matching only the facility will
// be released". A SUCCESS whose Double Verification has not yet agreed — or
// disagreed — is not a registered mandate (plan §6.5).
func IsMandateRegistered(status, verificationStatus string) bool {
	return status == EnachStatusSuccess && verificationStatus == EnachVerificationVerified
}

// ─── NPCI code sets (SRGD Table 6) ──────────────────────────────────────────

// Sequence types.
const (
	EnachSeqTypeRecurring = "RCUR"
	EnachSeqTypeOneOff    = "OOFF"
)

// Amount types: F = fixed (ColltnAmt required), M = maximum (MaxAmt required).
const (
	EnachAmountTypeFixed   = "F"
	EnachAmountTypeMaximum = "M"
)

// Account types (mandatory per Table 7).
const (
	EnachAccountTypeSavings = "SAVINGS"
	EnachAccountTypeCurrent = "CURRENT"
)

// Routing.
const (
	EnachOnUs  = "ONUS"
	EnachOffUs = "OFFUS"
)

// EnachFrequencies is the closed set of NPCI frequency codes. Mandatory when
// SeqTp is RCUR. Mirrored by a CHECK constraint in migration 038.
var EnachFrequencies = map[string]string{
	"ADHO": "As and when presented",
	"INDA": "Intra-day",
	"DAIL": "Daily",
	"WEEK": "Weekly",
	"MNTH": "Monthly",
	"QURT": "Quarterly",
	"MIAN": "Half-yearly",
	"YEAR": "Yearly",
	"BIMN": "Bi-monthly",
}

// IsValidEnachFrequency reports whether code is one of the nine NPCI codes.
func IsValidEnachFrequency(code string) bool {
	_, ok := EnachFrequencies[code]
	return ok
}

// ─── entities ───────────────────────────────────────────────────────────────

// EnachMandate mirrors customer_core.enach_mandate — one row per registration
// ATTEMPT, inserted before the outbound payload is built so an abandoned bank
// page still leaves a durable, reconcilable row.
//
// Uniquely identified by RefNo (ours); SBIRefNo is the bank's counterpart.
type EnachMandate struct {
	ID int64 `db:"id"`

	// Correlation.
	RefNo        string  `db:"ref_no"`
	RequestID    *string `db:"request_id"`
	CustomerID   int64   `db:"customer_id"`
	PolicyNumber *string `db:"policy_number"`
	MerchantCode string  `db:"merchant_code"`

	// Bank / NPCI identifiers, populated from the response.
	SBIRefNo      *string `db:"sbi_ref_no"`
	NPCIMndtReqID *string `db:"npci_mndt_req_id"`

	// Mandate terms.
	Amount        float64    `db:"amount"`
	AmountType    string     `db:"amount_type"`
	SeqTp         string     `db:"seq_tp"`
	Frqcy         *string    `db:"frqcy"`
	FirstColltnDt time.Time  `db:"first_colltn_dt"`
	FnlColltnDt   *time.Time `db:"fnl_colltn_dt"`
	ColltnAmt     *float64   `db:"colltn_amt"`
	MaxAmt        *float64   `db:"max_amt"`

	// Debtor. DebtorAccNo is the full number — mask before it leaves the
	// process (plan §9.4); prefer DebtorAccLast4 on read paths.
	DebtorName     string  `db:"debtor_name"`
	DebtorAccNo    string  `db:"debtor_acc_no"`
	DebtorAccLast4 string  `db:"debtor_acc_last4"`
	DebtorBankIFSC string  `db:"debtor_bank_ifsc"`
	DebtorBankName *string `db:"debtor_bank_name"`
	AccountType    string  `db:"account_type"`

	CustomerEmail  string `db:"customer_email"`
	CustomerMobile string `db:"customer_mobile"`

	// Creditor/corporate values snapshotted from config at request time, so a
	// later config change cannot rewrite an already-registered mandate.
	UtilCode      *string `db:"util_code"`
	UtilName      *string `db:"util_name"`
	CatCode       *string `db:"cat_code"`
	CatDesc       *string `db:"cat_desc"`
	CreditorName  *string `db:"creditor_name"`
	CreditorAccNo *string `db:"creditor_acc_no"`

	// Routing / auth.
	OnUsOffUs *string `db:"onus_offus"`
	AuthMode  *string `db:"auth_mode"`

	// Lifecycle.
	Status        string  `db:"status"`
	StatusDesc    *string `db:"status_desc"`
	FailureReason *string `db:"failure_reason"`

	// Double Verification.
	VerificationStatus   string `db:"verification_status"`
	VerificationAttempts int    `db:"verification_attempts"`

	RedirectedAt       *time.Time `db:"redirected_at"`
	ResponseReceivedAt *time.Time `db:"response_received_at"`
	VerifiedAt         *time.Time `db:"verified_at"`

	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
	CreatedBy *string   `db:"created_by"`
	UpdatedBy *string   `db:"updated_by"`
	Version   int       `db:"version"`
}

// IsRegistered is the row-level form of IsMandateRegistered.
func (m *EnachMandate) IsRegistered() bool {
	return IsMandateRegistered(m.Status, m.VerificationStatus)
}

// EnachAPILog mirrors customer_core.enach_api_log — insert-only capture of
// every call leg. This is VSCC evidence (plan §9.5); never update or delete.
//
// Payloads carry the encrypted envelope plus a MASKED decrypted copy.
type EnachAPILog struct {
	ID              int64           `db:"id"`
	RefNo           *string         `db:"ref_no"`
	SBIRefNo        *string         `db:"sbi_ref_no"`
	APIName         string          `db:"api_name"`  // REGISTER_REQUEST | REGISTER_RESPONSE | DOUBLE_VERIFICATION | STATUS_ENQUIRY
	Direction       string          `db:"direction"` // OUTBOUND | INBOUND
	HTTPStatus      *int            `db:"http_status"`
	RequestPayload  json.RawMessage `db:"request_payload"`
	ResponsePayload json.RawMessage `db:"response_payload"`
	// ChecksumValid is nil when the leg carried no checksum to verify. false is
	// a security event: the payload's status was NOT read.
	ChecksumValid *bool   `db:"checksum_valid"`
	ErrorMessage  *string `db:"error_message"`

	CreatedAt time.Time `db:"created_at"`
}

// API log names.
const (
	EnachAPIRegisterRequest  = "REGISTER_REQUEST"
	EnachAPIRegisterResponse = "REGISTER_RESPONSE"
	EnachAPIDoubleVerify     = "DOUBLE_VERIFICATION"
	EnachAPIStatusEnquiry    = "STATUS_ENQUIRY"
)

// API log directions.
const (
	EnachDirectionOutbound = "OUTBOUND"
	EnachDirectionInbound  = "INBOUND"
)
