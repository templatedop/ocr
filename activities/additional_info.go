package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) UpdateAdditionalInfo(ctx context.Context, input dto.CustomerAdditionalInfoInput) (*dto.CustomerAdditionalInfoOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdateAdditionalInfo activity started", "customer_id", input.CustomerID)

	err := a.additionalInfoRepo.Upsert(ctx, input.CustomerID, *input.AdditionalInfo)
	if err != nil {
		if err.Error() == "CUSTOMER_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND",
				"CUSTOMER_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("ADDITIONAL_INFO_UPDATE_FAILED: %w", err)
	}

	return &dto.CustomerAdditionalInfoOutput{
		CustomerID: input.CustomerID,
		Status:     "UPDATED",
	}, nil
}

func (a *Activities) GetAdditionalInfo(ctx context.Context, input dto.CustomerAdditionalInfoInput) (*dto.AdditionalInfoOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetAdditionalInfo activity started", "customer_id", input.CustomerID)

	info, err := a.additionalInfoRepo.Get(ctx, input.CustomerID)
	if err != nil {
		switch err.Error() {
		case "CUSTOMER_NOT_FOUND":
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND", "CUSTOMER_NOT_FOUND", nil)
		case "ADDITIONAL_INFO_NOT_FOUND":
			return nil, temporal.NewNonRetryableApplicationError(
				"ADDITIONAL_INFO_NOT_FOUND", "ADDITIONAL_INFO_NOT_FOUND", nil)
		default:
			return nil, fmt.Errorf("ADDITIONAL_INFO_FETCH_FAILED: %w", err)
		}
	}

	return &dto.CustomerAdditionalInfoOutput{
		CustomerID:     input.CustomerID,
		AdditionalInfo: info,
		Status:         "FETCHED",
	}, nil
}
