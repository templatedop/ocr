package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerEmploymentWorkflow handles customer employment operations
// [WF-07] Employment Workflow
func CustomerEmploymentWorkflow(ctx workflow.Context, input dto.CustomerEmploymentInput) (*dto.CustomerEmploymentOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerEmploymentWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND", "EMPLOYMENT_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerEmploymentOutput
	var err error

	// Action-based dispatcher
	switch input.Action {
	case "CREATE":
		err = workflow.ExecuteActivity(ctx, "CreateEmployment", input).Get(ctx, &output)
	case "UPDATE":
		err = workflow.ExecuteActivity(ctx, "UpdateEmployment", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetEmployment", input).Get(ctx, &output)
	default:
		logger.Error("Invalid employment action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_EMPLOYMENT_ACTION", "Invalid employment action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerEmploymentWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerEmploymentWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}
