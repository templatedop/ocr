// Package handler — e-NACH return-URL relay (migration 038).
//
// Kept deliberately thin, the same shape as payment_callback.go: await the fast
// workflow (one guarded DB write), return immediately, then START the slow
// Double Verification workflow WITHOUT waiting on it.
//
// Trust model — this is the security-critical endpoint of the journey, so the
// reasoning is written down rather than left implicit:
//
//   - It is NOT customer-authenticated. SBI performs a cross-site form POST to
//     our return URL, and SameSite=Lax session cookies are not sent on one, so
//     no session is available. The transaction is identified by the ref_no
//     found INSIDE the decrypted payload (plan §7.3).
//
//   - Authenticity comes from the AES key plus the MD5 checksum, which only SBI
//     and this service hold — not from the caller's identity. A payload that
//     does not decrypt, or whose checksum does not match, is rejected without
//     its status ever being read (plan §9.7).
//
//   - Nothing in the request body is trusted. merchant_code arrives in clear
//     and is only used to reject a POST meant for a different merchant.
//
//   - Replay is safe. ref_no is unique and the update is guarded against
//     terminal statuses, so a redelivered response returns the stored outcome
//     and starts no second verification chain (plan §6.6, §9.8).
package handler

import (
	"fmt"

	"go.temporal.io/sdk/client"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/core/dto"
	resp "customer-service/handler/response"
	"customer-service/workflows"
)

// MandateResponse receives SBI's registration response, relayed by the portal's
// /api/enach/return route.
//
// Returns the normalised status so that route can 303-redirect the customer to
// the status page with the right ref_no — which is the only reason this is
// awaited rather than fire-and-forget.
func (h *EnachHandler) MandateResponse(
	sctx *serverRoute.Context,
	req EnachResponseRequest,
) (*resp.EnachResponseAck, error) {
	if req.EncData == "" {
		return nil, &apierrors.AppError{Code: 400, Message: "encdata is required"}
	}
	if !h.sbi.HasKey() {
		// Without the key this response cannot be decrypted, and the customer
		// may already have been debited Re. 1 — log loudly enough to be found.
		log.Error(sctx.Ctx, "MandateResponse: received a mandate response but the SBI merchant key is not configured — the payload cannot be decrypted and MUST be reconciled manually")
		return nil, &apierrors.AppError{Code: 503, Message: "Mandate response cannot be processed at the moment."}
	}

	// Step 1 — persist. Awaited: a single guarded DB write, fast by design, and
	// its result determines where the customer is redirected.
	//
	// The workflow ID is derived from the encdata rather than a timestamp so that
	// an SBI retry of the SAME payload collapses onto the SAME execution instead
	// of racing a second one against it.
	persistWorkflowID := fmt.Sprintf("enach-response-%s", enachShortHash(req.EncData))
	persistOptions := client.StartWorkflowOptions{ID: persistWorkflowID, TaskQueue: workflows.TaskQueue}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, persistOptions, workflows.EnachResponseWorkflow, workflows.EnachResponseWorkflowInput{
		MerchantCode: req.MerchantCode,
		EncData:      req.EncData,
	})
	if err != nil {
		log.Error(sctx.Ctx, "MandateResponse: failed to start EnachResponseWorkflow: %v", err)
		return nil, err
	}

	var result workflows.EnachResponseWorkflowResult
	if err := we.Get(sctx.Ctx, &result); err != nil {
		// Decrypt failure, checksum mismatch, unknown ref_no, or amount
		// mismatch. All of these are handled inside the activity, which has
		// already written the enach_api_log evidence row.
		log.Error(sctx.Ctx, "MandateResponse: EnachResponseWorkflow failed: %v", err)
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "The mandate response could not be verified. Our team has been notified.",
		}
	}

	// Step 2 — Double Verification: STARTED, not awaited.
	//
	// Mandatory for every attempt per SRGD Part-II §II, including failures, and
	// it deliberately outlives this HTTP request: it sleeps before the first
	// attempt to let the bank settle, then retries while the answer is PENDING.
	// Awaiting it here would hold SBI's POST open for minutes.
	//
	// Skipped only for a redelivered response, whose original delivery already
	// started a chain under the same workflow ID.
	if result.StartVerification && result.RefNo != "" {
		dvWorkflowID := fmt.Sprintf("enach-verify-%s", result.RefNo)
		dvOptions := client.StartWorkflowOptions{ID: dvWorkflowID, TaskQueue: workflows.TaskQueue}

		if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, dvOptions, workflows.EnachDoubleVerificationWorkflow, workflows.EnachDoubleVerificationWorkflowInput{
			RefNo:               result.RefNo,
			InitialDelaySeconds: h.dvInitialDelaySeconds(),
			RetryDelaySeconds:   h.dvRetryDelaySeconds(),
			MaxAttempts:         h.dvMaxAttempts(),
		}); err != nil {
			// Non-fatal to this response. The reconciliation sweep will pick the
			// row up once the TAT elapses, which is precisely the safety net
			// §II's "irrespective of the reception of responses" requires.
			log.Error(sctx.Ctx, "MandateResponse: failed to start EnachDoubleVerificationWorkflow for %s (the reconciler will retry): %v",
				result.RefNo, err)
		}
	}

	log.Info(sctx.Ctx, "MandateResponse: processed ref=%s status=%s duplicate=%t",
		result.RefNo, result.Status, result.Duplicate)

	return resp.NewEnachResponseAck(dto.EnachResponseResult{
		RefNo:              result.RefNo,
		SBIRefNo:           result.SBIRefNo,
		NPCIMndtReqID:      result.NPCIMndtReqID,
		Status:             result.Status,
		StatusDesc:         result.StatusDesc,
		VerificationStatus: result.VerificationStatus,
		// Always false here: the browser response is provisional, and only
		// Double Verification can make a mandate registered (plan §6.5).
		Registered: false,
		Duplicate:  result.Duplicate,
	}), nil
}

// ─── config accessors ───────────────────────────────────────────────────────

// dvInitialDelaySeconds is the pause before the first verification attempt.
// SBI's browser response can arrive before the bank's own systems have settled,
// so verifying immediately tends to return PENDING and waste an attempt.
func (h *EnachHandler) dvInitialDelaySeconds() int {
	if d := h.cfg.GetDuration("enach.dv.initialdelay"); d > 0 {
		return int(d.Seconds())
	}
	return 30
}

// dvRetryDelaySeconds is the base gap between verification attempts; the
// workflow scales it linearly by attempt number.
func (h *EnachHandler) dvRetryDelaySeconds() int {
	if d := h.cfg.GetDuration("enach.dv.retrydelay"); d > 0 {
		return int(d.Seconds())
	}
	return 60
}

// dvMaxAttempts caps verification attempts before the mandate is marked EXPIRED
// for manual reconciliation with SBI.
func (h *EnachHandler) dvMaxAttempts() int {
	if n := h.cfg.GetInt("enach.dv.maxattempts"); n > 0 {
		return n
	}
	return 5
}

// enachShortHash is a stable, short, non-cryptographic digest used only to derive a
// deterministic Temporal workflow ID from an encdata payload, so that an SBI
// retry of the same payload maps to the same execution.
//
// FNV-1a, not a security primitive and not used as one — the payload's
// authenticity is established by AES + MD5 inside the activity. A collision
// would merely mean two distinct responses shared a workflow ID; the guarded DB
// update and the ref_no uniqueness constraint make that harmless.
func enachShortHash(s string) string {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	var h uint64 = offset64
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return fmt.Sprintf("%016x", h)
}
