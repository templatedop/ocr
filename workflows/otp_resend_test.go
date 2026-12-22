package workflows

import (
	"context"
	"fmt"
	"testing"
	"time"

	"customer-service/activities"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	workflow "go.temporal.io/sdk/workflow"
)

func TestWaitFor2FAConfirmation_ResendOTP(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()

	testWf := func(ctx workflow.Context, cfg TFAConfig) (bool, error) {
		return WaitFor2FAConfirmation(ctx, cfg)
	}
	env.RegisterWorkflow(testWf)

	var sentOTPs []string
	env.RegisterActivityWithOptions(func(ctx context.Context, in activities.Send2FAOTPInput) error {
		return nil
	}, activity.RegisterOptions{Name: "Send2FAOTP"})
	env.OnActivity("Send2FAOTP", mock.Anything, mock.Anything).Return(func(ctx context.Context, in activities.Send2FAOTPInput) error {
		sentOTPs = append(sentOTPs, in.OTP)
		return nil
	})

	var cooldownErr, maxLimitErr, oldOTPErr, resendErr error
	var resendRes *activities.OTPRequestResult
	var confirmAccepted bool

	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(UpdateResendOTP, "resend-cooldown", &testsuite.TestUpdateCallback{
			OnAccept: func() {},
			OnReject: func(err error) { cooldownErr = err },
			OnComplete: func(res interface{}, err error) {
				if err != nil {
					cooldownErr = err
				}
			},
		})
	}, 5*time.Second)

	for i := 1; i <= 3; i++ {
		idx := i
		delay := time.Duration(idx) * 35 * time.Second
		env.RegisterDelayedCallback(func() {
			env.UpdateWorkflow(UpdateResendOTP, fmt.Sprintf("resend-%d", idx), &testsuite.TestUpdateCallback{
				OnAccept: func() {},
				OnReject: func(err error) { resendErr = err },
				OnComplete: func(res interface{}, err error) {
					if err != nil {
						resendErr = err
						return
					}
					if r, ok := res.(*activities.OTPRequestResult); ok {
						resendRes = r
					}
				},
			})
		}, delay)
	}

	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(UpdateResendOTP, "resend-over-limit", &testsuite.TestUpdateCallback{
			OnAccept: func() {},
			OnReject: func(err error) { maxLimitErr = err },
			OnComplete: func(res interface{}, err error) {
				if err != nil {
					maxLimitErr = err
				}
			},
		})
	}, 145*time.Second)

	env.RegisterDelayedCallback(func() {
		require.Len(t, sentOTPs, 4)
		env.UpdateWorkflow(UpdateConfirmChange, "confirm-old", &testsuite.TestUpdateCallback{
			OnAccept: func() {},
			OnReject: func(err error) { oldOTPErr = err },
			OnComplete: func(res interface{}, err error) {
				if err != nil {
					oldOTPErr = err
				}
			},
		}, ConfirmChangePayload{TwoFactorOTP: sentOTPs[0], UpdatedBy: "cust-1"})
	}, 150*time.Second)

	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(UpdateConfirmChange, "confirm-new", &testsuite.TestUpdateCallback{
			OnAccept: func() {},
			OnReject: func(err error) { require.NoError(t, err) },
			OnComplete: func(res interface{}, err error) {
				require.NoError(t, err)
				confirmAccepted, _ = res.(bool)
			},
		}, ConfirmChangePayload{TwoFactorOTP: sentOTPs[len(sentOTPs)-1], UpdatedBy: "cust-1"})
	}, 155*time.Second)

	env.ExecuteWorkflow(testWf, TFAConfig{
		RequestID:      "req-2fa-resend",
		CustomerID:     1001,
		Mode:           TFAModeSingle,
		PrimaryChannel: "EMAIL",
		TicketNumber:   "NFS-TEST-001",
		Timeout:        5 * time.Minute,
	})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var confirmed bool
	require.NoError(t, env.GetWorkflowResult(&confirmed))
	require.True(t, confirmed)
	require.True(t, confirmAccepted)
	require.NoError(t, resendErr)
	require.NotNil(t, resendRes)
	require.Equal(t, "req-2fa-resend", resendRes.OTPReferenceID)
	require.Error(t, cooldownErr)
	require.Contains(t, cooldownErr.Error(), "Please wait")
	require.Error(t, maxLimitErr)
	require.Contains(t, maxLimitErr.Error(), "Maximum OTP generation limit")
	require.Error(t, oldOTPErr)
	require.Contains(t, oldOTPErr.Error(), "invalid 2FA OTP")
}

func TestWaitAndVerifyAadhaarOTPWithResend(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()

	var verifiedTxn string
	testWf := func(ctx workflow.Context, input activities.AadhaarOTPRequestInput) (string, error) {
		actCtx := workflow.WithActivityOptions(ctx, defaultActivityOptions)
		var otpResult activities.AadhaarOTPRequestResult
		if err := workflow.ExecuteActivity(actCtx, "RequestAadhaarOTP", input).Get(ctx, &otpResult); err != nil {
			return "", err
		}

		res := waitAndVerifyAadhaarOTPWithResend(ctx, &otpResult, "RequestAadhaarOTP", input, func(uctx workflow.Context, p OTPSignalPayload) error {
			verifiedTxn = otpResult.OTPReferenceID
			return nil
		})
		return fmt.Sprintf("%d:%s", res, otpResult.OTPReferenceID), nil
	}
	env.RegisterWorkflow(testWf)

	callCount := 0
	env.RegisterActivityWithOptions(func(ctx context.Context, in activities.AadhaarOTPRequestInput) (*activities.AadhaarOTPRequestResult, error) {
		return nil, nil
	}, activity.RegisterOptions{Name: "RequestAadhaarOTP"})
	env.OnActivity("RequestAadhaarOTP", mock.Anything, mock.Anything).Return(func(ctx context.Context, in activities.AadhaarOTPRequestInput) (*activities.AadhaarOTPRequestResult, error) {
		callCount++
		return &activities.AadhaarOTPRequestResult{
			OTPReferenceID: fmt.Sprintf("txn-%d", callCount),
			UID:            "uid-1",
			ExpiresAt:      time.Now().Add(15 * time.Minute),
		}, nil
	})

	var cooldownErr, resendErr, submitErr error
	var resendRes *activities.OTPRequestResult

	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(UpdateResendOTP, "aadhaar-cooldown", &testsuite.TestUpdateCallback{
			OnAccept: func() {},
			OnReject: func(err error) { cooldownErr = err },
			OnComplete: func(res interface{}, err error) {
				if err != nil {
					cooldownErr = err
				}
			},
		})
	}, 5*time.Second)

	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(UpdateResendOTP, "aadhaar-resend", &testsuite.TestUpdateCallback{
			OnAccept: func() {},
			OnReject: func(err error) { resendErr = err },
			OnComplete: func(res interface{}, err error) {
				if err != nil {
					resendErr = err
					return
				}
				if r, ok := res.(*activities.OTPRequestResult); ok {
					resendRes = r
				}
			},
		})
	}, 35*time.Second)

	env.RegisterDelayedCallback(func() {
		env.UpdateWorkflow(UpdateSubmitOTP, "aadhaar-submit", &testsuite.TestUpdateCallback{
			OnAccept: func() {},
			OnReject: func(err error) { submitErr = err },
			OnComplete: func(res interface{}, err error) {
				if err != nil {
					submitErr = err
				}
			},
		}, OTPSignalPayload{OTP: "123456"})
	}, 40*time.Second)

	env.ExecuteWorkflow(testWf, activities.AadhaarOTPRequestInput{
		RequestID:  "req-aadhaar-resend",
		CustomerID: 1001,
		Channel:    "MOBILE",
	})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var out string
	require.NoError(t, env.GetWorkflowResult(&out))
	require.Equal(t, fmt.Sprintf("%d:txn-2", otpLoopVerified), out)
	require.Equal(t, "txn-2", verifiedTxn)
	require.NoError(t, resendErr)
	require.NotNil(t, resendRes)
	require.Equal(t, "txn-2", resendRes.OTPReferenceID)
	require.Error(t, cooldownErr)
	require.Contains(t, cooldownErr.Error(), "Please wait")
	require.NoError(t, submitErr)
}
