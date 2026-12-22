// Package workflows — eKYC Bank Detail change (two-factor authentication).
//
// EKYCBankDetailChangeWorkflow gates a bank-account ADD / UPDATE / DEACTIVATE
// behind TWO factors, then applies the change immediately — there is NO QC and
// NO approver stage:
//
//	Factor 1 — Aadhaar OTP   (RequestAadhaarOTP → waitAndVerifyOTP/VerifyAadhaarOTP)
//	Factor 2 — Email OTP     (WaitFor2FAConfirmation, TFAModeSingle / Email)
//	Apply    — ApplyBankDetailChange (version ADD/UPDATE or deactivate) → COMPLETED
//
// It reuses the shared OTP activities (RequestAadhaarOTP, VerifyAadhaarOTP,
// Send2FAOTP) and helpers (waitAndVerifyOTP, WaitFor2FAConfirmation) already used
// by the address / name / withdrawal journeys. The eKYC gate (vaulted UIDAI
// reference_key) is enforced by the HTTP handler before this workflow starts.
package workflows

import (
	"fmt"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// bank2FAActivityOpts is the standard activity retry policy for this workflow.
var bank2FAActivityOpts = withdrawalActivityOpts

// EKYCBankDetailChangeWorkflow runs the Aadhaar + Email two-factor flow and, on
// success, applies the bank-detail change. Failure of either factor moves the
// request to FAILED and returns a non-retryable 2FA error.
func EKYCBankDetailChangeWorkflow(ctx workflow.Context, input BankDetailChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("eKYC Bank Detail 2FA workflow started",
		"requestID", input.RequestID, "operation", input.Operation)

	actCtx := workflow.WithActivityOptions(ctx, bank2FAActivityOpts)

	// Lets the HTTP layer learn whether the OTP was really requested.
	otpRequest := newOTPRequestTracker(ctx)
	defer func() { otpRequest.settle(err) }()

	// Persist workflow_id / workflow_run_id so HTTP handlers can drive the OTP
	// updates (submit_otp / confirm_change). Reuses the shared StoreWorkflowState.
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
	currentStep := "WAITING_AADHAAR_OTP"
	_ = workflow.SetQueryHandler(ctx, "get_2fa_step", func() (string, error) {
		return currentStep, nil
	})

	// ── Factor 1: Aadhaar OTP ────────────────────────────────────────────────
	var otpResult activities.AadhaarOTPRequestResult
	if err := workflow.ExecuteActivity(actCtx, "RequestAadhaarOTP", activities.AadhaarOTPRequestInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Channel:    "MOBILE",
	}).Get(ctx, &otpResult); err != nil {
		_ = failBank(ctx, actCtx, input, "aadhaar OTP request failed")
		return fmt.Errorf("RequestAadhaarOTP: %w", err)
	}
	otpRequest.sent()

	verifyOTP := func(uctx workflow.Context, p OTPSignalPayload) error {
		var verifyResult activities.AadhaarOTPVerifyResult
		vctx := workflow.WithActivityOptions(uctx, otpVerifyAttemptOpts)
		if err := workflow.ExecuteActivity(vctx, "VerifyAadhaarOTP", activities.AadhaarOTPVerifyInput{
			RequestID:      input.RequestID,
			OTPReferenceID: otpResult.OTPReferenceID,
			OTPSubmitted:   p.OTP,
			CustomerID:     input.CustomerID,
			UID:            otpResult.UID,
		}).Get(uctx, &verifyResult); err != nil {
			return err
		}
		if !verifyResult.Verified {
			return fmt.Errorf("invalid OTP: %s", verifyResult.FailReason)
		}
		return nil
	}

	switch waitAndVerifyAadhaarOTPWithResend(ctx, &otpResult, "RequestAadhaarOTP", activities.AadhaarOTPRequestInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Channel:    "MOBILE",
	}, verifyOTP) {
	case otpLoopExpired:
		_ = failBank(ctx, actCtx, input, "aadhaar OTP window expired")
		return temporal.NewApplicationError("Aadhaar OTP window expired", "ERR-NFS-2FA-FAILED")
	case otpLoopRejected:
		_ = failBank(ctx, actCtx, input, "aadhaar OTP verification failed")
		return temporal.NewApplicationError("Aadhaar OTP verification failed", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("eKYC Bank Detail: factor 1 (Aadhaar) verified", "requestID", input.RequestID)

	// ── Factor 2: Email OTP ──────────────────────────────────────────────────
	currentStep = "WAITING_EMAIL_OTP"
	var decidedBy string // who confirmed / cancelled (IMS user / customer id)
	confirmed, err := WaitFor2FAConfirmation(ctx, TFAConfig{
		RequestID:      input.RequestID,
		TicketNumber:   input.TicketNumber,
		CustomerID:     input.CustomerID,
		Mode:           TFAModeSingle,
		PrimaryChannel: activities.DeliveryChannelEmail,
		DecidedBy:      &decidedBy,
	})
	actor := decidedByOr(decidedBy, input.InitiatedBy)
	if err != nil || !confirmed {
		_ = failBank(ctx, actCtx, input, "email 2FA verification failed or cancelled", actor)
		return temporal.NewApplicationError("Email 2FA verification failed or cancelled", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("eKYC Bank Detail: factor 2 (Email) verified", "requestID", input.RequestID)

	// ── Apply immediately (no QC / approver) ─────────────────────────────────
	currentStep = "APPLYING"
	var applyResult activities.ApplyBankDetailResult
	if err := workflow.ExecuteActivity(actCtx, "ApplyBankDetailChange", activities.ApplyBankDetailInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		UpdatedBy:  actor,
	}).Get(ctx, &applyResult); err != nil {
		_ = failBank(ctx, actCtx, input, "apply bank change failed", actor)
		return fmt.Errorf("ApplyBankDetailChange: %w", err)
	}

	currentStep = "COMPLETED"
	logger.Info("eKYC Bank Detail: change applied",
		"requestID", input.RequestID, "operation", applyResult.Operation, "version", applyResult.VersionNumber)
	return nil
}

// failBank moves the request to FAILED on an unrecoverable 2FA / apply failure.
// by optionally overrides the actor (who confirmed / cancelled the request).
func failBank(ctx workflow.Context, actCtx workflow.Context, input BankDetailChangeWorkflowInput, reason string, by ...string) error {
	r := reason
	actor := input.InitiatedBy
	if len(by) > 0 {
		actor = decidedByOr(by[0], actor)
	}
	return workflow.ExecuteActivity(actCtx, "BankUpdateStatus", activities.UpdateStatusInput{
		RequestID: input.RequestID,
		NewStatus: "FAILED",
		UpdatedBy: actor,
		Reason:    &r,
	}).Get(ctx, nil)
}
