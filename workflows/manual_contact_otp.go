package workflows

import (
	"errors"
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// manualContactOTPVersion is the workflow.GetVersion change ID for the
// "verify the NEW contact by OTP at indexing" step of the manual (operator
// assisted) mobile / email change journeys. Workflows started before this step
// existed replay as DefaultVersion and never send an OTP.
const manualContactOTPVersion = "manual-contact-new-otp"

// manualContactOTPOutcomeVersion gates closing the request with a proper status
// when the new-contact OTP is not verified (DOCUMENTS_EXPIRED / REJECTED, as the
// name and address change OTP journeys do) instead of failing the workflow,
// which marked the request FAILED.
const manualContactOTPOutcomeVersion = "manual-contact-otp-outcome-status-v1"

// Outcomes of verifyManualNewContactOTP that end the request (not system errors).
var (
	errManualContactOTPExpired  = errors.New("OTP not verified within the time allowed")
	errManualContactOTPRejected = errors.New("OTP verification failed after the maximum attempts")
)

// closeOnManualContactOTPOutcome closes a manual mobile / email change request
// whose new-contact OTP was never verified, the way the name and address change
// journeys do:
//
//	window elapsed         → DOCUMENTS_EXPIRED
//	attempts exhausted     → REJECTED (reason recorded)
//
// It returns true when it closed the request; the workflow then ends normally.
// Any other error (a genuine activity failure) returns false and keeps the
// FAILED handling. statusActivity is MobileUpdateStatus or EmailUpdateStatus.
func closeOnManualContactOTPOutcome(ctx workflow.Context, input ManualContactChangeWorkflowInput, statusActivity string, otpErr error) bool {
	var status, reason string
	switch {
	case errors.Is(otpErr, errManualContactOTPExpired):
		status = "DOCUMENTS_EXPIRED"
		reason = "OTP sent to the new contact was not verified within the time allowed"
	case errors.Is(otpErr, errManualContactOTPRejected):
		status = "REJECTED"
		reason = fmt.Sprintf("OTP verification failed after %d attempts", maxOTPAttempts)
	default:
		return false
	}
	if workflow.GetVersion(ctx, manualContactOTPOutcomeVersion, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return false
	}
	workflow.GetLogger(ctx).Warn("manual contact change closed: new-contact OTP not verified",
		"requestID", input.RequestID, "status", status)
	if err := workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  status,
		FromStatus: "CREATED",
		UpdatedBy:  input.InitiatedBy,
		Reason:     &reason,
		Channel:    input.Channel,
		OfficeID:   &input.OfficeID,
	}).Get(ctx, nil); err != nil {
		// Could not record the closing status: fall back to the FAILED handling.
		return false
	}
	return true
}

// manualContactOTPActivityOptions are the retry settings used for the OTP
// activities (same values as the OTP-based mobile / email change journeys).
func manualContactOTPActivityOptions() workflow.ActivityOptions {
	return workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
			InitialInterval: 2 * time.Second,
		},
	}
}

// verifyManualNewContactOTP sends an OTP to the NEW mobile number / email of a
// manual change request and blocks until the person at the counter supplies it
// (submit_otp update), the 15 minute window lapses, or attempts run out.
//
// purpose is "NEW_MOBILE" or "NEW_EMAIL". Indexing must not move on to data
// entry unless this returns nil.
//
// The request-state query (otpRequest) is settled here, not at workflow end,
// because the manual workflow keeps running for days after the OTP step.
func verifyManualNewContactOTP(
	ctx workflow.Context,
	input ManualContactChangeWorkflowInput,
	purpose string,
	otpRequest *otpRequestTracker,
) (err error) {
	defer func() {
		if err != nil {
			otpRequest.settle(err)
		}
	}()

	sendInput := activities.SendOTPInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Purpose:    purpose,
		Channel:    input.Channel,
	}
	switch purpose {
	case "NEW_MOBILE":
		sendInput.DeliveryType = "SMS"
		sendInput.MobileNumber = &input.NewValue
	case "NEW_EMAIL":
		sendInput.DeliveryType = "EMAIL"
		sendInput.EmailAddress = &input.NewValue
	default:
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("unsupported manual contact OTP purpose %q", purpose),
			"INVALID_OTP_PURPOSE", nil)
	}

	actCtx := workflow.WithActivityOptions(ctx, manualContactOTPActivityOptions())
	var sent activities.OTPRequestResult
	if err = workflow.ExecuteActivity(actCtx, "SendOTP", sendInput).Get(actCtx, &sent); err != nil {
		return fmt.Errorf("send %s OTP: %w", purpose, err)
	}
	otpRequest.sent()

	verify := func(uctx workflow.Context, p OTPSignalPayload) error {
		vctx := workflow.WithActivityOptions(uctx, manualContactOTPActivityOptions())
		var result activities.OTPVerifyResult
		if vErr := workflow.ExecuteActivity(vctx, "VerifyOTP", activities.OTPVerifyInput{
			RequestID:    input.RequestID,
			OTPSubmitted: p.OTP,
			CustomerID:   input.CustomerID,
			Purpose:      purpose,
		}).Get(vctx, &result); vErr != nil {
			return vErr
		}
		if !result.Verified {
			return fmt.Errorf("invalid OTP: %s", result.FailReason)
		}
		return nil
	}

	resend := func(uctx workflow.Context) (*activities.OTPRequestResult, error) {
		rctx := workflow.WithActivityOptions(uctx, manualContactOTPActivityOptions())
		var result activities.OTPRequestResult
		if rErr := workflow.ExecuteActivity(rctx, "SendOTP", sendInput).Get(rctx, &result); rErr != nil {
			return nil, rErr
		}
		return &result, nil
	}

	switch waitAndVerifyOTPWithResend(ctx, verify, resend) {
	case otpLoopExpired:
		return fmt.Errorf("%s: %w", purpose, errManualContactOTPExpired)
	case otpLoopRejected:
		return fmt.Errorf("%s: %w", purpose, errManualContactOTPRejected)
	}
	return nil
}
