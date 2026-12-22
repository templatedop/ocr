package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) AddCustomerRole(ctx context.Context, input dto.CustomerRoleInput) (*dto.RoleOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("AddCustomerRole activity started", "customer_id", input.CustomerID, "role_type", input.Role.RoleType)

	roleID, err := a.roleRepo.Add(ctx, input.CustomerID, *input.Role)
	if err != nil {
		if err.Error() == "CUSTOMER_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND", "CUSTOMER_NOT_FOUND", nil)
		}
		return nil, fmt.Errorf("ROLE_ADD_FAILED: %w", err)
	}

	return &dto.CustomerRoleOutput{
		CustomerID: input.CustomerID,
		RoleID:     roleID,
		Status:     "ADDED",
	}, nil
}

func (a *Activities) GetCustomerRoles(ctx context.Context, input dto.CustomerRoleInput) (*dto.CustomerRoleListOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetCustomerRoles activity started", "customer_id", input.CustomerID)

	roles, err := a.roleRepo.Get(ctx, input.CustomerID, input.ActiveOnly, input.RoleTypeFilter)
	if err != nil {
		if err.Error() == "ROLE_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"ROLE_NOT_FOUND", "ROLE_NOT_FOUND", nil)
		}
		return nil, fmt.Errorf("ROLE_FETCH_FAILED: %w", err)
	}
	output := &dto.CustomerRoleListOutput{
		CustomerID: input.CustomerID,
		Roles:      roles,
		Status:     "SUCCESS",
	}

	logger.Info("GetCustomerRoles activity completed", "count", len(roles))
	return output, nil
}

func (a *Activities) DeactivateCustomerRole(ctx context.Context, input dto.CustomerRoleInput) (*dto.CustomerRoleOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("DeactivateCustomerRole activity started", "role_id", input.RoleID)

	err := a.roleRepo.Deactivate(ctx, input.RoleID, input.Reason)
	if err != nil {
		if err.Error() == "ROLE_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"ROLE_NOT_FOUND", "ROLE_NOT_FOUND", nil)
		}
		return nil, fmt.Errorf("ROLE_DEACTIVATE_FAILED: %w", err)
	}

	return &dto.CustomerRoleOutput{
		CustomerID: input.CustomerID,
		RoleID:     input.RoleID,
		Status:     "DEACTIVATED",
	}, nil
}
