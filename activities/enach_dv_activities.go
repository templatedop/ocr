// Package activities — e-NACH Double Verification and reconciliation.
//
// SRGD Part-II §II makes Double Verification MANDATORY and NOT a fallback:
//
//   - server-to-server only, never through the browser
//   - runs for ALL transactions, including ones where no browser response
//     arrived
//   - the merchant must decrypt, match the checksum, and match amount AND
//     status against the browser response — "in case of parameters are matching
//     only the facility will be released"
//
// That last clause is why VERIFIED is a separate flag from SUCCESS, and why a
// MISMATCH is never auto-resolved.
//
// See docs/ENACH_Registration_Implementation_Plan.md §4.6 and §6.4.
package activities

import (
	"context"
	"fmt"
	"strings"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/repo/postgres"
)

// ─── DoubleVerificationActivity ─────────────────────────────────────────────

// DoubleVerificationInput is the input for DoubleVerificationActivity.
type DoubleVerificationInput struct {
	RefNo string `json:"ref_no"`
	// FromReconciler marks a sweep-initiated attempt, i.e. no browser response
	// was received. It selects the SRGD Table 11 request shape (ref_no + amount,
	// no sbi_ref_no) and relaxes the status comparison, since there is no
	// browser response to compare against.
	FromReconciler bool `json:"from_reconciler"`
}

// DoubleVerificationResult is the outcome of one attempt.
type DoubleVerificationResult struct {
	RefNo              string `json:"ref_no"`
	SBIRefNo           string `json:"sbi_ref_no,omitempty"`
	Status             string `json:"status"`
	StatusDesc         string `json:"status_desc,omitempty"`
	VerificationStatus string `json:"verification_status"`
	Matched            bool   `json:"matched"`
	Attempts           int    `json:"attempts"`
	Registered         bool   `json:"registered"`
	// Pending means the bank has not reached a final answer — typically an
	// OFF-US mandate still inside NPCI ONMAGS. The caller should retry.
	Pending bool `json:"pending"`
}

// DoubleVerificationActivity performs one server-to-server verification.
//
// Sequence:
//  1. load the row and refuse to touch anything already terminal-and-verified
//  2. count the attempt BEFORE calling out, so a crash mid-call cannot produce
//     an uncounted retry loop against the bank
//  3. POST the Table 10 (response received) or Table 11 (no response) shape
//  4. decrypt + verify checksum; fail closed on mismatch
//  5. compare status AND amount with what the browser response recorded
//  6. write SUCCESS/FAILED/PENDING + VERIFIED/MISMATCH
func (a *EnachActivities) DoubleVerificationActivity(ctx context.Context, in DoubleVerificationInput) (*DoubleVerificationResult, error) {
	if strings.TrimSpace(in.RefNo) == "" {
		return nil, fmt.Errorf("ref_no is required for double verification")
	}
	if !a.sbi.HasKey() {
		return nil, fmt.Errorf("e-NACH is not configured in this environment (SBI merchant key missing)")
	}

	mandate, found, err := a.mandateRepo.GetByRefNoOK(ctx, in.RefNo)
	if err != nil {
		return nil, fmt.Errorf("load mandate %s: %w", in.RefNo, err)
	}
	if !found {
		return nil, fmt.Errorf("no mandate found for reference %s", in.RefNo)
	}

	// Already settled AND verified: nothing to do. Note the deliberate
	// asymmetry — a terminal row that is NOT yet verified still gets verified,
	// because §II requires verification of every attempt including failures.
	if domain.IsEnachTerminal(mandate.Status) && mandate.VerificationStatus != domain.EnachVerificationNotVerified {
		return &DoubleVerificationResult{
			RefNo:              mandate.RefNo,
			SBIRefNo:           enachDerefOr(mandate.SBIRefNo, ""),
			Status:             mandate.Status,
			StatusDesc:         enachDerefOr(mandate.StatusDesc, ""),
			VerificationStatus: mandate.VerificationStatus,
			Matched:            mandate.VerificationStatus == domain.EnachVerificationVerified,
			Attempts:           mandate.VerificationAttempts,
			Registered:         mandate.IsRegistered(),
		}, nil
	}

	attempts, err := a.mandateRepo.ClaimVerification(ctx, mandate.RefNo)
	if err != nil {
		return nil, fmt.Errorf("claim verification attempt for %s: %w", mandate.RefNo, err)
	}

	// Table 10 when we hold a bank reference; Table 11 when we do not.
	sbiRefNo := enachDerefOr(mandate.SBIRefNo, "")
	if in.FromReconciler && sbiRefNo == "" {
		log.Info(ctx, "DoubleVerificationActivity: ref=%s using Table 11 (no-response) shape", mandate.RefNo)
	}

	amount := domain.FormatEnachAmount(mandate.Amount)
	exchange, callErr := a.sbi.PostDoubleVerification(ctx, mandate.RefNo, sbiRefNo, amount)

	// Audit every attempt, successful or not.
	entry := enachLogEntryFor(mandate.RefNo, sbiRefNo, domain.EnachAPIDoubleVerify, domain.EnachDirectionOutbound)
	entry.Err = callErr
	if exchange != nil {
		entry.HTTPStatus = &exchange.HTTPStatus
		entry.Request = map[string]string{"masked_request": exchange.RequestMasked}
		if exchange.Payload != nil {
			entry.Response = map[string]string{"masked_payload": exchange.Payload.PlainMasked}
			entry.ChecksumValid = postgres.EnachBoolPtr(exchange.Payload.ChecksumValid)
		}
	}
	if logErr := a.logRepo.Write(ctx, entry); logErr != nil {
		log.Error(ctx, "DoubleVerificationActivity: failed to write enach_api_log for %s: %v", mandate.RefNo, logErr)
	}

	if callErr != nil {
		// A transport failure is retryable and must NOT be recorded as a
		// mandate failure — the bank may well have registered it.
		return nil, fmt.Errorf("double verification call for %s: %w", mandate.RefNo, callErr)
	}
	if exchange.Payload == nil {
		return nil, fmt.Errorf("double verification for %s returned no usable payload", mandate.RefNo)
	}

	// ─── fail closed on a bad checksum (plan §9.7) ──────────────────────
	if !exchange.Payload.ChecksumValid {
		log.Error(ctx, "DoubleVerificationActivity: CHECKSUM MISMATCH for ref=%s — status NOT read", mandate.RefNo)
		if uErr := a.mandateRepo.ApplyVerification(ctx, mandate.RefNo, postgres.EnachVerificationUpdate{
			Status:             mandate.Status,
			VerificationStatus: domain.EnachVerificationMismatch,
			StatusDesc:         enachStrPtr("Double verification response failed checksum verification"),
		}); uErr != nil {
			log.Error(ctx, "DoubleVerificationActivity: failed to record checksum mismatch for %s: %v", mandate.RefNo, uErr)
		}
		return nil, fmt.Errorf("double verification response for %s failed checksum verification", mandate.RefNo)
	}

	dv := a.parseResponse(exchange.Payload)
	dvStatus := enachMapBankStatus(dv.Status)

	// ─── compare amount (§4.6) ──────────────────────────────────────────
	amountMatches := true
	if err := a.verifyAmount(dv.Amount, mandate.Amount); err != nil {
		amountMatches = false
		log.Error(ctx, "DoubleVerificationActivity: AMOUNT MISMATCH for ref=%s: %v", mandate.RefNo, err)
	}

	// ─── compare status with the browser response ───────────────────────
	// Only meaningful when a browser response was actually recorded. For a
	// reconciler-driven attempt there is nothing to compare against, so the
	// server-to-server answer stands alone — which is exactly the case §II
	// exists to cover.
	statusMatches := true
	hadBrowserResponse := mandate.ResponseReceivedAt != nil
	if hadBrowserResponse && !in.FromReconciler {
		statusMatches = enachStatusesAgree(mandate.Status, dvStatus)
		if !statusMatches {
			log.Error(ctx, "DoubleVerificationActivity: STATUS MISMATCH for ref=%s browser=%s dv=%s",
				mandate.RefNo, mandate.Status, dvStatus)
		}
	}

	pending := dvStatus == domain.EnachStatusPending
	result := &DoubleVerificationResult{
		RefNo:      mandate.RefNo,
		SBIRefNo:   enachFirstNonEmpty(dv.SBIRefNo, sbiRefNo),
		StatusDesc: dv.StatusDesc,
		Attempts:   attempts,
		Pending:    pending,
	}

	update := postgres.EnachVerificationUpdate{
		SBIRefNo:      enachStrPtrOrNil(dv.SBIRefNo),
		NPCIMndtReqID: enachStrPtrOrNil(dv.NPCIMndtReqID),
		StatusDesc:    enachStrPtrOrNil(dv.StatusDesc),
	}

	switch {
	case !amountMatches || !statusMatches:
		// The facility is NOT released. Raise an alert; do not auto-resolve.
		// The mandate status is left as-is: we genuinely do not know which of
		// the two responses to believe, and guessing is what §II forbids.
		update.Status = mandate.Status
		update.VerificationStatus = domain.EnachVerificationMismatch
		reason := "Double verification did not match the registration response"
		if !amountMatches {
			reason = "Double verification amount did not match the registration charge"
		}
		update.FailureReason = &reason
		result.Status = mandate.Status
		result.VerificationStatus = domain.EnachVerificationMismatch
		result.Matched = false

		log.Error(ctx, "DoubleVerificationActivity: MISMATCH ref=%s — operational attention required (amount_ok=%t status_ok=%t)",
			mandate.RefNo, amountMatches, statusMatches)

	case pending:
		// No final answer yet. Stay PENDING and NOT_VERIFIED so the workflow
		// retries; an OFF-US mandate can legitimately sit here for a while.
		update.Status = domain.EnachStatusPending
		update.VerificationStatus = domain.EnachVerificationNotVerified
		result.Status = domain.EnachStatusPending
		result.VerificationStatus = domain.EnachVerificationNotVerified
		result.Matched = false

	case dvStatus == domain.EnachStatusResponseReceived:
		// The bank confirms success and the parameters agree: release.
		update.Status = domain.EnachStatusSuccess
		update.VerificationStatus = domain.EnachVerificationVerified
		result.Status = domain.EnachStatusSuccess
		result.VerificationStatus = domain.EnachVerificationVerified
		result.Matched = true
		result.Registered = true

	default:
		// FAILED or REJECTED, and verified as such — a definitive negative is a
		// verified outcome, not an unverified one.
		update.Status = dvStatus
		update.VerificationStatus = domain.EnachVerificationVerified
		reason := dv.StatusDesc
		if reason == "" {
			reason = "Mandate was not registered at the bank"
		}
		update.FailureReason = &reason
		result.Status = dvStatus
		result.VerificationStatus = domain.EnachVerificationVerified
		result.Matched = true
	}

	if err := a.mandateRepo.ApplyVerification(ctx, mandate.RefNo, update); err != nil {
		return nil, fmt.Errorf("apply verification for %s: %w", mandate.RefNo, err)
	}

	log.Info(ctx, "DoubleVerificationActivity: ref=%s attempt=%d status=%s verification=%s registered=%t",
		mandate.RefNo, attempts, result.Status, result.VerificationStatus, result.Registered)

	return result, nil
}

// enachStatusesAgree compares the browser-response status with the Double
// Verification status.
//
// A MISMATCH is a serious outcome — it blocks the mandate from ever being
// reported as registered and demands manual intervention — so this must fire
// ONLY on a genuine contradiction, never on an incomplete picture:
//
//   - RESPONSE_RECEIVED (our provisional "the bank said success") and SUCCESS
//     are the same claim at different stages, so they agree.
//   - FAILED and REJECTED are both definitive negatives and agree with each
//     other; the distinction is who declined, not whether the mandate exists.
//   - A PENDING Double Verification agrees with anything: the bank has not
//     answered yet, which contradicts nothing.
//   - A browser response that was itself INDECISIVE (PENDING — which is what an
//     unrecognised bank status maps to) also contradicts nothing. Double
//     Verification is precisely the mechanism that resolves it, and treating
//     "we did not understand the browser response, then the bank said Failure"
//     as a mismatch would flag an entirely normal flow for manual intervention.
//
// Only POSITIVE-versus-NEGATIVE is a real contradiction.
func enachStatusesAgree(browserStatus, dvStatus string) bool {
	const (
		positive = "POSITIVE"
		negative = "NEGATIVE"
	)
	norm := func(s string) string {
		switch s {
		case domain.EnachStatusResponseReceived, domain.EnachStatusSuccess:
			return positive
		case domain.EnachStatusFailed, domain.EnachStatusRejected:
			return negative
		default:
			return ""
		}
	}

	b, d := norm(browserStatus), norm(dvStatus)
	// Either side indecisive => nothing to contradict.
	if b == "" || d == "" {
		return true
	}
	return b == d
}

// ─── MarkVerificationExpiredActivity ────────────────────────────────────────

// MarkVerificationExpiredInput is the input for MarkVerificationExpiredActivity.
type MarkVerificationExpiredInput struct {
	RefNo    string `json:"ref_no"`
	Attempts int    `json:"attempts"`
}

// MarkVerificationExpiredActivity closes out a mandate that never reached a
// final answer within dv.maxattempts.
//
// The status description is deliberately honest — the outcome is UNKNOWN, not
// failed. Telling a customer their mandate failed when the bank may have
// registered it (and debited Re. 1) is worse than telling them we are still
// establishing the position.
func (a *EnachActivities) MarkVerificationExpiredActivity(ctx context.Context, in MarkVerificationExpiredInput) error {
	reason := fmt.Sprintf(
		"No final response from the bank after %d verification attempts. The mandate status could not be established automatically and needs manual confirmation with SBI.",
		in.Attempts,
	)
	if err := a.mandateRepo.MarkExpired(ctx, in.RefNo, reason); err != nil {
		return fmt.Errorf("mark %s expired: %w", in.RefNo, err)
	}
	log.Error(ctx, "MarkVerificationExpiredActivity: ref=%s EXPIRED after %d attempts — manual reconciliation with SBI required",
		in.RefNo, in.Attempts)
	return nil
}

// ─── FindReconciliationCandidatesActivity ───────────────────────────────────

// FindReconciliationCandidatesInput is the input for the sweep.
type FindReconciliationCandidatesInput struct {
	// OlderThanSeconds is the agreed TAT after which a row with no final
	// response becomes a candidate (plan §3 item 11).
	OlderThanSeconds int `json:"older_than_seconds"`
	MaxAttempts      int `json:"max_attempts"`
	Limit            int `json:"limit"`
}

// FindReconciliationCandidatesResult lists the references to verify.
type FindReconciliationCandidatesResult struct {
	RefNos []string `json:"ref_nos"`
	// Truncated is true when the sweep hit its cap, meaning more work remains
	// for the next run. Surfaced rather than silently dropped.
	Truncated bool `json:"truncated"`
}

// FindReconciliationCandidatesActivity finds mandates stuck without a final
// answer past the agreed TAT.
//
// This is what closes SRGD §II's "irrespective of the reception/non reception of
// the responses": the customer who closed the tab mid-flow, and the response
// POST that was lost in transit, both land here.
func (a *EnachActivities) FindReconciliationCandidatesActivity(ctx context.Context, in FindReconciliationCandidatesInput) (*FindReconciliationCandidatesResult, error) {
	olderThan := enachSecondsToDuration(in.OlderThanSeconds)
	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 100
	}

	rows, err := a.mandateRepo.FindReconciliationCandidates(ctx, olderThan, maxAttempts, limit)
	if err != nil {
		return nil, fmt.Errorf("find e-NACH reconciliation candidates: %w", err)
	}

	out := &FindReconciliationCandidatesResult{
		RefNos:    make([]string, 0, len(rows)),
		Truncated: len(rows) == limit,
	}
	for i := range rows {
		out.RefNos = append(out.RefNos, rows[i].RefNo)
	}

	if len(out.RefNos) > 0 {
		log.Info(ctx, "FindReconciliationCandidatesActivity: %d mandate(s) past TAT %s awaiting verification (truncated=%t)",
			len(out.RefNos), olderThan, out.Truncated)
	}
	if out.Truncated {
		// Never let a capped sweep read as "everything is covered".
		log.Error(ctx, "FindReconciliationCandidatesActivity: hit the %d-row cap — more mandates remain unverified this cycle", limit)
	}
	return out, nil
}

// ToDVResult converts the activity result to the DTO the handler returns.
func ToDVResult(r *DoubleVerificationResult) dto.EnachDVResult {
	if r == nil {
		return dto.EnachDVResult{}
	}
	return dto.EnachDVResult{
		RefNo:              r.RefNo,
		SBIRefNo:           r.SBIRefNo,
		Status:             r.Status,
		StatusDesc:         r.StatusDesc,
		VerificationStatus: r.VerificationStatus,
		Matched:            r.Matched,
		Attempts:           r.Attempts,
		Registered:         r.Registered,
		Pending:            r.Pending,
	}
}
