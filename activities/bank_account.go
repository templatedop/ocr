package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) CreateBankAccount(
	ctx context.Context,
	input dto.CustomerBankAccountInput,
) (*dto.CustomerBankAccountOutput, error) {

	err := a.bankAccountRepo.Create(ctx, input.CustomerID, *input.BankAccount)
	if err != nil {
		if err.Error() == "CUSTOMER_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND", "CUSTOMER_NOT_FOUND", nil)
		}
		return nil, fmt.Errorf("BANK_ACCOUNT_CREATE_FAILED: %w", err)
	}

	return &dto.CustomerBankAccountOutput{
		CustomerID: input.CustomerID,
		Status:     "CREATED",
	}, nil
}
func (a *Activities) GetBankAccounts(
	ctx context.Context,
	input dto.CustomerBankAccountInput,
) (*dto.CustomerBankAccountOutput, error) {

	accounts, err := a.bankAccountRepo.Get(ctx, input.CustomerID, input.Purpose)
	if err != nil {
		if err.Error() == "BANK_ACCOUNT_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"BANK_ACCOUNT_NOT_FOUND",
				"BANK_ACCOUNT_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("BANK_ACCOUNT_FETCH_FAILED: %w", err)
	}

	return &dto.CustomerBankAccountOutput{
		CustomerID:   input.CustomerID,
		BankAccounts: accounts,
		Status:       "FETCHED",
	}, nil
}

func (a *Activities) UpdateBankAccount(
	ctx context.Context,
	input dto.CustomerBankAccountInput,
) (*dto.CustomerBankAccountOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdateBankAccount activity started", "account_id", input.BankAccountID)

	fields := make(map[string]interface{})
	if input.BankAccount.AccountNumber != "" {
		fields["account_number"] = input.BankAccount.AccountNumber
	}
	if input.BankAccount.IFSCCode != "" {
		fields["ifsc_code"] = input.BankAccount.IFSCCode
	}
	if input.BankAccount.BankName != "" {
		fields["bank_name"] = input.BankAccount.BankName
	}

	err := a.bankAccountRepo.Update(ctx, input.BankAccountID, fields)
	if err != nil {
		if err.Error() == "BANK_ACCOUNT_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"BANK_ACCOUNT_NOT_FOUND", "BANK_ACCOUNT_NOT_FOUND", nil)
		}
		return nil, fmt.Errorf("BANK_ACCOUNT_UPDATE_FAILED: %w", err)
	}

	return &dto.CustomerBankAccountOutput{
		CustomerID: input.CustomerID,
		Status:     "UPDATED",
	}, nil
}
