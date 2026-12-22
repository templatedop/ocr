package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Wire-format field lengths from SRGD Table 6 + Table 7. Exceeding any of these
// is rejected before the request is built: SBI truncates silently in some
// fields, and a truncated debtor account number produces a mandate registered
// against the wrong account.
const (
	EnachMaxRefNoLen        = 50
	EnachMaxDebtorNameLen   = 40
	EnachMaxDebtorAccNoLen  = 35
	EnachIFSCLen            = 11
	EnachMaxEmailLen        = 40
	EnachMobileLen          = 10
	EnachMaxPolicyNumberLen = 50
)

var (
	// ifscRe is the RBI IFSC format: 4 letters, '0', then 6 alphanumerics.
	// Mirrored by a CHECK constraint in migration 038.
	ifscRe = regexp.MustCompile(`^[A-Z]{4}0[A-Z0-9]{6}$`)

	// mobileRe is a 10-digit Indian mobile number.
	mobileRe = regexp.MustCompile(`^[0-9]{10}$`)

	// emailRe is deliberately permissive — the mandate is rejected by the bank
	// on a bad address, and over-strict local validation is the more common
	// production failure. Length is the constraint that actually matters here.
	emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

	// debtorAccRe allows digits and uppercase letters — some banks issue
	// alphanumeric account numbers, so digits-only would be wrong.
	debtorAccRe = regexp.MustCompile(`^[0-9A-Z]+$`)
)

// SBIIFSCPrefix identifies an ON-US (State Bank of India) debtor account.
const SBIIFSCPrefix = "SBIN"

// NormaliseIFSC upper-cases and trims an IFSC for storage and comparison.
func NormaliseIFSC(ifsc string) string {
	return strings.ToUpper(strings.TrimSpace(ifsc))
}

// ValidateIFSC checks the RBI IFSC format, returning the normalised value.
func ValidateIFSC(ifsc string) (string, error) {
	n := NormaliseIFSC(ifsc)
	if n == "" {
		return "", fmt.Errorf("IFSC is required")
	}
	if len(n) != EnachIFSCLen {
		return "", fmt.Errorf("IFSC must be exactly %d characters", EnachIFSCLen)
	}
	if !ifscRe.MatchString(n) {
		return "", fmt.Errorf("IFSC %q is not in the expected format (4 letters, 0, then 6 alphanumerics)", n)
	}
	return n, nil
}

// DeriveOnUsOffUs classifies a mandate by debtor bank.
//
// ON-US (SBI debtor) is authenticated and settled entirely inside SBI. OFF-US
// is routed through NPCI ONMAGS to the destination bank, which is why an OFF-US
// mandate can legitimately sit at PENDING after the browser returns — see the
// Aadhaar flow doc, step 15, and plan §4.6. Nothing about the request we build
// changes; this classification exists so the reconciler and the UI can set
// expectations correctly.
func DeriveOnUsOffUs(ifsc string) string {
	if strings.HasPrefix(NormaliseIFSC(ifsc), SBIIFSCPrefix) {
		return EnachOnUs
	}
	return EnachOffUs
}

// EnachMandateInput is the validated, normalised set of customer-supplied
// mandate values. Produced by ValidateMandateInput and consumed by the request
// builder — nothing unvalidated should reach the wire format.
type EnachMandateInput struct {
	CustomerID     int64
	PolicyNumber   string
	AmountType     string
	SeqTp          string
	Frqcy          string
	FirstColltnDt  time.Time
	FnlColltnDt    *time.Time
	ColltnAmt      *float64
	MaxAmt         *float64
	DebtorName     string
	DebtorAccNo    string
	DebtorBankIFSC string
	DebtorBankName string
	AccountType    string
	CustomerEmail  string
	CustomerMobile string
}

// ValidateMandateInput mirrors the client-side rules in plan §7.4 server-side.
// Client validation is a convenience; this is the enforcement point.
//
// minFirstCollectionDays is the NPCI presentment lead time — the minimum gap
// between today and FrstColltnDt. It is config-driven because the exact figure
// is still open with SBI (plan §11 open question 7); pass 0 to skip the check.
func ValidateMandateInput(in EnachMandateInput, minFirstCollectionDays int, now time.Time) (EnachMandateInput, error) {
	out := in

	if in.CustomerID <= 0 {
		return out, fmt.Errorf("customer_id is required")
	}

	// ─── bank account ───────────────────────────────────────────────────
	ifsc, err := ValidateIFSC(in.DebtorBankIFSC)
	if err != nil {
		return out, err
	}
	out.DebtorBankIFSC = ifsc

	acc := strings.ToUpper(strings.TrimSpace(in.DebtorAccNo))
	switch {
	case acc == "":
		return out, fmt.Errorf("debtor account number is required")
	case len(acc) > EnachMaxDebtorAccNoLen:
		return out, fmt.Errorf("debtor account number must be at most %d characters", EnachMaxDebtorAccNoLen)
	case !debtorAccRe.MatchString(acc):
		return out, fmt.Errorf("debtor account number must contain only digits and uppercase letters")
	}
	out.DebtorAccNo = acc

	name := strings.TrimSpace(in.DebtorName)
	if name == "" {
		return out, fmt.Errorf("debtor name is required")
	}
	if len(name) > EnachMaxDebtorNameLen {
		return out, fmt.Errorf("debtor name must be at most %d characters", EnachMaxDebtorNameLen)
	}
	out.DebtorName = name

	switch in.AccountType {
	case EnachAccountTypeSavings, EnachAccountTypeCurrent:
	default:
		return out, fmt.Errorf("account_type must be %s or %s", EnachAccountTypeSavings, EnachAccountTypeCurrent)
	}

	// ─── contact (both mandatory per Table 7) ───────────────────────────
	email := strings.TrimSpace(in.CustomerEmail)
	if email == "" {
		return out, fmt.Errorf("customer email is required by the mandate contract")
	}
	if len(email) > EnachMaxEmailLen {
		return out, fmt.Errorf("customer email must be at most %d characters", EnachMaxEmailLen)
	}
	if !emailRe.MatchString(email) {
		return out, fmt.Errorf("customer email %q is not a valid address", email)
	}
	out.CustomerEmail = email

	mobile := strings.TrimSpace(in.CustomerMobile)
	if !mobileRe.MatchString(mobile) {
		return out, fmt.Errorf("customer mobile must be exactly %d digits", EnachMobileLen)
	}
	out.CustomerMobile = mobile

	// ─── mandate terms ──────────────────────────────────────────────────
	switch in.SeqTp {
	case "":
		out.SeqTp = EnachSeqTypeRecurring
	case EnachSeqTypeRecurring, EnachSeqTypeOneOff:
	default:
		return out, fmt.Errorf("seq_tp must be %s or %s", EnachSeqTypeRecurring, EnachSeqTypeOneOff)
	}

	if out.SeqTp == EnachSeqTypeRecurring {
		if in.Frqcy == "" {
			return out, fmt.Errorf("frequency is mandatory for a recurring (%s) mandate", EnachSeqTypeRecurring)
		}
		if !IsValidEnachFrequency(in.Frqcy) {
			return out, fmt.Errorf("frequency %q is not one of the NPCI codes (ADHO INDA DAIL WEEK MNTH QURT MIAN YEAR BIMN)", in.Frqcy)
		}
	}

	switch in.AmountType {
	case EnachAmountTypeFixed:
		if in.ColltnAmt == nil || *in.ColltnAmt <= 0 {
			return out, fmt.Errorf("colltn_amt is required and must be positive when amount_type is %s", EnachAmountTypeFixed)
		}
		if in.MaxAmt != nil {
			// Not an error at the bank, but accepting both invites a
			// mismatch between what the customer agreed to and what NPCI
			// stored. Reject it here rather than silently dropping one.
			return out, fmt.Errorf("max_amt must not be supplied when amount_type is %s", EnachAmountTypeFixed)
		}
	case EnachAmountTypeMaximum:
		if in.MaxAmt == nil || *in.MaxAmt <= 0 {
			return out, fmt.Errorf("max_amt is required and must be positive when amount_type is %s", EnachAmountTypeMaximum)
		}
		if in.ColltnAmt != nil {
			return out, fmt.Errorf("colltn_amt must not be supplied when amount_type is %s", EnachAmountTypeMaximum)
		}
	default:
		return out, fmt.Errorf("amount_type must be %s (fixed) or %s (maximum)", EnachAmountTypeFixed, EnachAmountTypeMaximum)
	}

	// ─── dates ──────────────────────────────────────────────────────────
	if in.FirstColltnDt.IsZero() {
		return out, fmt.Errorf("first collection date is required")
	}
	today := truncateToDay(now)
	first := truncateToDay(in.FirstColltnDt)
	if first.Before(today) {
		return out, fmt.Errorf("first collection date cannot be in the past")
	}
	if minFirstCollectionDays > 0 {
		earliest := today.AddDate(0, 0, minFirstCollectionDays)
		if first.Before(earliest) {
			return out, fmt.Errorf("first collection date must be at least %d day(s) from today (NPCI presentment lead time)", minFirstCollectionDays)
		}
	}
	out.FirstColltnDt = first

	if in.FnlColltnDt != nil {
		final := truncateToDay(*in.FnlColltnDt)
		if final.Before(first) {
			return out, fmt.Errorf("final collection date cannot be before the first collection date")
		}
		out.FnlColltnDt = &final
	}

	if len(strings.TrimSpace(in.PolicyNumber)) > EnachMaxPolicyNumberLen {
		return out, fmt.Errorf("policy_number must be at most %d characters", EnachMaxPolicyNumberLen)
	}
	out.PolicyNumber = strings.TrimSpace(in.PolicyNumber)

	return out, nil
}

// truncateToDay strips the time component, keeping the location, so date
// comparisons are not thrown off by a timestamp arriving mid-day.
func truncateToDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// ─── wire formatting ────────────────────────────────────────────────────────

// istOffsetSeconds is +05:30. A fixed zone is used rather than
// time.LoadLocation("Asia/Kolkata") so the wire format cannot depend on the
// container's tzdata being present.
const istOffsetSeconds = 5*3600 + 30*60

// enachIST is the zone used to serialise collection dates.
var enachIST = time.FixedZone("IST", istOffsetSeconds)

// FormatEnachDate renders a collection date in the SRGD's 16-character ISO
// form with the offset appended — 2026-09-01+05:30 (Table 6, FrstColltnDt /
// FnlColltnDt).
//
// The date is re-anchored to IST first: a date parsed as UTC must not shift a
// day when the offset is written.
func FormatEnachDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, enachIST)
	return d.Format("2006-01-02-07:00")
}

// FormatEnachAmount renders a rupee amount with exactly 2 decimals, as the
// ColltnAmt / MaxAmt fields require.
func FormatEnachAmount(v float64) string {
	return fmt.Sprintf("%.2f", v)
}
