package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

const officeDetailsOKBody = `{"success":true,"data":{"office_id":31530041,"office_name":"Lucknow GPO Division","ho_id":31000000}}`

// officeServer records the identity headers of the last request it served.
func officeServer(t *testing.T, gotAuth, gotUserID *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*gotAuth = r.Header.Get("Authorization")
		*gotUserID = r.Header.Get(string(constants.RequestUserIDContextKey))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(officeDetailsOKBody))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func callerCtx(auth, userID string) context.Context {
	ctx := context.Background()
	if auth != "" {
		h := http.Header{}
		h.Set("Authorization", auth)
		ctx = context.WithValue(ctx, requestHeadersCtxKey, h)
	}
	if userID != "" {
		ctx = context.WithValue(ctx, constants.RequestUserIDContextKey, userID)
	}
	return ctx
}

func TestFetchHOOfficeID_ForwardsCallerIdentity(t *testing.T) {
	var auth, uid string
	srv := officeServer(t, &auth, &uid)

	id, err := fetchHOOfficeIDWithClient(callerCtx("Bearer abc", "42"), srv.Client(), srv.URL, "/offices2/get-office-details", 31530041)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != 31000000 {
		t.Fatalf("ho id = %d, want 31000000", id)
	}
	if auth != "Bearer abc" {
		t.Errorf("Authorization = %q, want %q", auth, "Bearer abc")
	}
	if uid != "42" {
		t.Errorf("user id header = %q, want %q", uid, "42")
	}
}

func TestFetchOfficeName_ForwardsCallerIdentity(t *testing.T) {
	var auth, uid string
	srv := officeServer(t, &auth, &uid)

	name, err := fetchOfficeNameWithClient(callerCtx("Bearer abc", "42"), srv.Client(), srv.URL, "/offices2/get-office-details", 31530041)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "Lucknow GPO Division" {
		t.Fatalf("office name = %q", name)
	}
	if auth != "Bearer abc" || uid != "42" {
		t.Errorf("identity not forwarded: Authorization=%q user id=%q", auth, uid)
	}
}

// With no inbound headers on the context (Temporal activity, background job)
// the call stays anonymous, as before this change.
func TestFetchHOOfficeID_NoCallerIdentity_StaysAnonymous(t *testing.T) {
	var auth, uid string
	srv := officeServer(t, &auth, &uid)

	if _, err := fetchHOOfficeIDWithClient(context.Background(), srv.Client(), srv.URL, "/offices2/get-office-details", 31530041); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if auth != "" || uid != "" {
		t.Errorf("expected no identity headers, got Authorization=%q user id=%q", auth, uid)
	}
}
