package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

func TestAssignmentUserID(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		wantErr          bool
	}{
		{"number", `{"request_meta":{"created_by":1234567890}}`, "1234567890", false},
		{"quoted number", `{"request_meta":{"created_by":"42"}}`, "42", false},
		{"missing", `{"request_meta":{}}`, "", true},
		{"zero", `{"request_meta":{"created_by":0}}`, "", true},
		{"not json", `nope`, "", true},
	} {
		got, err := assignmentUserID([]byte(tc.body))
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Fatalf("%s: got %q err=%v, want %q wantErr=%v", tc.name, got, err, tc.want, tc.wantErr)
		}
	}
}

// The header must equal request_meta.created_by even though the context has none.
func TestSubmitAssignmentSendsUserID(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get(string(constants.RequestUserIDContextKey))
		_, _ = w.Write([]byte(`{"status_code":200,"success":true}`))
	}))
	defer srv.Close()

	c := NewPolicyMgmtClient(srv.URL, time.Second)
	_, _ = c.SubmitAssignment(context.Background(), []byte(`{"request_meta":{"created_by":777}}`))
	if got != "777" {
		t.Fatalf("x-user-id = %q, want 777", got)
	}
}

func TestSubmitAssignmentRefusesWithoutUserID(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true }))
	defer srv.Close()

	c := NewPolicyMgmtClient(srv.URL, time.Second)
	if _, err := c.SubmitAssignment(context.Background(), []byte(`{"request_meta":{}}`)); err == nil || called {
		t.Fatalf("want an error and no request, err=%v called=%v", err, called)
	}
}

func TestSubmitBillingChangeSendsUserID(t *testing.T) {
	for _, ct := range []string{BillingChangeTypeMethod, BillingChangeTypeFrequency} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.Header.Get(string(constants.RequestUserIDContextKey))
			_, _ = w.Write([]byte(`{"status_code":200,"success":true}`))
		}))
		c := NewPolicyMgmtClient(srv.URL, time.Second)
		_, _ = c.SubmitBillingChange(context.Background(), ct, []byte(`{"policy_number":"P1","created_by":555}`))
		srv.Close()
		if got != "555" {
			t.Fatalf("%s: x-user-id = %q, want 555", ct, got)
		}
	}
}

func TestSubmitBillingChangeRefusesWithoutCreatedBy(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true }))
	defer srv.Close()
	c := NewPolicyMgmtClient(srv.URL, time.Second)
	if _, err := c.SubmitBillingChange(context.Background(), BillingChangeTypeMethod, []byte(`{"policy_number":"P1"}`)); err == nil || called {
		t.Fatalf("want an error and no request, err=%v called=%v", err, called)
	}
}
