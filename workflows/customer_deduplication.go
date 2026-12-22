package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerDeduplicationWorkflow performs standalone deduplication check
// [WF-17] Deduplication Workflow
func CustomerDeduplicationWorkflow(ctx workflow.Context, input dto.DedupInput) (*dto.DedupOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerDeduplicationWorkflow started", "firstName", input.FirstName, "lastName", input.LastName)

	// Set workflow options for deduplication check
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 30,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumAttempts:    2,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	// Execute the deduplication check activity
	var output dto.DedupOutput
	err := workflow.ExecuteActivity(ctx, "RunDeduplicationCheck", input).Get(ctx, &output)
	if err != nil {
		// Propagate: the caller decides whether a failed check may proceed.
		// CustomerCreateWorkflowSplit refuses to create a customer without it.
		logger.Error("Deduplication check failed", "error", err)
		return nil, err
	}

	logger.Info("CustomerDeduplicationWorkflow completed", "matchesFound", len(output.Matches), "recommendation", output.Recommendation)
	return &output, nil
}
