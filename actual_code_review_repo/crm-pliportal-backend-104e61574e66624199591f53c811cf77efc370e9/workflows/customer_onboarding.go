package workflows

import (
	"customer-service/core/workflowdto"
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const cpcDecisionTimeout = 30 * 24 * time.Hour

// CustomerOnboardingWorkflow — orchestrates dedup → KYC upload → CPC approval → customer creation.
//
// The workflow exposes an Update handler (UpdateAwaitStaged) so the HTTP caller
// can release in ~250ms with DUPLICATES_FOUND or PENDING_CPC while the workflow
// keeps running for up to 30 days waiting for the CPC operator signal.
func CustomerOnboardingWorkflow(
	ctx workflow.Context,
	input workflowdto.CustomerCreateInput,
) (*workflowdto.CustomerOnboardingOutput, error) {

	logger := workflow.GetLogger(ctx)
	info := workflow.GetInfo(ctx)

	logger.Info("Customer onboarding workflow started",
		"idempotency_key", input.IdempotencyKey,
		"workflow_id", info.WorkflowExecution.ID)

	// ─── Register Query + Update handlers before doing anything ──────
	var initialState workflowdto.InitialState
	initialStateReady := workflow.NewChannel(ctx)
	initialStateSet := false

	publishInitial := func(s workflowdto.InitialState) {
		if initialStateSet {
			return
		}
		initialState = s
		initialStateReady.Send(ctx, nil)
		initialStateSet = true
	}

	if err := workflow.SetQueryHandler(ctx, workflowdto.QueryInitialState,
		func() (workflowdto.InitialState, error) { return initialState, nil },
	); err != nil {
		return nil, fmt.Errorf("set query handler: %w", err)
	}

	if err := workflow.SetUpdateHandler(ctx, workflowdto.UpdateAwaitStaged,
		func(uctx workflow.Context) (workflowdto.InitialState, error) {
			initialStateReady.Receive(uctx, nil)
			return initialState, nil
		},
	); err != nil {
		return nil, fmt.Errorf("set update handler: %w", err)
	}

	// ─── Activity options ───────────────────────────────────────────
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:        time.Second,
			BackoffCoefficient:     2.0,
			MaximumInterval:        time.Minute,
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{"InvalidFileContent", "CustomerAlreadyExists"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	// ═══════════════════════════════════════════════════════════
	// STEP 1: Dedup
	// ═══════════════════════════════════════════════════════════
	dedupInput := buildDedupInput(input)

	childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
		WorkflowRunTimeout: 60 * time.Second,
	})

	var dedupOutput *workflowdto.DedupOutput
	if err := workflow.ExecuteChildWorkflow(
		childCtx, CustomerCPCDeduplicationWorkflow, dedupInput,
	).Get(childCtx, &dedupOutput); err != nil {
		publishInitial(workflowdto.InitialState{Status: "DEDUP_FAILED"})
		return nil, fmt.Errorf("deduplication failed: %w", err)
	}

	if dedupOutput != nil && len(dedupOutput.Matches) > 0 {
		logger.Info("Duplicates found, ending workflow",
			"match_count", len(dedupOutput.Matches))

		publishInitial(workflowdto.InitialState{
			Status:       "DUPLICATES_FOUND",
			DedupMatches: dedupOutput.Matches,
		})

		return &workflowdto.CustomerOnboardingOutput{
			Status:       "DUPLICATES_FOUND",
			DedupMatches: dedupOutput.Matches,
			CompletedAt:  workflow.Now(ctx).UTC().Format(time.RFC3339),
		}, nil
	}

	// ═══════════════════════════════════════════════════════════
	// STEP 2: Upload KYC documents
	// ═══════════════════════════════════════════════════════════
	var uploadResult workflowdto.KYCUploadResult
	// if err := workflow.ExecuteActivity(
	// 	ctx, "UploadKYCDocuments",
	// 	input.IdempotencyKey, input.KYC.IDProof, input.KYC.AddressProof,
	// ).Get(ctx, &uploadResult); err != nil {
	// 	publishInitial(workflowdto.InitialState{Status: "UPLOAD_FAILED"})
	// 	return nil, fmt.Errorf("document upload failed: %w", err)
	// }

	logger.Info("Documents uploaded",
		"id_proof_key", uploadResult.IDProofKey,
		"address_proof_key", uploadResult.AddressProofKey)

	// ═══════════════════════════════════════════════════════════
	// STEP 3: Stage application for CPC review
	// ═══════════════════════════════════════════════════════════
	deadline := workflow.Now(ctx).UTC().Add(cpcDecisionTimeout)
	stageInput := workflowdto.StageCPCApplicationInput{
		IdempotencyKey:   input.IdempotencyKey,
		WorkflowID:       info.WorkflowExecution.ID,
		WorkflowRunID:    info.WorkflowExecution.RunID,
		Payload:          input,
		UploadResult:     uploadResult,
		DecisionDeadline: deadline.Format(time.RFC3339),
	}

	var stageOutput workflowdto.StageCPCApplicationOutput
	if err := workflow.ExecuteActivity(
		ctx, "StageCPCApplication", stageInput,
	).Get(ctx, &stageOutput); err != nil {
		cleanupCtx := compensationContext(ctx)
		_ = workflow.ExecuteActivity(
			cleanupCtx, "DeleteKYCDocuments", uploadResult,
		).Get(cleanupCtx, nil)

		publishInitial(workflowdto.InitialState{Status: "STAGING_FAILED"})
		return nil, err
	}

	logger.Info("Application staged for CPC",
		"application_id", stageOutput.ApplicationID,
		"application_number", stageOutput.ApplicationNumber)

	// 🔔 Release HTTP caller via Update
	publishInitial(workflowdto.InitialState{
		Status:            "PENDING_CPC",
		ApplicationID:     stageOutput.ApplicationID,
		ApplicationNumber: stageOutput.ApplicationNumber,
	})

	// ═══════════════════════════════════════════════════════════
	// STEP 4: Wait for CPC decision (or 30-day timeout)
	// ═══════════════════════════════════════════════════════════
	decision, err := waitForCPCDecision(ctx)
	if err != nil {
		logger.Warn("CPC decision timeout, auto-rejecting",
			"application_id", stageOutput.ApplicationID)
		return handleRejection(
			ctx, stageOutput, uploadResult,
			workflowdto.CPCRejectSignal{RejectionReason: "Auto-rejected: 30-day CPC review timeout"},
			"EXPIRED",
		)
	}

	if decision.Approve != nil {
		return handleApproval(ctx, input, stageOutput, uploadResult, *decision.Approve)
	}
	return handleRejection(ctx, stageOutput, uploadResult, *decision.Reject, "REJECTED")
}

// ═══════════════════════════════════════════════════════════════════
// Signal handling
// ═══════════════════════════════════════════════════════════════════

type cpcDecision struct {
	Approve *workflowdto.CPCApproveSignal
	Reject  *workflowdto.CPCRejectSignal
}

func waitForCPCDecision(ctx workflow.Context) (*cpcDecision, error) {
	logger := workflow.GetLogger(ctx)
	//info := workflow.GetInfo(ctx)
	approveCh := workflow.GetSignalChannel(ctx, workflowdto.SignalCPCApprove)
	rejectCh := workflow.GetSignalChannel(ctx, workflowdto.SignalCPCReject)

	timerCtx, timerCancel := workflow.WithCancel(ctx)
	defer timerCancel()
	timer := workflow.NewTimer(timerCtx, cpcDecisionTimeout)

	var decision cpcDecision
	var timedOut bool

	selector := workflow.NewSelector(ctx)
	selector.AddReceive(approveCh, func(c workflow.ReceiveChannel, _ bool) {
		var sig workflowdto.CPCApproveSignal
		c.Receive(ctx, &sig)
		decision.Approve = &sig
		logger.Info("CPC approval signal received", "reviewed_by", sig.ReviewedBy)
	})
	selector.AddReceive(rejectCh, func(c workflow.ReceiveChannel, _ bool) {
		var sig workflowdto.CPCRejectSignal
		c.Receive(ctx, &sig)
		decision.Reject = &sig
		logger.Info("CPC rejection signal received", "reviewed_by", sig.ReviewedBy)
	})
	selector.AddFuture(timer, func(_ workflow.Future) {
		timedOut = true
	})
	selector.Select(ctx)

	if timedOut {
		return nil, fmt.Errorf("cpc decision timeout")
	}
	return &decision, nil
}

// ═══════════════════════════════════════════════════════════════════
// Approval path
// ═══════════════════════════════════════════════════════════════════

func handleApproval(
	ctx workflow.Context,
	input workflowdto.CustomerCreateInput,
	stage workflowdto.StageCPCApplicationOutput,
	uploadResult workflowdto.KYCUploadResult,
	approval workflowdto.CPCApproveSignal,
) (*workflowdto.CustomerOnboardingOutput, error) {
	logger := workflow.GetLogger(ctx)
	//info := workflow.GetInfo(ctx)

	// 5a. Create master
	var customerID int64
	if err := workflow.ExecuteActivity(
		ctx, "CreateCustomerMaster", input,
	).Get(ctx, &customerID); err != nil {
		logger.Error("CreateCustomerMaster failed", "error", err)
		return nil, fmt.Errorf("master creation failed post-approval: %w", err)
	}

	// 5b. Create details
	batchInput := workflowdto.CustomerCreateBatchInput{CustomerID: customerID, Input: input}
	if err := workflow.ExecuteActivity(
		ctx, "CreateCustomerDetails", batchInput,
	).Get(ctx, nil); err != nil {
		logger.Error("CreateCustomerDetails failed, rolling back master")
		cctx := compensationContext(ctx)
		_ = workflow.ExecuteActivity(cctx, "DeleteCustomerMaster", customerID).Get(cctx, nil)
		return nil, err
	}

	// 5d. Mark application APPROVED + link customer
	if err := workflow.ExecuteActivity(
		ctx, "FinalizeCPCApplication",
		stage.ApplicationID, "APPROVED", customerID,
		approval.ReviewedBy, approval.ReviewNotes, "",
	).Get(ctx, nil); err != nil {
		logger.Warn("Failed to mark application APPROVED (non-fatal)", "error", err)
	}

	logger.Info("Customer onboarding completed",
		"customer_id", customerID, "application_id", stage.ApplicationID)

	return &workflowdto.CustomerOnboardingOutput{
		Status:            "ACTIVE",
		ApplicationID:     stage.ApplicationID,
		ApplicationNumber: stage.ApplicationNumber,
		CustomerID:        customerID,
		CompletedAt:       workflow.Now(ctx).UTC().Format(time.RFC3339),
	}, nil
}

// ═══════════════════════════════════════════════════════════════════
// Rejection path
// ═══════════════════════════════════════════════════════════════════

func handleRejection(
	ctx workflow.Context,
	stage workflowdto.StageCPCApplicationOutput,
	uploadResult workflowdto.KYCUploadResult,
	rejection workflowdto.CPCRejectSignal,
	finalStatus string,
) (*workflowdto.CustomerOnboardingOutput, error) {

	logger := workflow.GetLogger(ctx)

	if err := workflow.ExecuteActivity(
		ctx, "FinalizeCPCApplication",
		stage.ApplicationID, finalStatus, int64(0),
		rejection.ReviewedBy, rejection.ReviewNotes, rejection.RejectionReason,
	).Get(ctx, nil); err != nil {
		logger.Error("Failed to mark application rejected", "error", err)
	}

	cctx := compensationContext(ctx)
	if cerr := workflow.ExecuteActivity(
		cctx, "DeleteKYCDocuments", uploadResult,
	).Get(cctx, nil); cerr != nil {
		logger.Error("Failed to cleanup MinIO docs", "error", cerr)
	}

	return &workflowdto.CustomerOnboardingOutput{
		Status:            finalStatus,
		ApplicationID:     stage.ApplicationID,
		ApplicationNumber: stage.ApplicationNumber,
		RejectionReason:   rejection.RejectionReason,
		CompletedAt:       workflow.Now(ctx).UTC().Format(time.RFC3339),
	}, nil
}

// ═══════════════════════════════════════════════════════════════════
// Helpers
// ═══════════════════════════════════════════════════════════════════

func compensationContext(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumAttempts:    10,
		},
	})
}

func buildDedupInput(input workflowdto.CustomerCreateInput) workflowdto.DedupInput {
	di := workflowdto.DedupInput{
		FirstName: input.Identity.FirstName,
		LastName:  input.Identity.LastName,
		DOB:       input.Identity.DOB,
	}
	if input.Documents != nil {
		di.Aadhaar = normalize(input.Documents.Aadhaar)
		di.PAN = normalize(input.Documents.PAN)
		di.AadhaarHash = input.Documents.AadhaarHash
		di.PANHash = input.Documents.PANHash
	}
	return di
}
