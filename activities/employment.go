package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) CreateEmployment(
	ctx context.Context,
	input dto.CustomerEmploymentInput,
) (*dto.CustomerEmploymentOutput, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("CreateEmployment activity started", "customer_id", input.CustomerID)

	err := a.employmentRepo.Create(ctx, input.CustomerID, *input.Employment, input.Reason, input.ApprovedBy)
	if err != nil {
		if err.Error() == "CUSTOMER_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND",
				"CUSTOMER_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("EMPLOYMENT_CREATE_FAILED: %w", err)
	}

	output := &dto.CustomerEmploymentOutput{
		CustomerID: input.CustomerID,
		// Employment: &domain.CustomerEmployment{
		// 	CustomerID: input.CustomerID,
		// 	Occupation: input.Employment.Occupation,
		// },
		Status: "CREATED",
	}

	logger.Info("CreateEmployment activity completed", "customer_id", input.CustomerID)
	return output, nil
}

func (a *Activities) GetEmployment(ctx context.Context, input dto.CustomerEmploymentInput) (*dto.EmploymentOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetEmployment activity started", "customer_id", input.CustomerID)

	employment, err := a.employmentRepo.Get(ctx, input.CustomerID)
	if err != nil {
		if err.Error() == "EMPLOYMENT_DATA_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"EMPLOYMENT_DATA_NOT_FOUND",
				"EMPLOYMENT_DATA_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("EMPLOYMENT_FETCH_FAILED: %w", err)
	}

	output := &dto.EmploymentOutput{
		CustomerID: input.CustomerID,
		Employment: employment,
	}

	logger.Info("GetEmployment activity completed", "customer_id", input.CustomerID)
	return output, nil
}

func (a *Activities) UpdateEmployment(
	ctx context.Context,
	input dto.CustomerEmploymentInput,
) (*dto.CustomerEmploymentOutput, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("UpdateEmployment activity started", "customer_id", input.CustomerID)

	fields := make(map[string]interface{})
	if input.Employment == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"EMPLOYMENT_INPUT_REQUIRED",
			"EMPLOYMENT_INPUT_REQUIRED",
			nil,
		)
	}

	if input.Employment.Occupation != "" {
		fields["occupation"] = input.Employment.Occupation
	}
	if input.Employment.PAODDOCode != "" {
		fields["pao_ddo_code"] = input.Employment.PAODDOCode
	}
	if input.Employment.Qualification != "" {
		fields["qualification"] = input.Employment.Qualification
	}
	if input.Employment.Organization != "" {
		fields["organization"] = input.Employment.Organization
	}
	if input.Employment.Designation != "" {
		fields["designation"] = input.Employment.Designation
	}
	if input.Employment.DateOfEntry != "" {
		parsedDate, err := time.Parse("2006-01-02", input.Employment.DateOfEntry)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				"INVALID_DATE_OF_ENTRY",
				"INVALID_DATE_OF_ENTRY",
				err,
			)
		}
		fields["date_of_entry"] = parsedDate
	}
	if input.Employment.SuperiorDesignation != "" {
		fields["superior_designation"] = input.Employment.SuperiorDesignation
	}
	if input.Employment.MonthlyIncome > 0 {
		fields["monthly_income"] = input.Employment.MonthlyIncome
	}
	if input.Reason != "" {
		fields["change_reason"] = input.Reason
	}
	if input.ApprovedBy != 0 {
		fields["approved_by"] = input.ApprovedBy
	}

	err := a.employmentRepo.Update(ctx, input.CustomerID, fields)
	if err != nil {
		if err.Error() == "CUSTOMER_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND",
				"CUSTOMER_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("EMPLOYMENT_UPDATE_FAILED: %w", err)
	}

	output := &dto.CustomerEmploymentOutput{
		CustomerID: input.CustomerID,
		// Employment: &domain.CustomerEmployment{
		// 	CustomerID: input.CustomerID,
		// 	Occupation: input.Employment.Occupation,
		// },
		Status: "UPDATED",
	}

	logger.Info("UpdateEmployment activity completed", "customer_id", input.CustomerID)
	return output, nil
}
