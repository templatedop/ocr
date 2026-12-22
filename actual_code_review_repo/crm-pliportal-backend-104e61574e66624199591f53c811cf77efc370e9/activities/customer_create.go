package activities

import (
	"context"
	"customer-service/core/constants"
	"customer-service/core/dto"
	"fmt"
	"time"

	"go.temporal.io/sdk/activity"
)

// [BR-CUST-006] CreateCustomer combines sequence claim and customer creation in single DB round-trip
func (a *Activities) CreateCustomer(ctx context.Context, input dto.CustomerCreateInput) (*dto.CustomerCreateOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("CreateCustomer activity started", "idempotency_key", input.IdempotencyKey)

	// customerID := uuid.New().String()  // commented by KSSV20022026

	// Single repository call combining sequence claim and customer creation
	err := a.customerRepo.Create(ctx, input)
	if err != nil {
		logger.Error("CreateCustomer failed", "error", err)
		return nil, err
	}

	output := &dto.CustomerCreateOutput{
		Status:    "ACTIVE",
		Action:    "CREATE",
		CreatedAt: time.Now().UTC().Format("2006-01-02 15:04:05"),
	}

	// logger.Info("CreateCustomer activity completed", "customer_id", strconv.FormatInt(customerID, 10))
	return output, nil
}

func (a *Activities) CreateCustomerMaster(
	ctx context.Context,
	input dto.CustomerCreateInput,
) (int64, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("CreateCustomerMaster started")

	customerID, err := a.customerRepo.CreateMaster(ctx, input)
	if err != nil {
		return 0, err
	}

	// Find primary mobile number
	var mobileNumber string
	for _, contact := range input.Contacts {
		if contact.ContactType == "MOBILE" && contact.IsPrimary {
			mobileNumber = contact.ContactValue
			break
		}
	}

	// Fallback to any mobile if no primary mobile exists
	if mobileNumber == "" {
		for _, contact := range input.Contacts {
			if contact.ContactType == "MOBILE" {
				mobileNumber = contact.ContactValue
				break
			}
		}
	}

	// Send SMS only if a mobile number is available
	if mobileNumber != "" {
		message := fmt.Sprintf(
			"Dear %s, thank you for choosing PLI/RPLI. Your Customer ID is %d. Please keep it safe for future reference and portal login - INDIAPOST",
			input.Identity.FirstName,
			customerID,
		)

		err = a.smsClient.SendSMS(
			ctx,
			mobileNumber,
			message,
			constants.TemplateCustomerRegistration,
		)
		if err != nil {
			logger.Error(
				"Failed to send customer registration SMS",
				"CustomerID", customerID,
				"Mobile", mobileNumber,
				"error", err,
			)

			// Decide based on business requirement.
			// If SMS failure should not stop customer creation,
			// just log and continue.
			// If it should fail, return customerID, err.
		} else {
			logger.Info(
				"Customer registration SMS sent successfully",
				"CustomerID", customerID,
				"Mobile", mobileNumber,
			)
		}
	} else {
		logger.Warn(
			"No mobile number found. Skipping customer registration SMS",
			"CustomerID", customerID,
		)
	}

	// Find primary email
	var email string
	for _, contact := range input.Contacts {
		if contact.ContactType == "EMAIL" && contact.IsPrimary {
			email = contact.ContactValue
			break
		}
	}

	// Fallback to any email
	if email == "" {
		for _, contact := range input.Contacts {
			if contact.ContactType == "EMAIL" {
				email = contact.ContactValue
				break
			}
		}
	}

	// Send email only if email address is available
	if email != "" {
		subject := "PLI Customer Registration Successful"

		body := fmt.Sprintf(`
			<html>
				<body style="font-family: Arial, sans-serif; line-height: 1.6; color: #333;">
					<div style="max-width: 600px; margin: 0 auto; padding: 20px;">

						<h2 style="color: #2c3e50;">
							Welcome to Postal Life Insurance Customer Portal
						</h2>

						<p>Dear <strong>%s %s</strong>,</p>

						<p>
							Your registration for the
							<strong>PLI Customer Portal</strong>
							has been completed successfully.
						</p>

						<p>
							Please retain your
							<strong>Customer ID: %d</strong>
							for future reference and portal login.
						</p>

						<p>
							You can now access the PLI Customer Portal using your registered credentials.
						</p>

						<p>
							Thank you for choosing Postal Life Insurance.
						</p>

						<br>

						<p>
							Regards,<br>
							<strong>Postal Life Insurance</strong><br>
							Department of Posts
						</p>

						<hr>

						<p style="font-size:12px;color:#777;">
							This is a system-generated email. Please do not reply to this email.
						</p>

					</div>
				</body>
			</html>`,
			input.Identity.FirstName,
			input.Identity.LastName,
			customerID,
		)

		if err := a.mailClient.SendMail(
			ctx,
			email,
			subject,
			body,
		); err != nil {
			logger.Error(
				"Failed to send customer registration email",
				"CustomerID", customerID,
				"Email", email,
				"error", err,
			)
			// Optional: return customerID, err
		} else {
			logger.Info(
				"Customer registration email sent successfully",
				"CustomerID", customerID,
				"Email", email,
			)
		}
	} else {
		logger.Warn(
			"No email address found. Skipping customer registration email",
			"CustomerID", customerID,
		)
	}

	return customerID, nil
}

// CheckReferenceKeyOwner returns the customer_id that already owns the given
// eKYC reference_key, or 0 if it is unassigned. The workflow uses this to reject
// an eKYC update whose reference_key belongs to a different customer.
func (a *Activities) CheckReferenceKeyOwner(
	ctx context.Context,
	referenceKey string,
) (int64, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("CheckReferenceKeyOwner started")

	return a.customerRepo.GetCustomerIDByReferenceKey(ctx, referenceKey)
}

func (a *Activities) UpdateCustomerMaster(
	ctx context.Context,
	input dto.CustomerCreateInput,
) (int64, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("UpdateCustomerMaster started")

	customerID, err := a.customerRepo.UpdateMaster(ctx, input)
	if err != nil {
		return 0, err
	}

	return customerID, nil
}

func (a *Activities) CreateCustomerDetails(
	ctx context.Context,
	input dto.CustomerCreateBatchInput,
) (string, error) {

	logger := activity.GetLogger(ctx)
	logger.Info("CreateCustomerDetails started", "customer_id", input.CustomerID)

	return a.customerRepo.CreateDetails(ctx, input.CustomerID, input.Input)
}

func (a *Activities) UpdateCustomerDetails(
	ctx context.Context,
	input dto.CustomerCreateBatchInput,
) error {

	logger := activity.GetLogger(ctx)
	logger.Info("UpdateCustomerDetails started", "customer_id", input.CustomerID)

	return a.customerRepo.UpdateDetails(ctx, input.CustomerID, input.Input)
}
func (a *Activities) DeleteCustomerMaster(
	ctx context.Context,
	customerID int64,
) error {

	logger := activity.GetLogger(ctx)
	logger.Warn("DeleteCustomerMaster compensation triggered",
		"customer_id", customerID)

	err := a.customerRepo.DeleteMasterByID(ctx, customerID)
	if err != nil {
		logger.Error("DeleteCustomerMaster failed",
			"customer_id", customerID,
			"error", err.Error())
		return err
	}

	logger.Info("Customer master deleted successfully",
		"customer_id", customerID)

	return nil
}
