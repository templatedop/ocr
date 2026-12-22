package handler

import "fmt"

// registrationOTPMessage decides what POST /customer/verify tells the customer
// after the SMS and e-mail were attempted.
//
//   - deliverable == false: nothing reached the customer, so the API must fail
//     instead of telling them to wait for an OTP.
//   - fixedOTP: test/training environments hand out a fixed OTP and often have
//     no SMS/mail gateway, so they stay deliverable even if nothing was sent.
func registrationOTPMessage(smsSent, mailSent, fixedOTP bool, maskedMobile string) (msg string, deliverable bool) {
	switch {
	case smsSent:
		return fmt.Sprintf("OTP sent to your mobile no %s", maskedMobile), true
	case mailSent:
		// The SMS failed but the e-mail went through: say where it really went.
		return "OTP sent to your registered e-mail address", true
	case fixedOTP:
		return fmt.Sprintf("OTP sent to your mobile no %s", maskedMobile), true
	default:
		return "", false
	}
}
