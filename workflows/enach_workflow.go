// Package workflows — SBI e-Mandate (NPCI e-NACH) registration workflows.
//
// Like the PMTGW journey and unlike the manual NFS journeys, there are no
// human-decision signals here: the bank is the approver, so nothing routes
// through CPC data entry / QC / approval (plan §8).
//
// Three workflows, with deliberately different awaiting semantics:
//
//	EnachInitiateWorkflow            awaited by the handler (request path)
//	EnachResponseWorkflow            awaited by the relay handler (fast, one write)
//	EnachDoubleVerificationWorkflow  STARTED, NOT awaited — it sleeps, retries,
//	                                 and outlives the HTTP request by design
//
// See docs/ENACH_Registration_Implementation_Plan.md §6.4.
package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// enachActivityOptions is for request-path activities, mirroring
// paymentActivityOptions: the caller is an HTTP handler waiting on the result,
// so the timeout is short and the retries few.
var enachActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 20 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
		InitialInterval: 1 * time.Second,
	},
}

// enachDVActivityOptions is for the Double Verification path, which is OFF the
// request path. A longer timeout and gentler backoff suit a bank endpoint that
// may be slow, and MaximumAttempts is 2 because the workflow itself owns the
// retry loop — the activity increments verification_attempts on every call, so
// letting Temporal retry it aggressively would burn the configured attempt
// budget without the workflow's spacing between attempts.
var enachDVActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 60 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts:    2,
		InitialInterval:    5 * time.Second,
		BackoffCoefficient: 2.0,
	},
}

// enachSweepActivityOptions is for the reconciliation sweep's query activity.
var enachSweepActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 30 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
		InitialInterval: 2 * time.Second,
	},
}

// ─── EnachInitiateWorkflow ──────────────────────────────────────────────────

// EnachInitiateWorkflow runs BuildMandateRequestActivity and returns the
// encrypted payload for the browser to POST to SBI.
//
// A thin synchronous wrapper, exactly like PaymentIndentWorkflow: it exists so
// mandate initiation gets Temporal's retry semantics and a durable history,
// which matters because the activity's first act is to write a DB row that a
// later reconciliation may depend on.
func EnachInitiateWorkflow(ctx workflow.Context, input EnachInitiateWorkflowInput) (*EnachInitiateWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("EnachInitiateWorkflow start", "customerID", input.Request.CustomerID, "policyNumber", input.Request.PolicyNumber)

	ctx = workflow.WithActivityOptions(ctx, enachActivityOptions)

	var result activities.BuildMandateRequestResult
	if err := workflow.ExecuteActivity(ctx, "BuildMandateRequestActivity", activities.BuildMandateRequestInput{
		Request: input.Request,
	}).Get(ctx, &result); err != nil {
		logger.Error("EnachInitiateWorkflow: BuildMandateRequestActivity failed",
			"customerID", input.Request.CustomerID, "error", err)
		return nil, fmt.Errorf("BuildMandateRequestActivity: %w", err)
	}

	logger.Info("EnachInitiateWorkflow completed", "refNo", result.RefNo, "ticket", result.TicketNumber)
	return &EnachInitiateWorkflowResult{
		RefNo:            result.RefNo,
		PostURL:          result.PostURL,
		MerchantCode:     result.MerchantCode,
		EncData:          result.EncData,
		ServiceRequestID: result.ServiceRequestID,
		TicketNumber:     result.TicketNumber,
		Status:           result.Status,
	}, nil
}

// ─── EnachResponseWorkflow ──────────────────────────────────────────────────

// EnachResponseWorkflow persists SBI's browser response — decrypt, verify
// checksum, match ref_no and amount, single write.
//
// Awaited by the relay handler because it is fast and because the handler must
// know the ref_no to redirect the customer to the right status page. The slow
// part (Double Verification) is started separately and not awaited, mirroring
// how payment_callback.go decouples the authorize call.
func EnachResponseWorkflow(ctx workflow.Context, input EnachResponseWorkflowInput) (*EnachResponseWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("EnachResponseWorkflow start")

	ctx = workflow.WithActivityOptions(ctx, enachActivityOptions)

	var result activities.PersistMandateResponseResult
	if err := workflow.ExecuteActivity(ctx, "PersistMandateResponseActivity", activities.PersistMandateResponseInput{
		MerchantCode: input.MerchantCode,
		EncData:      input.EncData,
	}).Get(ctx, &result); err != nil {
		logger.Error("EnachResponseWorkflow: PersistMandateResponseActivity failed", "error", err)
		return nil, fmt.Errorf("PersistMandateResponseActivity: %w", err)
	}

	logger.Info("EnachResponseWorkflow completed",
		"refNo", result.RefNo, "status", result.Status, "duplicate", result.Duplicate)

	return &EnachResponseWorkflowResult{
		RefNo:              result.RefNo,
		SBIRefNo:           result.SBIRefNo,
		NPCIMndtReqID:      result.NPCIMndtReqID,
		Status:             result.Status,
		StatusDesc:         result.StatusDesc,
		VerificationStatus: result.VerificationStatus,
		Registered:         result.Registered,
		Duplicate:          result.Duplicate,
		StartVerification:  result.StartVerification,
	}, nil
}

// ─── EnachDoubleVerificationWorkflow ────────────────────────────────────────

// EnachDoubleVerificationWorkflow runs the mandatory server-to-server
// verification, retrying while the bank's answer is still PENDING.
//
// STARTED, NOT AWAITED by the response handler. Its workflow ID is derived from
// ref_no, so a redelivered SBI response collapses onto the same execution
// instead of starting a second verification chain.
//
// Shape:
//
//	sleep initialDelay (skipped for an on-demand /verify)
//	loop up to maxAttempts:
//	    DoubleVerificationActivity
//	    if not pending -> return (SUCCESS/FAILED/REJECTED, or MISMATCH)
//	    sleep retryDelay * attempt   (linear backoff)
//	exhausted -> MarkVerificationExpiredActivity
//
// The initial delay matters: SBI's response arrives at the browser before the
// bank's own systems have necessarily settled, and verifying too eagerly returns
// PENDING and burns an attempt.
func EnachDoubleVerificationWorkflow(ctx workflow.Context, input EnachDoubleVerificationWorkflowInput) (*EnachDoubleVerificationWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("EnachDoubleVerificationWorkflow start",
		"refNo", input.RefNo, "fromReconciler", input.FromReconciler)

	initialDelay := enachSecondsOr(input.InitialDelaySeconds, 30*time.Second)
	retryDelay := enachSecondsOr(input.RetryDelaySeconds, 60*time.Second)
	maxAttempts := input.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}

	if !input.SkipInitialDelay && initialDelay > 0 {
		if err := workflow.Sleep(ctx, initialDelay); err != nil {
			return nil, fmt.Errorf("double verification initial delay: %w", err)
		}
	}

	ctx = workflow.WithActivityOptions(ctx, enachDVActivityOptions)

	var last activities.DoubleVerificationResult
	var lastErr error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		var result activities.DoubleVerificationResult
		err := workflow.ExecuteActivity(ctx, "DoubleVerificationActivity", activities.DoubleVerificationInput{
			RefNo:          input.RefNo,
			FromReconciler: input.FromReconciler,
		}).Get(ctx, &result)

		if err != nil {
			// A transport/checksum failure. Keep going: the mandate's real state
			// is still unknown, and giving up here would leave a customer who
			// has been charged Re. 1 with no resolution path.
			lastErr = err
			logger.Error("EnachDoubleVerificationWorkflow: attempt failed",
				"refNo", input.RefNo, "attempt", attempt, "error", err)
		} else {
			last = result
			lastErr = nil

			if !result.Pending {
				logger.Info("EnachDoubleVerificationWorkflow completed",
					"refNo", input.RefNo, "attempt", attempt,
					"status", result.Status, "verification", result.VerificationStatus)
				return &EnachDoubleVerificationWorkflowResult{
					RefNo:              result.RefNo,
					SBIRefNo:           result.SBIRefNo,
					Status:             result.Status,
					StatusDesc:         result.StatusDesc,
					VerificationStatus: result.VerificationStatus,
					Registered:         result.Registered,
					Attempts:           result.Attempts,
				}, nil
			}

			logger.Info("EnachDoubleVerificationWorkflow: still pending at the bank",
				"refNo", input.RefNo, "attempt", attempt)
		}

		if attempt < maxAttempts {
			// Linear backoff. Deliberately not exponential: an OFF-US mandate
			// resolves through NPCI ONMAGS on a roughly fixed timescale, so
			// doubling the gap mostly delays the answer rather than sparing the
			// bank load.
			wait := time.Duration(attempt) * retryDelay
			if err := workflow.Sleep(ctx, wait); err != nil {
				return nil, fmt.Errorf("double verification backoff: %w", err)
			}
		}
	}

	// Exhausted without a final answer.
	attempts := last.Attempts
	if attempts == 0 {
		attempts = maxAttempts
	}

	expiredCtx := workflow.WithActivityOptions(ctx, enachActivityOptions)
	if err := workflow.ExecuteActivity(expiredCtx, "MarkVerificationExpiredActivity", activities.MarkVerificationExpiredInput{
		RefNo:    input.RefNo,
		Attempts: attempts,
	}).Get(expiredCtx, nil); err != nil {
		logger.Error("EnachDoubleVerificationWorkflow: failed to mark expired",
			"refNo", input.RefNo, "error", err)
	}

	logger.Error("EnachDoubleVerificationWorkflow: EXPIRED without a final answer",
		"refNo", input.RefNo, "attempts", attempts, "lastError", lastErr)

	return &EnachDoubleVerificationWorkflowResult{
		RefNo:              input.RefNo,
		SBIRefNo:           last.SBIRefNo,
		Status:             "EXPIRED",
		StatusDesc:         "No final response from the bank; manual confirmation with SBI is required.",
		VerificationStatus: last.VerificationStatus,
		Attempts:           attempts,
		Expired:            true,
	}, nil
}

// ─── EnachReconciliationWorkflow ────────────────────────────────────────────

// EnachReconciliationWorkflow sweeps for mandates with no final answer past the
// agreed TAT and verifies each one.
//
// Run on a Temporal cron schedule (enach.dv.reconcileinterval — see
// bootstrap/bootstrapper.go). This is the mechanism that satisfies SRGD §II's
// requirement to verify "irrespective of the reception/non reception of the
// responses": the customer who closed the tab, and the response POST lost in
// transit, are only ever recovered here.
//
// Each candidate is verified SEQUENTIALLY. Concurrency would be easy and is
// deliberately avoided: this hits a bank endpoint whose rate limits are not
// documented, and a backlog draining slowly is strictly better than a backlog
// that gets us throttled.
func EnachReconciliationWorkflow(ctx workflow.Context, input EnachReconciliationWorkflowInput) (*EnachReconciliationWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("EnachReconciliationWorkflow start", "tatSeconds", input.TATSeconds)

	sweepCtx := workflow.WithActivityOptions(ctx, enachSweepActivityOptions)

	var candidates activities.FindReconciliationCandidatesResult
	if err := workflow.ExecuteActivity(sweepCtx, "FindReconciliationCandidatesActivity", activities.FindReconciliationCandidatesInput{
		OlderThanSeconds: input.TATSeconds,
		MaxAttempts:      input.MaxAttempts,
		Limit:            input.BatchLimit,
	}).Get(sweepCtx, &candidates); err != nil {
		logger.Error("EnachReconciliationWorkflow: candidate query failed", "error", err)
		return nil, fmt.Errorf("FindReconciliationCandidatesActivity: %w", err)
	}

	out := &EnachReconciliationWorkflowResult{
		Examined:  len(candidates.RefNos),
		Truncated: candidates.Truncated,
	}
	if len(candidates.RefNos) == 0 {
		logger.Info("EnachReconciliationWorkflow: nothing to reconcile")
		return out, nil
	}

	dvCtx := workflow.WithActivityOptions(ctx, enachDVActivityOptions)

	for _, refNo := range candidates.RefNos {
		var result activities.DoubleVerificationResult
		err := workflow.ExecuteActivity(dvCtx, "DoubleVerificationActivity", activities.DoubleVerificationInput{
			RefNo: refNo,
			// No browser response was received for these, so the Table 11
			// request shape applies and there is nothing to compare against.
			FromReconciler: true,
		}).Get(dvCtx, &result)

		if err != nil {
			out.Failed++
			// One bad mandate must not abort the sweep; the next cycle retries
			// it while its attempt budget lasts.
			logger.Error("EnachReconciliationWorkflow: verification failed", "refNo", refNo, "error", err)
			continue
		}
		if result.VerificationStatus != "NOT_VERIFIED" {
			out.Verified++
		}
	}

	logger.Info("EnachReconciliationWorkflow completed",
		"examined", out.Examined, "verified", out.Verified, "failed", out.Failed, "truncated", out.Truncated)
	return out, nil
}

// enachSecondsOr converts a second count to a Duration, falling back to a default
// when the input is unset.
func enachSecondsOr(seconds int, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}
