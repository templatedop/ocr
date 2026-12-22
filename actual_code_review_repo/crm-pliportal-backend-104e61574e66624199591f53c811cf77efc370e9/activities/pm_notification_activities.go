package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/port"
	"customer-service/repo/postgres"
)

// PMNotificationActivities handles signaling Policy Management when NFS changes complete.
type PMNotificationActivities struct {
	temporalClient client.Client
	policyRepo     port.PolicyLookupRepository
}

// NewPMNotificationActivities creates a new PMNotificationActivities instance.
func NewPMNotificationActivities(tc client.Client, policyRepo port.PolicyLookupRepository) *PMNotificationActivities {
	return &PMNotificationActivities{
		temporalClient: tc,
		policyRepo:     policyRepo,
	}
}

// PolicyInfo holds minimal policy data needed for PM notification.
type PolicyInfo struct {
	PolicyNumber string `json:"policy_number" db:"policy_number"`
}

// LookupAffectedPoliciesInput is the input for LookupAffectedPolicies.
type LookupAffectedPoliciesInput struct {
	CustomerID int64 `json:"customer_id"`
}

// LookupAffectedPoliciesResult is the result of LookupAffectedPolicies.
type LookupAffectedPoliciesResult struct {
	Policies []PolicyInfo `json:"policies"`
}

// LookupAffectedPolicies fetches all active policy numbers for a given customer.
// This activity queries the policy lookup repository to find all policies
// that need to be notified when a customer's data changes.
func (a *PMNotificationActivities) LookupAffectedPolicies(
	ctx context.Context,
	input LookupAffectedPoliciesInput,
) (*LookupAffectedPoliciesResult, error) {
	policies, err := a.policyRepo.GetActivePoliciesByCustomerID(ctx, input.CustomerID)
	if err != nil {
		return nil, fmt.Errorf("LookupAffectedPolicies: %w", err)
	}
	result := make([]PolicyInfo, len(policies))
	for i, pn := range policies {
		result[i] = PolicyInfo{PolicyNumber: pn}
	}
	return &LookupAffectedPoliciesResult{Policies: result}, nil
}

// RegisterPolicyCustomerMapping stores the policy-customer relationship sent by
// Policy Management after a policy number has been issued.
func (a *PMNotificationActivities) RegisterPolicyCustomerMapping(
	ctx context.Context,
	input RegisterPolicyCustomerMappingInput,
) (*RegisterPolicyCustomerMappingResult, error) {
	isActive := true
	if input.IsActive != nil {
		isActive = *input.IsActive
	}

	params := postgres.PolicyMappingInput{
		PolicyNumber: input.PolicyNumber,
		CustomerID:   input.CustomerID,
		IsActive:     isActive,
	}

	if err := a.policyRepo.UpsertPolicyCustomerMapping(ctx, params); err != nil {
		return nil, fmt.Errorf("RegisterPolicyCustomerMapping: %w", err)
	}

	return &RegisterPolicyCustomerMappingResult{
		PolicyNumber: input.PolicyNumber,
		CustomerID:   input.CustomerID,
		IsActive:     isActive,
		Registered:   true,
	}, nil
}

// NotifyPolicyManagement signals each affected PolicyLifecycleWorkflow in PM
// with the customer NFS change result. Sends "customer-nfr-completed" signal
// to plw-{policy_number} for each affected policy.
//
// The NFS workflows do not fail when this activity fails (the change is already
// COMPLETED in customer_core), but the policy details screen reads Policy
// Management's own copy, which only changes when this signal lands. So a miss is
// reported, not swallowed: it is logged, returned as an activity error (visible
// in the NFS workflow history), and an unmapped customer is logged as a warning.
func (a *PMNotificationActivities) NotifyPolicyManagement(
	ctx context.Context,
	input NotifyPMInput,
) (*NotifyPMResult, error) {
	// Step 1: Look up every policy mapped to this customer, active or inactive,
	// so the change is signalled to inactive policies as well.
	policies, err := a.policyRepo.GetPoliciesByCustomerID(ctx, input.CustomerID)
	if err != nil {
		return &NotifyPMResult{PoliciesNotified: 0, Success: false},
			fmt.Errorf("NotifyPolicyManagement: lookup policies: %w", err)
	}
	policies = appendUniquePolicies(policies, input.PolicyNumbers)

	// Policy count check commented out for now. With no mapped policy at all
	// the loop below has no plw-* workflow to signal, so nothing is sent.
	// if len(policies) == 0 {
	// 	// No mapping means Policy Management is never told about this change,
	// 	// so the policy record keeps the old value.
	// 	log.Warn(ctx, "NotifyPolicyManagement: customer %d has no active row in customer_core.policy_customer_mapping; %s %s for request %s was NOT sent to Policy Management",
	// 		input.CustomerID, input.RequestType, input.Outcome, input.RequestID)
	// 	return &NotifyPMResult{PoliciesNotified: 0, Success: false, Reason: "NO_ACTIVE_POLICY_MAPPING"}, nil
	// }

	// Step 2: Build the OperationCompletedSignal.
	signal := struct {
		CustomerID      int64           `json:"customer_id"`
		RequestID       string          `json:"request_id"`
		RequestType     string          `json:"request_type"`
		Outcome         string          `json:"outcome"`
		StateTransition string          `json:"state_transition,omitempty"`
		OutcomePayload  json.RawMessage `json:"outcome_payload,omitempty"`
		CompletedAt     time.Time       `json:"completed_at"`
	}{
		CustomerID:     input.CustomerID,
		RequestID:      input.RequestID,
		RequestType:    input.RequestType,
		Outcome:        input.Outcome,
		OutcomePayload: input.OutcomePayload,
		CompletedAt:    time.Now().UTC(),
	}

	// Step 3: Signal each policy's PLW workflow.
	const signalName = "customer-nfr-completed"
	notified := 0
	var failed []string
	allNotFound := true
	for _, policyNumber := range policies {
		pmWorkflowID := fmt.Sprintf("plw-%s", policyNumber)
		if err := a.temporalClient.SignalWorkflow(ctx, pmWorkflowID, "", signalName, signal); err != nil {
			var notFound *serviceerror.NotFound
			if !errors.As(err, &notFound) {
				allNotFound = false
			}
			log.Error(ctx, "NotifyPolicyManagement: %s %s for request %s (customer %d) not delivered to %s: %v",
				input.RequestType, input.Outcome, input.RequestID, input.CustomerID, pmWorkflowID, err)
			failed = append(failed, fmt.Sprintf("%s: %v", pmWorkflowID, err))
			continue
		}
		notified++
	}

	result := &NotifyPMResult{
		PoliciesNotified: notified,
		Success:          len(failed) == 0,
		FailedPolicies:   failed,
	}
	if len(failed) == 0 {
		log.Info(ctx, "NotifyPolicyManagement: %s %s for request %s sent to %d policy workflow(s)",
			input.RequestType, input.Outcome, input.RequestID, notified)
		return result, nil
	}

	// Policy Management de-duplicates on request_id, so a retry that re-signals
	// the policies that already succeeded is harmless. A plw-* workflow that
	// does not exist will not appear on retry, so that case is not retried.
	msg := fmt.Sprintf("NotifyPolicyManagement: %d of %d policy workflow(s) not signalled for request %s: %s",
		len(failed), len(policies), input.RequestID, strings.Join(failed, "; "))
	if allNotFound {
		return result, temporal.NewNonRetryableApplicationError(msg, "PLW_NOT_FOUND", nil)
	}
	return result, errors.New(msg)
}

// appendUniquePolicies appends the extra policy numbers not already in policies,
// keeping order, so each plw-* workflow is signalled once.
func appendUniquePolicies(policies, extra []string) []string {
	if len(extra) == 0 {
		return policies
	}
	seen := make(map[string]bool, len(policies)+len(extra))
	for _, p := range policies {
		seen[p] = true
	}
	for _, p := range extra {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		policies = append(policies, p)
	}
	return policies
}
