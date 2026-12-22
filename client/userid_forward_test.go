package client

import (
	"context"
	"net/http"
	"testing"

	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

func TestForwardUserID(t *testing.T) {
	newReq := func(ctx context.Context) *http.Request {
		r, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://internal.test/x", nil)
		return r
	}
	hdr := string(constants.RequestUserIDContextKey)

	ctx := context.WithValue(context.Background(), constants.RequestUserIDContextKey, "EMP123")
	r := newReq(ctx)
	forwardUserID(r.Context(), r)
	if got := r.Header.Get(hdr); got != "EMP123" {
		t.Fatalf("header = %q, want EMP123", got)
	}

	r = newReq(context.Background())
	forwardUserID(r.Context(), r)
	if got := r.Header.Get(hdr); got != "" {
		t.Fatalf("header = %q, want empty when ctx has no user id", got)
	}

	// A plain string key must not match the typed context key.
	r = newReq(context.WithValue(context.Background(), "x-user-id", "nope")) //nolint:staticcheck
	forwardUserID(r.Context(), r)
	if got := r.Header.Get(hdr); got != "" {
		t.Fatalf("header = %q, want empty for untyped key", got)
	}
}
