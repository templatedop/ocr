package workflows

import (
	"time"

	"customer-service/core/dto"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerBankAccountWorkflow handles customer bank account operations
// [WF-08] Bank Account Workflow
func CustomerBankAccountWorkflow(ctx workflow.Context, input dto.CustomerBankAccountInput) (*dto.CustomerBankAccountOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerBankAccountWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND", "BANK_ACCOUNT_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerBankAccountOutput
	var err error

	// Action-based dispatcher
	switch input.Action {
	case "CREATE":
		err = workflow.ExecuteActivity(ctx, "CreateBankAccount", input).Get(ctx, &output)
	case "UPDATE":
		err = workflow.ExecuteActivity(ctx, "UpdateBankAccount", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetBankAccounts", input).Get(ctx, &output)
	default:
		logger.Error("Invalid bank account action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_BANK_ACCOUNT_ACTION", "Invalid bank account action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerBankAccountWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerBankAccountWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}