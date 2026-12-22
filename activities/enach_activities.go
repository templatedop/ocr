// Package activities — SBI e-Mandate (NPCI e-NACH) registration activities.
//
// Serves EnachInitiateWorkflow and EnachResponseWorkflow. Double Verification
// and reconciliation live in enach_dv_activities.go.
//
// See docs/ENACH_Registration_Implementation_Plan.md §6.4.
package activities

import (
	"context"
	"fmt"
	"time"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	apiclient "customer-service/client"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/repo/postgres"
	"customer-service/utils/sbicrypto"
)

// EnachActivities bundles the Temporal activities for the e-NACH mandate
// registration journey.
type EnachActivities struct {
	mandateRepo *postgres.EnachMandateRepository
	logRepo     *postgres.EnachAPILogRepository
	srRepo      *postgres.ServiceRequestRepository
	sbi         *apiclient.SBIEMandateClient
	cfg         *config.Config
}

// NewEnachActivities creates the activities struct for DI injection.
func NewEnachActivities(
	mandateRepo *postgres.EnachMandateRepository,
	logRepo *postgres.EnachAPILogRepository,
	srRepo *postgres.ServiceRequestRepository,
	sbi *apiclient.SBIEMandateClient,
	cfg *config.Config,
) *EnachActivities {
	return &EnachActivities{
		mandateRepo: mandateRepo,
		logRepo:     logRepo,
		srRepo:      srRepo,
		sbi:         sbi,
		cfg:         cfg,
	}
}

// EnachRequestType is the service_request.request_type value for this journey
// (migration 038 SECTION 1). Ticket code 'ENA' → NFS-ENA-{YYYYMMDD}-{SEQ6}.
const EnachRequestType = "ENACH_REG"

// ─── BuildMandateRequestActivity ────────────────────────────────────────────

// BuildMandateRequestInput is the input for BuildMandateRequestActivity.
type BuildMandateRequestInput struct {
	Request dto.EnachInitiateRequest `json:"request"`
}

// BuildMandateRequestResult is what the handler hands to the browser.
type BuildMandateRequestResult struct {
	RefNo            string `json:"ref_no"`
	PostURL          string `json:"post_url"`
	MerchantCode     string `json:"merchant_code"`
	EncData          string `json:"encdata"`
	ServiceRequestID string `json:"service_request_id,omitempty"`
	TicketNumber     string `json:"ticket_number,omitempty"`
	Status           string `json:"status"`
}

// BuildMandateRequestActivity is the whole /initiate server side:
//
//	validate -> allocate ref_no -> create the service request -> INSERT the
//	mandate row (INITIATED) -> build + checksum + encrypt -> audit log ->
//	mark REDIRECTED -> return {ref_no, post_url, merchant_code, encdata}.
//
// The row is inserted BEFORE the payload is built so a build failure, a crash,
// or a customer who abandons SBI's page still leaves something the reconciler
// can chase (plan §2.2, §6.4).
//
// Every value that ends up on the wire is validated here, server-side, even
// though the portal validates too: client validation is a convenience, this is
// the enforcement point.
func (a *EnachActivities) BuildMandateRequestActivity(ctx context.Context, in BuildMandateRequestInput) (*BuildMandateRequestResult, error) {
	req := in.Request

	// Consent is a hard gate: the customer is authorising a real Re. 1 debit
	// plus a recurring mandate. Never infer it.
	if !req.ConsentGiven {
		return nil, fmt.Errorf("consent is required before an e-NACH mandate can be initiated")
	}

	if !a.sbi.HasKey() {
		// Fail before writing a row: nothing was sent, and a FAILED row for a
		// misconfigured environment is noise, not history.
		return nil, fmt.Errorf("e-NACH is not configured in this environment (SBI merchant key missing)")
	}

	input, err := a.validateRequest(req)
	if err != nil {
		return nil, err
	}

	// ─── rate limit (plan §9.9) ─────────────────────────────────────────
	// Each attempt is a Re. 1 debit exposure, so this is a money control.
	if maxAttempts := a.cfg.GetInt("enach.ratelimit.maxattempts"); maxAttempts > 0 {
		window := a.cfg.GetDuration("enach.ratelimit.window")
		if window <= 0 {
			window = time.Hour
		}
		count, cErr := a.mandateRepo.CountRecentAttempts(ctx, input.CustomerID, window)
		if cErr != nil {
			// Do not fail the journey because the counter query failed; log and
			// continue. A missed rate-limit check is preferable to blocking a
			// legitimate registration on a transient DB error.
			log.Error(ctx, "BuildMandateRequestActivity: rate-limit check failed for customer %d: %v", input.CustomerID, cErr)
		} else if count >= maxAttempts {
			return nil, fmt.Errorf("too many e-NACH registration attempts (%d in the last %s); please try again later", count, window)
		}
	}

	// ─── reuse an in-flight attempt (plan §6.6) ─────────────────────────
	// A second /initiate for the same customer+policy must not mint a second
	// ref_no — that is a second Re. 1 debit. Rebuild the payload for the
	// existing row instead.
	if existing, found, fErr := a.mandateRepo.FindActiveForCustomerPolicy(ctx, input.CustomerID, input.PolicyNumber); fErr == nil && found {
		log.Info(ctx, "BuildMandateRequestActivity: reusing in-flight mandate %s for customer %d", existing.RefNo, input.CustomerID)
		return a.rebuildForExisting(ctx, existing)
	} else if fErr != nil {
		log.Error(ctx, "BuildMandateRequestActivity: in-flight lookup failed for customer %d: %v", input.CustomerID, fErr)
	}

	refNo, err := a.mandateRepo.NextRefNo(ctx)
	if err != nil {
		return nil, fmt.Errorf("allocate e-NACH reference: %w", err)
	}

	// ─── service request + ticket (plan §8) ─────────────────────────────
	// Non-fatal: a ticketing failure must not cost the customer their mandate.
	// The mandate row records request_id when it exists and NULL when it does
	// not, and the SR can be backfilled.
	requestID, ticketNumber := a.createServiceRequest(ctx, req, input)

	snapshot := a.configSnapshot()

	mandate := &domain.EnachMandate{
		RefNo:                refNo,
		CustomerID:           input.CustomerID,
		MerchantCode:         a.sbi.MerchantCode,
		Amount:               a.registrationAmountFloat(),
		AmountType:           input.AmountType,
		SeqTp:                input.SeqTp,
		FirstColltnDt:        input.FirstColltnDt,
		FnlColltnDt:          input.FnlColltnDt,
		ColltnAmt:            input.ColltnAmt,
		MaxAmt:               input.MaxAmt,
		DebtorName:           input.DebtorName,
		DebtorAccNo:          input.DebtorAccNo,
		DebtorAccLast4:       sbicrypto.Last4(input.DebtorAccNo),
		DebtorBankIFSC:       input.DebtorBankIFSC,
		AccountType:          input.AccountType,
		CustomerEmail:        input.CustomerEmail,
		CustomerMobile:       input.CustomerMobile,
		Status:               domain.EnachStatusInitiated,
		VerificationStatus:   domain.EnachVerificationNotVerified,
		VerificationAttempts: 0,
	}
	mandate.OnUsOffUs = enachStrPtr(domain.DeriveOnUsOffUs(input.DebtorBankIFSC))
	mandate.Frqcy = enachStrPtrOrNil(input.Frqcy)
	mandate.PolicyNumber = enachStrPtrOrNil(input.PolicyNumber)
	mandate.DebtorBankName = enachStrPtrOrNil(input.DebtorBankName)
	mandate.RequestID = enachStrPtrOrNil(requestID)
	mandate.CreatedBy = enachStrPtrOrNil(req.CreatedBy)
	mandate.UtilCode = enachStrPtrOrNil(snapshot.UtilCode)
	mandate.UtilName = enachStrPtrOrNil(snapshot.UtilName)
	mandate.CatCode = enachStrPtrOrNil(snapshot.CatCode)
	mandate.CatDesc = enachStrPtrOrNil(snapshot.CatDesc)
	mandate.CreditorName = enachStrPtrOrNil(snapshot.CreditorName)
	mandate.CreditorAccNo = enachStrPtrOrNil(snapshot.CreditorAccNo)

	if _, err := a.mandateRepo.InsertInitiated(ctx, mandate); err != nil {
		return nil, fmt.Errorf("insert INITIATED enach_mandate for %s: %w", refNo, err)
	}

	form, buildErr := a.sbi.BuildRegistrationForm(a.mandateParams(mandate, snapshot))

	// Audit the outbound leg either way. checksum_valid is nil: an outbound
	// build has no transmitted checksum to verify.
	logErr := a.logRepo.Write(ctx, postgres.EnachLogEntry{
		RefNo:     refNo,
		APIName:   domain.EnachAPIRegisterRequest,
		Direction: domain.EnachDirectionOutbound,
		Request:   enachMaskedRequestAudit(form),
		Err:       buildErr,
	})
	if logErr != nil {
		log.Error(ctx, "BuildMandateRequestActivity: failed to write enach_api_log for %s: %v", refNo, logErr)
	}

	if buildErr != nil {
		if mErr := a.mandateRepo.MarkBuildFailed(ctx, refNo, buildErr.Error()); mErr != nil {
			log.Error(ctx, "BuildMandateRequestActivity: failed to mark FAILED for %s: %v", refNo, mErr)
		}
		return nil, fmt.Errorf("build e-NACH registration payload for %s: %w", refNo, buildErr)
	}

	// The payload is now the browser's to submit; from here the reconciler owns
	// the row if SBI never answers.
	if err := a.mandateRepo.MarkRedirected(ctx, refNo); err != nil {
		log.Error(ctx, "BuildMandateRequestActivity: failed to mark REDIRECTED for %s: %v", refNo, err)
	}

	log.Info(ctx, "BuildMandateRequestActivity: mandate payload built ref=%s customer=%d onus=%s ticket=%s",
		refNo, input.CustomerID, enachDerefOr(mandate.OnUsOffUs, ""), ticketNumber)

	return &BuildMandateRequestResult{
		RefNo:            refNo,
		PostURL:          form.PostURL,
		MerchantCode:     form.MerchantCode,
		EncData:          form.EncData,
		ServiceRequestID: requestID,
		TicketNumber:     ticketNumber,
		Status:           domain.EnachStatusRedirected,
	}, nil
}

// rebuildForExisting regenerates the encrypted payload for an attempt that is
// still INITIATED/REDIRECTED, so a customer who reloads the redirect page is
// handed the same ref_no rather than incurring a second Re. 1 charge.
func (a *EnachActivities) rebuildForExisting(ctx context.Context, m *domain.EnachMandate) (*BuildMandateRequestResult, error) {
	snapshot := a.snapshotFromMandate(m)

	form, err := a.sbi.BuildRegistrationForm(a.mandateParams(m, snapshot))
	if err != nil {
		return nil, fmt.Errorf("rebuild e-NACH payload for %s: %w", m.RefNo, err)
	}

	if logErr := a.logRepo.Write(ctx, postgres.EnachLogEntry{
		RefNo:     m.RefNo,
		APIName:   domain.EnachAPIRegisterRequest,
		Direction: domain.EnachDirectionOutbound,
		Request:   enachMaskedRequestAudit(form),
	}); logErr != nil {
		log.Error(ctx, "rebuildForExisting: failed to write enach_api_log for %s: %v", m.RefNo, logErr)
	}

	if m.Status == domain.EnachStatusInitiated {
		if err := a.mandateRepo.MarkRedirected(ctx, m.RefNo); err != nil {
			log.Error(ctx, "rebuildForExisting: failed to mark REDIRECTED for %s: %v", m.RefNo, err)
		}
	}

	return &BuildMandateRequestResult{
		RefNo:            m.RefNo,
		PostURL:          form.PostURL,
		MerchantCode:     form.MerchantCode,
		EncData:          form.EncData,
		ServiceRequestID: enachDerefOr(m.RequestID, ""),
		Status:           domain.EnachStatusRedirected,
	}, nil
}

// ─── PersistMandateResponseActivity ─────────────────────────────────────────

// PersistMandateResponseInput carries SBI's relayed cross-site POST.
type PersistMandateResponseInput struct {
	MerchantCode string `json:"merchant_code"`
	EncData      string `json:"encdata"`
}

// PersistMandateResponseResult is the normalised outcome.
type PersistMandateResponseResult struct {
	RefNo              string `json:"ref_no"`
	SBIRefNo           string `json:"sbi_ref_no,omitempty"`
	NPCIMndtReqID      string `json:"npci_mndt_req_id,omitempty"`
	Status             string `json:"status"`
	StatusDesc         string `json:"status_desc,omitempty"`
	VerificationStatus string `json:"verification_status"`
	Registered         bool   `json:"registered"`
	Duplicate          bool   `json:"duplicate,omitempty"`
	// StartVerification tells the caller whether to kick off the Double
	// Verification workflow. False for a duplicate delivery.
	StartVerification bool `json:"start_verification"`
}

// PersistMandateResponseActivity decrypts, verifies and persists SBI's
// registration response.
//
// Order is fixed and there are no shortcuts (plan §4.5):
//
//  1. decrypt encdata
//  2. recompute the MD5 over the payload minus the checkSum segment
//  3. ONLY if the checksum matches, read `status`
//  4. match ref_no to our row, and match amount (must be the Re. 1 charge)
//  5. treat the result as PROVISIONAL — Double Verification decides
//
// A checksum failure is audited (checksum_valid = false) and then fails closed.
// The status field of an unverified payload is never read.
func (a *EnachActivities) PersistMandateResponseActivity(ctx context.Context, in PersistMandateResponseInput) (*PersistMandateResponseResult, error) {
	// The merchant code arrives in clear. A mismatch means the POST was not
	// meant for us; reject before spending a decrypt on it.
	if in.MerchantCode != "" && a.sbi.MerchantCode != "" && in.MerchantCode != a.sbi.MerchantCode {
		if logErr := a.logRepo.Write(ctx, postgres.EnachLogEntry{
			APIName:   domain.EnachAPIRegisterResponse,
			Direction: domain.EnachDirectionInbound,
			Response:  map[string]string{"merchant_code": in.MerchantCode},
			Err:       fmt.Errorf("merchant_code mismatch"),
		}); logErr != nil {
			log.Error(ctx, "PersistMandateResponseActivity: audit write failed: %v", logErr)
		}
		return nil, fmt.Errorf("merchant_code does not match this environment")
	}

	payload, err := a.sbi.DecryptPayload(in.EncData)
	if err != nil {
		if logErr := a.logRepo.Write(ctx, postgres.EnachLogEntry{
			APIName:   domain.EnachAPIRegisterResponse,
			Direction: domain.EnachDirectionInbound,
			Err:       err,
		}); logErr != nil {
			log.Error(ctx, "PersistMandateResponseActivity: audit write failed: %v", logErr)
		}
		return nil, fmt.Errorf("could not decrypt the mandate response: %w", err)
	}

	params := a.parseResponse(payload)

	// Audit the inbound leg BEFORE acting on it, so even a rejected payload
	// leaves evidence.
	if logErr := a.logRepo.Write(ctx, postgres.EnachLogEntry{
		RefNo:         params.RefNo,
		SBIRefNo:      params.SBIRefNo,
		APIName:       domain.EnachAPIRegisterResponse,
		Direction:     domain.EnachDirectionInbound,
		Response:      map[string]string{"masked_payload": payload.PlainMasked},
		ChecksumValid: postgres.EnachBoolPtr(payload.ChecksumValid),
	}); logErr != nil {
		log.Error(ctx, "PersistMandateResponseActivity: failed to write enach_api_log for %s: %v", params.RefNo, logErr)
	}

	// ─── fail closed on a bad checksum (plan §9.7) ──────────────────────
	if !payload.ChecksumValid {
		log.Error(ctx, "PersistMandateResponseActivity: CHECKSUM MISMATCH for ref=%s — status NOT read", params.RefNo)
		return nil, fmt.Errorf("mandate response failed checksum verification")
	}

	if params.RefNo == "" {
		return nil, fmt.Errorf("mandate response carried no %s", a.sbi.EnachFieldNames[apiclient.EnachFieldRefNo])
	}

	mandate, found, err := a.mandateRepo.GetByRefNoOK(ctx, params.RefNo)
	if err != nil {
		return nil, fmt.Errorf("load mandate %s: %w", params.RefNo, err)
	}
	if !found {
		// A checksum-valid response for a ref_no we never issued would mean our
		// key is compromised or the merchant code is shared. Loud, and rejected.
		log.Error(ctx, "PersistMandateResponseActivity: response for unknown ref_no %s", params.RefNo)
		return nil, fmt.Errorf("no mandate found for reference %s", params.RefNo)
	}

	// ─── amount must be the registration charge ─────────────────────────
	if err := a.verifyAmount(params.Amount, mandate.Amount); err != nil {
		if uErr := a.markResponseFailure(ctx, mandate.RefNo, "amount mismatch in mandate response: "+err.Error()); uErr != nil {
			log.Error(ctx, "PersistMandateResponseActivity: failed to record amount mismatch for %s: %v", mandate.RefNo, uErr)
		}
		return nil, fmt.Errorf("mandate response amount mismatch for %s: %w", mandate.RefNo, err)
	}

	// ─── idempotency (plan §6.6, §9.8) ──────────────────────────────────
	if domain.IsEnachTerminal(mandate.Status) {
		log.Info(ctx, "PersistMandateResponseActivity: ref=%s already terminal (%s) — redelivery ignored", mandate.RefNo, mandate.Status)
		return &PersistMandateResponseResult{
			RefNo:              mandate.RefNo,
			SBIRefNo:           enachDerefOr(mandate.SBIRefNo, ""),
			NPCIMndtReqID:      enachDerefOr(mandate.NPCIMndtReqID, ""),
			Status:             mandate.Status,
			StatusDesc:         enachDerefOr(mandate.StatusDesc, ""),
			VerificationStatus: mandate.VerificationStatus,
			Registered:         mandate.IsRegistered(),
			Duplicate:          true,
			StartVerification:  false,
		}, nil
	}

	newStatus := enachMapBankStatus(params.Status)

	update := postgres.EnachResponseUpdate{Status: newStatus}
	update.SBIRefNo = enachStrPtrOrNil(params.SBIRefNo)
	update.NPCIMndtReqID = enachStrPtrOrNil(params.NPCIMndtReqID)
	update.AuthMode = enachNormaliseAuthMode(params.AuthMode)
	update.StatusDesc = enachStrPtrOrNil(params.StatusDesc)
	if newStatus == domain.EnachStatusFailed || newStatus == domain.EnachStatusRejected {
		reason := params.StatusDesc
		if reason == "" {
			reason = "Mandate registration was not completed at the bank"
		}
		update.FailureReason = &reason
	}

	applied, err := a.mandateRepo.UpdateFromResponse(ctx, mandate.RefNo, update)
	if err != nil {
		return nil, fmt.Errorf("persist mandate response for %s: %w", mandate.RefNo, err)
	}

	log.Info(ctx, "PersistMandateResponseActivity: ref=%s bank_status=%q -> %s applied=%t",
		mandate.RefNo, params.Status, newStatus, applied)

	return &PersistMandateResponseResult{
		RefNo:         mandate.RefNo,
		SBIRefNo:      params.SBIRefNo,
		NPCIMndtReqID: params.NPCIMndtReqID,
		Status:        newStatus,
		StatusDesc:    params.StatusDesc,
		// Still NOT_VERIFIED: the browser response is provisional by contract.
		VerificationStatus: domain.EnachVerificationNotVerified,
		Registered:         false,
		Duplicate:          !applied,
		// Double Verification runs for EVERY attempt, including failures —
		// SRGD Part-II §II is explicit that it is not conditional.
		StartVerification: applied,
	}, nil
}

// markResponseFailure records a validation failure against the row.
func (a *EnachActivities) markResponseFailure(ctx context.Context, refNo, reason string) error {
	_, err := a.mandateRepo.UpdateFromResponse(ctx, refNo, postgres.EnachResponseUpdate{
		Status:        domain.EnachStatusFailed,
		FailureReason: &reason,
		StatusDesc:    &reason,
	})
	return err
}
