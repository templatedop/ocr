package handler

import (
	"errors"
	"testing"

	apiclient "customer-service/client"
)

func TestOfficesLimitedDetailsRequest_Validate(t *testing.T) {
	ok := []OfficesLimitedDetailsRequest{
		{Pincode: "110001"},
		{Pincode: "560001", OfficeType: "all"},
		{Pincode: "560001", OfficeType: "BO", Limit: 50},
	}
	for _, r := range ok {
		r := r
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: unexpected error %v", r, err)
		}
	}
	bad := []OfficesLimitedDetailsRequest{
		{},
		{Pincode: "11001"},
		{Pincode: "011001"},
		{Pincode: "11000A"},
		{Pincode: "110001", OfficeType: "all;drop"},
	}
	for _, r := range bad {
		r := r
		if err := r.Validate(); err == nil {
			t.Errorf("%+v: expected a validation error", r)
		}
	}
}

func TestPincodeHOAndUrbanRuralRequest_Validate(t *testing.T) {
	if err := (&PincodeHORequest{Pincode: "400001"}).Validate(); err != nil {
		t.Errorf("valid pincode rejected: %v", err)
	}
	if err := (&PincodeHORequest{Pincode: "4000"}).Validate(); err == nil {
		t.Error("short pincode accepted")
	}
	if err := (&OfficeUrbanRuralRequest{OfficeID: 21410001}).Validate(); err != nil {
		t.Errorf("valid office-id rejected: %v", err)
	}
	if err := (&OfficeUrbanRuralRequest{OfficeID: 0}).Validate(); err == nil {
		t.Error("office-id 0 accepted")
	}
}

func TestCDDOBankMasterRequest_Validate(t *testing.T) {
	for _, code := range []string{"SBIN0000691", "sbin0000691", " HDFC0001234 ", "IPOS0000DOP"} {
		if err := (&CDDOBankMasterRequest{IFSCCode: code}).Validate(); err != nil {
			t.Errorf("%q: unexpected error %v", code, err)
		}
	}
	for _, code := range []string{"", "SBIN000069", "SBIN1000691", "SBIN0000691X", "SB1N0000691"} {
		if err := (&CDDOBankMasterRequest{IFSCCode: code}).Validate(); err == nil {
			t.Errorf("%q: expected a validation error", code)
		}
	}
}

func TestUpstreamAppError(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantMsg  string
	}{
		{"unavailable", &apiclient.UpstreamError{Unavailable: true}, 503, "svc is unavailable — please retry"},
		{"not found keeps upstream message", &apiclient.UpstreamError{HTTPStatus: 404, Message: "IFSC not found"}, 404, "IFSC not found"},
		{"not found default message", &apiclient.UpstreamError{HTTPStatus: 404}, 404, "no matching record found"},
		{"bad request", &apiclient.UpstreamError{HTTPStatus: 400, Message: "bad pincode"}, 400, "bad pincode"},
		{"upstream 500", &apiclient.UpstreamError{HTTPStatus: 500, Message: "db down at 10.0.0.1"}, 502, "svc returned an unusable response"},
		{"upstream 401", &apiclient.UpstreamError{HTTPStatus: 401}, 502, "svc returned an unusable response"},
		{"foreign error", errors.New("boom"), 502, "svc returned an unusable response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := upstreamAppError("svc", tc.err)
			if int(got.Code) != tc.wantCode || got.Message != tc.wantMsg {
				t.Fatalf("got %d %q, want %d %q", got.Code, got.Message, tc.wantCode, tc.wantMsg)
			}
		})
	}
}
