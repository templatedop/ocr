// Package activities — manual PAN change activities (migration 063).
//
// Activities served: ManualPANChangeWorkflow (indexing → data entry → QC →
// approval). PANUpdateStatus moves the request through its states;
// ApplyPANChange writes the approved PAN to customer_core.customer_identity.
// The shared StoreWorkflowState / Escalate / GenerateAckReceipt and the
// missing-documents activities are registered elsewhere and reused.
package activities

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
	"customer-service/repo/postgres"
)

// PANChangeActivities bundles the Temporal activities of the manual PAN change.
type PANChangeActivities struct {
	srRepo  *postgres.ServiceRequestRepository
	panRepo *postgres.PANChangeRepository
	// pm signals Policy Management (customer-nfr-completed) once the PAN change
	// is decided. Set with SetPolicyManagementNotifier.
	pm *PMNotificationActivities
}

// NewPANChangeActivities creates the activities struct.
func NewPANChangeActivities(
	srRepo *postgres.ServiceRequestRepository,
	panRepo *postgres.PANChangeRepository,
) *PANChangeActivities {
	return &PANChangeActivities{srRepo: srRepo, panRepo: panRepo}
}

// SetPolicyManagementNotifier wires the Policy Management notifier used by
// PANNotifyPolicyManagement.
func (a *PANChangeActivities) SetPolicyManagementNotifier(pm *PMNotificationActivities) {
	a.pm = pm
}

// PANNotifyPMInput is the input of PANNotifyPolicyManagement. It carries no PAN:
// the activity reads the approved PAN from pan_change_detail itself, so the
// plain PAN never lands in this workflow's history.
type PANNotifyPMInput struct {
	RequestID  string `json:"request_id"`
	CustomerID int64  `json:"customer_id"`
	Outcome    string `json:"outcome"`          // APPROVED | REJECTED
	Reason     string `json:"reason,omitempty"` // REJECTED only
}

// PANNotifyPolicyManagement signals every policy of the customer in Policy
// Management with request_type PAN_CHANGE, so PM updates policy.pan_number.
//
//	APPROVED → outcome_payload {"pan_number": "<new PAN>", "pan_masked": "<masked>"}
//	REJECTED → outcome_payload {"reason": "..."}
//
// Delivery, retries and de-duplication are those of NotifyPolicyManagement.
func (a *PANChangeActivities) PANNotifyPolicyManagement(ctx context.Context, in PANNotifyPMInput) (*NotifyPMResult, error) {
	if a.pm == nil {
		return nil, fmt.Errorf("PANNotifyPolicyManagement: policy management notifier not configured")
	}

	var payload map[string]string
	switch in.Outcome {
	case "APPROVED":
		d, err := a.panRepo.GetByRequestID(ctx, in.RequestID)
		if err != nil {
			return nil, fmt.Errorf("PANNotifyPolicyManagement: load pan change detail for %s: %w", in.RequestID, err)
		}
		pan := strings.ToUpper(strings.TrimSpace(d.NewPAN))
		if pan == "" {
			return nil, fmt.Errorf("PANNotifyPolicyManagement: request %s has no new PAN", in.RequestID)
		}
		payload = map[string]string{"pan_number": pan, "pan_masked": d.NewPANMasked}
	default:
		payload = map[string]string{"reason": in.Reason}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("PANNotifyPolicyManagement: marshal payload: %w", err)
	}

	return a.pm.NotifyPolicyManagement(ctx, NotifyPMInput{
		RequestID:      in.RequestID,
		CustomerID:     in.CustomerID,
		RequestType:    "PAN_CHANGE",
		Outcome:        in.Outcome,
		OutcomePayload: raw,
	})
}

// ApplyPANChangeInput is the input of ApplyPANChange.
type ApplyPANChangeInput struct {
	RequestID  string `json:"request_id"`
	CustomerID int64  `json:"customer_id"`
	UpdatedBy  string `json:"updated_by"`
	Channel    string `json:"channel,omitempty"`
	OfficeID   *int64 `json:"office_id,omitempty"`
}

// ApplyPANChangeResult is the outcome of ApplyPANChange. Only masked values are
// returned so the PAN does not land in the workflow history.
type ApplyPANChangeResult struct {
	RequestID    string  `json:"request_id"`
	OldPANMasked *string `json:"old_pan_masked,omitempty"`
	NewPANMasked string  `json:"new_pan_masked"`
}

// ApplyPANChange writes the approved PAN to customer_identity and stamps the
// change detail as applied. It does not change the request status; the
// workflow marks the request COMPLETED afterwards.
func (a *PANChangeActivities) ApplyPANChange(ctx context.Context, in ApplyPANChangeInput) (*ApplyPANChangeResult, error) {
	updatedBy := in.UpdatedBy
	if updatedBy == "" {
		updatedBy = strconv.FormatInt(in.CustomerID, 10)
	}

	// The audit row records masked values only.
	before, err := a.panRepo.GetByRequestID(ctx, in.RequestID)
	if err != nil {
		return nil, fmt.Errorf("load pan change detail for %s: %w", in.RequestID, err)
	}
	oldMasked := ""
	if before.OldPANMasked != nil {
		oldMasked = *before.OldPANMasked
	}
	oldValue := fmt.Sprintf(`{"pan_masked":"%s"}`, oldMasked)
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     in.RequestID,
		ActionType:    "APPROVED",
		OldValue:      &oldValue,
		NewValueJSON:  fmt.Sprintf(`{"pan_masked":"%s"}`, before.NewPANMasked),
		PerformedByID: updatedBy,
		OfficeID:      in.OfficeID,
	}
	if in.Channel != "" {
		ch := in.Channel
		audit.Channel = &ch
	}
	notes := "PAN updated on customer identity (manual PAN change)"
	audit.Notes = &notes

	applied, err := a.panRepo.ApplyPANChange(ctx, in.RequestID, in.CustomerID, audit)
	if err != nil {
		return nil, fmt.Errorf("apply PAN change for %s: %w", in.RequestID, err)
	}

	log.Info(ctx, "ApplyPANChange: request %s applied for customer %d (%s → %s)", in.RequestID, in.CustomerID, oldMasked, applied.NewPANMasked)
	return &ApplyPANChangeResult{
		RequestID:    in.RequestID,
		OldPANMasked: applied.OldPANMasked,
		NewPANMasked: applied.NewPANMasked,
	}, nil
}

// PANUpdateStatus updates the service_request status (batched status +
// status_transition_history + audit_log). Used for the intermediate states and
// the terminal COMPLETED / REJECTED / FAILED outcomes.
func (a *PANChangeActivities) PANUpdateStatus(ctx context.Context, in UpdateStatusInput) (*UpdateStatusResult, error) {
	updatedBy := in.UpdatedBy
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     in.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  fmt.Sprintf(`{"status":"%s"}`, in.NewStatus),
		PerformedByID: updatedBy,
	}
	updateStatus := a.srRepo.UpdateStatus
	if in.KeepUpdatedBy {
		updateStatus = a.srRepo.UpdateStatusKeepUpdatedBy // initiation: leave updated_by untouched
	}
	if _, err := updateStatus(ctx, in.RequestID, in.NewStatus, &updatedBy, in.Reason, nil, audit); err != nil {
		return nil, fmt.Errorf("PAN update status %s → %s: %w", in.RequestID, in.NewStatus, err)
	}
	return &UpdateStatusResult{RequestID: in.RequestID, NewStatus: in.NewStatus}, nil
}
