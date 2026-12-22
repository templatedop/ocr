package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) CreatePaymentInstrument(
	ctx context.Context,
	input dto.CustomerPaymentInstrumentInput,
) (*dto.CustomerPaymentInstrumentOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("CreatePaymentInstrument activity started", "customer_id", input.CustomerID)

	err := a.paymentInstrumentRepo.Create(ctx, input.CustomerID, input.BankAccountID,
		input.InstrumentType, input.MandateReference, input.Frequency,
		input.MaxAmount, input.StartDate, input.EndDate)
	if err != nil {
		switch err.Error() {
		case "CUSTOMER_NOT_FOUND":
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND",
				"CUSTOMER_NOT_FOUND",
				nil,
			)
		case "BANK_ACCOUNT_NOT_FOUND":
			return nil, temporal.NewNonRetryableApplicationError(
				"BANK_ACCOUNT_NOT_FOUND",
				"BANK_ACCOUNT_NOT_FOUND",
				nil,
			)
		default:
			return nil, fmt.Errorf("PAYMENT_INSTRUMENT_CREATE_FAILED: %w", err)
		}
	}

	return &dto.CustomerPaymentInstrumentOutput{
		CustomerID: input.CustomerID,
		Status:     "CREATED",
	}, nil
}

func (a *Activities) GetPaymentInstruments(ctx context.Context, input dto.CustomerPaymentInstrumentInput) (*dto.CustomerPaymentInstrumentListOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetPaymentInstruments activity started", "customer_id", input.CustomerID)

	instruments, err := a.paymentInstrumentRepo.Get(ctx, input.CustomerID)
	if err != nil {
		if err.Error() == "PAYMENT_INSTRUMENT_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"PAYMENT_INSTRUMENT_NOT_FOUND",
				"PAYMENT_INSTRUMENT_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("PAYMENT_INSTRUMENT_FETCH_FAILED: %w", err)
	}

	output := &dto.CustomerPaymentInstrumentListOutput{
		CustomerID:         input.CustomerID,
		PaymentInstruments: instruments,
		Status:             "SUCCESS",
	}

	logger.Info("GetPaymentInstruments activity completed", "count", len(instruments))
	return output, nil
}

func (a *Activities) UpdatePaymentInstrument(
	ctx context.Context,
	input dto.CustomerPaymentInstrumentInput,
) (*dto.CustomerPaymentInstrumentOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UpdatePaymentInstrument activity started", "instrument_id", input.InstrumentID)

	err := a.paymentInstrumentRepo.Update(ctx, input.InstrumentID, input.Status)
	if err != nil {
		if err.Error() == "PAYMENT_INSTRUMENT_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"PAYMENT_INSTRUMENT_NOT_FOUND",
				"PAYMENT_INSTRUMENT_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("PAYMENT_INSTRUMENT_UPDATE_FAILED: %w", err)
	}
	output := &dto.CustomerPaymentInstrumentOutput{
		CustomerID: input.CustomerID,

		Status: input.Status,
	}
	logger.Info("UpdatePaymentInstrument activity completed", "instrument_id", input.InstrumentID)
	return output, nil
}
