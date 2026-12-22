package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerUpdateDocRefsWorkflow updates customer document references
// [WF-03] Document References Update Workflow
func CustomerUpdateDocRefsWorkflow(ctx workflow.Context, input dto.CustomerUpdateDocRefsInput) (*dto.CustomerUpdateDocRefsOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerUpdateDocRefsWorkflow started", "customerID", input.CustomerID)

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
	var output dto.CustomerUpdateDocRefsOutput
	err := workflow.ExecuteActivity(ctx, "UpdateDocumentRefs", input).Get(ctx, &output)
	if err != nil {
		logger.Error("CustomerUpdateDocRefsWorkflow failed", "error", err)
		return nil, err
	}

	logger.Info("CustomerUpdateDocRefsWorkflow completed", "customerID", input.CustomerID)
	return &output, nil
}
