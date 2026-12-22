package workflows

import (
	"context"
	"testing"

	"customer-service/core/dto"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	workflow "go.temporal.io/sdk/workflow"
)

func TestWorkflowRegistration(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()

	options := workflow.RegisterOptions{Name: "CustomerCreateWorkflow"}
	env.RegisterWorkflowWithOptions(CustomerCreateWorkflow, options)
	env.RegisterWorkflow(CustomerDeduplicationWorkflow)

	env.RegisterActivityWithOptions(func(ctx context.Context, input dto.CustomerCreateInput) (*dto.CustomerCreateOutput, error) {
		return nil, nil
	}, activity.RegisterOptions{Name: "CreateCustomer"})

	env.OnActivity("CreateCustomer", mock.Anything, mock.Anything).Return(&dto.CustomerCreateOutput{
		CustomerID: 12345,
		Status:     "ACTIVE",
	}, nil)

	testInput := dto.CustomerCreateInput{
		IdempotencyKey: "test-wf-001",
		ProductType:    "PLI",
		Identity: dto.CustomerIdentityInput{
			FirstName:          "Test",
			LastName:           "User",
			DOB:                "1990-01-01",
			Gender:             "MALE",
			InsuredProposerSame: true,
		},
		Addresses: []dto.AddressInput{
			{
				AddressType: "PERMANENT",
				Line1:       "123 Main Street",
				City:        "Mumbai",
				District:    "Mumbai",
				State:       "Maharashtra",
				Country:     "India",
				PinCode:     "400001",
			},
		},
		Contacts: []dto.ContactInput{
			{
				ContactType: "MOBILE",
				ContactValue: "+919876543210",
				IsPrimary:    true,
			},
		},
	}

	env.ExecuteWorkflow("CustomerCreateWorkflow", testInput)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}
