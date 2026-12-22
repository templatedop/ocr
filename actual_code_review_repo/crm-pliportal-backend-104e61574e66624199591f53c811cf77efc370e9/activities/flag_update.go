package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"
	"time"

	"go.temporal.io/sdk/activity"
)

func (a *Activities) UpdateKYCStatus(ctx context.Context, input dto.CustomerUpdateFlagInput) (*dto.CustomerUpdateFlagOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdateKYCStatus activity started", "customer_id", input.CustomerID, "status", input.NewValue)

	err := validateKYCTransition(input.NewValue)
	if err != nil {
		return nil, fmt.Errorf("INVALID_KYC_TRANSITION: %w", err)
	}

	err = a.customerRepo.UpdateKYCStatus(ctx, input.CustomerID, input.NewValue, input.KYCLevel)
	if err != nil {
		return nil, fmt.Errorf("KYC_UPDATE_FAILED: %w", err)
	}

	output := &dto.CustomerUpdateFlagOutput{
		CustomerID: input.CustomerID,
		FlagType:   "KYC",
		NewValue:   input.NewValue,
		UpdatedAt:  time.Now().Format("2006-01-02 15:04:05"),
	}

	logger.Info("UpdateKYCStatus activity completed", "customer_id", input.CustomerID)
	return output, nil
}

func (a *Activities) UpdateAMLStatus(ctx context.Context, input dto.CustomerUpdateFlagInput) (*dto.CustomerUpdateFlagOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdateAMLStatus activity started", "customer_id", input.CustomerID, "status", input.NewValue)

	err := validateAMLTransition(input.NewValue)
	if err != nil {
		return nil, fmt.Errorf("INVALID_AML_TRANSITION: %w", err)
	}

	err = a.customerRepo.UpdateAMLStatus(ctx, input.CustomerID, input.NewValue)
	if err != nil {
		return nil, fmt.Errorf("AML_UPDATE_FAILED: %w", err)
	}

	output := &dto.CustomerUpdateFlagOutput{
		CustomerID: input.CustomerID,
		FlagType:   "AML",
		NewValue:   input.NewValue,
		UpdatedAt:  time.Now().Format("2006-01-02 15:04:05"),
	}

	logger.Info("UpdateAMLStatus activity completed", "customer_id", input.CustomerID)
	return output, nil
}

func (a *Activities) UpdateFraudFlag(ctx context.Context, input dto.CustomerUpdateFlagInput) (*dto.CustomerUpdateFlagOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdateFraudFlag activity started", "customer_id", input.CustomerID, "flag", input.NewValue)

	err := validateFraudTransition(input.NewValue)
	if err != nil {
		return nil, fmt.Errorf("INVALID_FRAUD_TRANSITION: %w", err)
	}

	err = a.customerRepo.UpdateFraudFlag(ctx, input.CustomerID, input.NewValue)
	if err != nil {
		return nil, fmt.Errorf("FRAUD_UPDATE_FAILED: %w", err)
	}

	output := &dto.CustomerUpdateFlagOutput{
		CustomerID: input.CustomerID,
		FlagType:   "FRAUD",
		NewValue:   input.NewValue,
		UpdatedAt:  time.Now().Format("2006-01-02 15:04:05"),
	}

	logger.Info("UpdateFraudFlag activity completed", "customer_id", input.CustomerID)
	return output, nil
}

func validateKYCTransition(status string) error {
	validStatuses := map[string]bool{
		"NOT_STARTED": true,
		"IN_PROGRESS": true,
		"VERIFIED":    true,
		"FAILED":      true,
		"EXPIRED":     true,
	}

	if !validStatuses[status] {
		return fmt.Errorf("INVALID_KYC_STATUS")
	}
	return nil
}

func validateAMLTransition(status string) error {
	validStatuses := map[string]bool{
		"NOT_CHECKED": true,
		"CLEAR":       true,
		"FLAGGED":     true,
		"BLOCKED":     true,
	}

	if !validStatuses[status] {
		return fmt.Errorf("INVALID_AML_STATUS")
	}
	return nil
}

func validateFraudTransition(flag string) error {
	validFlags := map[string]bool{
		"NONE":       true,
		"SUSPICIOUS": true,
		"CONFIRMED":  true,
	}

	if !validFlags[flag] {
		return fmt.Errorf("INVALID_FRAUD_FLAG")
	}
	return nil
}
