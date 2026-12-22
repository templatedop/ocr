package dto

import "strings"

// NormalizeFinalStatus maps the final_status PMTGW sends onto the three values
// payment_transaction.final_status accepts (CHECK in migration 032): SUCCESS,
// FAILED, PENDING. It returns "" when the value is not a final answer.
//
// PMTGW does not send the values its integration document lists. Seen in
// production (payment_gateway_api_log, 2026-10-26 to 2026-11-11):
//
//	SUCCESS  -> SUCCESS
//	FAIL     -> FAILED   ("Transaction Failed")
//	ABORT    -> FAILED   ("Transaction Aborted": the customer cancelled)
//	NA, null -> ""       (still in progress: "Transaction In Progress", "Transaction Booked")
//
// Writing FAIL / ABORT / NA as received violates the CHECK, so the row stayed
// PENDING for ever. An unknown value is treated as not final rather than
// guessed: a wrong SUCCESS books a collection, a wrong FAILED loses a payment.
func NormalizeFinalStatus(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "SUCCESS":
		return "SUCCESS"
	case "FAIL", "FAILED", "FAILURE", "ABORT", "ABORTED":
		return "FAILED"
	case "PENDING":
		return "PENDING"
	default:
		return ""
	}
}
