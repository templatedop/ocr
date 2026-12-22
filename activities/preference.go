package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) GetPreferences(ctx context.Context, input dto.CustomerPreferenceInput) (*dto.PreferenceOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetPreferences activity started", "customer_id", input.CustomerID)
	preferences, err := a.preferenceRepo.Get(ctx, input.CustomerID)
	if err != nil {
		return nil, fmt.Errorf("PREFERENCE_FETCH_FAILED: %w", err)
	}

	return &dto.CustomerPreferenceOutput{
		CustomerID:  input.CustomerID,
		Preferences: preferences,
		Status:      "FETCHED",
	}, nil
}
func (a *Activities) UpdatePreference(
	ctx context.Context,
	input dto.CustomerPreferenceInput,
) (*dto.CustomerPreferenceOutput, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("UpdatePreferences activity started", "customer_id", input.CustomerID)

	prefs := make([]dto.PreferenceInput, 0, len(input.Preferences))
	for k, v := range input.Preferences {
		prefs = append(prefs, dto.PreferenceInput{Key: k, Value: v})
	}

	err := a.preferenceRepo.Upsert(ctx, input.CustomerID, prefs)
	if err != nil {
		switch err.Error() {
		case "CUSTOMER_NOT_FOUND":
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND", "CUSTOMER_NOT_FOUND", nil)
		default:
			return nil, fmt.Errorf("PREFERENCE_UPDATE_FAILED: %w", err)
		}
	}

	return &dto.CustomerPreferenceOutput{
		CustomerID:  input.CustomerID,
		Preferences: input.Preferences,
		Status:      "UPDATED",
	}, nil
}

func (a *Activities) CreatePreference(
	ctx context.Context,
	input dto.CustomerPreferenceInput,
) (*dto.CustomerPreferenceOutput, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("CreatePreference activity started", "customer_id", input.CustomerID)
	prefs := make([]dto.PreferenceInput, 0, len(input.Preferences))
	for k, v := range input.Preferences {
		prefs = append(prefs, dto.PreferenceInput{Key: k, Value: v})
	}

	err := a.preferenceRepo.Upsert(ctx, input.CustomerID, prefs)
	if err != nil {
		switch err.Error() {
		case "CUSTOMER_NOT_FOUND":
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND", "CUSTOMER_NOT_FOUND", nil)
		default:
			return nil, fmt.Errorf("PREFERENCE_CREATE_FAILED: %w", err)
		}
	}

	return &dto.CustomerPreferenceOutput{
		CustomerID:  input.CustomerID,
		Preferences: input.Preferences,
		Status:      "CREATED",
	}, nil
}
