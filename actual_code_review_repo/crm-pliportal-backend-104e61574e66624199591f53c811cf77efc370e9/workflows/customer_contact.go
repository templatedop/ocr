package workflows

import (
	"time"

	"customer-service/core/dto"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerContactWorkflow handles customer contact operations
// [WF-06] Contact Workflow
func CustomerContactWorkflow(ctx workflow.Context, input dto.CustomerContactInput) (*dto.CustomerContactOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerContactWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND", "CONTACT_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerContactOutput
	var err error

	// Action-based dispatcher 
	switch input.Action { 
	case "CREATE":
		err = workflow.ExecuteActivity(ctx, "CreateContact", input).Get(ctx, &output)
	case "UPDATE":
		err = workflow.ExecuteActivity(ctx, "UpdateContact", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetContacts", input).Get(ctx, &output) 
	default:
		logger.Error("Invalid contact action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_CONTACT_ACTION", "Invalid contact action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerContactWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerContactWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}