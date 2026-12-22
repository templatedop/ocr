package handler

import "testing"

func lb(b bool) *bool { return &b }

func validVerifyReq() VerifyCustomerLeadOTPRequest {
	return VerifyCustomerLeadOTPRequest{
		RequestID:          "76974fb6-5bb2-4822-83b3-8cfb5e7d4ee7",
		OTP:                "123456",
		IsDefencePersonnel: lb(false),
		Gender:             "MALE",
		Name:               "Ravi Kumar",
		MobileNumber:       "9886557929",
		DOB:                "1990-05-14",
		Pincode:            "500081",
		IsRural:            lb(false),
	}
}

func TestVerifyCustomerLeadOTPRequestValidate(t *testing.T) {
	ok := validVerifyReq()
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	cases := map[string]func(*VerifyCustomerLeadOTPRequest){
		"bad request id":       func(r *VerifyCustomerLeadOTPRequest) { r.RequestID = "not-a-uuid" },
		"short otp":            func(r *VerifyCustomerLeadOTPRequest) { r.OTP = "12345" },
		"alpha otp":            func(r *VerifyCustomerLeadOTPRequest) { r.OTP = "12345a" },
		"missing defence flag": func(r *VerifyCustomerLeadOTPRequest) { r.IsDefencePersonnel = nil },
		"missing rural flag":   func(r *VerifyCustomerLeadOTPRequest) { r.IsRural = nil },
		"bad gender":           func(r *VerifyCustomerLeadOTPRequest) { r.Gender = "male" },
		"empty name":           func(r *VerifyCustomerLeadOTPRequest) { r.Name = "  " },
		"digits in name":       func(r *VerifyCustomerLeadOTPRequest) { r.Name = "R4vi" },
		"bad mobile":           func(r *VerifyCustomerLeadOTPRequest) { r.MobileNumber = "1234567890" },
		"bad pincode":          func(r *VerifyCustomerLeadOTPRequest) { r.Pincode = "012345" },
		"bad dob format":       func(r *VerifyCustomerLeadOTPRequest) { r.DOB = "14-05-1990" },
		"future dob":           func(r *VerifyCustomerLeadOTPRequest) { r.DOB = "2999-01-01" },
		"ancient dob":          func(r *VerifyCustomerLeadOTPRequest) { r.DOB = "1800-01-01" },
	}
	for name, mutate := range cases {
		r := validVerifyReq()
		mutate(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
}

func TestRequestCustomerLeadOTPRequestValidate(t *testing.T) {
	good := RequestCustomerLeadOTPRequest{MobileNumber: "9886557929"}
	if err := good.Validate(); err != nil {
		t.Fatalf("valid mobile rejected: %v", err)
	}
	for _, m := range []string{"", "98865", "5886557929", "98865579ab"} {
		bad := RequestCustomerLeadOTPRequest{MobileNumber: m}
		if err := bad.Validate(); err == nil {
			t.Errorf("mobile %q: expected error", m)
		}
	}
}

func TestMaskLeadMobile(t *testing.T) {
	if got := maskLeadMobile("9886557929"); got != "98XXXXXX29" {
		t.Errorf("got %q", got)
	}
	if got := maskLeadMobile("123"); got != "XXXXXXXXXX" {
		t.Errorf("got %q", got)
	}
}

func validCreateReq() CreateCustomerLeadRequest {
	return CreateCustomerLeadRequest{
		IsDefencePersonnel: lb(true),
		Gender:             "FEMALE",
		Name:               "Anita Rao",
		MobileNumber:       "9886557929",
		DOB:                "1990-05-14",
		Pincode:            "500081",
		IsRural:            lb(true),
	}
}

func TestCreateCustomerLeadRequestValidate(t *testing.T) {
	ok := validCreateReq()
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	cases := map[string]func(*CreateCustomerLeadRequest){
		"missing defence flag": func(r *CreateCustomerLeadRequest) { r.IsDefencePersonnel = nil },
		"missing rural flag":   func(r *CreateCustomerLeadRequest) { r.IsRural = nil },
		"bad gender":           func(r *CreateCustomerLeadRequest) { r.Gender = "male" },
		"empty name":           func(r *CreateCustomerLeadRequest) { r.Name = "  " },
		"digits in name":       func(r *CreateCustomerLeadRequest) { r.Name = "R4vi" },
		"bad mobile":           func(r *CreateCustomerLeadRequest) { r.MobileNumber = "1234567890" },
		"bad pincode":          func(r *CreateCustomerLeadRequest) { r.Pincode = "012345" },
		"bad dob format":       func(r *CreateCustomerLeadRequest) { r.DOB = "14-05-1990" },
		"future dob":           func(r *CreateCustomerLeadRequest) { r.DOB = "2999-01-01" },
	}
	for name, mutate := range cases {
		r := validCreateReq()
		mutate(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
}
