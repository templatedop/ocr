// Customer ID Merge/Unmerge activity I/O types (FR-CIDM-001..015).
//
// These complement the shared types in types.go (StoreWorkflowStateInput,
// UpdateStatusInput, AadhaarOTP*, AssignToCPCInput, GenerateAckReceiptInput),
// which the CID merge/unmerge activities reuse.
package activities

// ExecuteMergeInput drives the terminal merge execution (FR-CIDM-007).
type ExecuteMergeInput struct {
	RequestID  string `json:"request_id"`
	ApprovedBy int64  `json:"approved_by"`
}

// ExecuteMergeResult reports the surviving (primary) CID the policies were tagged
// to and, per secondary CID, the policies moved. MergedCustomers is forwarded to
// Policy Management in the MERGE_CUSTOMER_ID customer-nfr-completed signal.
type ExecuteMergeResult struct {
	NewPolicyTaggedTo int64            `json:"new_policy_tagged_to"`
	MergedCustomers   []MergedCustomer `json:"merged_customers,omitempty"`
}

// MergedCustomer is one secondary CID consolidated into the primary CID and the
// active policy numbers re-tagged from it.
type MergedCustomer struct {
	SecondaryCustomerID int64    `json:"secondary_customer_id"`
	PoliciesMoved       []string `json:"policies_moved"`
}

// ExecuteUnmergeInput drives the terminal unmerge execution (FR-CIDM-007).
type ExecuteUnmergeInput struct {
	RequestID  string `json:"request_id"`
	ApprovedBy int64  `json:"approved_by"`
}

// ExecuteUnmergeResult reports completion of the restore and, per reactivated
// secondary CID, the policies handed back to it. RestoredCustomers is forwarded
// to Policy Management in the UNMERGE_CUSTOMER_ID customer-nfr-completed signal.
type ExecuteUnmergeResult struct {
	Restored          bool               `json:"restored"`
	RestoredCustomers []RestoredCustomer `json:"restored_customers,omitempty"`
}

// RestoredCustomer is one secondary CID reactivated by an unmerge and the policy
// numbers re-tagged from the primary CID back to it.
type RestoredCustomer struct {
	CustomerID       int64    `json:"customer_id"`
	PoliciesRestored []string `json:"policies_restored"`
}

// EvaluateEligibilityInput runs the 7 unmerge system checks (FR-CIDM-006).
// WindowDays: 180 for office channel, 90 for portal (BR-CIDM-020).
type EvaluateEligibilityInput struct {
	RequestID  string `json:"request_id"`
	WindowDays int    `json:"window_days"`
}

// EvaluateEligibilityResult is the aggregated check outcome.
type EvaluateEligibilityResult struct {
	Eligible       bool   `json:"eligible"`
	BlockingReason string `json:"blocking_reason,omitempty"`
	ErrorCode      string `json:"error_code,omitempty"`
	NextSteps      string `json:"next_steps,omitempty"`
	ChecksJSON     string `json:"checks_json,omitempty"`
}

// EvaluatePortalControlsInput evaluates the portal self-service merge guardrails
// for a request (BR-CIDM-017/018/019, FR-CIDM-010/011).
type EvaluatePortalControlsInput struct {
	RequestID         string `json:"request_id"`
	PrimaryCustomerID int64  `json:"primary_customer_id"`
	AuthCustomerID    int64  `json:"auth_customer_id"`
}

// EvaluatePortalControlsResult reports whether a portal merge may be auto-approved
// or must fall back to CPC supervisor review.
type EvaluatePortalControlsResult struct {
	OwnershipOK    bool   `json:"ownership_ok"`
	MaxCIDExceeded bool   `json:"max_cid_exceeded"`
	AutoApprove    bool   `json:"auto_approve"`
	BlockReason    string `json:"block_reason,omitempty"`
}

// ValidateMergeInput re-validates every secondary CID in a merge request
// (BR-CIDM-002/003).
type ValidateMergeInput struct {
	RequestID         string `json:"request_id"`
	PrimaryCustomerID int64  `json:"primary_customer_id"`
}

// ValidateMergeResult reports whether all secondaries are mergeable.
type ValidateMergeResult struct {
	OK        bool   `json:"ok"`
	ErrorCode string `json:"error_code,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// ValidateDocumentsInput drives the mandatory-document gate enforced before a CID
// merge/unmerge request may advance from PENDING_DOCUMENTS to PENDING_QC
// (FR-CIDM-002/013, BR-CIDM-002/012).
type ValidateDocumentsInput struct {
	RequestID   string `json:"request_id"`
	RequestType string `json:"request_type"` // MERGE_CUSTOMER_ID | UNMERGE_CUSTOMER_ID
}

// ValidateDocumentsResult reports whether the mandatory documents are present and,
// if not, which document types are still missing.
type ValidateDocumentsResult struct {
	Valid            bool     `json:"valid"`
	MissingDocuments []string `json:"missing_documents,omitempty"`
}
