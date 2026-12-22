// ===========================================================================
// WF-NFS-007: EmailChangeWorkflow (OTP-based verification)
// ===========================================================================
package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// ===========================================================================
// Input
// ===========================================================================
type EmailChangeWorkflowInput struct {
	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	CustomerID   int64   `json:"customer_id"`
	PolicyNumber *string `json:"policy_number,omitempty"`
	Channel      string  `json:"channel"`
	InitiatedBy  string  `json:"initiated_by"`
	// MOBILE_OTP / EMAIL_OTP
	VerificationMethod string `json:"verification_method"`
}

// ===========================================================================
// WF-NFS-007: EmailChangeWorkflow (OTP-based verification)
// ===========================================================================

// EmailChangeWorkflow handles email change via OTP verification.

// ---------------------------------------------------------------------------
// Main Workflow
// ---------------------------------------------------------------------------
func EmailChangeWorkflow(ctx workflow.Context, input EmailChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("EmailChangeWorkflow start", "requestID", input.RequestID)

	// Lets the HTTP layer learn whether the OTP was really requested.
	otpRequest := newOTPRequestTracker(ctx)
	defer func() { otpRequest.settle(err) }()

	// -----------------------------------------------------------------------
	// Activity Configuration
	// -----------------------------------------------------------------------
	ctx = workflow.WithActivityOptions(
		ctx,
		workflow.ActivityOptions{

			StartToCloseTimeout: 30 * time.Second,

			RetryPolicy: &temporal.RetryPolicy{
				MaximumAttempts: 3,
				InitialInterval: 2 * time.Second,
			},
		},
	)

	// Point 5: mark FAILED on an unhandled failure before reaching COMPLETED.
	var completed bool

	defer func() {
		if err != nil && !completed {
			markRequestFailed(
				ctx,
				"EmailUpdateStatus",
				input.RequestID,
				input.InitiatedBy,
				input.Channel,
				err,
			)
		}

	}()

	// =======================================================================
	// STEP 1: Store Workflow State
	// =======================================================================
	wfInfo := workflow.GetInfo(ctx)
	err = workflow.ExecuteActivity(
		ctx,
		"StoreWorkflowState",
		activities.StoreWorkflowStateInput{
			RequestID:     input.RequestID,
			WorkflowID:    wfInfo.WorkflowExecution.ID,
			WorkflowRunID: wfInfo.WorkflowExecution.RunID,
		},
	).Get(ctx, nil)

	if err != nil {
		return fmt.Errorf(
			"StoreWorkflowState: %w",
			err,
		)
	}

	// =======================================================================
	// STEP 2: Load Email Change Request
	// =======================================================================
	// Fetch verification method, existing contacts and target OTP recipient.
	var detail activities.LoadEmailChangeRequestResult

	err = workflow.ExecuteActivity(
		ctx,
		"LoadEmailChangeRequest",
		activities.LoadEmailChangeRequestInput{
			RequestID:          input.RequestID,
			CustomerID:         input.CustomerID,
			VerificationMethod: input.VerificationMethod,
		},
	).Get(ctx, &detail)

	if err != nil {
		return fmt.Errorf(
			"LoadEmailChangeRequest: %w",
			err,
		)
	}

	// =======================================================================
	// STEP 3: Send OTP to Existing Contact
	// =======================================================================

	existingPurpose := ""
	existingDelivery := ""

	sendOTPInput := activities.SendOTPInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Channel:    input.Channel,
	}

	switch detail.VerificationMethod {
	case "MOBILE":
		existingPurpose = "EXISTING_MOBILE"
		existingDelivery = "SMS"
		sendOTPInput.MobileNumber = detail.OldMobileNumber

	case "EMAIL":
		existingPurpose = "EXISTING_EMAIL"
		existingDelivery = "EMAIL"
		sendOTPInput.EmailAddress = detail.OldEmailAddress

	default:
		return temporal.NewApplicationError(
			"Invalid verification method",
			"INVALID_VERIFICATION_METHOD",
		)

	}

	sendOTPInput.Purpose = existingPurpose
	sendOTPInput.DeliveryType = existingDelivery

	var otpResult activities.OTPRequestResult

	err = workflow.ExecuteActivity(
		ctx,
		"SendOTP",
		sendOTPInput,
	).Get(
		ctx,
		&otpResult,
	)

	if err != nil {
		return fmt.Errorf(
			"Send existing OTP: %w",
			err,
		)
	}
	otpRequest.sent()

	// =======================================================================
	// STEP 4: Verify Existing OTP
	// =======================================================================

	verifyExistingOTP :=
		func(
			uctx workflow.Context,
			p OTPSignalPayload,
		) error {
			var result activities.OTPVerifyResult
			activityCtx := workflow.WithActivityOptions(
				uctx,
				workflow.ActivityOptions{
					StartToCloseTimeout: 30 * time.Second,
					RetryPolicy: &temporal.RetryPolicy{
						MaximumAttempts: 3,
						InitialInterval: 2 * time.Second,
					},
				},
			)
			err :=
				workflow.ExecuteActivity(
					activityCtx,
					"VerifyOTP",
					activities.OTPVerifyInput{
						RequestID:      input.RequestID,
						OTPReferenceID: otpResult.OTPReferenceID,
						OTPSubmitted:   p.OTP,
						CustomerID:     input.CustomerID,
						Purpose:        existingPurpose,
					},
				).Get(
					activityCtx,
					&result,
				)

			if err != nil {
				return err
			}

			if !result.Verified {
				return fmt.Errorf(
					"invalid OTP: %s",
					result.FailReason,
				)
			}
			return nil
		}

	resendExistingOTP := func(uctx workflow.Context) (*activities.OTPRequestResult, error) {
		var result activities.OTPRequestResult
		activityCtx := workflow.WithActivityOptions(
			uctx,
			workflow.ActivityOptions{
				StartToCloseTimeout: 30 * time.Second,
				RetryPolicy: &temporal.RetryPolicy{
					MaximumAttempts: 3,
					InitialInterval: 2 * time.Second,
				},
			},
		)
		if err := workflow.ExecuteActivity(activityCtx, "SendOTP", sendOTPInput).Get(activityCtx, &result); err != nil {
			return nil, err
		}
		otpResult = result
		return &result, nil
	}

	switch waitAndVerifyOTPWithResend(
		ctx,
		verifyExistingOTP,
		resendExistingOTP,
	) {
	case otpLoopExpired:
		return fmt.Errorf(
			"existing OTP expired",
		)

	case otpLoopRejected:
		return fmt.Errorf(
			"existing OTP verification failed",
		)
	}

	// =======================================================================
	// STEP 5: Send OTP to New Email
	// =======================================================================

	var newOTPResult activities.OTPRequestResult

	newOTPInput := activities.SendOTPInput{
		RequestID:    input.RequestID,
		CustomerID:   input.CustomerID,
		Purpose:      "NEW_EMAIL",
		DeliveryType: "EMAIL",
		EmailAddress: &detail.NewEmailAddress,
		Channel:      input.Channel,
	}

	err = workflow.ExecuteActivity(
		ctx,
		"SendOTP",
		newOTPInput,
	).Get(
		ctx,
		&newOTPResult,
	)

	if err != nil {
		return fmt.Errorf(
			"send new email OTP: %w",
			err,
		)
	}

	// =======================================================================
	// STEP 6: Verify New Email OTP
	// =======================================================================
	// decidedBy is who submitted the confirming OTP (IMS user / customer id).
	var decidedBy string
	verifyNewEmailOTP :=
		func(
			uctx workflow.Context,
			p OTPSignalPayload,
		) error {
			var result activities.OTPVerifyResult
			activityCtx := workflow.WithActivityOptions(
				uctx,
				workflow.ActivityOptions{
					StartToCloseTimeout: 30 * time.Second,
					RetryPolicy: &temporal.RetryPolicy{
						MaximumAttempts: 3,
						InitialInterval: 2 * time.Second,
					},
				},
			)
			err :=
				workflow.ExecuteActivity(
					activityCtx,
					"VerifyOTP",
					activities.OTPVerifyInput{
						RequestID:      input.RequestID,
						OTPReferenceID: newOTPResult.OTPReferenceID,
						OTPSubmitted:   p.OTP,
						CustomerID:     input.CustomerID,
						Purpose:        "NEW_EMAIL",
					},
				).Get(
					activityCtx,
					&result,
				)

			if err != nil {
				return err
			}

			if !result.Verified {
				return fmt.Errorf(
					"invalid OTP: %s",
					result.FailReason,
				)
			}
			decidedBy = p.UpdatedBy
			return nil
		}

	resendNewEmailOTP := func(uctx workflow.Context) (*activities.OTPRequestResult, error) {
		var result activities.OTPRequestResult
		activityCtx := workflow.WithActivityOptions(
			uctx,
			workflow.ActivityOptions{
				StartToCloseTimeout: 30 * time.Second,
				RetryPolicy: &temporal.RetryPolicy{
					MaximumAttempts: 3,
					InitialInterval: 2 * time.Second,
				},
			},
		)
		if err := workflow.ExecuteActivity(activityCtx, "SendOTP", newOTPInput).Get(activityCtx, &result); err != nil {
			return nil, err
		}
		newOTPResult = result
		return &result, nil
	}

	switch waitAndVerifyOTPWithResend(
		ctx,
		verifyNewEmailOTP,
		resendNewEmailOTP,
	) {

	case otpLoopExpired:
		return fmt.Errorf(
			"new email OTP expired",
		)

	case otpLoopRejected:
		return fmt.Errorf(
			"new email OTP verification failed",
		)

	}

	// =======================================================================
	// STEP 7: UpdateEmailData
	// =======================================================================
	var updateResult activities.UpdateEmailDataResult
	if err := workflow.ExecuteActivity(ctx, "UpdateEmailData", activities.UpdateEmailDataInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		UpdatedBy:  fmt.Sprintf("%d", input.CustomerID),
	}).Get(ctx, &updateResult); err != nil {
		return fmt.Errorf("UpdateEmailData: %w", err)
	}

	// =======================================================================
	// STEP 8: Update Customer Contact
	// =======================================================================

	newEmail := ""

	if updateResult.NewEmail != nil {
		newEmail = *updateResult.NewEmail
	}

	if err := workflow.ExecuteActivity(
		ctx,
		"CustomerEmailUpdate",
		activities.UpdateCustomerEmailInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
			UpdatedBy:  fmt.Sprintf("%d", input.CustomerID),
			NewEmail:   newEmail,
		},
	).Get(ctx, nil); err != nil {

		return fmt.Errorf(
			"CustomerEmailUpdate: %w",
			err,
		)
	}

	// =======================================================================
	// STEP 9: Generate Receipt
	// =======================================================================
	_ = workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		RequestType:  "EMAIL_CHANGE",
	}).Get(ctx, nil)

	// =======================================================================
	// STEP 10: COMPLETED
	// =======================================================================
	if err := workflow.ExecuteActivity(ctx, "EmailUpdateStatus", activities.UpdateStatusInput{
		RequestID: input.RequestID,
		NewStatus: "COMPLETED",
		UpdatedBy: decidedByOr(decidedBy, fmt.Sprintf("%d", input.CustomerID)),
		Channel:   input.Channel,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
	}
	// Terminal COMPLETED reached — protect it from the FAILED handler.
	completed = true

	// =======================================================================
	// STEP 11: Success Notification
	// =======================================================================
	if err := workflow.ExecuteActivity(
		ctx,
		"SendEmailChangeSuccessNotification",
		activities.EmailChangeSuccessNotificationInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
		},
	).Get(ctx, nil); err != nil {
		logger.Warn(
			"Failed to send email change success notification",
			"requestID", input.RequestID,
			"error", err,
		)
	}

	// =======================================================================
	// STEP 11: Notify Policy Management
	// =======================================================================
	// Policy Management's customer-nfr-completed allow-list accepts only "email"
	// for EMAIL_CHANGE; with "contact_value" alone the change was filtered out
	// and never reached the policy record. contact_value is kept so the payload
	// shape matches MOBILE_CHANGE.
	payload := map[string]interface{}{}
	if updateResult.NewEmail != nil {
		payload["email"] = *updateResult.NewEmail
		payload["contact_value"] = *updateResult.NewEmail
	}

	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "EMAIL_CHANGE",
		Outcome:        "APPROVED",
		OutcomePayload: mustMarshalJSON(payload),
	}).Get(ctx, nil)

	completed = true
	logger.Info(
		"MobileChangeWorkflow Completed",
		"requestID",
		input.RequestID,
	)
	return nil
}
