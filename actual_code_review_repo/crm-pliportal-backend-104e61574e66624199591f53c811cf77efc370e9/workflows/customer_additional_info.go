package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerAdditionalInfoWorkflow handles customer additional information operations
// [WF-11] Additional Information Workflow
func CustomerAdditionalInfoWorkflow(ctx workflow.Context, input dto.CustomerAdditionalInfoInput) (*dto.CustomerAdditionalInfoOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerAdditionalInfoWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerAdditionalInfoOutput
	var err error

	// Action-based dispatcher
	switch input.Action {
	case "UPSERT":
		err = workflow.ExecuteActivity(ctx, "UpdateAdditionalInfo", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetAdditionalInfo", input).Get(ctx, &output)
	default:
		logger.Error("Invalid additional info action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_ADDITIONAL_INFO_ACTION", "Invalid additional info action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerAdditionalInfoWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerAdditionalInfoWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}
