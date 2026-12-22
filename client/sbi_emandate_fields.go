// Package client — SBI e-Mandate wire field names and request assembly.
//
// This file exists to isolate ONE known unknown. Plan §11 open question 1: the
// SRGD's Table 6/7 document the NPCI block with display-style names containing
// spaces ("Debtor AccNo", "Customer email address"), and the actual wire-level
// names and casing are unconfirmed pending a signed sample request string from
// SBI's integration team.
//
// Rather than scatter guessed literals through the codebase, every name lives
// in the map below and can be overridden per environment from config without a
// code change:
//
//	enach:
//	  fieldnames: "debtor_acc_no=DebtorAccNo,debtor_ifsc=DebtorBankIFSC"
//
// A comma-separated string is used rather than a YAML map because the config
// wrapper's confirmed API surface in this repo is GetString/GetInt/GetBool/
// GetDuration only — the same reasoning as Form121Handler.allowedTANs.
//
// TODO(plan §11.1): replace the defaults below with SBI's signed sample and
// delete the override plumbing once the contract is confirmed in writing.
package client

import (
	"fmt"
	"sort"
	"strings"

	"customer-service/core/domain"
	"customer-service/utils/sbicrypto"
)

// Logical field keys. Code refers to these; the wire name is looked up.
const (
	EnachFieldRefNo         = "ref_no"
	EnachFieldAmount        = "amount"
	EnachFieldAmountType    = "amount_type"
	EnachFieldID            = "id"
	EnachFieldUtilCode      = "util_code"
	EnachFieldCatCode       = "cat_code"
	EnachFieldCatDesc       = "cat_desc"
	EnachFieldName          = "name"
	EnachFieldSeqTp         = "seq_tp"
	EnachFieldFrqcy         = "frqcy"
	EnachFieldFrstColltnDt  = "frst_colltn_dt"
	EnachFieldFnlColltnDt   = "fnl_colltn_dt"
	EnachFieldColltnAmt     = "colltn_amt"
	EnachFieldMaxAmt        = "max_amt"
	EnachFieldDebtorName    = "debtor_name"
	EnachFieldDebtorAccNo   = "debtor_acc_no"
	EnachFieldDebtorIFSC    = "debtor_ifsc"
	EnachFieldCreditorName  = "creditor_name"
	EnachFieldCreditorAccNo = "creditor_acc_no"
	EnachFieldEmail         = "email"
	EnachFieldMobile        = "mobile"
	EnachFieldAccountType   = "account_type"
	EnachFieldUtilName      = "util_name"
	EnachFieldReturnURL     = "return_url"
	EnachFieldSBIRefNo      = "sbi_ref_no"
)

// enachDefaultFieldNames maps logical keys to the wire names documented in SRGD
// Table 6 / Table 7. UNCONFIRMED for the NPCI block — see the package comment.
var enachDefaultFieldNames = map[string]string{
	EnachFieldRefNo:         "ref_no",
	EnachFieldAmount:        "amount",
	EnachFieldAmountType:    "amount_type",
	EnachFieldID:            "ID",
	EnachFieldUtilCode:      "UtilCode",
	EnachFieldCatCode:       "CatCode",
	EnachFieldCatDesc:       "CatDesc",
	EnachFieldName:          "Name",
	EnachFieldSeqTp:         "SeqTp",
	EnachFieldFrqcy:         "Frqcy",
	EnachFieldFrstColltnDt:  "FrstColltnDt",
	EnachFieldFnlColltnDt:   "FnlColltnDt",
	EnachFieldColltnAmt:     "ColltnAmt",
	EnachFieldMaxAmt:        "MaxAmt",
	EnachFieldDebtorName:    "Debtor Name",
	EnachFieldDebtorAccNo:   "Debtor AccNo",
	EnachFieldDebtorIFSC:    "Debtor Bank IFSC",
	EnachFieldCreditorName:  "Creditor Name",
	EnachFieldCreditorAccNo: "Creditor AccNo",
	EnachFieldEmail:         "Customer email address",
	EnachFieldMobile:        "Customer phone/mobile no",
	EnachFieldAccountType:   "Account Type",
	EnachFieldUtilName:      "Utility Name",
	EnachFieldReturnURL:     "returnurl",
	EnachFieldSBIRefNo:      "sbi_ref_no",
}

// EnachFieldNames resolves wire names, applying overrides parsed from a
// config string of the form "logical=WireName,logical=WireName".
//
// An override for an unknown logical key is reported as an error rather than
// ignored: a typo in a deployment config that silently does nothing is how a
// "we corrected the field name" change quietly fails to take effect.
func EnachFieldNames(override string) (map[string]string, error) {
	names := make(map[string]string, len(enachDefaultFieldNames))
	for k, v := range enachDefaultFieldNames {
		names[k] = v
	}
	if strings.TrimSpace(override) == "" {
		return names, nil
	}

	for _, pair := range strings.Split(override, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		key, value, found := strings.Cut(pair, "=")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if !found || key == "" || value == "" {
			return nil, fmt.Errorf("enach.fieldnames: %q is not in logical=WireName form", pair)
		}
		if _, known := enachDefaultFieldNames[key]; !known {
			return nil, fmt.Errorf("enach.fieldnames: unknown logical field %q (valid keys: %s)", key, enachKnownFieldKeys())
		}
		names[key] = value
	}
	return names, nil
}

func enachKnownFieldKeys() string {
	keys := make([]string, 0, len(enachDefaultFieldNames))
	for k := range enachDefaultFieldNames {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, ", ")
}

// EnachMandateRequestParams is everything needed to build a registration request
// string. Values are already validated and normalised by
// domain.ValidateMandateInput; nothing here re-validates.
type EnachMandateRequestParams struct {
	RefNo string

	// Corporate identity — snapshotted from config by the caller.
	ID            string
	UtilCode      string
	UtilName      string
	CatCode       string
	CatDesc       string
	CreditorName  string
	CreditorAccNo string

	// Registration charge, "1" per the SRGD.
	Amount string

	// Mandate terms.
	AmountType   string
	SeqTp        string
	Frqcy        string
	FrstColltnDt string // already formatted as 2026-09-01+05:30
	FnlColltnDt  string // blank = until cancelled
	ColltnAmt    string // 2 decimals; set only when AmountType = F
	MaxAmt       string // 2 decimals; set only when AmountType = M

	// Debtor.
	DebtorName  string
	DebtorAccNo string
	DebtorIFSC  string
	AccountType string

	CustomerEmail  string
	CustomerMobile string

	// ReturnURL is included in the encrypted string only when
	// IncludeReturnURL is true — plan §11 open question 2 (SBI may take this
	// statically at their end instead).
	ReturnURL        string
	IncludeReturnURL bool
}

// BuildEnachMandateFields assembles the ORDERED pipe-string fields for a
// registration request.
//
// Order matters: the MD5 checksum is computed over the concatenated string
// exactly as sent, so this sequence is part of the contract. It follows SRGD
// Table 6 then Table 7.
//
// merchant_code is deliberately absent — it travels in clear beside encdata and
// is excluded from the checksum (plan §4.1).
//
// Conditional fields (Frqcy, ColltnAmt, MaxAmt, FnlColltnDt, UtilName,
// returnurl) are OMITTED rather than sent empty when they do not apply, except
// FnlColltnDt, which is sent empty because blank carries the documented meaning
// "debit until cancelled".
func BuildEnachMandateFields(p EnachMandateRequestParams, names map[string]string) []sbicrypto.Field {
	fields := make([]sbicrypto.Field, 0, 24)

	add := func(key, value string) {
		fields = append(fields, sbicrypto.Field{Name: names[key], Value: value})
	}
	addIf := func(key, value string) {
		if value != "" {
			add(key, value)
		}
	}

	// ─── Table 6: merchant / corporate block ───────────────────────────
	add(EnachFieldRefNo, p.RefNo)
	add(EnachFieldAmount, p.Amount)
	add(EnachFieldAmountType, p.AmountType)
	add(EnachFieldID, p.ID)
	add(EnachFieldUtilCode, p.UtilCode)
	add(EnachFieldCatCode, p.CatCode)
	add(EnachFieldCatDesc, p.CatDesc)
	add(EnachFieldName, p.CreditorName)

	// ─── Table 6: mandate terms ────────────────────────────────────────
	add(EnachFieldSeqTp, p.SeqTp)
	// Mandatory when SeqTp = RCUR, meaningless for OOFF.
	if p.SeqTp == domain.EnachSeqTypeRecurring {
		add(EnachFieldFrqcy, p.Frqcy)
	}
	add(EnachFieldFrstColltnDt, p.FrstColltnDt)
	// Sent even when empty: blank means "until cancelled".
	add(EnachFieldFnlColltnDt, p.FnlColltnDt)
	// Exactly one of these applies, per amount_type.
	addIf(EnachFieldColltnAmt, p.ColltnAmt)
	addIf(EnachFieldMaxAmt, p.MaxAmt)

	// ─── Table 6: debtor / creditor ────────────────────────────────────
	add(EnachFieldDebtorName, p.DebtorName)
	add(EnachFieldDebtorAccNo, p.DebtorAccNo)
	add(EnachFieldDebtorIFSC, p.DebtorIFSC)
	add(EnachFieldCreditorName, p.CreditorName)
	add(EnachFieldCreditorAccNo, p.CreditorAccNo)

	// ─── Table 7: mandatory additions ──────────────────────────────────
	add(EnachFieldEmail, p.CustomerEmail)
	add(EnachFieldMobile, p.CustomerMobile)
	add(EnachFieldAccountType, p.AccountType)

	// ─── optional ──────────────────────────────────────────────────────
	addIf(EnachFieldUtilName, p.UtilName)
	if p.IncludeReturnURL {
		addIf(EnachFieldReturnURL, p.ReturnURL)
	}

	return fields
}

// BuildEnachDVFields assembles the Double Verification request.
//
// Two shapes, per the SRGD:
//
//	Table 10 — a browser response WAS received: sbi_ref_no, ref_no, amount.
//	Table 11 — no response was received:                  ref_no, amount.
//
// Passing an empty sbiRefNo selects the Table 11 shape, which is exactly the
// case the reconciliation sweep handles.
func BuildEnachDVFields(refNo, sbiRefNo, amount string, names map[string]string) []sbicrypto.Field {
	fields := make([]sbicrypto.Field, 0, 3)
	if sbiRefNo != "" {
		fields = append(fields, sbicrypto.Field{Name: names[EnachFieldSBIRefNo], Value: sbiRefNo})
	}
	fields = append(fields,
		sbicrypto.Field{Name: names[EnachFieldRefNo], Value: refNo},
		sbicrypto.Field{Name: names[EnachFieldAmount], Value: amount},
	)
	return fields
}
