package workflows

import "customer-service/core/dto"

// EnachInitiateWorkflowInput is the input for EnachInitiateWorkflow — the
// mandate data collected by the portal, passed straight through so the handler
// and the outbound payload share one shape.
type EnachInitiateWorkflowInput struct {
	Request dto.EnachInitiateRequest `json:"request"`
}

// EnachInitiateWorkflowResult is returned to the handler, which relays it to the
// browser for the auto-submitting form POST to SBI.
//
// EncData is ciphertext; the AES key stays in the backend and must never appear
// in this struct (plan §9.3).
type EnachInitiateWorkflowResult struct {
	RefNo            string `json:"ref_no"`
	PostURL          string `json:"post_url"`
	MerchantCode     string `json:"merchant_code"`
	EncData          string `json:"encdata"`
	ServiceRequestID string `json:"service_request_id,omitempty"`
	TicketNumber     string `json:"ticket_number,omitempty"`
	Status           string `json:"status"`
}

// EnachResponseWorkflowInput carries SBI's relayed cross-site POST. The Next.js
// return-URL route passes {merchant_code, encdata} through untouched — it holds
// no key and performs no decryption (plan §7.3).
type EnachResponseWorkflowInput struct {
	MerchantCode string `json:"merchant_code"`
	EncData      string `json:"encdata"`
}

// EnachResponseWorkflowResult is the normalised, checksum-verified outcome.
//
// StartVerification tells the handler whether to fire the Double Verification
// workflow. It is false for a redelivered response, so SBI retrying a callback
// cannot spawn a second verification chain.
type EnachResponseWorkflowResult struct {
	RefNo              string `json:"ref_no"`
	SBIRefNo           string `json:"sbi_ref_no,omitempty"`
	NPCIMndtReqID      string `json:"npci_mndt_req_id,omitempty"`
	Status             string `json:"status"`
	StatusDesc         string `json:"status_desc,omitempty"`
	VerificationStatus string `json:"verification_status"`
	Registered         bool   `json:"registered"`
	Duplicate          bool   `json:"duplicate,omitempty"`
	StartVerification  bool   `json:"start_verification"`
}

// EnachDoubleVerificationWorkflowInput is the input for the DV workflow.
type EnachDoubleVerificationWorkflowInput struct {
	RefNo string `json:"ref_no"`

	// FromReconciler marks a sweep-initiated verification, i.e. no browser
	// response was received — the SRGD Table 11 request shape.
	FromReconciler bool `json:"from_reconciler"`

	// Timings are seconds, not time.Duration, so a Temporal workflow history
	// stays readable during an incident. Zero means "take the configured
	// default", resolved by the handler that starts the workflow.
	InitialDelaySeconds int `json:"initial_delay_seconds"`
	RetryDelaySeconds   int `json:"retry_delay_seconds"`
	MaxAttempts         int `json:"max_attempts"`

	// SkipInitialDelay is set by the on-demand /verify endpoint: a customer
	// staring at a polling status page must not wait out the delay that exists
	// to give the bank time to settle.
	SkipInitialDelay bool `json:"skip_initial_delay"`
}

// EnachDoubleVerificationWorkflowResult is the final DV outcome.
type EnachDoubleVerificationWorkflowResult struct {
	RefNo              string `json:"ref_no"`
	SBIRefNo           string `json:"sbi_ref_no,omitempty"`
	Status             string `json:"status"`
	StatusDesc         string `json:"status_desc,omitempty"`
	VerificationStatus string `json:"verification_status"`
	Registered         bool   `json:"registered"`
	Attempts           int    `json:"attempts"`
	// Expired is true when the workflow gave up without a final answer and the
	// mandate needs manual confirmation with SBI.
	Expired bool `json:"expired"`
}

// EnachReconciliationWorkflowInput is the input for the sweep.
type EnachReconciliationWorkflowInput struct {
	// TATSeconds is the agreed turnaround time after which a mandate with no
	// final response becomes a reconciliation candidate (plan §3 item 11).
	TATSeconds int `json:"tat_seconds"`
	// MaxAttempts caps per-mandate verification attempts.
	MaxAttempts int `json:"max_attempts"`
	// BatchLimit caps how many mandates one sweep will verify, so a backlog
	// cannot flood the bank in a single cycle.
	BatchLimit int `json:"batch_limit"`
	// RetryDelaySeconds is the gap between verification attempts for a mandate
	// picked up by the sweep.
	RetryDelaySeconds int `json:"retry_delay_seconds"`
}

// EnachReconciliationWorkflowResult summarises one sweep.
type EnachReconciliationWorkflowResult struct {
	Examined int `json:"examined"`
	Verified int `json:"verified"`
	Failed   int `json:"failed"`
	// Truncated is true when the sweep hit BatchLimit — more mandates remain
	// unverified this cycle. Surfaced deliberately: a silently capped sweep
	// reads as "everything is covered" when it is not.
	Truncated bool `json:"truncated"`
}
