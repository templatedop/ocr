// Package workflows — Billing Method / Billing Frequency change (two-factor).
//
// BillingChangeWorkflow gates a customer-portal billing method or billing
// frequency change behind TWO sequential internal OTP factors and then applies
// the change in Policy Management — there is NO QC and NO approver stage here
// (Policy Management owns any downstream processing of the change itself):
//
//	Factor 1 — Mobile OTP  (Send2FAOTP / MOBILE → waitAndVerifyOTPWithResend)
//	Factor 2 — Email OTP   (Send2FAOTP / EMAIL  → waitAndVerifyOTPWithResend)
//	Apply    — ApplyBillingChange (POST to Policy Management) → COMPLETED
//
// Both factors use the shared submit_otp / resend_otp workflow updates, so the
// HTTP layer is the same for either step: POST .../confirm submits the OTP the
// customer is currently being asked for, and the generic /nfs/otp/{id}/resend-otp
// endpoint re-sends it. The step in progress is exposed via the get_2fa_step
// query (WAITING_MOBILE_OTP → WAITING_EMAIL_OTP → APPLYING → COMPLETED).
//
// Decision — why not WaitFor2FAConfirmation: that helper has no attempt cap and
// no resend, which is acceptable for a confirmation OTP that follows an Aadhaar
// factor but not for two purely internal OTPs guarding a billing change. The
// address-journey loop (waitAndVerifyOTPWithResend) already provides the 3
// attempt cap, the 15-minute window and the resend update, so it is reused.
package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// BillingChangeWorkflowInput is the WF input for the billing change journey.
type BillingChangeWorkflowInput struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	CustomerID   int64  `json:"customer_id"`
	// ChangeType is BILLING_METHOD or BILLING_FREQUENCY (client.BillingChangeType*).
	ChangeType   string `json:"change_type"`
	PolicyNumber string `json:"policy_number"`
	Channel      string `json:"channel"`
	InitiatedBy  string `json:"initiated_by"`
}

// Billing 2FA step names exposed through the get_2fa_step query.
const (
	BillingStepWaitingMobileOTP = "WAITING_MOBILE_OTP"
	BillingStepWaitingEmailOTP  = "WAITING_EMAIL_OTP"
	BillingStepApplying         = "APPLYING"
	BillingStepCompleted        = "COMPLETED"
	BillingStepFailed           = "FAILED"
)

// BillingWorkflowIDPrefix builds the deterministic workflow id for a request so
// the HTTP layer can address the running workflow without a DB lookup.
const BillingWorkflowIDPrefix = "nfs-billing-change-"

// BillingWorkflowID returns the workflow id for a billing change request.
func BillingWorkflowID(requestID string) string {
	return BillingWorkflowIDPrefix + requestID
}

// billing OTP resend policy. The window / attempt cap come from the shared OTP
// loop (otpWindow = 15 min, maxOTPAttempts = 3).
const (
	billingMaxOTPResends     = 3
	billingOTPResendCooldown = 30 * time.Second
)

// billingActivityOpts is the standard activity retry policy for this workflow.
var billingActivityOpts = withdrawalActivityOpts

// billingApplyOpts gives the Policy Management call a longer budget and a few
// retries for transport / 5xx failures; deterministic rejections are raised as
// non-retryable application errors by the activity itself.
var billingApplyOpts = workflow.ActivityOptions{
	StartToCloseTimeout: 45 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		InitialInterval:        3 * time.Second,
		BackoffCoefficient:     2.0,
		MaximumInterval:        30 * time.Second,
		MaximumAttempts:        4,
		NonRetryableErrorTypes: []string{activities.ErrBillingChangeRejected},
	},
}

// BillingChangeWorkflow runs the mobile + email two-factor flow and, on
// success, forwards the change to Policy Management.
func BillingChangeWorkflow(ctx workflow.Context, input BillingChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("Billing change 2FA workflow started",
		"requestID", input.RequestID, "changeType", input.ChangeType, "policy", input.PolicyNumber)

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
	currentStep := BillingStepWaitingMobileOTP
	_ = workflow.SetQueryHandler(ctx, "get_2fa_step", func() (string, error) {
		return currentStep, nil
	})

	// ── Factor 1: Mobile OTP ────────────────────────────────────────────────
	// decidedBy is who submitted the confirming OTP (IMS user / customer id).
	var decidedBy string
	// decidedAuth is the Authorization header of the confirming OTP submission;
	// the email (last) factor's value is forwarded to Policy Management.
	var decidedAuth string
	switch runBillingOTPStep(ctx, input, activities.DeliveryChannelMobile, &decidedBy, &decidedAuth) {
	case otpLoopExpired:
		currentStep = BillingStepFailed
		_ = failBilling(ctx, actCtx, input, "mobile OTP window expired")
		return temporal.NewApplicationError("Mobile OTP window expired", "ERR-NFS-2FA-FAILED")
	case otpLoopRejected:
		currentStep = BillingStepFailed
		_ = failBilling(ctx, actCtx, input, "mobile OTP verification failed")
		return temporal.NewApplicationError("Mobile OTP verification failed", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("Billing change: factor 1 (mobile) verified", "requestID", input.RequestID)

	// Decision: the request stays in CREATED across both factors (like the eKYC
	// bank-detail journey). Moving to IN_PROGRESS between factors would make the
	// generic /nfs/otp/{id}/resend-otp endpoint refuse the email-OTP resend,
	// since it only serves requests in CREATED.

	// ── Factor 2: Email OTP ─────────────────────────────────────────────────
	currentStep = BillingStepWaitingEmailOTP
	switch runBillingOTPStep(ctx, input, activities.DeliveryChannelEmail, &decidedBy, &decidedAuth) {
	case otpLoopExpired:
		currentStep = BillingStepFailed
		_ = failBilling(ctx, actCtx, input, "email OTP window expired")
		return temporal.NewApplicationError("Email OTP window expired", "ERR-NFS-2FA-FAILED")
	case otpLoopRejected:
		currentStep = BillingStepFailed
		_ = failBilling(ctx, actCtx, input, "email OTP verification failed")
		return temporal.NewApplicationError("Email OTP verification failed", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("Billing change: factor 2 (email) verified", "requestID", input.RequestID)
	actor := decidedByOr(decidedBy, input.InitiatedBy)

	// ── Apply in Policy Management (no QC / approver) ───────────────────────
	currentStep = BillingStepApplying
	var applyResult activities.ApplyBillingChangeResult
	applyCtx := workflow.WithActivityOptions(ctx, billingApplyOpts)
	if err := workflow.ExecuteActivity(applyCtx, "ApplyBillingChange", activities.ApplyBillingChangeInput{
		RequestID:     input.RequestID,
		CustomerID:    input.CustomerID,
		UpdatedBy:     actor,
		Authorization: decidedAuth,
	}).Get(ctx, &applyResult); err != nil {
		currentStep = BillingStepFailed
		_ = failBilling(ctx, actCtx, input, fmt.Sprintf("policy management apply failed: %v", err), actor)
		return fmt.Errorf("ApplyBillingChange: %w", err)
	}

	currentStep = BillingStepCompleted
	logger.Info("Billing change: applied in Policy Management",
		"requestID", input.RequestID, "changeType", applyResult.ChangeType,
		"pmStatus", applyResult.PolicyMgmtStatus, "pmRef", applyResult.PolicyMgmtReference)
	return nil
}

// runBillingOTPStep generates an internal 6-digit OTP, delivers it on the given
// channel and blocks on the shared submit_otp / resend_otp loop until the OTP
// is verified, the attempts are exhausted or the window elapses.
//
// The OTP never leaves the workflow: verification is an in-workflow comparison
// (no activity), and a resend rotates the code (max billingMaxOTPResends, with a
// billingOTPResendCooldown between sends).
func runBillingOTPStep(ctx workflow.Context, input BillingChangeWorkflowInput, channel activities.DeliveryChannel, decidedBy, decidedAuth *string) otpLoopResult {
	return runInternalOTPStep(ctx, internalOTPStepInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		Journey:      "Billing change",
		DecidedBy:    decidedBy,
		DecidedAuth:  decidedAuth,
	}, channel)
}

// internalOTPStepInput identifies the request an internal OTP factor guards.
// Shared by the billing change and policy assignment journeys (migration 045),
// which run the identical mobile-OTP → email-OTP sequence.
type internalOTPStepInput struct {
	RequestID    string
	TicketNumber string
	CustomerID   int64
	// Journey is the log prefix ("Billing change", "Assignment").
	Journey string
	// DecidedBy, when set, receives the updated_by of the OTP submission that
	// verified this factor.
	DecidedBy *string
	// DecidedAuth, when set, receives the Authorization header of the OTP
	// submission that verified this factor (forwarded to Policy Management).
	DecidedAuth *string
}

// runInternalOTPStep is the journey-neutral body of runBillingOTPStep; see
// that function for the contract.
func runInternalOTPStep(ctx workflow.Context, input internalOTPStepInput, channel activities.DeliveryChannel) otpLoopResult {
	logger := workflow.GetLogger(ctx)
	sendCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    5 * time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    time.Minute,
			MaximumAttempts:    3,
		},
	})

	generate := func(gctx workflow.Context) string {
		var otp string
		_ = workflow.SideEffect(gctx, func(workflow.Context) interface{} {
			return fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
		}).Get(&otp)
		return otp
	}

	send := func(sctx workflow.Context, otp string) error {
		return workflow.ExecuteActivity(sctx, "Send2FAOTP", activities.Send2FAOTPInput{
			RequestID:    input.RequestID,
			CustomerID:   input.CustomerID,
			OTP:          otp,
			Channel:      channel,
			TicketNumber: input.TicketNumber,
		}).Get(sctx, nil)
	}

	currentOTP := generate(ctx)
	if err := send(sendCtx, currentOTP); err != nil {
		logger.Error(input.Journey+": failed to deliver OTP", "channel", channel, "error", err)
		return otpLoopRejected
	}
	stepDeadline := workflow.Now(ctx).Add(otpWindow)
	lastSentAt := workflow.Now(ctx)
	resends := 0

	verify := func(uctx workflow.Context, p OTPSignalPayload) error {
		if p.OTP == "" || p.OTP != currentOTP {
			// The shared loop counts attempts on errors containing "invalid OTP".
			return fmt.Errorf("invalid OTP")
		}
		if input.DecidedBy != nil {
			*input.DecidedBy = p.UpdatedBy
		}
		if input.DecidedAuth != nil {
			*input.DecidedAuth = p.Authorization
		}
		return nil
	}

	resend := func(uctx workflow.Context) (*activities.OTPRequestResult, error) {
		if resends >= billingMaxOTPResends {
			return nil, fmt.Errorf("Maximum OTP generation limit (%d) reached. Please try again after the current OTP expires.", billingMaxOTPResends)
		}
		if elapsed := workflow.Now(uctx).Sub(lastSentAt); elapsed < billingOTPResendCooldown {
			remaining := int((billingOTPResendCooldown - elapsed).Seconds())
			return nil, fmt.Errorf("Please wait %d seconds before requesting another OTP.", remaining)
		}
		newOTP := generate(uctx)
		rctx := workflow.WithActivityOptions(uctx, workflow.ActivityOptions{
			StartToCloseTimeout: 2 * time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2, InitialInterval: 3 * time.Second},
		})
		if err := send(rctx, newOTP); err != nil {
			return nil, fmt.Errorf("OTP resend failed: %v", err)
		}
		currentOTP = newOTP
		resends++
		lastSentAt = workflow.Now(uctx)
		return &activities.OTPRequestResult{
			OTPReferenceID: input.RequestID,
			ExpiresAt:      stepDeadline,
		}, nil
	}

	return waitAndVerifyOTPWithResend(ctx, verify, resend)
}

// failBilling moves the request to FAILED on an unrecoverable 2FA / apply failure.
// by optionally overrides the actor (who confirmed the request).
func failBilling(ctx workflow.Context, actCtx workflow.Context, input BillingChangeWorkflowInput, reason string, by ...string) error {
	r := reason
	actor := input.InitiatedBy
	if len(by) > 0 {
		actor = decidedByOr(by[0], actor)
	}
	return workflow.ExecuteActivity(actCtx, "BillingUpdateStatus", activities.UpdateStatusInput{
		RequestID: input.RequestID,
		NewStatus: "FAILED",
		UpdatedBy: actor,
		Reason:    &r,
	}).Get(ctx, nil)
}
