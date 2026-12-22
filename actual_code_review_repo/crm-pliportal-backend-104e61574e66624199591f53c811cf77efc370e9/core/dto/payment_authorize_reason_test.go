package dto

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAuthorizeSummaryReasonHidesURLs(t *testing.T) {
	cases := map[string]string{
		`beimscollections authorize call failed: Post "https://imstest.cept.gov.in/x": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`: "timed out",
		`Post "https://x": dial tcp: lookup imstest: no such host`:                                                                                           "unreachable",
		`beimscollections authorize returned status=403 response={}`:                                                                                           "refused",
	}
	for lastErr, want := range cases {
		raw, _ := json.Marshal(StoredAuthorize{Attempts: 3, LastError: lastErr})
		got := BuildAuthorizeSummary(raw, false)
		if got == nil || !strings.Contains(got.Reason, want) {
			t.Fatalf("%q: reason=%+v want contains %q", lastErr, got, want)
		}
		if strings.Contains(got.Reason, "http") || strings.Contains(got.Reason, "cept.gov.in") {
			t.Fatalf("reason leaks a URL: %q", got.Reason)
		}
	}
	raw, _ := json.Marshal(StoredAuthorize{Success: true, Attempts: 1})
	if got := BuildAuthorizeSummary(raw, true); got.Reason != "" {
		t.Fatalf("reason set on success: %q", got.Reason)
	}
}
