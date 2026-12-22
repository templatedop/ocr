// Package workflows — Policy Assignment / Re-assignment (two-factor).
//
// AssignmentWorkflow gates a customer-portal policy assignment (ABSOLUTE) or
// re-assignment (REASSIGNMENT) behind TWO sequential internal OTP factors and
// then applies the request in Policy Management — there is NO QC and NO
// approver stage here (Policy Management owns the assignment processing; the
// current dev endpoint auto-approves the request):
//
//	Factor 1 — Mobile OTP  (Send2FAOTP / MOBILE → runInternalOTPStep)
//	Factor 2 — Email OTP   (Send2FAOTP / EMAIL  → runInternalOTPStep)
//	Apply    — ApplyAssignment (POST /api/v1/assignments) → COMPLETED
//
// It is a mirror of BillingChangeWorkflow (docs/BILLING_CHANGE_2FA.md) and
// shares its OTP step, submit_otp / resend_otp updates and the get_2fa_step
// query (WAITING_MOBILE_OTP → WAITING_EMAIL_OTP → APPLYING → COMPLETED), so the
// HTTP layer and the portal drive both journeys the same way.
package workflows

import (
	"fmt"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// AssignmentWorkflowInput is the WF input for the assignment journey.
type AssignmentWorkflowInput struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	CustomerID   int64  `json:"customer_id"`
	// AssignmentType is ABSOLUTE or REASSIGNMENT.
	AssignmentType string `json:"assignment_type"`
	PolicyNumber   string `json:"policy_number"`
	Channel        string `json:"channel"`
	InitiatedBy    string `json:"initiated_by"`
}

// Assignment 2FA step names exposed through the get_2fa_step query. They are
// the same values as the billing steps so the portal's OTP dialog is shared.
const (
	AssignmentStepWaitingMobileOTP = BillingStepWaitingMobileOTP
	AssignmentStepWaitingEmailOTP  = BillingStepWaitingEmailOTP
	AssignmentStepApplying         = BillingStepApplying
	AssignmentStepCompleted        = BillingStepCompleted
	AssignmentStepFailed           = BillingStepFailed
)

// AssignmentWorkflowIDPrefix builds the deterministic workflow id for a request
// so the HTTP layer can address the running workflow without a DB lookup.
const AssignmentWorkflowIDPrefix = "nfs-assignment-"

// AssignmentWorkflowID returns the workflow id for an assignment request.
func AssignmentWorkflowID(requestID string) string {
	return AssignmentWorkflowIDPrefix + requestID
}

// assignmentApplyOpts gives the Policy Management call a longer budget and a
// few retries for transport / 5xx failures; deterministic rejections are raised
// as non-retryable application errors by the activity itself.
var assignmentApplyOpts = workflow.ActivityOptions{
	StartToCloseTimeout: billingApplyOpts.StartToCloseTimeout,
	RetryPolicy: &temporal.RetryPolicy{
		InitialInterval:        billingApplyOpts.RetryPolicy.InitialInterval,
		BackoffCoefficient:     billingApplyOpts.RetryPolicy.BackoffCoefficient,
		MaximumInterval:        billingApplyOpts.RetryPolicy.MaximumInterval,
		MaximumAttempts:        billingApplyOpts.RetryPolicy.MaximumAttempts,
		NonRetryableErrorTypes: []string{activities.ErrAssignmentRejected},
	},
}

// AssignmentWorkflow runs the mobile + email two-factor flow and, on success,
// forwards the assignment to Policy Management.
func AssignmentWorkflow(ctx workflow.Context, input AssignmentWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("Assignment 2FA workflow started",
		"requestID", input.RequestID, "assignmentType", input.AssignmentType, "policy", input.PolicyNumber)

	actCtx := workflow.WithActivityOptions(ctx, billingActivityOpts)

	// Persist workflow_id / workflow_run_id so the HTTP layer (and the generic
	// resend endpoint) can drive the submit_otp / resend_otp updates.
	info := workflow.GetInfo(ctx)
	var stored activities.StoreWorkflowStateResult
	if err := workflow.ExecuteActivity(actCtx, "StoreWorkflowState", activities.StoreWorkflowStateInput{
		RequestID:     input.RequestID,
		WorkflowID:    info.WorkflowExecution.ID,
		WorkflowRunID: info.WorkflowExecution.RunID,
	}).Get(ctx, &stored); err != nil {
		return fmt.Errorf("StoreWorkflowState: %w", err)
	}

	// Expose the current 2FA step for the HTTP layer (get_2fa_step query).
	currentStep := AssignmentStepWaitingMobileOTP
	_ = workflow.SetQueryHandler(ctx, "get_2fa_step", func() (string, error) {
		return currentStep, nil
	})

	// decidedBy is who submitted the confirming OTP (IMS user / customer id).
	var decidedBy string
	// decidedAuth is the Authorization header of the confirming OTP submission;
	// the email (last) factor's value is forwarded to Policy Management.
	var decidedAuth string
	otpInput := internalOTPStepInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		Journey:      "Assignment",
		DecidedBy:    &decidedBy,
		DecidedAuth:  &decidedAuth,
	}

	// ── Factor 1: Mobile OTP ────────────────────────────────────────────────
	switch runInternalOTPStep(ctx, otpInput, activities.DeliveryChannelMobile) {
	case otpLoopExpired:
		currentStep = AssignmentStepFailed
		_ = failAssignment(ctx, actCtx, input, "mobile OTP window expired")
		return temporal.NewApplicationError("Mobile OTP window expired", "ERR-NFS-2FA-FAILED")
	case otpLoopRejected:
		currentStep = AssignmentStepFailed
		_ = failAssignment(ctx, actCtx, input, "mobile OTP verification failed")
		return temporal.NewApplicationError("Mobile OTP verification failed", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("Assignment: factor 1 (mobile) verified", "requestID", input.RequestID)

	// Decision: the request stays in CREATED across both factors (same as the
	// billing journey) so the generic /nfs/otp/{id}/resend-otp endpoint, which
	// only serves CREATED requests, can resend the email OTP.

	// ── Factor 2: Email OTP ─────────────────────────────────────────────────
	currentStep = AssignmentStepWaitingEmailOTP
	switch runInternalOTPStep(ctx, otpInput, activities.DeliveryChannelEmail) {
	case otpLoopExpired:
		currentStep = AssignmentStepFailed
		_ = failAssignment(ctx, actCtx, input, "email OTP window expired")
		return temporal.NewApplicationError("Email OTP window expired", "ERR-NFS-2FA-FAILED")
	case otpLoopRejected:
		currentStep = AssignmentStepFailed
		_ = failAssignment(ctx, actCtx, input, "email OTP verification failed")
		return temporal.NewApplicationError("Email OTP verification failed", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("Assignment: factor 2 (email) verified", "requestID", input.RequestID)
	actor := decidedByOr(decidedBy, input.InitiatedBy)

	// ── Apply in Policy Management (no QC / approver) ───────────────────────
	currentStep = AssignmentStepApplying
	var applyResult activities.ApplyAssignmentResult
	applyCtx := workflow.WithActivityOptions(ctx, assignmentApplyOpts)
	if err := workflow.ExecuteActivity(applyCtx, "ApplyAssignment", activities.ApplyAssignmentInput{
		RequestID:     input.RequestID,
		CustomerID:    input.CustomerID,
		UpdatedBy:     actor,
		Authorization: decidedAuth,
	}).Get(ctx, &applyResult); err != nil {
		currentStep = AssignmentStepFailed
		_ = failAssignment(ctx, actCtx, input, fmt.Sprintf("policy management apply failed: %v", err), actor)
		return fmt.Errorf("ApplyAssignment: %w", err)
	}

	currentStep = AssignmentStepCompleted
	logger.Info("Assignment: applied in Policy Management",
		"requestID", input.RequestID, "assignmentType", applyResult.AssignmentType,
		"pmStatus", applyResult.PolicyMgmtStatus, "pmRef", applyResult.PolicyMgmtReference)
	return nil
}

// failAssignment moves the request to FAILED on an unrecoverable 2FA / apply
// failure.
// by optionally overrides the actor (who confirmed the request).
func failAssignment(ctx workflow.Context, actCtx workflow.Context, input AssignmentWorkflowInput, reason string, by ...string) error {
	r := reason
	actor := input.InitiatedBy
	if len(by) > 0 {
		actor = decidedByOr(by[0], actor)
	}
	return workflow.ExecuteActivity(actCtx, "AssignmentUpdateStatus", activities.UpdateStatusInput{
		RequestID: input.RequestID,
		NewStatus: "FAILED",
		UpdatedBy: actor,
		Reason:    &r,
	}).Get(ctx, nil)
}
