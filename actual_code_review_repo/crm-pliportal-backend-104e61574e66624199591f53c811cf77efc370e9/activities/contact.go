package activities

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"fmt"

	"go.temporal.io/sdk/activity"
)

func (a *Activities) CreateContact(
	ctx context.Context,
	input dto.CustomerContactInput,
) (*dto.ContactOutput, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("CreateContact activity started", "customer_id", input.CustomerID)

	err := a.contactRepo.Create(ctx, input.CustomerID, input.Contacts, input.Reason, input.ApprovedBy)
	if err != nil {
		return nil, fmt.Errorf("CONTACT_CREATE_FAILED: %w", err)
	}

	contacts := make([]domain.CustomerContact, 0)

for _, c := range input.Contacts {
	contacts = append(contacts, domain.CustomerContact{
		CustomerID:   input.CustomerID,
		ContactType:  c.ContactType,
		ContactValue: c.ContactValue,
		IsPrimary:    c.IsPrimary,
		IsActive:     true,
	})
}

output := &dto.ContactOutput{
	CustomerID: input.CustomerID,
	// Contacts:   contacts,
	Status:     "CREATED",
}

	logger.Info("CreateContact activity completed", "customer_id", input.CustomerID)

	return output, nil
}

func (a *Activities) UpdateContact(
	ctx context.Context,
	input dto.CustomerContactInput,
) (*dto.ContactOutput, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("UpdateContact activity started", "customer_id", input.CustomerID)

	if len(input.Contacts) == 0 {
		return nil, fmt.Errorf("CONTACT_DATA_REQUIRED")
	}

	err := a.contactRepo.Update(ctx, input.CustomerID, input.Contacts, input.Reason, input.ApprovedBy)
	if err != nil {
		return nil, fmt.Errorf("CONTACT_UPDATE_FAILED: %w", err)
	}

	contacts := make([]domain.CustomerContact, 0)

	for _, c := range input.Contacts {
		contacts = append(contacts, domain.CustomerContact{
			CustomerID:   input.CustomerID,
			ContactType:  c.ContactType,
			ContactValue: c.ContactValue,
			IsPrimary:    c.IsPrimary,
			IsActive:     true,
		})
	}

	output := &dto.ContactOutput{
		CustomerID: input.CustomerID,
		// Contacts:   contacts,
		Status:     "UPDATED",
	}

	logger.Info("UpdateContact activity completed", "customer_id", input.CustomerID)

	return output, nil
}
func (a *Activities) GetContacts(ctx context.Context, input dto.CustomerContactInput) (*dto.CustomerContactListOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("GetContacts activity started", "customer_id", input.CustomerID)

	contacts, err := a.contactRepo.Get(ctx, input.CustomerID, input.ContactType)
	if err != nil {
		return nil, fmt.Errorf("CONTACT_FETCH_FAILED: %w", err)
	}

	output := &dto.CustomerContactListOutput{
		CustomerID: input.CustomerID,
		Contacts:   contacts,
		Status:     "SUCCESS",
	}

	logger.Info("GetContacts activity completed", "count", len(contacts))
	return output, nil
}
