package activities

import (
	"context"
	"customer-service/core/workflowdto"
	repo "customer-service/repo/postgres"
)

// CustomerActivities — master/details/delete operations on customer_core.customer_master
type CustomerActivities struct {
	Repo *repo.CustomerCPCRepository
}

//─── CreateCustomerMaster ────────────────────────────────────────

func (a *CustomerActivities) CreateCustomerMaster(
	ctx context.Context,
	input workflowdto.CustomerCreateInput,
) (int64, error) {
	return a.Repo.CreateMaster(ctx, input)
}

// ─── CreateCustomerDetails ───────────────────────────────────────

func (a *CustomerActivities) CreateCustomerDetails(
	ctx context.Context,
	batch workflowdto.CustomerCreateBatchInput,
) error {
	return a.Repo.CreateDetails(ctx, batch.CustomerID, batch.Input)
}

// ─── DeleteCustomerMaster (compensation) ─────────────────────────

func (a *CustomerActivities) DeleteCustomerMaster(
	ctx context.Context,
	customerID int64,
) error {
	return a.Repo.DeleteMasterByID(ctx, customerID)
}
