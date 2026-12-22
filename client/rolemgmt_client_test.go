package client

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCreatePLICustomerUserSendsMobileNumber(t *testing.T) {
	var got map[string]string
	c := NewRoleMgmtClient("https://example.invalid/create-pli-customer-user", 2*time.Second)
	c.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Fatalf("decode request body: %v", err)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"success":true,"message":"ok","data":"User Created/Enabled Successfully"}`)),
			}, nil
		}),
	}

	want := CreatePLICustomerUserRequest{
		UserID:       "422594",
		UserName:     "user12345",
		UserEmail:    "user21262@example.com",
		Realm:        "pli-customer",
		MobileNumber: "8978539999",
	}

	if _, err := c.CreatePLICustomerUser(context.Background(), want); err != nil {
		t.Fatalf("CreatePLICustomerUser returned error: %v", err)
	}

	if got["user_id"] != want.UserID ||
		got["user_name"] != want.UserName ||
		got["user_email"] != want.UserEmail ||
		got["realm"] != want.Realm ||
		got["mobile_number"] != want.MobileNumber {
		t.Fatalf("sent payload = %+v, want %+v", got, want)
	}
}
