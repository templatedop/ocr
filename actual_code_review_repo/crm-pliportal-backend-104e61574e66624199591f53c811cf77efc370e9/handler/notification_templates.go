package handler

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// Server-side message templates for the portal notification wrappers
// (handler/notification_proxy.go).
//
// The wording is a straight port of the frontend builders that used to call
// the gateways directly (src/lib/guest-precheck-constants.js,
// src/lib/mail-gateway-constants.js), so customers receive the same text.
//
// DECISION: the text is rendered HERE, never accepted from the caller. These
// routes are reachable without a customer session; taking a free-form
// subject / message / recipient would turn the DOP SMS sender ID and mail
// gateway into an open relay. Caller-supplied values are restricted to the
// template variables and are sanitised below.
// ─────────────────────────────────────────────────────────────────────────────

var (
	// A display name: letters, spaces and . ' - only. Anything else falls back
	// to "Customer" rather than being echoed into a mail.
	ntfNameRe = regexp.MustCompile(`^[\p{L}][\p{L} .'\-]{0,99}$`)
	// Policy / receipt numbers.
	ntfNumberRe = regexp.MustCompile(`^[A-Za-z0-9/_\-]{1,40}$`)
	// Short descriptive receipt fields (collection type, payment mode, refs).
	ntfRefRe  = regexp.MustCompile(`^[\p{L}\p{N} ._/()&,\-]{1,80}$`)
	ntfDateRe = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})`)
)

// istZone is fixed (+05:30, no DST) so rendering never depends on the host's
// tzdata.
var istZone = time.FixedZone("IST", 5*3600+1800)

func ntfDisplayName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if !ntfNameRe.MatchString(name) {
		return "Customer"
	}
	return name
}

func ntfRef(v string) string {
	v = strings.Join(strings.Fields(v), " ")
	if !ntfRefRe.MatchString(v) {
		return "-"
	}
	return v
}

// ─── SMS: existing customer notice (DLT template TemplateCustomerAlreadyExists)

// buildExistingCustomerSMS reproduces the registered DLT template exactly; the
// en dash before INDIAPOST is part of it.
func buildExistingCustomerSMS(name string, customerID int64) string {
	return fmt.Sprintf("Dear %s, based on the details provided, an existing Customer ID %d has been found. "+
		"Please use this Customer ID along with your Policy Number to complete registration on the PLI Customer Portal – INDIAPOST",
		ntfDisplayName(name), customerID)
}

// ─── E-mail: policy issued ───────────────────────────────────────────────────

func buildPolicyIssuedSubject(policyNumber string) string {
	return fmt.Sprintf("Postal Life Insurance PLI policy %s Issued", policyNumber)
}

func buildPolicyIssuedMessage(proposerName, policyNumber string) string {
	return strings.Join([]string{
		fmt.Sprintf("Dear %s,", ntfDisplayName(proposerName)),
		"",
		"Congratulations! Your Postal Life Insurance proposal has been processed " +
			"successfully and your policy has been issued.",
		"",
		"This policy has been issued provisionally and is subject to scrutiny.",
		"",
		fmt.Sprintf("Policy Number: %s", policyNumber),
		"",
		"Please keep this number safe for all future correspondence and premium " +
			"payments. You can view your policy details at anytime by " +
			"logging in to the PLI Customer Portal.",
		"",
		"Thank you for choosing Postal Life Insurance.",
		"",
		"Warm regards,",
		"Postal Life Insurance",
	}, "\n")
}

// ─── E-mail: premium receipt ─────────────────────────────────────────────────

// flexAmount accepts a JSON number, a numeric string, or null.
type flexAmount float64

func (f *flexAmount) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" || s == `""` {
		*f = 0
		return nil
	}
	if unq, err := strconv.Unquote(s); err == nil {
		s = strings.TrimSpace(unq)
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("invalid amount %s", string(b))
	}
	*f = flexAmount(v)
	return nil
}

var _ json.Unmarshaler = (*flexAmount)(nil)

// PremiumReceiptAmounts mirrors the portal's Premium Receipt `amounts`.
type PremiumReceiptAmounts struct {
	Base    flexAmount `json:"base"`
	Advance flexAmount `json:"advance"`
	Renewal flexAmount `json:"renewal"`
	Arrears flexAmount `json:"arrears"`
	LateFee flexAmount `json:"late_fee"`
	CGST    flexAmount `json:"cgst"`
	SGST    flexAmount `json:"sgst"`
	Rebate  flexAmount `json:"rebate"`
	Total   flexAmount `json:"total"`
}

// PremiumReceiptInput carries the template variables of the receipt e-mail.
type PremiumReceiptInput struct {
	InsuredName     string                `json:"insured_name"`
	PolicyNumber    string                `json:"policy_number"`
	ReceiptNumber   string                `json:"receipt_number"`
	TransactionDate string                `json:"transaction_date"`
	CollectionType  string                `json:"collection_type"`
	FromMonth       string                `json:"from_month"`
	ToMonth         string                `json:"to_month"`
	PaymentMethod   string                `json:"payment_method"`
	TransactionRef  string                `json:"transaction_ref"`
	BankRef         string                `json:"bank_ref"`
	Amounts         PremiumReceiptAmounts `json:"amounts"`
}

// formatRupees renders "Rs. 1,23,456.00" (Indian digit grouping).
func formatRupees(v flexAmount) string {
	f := float64(v)
	neg := f < 0
	s := strconv.FormatFloat(math.Abs(f), 'f', 2, 64)
	intPart, frac := s[:len(s)-3], s[len(s)-2:]

	var grouped string
	if len(intPart) <= 3 {
		grouped = intPart
	} else {
		head, tail := intPart[:len(intPart)-3], intPart[len(intPart)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		grouped = strings.Join(parts, ",") + "," + tail
	}
	if neg {
		grouped = "-" + grouped
	}
	return "Rs. " + grouped + "." + frac
}

// receiptMonthDate: "2026-08-01" -> "01 Aug 2026"; anything else as a
// sanitised reference, "-" when empty.
func receiptMonthDate(v string) string {
	m := ntfDateRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return ntfRef(v)
	}
	y, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	d, _ := strconv.Atoi(m[3])
	t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != mo || t.Day() != d {
		return ntfRef(v)
	}
	return t.Format("02 Jan 2006")
}

// receiptDateTime renders the transaction time in IST; an unparseable or
// empty value means "now" (as the portal did).
func receiptDateTime(v string, now time.Time) string {
	v = strings.TrimSpace(v)
	t := now
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, v); err == nil {
			t = parsed
			break
		}
	}
	return t.In(istZone).Format("02 Jan 2006, 03:04 pm")
}

func buildPremiumReceiptSubject(policyNumber, receiptNumber string) string {
	return fmt.Sprintf("Postal Life Insurance - premium received for policy %s (Receipt %s)", policyNumber, receiptNumber)
}

func buildPremiumReceiptMessage(r PremiumReceiptInput, now time.Time) string {
	a := r.Amounts
	var lines []string
	for _, item := range []struct {
		label string
		v     flexAmount
	}{
		{"Premium", a.Base},
		{"Advance Premium", a.Advance},
		{"Renewal Amount", a.Renewal},
		{"Arrears", a.Arrears},
		{"Late Fee", a.LateFee},
		{"CGST", a.CGST},
		{"SGST", a.SGST},
	} {
		if item.v > 0 {
			lines = append(lines, fmt.Sprintf("  %s: %s", item.label, formatRupees(item.v)))
		}
	}
	if a.Rebate > 0 {
		lines = append(lines, fmt.Sprintf("  Rebate: - %s", formatRupees(a.Rebate)))
	}

	out := []string{
		fmt.Sprintf("Dear %s,", ntfDisplayName(r.InsuredName)),
		"",
		fmt.Sprintf("We have received your premium payment of %s for Postal Life Insurance policy %s.",
			formatRupees(a.Total), r.PolicyNumber),
		"",
		fmt.Sprintf("Receipt Number: %s", r.ReceiptNumber),
		fmt.Sprintf("Receipt Date: %s", receiptDateTime(r.TransactionDate, now)),
		fmt.Sprintf("Policy Number: %s", r.PolicyNumber),
		fmt.Sprintf("Collection Type: %s", ntfRef(r.CollectionType)),
		fmt.Sprintf("Premium Period: %s to %s", receiptMonthDate(r.FromMonth), receiptMonthDate(r.ToMonth)),
		fmt.Sprintf("Payment Mode: %s", ntfRef(r.PaymentMethod)),
		fmt.Sprintf("Transaction Reference: %s", ntfRef(r.TransactionRef)),
		fmt.Sprintf("Bank / Gateway Reference: %s", ntfRef(r.BankRef)),
		"",
		"Amount:",
	}
	out = append(out, lines...)
	out = append(out,
		fmt.Sprintf("  Total Paid: %s", formatRupees(a.Total)),
		"",
		"Please keep this receipt number for future reference.",
		"",
		"This is a system-generated e-mail. Please do not reply.",
		"",
		"Warm regards,",
		"Postal Life Insurance",
	)
	return strings.Join(out, "\n")
}
