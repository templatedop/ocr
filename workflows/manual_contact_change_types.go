// Package workflows — input types for the MANUAL (no-OTP) Mobile Change and
// Email Change journeys.
//
// The existing WF-NFS-006 / WF-NFS-007 workflows verify the customer with a
// TWO-STEP OTP (OTP to the existing contact, then OTP to the new contact) and
// apply the change as soon as both factors pass. The manual journeys below
// replace that verification with an operator-assisted paper trail:
//
//	CREATED  (indexing == request creation)
//	  -> DATA_ENTRY_IN_PROGRESS   (await data_entry_submitted)
//	  -> PENDING_QC               (await qc_decision: FORWARD | SEND_BACK)
//	  -> PENDING_APPROVAL         (await approval_decision: APPROVE | REJECT)
//	  -> COMPLETED                (apply the new contact + version history)
//
// They reuse the signals already defined for the address / name / bank-detail
// journeys (SignalDataEntrySubmitted, SignalQCDecision, SignalApprovalDecision,
// SignalDocumentsSubmitted) and the same origination-channel taxonomy
// (ChannelIMSCPC … ChannelAA, declared in bank_detail_types.go).
package workflows

// ManualContactChangeWorkflowInput is the WF input shared by
// ManualMobileChangeWorkflow and ManualEmailChangeWorkflow (migration 043).
//
// Indexing == request creation. Channel drives whether documents are captured
// at creation or at the data-entry stage:
//   - CP     : documents are uploaded at creation; the data-entry stage is SKIPPED.
//   - IMSCPC : no documents at creation; documents are uploaded at the
//     data-entry stage. All other manual channels behave like IMSCPC.
//
// A QC SEND_BACK always routes back through the data-entry stage for
// corrections, whatever the channel, and can only reach the approver again via
// a QC FORWARD.
type ManualContactChangeWorkflowInput struct {
	// CreatedBy is service_request.created_by (IMS user for channel=IMS, else the
	// customer id); recorded as the actor of the initiation-time transitions.
	CreatedBy string `json:"created_by,omitempty"`

	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	CustomerID   int64   `json:"customer_id"`
	PolicyNumber *string `json:"policy_number,omitempty"`

	// NewValue is the requested new mobile number / email address. The workflow
	// sends the indexing OTP to it and it cannot be changed afterwards (data entry
	// is rejected if it tries); {mobile,email}_change_detail holds the same value.
	NewValue string `json:"new_value"`

	Channel     string `json:"channel"`
	OfficeID    int64  `json:"office_id,omitempty"`
	InitiatedBy string `json:"initiated_by"`
	SLADays     int    `json:"sla_days"`
}

// Workflow IDs for the manual contact-change journeys. The HTTP layer resolves
// a running workflow through service_request.workflow_id (StoreWorkflowState),
// so these prefixes are only used when starting the workflow.
const (
	ManualMobileChangeWorkflowIDPrefix = "nfs-mobile-manual-"
	ManualEmailChangeWorkflowIDPrefix  = "nfs-email-manual-"
)

// defaultManualSLADays is the fallback SLA when the caller supplies none. It
// matches the bank-detail / address-change default.
const defaultManualSLADays = 15
