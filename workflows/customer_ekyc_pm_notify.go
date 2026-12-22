package workflows

import (
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
	"customer-service/core/dto"
)

// ekycNotifyPMChangeID gates the Policy Management notification on the eKYC
// update path of CustomerCreateWorkflowSplit, so histories recorded before it
// replay unchanged.
const ekycNotifyPMChangeID = "ekyc-update-notify-pm-v1"

// ekycPMChanges works out, BEFORE the eKYC update is written, what the update
// will change in Policy Management's copy of the customer (name and PERMANENT
// address only). notify is false for histories
// recorded before this change.
//
// If the comparison itself fails, the full payload is used instead: telling PM
// unchanged values is harmless (its updates are idempotent), missing a change
// is not.
func ekycPMChanges(ctx workflow.Context, customerID int64, input dto.CustomerCreateInput) (activities.EKYCPMChangesResult, bool) {
	if workflow.GetVersion(ctx, ekycNotifyPMChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return activities.EKYCPMChangesResult{}, false
	}
	var res activities.EKYCPMChangesResult
	if err := workflow.ExecuteActivity(ctx, "EKYCChangesForPM", activities.EKYCPMChangesInput{
		CustomerID: customerID,
		Input:      input,
	}).Get(ctx, &res); err != nil {
		workflow.GetLogger(ctx).Warn("EKYCChangesForPM failed; Policy Management gets the full eKYC payload",
			"customer_id", customerID, "error", err)
		full := activities.BuildEKYCPMPayload(input)
		return activities.EKYCPMChangesResult{
			Changed:      len(full) > 0,
			ChangedParts: []string{"unknown"},
			Payload:      mustMarshalJSON(full),
		}, true
	}
	return res, true
}

// notifyPMOfEKYCUpdate signals every policy of the customer in Policy
// Management (customer-nfr-completed, request_type EKYC_UPDATE) with only the
// changed parts. Nothing is sent when nothing changed. Best-effort: the update
// is already committed in customer_core; a delivery miss is reported by the
// NotifyPolicyManagement activity, not raised here.
func notifyPMOfEKYCUpdate(ctx workflow.Context, customerID int64, changes activities.EKYCPMChangesResult) {
	if !changes.Changed || len(changes.Payload) == 0 {
		workflow.GetLogger(ctx).Info("eKYC update changed nothing Policy Management keeps; no signal sent",
			"customer_id", customerID)
		return
	}
	// An eKYC update has no service request; the run ID is unique per update and
	// stable on replay, and PM de-duplicates on it.
	requestID := "ekyc-" + workflow.GetInfo(ctx).WorkflowExecution.RunID
	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      requestID,
		CustomerID:     customerID,
		RequestType:    "EKYC_UPDATE",
		Outcome:        "APPROVED",
		OutcomePayload: changes.Payload,
	}).Get(ctx, nil)
}
