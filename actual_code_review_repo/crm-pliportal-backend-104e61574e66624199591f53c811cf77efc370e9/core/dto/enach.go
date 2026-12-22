// Package dto — SBI e-Mandate (NPCI e-NACH) registration transfer objects
// (migration 038). See docs/ENACH_Registration_Implementation_Plan.md.
package dto

// ─── initiate ───────────────────────────────────────────────────────────────

// EnachInitiateRequest is the mandate data the portal collects.
//
// Amounts are strings on the wire for the same reason the PMTGW DTOs use
// strings: a JSON number round-tripped through float64 can lose the second
// decimal place, and this value ends up in a bank mandate. They are parsed and
// re-formatted to exactly 2 decimals by the activity.
type EnachInitiateRequest struct {
	CustomerID   int64  `json:"customer_id"`
	PolicyNumber string `json:"policy_number,omitempty"`

	// Mandate terms.
	AmountType    string `json:"amount_type"`             // F | M
	SeqTp         string `json:"seq_tp,omitempty"`        // RCUR (default) | OOFF
	Frqcy         string `json:"frqcy,omitempty"`         // NPCI code; required when SeqTp=RCUR
	FirstColltnDt string `json:"first_colltn_dt"`         // YYYY-MM-DD
	FnlColltnDt   string `json:"fnl_colltn_dt,omitempty"` // YYYY-MM-DD; blank = until cancelled
	ColltnAmt     string `json:"colltn_amt,omitempty"`    // required when AmountType=F
	MaxAmt        string `json:"max_amt,omitempty"`       // required when AmountType=M

	// Debtor bank account.
	DebtorName     string `json:"debtor_name"`
	DebtorAccNo    string `json:"debtor_acc_no"`
	DebtorBankIFSC string `json:"debtor_bank_ifsc"`
	DebtorBankName string `json:"debtor_bank_name,omitempty"` // from the IFSC lookup, display only
	AccountType    string `json:"account_type"`               // SAVINGS | CURRENT

	// Contact — both mandatory per SRGD Table 7.
	CustomerEmail  string `json:"customer_email"`
	CustomerMobile string `json:"customer_mobile"`

	// Consent must be explicitly true: the customer is authorising a real Re. 1
	// debit plus the recurring mandate (plan §7.2 step 3).
	ConsentGiven bool `json:"consent_given"`

	// Audit context.
	Channel   string `json:"channel,omitempty"`
	OfficeID  *int64 `json:"office_id,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
}

// EnachInitiateResult is everything the browser needs to hand the customer over
// to SBI. EncData is opaque ciphertext; MerchantCode travels in clear beside it.
//
// The AES key never appears here and must never reach the browser (plan §9.3).
type EnachInitiateResult struct {
	RefNo            string `json:"ref_no"`
	PostURL          string `json:"post_url"`
	MerchantCode     string `json:"merchant_code"`
	EncData          string `json:"encdata"`
	ServiceRequestID string `json:"service_request_id,omitempty"`
	TicketNumber     string `json:"ticket_number,omitempty"`
	Status           string `json:"status"`
}

// ─── response relay ─────────────────────────────────────────────────────────

// EnachResponseRelay is the body our Next.js return-URL route posts through.
// It carries SBI's cross-site form POST verbatim; the backend does the
// decryption because the key must never leave it (plan §7.3).
type EnachResponseRelay struct {
	MerchantCode string `json:"merchant_code"`
	EncData      string `json:"encdata"`
}

// EnachResponseParams is SBI's decrypted registration response (SRGD Table 8).
type EnachResponseParams struct {
	SBIRefNo      string `json:"sbi_ref_no"`
	RefNo         string `json:"ref_no"`
	Amount        string `json:"amount"`
	NPCIMndtReqID string `json:"npci_mndt_req_id"`
	Status        string `json:"status"`
	StatusDesc    string `json:"status_desc"`
	AuthMode      string `json:"auth_mode,omitempty"`
}

// EnachResponseResult is the normalised outcome returned to the relay caller.
//
// Registered is deliberately separate from Status: a SUCCESS whose Double
// Verification has not yet agreed is NOT registered, and the frontend must key
// its "mandate active" messaging off this field alone (plan §6.5).
type EnachResponseResult struct {
	RefNo              string `json:"ref_no"`
	SBIRefNo           string `json:"sbi_ref_no,omitempty"`
	NPCIMndtReqID      string `json:"npci_mndt_req_id,omitempty"`
	Status             string `json:"status"`
	StatusDesc         string `json:"status_desc,omitempty"`
	VerificationStatus string `json:"verification_status"`
	Registered         bool   `json:"registered"`
	// Duplicate is true when this ref_no had already reached a terminal
	// status — SBI redelivery, handled as a no-op (plan §6.6).
	Duplicate bool `json:"duplicate,omitempty"`
}

// ─── double verification ────────────────────────────────────────────────────

// EnachDVResult is the outcome of one Double Verification attempt.
//
// Matched reflects the SRGD's rule that the facility is released only when the
// server-to-server response agrees with the browser response on BOTH status and
// amount. Mismatch is an operational alert, never an auto-resolution.
type EnachDVResult struct {
	RefNo              string `json:"ref_no"`
	SBIRefNo           string `json:"sbi_ref_no,omitempty"`
	Status             string `json:"status"`
	StatusDesc         string `json:"status_desc,omitempty"`
	VerificationStatus string `json:"verification_status"`
	Matched            bool   `json:"matched"`
	Attempts           int    `json:"attempts"`
	Registered         bool   `json:"registered"`
	// Pending is true when the bank has not reached a final answer yet — an
	// OFF-US mandate still in NPCI ONMAGS, typically.
	Pending bool `json:"pending"`
}

// ─── read model ─────────────────────────────────────────────────────────────

// EnachMandateView is the customer-facing projection of an enach_mandate row.
//
// It carries DebtorAccMasked and never the full account number: this struct is
// what reaches the browser (plan §9.4).
type EnachMandateView struct {
	RefNo         string `json:"ref_no"`
	SBIRefNo      string `json:"sbi_ref_no,omitempty"`
	NPCIMndtReqID string `json:"npci_mndt_req_id,omitempty"`
	PolicyNumber  string `json:"policy_number,omitempty"`

	AmountType    string `json:"amount_type"`
	SeqTp         string `json:"seq_tp"`
	Frqcy         string `json:"frqcy,omitempty"`
	FrqcyLabel    string `json:"frqcy_label,omitempty"`
	FirstColltnDt string `json:"first_colltn_dt"`
	FnlColltnDt   string `json:"fnl_colltn_dt,omitempty"`
	ColltnAmt     string `json:"colltn_amt,omitempty"`
	MaxAmt        string `json:"max_amt,omitempty"`

	DebtorName      string `json:"debtor_name"`
	DebtorAccMasked string `json:"debtor_acc_masked"`
	DebtorBankIFSC  string `json:"debtor_bank_ifsc"`
	DebtorBankName  string `json:"debtor_bank_name,omitempty"`
	AccountType     string `json:"account_type"`

	OnUsOffUs string `json:"onus_offus,omitempty"`
	AuthMode  string `json:"auth_mode,omitempty"`

	Status             string `json:"status"`
	StatusDesc         string `json:"status_desc,omitempty"`
	FailureReason      string `json:"failure_reason,omitempty"`
	VerificationStatus string `json:"verification_status"`
	Registered         bool   `json:"registered"`

	ServiceRequestID string `json:"service_request_id,omitempty"`
	TicketNumber     string `json:"ticket_number,omitempty"`

	CreatedAt          string `json:"created_at"`
	ResponseReceivedAt string `json:"response_received_at,omitempty"`
	VerifiedAt         string `json:"verified_at,omitempty"`
}
