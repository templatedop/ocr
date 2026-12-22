package workflows

import (
	"time"

	"customer-service/core/dto"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// CustomerPaymentInstrumentWorkflow handles customer payment instrument operations
// [WF-09] Payment Instrument Workflow
func CustomerPaymentInstrumentWorkflow(ctx workflow.Context, input dto.CustomerPaymentInstrumentInput) (*dto.CustomerPaymentInstrumentOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("CustomerPaymentInstrumentWorkflow started", "customerID", input.CustomerID, "action", input.Action)

	// Set workflow options
	workflowOptions := workflow.ActivityOptions{
		StartToCloseTimeout: time.Second * 10,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{"VALIDATION_ERROR", "CUSTOMER_NOT_FOUND", "PAYMENT_INSTRUMENT_NOT_FOUND"},
		},
	}
	ctx = workflow.WithActivityOptions(ctx, workflowOptions)

	var output dto.CustomerPaymentInstrumentOutput
	var err error

	// Action-based dispatcher
	switch input.Action {
	case "CREATE":
		err = workflow.ExecuteActivity(ctx, "CreatePaymentInstrument", input).Get(ctx, &output)
	case "UPDATE":
		err = workflow.ExecuteActivity(ctx, "UpdatePaymentInstrument", input).Get(ctx, &output)
	case "GET":
		err = workflow.ExecuteActivity(ctx, "GetPaymentInstruments", input).Get(ctx, &output)
	default:
		logger.Error("Invalid payment instrument action", "action", input.Action)
		return nil, temporal.NewNonRetryableApplicationError("INVALID_PAYMENT_INSTRUMENT_ACTION", "Invalid payment instrument action specified", nil)
	}

	if err != nil {
		logger.Error("CustomerPaymentInstrumentWorkflow failed", "error", err, "action", input.Action)
		return nil, err
	}

	logger.Info("CustomerPaymentInstrumentWorkflow completed", "customerID", input.CustomerID, "action", input.Action)
	return &output, nil
}
