package handler

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestFormatRupees(t *testing.T) {
	cases := map[float64]string{
		0:          "Rs. 0.00",
		5:          "Rs. 5.00",
		999.5:      "Rs. 999.50",
		1000:       "Rs. 1,000.00",
		123456.789: "Rs. 1,23,456.79",
		12345678:   "Rs. 1,23,45,678.00",
	}
	for in, want := range cases {
		if got := formatRupees(flexAmount(in)); got != want {
			t.Errorf("formatRupees(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestFlexAmount(t *testing.T) {
	var a PremiumReceiptAmounts
	if err := json.Unmarshal([]byte(`{"base":"1200.5","cgst":21.6,"rebate":null,"total":"1242.10"}`), &a); err != nil {
		t.Fatal(err)
	}
	if a.Base != 1200.5 || a.CGST != 21.6 || a.Rebate != 0 || a.Total != 1242.1 {
		t.Fatalf("got %+v", a)
	}
	if err := json.Unmarshal([]byte(`{"total":"abc"}`), &a); err == nil {
		t.Fatal("non-numeric amount accepted")
	}
}

func TestReceiptDates(t *testing.T) {
	if got := receiptMonthDate("2026-08-01"); got != "01 Aug 2026" {
		t.Errorf("month date = %q", got)
	}
	if got := receiptMonthDate(""); got != "-" {
		t.Errorf("empty month date = %q", got)
	}
	if got := receiptDateTime("2026-10-24T10:04:00Z", time.Time{}); got != "24 Oct 2026, 03:34 pm" {
		t.Errorf("date time = %q", got)
	}
}

func TestExistingCustomerSMSMatchesDLTTemplate(t *testing.T) {
	want := "Dear Ravi Kumar, based on the details provided, an existing Customer ID 1234 has been found. " +
		"Please use this Customer ID along with your Policy Number to complete registration on the PLI Customer Portal \u2013 INDIAPOST"
	if got := buildExistingCustomerSMS("Ravi  Kumar", 1234); got != want {
		t.Fatalf("got %q", got)
	}
	if got := buildExistingCustomerSMS("http://evil.example", 1); !strings.HasPrefix(got, "Dear Customer,") {
		t.Fatalf("unsafe name echoed: %q", got)
	}
}

func TestPremiumReceiptMessage(t *testing.T) {
	msg := buildPremiumReceiptMessage(PremiumReceiptInput{
		InsuredName: "Asha Rao", PolicyNumber: "PLI/123", ReceiptNumber: "R-9",
		CollectionType: "Renewal Premium", PaymentMethod: "Online (SBI ePay)",
		TransactionRef: "TXN1", BankRef: "<script>",
		FromMonth: "2026-08-01", ToMonth: "2026-10-01",
		Amounts: PremiumReceiptAmounts{Base: 1000, CGST: 9, SGST: 9, Rebate: 5, Total: 1013},
	}, time.Date(2026, 10, 24, 10, 0, 0, 0, time.UTC))
	for _, want := range []string{
		"Dear Asha Rao,",
		"premium payment of Rs. 1,013.00 for Postal Life Insurance policy PLI/123.",
		"Premium Period: 01 Aug 2026 to 01 Oct 2026",
		"Payment Mode: Online (SBI ePay)",
		"Bank / Gateway Reference: -",
		"  Rebate: - Rs. 5.00",
		"  Total Paid: Rs. 1,013.00",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "Advance Premium") {
		t.Error("zero amounts must be omitted")
	}
}

func TestSendPortalEmailRequest_Validate(t *testing.T) {
	ok := []SendPortalEmailRequest{
		{Template: "POLICY_ISSUED", ToMail: "a@b.in", PolicyNumber: "R-KA-1234"},
		{Template: "PREMIUM_RECEIPT", ToMail: "a@b.in", Receipt: &PremiumReceiptInput{PolicyNumber: "P1", ReceiptNumber: "R1", Amounts: PremiumReceiptAmounts{Total: 10}}},
	}
	for _, r := range ok {
		r := r
		if err := r.Validate(); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
	bad := []SendPortalEmailRequest{
		{Template: "FREE_TEXT", ToMail: "a@b.in"},
		{Template: "POLICY_ISSUED", ToMail: "a@b.in, c@d.in", PolicyNumber: "P1"},
		{Template: "POLICY_ISSUED", ToMail: "Name <a@b.in>", PolicyNumber: "P1"},
		{Template: "POLICY_ISSUED", ToMail: "a@b.in"},
		{Template: "POLICY_ISSUED", ToMail: "a@b.in", PolicyNumber: "P1", Attachment: &EmailAttachmentInput{}},
		{Template: "PREMIUM_RECEIPT", ToMail: "a@b.in"},
		{Template: "PREMIUM_RECEIPT", ToMail: "a@b.in", Receipt: &PremiumReceiptInput{PolicyNumber: "P1", ReceiptNumber: "R1"}},
	}
	for _, r := range bad {
		r := r
		if err := r.Validate(); err == nil {
			t.Errorf("%+v: expected a validation error", r)
		}
	}
}

func TestSendPortalSMSRequest_Validate(t *testing.T) {
	if err := (&SendPortalSMSRequest{MobileNumber: "9886557929", Template: "EXISTING_CUSTOMER_ID"}).Validate(); err != nil {
		t.Errorf("valid request rejected: %v", err)
	}
	for _, r := range []SendPortalSMSRequest{
		{MobileNumber: "1234567890", Template: "EXISTING_CUSTOMER_ID"},
		{MobileNumber: "9886557929", Template: "ANY_TEXT"},
	} {
		r := r
		if err := r.Validate(); err == nil {
			t.Errorf("%+v accepted", r)
		}
	}
}

func TestDecodePDFAttachment(t *testing.T) {
	pdf := base64.StdEncoding.EncodeToString([]byte("%PDF-1.4 test"))
	f, reason := decodePDFAttachment(&EmailAttachmentInput{Filename: "../receipt R1", Base64: pdf})
	if f == nil || f.Filename != "..receiptR1.pdf" || f.ContentType != "application/pdf" {
		t.Fatalf("got %+v %q", f, reason)
	}
	if f, _ := decodePDFAttachment(&EmailAttachmentInput{Base64: base64.StdEncoding.EncodeToString([]byte("<html>"))}); f != nil {
		t.Fatal("non-PDF accepted")
	}
	big := base64.StdEncoding.EncodeToString(append([]byte("%PDF-"), make([]byte, ntfMaxAttachmentBytes)...))
	if f, _ := decodePDFAttachment(&EmailAttachmentInput{Base64: big}); f != nil {
		t.Fatal("oversized PDF accepted")
	}
}
