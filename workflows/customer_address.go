package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerAddressWorkflow handles customer address operations
// [WF-05] Address Workflow - BRD Section 5.5.4
func CustomerAddressWorkflow(ctx workflow.Context, input dto.CustomerAddressInput) (*dto.CustomerAddressOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerAddressWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND", "ADDRESS_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerAddressOutput
	var err error

	// Action-based dispatcher
	switch input.Action {
	case "CREATE":
		err = workflow.ExecuteActivity(ctx, "CreateAddress", input).Get(ctx, &output)
	case "UPDATE":
		err = workflow.ExecuteActivity(ctx, "UpdateAddress", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetAddresses", input).Get(ctx, &output)
	default:
		logger.Error("Invalid address action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_ADDRESS_ACTION", "Invalid address action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerAddressWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerAddressWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}
