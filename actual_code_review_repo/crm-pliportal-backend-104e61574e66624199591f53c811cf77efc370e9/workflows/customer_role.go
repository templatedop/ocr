package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerRoleWorkflow handles customer role operations
// [WF-12] Role Workflow
func CustomerRoleWorkflow(ctx workflow.Context, input dto.CustomerRoleInput) (*dto.CustomerRoleOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerRoleWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND", "ROLE_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerRoleOutput
	var err error

	// Action-based dispatcher
	switch input.Action {
	case "ADD":
		err = workflow.ExecuteActivity(ctx, "AddCustomerRole", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetCustomerRoles", input).Get(ctx, &output)
	case "DEACTIVATE":
		err = workflow.ExecuteActivity(ctx, "DeactivateCustomerRole", input).Get(ctx, &output)
	default:
		logger.Error("Invalid role action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_ROLE_ACTION", "Invalid role action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerRoleWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerRoleWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}
