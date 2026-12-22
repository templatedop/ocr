package workflows

import (
	"time"

	"customer-service/core/dto"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerExistsCheckWorkflow checks if a customer exists
// [WF-15] Customer Existence Check Workflow
func CustomerExistsCheckWorkflow(ctx workflow.Context, input dto.CustomerExistsInput) (*dto.CustomerExistsOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerExistsCheckWorkflow started", "lookupBy", input.LookupBy, "value", input.Value)

	// Set workflow options for lightweight check
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 5,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 2,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	// Execute the existence check activity 
	var output dto.CustomerExistsOutput
	err := workflow.ExecuteActivity(ctx, "CheckCustomerExists", input).Get(ctx, &output)
	if err != nil {
		logger.Error("CustomerExistsCheckWorkflow failed", "error", err)
		return nil, err
	}

	logger.Info("CustomerExistsCheckWorkflow completed", "found", output.Found)
	return &output, nil
}