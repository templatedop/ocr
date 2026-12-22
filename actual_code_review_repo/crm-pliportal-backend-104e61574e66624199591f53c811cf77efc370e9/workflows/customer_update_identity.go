package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerUpdateIdentityWorkflow updates customer identity information
// [WF-02] Identity Update Workflow
func CustomerUpdateIdentityWorkflow(ctx workflow.Context, input dto.CustomerUpdateIdentityInput) (*dto.CustomerUpdateIdentityOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerUpdateIdentityWorkflow started", "customerID", input.CustomerID)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	// Execute the update activity
	var output dto.CustomerUpdateIdentityOutput
	err := workflow.ExecuteActivity(ctx, "UpdateCustomerIdentity", input).Get(ctx, &output)
	if err != nil {
		logger.Error("CustomerUpdateIdentityWorkflow failed", "error", err)
		return nil, err
	}

	logger.Info("CustomerUpdateIdentityWorkflow completed", "customerID", input.CustomerID)
	return &output, nil
}
