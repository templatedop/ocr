package workflows

// BankDetailChangeWorkflowInput is the WF input type for the manual Bank Detail
// change journey (migration 030). The bank-detail journey is MANUAL only and
// reuses the shared QC (qc_decision) and approval (approval_decision) signals plus
// the data-entry (data_entry_submitted) signal already defined for the address /
// name change workflows.
//
// Operation is one of ADD | UPDATE | DEACTIVATE (customer_core.bank_operation_enum)
// and BankAccountID targets the existing account for UPDATE / DEACTIVATE.
//
// NOTE: the workflow function itself — ManualBankDetailChangeWorkflow(ctx, input)
// — still needs to be implemented in this package, mirroring
// ManualAddressChangeWorkflow (CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC →
// PENDING_APPROVAL → COMPLETED). This type is provided so the HTTP handler wiring
// compiles against a stable input contract.
// Origination channels for the Bank Detail journey (replaces the legacy
// Portal/Mobile/PostOffice/CallCenter/AgentPortal taxonomy for this journey).
//
// Indexing == request creation. Channel drives whether documents are captured at
// creation or at the data-entry stage:
//   - CP     : documents are uploaded at creation; the data-entry stage is SKIPPED.
//   - IMSCPC : no documents at creation; documents are uploaded at the data-entry
//              stage. All other manual channels behave like IMSCPC.
const (
	ChannelIMSCPC   = "IMSCPC"
	ChannelIMS      = "IMS"
	ChannelCP       = "CP"
	ChannelAP       = "AP"
	ChannelDAKSewa  = "DAK_SEWA"
	ChannelWebsite  = "WEBSITE"
	ChannelAA       = "AA"
)

type BankDetailChangeWorkflowInput struct {
	// CreatedBy is service_request.created_by (IMS user for channel=IMS, else the
	// customer id); recorded as the actor of the initiation-time transitions.
	CreatedBy string `json:"created_by,omitempty"`

	RequestID     string  `json:"request_id"`
	TicketNumber  string  `json:"ticket_number"`
	CustomerID    int64   `json:"customer_id"`
	PolicyNumber  *string `json:"policy_number,omitempty"`
	Operation     string  `json:"operation"`
	BankAccountID *int64  `json:"bank_account_id,omitempty"`
	Channel       string  `json:"channel"`
	OfficeID      int64   `json:"office_id,omitempty"`
	InitiatedBy   string  `json:"initiated_by"`
	SLADays       int     `json:"sla_days"`
	// Missing-documents send-back (migration 053); 0 = defaults (3 / 7 days).
	MissingDocReminderDays int `json:"missing_doc_reminder_days,omitempty"`
	MissingDocExpiryDays   int `json:"missing_doc_expiry_days,omitempty"`
}
