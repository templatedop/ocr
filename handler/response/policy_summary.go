package response

import (
	"fmt"
	"strings"
	"time"

	"customer-service/core/port"
)

// ─────────────────────────────────────────────────────────────────────────────
// "Get My Policies" aggregator response.
//
// One flattened row per policy carrying the customer-facing fields plus the
// server-computed premium arrears. Premium-due is money math and is therefore
// computed here (server-side) against live paid_to_date, never trusting any
// client/session snapshot.
// ─────────────────────────────────────────────────────────────────────────────

// MyPolicyItem is a single flattened policy row.
type MyPolicyItem struct {
	CustomerID       int64   `json:"customer_id,omitempty"`
	PolicyNumber     string  `json:"policy_number"`
	ProductType      string  `json:"product_type,omitempty"`
	ProductName      string  `json:"product_name,omitempty"`
	ProductCategory  string  `json:"product_category,omitempty"`
	SumAssured       float64 `json:"sum_assured"`
	PremiumFrequency string  `json:"premium_frequency"`
	PremiumAmount    float64 `json:"premium_amount"`
	PolicyStatus     string  `json:"policy_status"`
	PaidToDate       string  `json:"paid_to_date,omitempty"`
	PremiumDueDate   string  `json:"premium_due_date,omitempty"`
	MonthsDue        int     `json:"months_due"`
	PremiumDueAmount any     `json:"premium_due_amount"`
	MaturityDate     string  `json:"maturity_date,omitempty"`
	PaymentMode      string  `json:"payment_mode,omitempty"`
	// Source is "live" when details came from the Policy Management service, or
	// "cached" when the live fetch failed and mapping values were used instead.
	Source string `json:"source"`
	// Note carries a human-readable reason when arrears were not billed
	// (e.g. non-active status) or when live data was unavailable.
	Note string `json:"note,omitempty"`

	TotalBonusAccrued float64 `json:"bonus_accured"`

	RawPremiumDueAmount float64 `json:"-"`
	HasDefaultFee       bool    `json:"-"`
}

// MyPoliciesResult is the inner "data" object.
type MyPoliciesResult struct {
	CustomerID        int64          `json:"customer_id"`
	TotalPolicies     int            `json:"total_policies"`
	TotalPremiumDue   any            `json:"total_premium_due"`
	TotalSumAssured   float64        `json:"total_sum_assured"`
	TotalBonusAccrued float64        `json:"total_bonus_accured"`
	Policies          []MyPolicyItem `json:"policies"`
}

// MyPoliciesResponse is the full response envelope.
type MyPoliciesResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      MyPoliciesResult `json:"data"`
}

// IsBillableStatus reports whether a policy status should accrue premium
// arrears. Only ACTIVE policies are billed; VOID / lapsed / closed and any other
// status are skipped before billing arrears.
func IsBillableStatus(status string) bool {
	return strings.ToUpper(strings.TrimSpace(status)) == "ACTIVE"
}

// endOfMonth returns the last calendar day of t's month at 00:00 in t's location.
func endOfMonth(t time.Time) time.Time {
	firstOfMonth := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	return firstOfMonth.AddDate(0, 1, -1)
}

// monthsDiff returns the whole-month difference between two dates, counted by
// calendar month only (day-of-month is ignored):
//
//	(to.Year*12 + to.Month) − (from.Year*12 + from.Month)
func monthsDiff(from, to time.Time) int {
	return (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
}

// ComputePremiumDue derives the arrears for a policy from its live paid_to_date.
//
//	premiumDueDate   = last day of the current month (this month ending)
//	monthsDue        = month(premiumDueDate) − month(paid_to_date)
//	premiumDueAmount = monthsDue × premium
//
// The default fee is only added once arrears reach two or more months.
// Non-billable (e.g. VOID/lapsed) policies and policies without a paid_to_date
// return zero arrears (but still report the due date).
func ComputePremiumDue(status string, paidToDate *time.Time, premium float64, now time.Time) (monthsDue int, premiumDueAmount float64, premiumDueDate string) {
	dueDate := endOfMonth(now)
	premiumDueDate = dueDate.Format("2006-01-02")

	if paidToDate == nil {
		return 0, 0, premiumDueDate
	}

	monthsDue = monthsDiff(*paidToDate, dueDate)
	if monthsDue <= 0 {
		return 0, 0, premiumDueDate
	}

	if !IsBillableStatus(status) {
		return 0, 0, premiumDueDate
	}

	premiumDueAmount = float64(monthsDue) * premium
	return monthsDue, premiumDueAmount, premiumDueDate
}

// NewMyPoliciesResponse wraps the assembled rows in the standard envelope.
func NewMyPoliciesResponse(customerID int64, policies []MyPolicyItem) *MyPoliciesResponse {
	var totalDue float64
	var totalSumAssured float64
	var totalBonus float64
	var hasDefault bool
	for _, p := range policies {
		totalDue += p.RawPremiumDueAmount
		totalSumAssured += p.SumAssured
		totalBonus += p.TotalBonusAccrued
		if p.HasDefaultFee {
			hasDefault = true
		}
	}

	var finalTotalDue any = totalDue
	if hasDefault {
		finalTotalDue = fmt.Sprintf("%g + default", totalDue)
	}

	return &MyPoliciesResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: MyPoliciesResult{
			CustomerID:        customerID,
			TotalPolicies:     len(policies),
			TotalPremiumDue:   finalTotalDue,
			TotalSumAssured:   totalSumAssured,
			TotalBonusAccrued: totalBonus,
			Policies:          policies,
		},
	}
}

// SinglePolicySummaryResponse is the response envelope for a single policy summary lookup.
type SinglePolicySummaryResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      MyPolicyItem `json:"data"`
}

// NewSinglePolicySummaryResponse wraps a single policy summary item in the standard envelope.
func NewSinglePolicySummaryResponse(item MyPolicyItem) *SinglePolicySummaryResponse {
	return &SinglePolicySummaryResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 item,
	}
}
