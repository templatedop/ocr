package activities

import (
	"context"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *Activities) GetCustomerByID(ctx context.Context, input dto.CustomerGetInput) (*dto.CustomerGetOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetCustomerByID activity started", "customer_id", input.CustomerID)

	output, err := a.customerRepo.GetByID(ctx, input.CustomerID, input.IncludeSections)
	if err != nil {
		if err.Error() == "CUSTOMER_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND",
				"CUSTOMER_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("CUSTOMER_FETCH_FAILED: %w", err)
	}

	logger.Info("GetCustomerByID activity completed", "customer_id", input.CustomerID)
	return output, nil
}

func (a *Activities) GetCustomerByNumber(ctx context.Context, input dto.CustomerGetInput) (*dto.CustomerGetOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetCustomerByNumber activity started", "customer_number", input.CustomerNumber)

	output, err := a.customerRepo.GetByNumber(ctx, input.CustomerNumber, input.IncludeSections)
	if err != nil {
		if err.Error() == "CUSTOMER_NOT_FOUND" {
			return nil, temporal.NewNonRetryableApplicationError(
				"CUSTOMER_NOT_FOUND",
				"CUSTOMER_NOT_FOUND",
				nil,
			)
		}
		return nil, fmt.Errorf("CUSTOMER_FETCH_FAILED: %w", err)
	}

	logger.Info("GetCustomerByNumber activity completed", "customer_number", input.CustomerNumber)
	return output, nil
}

func (a *Activities) SearchCustomers(ctx context.Context, input dto.CustomerSearchInput) (*dto.CustomerSearchOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("SearchCustomers activity started", "query", input.QueryText)

	filters := make(map[string]string)
	if input.Mobile != "" {
		filters["mobile"] = input.Mobile
	}
	
	// if input.PANNumber != "" {
	// 	filters["pan_number"] = input.PANNumber
	// }
	// if input.AadhaarMasked != "" {
	// 	filters["aadhaar_masked"] = input.AadhaarMasked
	// }
	if input.Email != "" {
		filters["email"] = input.Email
	}

	customers, total, err := a.customerRepo.Search(ctx, input.QueryText, filters, input.Page, input.PageSize)
	if err != nil {
		return nil, fmt.Errorf("SEARCH_FAILED: %w", err)
	}

	results := make([]dto.CustomerSearchResult, len(customers))
	for i, c := range customers {
		results[i] = dto.CustomerSearchResult{
			CustomerID:     c.CustomerID,
			CustomerNumber: c.CustomerNumber,
			FirstName:      c.FirstName,
			MiddleName:     stringPtrToString(c.MiddleName),
			LastName:       c.LastName,
			DOB:            c.DOB.Format("2006-01-02"),
			Gender:         c.Gender,
			KYCStatus:      c.KYCStatus,
			Status:         c.Status,
			CreatedAt:      c.CreatedAt.Format("2006-01-02 15:04:05"),
		}
	}

	output := &dto.CustomerSearchOutput{
		Results:    results,
		TotalCount: total,
		Page:       input.Page,
		PageSize:   input.PageSize,
	}

	logger.Info("SearchCustomers activity completed", "total_found", total)
	return output, nil
}

func stringPtrToString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (a *Activities) CheckCustomerExists(ctx context.Context, input dto.CustomerExistsInput) (*dto.CustomerExistsOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("CheckCustomerExists activity started", "lookup_by", input.LookupBy)

	found, customerID, customerNumber, err := a.customerRepo.Exists(ctx, input.LookupBy, input.Value)
	if err != nil {
		return nil, fmt.Errorf("EXISTS_CHECK_FAILED: %w", err)
	}

	output := &dto.CustomerExistsOutput{
		Found:          found,
		CustomerID:     customerID,
		CustomerNumber: customerNumber,
	}

	logger.Info("CheckCustomerExists activity completed", "exists", found)
	return output, nil
}

func (a *Activities) BulkLookupCustomers(ctx context.Context, input dto.CustomerBulkLookupInput) (*dto.CustomerBulkLookupOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("BulkLookupCustomers activity started", "count", len(input.CustomerIDs))

	customers, err := a.customerRepo.BulkLookup(ctx, input.CustomerIDs)
	if err != nil {
		return nil, fmt.Errorf("BULK_LOOKUP_FAILED: %w", err)
	}

	output := &dto.CustomerBulkLookupOutput{
		Customers: customers,
	}

	logger.Info("BulkLookupCustomers activity completed", "found", len(customers))
	return output, nil
}
