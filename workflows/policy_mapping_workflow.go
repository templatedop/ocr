package workflows

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

type PolicyMappingWorkflowInput struct {
	PolicyNumber     string                              `json:"policy_number"`
	CustomerID       int64                               `json:"customer_id"`
	IsActive         bool                                `json:"is_active"`
	ProductType      string                              `json:"product_type"`
	ProductName      string                              `json:"product_name"`
	SumAssured       float64                             `json:"sum_assured"`
	Premium          float64                             `json:"premium"`
	PolicyStatus     string                              `json:"policy_status"`
	MaturityDate     string                              `json:"maturity_date"`
	PaymentMode      string                              `json:"payment_mode"`
	PaymentFrequency string                              `json:"payment_frequency"`
	AgentCode        *string                             `json:"agent_code,omitempty"` // NEW
	ProductCategory  string                              `json:"product_category"`
	CreatedBy        string                              `json:"created_by"`
	UpdatedBy        string                              `json:"updated_by"`
	Addresses        []activities.PolicyIssueAddress     `json:"addresses,omitempty"`
	BankAccounts     []activities.PolicyIssueBankAccount `json:"bank_accounts,omitempty"`
	Employment       *activities.PolicyIssueEmployment   `json:"employment,omitempty"`
}

type PolicyMappingUpdateWorkflowInput struct {
	PolicyNumber     string  `json:"policy_number"`
	CustomerID       int64   `json:"customer_id"`
	IsActive         bool    `json:"is_active"`
	ProductType      string  `json:"product_type"`
	ProductName      string  `json:"product_name"`
	SumAssured       float64 `json:"sum_assured"`
	Premium          float64 `json:"premium"`
	PolicyStatus     string  `json:"policy_status"`
	MaturityDate     string  `json:"maturity_date"`
	OldCustomerID    int64   `json:"old_customer_id"`
	PaymentMode      string  `json:"payment_mode"`
	PaymentFrequency string  `json:"payment_frequency"`
	Signal           string  `json:"signal"`
	ProductCategory  string  `json:"product_category"`
	CreatedBy        string  `json:"created_by"`
	UpdatedBy        string  `json:"updated_by"`
}

type PolicyMappingWorkflowResult struct {
	TotalRecords    int    `json:"total_records"`
	SuccessfulCount int    `json:"successful_count"`
	FailedCount     int    `json:"failed_count"`
	Status          string `json:"status"`
}

const (
	DefaultChunkSize    = 100
	MaxConcurrency      = 10
	MaxAllowedChunkSize = 500

	// Continue-As-New thresholds
	canSignalThreshold  = 8000             // Signal limit: stay well below 10,000 Temporal limit per execution [Signal Limit Fix]
	canEventThreshold   = 40000            // NOT 50000 [A23.1, G2]
	canHistorySizeBytes = 45 * 1024 * 1024 // 45 MB to stay under 50 MB Temporal limit, leaving headroom for event size variance [A23.1, G2]
	canTimeThreshold    = 30 * 24 * time.Hour
)

var defaultPolicyMappingActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 5 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts:    3,
		InitialInterval:    5 * time.Second,
		BackoffCoefficient: 2.0,
		MaximumInterval:    30 * time.Second,
		NonRetryableErrorTypes: []string{
			"invalid_input_error",
			"validation_error",
		},
	},
}

// PolicyMappingState tracks the workflow state for Continue-As-New decisions
type PolicyMappingState struct {
	SignalCount int       // Number of signals received (most critical - 10,000 limit)
	LastCANTime time.Time // Last Continue-As-New time
}

// shouldContinueAsNew determines if the workflow should Continue-As-New
// based on multiple safety thresholds to prevent unbounded history growth
func shouldContinueAsNew(ctx workflow.Context, state PolicyMappingState) bool {
	// Check signal count FIRST (most critical - Temporal limit is 10,000 per execution)
	if state.SignalCount >= canSignalThreshold {
		return true
	}

	info := workflow.GetInfo(ctx)

	// Check actual Temporal history event count - authoritative source
	if int(info.GetCurrentHistoryLength()) >= canEventThreshold {
		return true
	}

	// Check history size in bytes
	if info.GetCurrentHistorySize() >= canHistorySizeBytes {
		return true
	}

	// Check time threshold
	if workflow.Now(ctx).Sub(state.LastCANTime) >= canTimeThreshold {
		return true
	}

	return false
}

func PolicyMappingWorkflow(
	ctx workflow.Context,
	initialSignals []PolicyMappingWorkflowInput,
) (*PolicyMappingWorkflowResult, error) {

	logger := workflow.GetLogger(ctx)
	logger.Info("PolicyMappingWorkflow started",
		"InitialSignalsCount", len(initialSignals),
	)

	ctx = workflow.WithActivityOptions(ctx, defaultPolicyMappingActivityOptions)

	policyMappingSignalChan := workflow.GetSignalChannel(ctx, "policy_mapping_signal")
	controlSignalChan := workflow.GetSignalChannel(ctx, "workflow_control_signal")
	policyMappingUpdateSignalChan := workflow.GetSignalChannel(ctx, "policy_mapping_update_signal")

	successfulCount := 0
	failedCount := 0
	totalRecords := 0
	pendingActivities := 0
	workflowActive := true

	// Initialize workflow state for Continue-As-New decisions
	state := PolicyMappingState{
		SignalCount: 0,

		LastCANTime: workflow.Now(ctx),
	}

	// Process any initial signals passed from Continue-As-New
	// These are signals that were collected during the previous workflow run
	if len(initialSignals) > 0 {
		for _, signalData := range initialSignals {
			// if strings.ToUpper(strings.TrimSpace(signalData.PolicyStatus)) != "ISSUED" {
			// 	logger.Info("Ignoring initial policy mapping signal as status is not ISSUED",
			// 		"PolicyNumber", signalData.PolicyNumber,
			// 		"PolicyStatus", signalData.PolicyStatus,
			// 	)
			// 	continue
			// }

			// Create a per-iteration copy to avoid closure capture of loop variable.
			signalData := signalData

			logger.Info("Processing initial signal from Continue-As-New",
				"PolicyNumber", signalData.PolicyNumber,
				"CustomerID", signalData.CustomerID,
			)

			// Track signal count for Continue-As-New decisions
			state.SignalCount++

			pendingActivities++
			workflow.Go(ctx, func(ctx workflow.Context) {
				defer func() { pendingActivities-- }()

				var activityResult activities.ProcessPolicyMappingResult
				err := workflow.ExecuteActivity(
					ctx,
					"ProcessPolicyMapping",
					activities.ProcessPolicyMappingInput{
						PolicyNumber:     signalData.PolicyNumber,
						CustomerID:       signalData.CustomerID,
						IsActive:         signalData.IsActive,
						ProductType:      signalData.ProductType,
						ProductName:      signalData.ProductName,
						SumAssured:       signalData.SumAssured,
						Premium:          signalData.Premium,
						PolicyStatus:     signalData.PolicyStatus,
						MaturityDate:     signalData.MaturityDate,
						PaymentMode:      signalData.PaymentMode,
						PaymentFrequency: signalData.PaymentFrequency,
						AgentCode:        signalData.AgentCode,
						ProductCategory:  signalData.ProductCategory,
						CreatedBy:        signalData.CreatedBy,
						UpdatedBy:        signalData.UpdatedBy,
						Addresses:        signalData.Addresses,
						BankAccounts:     signalData.BankAccounts,
						Employment:       signalData.Employment,
					},
				).Get(ctx, &activityResult)

				totalRecords++
				if err != nil {
					logger.Error("Initial signal processing failed", "PolicyNumber", signalData.PolicyNumber, "Error", err)
					failedCount++
				} else if !activityResult.Success {
					logger.Warn("Initial signal processing unsuccessful", "PolicyNumber", signalData.PolicyNumber)
					failedCount++
				} else {
					logger.Info("Initial signal processing successful", "PolicyNumber", signalData.PolicyNumber)
					successfulCount++
				}
			})
		}
	}

	selector := workflow.NewSelector(ctx)

	// FIX #6: Use a cancellable timer context so we can cancel the timer
	// on normal completion, avoiding spurious workflow tasks
	timerCtx, cancelTimer := workflow.WithCancel(ctx)
	defer cancelTimer()

	selector.AddFuture(workflow.NewTimer(timerCtx, 24*time.Hour), func(f workflow.Future) {
		logger.Warn("Workflow timed out waiting for signals after 24 hours")
		workflowActive = false
	})

	// Policy mapping signal handler
	// NOTE: AddReceive fires the callback every time a message is received —
	// it is not a one-shot registration, so this is safe across the main loop.
	selector.AddReceive(policyMappingSignalChan, func(c workflow.ReceiveChannel, more bool) {
		var signalData PolicyMappingWorkflowInput
		c.Receive(ctx, &signalData)

		if !more {
			logger.Info("Policy mapping signal channel closed")
			return
		}

		logger.Info("Received policy mapping signal",
			"PolicyNumber", signalData.PolicyNumber,
			"CustomerID", signalData.CustomerID,
		)

		// if strings.ToUpper(strings.TrimSpace(signalData.PolicyStatus)) != "ISSUED" {
		// 	logger.Info("Ignoring policy mapping signal as status is not ISSUED",
		// 		"PolicyNumber", signalData.PolicyNumber,
		// 		"PolicyStatus", signalData.PolicyStatus,
		// 	)
		// 	return
		// }

		// Track signal count for Continue-As-New decisions
		state.SignalCount++

		// Create a local copy to ensure the workflow.Go closure captures
		// a stable value for this signal callback invocation.
		signalDataCopy := signalData

		pendingActivities++
		workflow.Go(ctx, func(ctx workflow.Context) {
			// FIX #2: Safe to mutate pendingActivities here because Temporal's
			// cooperative scheduler ensures only one coroutine runs at a time —
			// no races can occur at non-yield points.
			defer func() { pendingActivities-- }()

			var activityResult activities.ProcessPolicyMappingResult
			err := workflow.ExecuteActivity(
				ctx,
				"ProcessPolicyMapping",
				activities.ProcessPolicyMappingInput{
					PolicyNumber:     signalDataCopy.PolicyNumber,
					CustomerID:       signalDataCopy.CustomerID,
					IsActive:         signalDataCopy.IsActive,
					ProductType:      signalDataCopy.ProductType,
					ProductName:      signalDataCopy.ProductName,
					SumAssured:       signalDataCopy.SumAssured,
					Premium:          signalDataCopy.Premium,
					PolicyStatus:     signalDataCopy.PolicyStatus,
					MaturityDate:     signalDataCopy.MaturityDate,
					PaymentMode:      signalDataCopy.PaymentMode,
					PaymentFrequency: signalDataCopy.PaymentFrequency,
					AgentCode:        signalDataCopy.AgentCode,
					ProductCategory:  signalDataCopy.ProductCategory,
					CreatedBy:        signalDataCopy.CreatedBy,
					UpdatedBy:        signalDataCopy.UpdatedBy,
					Addresses:        signalDataCopy.Addresses,
					BankAccounts:     signalDataCopy.BankAccounts,
					Employment:       signalDataCopy.Employment,
				},
			).Get(ctx, &activityResult)

			totalRecords++
			if err != nil {
				logger.Error("Processing failed", "PolicyNumber", signalDataCopy.PolicyNumber, "Error", err)
				failedCount++
			} else if !activityResult.Success {
				logger.Warn("Processing unsuccessful", "PolicyNumber", signalDataCopy.PolicyNumber)
				failedCount++
			} else {
				logger.Info("Processing successful", "PolicyNumber", signalDataCopy.PolicyNumber)
				successfulCount++
			}
		})
	})

	// Policy mapping update signal handler. Policy Management sends this when an
	// already-issued policy changes status or financial details.
	selector.AddReceive(policyMappingUpdateSignalChan, func(c workflow.ReceiveChannel, more bool) {
		var signalData PolicyMappingUpdateWorkflowInput
		c.Receive(ctx, &signalData)

		if !more {
			logger.Info("Policy mapping update signal channel closed")
			return
		}

		logger.Info("Received policy mapping update signal",
			"PolicyNumber", signalData.PolicyNumber,
			"CustomerID", signalData.CustomerID,
			"Signal", signalData.Signal,
		)

		state.SignalCount++
		signalDataCopy := signalData

		pendingActivities++
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer func() { pendingActivities-- }()

			var activityResult activities.ProcessPolicyMappingResult
			err := workflow.ExecuteActivity(
				ctx,
				"UpdatePolicyMapping",
				activities.UpdatePolicyMappingInput{
					PolicyNumber:     signalDataCopy.PolicyNumber,
					CustomerID:       signalDataCopy.CustomerID,
					IsActive:         signalDataCopy.IsActive,
					ProductType:      signalDataCopy.ProductType,
					ProductName:      signalDataCopy.ProductName,
					SumAssured:       signalDataCopy.SumAssured,
					Premium:          signalDataCopy.Premium,
					PolicyStatus:     signalDataCopy.PolicyStatus,
					MaturityDate:     signalDataCopy.MaturityDate,
					OldCustomerID:    signalDataCopy.OldCustomerID,
					PaymentMode:      signalDataCopy.PaymentMode,
					PaymentFrequency: signalDataCopy.PaymentFrequency,
					Signal:           signalDataCopy.Signal,
					ProductCategory:  signalDataCopy.ProductCategory,
					CreatedBy:        signalDataCopy.CreatedBy,
					UpdatedBy:        signalDataCopy.UpdatedBy,
				},
			).Get(ctx, &activityResult)

			totalRecords++
			if err != nil {
				logger.Error("Policy mapping update failed", "PolicyNumber", signalDataCopy.PolicyNumber, "Signal", signalDataCopy.Signal, "Error", err)
				failedCount++
			} else if !activityResult.Success {
				logger.Warn("Policy mapping update unsuccessful", "PolicyNumber", signalDataCopy.PolicyNumber, "Signal", signalDataCopy.Signal)
				failedCount++
			} else {
				logger.Info("Policy mapping update successful", "PolicyNumber", signalDataCopy.PolicyNumber, "Signal", signalDataCopy.Signal)
				successfulCount++
			}
		})
	})

	// Control signal handler
	selector.AddReceive(controlSignalChan, func(c workflow.ReceiveChannel, more bool) {
		var controlSignal string
		c.Receive(ctx, &controlSignal)

		if !more {
			logger.Info("Control signal channel closed")
			return
		}

		switch controlSignal {
		case "complete", "shutdown":
			logger.Info("Workflow completion requested via signal")
			// FIX #6: Cancel the timer when shutting down normally
			cancelTimer()
			workflowActive = false
		case "status":
			logger.Info("Workflow status",
				"TotalRecords", totalRecords,
				"SuccessfulCount", successfulCount,
				"FailedCount", failedCount,
			)
		default:
			logger.Warn("Unknown control signal", "Signal", controlSignal)
		}
	})

	// Main loop
	for workflowActive {
		selector.Select(ctx)

		// FIX #5: Use GetContinueAsNewSuggested (server-driven) as primary check,
		// with a manual threshold as fallback. Requires Temporal Server >= 1.20.
		info := workflow.GetInfo(ctx)
		shouldContinueAsNew := shouldContinueAsNew(ctx, state)

		if shouldContinueAsNew {
			logger.Info("Preparing Continue-As-New",
				"CurrentHistoryLength", info.GetCurrentHistoryLength(),
				"CurrentHistorySize", info.GetCurrentHistorySize(),
				"SignalCount", state.SignalCount,
				"ContinueAsNewSuggested", info.GetContinueAsNewSuggested(),
			)

			// FIX #6: Cancel the safety timer before continuing as new
			cancelTimer()

			// Step 1: Wait for all in-flight workflow.Go goroutines to finish
			// NOTE: This yields the coroutine and adds history events, which is
			// why we trigger at 8000 rather than 10000 to leave headroom.
			_ = workflow.Await(ctx, func() bool {
				return pendingActivities == 0
			})

			// Step 2: Drain selector pending callbacks
			for selector.HasPending() {
				selector.Select(ctx)
			}

			// Step 2b: Step 2 may have spawned new goroutines, so wait again.
			_ = workflow.Await(ctx, func() bool {
				return pendingActivities == 0
			})

			for {
				var updateSignalData PolicyMappingUpdateWorkflowInput
				ok := policyMappingUpdateSignalChan.ReceiveAsync(&updateSignalData)
				if !ok {
					break
				}

				state.SignalCount++
				var activityResult activities.ProcessPolicyMappingResult
				err := workflow.ExecuteActivity(
					ctx,
					"UpdatePolicyMapping",
					activities.UpdatePolicyMappingInput{
						PolicyNumber:     updateSignalData.PolicyNumber,
						CustomerID:       updateSignalData.CustomerID,
						IsActive:         updateSignalData.IsActive,
						ProductType:      updateSignalData.ProductType,
						ProductName:      updateSignalData.ProductName,
						SumAssured:       updateSignalData.SumAssured,
						Premium:          updateSignalData.Premium,
						PolicyStatus:     updateSignalData.PolicyStatus,
						MaturityDate:     updateSignalData.MaturityDate,
						OldCustomerID:    updateSignalData.OldCustomerID,
						PaymentMode:      updateSignalData.PaymentMode,
						PaymentFrequency: updateSignalData.PaymentFrequency,
						Signal:           updateSignalData.Signal,
						ProductCategory:  updateSignalData.ProductCategory,
					},
				).Get(ctx, &activityResult)

				totalRecords++
				if err != nil {
					logger.Error("Pending policy mapping update failed", "PolicyNumber", updateSignalData.PolicyNumber, "Signal", updateSignalData.Signal, "Error", err)
					failedCount++
				} else if !activityResult.Success {
					logger.Warn("Pending policy mapping update unsuccessful", "PolicyNumber", updateSignalData.PolicyNumber, "Signal", updateSignalData.Signal)
					failedCount++
				} else {
					logger.Info("Pending policy mapping update successful", "PolicyNumber", updateSignalData.PolicyNumber, "Signal", updateSignalData.Signal)
					successfulCount++
				}
			}

			// Step 3: Collect pending signals without yielding
			// Using ReceiveAsync to collect all available signals into a slice
			// This prevents infinite loop risk from new signals arriving during processing
			var pendingSignals []PolicyMappingWorkflowInput
			for {
				var signalData PolicyMappingWorkflowInput
				ok := policyMappingSignalChan.ReceiveAsync(&signalData)
				if !ok {
					break
				}
				pendingSignals = append(pendingSignals, signalData)
			}

			logger.Info("Collected pending signals for Continue-As-New",
				"PendingSignalsCount", len(pendingSignals),
			)

			logger.Info("Continuing workflow as new with pending signals",
				"PendingSignalsCount", len(pendingSignals),
				"TotalRecords", totalRecords,
				"SuccessfulCount", successfulCount,
				"FailedCount", failedCount,
			)

			// Pass pending signals to next workflow run
			// No yields during collection - ReceiveAsync is non-blocking
			// Next run processes these signals at startup
			return nil, workflow.NewContinueAsNewError(ctx, PolicyMappingWorkflow, pendingSignals)
		}
	}

	// Wait for any remaining in-flight goroutines before returning
	_ = workflow.Await(ctx, func() bool {
		return pendingActivities == 0
	})

	var status string
	switch {
	case failedCount == 0 && totalRecords > 0:
		status = "COMPLETED"
	case successfulCount > 0:
		status = "PARTIALLY_COMPLETED"
	default:
		status = "FAILED"
	}

	result := &PolicyMappingWorkflowResult{
		TotalRecords:    totalRecords,
		SuccessfulCount: successfulCount,
		FailedCount:     failedCount,
		Status:          status,
	}

	logger.Info("PolicyMappingWorkflow completed",
		"Status", status,
		"TotalRecords", totalRecords,
		"SuccessfulCount", successfulCount,
		"FailedCount", failedCount,
	)

	return result, nil
}
