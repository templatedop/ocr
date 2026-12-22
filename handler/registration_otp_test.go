package handler

import "testing"

func TestRegistrationOTPMessage(t *testing.T) {
	const masked = "XXXXXXX955"
	const mobileMsg = "OTP sent to your mobile no XXXXXXX955"
	const mailMsg = "OTP sent to your registered e-mail address"

	cases := []struct {
		name             string
		sms, mail, fixed bool
		wantMsg          string
		wantDeliverable  bool
	}{
		{"sms and mail delivered", true, true, false, mobileMsg, true},
		{"sms only", true, false, false, mobileMsg, true},
		{"mail only (sms failed)", false, true, false, mailMsg, true},
		{"nothing delivered", false, false, false, "", false},
		{"fixed otp, nothing delivered (test env)", false, false, true, mobileMsg, true},
		{"fixed otp, sms delivered", true, false, true, mobileMsg, true},
		{"fixed otp, mail only", false, true, true, mailMsg, true},
		{"fixed otp, both delivered", true, true, true, mobileMsg, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			msg, ok := registrationOTPMessage(c.sms, c.mail, c.fixed, masked)
			if msg != c.wantMsg || ok != c.wantDeliverable {
				t.Fatalf("got (%q, %v), want (%q, %v)", msg, ok, c.wantMsg, c.wantDeliverable)
			}
		})
	}
}
