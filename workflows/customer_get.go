package workflows

import (
	"time"

	"customer-service/core/dto"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerGetWorkflow retrieves customer data by ID or number
// [WF-13] Customer Get Workflow
func CustomerGetWorkflow(ctx workflow.Context, input dto.CustomerGetInput) (*dto.CustomerGetOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerGetWorkflow started", "customer_id", input.CustomerID, "customer_number", input.CustomerNumber)

	// Set workflow options
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2.0,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	var output *dto.CustomerGetOutput
	var err error

	// Determine which activity to call based on input
	if input.CustomerID != "" {
		err = workflow.ExecuteActivity(ctx, "GetCustomerByID", input).Get(ctx, &output) 
	} else if input.CustomerNumber != "" {
		err = workflow.ExecuteActivity(ctx, "GetCustomerByNumber", input).Get(ctx, &output)
	} else {
		return nil, temporal.NewApplicationError("INVALID_INPUT", "Must provide either customer_id or customer_number", nil)
	}

	if err != nil {
		logger.Error("Customer get failed", "error", err.Error())
		return nil, err
	}

	logger.Info("CustomerGetWorkflow completed", "customer_id", output.CustomerID)
	return output, nil
}