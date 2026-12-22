package workflows

// Form121WorkflowInput is the WF input type for the Form 121 declaration
// journey (migration 035). Reuses the shared QC (qc_decision) and approval
// (approval_decision) signals plus the data-entry (data_entry_submitted)
// signal already defined for the address / name / bank-detail workflows, and
// the same Channel taxonomy as the bank-detail journey (ChannelCP etc. in
// bank_detail_types.go).
type Form121WorkflowInput struct {
	// CreatedBy is service_request.created_by (IMS user for channel=IMS, else the
	// declarant id); recorded as the actor of the initiation-time transitions.
	CreatedBy string `json:"created_by,omitempty"`

	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	CustomerID   int64  `json:"customer_id"`
	TaxYear      string `json:"tax_year"`
	PANNumber    string `json:"pan_number"`
	Channel      string `json:"channel"`
	OfficeID     int64  `json:"office_id,omitempty"`
	InitiatedBy  string `json:"initiated_by"`
	SLADays      int    `json:"sla_days"`
	// Missing-documents send-back (migration 053); 0 = defaults (3 / 7 days).
	MissingDocReminderDays int `json:"missing_doc_reminder_days,omitempty"`
	MissingDocExpiryDays   int `json:"missing_doc_expiry_days,omitempty"`
}
