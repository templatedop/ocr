// Package response — Finacle Core Banking account-inquiry wrapper
// (handler/finacle_account_inquiry.go).
//
// Unlike the bemasterdata/bebankreconciliation wrappers (client/
// upstream_envelope.go), the upstream reply here is FIXML, not JSON, so there
// is nothing to forward verbatim: FinacleAccountDetails is a genuine mapping
// of client.FinacleAcctInqRs into the shape the portal frontend consumes.
package response

import (
	"customer-service/client"
	"customer-service/core/port"
)

// FinacleAccountBalance is one AcctInqRs/AcctBal entry.
type FinacleAccountBalance struct {
	// BalanceType is Finacle's BalType code, passed through as-is: LEDGER,
	// AVAIL, EFFAVL, FLOAT, LIEN, DRWPWR, ACCBAL, SHADOW, FUTBAL (seen in the
	// sample response) or any other value Finacle returns.
	BalanceType string `json:"balance_type"`
	Amount      string `json:"amount"`
	Currency    string `json:"currency"`
}

// FinacleAccountDetails — GET /v1/crm/core-banking/accounts/:account_number.
type FinacleAccountDetails struct {
	AccountNumber   string `json:"account_number"`
	SchemeCode      string `json:"scheme_code"`
	SchemeType      string `json:"scheme_type"`
	Currency        string `json:"currency"`
	BranchID        string `json:"branch_id"`
	CustomerID      string `json:"customer_id"`
	CustomerName    string `json:"customer_name"`
	TitlePrefix     string `json:"title_prefix"`
	AccountOpenDate string `json:"account_open_date"`
	// StatusCode is Finacle's raw BankAcctStatusCode (e.g. "A"). Deliberately
	// not translated to a label here — the mapping of every code Finacle can
	// return (active/dormant/frozen/closed/...) was not available when this
	// was written; add FinacleAccountStatusLabel(code) once it is, rather than
	// guessing.
	StatusCode string                  `json:"status_code"`
	Balances   []FinacleAccountBalance `json:"balances"`
}

// FinacleAccountInquiryResponse — GET /v1/crm/core-banking/accounts/:account_number.
type FinacleAccountInquiryResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      FinacleAccountDetails `json:"data"`
}

// NewFinacleAccountInquiryResponse maps a decoded AcctInqRs into the wrapper
// response.
func NewFinacleAccountInquiryResponse(rs *client.FinacleAcctInqRs) *FinacleAccountInquiryResponse {
	d := FinacleAccountDetails{
		AccountNumber:   rs.AcctID.AcctID,
		SchemeCode:      rs.AcctID.AcctType.SchmCode,
		SchemeType:      rs.AcctID.AcctType.SchmType,
		Currency:        rs.AcctID.AcctCurr,
		BranchID:        rs.AcctID.BankInfo.BranchID,
		CustomerID:      rs.CustID.CustID,
		CustomerName:    rs.CustID.PersonName.Name,
		TitlePrefix:     rs.CustID.PersonName.TitlePrefix,
		AccountOpenDate: rs.AcctOpenDt,
		StatusCode:      rs.BankAcctStatusCode,
		Balances:        make([]FinacleAccountBalance, 0, len(rs.AcctBal)),
	}
	for _, b := range rs.AcctBal {
		d.Balances = append(d.Balances, FinacleAccountBalance{
			BalanceType: b.BalType,
			Amount:      b.BalAmt.AmountValue,
			Currency:    b.BalAmt.CurrencyCode,
		})
	}
	return &FinacleAccountInquiryResponse{StatusCodeAndMessage: port.FetchSuccess, Data: d}
}
