package workflows

import "go.temporal.io/sdk/workflow"

// QueryOTPRequestState is the workflow query the HTTP layer polls, right after
// starting an Aadhaar-OTP journey, to learn whether the OTP was really
// requested.
//
// Starting a workflow only means it was accepted. The OTP itself is requested
// by an activity that runs afterwards and can fail (UIDAI/gateway error, vault
// lookup failure, ...). Without this query the API answered "OTP sent" as soon
// as the workflow started, so a user could be told to wait for an OTP that was
// never issued.
//
// A query adds no history events, so registering it needs no workflow.GetVersion
// and is safe for executions that were started before it existed.
const QueryOTPRequestState = "get_otp_request_state"

// OTPRequestStatus is the outcome of the "request Aadhaar OTP" step.
type OTPRequestStatus string

const (
	// OTPRequestPending: the OTP has not been requested yet (or is retrying).
	OTPRequestPending OTPRequestStatus = "PENDING"
	// OTPRequestSent: the gateway accepted the request and issued an OTP.
	OTPRequestSent OTPRequestStatus = "SENT"
	// OTPRequestFailed: the OTP could not be requested and the workflow gave up.
	OTPRequestFailed OTPRequestStatus = "FAILED"
	// OTPRequestNotRequired: the workflow finished without needing an OTP
	// (for example the request was rejected at the eligibility check).
	OTPRequestNotRequired OTPRequestStatus = "NOT_REQUIRED"
)

// OTPRequestState is the payload returned by QueryOTPRequestState. Reason is for
// server-side logging only; the API does not show it to the customer.
type OTPRequestState struct {
	Status OTPRequestStatus `json:"status"`
	Reason string           `json:"reason,omitempty"`
}

// otpRequestTracker records the OTP-request outcome for the query handler.
type otpRequestTracker struct {
	state OTPRequestState
}

// newOTPRequestTracker registers the query handler. Call it at the top of an
// Aadhaar workflow, before the first activity.
func newOTPRequestTracker(ctx workflow.Context) *otpRequestTracker {
	t := &otpRequestTracker{state: OTPRequestState{Status: OTPRequestPending}}
	// Registration only fails for a reserved/duplicate name; the journey works
	// without the query, so it must not fail the workflow.
	_ = workflow.SetQueryHandler(ctx, QueryOTPRequestState, func() (OTPRequestState, error) {
		return t.state, nil
	})
	return t
}

// sent records that the OTP was issued.
func (t *otpRequestTracker) sent() {
	t.state = OTPRequestState{Status: OTPRequestSent}
}

// settle is deferred in the workflow with the workflow's named error result. If
// the workflow ends while the OTP is still pending, it records why, so the HTTP
// layer never waits on a workflow that has already finished.
func (t *otpRequestTracker) settle(err error) {
	if t.state.Status != OTPRequestPending {
		return
	}
	if err != nil {
		t.state = OTPRequestState{Status: OTPRequestFailed, Reason: err.Error()}
		return
	}
	t.state = OTPRequestState{Status: OTPRequestNotRequired}
}
