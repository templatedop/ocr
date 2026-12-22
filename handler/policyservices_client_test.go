package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"
)

func TestBuildCalculateBonusURL(t *testing.T) {
	tests := []struct {
		name         string
		baseURL      string
		policyNumber string
		want         string
		wantErr      bool
	}{
		{
			name:         "base without version appends v1",
			baseURL:      "https://dev.cept.gov.in/beimspolicyservices",
			policyNumber: "140000743",
			want:         "https://dev.cept.gov.in/beimspolicyservices/v1/calculate-bonus?policy_number=140000743",
		},
		{
			name:         "base with v1 and trailing slash",
			baseURL:      "https://dev.cept.gov.in/beimspolicyservices/v1/",
			policyNumber: " 140000743 ",
			want:         "https://dev.cept.gov.in/beimspolicyservices/v1/calculate-bonus?policy_number=140000743",
		},
		{
			name:         "policy number with slashes is query-escaped",
			baseURL:      "https://dev.cept.gov.in/beimspolicyservices/v1",
			policyNumber: "PLI/GJ/1001",
			want:         "https://dev.cept.gov.in/beimspolicyservices/v1/calculate-bonus?policy_number=PLI%2FGJ%2F1001",
		},
		{
			name:         "empty base URL returns error",
			baseURL:      "   ",
			policyNumber: "140000743",
			wantErr:      true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildCalculateBonusURL(tc.baseURL, tc.policyNumber)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil (url=%q)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("buildCalculateBonusURL() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFetchPolicyServicesBonusDetails_Success(t *testing.T) {
	var gotMethod, gotPath, gotPolicyParam, gotAccept, gotUserID string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotPolicyParam = r.URL.Query().Get("policy_number")
		gotAccept = r.Header.Get("Accept")
		gotUserID = r.Header.Get(string(constants.RequestUserIDContextKey))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"status_code": 200,
			"success": true,
			"message": "Bonus calculated successfully",
			"data": {
				"policy_number": "140000743",
				"product_code": "1001",
				"policy_code": "EAP",
				"sum_assured": 500000,
				"inception_date": "2001-12-01T00:00:00Z",
				"maturity_date": "2026-12-01T00:00:00Z",
				"paid_to_date": "2026-12-01T00:00:00Z",
				"is_paid_up": false,
				"accrued_bonus": 758000,
				"terminal_bonus": 1000,
				"total_bonus": 759000,
				"bonus_amount_for_each_year": {
					"2001": {
						"bonus_amount_for_year": 38500,
						"bonus_rate_per_sum_assured": 77,
						"sum_assured": 1000
					}
				}
			}
		}`))
	}))
	defer srv.Close()

	ctx := context.WithValue(context.Background(), constants.RequestUserIDContextKey, "100000001")
	data, err := fetchPolicyServicesBonusDetails(ctx, policyServicesHTTPClient(5*time.Second), srv.URL+"/beimspolicyservices", "140000743")
	if err != nil {
		t.Fatalf("fetchPolicyServicesBonusDetails() unexpected error: %v", err)
	}

	if gotMethod != http.MethodGet {
		t.Fatalf("method = %s, want GET", gotMethod)
	}
	if gotPath != "/beimspolicyservices/v1/calculate-bonus" {
		t.Fatalf("path = %s, want /beimspolicyservices/v1/calculate-bonus", gotPath)
	}
	if gotPolicyParam != "140000743" {
		t.Fatalf("policy_number query = %q, want 140000743", gotPolicyParam)
	}
	if gotAccept != "application/json" {
		t.Fatalf("Accept header = %q, want application/json", gotAccept)
	}
	if gotUserID != "100000001" {
		t.Fatalf("x-user-id header = %q, want 100000001", gotUserID)
	}
	if data.PolicyNumber != "140000743" || data.AccruedBonus != 758000 || data.TerminalBonus != 1000 || data.TotalBonus != 759000 {
		t.Fatalf("unexpected decoded data: %+v", data)
	}
}

func TestFetchPolicyServicesBonusDetails_Errors(t *testing.T) {
	t.Run("http 500", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		if _, err := fetchPolicyServicesBonusDetails(context.Background(), srv.Client(), srv.URL, "140000743"); err == nil {
			t.Fatal("expected error on HTTP 500")
		}
	})

	t.Run("success false", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"status_code": 200, "success": false, "message": "not eligible"}`))
		}))
		defer srv.Close()

		if _, err := fetchPolicyServicesBonusDetails(context.Background(), srv.Client(), srv.URL, "140000743"); err == nil {
			t.Fatal("expected error when success=false")
		}
	})

	t.Run("empty policy number", func(t *testing.T) {
		if _, err := fetchPolicyServicesBonusDetails(context.Background(), http.DefaultClient, "https://example.com", "  "); err == nil {
			t.Fatal("expected error on empty policy_number")
		}
	})
}

func TestFetchPolicyServicesBonusConcurrently_DeduplicatesAndIsolatesErrors(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		pn := r.URL.Query().Get("policy_number")
		if pn == "BAD" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"status_code": 200, "success": true, "message": "ok", "data": {"policy_number": "` + pn + `", "total_bonus": 12345}}`))
	}))
	defer srv.Close()

	results := fetchPolicyServicesBonusConcurrently(context.Background(), srv.Client(), srv.URL, []string{"140000743", " 140000743 ", "", "BAD"})
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("HTTP calls = %d, want 2 (deduplicated)", got)
	}
	if results["140000743"].Err != nil || results["140000743"].Data == nil || results["140000743"].Data.TotalBonus != 12345 {
		t.Fatalf("unexpected result for 140000743: %+v", results["140000743"])
	}
	if results["BAD"].Err == nil || results["BAD"].Data != nil {
		t.Fatalf("expected error for BAD policy: %+v", results["BAD"])
	}
}
