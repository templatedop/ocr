package workflows

import (
	"errors"
	"testing"
)

func TestOTPRequestTrackerSettle(t *testing.T) {
	pending := func() *otpRequestTracker {
		return &otpRequestTracker{state: OTPRequestState{Status: OTPRequestPending}}
	}

	tr := pending()
	tr.settle(errors.New("boom"))
	if tr.state.Status != OTPRequestFailed || tr.state.Reason != "boom" {
		t.Fatalf("workflow error while pending must be FAILED, got %+v", tr.state)
	}

	tr = pending()
	tr.settle(nil)
	if tr.state.Status != OTPRequestNotRequired {
		t.Fatalf("workflow ending without an OTP must be NOT_REQUIRED, got %+v", tr.state)
	}

	tr = pending()
	tr.sent()
	tr.settle(errors.New("later failure"))
	if tr.state.Status != OTPRequestSent {
		t.Fatalf("a later failure must not overwrite SENT, got %+v", tr.state)
	}
}
