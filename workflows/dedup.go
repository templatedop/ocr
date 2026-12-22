package workflows

import (
	"customer-service/core/workflowdto"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerDeduplicationWorkflow — searches existing customers by Aadhaar/PAN
// and returns all matches. Does NOT make any auto-block decision; that's the
// parent workflow's job.
func CustomerCPCDeduplicationWorkflow(
	ctx workflow.Context,
	input workflowdto.DedupInput,
) (*workflowdto.DedupOutput, error) {

	logger := workflow.GetLogger(ctx)
	logger.Info("Dedup workflow started", "first_name", input.FirstName)

	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var output workflowdto.DedupOutput
	if err := workflow.ExecuteActivity(
		ctx, "FindDuplicates", input,
	).Get(ctx, &output); err != nil {
		logger.Error("FindDuplicates activity failed", "error", err)
		return nil, err
	}

	return &output, nil
}
