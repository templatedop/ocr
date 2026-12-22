package handler

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"customer-service/workflows"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

type otpWaitValue struct{ state workflows.OTPRequestState }

func (v otpWaitValue) HasValue() bool { return true }
func (v otpWaitValue) Get(p interface{}) error {
	*(p.(*workflows.OTPRequestState)) = v.state
	return nil
}

// otpWaitFakeClient answers QueryWorkflow from a script; the last step repeats.
type otpWaitFakeClient struct {
	client.Client
	calls int32
	steps []func() (converter.EncodedValue, error)
}

func (f *otpWaitFakeClient) QueryWorkflow(_ context.Context, _, _, _ string, _ ...interface{}) (converter.EncodedValue, error) {
	i := int(atomic.AddInt32(&f.calls, 1)) - 1
	if i >= len(f.steps) {
		i = len(f.steps) - 1
	}
	return f.steps[i]()
}

func otpWaitStatus(s workflows.OTPRequestStatus) func() (converter.EncodedValue, error) {
	return func() (converter.EncodedValue, error) {
		return otpWaitValue{workflows.OTPRequestState{Status: s, Reason: "gateway said no"}}, nil
	}
}

func otpWaitQueryError(msg string) func() (converter.EncodedValue, error) {
	return func() (converter.EncodedValue, error) { return nil, errors.New(msg) }
}

func shortenOTPWait(t *testing.T) {
	t.Helper()
	oldPoll, oldWait, oldQuery := otpRequestPollInterval, otpRequestWaitTimeout, otpRequestQueryTimeout
	otpRequestPollInterval = time.Millisecond
	otpRequestWaitTimeout = 200 * time.Millisecond
	otpRequestQueryTimeout = 50 * time.Millisecond
	t.Cleanup(func() {
		otpRequestPollInterval, otpRequestWaitTimeout, otpRequestQueryTimeout = oldPoll, oldWait, oldQuery
	})
}

func TestAwaitAadhaarOTP_SentAfterPending(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){
		otpWaitStatus(workflows.OTPRequestPending),
		otpWaitStatus(workflows.OTPRequestPending),
		otpWaitStatus(workflows.OTPRequestSent),
	}}
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	if !sent || err != nil || atomic.LoadInt32(&f.calls) != 3 {
		t.Fatalf("sent=%v err=%v calls=%d", sent, err, f.calls)
	}
}

func TestAwaitAadhaarOTP_FailedIsAnErrorWithoutInternals(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){otpWaitStatus(workflows.OTPRequestFailed)}}
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	ae, ok := err.(*apierrors.AppError)
	if sent || !ok || ae.Code != 502 || ae.Message != otpRequestFailedMessage {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestAwaitAadhaarOTP_NotRequired(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){otpWaitStatus(workflows.OTPRequestNotRequired)}}
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	ae, ok := err.(*apierrors.AppError)
	if sent || !ok || ae.Code != 422 {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestAwaitAadhaarOTP_StillPendingAtDeadlineIsNotReportedSent(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){otpWaitStatus(workflows.OTPRequestPending)}}
	start := time.Now()
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	if sent || err != nil {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("did not stop at the deadline")
	}
}

func TestAwaitAadhaarOTP_TransientQueryErrorsThenSent(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){
		otpWaitQueryError("workflow task not ready"),
		otpWaitQueryError("workflow task not ready"),
		otpWaitStatus(workflows.OTPRequestSent),
	}}
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	if !sent || err != nil {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestAwaitAadhaarOTP_PersistentQueryErrorIsUnknownNotSent(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){otpWaitQueryError("workflow not found")}}
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	if sent || err != nil {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestAwaitAadhaarOTP_UnknownQueryTypeReturnsImmediately(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){
		otpWaitQueryError("unknown queryType get_otp_request_state. KnownQueryTypes=[__stack_trace]"),
	}}
	start := time.Now()
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	if sent || err != nil {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
	if atomic.LoadInt32(&f.calls) != 1 || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("must not keep polling: calls=%d after %s", f.calls, time.Since(start))
	}
}

func TestAwaitContactOTP_FailedUsesGenericMessage(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){otpWaitStatus(workflows.OTPRequestFailed)}}
	sent, err := awaitContactOTP(context.Background(), f, "op", "wf")
	ae, ok := err.(*apierrors.AppError)
	if sent || !ok || ae.Code != 502 || ae.Message != contactOTPFailedMessage {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestAwaitAadhaarOTP_SentOnFirstPoll(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){otpWaitStatus(workflows.OTPRequestSent)}}
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	if !sent || err != nil || atomic.LoadInt32(&f.calls) != 1 {
		t.Fatalf("sent=%v err=%v calls=%d", sent, err, f.calls)
	}
}

func TestAwaitAadhaarOTP_FailedAfterPending(t *testing.T) {
	shortenOTPWait(t)
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){
		otpWaitStatus(workflows.OTPRequestPending),
		otpWaitStatus(workflows.OTPRequestFailed),
	}}
	sent, err := awaitAadhaarOTP(context.Background(), f, "op", "wf")
	if ae, ok := err.(*apierrors.AppError); sent || !ok || ae.Code != 502 {
		t.Fatalf("sent=%v err=%v", sent, err)
	}
}

func TestAwaitAadhaarOTP_CallerCancelStopsWaiting(t *testing.T) {
	shortenOTPWait(t)
	otpRequestWaitTimeout = 5 * time.Second
	f := &otpWaitFakeClient{steps: []func() (converter.EncodedValue, error){otpWaitStatus(workflows.OTPRequestPending)}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	sent, err := awaitAadhaarOTP(ctx, f, "op", "wf")
	if sent || err != nil || time.Since(start) > time.Second {
		t.Fatalf("sent=%v err=%v after %s", sent, err, time.Since(start))
	}
}
