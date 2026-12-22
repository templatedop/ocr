package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

// API Security SOP 3.6: AuthorizeItems must not call out without x-user-id.
func TestAuthorizeItemsRefusesWithoutUserID(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called = true }))
	defer srv.Close()

	c := NewCollectionsClient(srv.URL, time.Second)
	if _, err := c.AuthorizeItems(context.Background(), []map[string]any{{"created_by": "U1"}}, "k"); err == nil {
		t.Fatal("want an error when x-user-id is not in the context")
	}
	if called {
		t.Fatal("no request may be sent without x-user-id")
	}
}

func TestAuthorizeItemsSendsUserID(t *testing.T) {
	var gotUID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUID = r.Header.Get(string(constants.RequestUserIDContextKey))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status_code":200,"success":true}`))
	}))
	defer srv.Close()

	c := NewCollectionsClient(srv.URL, time.Second)
	ctx := context.WithValue(context.Background(), constants.RequestUserIDContextKey, "U1")
	_, _ = c.AuthorizeItems(ctx, []map[string]any{{"created_by": "U1"}}, "k")
	if gotUID != "U1" {
		t.Fatalf("x-user-id=%q", gotUID)
	}
}
