package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) UpdateCustomerIdentity(ctx context.Context, input dto.CustomerUpdateIdentityInput) (*dto.CustomerUpdateIdentityOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdateCustomerIdentity activity started", "customer_id", input.CustomerID)

	fields := make(map[string]interface{})
	for key, value := range input.Updates {
		fields[key] = value
	}

	newVersion, err := a.customerRepo.UpdateIdentity(ctx, input.CustomerID, fields, input.Version)
	if err != nil {
		if err.Error() == "OPTIMISTIC_LOCK_CONFLICT" {
			return nil, temporal.NewNonRetryableApplicationError(
				"OPTIMISTIC_LOCK_CONFLICT",
				"OptimisticLockConflict",
				err,
			)
		}
		return nil, fmt.Errorf("UPDATE_FAILED: %w", err)
	}

	output := &dto.CustomerUpdateIdentityOutput{
		CustomerID: input.CustomerID,
		Version:    newVersion,
		UpdatedAt:  "NOW",
	}

	logger.Info("UpdateCustomerIdentity activity completed", "customer_id", input.CustomerID, "new_version", newVersion)
	return output, nil
}

func (a *Activities) UpdateDocumentRefs(ctx context.Context, input dto.CustomerUpdateDocRefsInput) (*dto.CustomerUpdateDocRefsOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdateDocumentRefs activity started", "customer_id", input.CustomerID)

	output, err := a.customerRepo.UpdateDocRefs(ctx, input.CustomerID, input)
	if err != nil {
		return nil, err
	}

	logger.Info("UpdateDocumentRefs activity completed", "customer_id", input.CustomerID)
	return output, nil
}
