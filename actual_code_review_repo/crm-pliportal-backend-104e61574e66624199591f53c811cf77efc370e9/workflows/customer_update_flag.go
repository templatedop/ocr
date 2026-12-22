package workflows

import (
	"time"

	"customer-service/core/dto"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerUpdateFlagWorkflow updates customer flags (KYC/AML/FRAUD)
// [WF-04] Flag Update Workflow - BRD Section 5.5.3
func CustomerUpdateFlagWorkflow(ctx workflow.Context, input dto.CustomerUpdateFlagInput) (*dto.CustomerUpdateFlagOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerUpdateFlagWorkflow started", "customerID", input.CustomerID, "flagType", input.FlagType)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerUpdateFlagOutput
	var err error

	// Dispatcher based on flag type
	switch input.FlagType {
	case "KYC":
		err = workflow.ExecuteActivity(ctx, "UpdateKYCStatus", input).Get(ctx, &output)
	case "AML":
		err = workflow.ExecuteActivity(ctx, "UpdateAMLStatus", input).Get(ctx, &output)
	case "FRAUD":
		err = workflow.ExecuteActivity(ctx, "UpdateFraudFlag", input).Get(ctx, &output)
	default:
		logger.Error("Invalid flag type", "flagType", input.FlagType)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_FLAG_TYPE", "Invalid flag type specified", nil)
	}

	if err != nil {
		logger.Error("CustomerUpdateFlagWorkflow failed", "error", err, "flagType", input.FlagType)
		return nil, err
	}

	logger.Info("CustomerUpdateFlagWorkflow completed", "customerID", input.CustomerID, "flagType", input.FlagType)
	return &output, nil
}