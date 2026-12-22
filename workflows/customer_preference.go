package workflows

import (
	"time"

	"customer-service/core/dto"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerPreferenceWorkflow handles customer preference operations
// [WF-10] Preference Workflow
func CustomerPreferenceWorkflow(ctx workflow.Context, input dto.CustomerPreferenceInput) (*dto.CustomerPreferenceOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerPreferenceWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND", "PREFERENCE_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerPreferenceOutput
	var err error

	// Action-based dispatcher
	switch input.Action { 
	case "CREATE":
		err = workflow.ExecuteActivity(ctx, "CreatePreference", input).Get(ctx, &output)
	case "UPDATE":
		err = workflow.ExecuteActivity(ctx, "UpdatePreference", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetPreferences", input).Get(ctx, &output)
	default:
		logger.Error("Invalid preference action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_PREFERENCE_ACTION", "Invalid preference action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerPreferenceWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerPreferenceWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}