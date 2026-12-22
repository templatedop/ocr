package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerBulkLookupWorkflow performs bulk customer lookup
// [WF-16] Bulk Lookup Workflow
func CustomerBulkLookupWorkflow(ctx workflow.Context, input dto.CustomerBulkLookupInput) (*dto.CustomerBulkLookupOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerBulkLookupWorkflow started", "customerCount", len(input.CustomerIDs))

	// Validate batch size (max 100)
	if len(input.CustomerIDs) > 100 {
		logger.Error("Batch size exceeds limit", "size", len(input.CustomerIDs), "limit", 100)
		return nil, temporal.NewNonRetryableApplicationError("BATCH_SIZE_EXCEEDED", "Batch size exceeds maximum limit of 100", nil)
	}

	// Set workflow options for batch operation
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 30,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	// Execute the bulk lookup activity
	var output dto.CustomerBulkLookupOutput
	err := workflow.ExecuteActivity(ctx, "BulkLookupCustomers", input).Get(ctx, &output)
	if err != nil {
		logger.Error("CustomerBulkLookupWorkflow failed", "error", err)
		return nil, err
	}

	logger.Info("CustomerBulkLookupWorkflow completed", "foundCount", len(output.Customers))
	return &output, nil
}
