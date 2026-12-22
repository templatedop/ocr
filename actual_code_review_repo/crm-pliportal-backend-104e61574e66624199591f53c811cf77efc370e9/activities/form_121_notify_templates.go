// Package activities — Form 121 / UIN issued notification templates.
//
// The SMS text below is the DLT-registrable template for TemplateForm121UINIssued
// (core/constants/sms.go). Once the template ID is issued, the registered DLT
// text and form121UINSMSFormat MUST stay byte-identical (apart from {#var#} ↔ %s),
// or the gateway rejects the message. DLT caps each variable at 30 characters:
// the 26-character UIN fits; the declarant name is truncated to 30 by
// buildForm121UINSMS.
//
// DLT template text (register verbatim, 5 variables):
//
//	Dear {#var#}, your Form 121 declaration (SR No. {#var#}) for FY {#var#} has
//	been approved. Your UIN is {#var#}, valid till {#var#}. Please retain it for
//	your tax records. - INDIAPOST
//
// One template serves both policyholders and agents — the body does not name
// the role, so a single DLT registration covers both (decision recorded in
// docs/UIN_Generation.md "Notification").
package activities

import (
	"fmt"
	"html"
	"strings"
)

// form121UINSMSFormat — see the DLT text in the package comment above.
const form121UINSMSFormat = "Dear %s, your Form 121 declaration (SR No. %s) for FY %s has been approved. Your UIN is %s, valid till %s. Please retain it for your tax records. - INDIAPOST"

// form121UINSMSNameMax is the DLT per-variable cap applied to the name.
const form121UINSMSNameMax = 30

// form121UINEmailSubject is the subject line of the UIN-issued email.
const form121UINEmailSubject = "PLI Form 121 — Unique Identification Number (UIN) issued"

// form121UINEmailFormat is the HTML email body. Arguments, in order:
//
//	1 name, 2 role line, 3 ticket number, 4 declarant type label, 5 masked PAN,
//	6 FY label, 7 TAN, 8 UIN, 9 valid from, 10 valid till, 11 issued on
const form121UINEmailFormat = `<html>
<body style="font-family:Arial,Helvetica,sans-serif;font-size:14px;color:#222;">
<p>Dear <b>%s</b>,</p>

<p>%s</p>

<p>Your Form 121 declaration has been approved and a Unique Identification Number
(UIN) has been allotted to it. Please retain this UIN for your tax records.</p>

<table cellpadding="6" cellspacing="0" border="0" style="border-collapse:collapse;border:1px solid #ccc;">
  <tr><td style="border:1px solid #ccc;"><b>Service Request No.</b></td><td style="border:1px solid #ccc;">%s</td></tr>
  <tr><td style="border:1px solid #ccc;"><b>Declarant</b></td><td style="border:1px solid #ccc;">%s</td></tr>
  <tr><td style="border:1px solid #ccc;"><b>PAN</b></td><td style="border:1px solid #ccc;">%s</td></tr>
  <tr><td style="border:1px solid #ccc;"><b>Financial Year</b></td><td style="border:1px solid #ccc;">%s</td></tr>
  <tr><td style="border:1px solid #ccc;"><b>Deductor TAN</b></td><td style="border:1px solid #ccc;">%s</td></tr>
  <tr><td style="border:1px solid #ccc;background:#f5f5f5;"><b>UIN</b></td><td style="border:1px solid #ccc;background:#f5f5f5;font-size:16px;letter-spacing:1px;"><b>%s</b></td></tr>
  <tr><td style="border:1px solid #ccc;"><b>Valid From</b></td><td style="border:1px solid #ccc;">%s</td></tr>
  <tr><td style="border:1px solid #ccc;"><b>Valid Till</b></td><td style="border:1px solid #ccc;">%s</td></tr>
  <tr><td style="border:1px solid #ccc;"><b>Issued On</b></td><td style="border:1px solid #ccc;">%s</td></tr>
</table>

<p>The UIN identifies this declaration in the TDS statement filed by the
deductor (Department of Posts). You may be asked to quote it in any
correspondence regarding tax deducted on your PLI/RPLI payouts for this
financial year.</p>

<p>If you did not submit this declaration, please contact your nearest post
office immediately.</p>

<br>
Regards,<br>
Postal Life Insurance<br>
Department of Posts, Government of India
</body>
</html>`

// buildForm121UINSMS renders the SMS, enforcing the DLT name cap.
func buildForm121UINSMS(name, ticket, fyLabel, uin, validTill string) string {
	n := strings.TrimSpace(name)
	if len(n) > form121UINSMSNameMax {
		n = strings.TrimSpace(n[:form121UINSMSNameMax])
	}
	return fmt.Sprintf(form121UINSMSFormat, n, ticket, fyLabel, uin, validTill)
}

// buildForm121UINEmail renders the HTML email. All caller-supplied values are
// HTML-escaped; the role line is a fixed string chosen by declarant type.
func buildForm121UINEmail(
	name, ticket, declarantLabel, maskedPAN, fyLabel, tan, uin, validFrom, validTill, issuedOn string,
	declarantType string,
) string {
	roleLine := "This is to confirm the Form 121 declaration submitted against your Postal Life Insurance / Rural Postal Life Insurance policy."
	switch strings.ToUpper(declarantType) {
	case "AGENT":
		roleLine = "This is to confirm the Form 121 declaration submitted in respect of your commission as a PLI/RPLI agent."
	case "EMPLOYEE":
		roleLine = "This is to confirm the Form 121 declaration submitted by you as an employee of the Department of Posts."
	}
	e := html.EscapeString
	return fmt.Sprintf(form121UINEmailFormat,
		e(name), roleLine, e(ticket), e(declarantLabel), e(maskedPAN),
		e(fyLabel), e(tan), e(uin), e(validFrom), e(validTill), e(issuedOn),
	)
}

// formatTaxYearLabel turns the stored "202627" into "2026-27" for messages.
// Falls back to the raw value if it is not the expected shape.
func formatTaxYearLabel(taxYear string) string {
	if len(taxYear) != 6 {
		return taxYear
	}
	return taxYear[:4] + "-" + taxYear[4:]
}

// maskPANForNotification shows only the last four characters of a PAN.
func maskPANForNotification(pan string) string {
	p := strings.TrimSpace(pan)
	if len(p) <= 4 {
		return p
	}
	return strings.Repeat("X", len(p)-4) + p[len(p)-4:]
}
