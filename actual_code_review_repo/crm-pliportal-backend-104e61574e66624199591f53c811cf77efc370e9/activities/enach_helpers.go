// Package activities — shared helpers for the e-NACH activities.
//
// Split from enach_activities.go to keep both files inside the 500-line limit
// in CLAUDE.md.
package activities

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"github.com/google/uuid"

	apiclient "customer-service/client"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/repo/postgres"
	"customer-service/utils/sbicrypto"
)

// enachConfigSnapshot is the set of corporate values captured onto the mandate
// row at request time, so a later config change cannot rewrite the terms of an
// already-registered mandate.
type enachConfigSnapshot struct {
	ID            string
	UtilCode      string
	UtilName      string
	CatCode       string
	CatDesc       string
	CreditorName  string
	CreditorAccNo string
	Amount        string
}

// configSnapshot reads the corporate block from config.
//
// Per SRGD Table 6, ID, UtilCode and Creditor AccNo all carry the same 18-digit
// NPCI corporate value; utilcode/creditoraccno fall back to id so a deployment
// only has to set it once and cannot set the three inconsistently.
func (a *EnachActivities) configSnapshot() enachConfigSnapshot {
	id := strings.TrimSpace(a.cfg.GetString("enach.id"))

	s := enachConfigSnapshot{
		ID:            id,
		UtilCode:      strings.TrimSpace(a.cfg.GetString("enach.utilcode")),
		UtilName:      strings.TrimSpace(a.cfg.GetString("enach.utilname")),
		CatCode:       strings.TrimSpace(a.cfg.GetString("enach.catcode")),
		CatDesc:       strings.TrimSpace(a.cfg.GetString("enach.catdesc")),
		CreditorName:  strings.TrimSpace(a.cfg.GetString("enach.creditorname")),
		CreditorAccNo: strings.TrimSpace(a.cfg.GetString("enach.creditoraccno")),
		Amount:        a.registrationAmount(),
	}
	if s.UtilCode == "" {
		s.UtilCode = id
	}
	if s.CreditorAccNo == "" {
		s.CreditorAccNo = id
	}
	return s
}

// snapshotFromMandate reconstructs the snapshot from a persisted row, so a
// rebuilt payload reproduces the ORIGINAL corporate values rather than whatever
// config happens to say now.
func (a *EnachActivities) snapshotFromMandate(m *domain.EnachMandate) enachConfigSnapshot {
	live := a.configSnapshot()
	s := enachConfigSnapshot{
		ID:            enachDerefOr(m.UtilCode, live.ID),
		UtilCode:      enachDerefOr(m.UtilCode, live.UtilCode),
		UtilName:      enachDerefOr(m.UtilName, live.UtilName),
		CatCode:       enachDerefOr(m.CatCode, live.CatCode),
		CatDesc:       enachDerefOr(m.CatDesc, live.CatDesc),
		CreditorName:  enachDerefOr(m.CreditorName, live.CreditorName),
		CreditorAccNo: enachDerefOr(m.CreditorAccNo, live.CreditorAccNo),
		Amount:        enachFormatAmountString(m.Amount),
	}
	return s
}

// registrationAmount is the mandate registration charge as a wire string.
// Configurable, but "1" per SRGD Section VI — and a REAL debit.
func (a *EnachActivities) registrationAmount() string {
	if v := strings.TrimSpace(a.cfg.GetString("enach.amount")); v != "" {
		return v
	}
	return "1"
}

// registrationAmountFloat is registrationAmount parsed for the NUMERIC column.
func (a *EnachActivities) registrationAmountFloat() float64 {
	v, err := strconv.ParseFloat(a.registrationAmount(), 64)
	if err != nil || v <= 0 {
		return 1
	}
	return v
}

// mandateParams maps a persisted mandate row onto the client's request params.
// This is the ONLY place the wire representation is derived, so the initiate
// path and the rebuild path cannot drift.
func (a *EnachActivities) mandateParams(m *domain.EnachMandate, s enachConfigSnapshot) apiclient.EnachMandateRequestParams {
	p := apiclient.EnachMandateRequestParams{
		RefNo:          m.RefNo,
		ID:             s.ID,
		UtilCode:       s.UtilCode,
		UtilName:       s.UtilName,
		CatCode:        s.CatCode,
		CatDesc:        s.CatDesc,
		CreditorName:   s.CreditorName,
		CreditorAccNo:  s.CreditorAccNo,
		Amount:         s.Amount,
		AmountType:     m.AmountType,
		SeqTp:          m.SeqTp,
		Frqcy:          enachDerefOr(m.Frqcy, ""),
		FrstColltnDt:   domain.FormatEnachDate(m.FirstColltnDt),
		DebtorName:     m.DebtorName,
		DebtorAccNo:    m.DebtorAccNo,
		DebtorIFSC:     m.DebtorBankIFSC,
		AccountType:    m.AccountType,
		CustomerEmail:  m.CustomerEmail,
		CustomerMobile: m.CustomerMobile,
	}
	// Blank FnlColltnDt is meaningful: debit until cancelled.
	if m.FnlColltnDt != nil {
		p.FnlColltnDt = domain.FormatEnachDate(*m.FnlColltnDt)
	}
	if m.ColltnAmt != nil {
		p.ColltnAmt = domain.FormatEnachAmount(*m.ColltnAmt)
	}
	if m.MaxAmt != nil {
		p.MaxAmt = domain.FormatEnachAmount(*m.MaxAmt)
	}
	return p
}

// validateRequest parses and validates the inbound DTO into the domain input.
func (a *EnachActivities) validateRequest(req dto.EnachInitiateRequest) (domain.EnachMandateInput, error) {
	in := domain.EnachMandateInput{
		CustomerID:     req.CustomerID,
		PolicyNumber:   req.PolicyNumber,
		AmountType:     strings.ToUpper(strings.TrimSpace(req.AmountType)),
		SeqTp:          strings.ToUpper(strings.TrimSpace(req.SeqTp)),
		Frqcy:          strings.ToUpper(strings.TrimSpace(req.Frqcy)),
		DebtorName:     req.DebtorName,
		DebtorAccNo:    req.DebtorAccNo,
		DebtorBankIFSC: req.DebtorBankIFSC,
		DebtorBankName: strings.TrimSpace(req.DebtorBankName),
		AccountType:    strings.ToUpper(strings.TrimSpace(req.AccountType)),
		CustomerEmail:  req.CustomerEmail,
		CustomerMobile: req.CustomerMobile,
	}

	first, err := parseEnachDate(req.FirstColltnDt)
	if err != nil {
		return in, fmt.Errorf("first_colltn_dt: %w", err)
	}
	in.FirstColltnDt = first

	if strings.TrimSpace(req.FnlColltnDt) != "" {
		final, fErr := parseEnachDate(req.FnlColltnDt)
		if fErr != nil {
			return in, fmt.Errorf("fnl_colltn_dt: %w", fErr)
		}
		in.FnlColltnDt = &final
	}

	if strings.TrimSpace(req.ColltnAmt) != "" {
		amt, aErr := parseEnachAmount(req.ColltnAmt)
		if aErr != nil {
			return in, fmt.Errorf("colltn_amt: %w", aErr)
		}
		in.ColltnAmt = &amt
	}
	if strings.TrimSpace(req.MaxAmt) != "" {
		amt, aErr := parseEnachAmount(req.MaxAmt)
		if aErr != nil {
			return in, fmt.Errorf("max_amt: %w", aErr)
		}
		in.MaxAmt = &amt
	}

	// The NPCI presentment lead time is still open with SBI (plan §11.7), so it
	// is config-driven; 0 disables the check.
	minDays := a.cfg.GetInt("enach.minfirstcollectiondays")

	return domain.ValidateMandateInput(in, minDays, time.Now())
}

// createServiceRequest creates the SR row + ticket for this mandate (plan §8).
//
// Deliberately best-effort: a ticketing failure logs and returns empty strings
// rather than aborting. The customer's mandate must not be lost because the
// ticket sequence was briefly unavailable, and enach_mandate.request_id is
// nullable precisely so the SR can be backfilled.
//
// No CPC data-entry / QC / approval stage is attached — the bank is the
// approver, so this must not enter the human approval workflow.
func (a *EnachActivities) createServiceRequest(
	ctx context.Context,
	req dto.EnachInitiateRequest,
	input domain.EnachMandateInput,
) (requestID, ticketNumber string) {
	if a.srRepo == nil {
		return "", ""
	}

	ticket, err := a.srRepo.GenerateTicketNumber(ctx, EnachRequestType)
	if err != nil {
		log.Error(ctx, "createServiceRequest: ticket generation failed for customer %d: %v", input.CustomerID, err)
		return "", ""
	}

	sr := &domain.ServiceRequest{
		RequestID:    enachNewRequestID(),
		TicketNumber: ticket,
		CustomerID:   input.CustomerID,
		RequestType:  EnachRequestType,
		// The bank authenticates the customer on its own page (INB / Debit Card
		// / Aadhaar); we perform no auth of our own for this journey. The column
		// is customer_core.auth_method_enum, so the value MUST be one already in
		// that enum — hence config-driven rather than a literal. See
		// docs/ENACH_Backend_Implementation.md §8.
		AuthMethod:  a.enachAuthMethod(),
		Status:      "CREATED",
		Channel:     enachDefaultStr(req.Channel, "PORTAL"),
		InitiatedBy: input.CustomerID,
		CreatedBy:   enachDefaultStr(req.CreatedBy, strconv.FormatInt(input.CustomerID, 10)),
	}
	if input.PolicyNumber != "" {
		sr.PolicyNumber = &input.PolicyNumber
	}
	if req.OfficeID != nil && *req.OfficeID != 0 {
		sr.OfficeID = req.OfficeID
	}

	audit := &domain.AuditLog{
		AuditID:    enachNewRequestID(),
		RequestID:  sr.RequestID,
		ActionType: "CREATED",
		// performed_by is a string column holding the actor's user id.
		PerformedByID: strconv.FormatInt(input.CustomerID, 10),
		// Channel and OfficeID are *string / *int64 on AuditLog (nullable in
		// the DB) even though ServiceRequest carries Channel as a plain string.
		Channel:  enachStrPtrOrNil(sr.Channel),
		OfficeID: sr.OfficeID,
	}

	if err := a.srRepo.Create(ctx, sr, audit); err != nil {
		log.Error(ctx, "createServiceRequest: SR insert failed for customer %d ticket %s: %v", input.CustomerID, ticket, err)
		return "", ""
	}
	return sr.RequestID, sr.TicketNumber
}

// ─── response parsing ───────────────────────────────────────────────────────

// parseResponse extracts SRGD Table 8 values from a decrypted payload.
//
// Reads are tolerant of name/casing variation (sbicrypto.Lookup) because the
// exact wire names are unconfirmed — plan §11.1. Tolerance on the INBOUND side
// costs nothing and stops a casing surprise from discarding a valid response.
func (a *EnachActivities) parseResponse(p *apiclient.EnachDecryptedPayload) dto.EnachResponseParams {
	names := a.sbi.EnachFieldNames
	get := func(key string, alternates ...string) string {
		if wire, ok := names[key]; ok {
			if v, found := enachLookupField(p.Values, wire); found {
				return strings.TrimSpace(v)
			}
		}
		for _, alt := range alternates {
			if v, found := enachLookupField(p.Values, alt); found {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}

	return dto.EnachResponseParams{
		SBIRefNo: get(apiclient.EnachFieldSBIRefNo, "sbi_ref_no", "SBIRefNo"),
		RefNo:    get(apiclient.EnachFieldRefNo, "ref_no", "RefNo"),
		Amount:   get(apiclient.EnachFieldAmount, "amount"),
		// The NPCI reference is documented as a display name in Table 8 rather
		// than a wire name, so every observed spelling is tried.
		NPCIMndtReqID: enachFirstNonEmpty(
			get("", "MndtReqId"),
			get("", "npci_ref_no"),
			get("", "NPCI Reference Id"),
			get("", "npci_mndt_req_id"),
			get("", "UMRN"),
		),
		Status:     enachFirstNonEmpty(get("", "status"), get("", "Status")),
		StatusDesc: enachFirstNonEmpty(get("", "status_desc"), get("", "StatusDesc"), get("", "status_description")),
		AuthMode:   enachFirstNonEmpty(get("", "auth_mode"), get("", "AuthMode"), get("", "authentication_mode")),
	}
}

// verifyAmount checks the response amount against the stored registration
// charge. Required by plan §4.5 step 4: a response that agrees on ref_no but
// not on amount is not a response to our request.
func (a *EnachActivities) verifyAmount(responseAmount string, expected float64) error {
	s := strings.TrimSpace(responseAmount)
	if s == "" {
		// Absent rather than wrong. Log-worthy, not fatal: some gateways omit
		// the echo on failure responses.
		return nil
	}
	got, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("amount %q is not numeric", s)
	}
	// Compare in paise to avoid float equality problems.
	if int64(got*100+0.5) != int64(expected*100+0.5) {
		return fmt.Errorf("expected %.2f, got %.2f", expected, got)
	}
	return nil
}

// enachMapBankStatus maps SBI's status text onto our status model.
//
// The full failure taxonomy is still open with SBI (plan §11.11), so anything
// unrecognised maps to PENDING rather than SUCCESS or FAILED: an unknown status
// must never be read as a registered mandate, and must not be written off as a
// failure either — Double Verification will settle it.
func enachMapBankStatus(bankStatus string) string {
	s := strings.ToUpper(strings.TrimSpace(bankStatus))
	switch {
	case s == "":
		return domain.EnachStatusPending
	case strings.Contains(s, "SUCCESS"), s == "S", s == "OK", strings.Contains(s, "ACCEPT"):
		// Provisional: the mandate is not registered until DV agrees.
		return domain.EnachStatusResponseReceived
	case strings.Contains(s, "REJECT"), strings.Contains(s, "CANCEL"), strings.Contains(s, "ABORT"):
		return domain.EnachStatusRejected
	case strings.Contains(s, "FAIL"), s == "F", strings.Contains(s, "DECLINE"), strings.Contains(s, "ERROR"):
		return domain.EnachStatusFailed
	case strings.Contains(s, "PEND"), strings.Contains(s, "PROCESS"), strings.Contains(s, "INITIAT"):
		return domain.EnachStatusPending
	default:
		return domain.EnachStatusPending
	}
}

// enachNormaliseAuthMode maps SBI's authentication-mode text onto the values the
// auth_mode CHECK constraint accepts, returning nil when absent or unknown
// rather than failing the UPDATE on a constraint violation.
func enachNormaliseAuthMode(raw string) *string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if s == "" {
		return nil
	}
	switch {
	case strings.Contains(s, "NET"), strings.Contains(s, "INB"):
		return enachStrPtr("NETBANKING")
	case strings.Contains(s, "DEBIT"), strings.Contains(s, "CARD"):
		return enachStrPtr("DEBITCARD")
	case strings.Contains(s, "AADHAAR"), strings.Contains(s, "AADHAR"):
		return enachStrPtr("AADHAAR")
	default:
		return nil
	}
}

// enachMaskedRequestAudit is the audit projection of an outbound registration build.
// Deliberately omits encdata itself — it is recoverable from the masked
// plaintext plus the key, and storing ciphertext of a payload we can already
// describe adds risk without adding evidence.
func enachMaskedRequestAudit(form *apiclient.EnachRegistrationForm) map[string]string {
	if form == nil {
		return map[string]string{"built": "false"}
	}
	return map[string]string{
		"masked_request": form.PlainRequestMasked,
		"post_url":       form.PostURL,
		"merchant_code":  form.MerchantCode,
	}
}

// ─── small helpers ──────────────────────────────────────────────────────────

func parseEnachDate(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("date is required (YYYY-MM-DD)")
	}
	// Accept the plain date, and the SRGD's offset form, so a value echoed back
	// from a status page can be re-submitted unchanged.
	for _, layout := range []string{"2006-01-02", "2006-01-02-07:00", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not a valid date (expected YYYY-MM-DD)", s)
}

func parseEnachAmount(s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a valid amount", s)
	}
	if v <= 0 {
		return 0, fmt.Errorf("amount must be positive, got %q", s)
	}
	return v, nil
}

func enachFormatAmountString(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// enachLookupField reads a value from a parsed payload tolerantly of case, spaces
// and underscores — see sbicrypto.Lookup and plan §11.1.
func enachLookupField(values map[string]string, name string) (string, bool) {
	return sbicrypto.Lookup(values, name)
}

// enachNewRequestID mints a UUID for a service_request / audit_log row, matching
// repo/postgres/service_request.go's newUUID().
func enachNewRequestID() string { return uuid.NewString() }

func enachStrPtr(s string) *string { return &s }

func enachStrPtrOrNil(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func enachDerefOr(p *string, fallback string) string {
	if p == nil || *p == "" {
		return fallback
	}
	return *p
}

func enachDefaultStr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func enachFirstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// enachLogEntryFor is a small constructor keeping the DV activity readable.
func enachLogEntryFor(refNo, sbiRefNo, apiName, direction string) postgres.EnachLogEntry {
	return postgres.EnachLogEntry{
		RefNo:     refNo,
		SBIRefNo:  sbiRefNo,
		APIName:   apiName,
		Direction: direction,
	}
}

// enachSecondsToDuration converts an integer second count to a Duration.
//
// Workflow inputs carry seconds rather than time.Duration because a Duration
// serialises as an opaque integer in Temporal's JSON payloads, making workflow
// histories unreadable during an incident.
func enachSecondsToDuration(seconds int) time.Duration {
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

// enachAuthMethod is the service_request.auth_method value for this journey.
//
// The column is the customer_core.auth_method_enum type, so this must be a value
// that enum already contains; adding one requires a non-transactional ALTER TYPE
// and is not worth it here. 'OTP' is the closest existing fit — the customer does
// authenticate with an OTP, just on the bank's page rather than ours.
//
// Config-driven so a deployment can correct it without a code change if the
// enum's contents differ. If the value is not in the enum the SR insert fails,
// which is logged and non-fatal: the mandate proceeds without a ticket rather
// than the customer losing a registration they may already have paid Re. 1 for.
func (a *EnachActivities) enachAuthMethod() string {
	if v := strings.TrimSpace(a.cfg.GetString("enach.authmethod")); v != "" {
		return v
	}
	return "OTP"
}
