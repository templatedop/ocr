// Package workflows — PMTGW payment gateway workflows.
//
// Unlike the manual NFS journeys (data entry -> QC -> approval), the payment
// gateway flow has no human-decision signals: PaymentIndentWorkflow is a thin
// synchronous wrapper the handler runs and waits on so indent creation gets
// Temporal's retry semantics; PaymentPersistCallbackWorkflow persists the
// inbound callback (awaited by the handler, fast); PaymentAuthorizeWorkflow
// authorizes the collection on SUCCESS — started but NOT awaited by the
// handler, decoupling it from the inbound webhook's response time (see
// docs/PMTGW_Backend_Implementation.md §6).
package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
	"customer-service/core/dto"
)

// paymentActivityOptions mirrors defaultActivityOptions but with a shorter
// timeout/backoff suited to a synchronous, request-path workflow (the caller
// is an HTTP handler waiting on the result) rather than a long-running NFS
// journey.
var paymentActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 45 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
		InitialInterval: 1 * time.Second,
	},
}

// authorizeActivityOptions retries AuthorizeCollectionActivity over minutes, not
// seconds. The customer has already paid when this runs, so a short network
// blip or an IMS restart must not use up every attempt within a few seconds.
// StartToCloseTimeout covers the beimscollections client timeout (30s) plus the
// claim and DB writes. Non-retryable failures (AuthorizeItemsInvalid) still stop
// at once; a transport failure is retried with the SAME Idempotency-Key.
var authorizeActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 60 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts:    6,
		InitialInterval:    5 * time.Second,
		BackoffCoefficient: 2.0,
		MaximumInterval:    2 * time.Minute,
	},
}

// PaymentIndentWorkflow runs CreateIndentActivity and returns
// {indent_id, transaction_id} to the handler. Matches
// docs/PMTGW_Backend_Implementation.md §6.
func PaymentIndentWorkflow(ctx workflow.Context, input PaymentIndentWorkflowInput) (*PaymentIndentWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("PaymentIndentWorkflow start", "transactionID", input.Request.TransactionID)

	ctx = workflow.WithActivityOptions(ctx, paymentActivityOptions)

	var result activities.CreateIndentResult
	if err := workflow.ExecuteActivity(ctx, "CreateIndentActivity", activities.CreateIndentInput{
		Request: input.Request,
	}).Get(ctx, &result); err != nil {
		logger.Error("PaymentIndentWorkflow: CreateIndentActivity failed", "transactionID", input.Request.TransactionID, "error", err)
		return nil, fmt.Errorf("CreateIndentActivity: %w", err)
	}

	logger.Info("PaymentIndentWorkflow completed", "transactionID", result.TransactionID, "indentID", result.IndentID)
	return &PaymentIndentWorkflowResult{
		TransactionID: result.TransactionID,
		IndentID:      result.IndentID,
		Amount:        result.IndentAmount,
		Status:        result.Status,
		QRString:      result.QRString,
	}, nil
}

// PaymentPersistCallbackWorkflow runs PersistCallbackActivity only — a single
// fast DB write. The handler awaits this and returns the ACK immediately, per
// the integration doc's explicit "not to include heavy App/DB logic in the
// callback handler" instruction. When final_status == SUCCESS the handler
// separately STARTS (does not await) PaymentAuthorizeWorkflow, which is what
// decouples the beimscollections authorize call, with its own retries, from
// the inbound webhook's response time.
func PaymentPersistCallbackWorkflow(ctx workflow.Context, input PaymentCallbackWorkflowInput) (*PaymentCallbackWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("PaymentPersistCallbackWorkflow start", "transactionID", input.Payload.TransactionID, "indentID", input.Payload.IndentID)

	ctx = workflow.WithActivityOptions(ctx, paymentActivityOptions)

	var persistResult activities.PersistCallbackResult
	if err := workflow.ExecuteActivity(ctx, "PersistCallbackActivity", activities.PersistCallbackInput{
		Payload: input.Payload,
	}).Get(ctx, &persistResult); err != nil {
		logger.Error("PaymentPersistCallbackWorkflow: PersistCallbackActivity failed", "transactionID", input.Payload.TransactionID, "error", err)
		return nil, fmt.Errorf("PersistCallbackActivity: %w", err)
	}

	logger.Info("PaymentPersistCallbackWorkflow completed", "transactionID", persistResult.TransactionID, "finalStatus", persistResult.FinalStatus)
	return &PaymentCallbackWorkflowResult{
		TransactionID:     persistResult.TransactionID,
		IndentID:          persistResult.IndentID,
		FinalStatus:       persistResult.FinalStatus,
		CallbackAckStatus: persistResult.CallbackAckStatus,
		CallbackAckTime:   persistResult.CallbackAckTime,
	}, nil
}

// PaymentAuthorizeWorkflow runs AuthorizeCollectionActivity. Started
// fire-and-forget by the callback handler (not awaited) once
// PaymentPersistCallbackWorkflow confirms final_status == SUCCESS — its own
// workflow ID (pmtgw-authorize-<transactionID>-<indentID>) makes a
// Temporal-level retry/redelivery of the same callback collapse onto the same
// execution rather than starting a second one, on top of the DB-level
// ClaimAuthorize guard inside the activity itself (§9).
func PaymentAuthorizeWorkflow(ctx workflow.Context, input PaymentAuthorizeWorkflowInput) (*PaymentAuthorizeWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("PaymentAuthorizeWorkflow start", "transactionID", input.TransactionID, "indentID", input.IndentID)

	ctx = workflow.WithActivityOptions(ctx, authorizeActivityOptions)

	var authResult activities.AuthorizeCollectionResult
	if err := workflow.ExecuteActivity(ctx, "AuthorizeCollectionActivity", activities.AuthorizeCollectionInput{
		TransactionID: input.TransactionID,
		IndentID:      input.IndentID,
	}).Get(ctx, &authResult); err != nil {
		logger.Error("PaymentAuthorizeWorkflow: AuthorizeCollectionActivity failed", "transactionID", input.TransactionID, "error", err)
		return nil, fmt.Errorf("AuthorizeCollectionActivity: %w", err)
	}

	logger.Info("PaymentAuthorizeWorkflow completed", "transactionID", input.TransactionID, "authorized", authResult.Authorized)
	return &PaymentAuthorizeWorkflowResult{TransactionID: input.TransactionID, Authorized: authResult.Authorized}, nil
}

// PaymentStatusCheckWorkflow wraps CheckTransactionStatusActivity for the
// EXCEPTIONAL fallback path only (a row still INITIATED/no final_status past
// a configurable age — see handler §7 and the reconciliation job). The
// routine sbiepay-status-check request path reads the DB directly and never
// reaches this workflow, keeping PMTGW polling to the minimum the integration
// doc requires.
func PaymentStatusCheckWorkflow(ctx workflow.Context, input PaymentStatusCheckWorkflowInput) (*dto.StatusCheckResponse, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("PaymentStatusCheckWorkflow start (exceptional fallback)", "transactionID", input.TransactionID, "indentID", input.IndentID)

	ctx = workflow.WithActivityOptions(ctx, paymentActivityOptions)

	var result dto.StatusCheckResponse
	if err := workflow.ExecuteActivity(ctx, "CheckTransactionStatusActivity", activities.CheckTransactionStatusInput{
		TransactionID: input.TransactionID,
		IndentID:      input.IndentID,
	}).Get(ctx, &result); err != nil {
		logger.Error("PaymentStatusCheckWorkflow: CheckTransactionStatusActivity failed", "transactionID", input.TransactionID, "error", err)
		return nil, fmt.Errorf("CheckTransactionStatusActivity: %w", err)
	}
	return &result, nil
}
