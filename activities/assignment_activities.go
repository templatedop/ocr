// Package activities — Policy Assignment / Re-assignment activities.
//
// Activities served: AssignmentWorkflow (mobile OTP → email OTP → apply).
// After both factors pass the workflow calls ApplyAssignment, which forwards
// the payload captured at initiation to Policy Management
// (POST /api/v1/assignments) and marks the request COMPLETED. There is no QC /
// approver stage — Policy Management owns the assignment processing.
//
// The OTP delivery activity (Send2FAOTP) is shared with the address / name /
// bank-detail / billing journeys and registered by AddressChangeActivities.
package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	apiclient "customer-service/client"
	"customer-service/core/domain"
	"customer-service/repo/postgres"
)

// AssignmentMetadata is the JSON parked on service_request.metadata at
// initiation. PolicyMgmtPayload is the exact body forwarded to Policy
// Management once both OTP factors are verified.
type AssignmentMetadata struct {
	AssignmentType    string          `json:"assignment_type"`
	PolicyNumber      string          `json:"policy_number"`
	AssigneeName      string          `json:"assignee_name"`
	AssigneeType      string          `json:"assignee_type"`
	PolicyMgmtPayload json.RawMessage `json:"policy_mgmt_payload"`

	// Recorded by ApplyAssignment once Policy Management accepted the request.
	// PolicyMgmtTicketID ("assignment-<policy>") is what the portal used to
	// receive from the direct call and keys the document uploads.
	PolicyMgmtTicketID      string `json:"policy_mgmt_ticket_id,omitempty"`
	PolicyMgmtRequestID     string `json:"policy_mgmt_request_id,omitempty"`
	PolicyMgmtWorkflowID    string `json:"policy_mgmt_workflow_id,omitempty"`
	PolicyMgmtRequestStatus string `json:"policy_mgmt_request_status,omitempty"`
}

// Reference returns the identifier to surface as policy_mgmt_reference:
// Policy Management's ticket id when known, else its request id.
func (m AssignmentMetadata) Reference() string {
	if m.PolicyMgmtTicketID != "" {
		return m.PolicyMgmtTicketID
	}
	return m.PolicyMgmtRequestID
}

// ApplyAssignmentInput is the workflow → activity input for the apply step.
type ApplyAssignmentInput struct {
	RequestID  string `json:"request_id"`
	CustomerID int64  `json:"customer_id"`
	UpdatedBy  string `json:"updated_by"`
	// Authorization is the customer's token from the confirming OTP call,
	// forwarded to Policy Management (it refuses anonymous POSTs).
	Authorization string `json:"authorization,omitempty"`
}

// ApplyAssignmentResult reports what Policy Management accepted.
type ApplyAssignmentResult struct {
	RequestID         string `json:"request_id"`
	AssignmentType    string `json:"assignment_type"`
	PolicyNumber      string `json:"policy_number"`
	PolicyMgmtStatus  int    `json:"policy_mgmt_status"`
	PolicyMgmtMessage string `json:"policy_mgmt_message"`
	// PolicyMgmtReference is the ticket / request identifier Policy Management
	// returned (ticket_id "assignment-<policy>", request_id, workflow_id …).
	PolicyMgmtReference string `json:"policy_mgmt_reference,omitempty"`
	// PolicyMgmtRequestStatus is data.status from Policy Management
	// (e.g. APPROVED when the dev endpoint auto-approves).
	PolicyMgmtRequestStatus string `json:"policy_mgmt_request_status,omitempty"`
}

// ErrAssignmentRejected is the application-error type raised when Policy
// Management deterministically rejects the assignment (4xx / success=false).
// It is non-retryable: the same payload would be rejected again.
const ErrAssignmentRejected = "ERR-NFS-ASSIGNMENT-REJECTED"

// AssignmentActivities bundles the Temporal activities for the assignment
// journey.
type AssignmentActivities struct {
	srRepo   *postgres.ServiceRequestRepository
	pmClient *apiclient.PolicyMgmtClient
}

// NewAssignmentActivities creates the activities struct for DI injection.
func NewAssignmentActivities(
	srRepo *postgres.ServiceRequestRepository,
	pmClient *apiclient.PolicyMgmtClient,
) *AssignmentActivities {
	return &AssignmentActivities{srRepo: srRepo, pmClient: pmClient}
}

// ApplyAssignment loads the payload parked on the request, forwards it to
// Policy Management and moves the request to COMPLETED with an audit entry
// that records the upstream response.
func (a *AssignmentActivities) ApplyAssignment(ctx context.Context, in ApplyAssignmentInput) (*ApplyAssignmentResult, error) {
	sr, err := a.srRepo.GetByID(ctx, in.RequestID)
	if err != nil {
		return nil, fmt.Errorf("load assignment request %s: %w", in.RequestID, err)
	}
	if sr.Metadata == nil || *sr.Metadata == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"assignment request has no payload to apply", ErrAssignmentRejected, nil)
	}

	var meta AssignmentMetadata
	if err := json.Unmarshal([]byte(*sr.Metadata), &meta); err != nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("assignment metadata is not readable: %v", err), ErrAssignmentRejected, nil)
	}

	ctx = apiclient.WithForwardedAuthorization(ctx, in.Authorization)
	pmResp, err := a.pmClient.SubmitAssignment(ctx, meta.PolicyMgmtPayload)
	if err != nil {
		var rejected *apiclient.PolicyMgmtError
		if errors.As(err, &rejected) && rejected.HTTPStatus < 500 {
			// Deterministic rejection — do not retry, let the workflow fail the request.
			log.Error(ctx, "ApplyAssignment: policy management rejected %s: %v", in.RequestID, err)
			return nil, temporal.NewNonRetryableApplicationError(rejected.Message, ErrAssignmentRejected, err)
		}
		// Transport / 5xx → retryable per the workflow's activity options.
		return nil, fmt.Errorf("submit assignment to policy management: %w", err)
	}

	updatedBy := in.UpdatedBy
	if updatedBy == "" {
		updatedBy = strconv.FormatInt(in.CustomerID, 10)
	}

	meta.PolicyMgmtTicketID = extractPolicyMgmtField(pmResp.Data, "ticket_id")
	meta.PolicyMgmtRequestID = extractPolicyMgmtField(pmResp.Data, "request_id")
	meta.PolicyMgmtWorkflowID = extractPolicyMgmtField(pmResp.Data, "workflow_id")
	meta.PolicyMgmtRequestStatus = extractPolicyMgmtField(pmResp.Data, "status")
	pmStatus := meta.PolicyMgmtRequestStatus
	reference := meta.Reference()
	if reference == "" {
		reference = extractPolicyMgmtReference(pmResp.Data)
	}
	auditNew, _ := json.Marshal(map[string]any{
		"status":                     "COMPLETED",
		"assignment_type":            meta.AssignmentType,
		"policy_number":              meta.PolicyNumber,
		"assignee_name":              meta.AssigneeName,
		"assignee_type":              meta.AssigneeType,
		"policy_mgmt_status":         pmResp.HTTPStatus,
		"policy_mgmt_message":        pmResp.Message,
		"policy_mgmt_reference":      reference,
		"policy_mgmt_request_status": pmStatus,
	})
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     in.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  string(auditNew),
		PerformedByID: updatedBy,
		Notes:         strPtrB("Assignment applied in Policy Management after mobile + email OTP"),
	}
	if _, err := a.srRepo.UpdateStatus(ctx, in.RequestID, "COMPLETED", &updatedBy, nil, nil, audit); err != nil {
		// The assignment IS applied upstream; surface the persistence failure so
		// the workflow retries the status write (UpdateStatus is idempotent on
		// COMPLETED).
		return nil, fmt.Errorf("mark assignment %s COMPLETED: %w", in.RequestID, err)
	}

	// Persist Policy Management's identifiers on the request so the HTTP layer
	// can return them (confirm / status) without re-reading the audit log.
	// Best-effort: the request is already COMPLETED and audited above.
	if metaRaw, mErr := json.Marshal(meta); mErr == nil {
		if uErr := a.srRepo.UpdateMetadata(ctx, in.RequestID, string(metaRaw)); uErr != nil {
			log.Error(ctx, "ApplyAssignment: failed to record policy management reference on %s: %v", in.RequestID, uErr)
		}
	}

	log.Info(ctx, "ApplyAssignment: %s applied for request %s (policy %s, pm ref %q, pm status %q)",
		meta.AssignmentType, in.RequestID, meta.PolicyNumber, reference, pmStatus)

	return &ApplyAssignmentResult{
		RequestID:               in.RequestID,
		AssignmentType:          meta.AssignmentType,
		PolicyNumber:            meta.PolicyNumber,
		PolicyMgmtStatus:        pmResp.HTTPStatus,
		PolicyMgmtMessage:       pmResp.Message,
		PolicyMgmtReference:     reference,
		PolicyMgmtRequestStatus: pmStatus,
	}, nil
}

// AssignmentUpdateStatus moves the request to a terminal status with an audit
// entry (FAILED on 2FA / apply failure). Mirrors BillingUpdateStatus.
func (a *AssignmentActivities) AssignmentUpdateStatus(ctx context.Context, in UpdateStatusInput) (*UpdateStatusResult, error) {
	updatedBy := in.UpdatedBy
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     in.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  fmt.Sprintf(`{"status":"%s"}`, in.NewStatus),
		PerformedByID: updatedBy,
		Notes:         in.Reason,
	}
	if _, err := a.srRepo.UpdateStatus(ctx, in.RequestID, in.NewStatus, &updatedBy, in.Reason, nil, audit); err != nil {
		return nil, fmt.Errorf("assignment update status %s → %s: %w", in.RequestID, in.NewStatus, err)
	}
	return &UpdateStatusResult{RequestID: in.RequestID, NewStatus: in.NewStatus}, nil
}

// extractPolicyMgmtField reads one string field out of the Policy Management
// data object (best-effort; empty when absent or not a string).
func extractPolicyMgmtField(data json.RawMessage, key string) string {
	if len(data) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}
