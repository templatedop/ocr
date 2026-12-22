package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

// [BR-CUST-002] CreateAddress combines pincode validation and address creation in single DB round-trip
func (a *Activities) CreateAddress(ctx context.Context, input dto.CustomerAddressInput) (*dto.AddressOutput, error) {

	logger := activity.GetLogger(ctx)

	if len(input.Address) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			"ADDRESS_REQUIRED",
			"ValidationError",
			nil,
		)
	}

	logger.Info("CreateAddress activity started",
		"customer_id", input.CustomerID,
		"address_count", len(input.Address),
	)

	addressID, err := a.addressRepo.CreateWithPincodeValidation(
		ctx,
		input.CustomerID,
		input.ApprovedBy,
		input.Address, // pass slice directly
	)

	if err != nil {
		return nil, err
	}

	output := &dto.AddressOutput{
		AddressID:  addressID,
		CustomerID: input.CustomerID,
		Status:     "CREATED",
	}

	logger.Info("CreateAddress activity completed", "address_id", addressID)

	return output, nil
}

func (a *Activities) GetAddresses(ctx context.Context, input dto.CustomerAddressInput) (*dto.CustomerAddressListOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetAddresses activity started", "customer_id", input.CustomerID)

	addresses, err := a.addressRepo.Get(ctx, input.CustomerID, input.AddressType, input.ActiveOnly)
	if err != nil {
		return nil, fmt.Errorf("ADDRESS_FETCH_FAILED: %w", err)
	}

	output := &dto.CustomerAddressListOutput{
		CustomerID: input.CustomerID,
		Addresses:  addresses,
		Status:     "SUCCESS",
	}

	logger.Info("GetAddresses activity completed", "count", len(addresses))
	return output, nil
}

// [BR-CUST-002] UpdateAddress combines pincode validation and address update in single DB round-trip
// func (a *Activities) UpdateAddress(ctx context.Context, input dto.CustomerAddressInput) (*dto.AddressOutput, error) {
// 	logger := activity.GetLogger(ctx)
// 	logger.Info("UpdateAddress activity started", "customer_id", input.CustomerID, "address_id", input.AddressID)

// 	// Single repository call combining pincode validation and address update
// 	newAddressID, err := a.addressRepo.UpdateVersionedWithPincodeValidation(ctx, input.CustomerID, input.AddressID, input.Address[0], input.ChangeReason, input.ApprovedBy)
// 	if err != nil {
// 		// Error already classified by repository
// 		return nil, err
// 	}

// 	output := &dto.AddressOutput{
// 		AddressID:  newAddressID,
// 		CustomerID: input.CustomerID,
// 		Status:     "UPDATED",
// 	}

// 	logger.Info("UpdateAddress activity completed", "new_address_id", newAddressID)
// 	return output, nil
// }


func (a *Activities) UpdateAddress(
	ctx context.Context,
	input dto.CustomerAddressInput,
) (*dto.AddressOutput, error) {

	logger := activity.GetLogger(ctx)

	if len(input.Address) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			"ADDRESS_REQUIRED",
			"ValidationError",
			nil,
		)
	}

	logger.Info("UpdateAddress started", "customer_id", input.CustomerID)

	err := a.addressRepo.UpdateByCustomerAndType(
		ctx,
		input.CustomerID,
		input.Address,
		input.ChangeReason,
		input.ApprovedBy,
	)

	if err != nil {
		return nil, err
	}

	output := &dto.AddressOutput{
		CustomerID: input.CustomerID,
		Status:     "UPDATED",
	}

	logger.Info("UpdateAddress completed", "customer_id", input.CustomerID)

	return output, nil
}
