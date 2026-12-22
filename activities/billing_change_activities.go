// Package activities — Billing Method / Billing Frequency change activities.
//
// Activities served: BillingChangeWorkflow (mobile OTP → email OTP → apply).
// After both factors pass the workflow calls ApplyBillingChange, which forwards
// the payload captured at initiation to Policy Management and marks the request
// COMPLETED. There is no QC / approver stage — Policy Management owns any
// downstream approval of the billing change itself.
//
// The OTP delivery activity (Send2FAOTP) is shared with the address / name /
// bank-detail journeys and registered by AddressChangeActivities.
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

// BillingChangeMetadata is the JSON parked on service_request.metadata at
// initiation. PolicyMgmtPayload is the exact body forwarded to Policy
// Management once both OTP factors are verified.
type BillingChangeMetadata struct {
	ChangeType        string          `json:"change_type"`
	PolicyNumber      string          `json:"policy_number"`
	RequestedValue    string          `json:"requested_value"`
	PolicyMgmtPayload json.RawMessage `json:"policy_mgmt_payload"`
}

// ApplyBillingChangeInput is the workflow → activity input for the apply step.
type ApplyBillingChangeInput struct {
	RequestID  string `json:"request_id"`
	CustomerID int64  `json:"customer_id"`
	UpdatedBy  string `json:"updated_by"`
	// Authorization is the customer's token from the confirming OTP call,
	// forwarded to Policy Management (it refuses anonymous POSTs).
	Authorization string `json:"authorization,omitempty"`
}

// ApplyBillingChangeResult reports what Policy Management accepted.
type ApplyBillingChangeResult struct {
	RequestID         string `json:"request_id"`
	ChangeType        string `json:"change_type"`
	PolicyNumber      string `json:"policy_number"`
	PolicyMgmtStatus  int    `json:"policy_mgmt_status"`
	PolicyMgmtMessage string `json:"policy_mgmt_message"`
	// PolicyMgmtReference is the request/ticket identifier Policy Management
	// returned (best-effort — the field name differs across its endpoints).
	PolicyMgmtReference string `json:"policy_mgmt_reference,omitempty"`
}

// ErrBillingChangeRejected is the application-error type raised when Policy
// Management deterministically rejects the change (4xx / success=false). It
// is non-retryable: the same payload would be rejected again.
const ErrBillingChangeRejected = "ERR-NFS-BILLING-REJECTED"

// BillingChangeActivities bundles the Temporal activities for the billing
// change journey.
type BillingChangeActivities struct {
	srRepo   *postgres.ServiceRequestRepository
	pmClient *apiclient.PolicyMgmtClient
}

// NewBillingChangeActivities creates the activities struct for DI injection.
func NewBillingChangeActivities(
	srRepo *postgres.ServiceRequestRepository,
	pmClient *apiclient.PolicyMgmtClient,
) *BillingChangeActivities {
	return &BillingChangeActivities{srRepo: srRepo, pmClient: pmClient}
}

// ApplyBillingChange loads the payload parked on the request, forwards it to
// Policy Management and moves the request to COMPLETED with an audit entry that
// records the upstream response.
func (a *BillingChangeActivities) ApplyBillingChange(ctx context.Context, in ApplyBillingChangeInput) (*ApplyBillingChangeResult, error) {
	sr, err := a.srRepo.GetByID(ctx, in.RequestID)
	if err != nil {
		return nil, fmt.Errorf("load billing change request %s: %w", in.RequestID, err)
	}
	if sr.Metadata == nil || *sr.Metadata == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"billing change request has no payload to apply", ErrBillingChangeRejected, nil)
	}

	var meta BillingChangeMetadata
	if err := json.Unmarshal([]byte(*sr.Metadata), &meta); err != nil {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("billing change metadata is not readable: %v", err), ErrBillingChangeRejected, nil)
	}

	ctx = apiclient.WithForwardedAuthorization(ctx, in.Authorization)
	pmResp, err := a.pmClient.SubmitBillingChange(ctx, meta.ChangeType, meta.PolicyMgmtPayload)
	if err != nil {
		var rejected *apiclient.BillingChangeError
		if errors.As(err, &rejected) && rejected.HTTPStatus < 500 {
			// Deterministic rejection — do not retry, let the workflow fail the request.
			log.Error(ctx, "ApplyBillingChange: policy management rejected %s: %v", in.RequestID, err)
			return nil, temporal.NewNonRetryableApplicationError(rejected.Message, ErrBillingChangeRejected, err)
		}
		// Transport / 5xx → retryable per the workflow's activity options.
		return nil, fmt.Errorf("submit billing change to policy management: %w", err)
	}

	updatedBy := in.UpdatedBy
	if updatedBy == "" {
		updatedBy = strconv.FormatInt(in.CustomerID, 10)
	}

	reference := extractPolicyMgmtReference(pmResp.Data)
	auditNew, _ := json.Marshal(map[string]any{
		"status":                "COMPLETED",
		"change_type":           meta.ChangeType,
		"policy_number":         meta.PolicyNumber,
		"requested_value":       meta.RequestedValue,
		"policy_mgmt_status":    pmResp.HTTPStatus,
		"policy_mgmt_message":   pmResp.Message,
		"policy_mgmt_reference": reference,
	})
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     in.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  string(auditNew),
		PerformedByID: updatedBy,
		Notes:         strPtrB("Billing change applied in Policy Management after mobile + email OTP"),
	}
	if _, err := a.srRepo.UpdateStatus(ctx, in.RequestID, "COMPLETED", &updatedBy, nil, nil, audit); err != nil {
		// The change IS applied upstream; surface the persistence failure so the
		// workflow retries the status write (UpdateStatus is idempotent on COMPLETED).
		return nil, fmt.Errorf("mark billing change %s COMPLETED: %w", in.RequestID, err)
	}

	log.Info(ctx, "ApplyBillingChange: %s applied for request %s (policy %s, pm ref %q)",
		meta.ChangeType, in.RequestID, meta.PolicyNumber, reference)

	return &ApplyBillingChangeResult{
		RequestID:           in.RequestID,
		ChangeType:          meta.ChangeType,
		PolicyNumber:        meta.PolicyNumber,
		PolicyMgmtStatus:    pmResp.HTTPStatus,
		PolicyMgmtMessage:   pmResp.Message,
		PolicyMgmtReference: reference,
	}, nil
}

// BillingUpdateStatus moves the request to a terminal / intermediate status with
// an audit entry (FAILED on 2FA failure, WITHDRAWN on cancel, IN_PROGRESS once
// the first factor passes). Mirrors BankUpdateStatus.
func (a *BillingChangeActivities) BillingUpdateStatus(ctx context.Context, in UpdateStatusInput) (*UpdateStatusResult, error) {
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
		return nil, fmt.Errorf("billing update status %s → %s: %w", in.RequestID, in.NewStatus, err)
	}
	return &UpdateStatusResult{RequestID: in.RequestID, NewStatus: in.NewStatus}, nil
}

// extractPolicyMgmtReference pulls a request / ticket identifier out of the
// Policy Management data object, tolerating the id spellings its endpoints use.
func extractPolicyMgmtReference(data json.RawMessage) string {
	if len(data) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return ""
	}
	for _, key := range []string{"request_id", "requestId", "ticket_number", "ticketNumber", "ticket_id", "reference_id", "id"} {
		if v, ok := m[key]; ok && v != nil {
			switch t := v.(type) {
			case string:
				if t != "" {
					return t
				}
			case float64:
				return strconv.FormatInt(int64(t), 10)
			}
		}
	}
	return ""
}

// strPtrB returns a pointer to s (local helper; other files keep their own).
func strPtrB(s string) *string { return &s }
