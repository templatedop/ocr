package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerCreateWorkflow creates a new customer with deduplication check
// [WF-01] Customer Creation Workflow
func CustomerCreateWorkflow(ctx workflow.Context, input dto.CustomerCreateInput) (*dto.CustomerCreateOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerCreateWorkflow started", "idempotency_key", input.IdempotencyKey)

	// Activity options for create step
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    time.Minute,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var dedupOutput *dto.DedupOutput

	dedupInput := dto.DedupInput{
		FirstName: input.Identity.FirstName,
		LastName:  input.Identity.LastName,
		DOB:       input.Identity.DOB,
	}

	if input.Documents != nil {
		panMasked := input.Documents.PANMasked
		if panMasked == "" {
			panMasked = input.Documents.PANNumber
		}
		dedupInput.AadhaarHash = input.Documents.AadhaarMasked
		dedupInput.PANHash = panMasked
	}

	childOpts := workflow.ChildWorkflowOptions{
		WorkflowRunTimeout: time.Second * 60,
	}
	ctx = workflow.WithChildOptions(ctx, childOpts)

	err := workflow.ExecuteChildWorkflow(ctx, CustomerDeduplicationWorkflow, dedupInput).Get(ctx, &dedupOutput)
	if err != nil {
		// Non-blocking (same behavior as parent workflow expectation)
		logger.Warn("Deduplication workflow failed (non-blocking)", "error", err)
	}

	// DUPLICATE CHECK
	if dedupOutput != nil && dedupOutput.MatchesFound > 0 {
		logger.Warn("Duplicate customer  is detected", "matches", dedupOutput.Matches)

		return &dto.CustomerCreateOutput{
			Status:        "DUPLICATE",
			DedupWarnings: dedupOutput.Matches,
		}, nil
	}

	var createOutput *dto.CustomerCreateOutput

	err = workflow.ExecuteActivity(ctx, "CreateCustomer", input).Get(ctx, &createOutput)
	if err != nil {
		logger.Error("Customer creation failed", "error", err)
		return nil, err
	}

	if dedupOutput != nil && dedupOutput.MatchesFound > 0 {
		createOutput.DedupWarnings = dedupOutput.Matches
	}

	logger.Info("CustomerCreateWorkflow completed", "customer_id", createOutput.CustomerID)

	return createOutput, nil
}
