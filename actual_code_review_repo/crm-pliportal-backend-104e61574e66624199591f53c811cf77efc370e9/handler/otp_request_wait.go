package handler

import (
	"context"
	"strings"
	"time"

	"customer-service/workflows"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	"go.temporal.io/sdk/client"
)

// How long an "initiate" call waits for the workflow to report the outcome of
// the Aadhaar OTP request. A failing gateway answers in well under a second and
// the activity retries a few times, so a failure is normally known within
// seconds; the cap only matters when the gateway hangs. They are variables so
// tests can shorten them.
var (
	otpRequestWaitTimeout  = 25 * time.Second
	otpRequestPollInterval = 300 * time.Millisecond
	otpRequestQueryTimeout = 5 * time.Second
)

const (
	otpRequestFailedMessage = "Aadhaar OTP could not be sent. Please try again after some time."
	// contactOTPFailedMessage is for the SMS / e-mail OTP of mobile and e-mail change.
	contactOTPFailedMessage = "OTP could not be sent. Please try again after some time."
	otpRequestSkippedMsg    = "No OTP was sent because the request could not proceed."
	// otpPendingMessage is returned when the outcome is still unknown at the
	// deadline; it does not claim the OTP was sent.
	otpPendingMessage = "Your request has been created. The OTP is being sent to your Aadhaar-linked mobile number; if it does not arrive shortly, please try again."
)

// awaitAadhaarOTP polls the workflow started by an Aadhaar "initiate" call until
// it reports whether the OTP was really requested.
//
//   - sent == true:           the gateway issued the OTP.
//   - err != nil:             the OTP was definitely not sent; err is an API error
//     whose message is safe to show the customer (the cause is logged).
//   - sent == false, err nil: still unknown at the deadline (slow gateway); the
//     caller must not say the OTP was sent.
func awaitAadhaarOTP(ctx context.Context, tc client.Client, op, workflowID string) (bool, error) {
	return awaitOTPRequest(ctx, tc, op, workflowID, otpRequestFailedMessage)
}

// awaitContactOTP is awaitAadhaarOTP for the SMS / e-mail OTP sent by the
// mobile and e-mail change journeys; only the customer-facing failure text differs.
func awaitContactOTP(ctx context.Context, tc client.Client, op, workflowID string) (bool, error) {
	return awaitOTPRequest(ctx, tc, op, workflowID, contactOTPFailedMessage)
}

func awaitOTPRequest(ctx context.Context, tc client.Client, op, workflowID, failedMessage string) (bool, error) {
	waitCtx, cancel := context.WithTimeout(ctx, otpRequestWaitTimeout)
	defer cancel()

	var lastErr error
	for {
		state, err := queryOTPRequestState(waitCtx, tc, workflowID)
		if err == nil {
			switch state.Status {
			case workflows.OTPRequestSent:
				return true, nil
			case workflows.OTPRequestFailed:
				log.Error(ctx, "%s: OTP was not sent for workflow %s: %s", op, workflowID, state.Reason)
				return false, &apierrors.AppError{Code: 502, Message: failedMessage}
			case workflows.OTPRequestNotRequired:
				log.Warn(ctx, "%s: workflow %s finished without requesting an OTP", op, workflowID)
				return false, &apierrors.AppError{Code: 422, Message: otpRequestSkippedMsg}
			}
		} else {
			if isUnknownQueryType(err) {
				// The worker that owns this workflow predates the query (API
				// deployed before the worker). Waiting cannot help, so do not
				// hold the request for the full timeout.
				log.Warn(ctx, "%s: workflow %s does not support %s yet (worker not updated?): %v",
					op, workflowID, workflows.QueryOTPRequestState, err)
				return false, nil
			}
			lastErr = err
		}

		select {
		case <-waitCtx.Done():
			log.Warn(ctx, "%s: OTP outcome still unknown for workflow %s after %s (last query error: %v)",
				op, workflowID, otpRequestWaitTimeout, lastErr)
			return false, nil
		case <-time.After(otpRequestPollInterval):
		}
	}
}

func queryOTPRequestState(ctx context.Context, tc client.Client, workflowID string) (workflows.OTPRequestState, error) {
	qctx, cancel := context.WithTimeout(ctx, otpRequestQueryTimeout)
	defer cancel()

	var state workflows.OTPRequestState
	val, err := tc.QueryWorkflow(qctx, workflowID, "", workflows.QueryOTPRequestState)
	if err != nil {
		return state, err
	}
	if err := val.Get(&state); err != nil {
		return state, err
	}
	return state, nil
}

// isUnknownQueryType reports whether err says the workflow has no handler for
// the query, which is what a worker running older code answers.
func isUnknownQueryType(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "unknown querytype")
}
