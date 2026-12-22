package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerSearchWorkflow searches for customers with filters
// [WF-14] Customer Search Workflow 
func CustomerSearchWorkflow(ctx workflow.Context, input dto.CustomerSearchInput) (*dto.CustomerSearchOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerSearchWorkflow started", "query", input.QueryText)

	// Set workflow options
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var output *dto.CustomerSearchOutput
	err := workflow.ExecuteActivity(ctx, "SearchCustomers", input).Get(ctx, &output)
	if err != nil {
		logger.Error("Customer search failed", "error", err.Error())
		return nil, err
	}

	logger.Info("CustomerSearchWorkflow completed", "matches_found", output.TotalCount)
	return output, nil
}
