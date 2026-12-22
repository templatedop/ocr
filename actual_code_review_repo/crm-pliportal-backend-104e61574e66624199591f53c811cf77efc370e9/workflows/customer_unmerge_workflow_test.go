package workflows

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"customer-service/activities"
)

func TestManualUnmergeWorkflow_CPChannel_SkipsDataEntry(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()

	env.RegisterWorkflow(ManualUnmergeWorkflow)

	// Mock activities
	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.StoreWorkflowStateInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDStoreWorkflowState"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.EvaluateEligibilityInput) (*activities.EvaluateEligibilityResult, error) {
		return &activities.EvaluateEligibilityResult{Eligible: true}, nil
	}, activity.RegisterOptions{Name: "EvaluateUnmergeEligibility"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.AssignToCPCInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDAssignToCPC"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.UpdateStatusInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDUpdateStatus"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.ExecuteUnmergeInput) (*activities.ExecuteUnmergeResult, error) {
		return &activities.ExecuteUnmergeResult{Restored: true}, nil
	}, activity.RegisterOptions{Name: "ExecuteUnmerge"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.GenerateAckReceiptInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDGenerateAckReceipt"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.NotifyPMInput) (*activities.NotifyPMResult, error) {
		return &activities.NotifyPMResult{PoliciesNotified: 1, Success: true}, nil
	}, activity.RegisterOptions{Name: "NotifyPolicyManagement"})

	env.OnActivity("CIDStoreWorkflowState", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("EvaluateUnmergeEligibility", mock.Anything, mock.Anything).Return(&activities.EvaluateEligibilityResult{Eligible: true}, nil)
	env.OnActivity("CIDAssignToCPC", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("CIDUpdateStatus", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("ExecuteUnmerge", mock.Anything, mock.Anything).Return(&activities.ExecuteUnmergeResult{Restored: true}, nil)
	env.OnActivity("CIDGenerateAckReceipt", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("NotifyPolicyManagement", mock.Anything, mock.Anything).Return(&activities.NotifyPMResult{PoliciesNotified: 1, Success: true}, nil)

	// CP channel: skips data-entry and starts directly at PENDING_QC
	input := CIDWorkflowInput{
		RequestID:    "REQ-UNMERGE-CP-001",
		TicketNumber: "TKT-UNMERGE-CP-001",
		Channel:      "CP",
		CustomerID:   1001,
		InitiatedBy:  "101",
	}

	// 1. QC Forward -> moves to PENDING_APPROVAL
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalQCDecision, QCDecisionPayload{
			Decision:   QCDecisionForward,
			ReviewedBy: "201",
			Remarks:    "QC Passed",
		})
	}, 100*time.Millisecond)

	// 2. Approver approves -> executes unmerge -> COMPLETED
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalApprovalDecision, ApprovalDecisionPayload{
			Decision:   "APPROVE",
			ApprovedBy: "301",
			Reason:     "Approved unmerge",
		})
	}, 200*time.Millisecond)

	env.ExecuteWorkflow(ManualUnmergeWorkflow, input)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func TestManualUnmergeWorkflow_IMSChannel_RequiresDataEntry(t *testing.T) {
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()

	env.RegisterWorkflow(ManualUnmergeWorkflow)

	// Mock activities
	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.StoreWorkflowStateInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDStoreWorkflowState"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.EvaluateEligibilityInput) (*activities.EvaluateEligibilityResult, error) {
		return &activities.EvaluateEligibilityResult{Eligible: true}, nil
	}, activity.RegisterOptions{Name: "EvaluateUnmergeEligibility"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.AssignToCPCInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDAssignToCPC"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.UpdateStatusInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDUpdateStatus"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.ExecuteUnmergeInput) (*activities.ExecuteUnmergeResult, error) {
		return &activities.ExecuteUnmergeResult{Restored: true}, nil
	}, activity.RegisterOptions{Name: "ExecuteUnmerge"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.GenerateAckReceiptInput) error {
		return nil
	}, activity.RegisterOptions{Name: "CIDGenerateAckReceipt"})

	env.RegisterActivityWithOptions(func(ctx context.Context, input activities.NotifyPMInput) (*activities.NotifyPMResult, error) {
		return &activities.NotifyPMResult{PoliciesNotified: 1, Success: true}, nil
	}, activity.RegisterOptions{Name: "NotifyPolicyManagement"})

	env.OnActivity("CIDStoreWorkflowState", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("EvaluateUnmergeEligibility", mock.Anything, mock.Anything).Return(&activities.EvaluateEligibilityResult{Eligible: true}, nil)
	env.OnActivity("CIDAssignToCPC", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("CIDUpdateStatus", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("ExecuteUnmerge", mock.Anything, mock.Anything).Return(&activities.ExecuteUnmergeResult{Restored: true}, nil)
	env.OnActivity("CIDGenerateAckReceipt", mock.Anything, mock.Anything).Return(nil)
	env.OnActivity("NotifyPolicyManagement", mock.Anything, mock.Anything).Return(&activities.NotifyPMResult{PoliciesNotified: 1, Success: true}, nil)

	// IMS channel: requires documents submitted and data-entry
	input := CIDWorkflowInput{
		RequestID:    "REQ-UNMERGE-IMS-001",
		TicketNumber: "TKT-UNMERGE-IMS-001",
		Channel:      "IMS",
		CustomerID:   2001,
		InitiatedBy:  "102",
	}

	// 1. Documents uploaded -> signal documents_submitted -> enters DATA_ENTRY_IN_PROGRESS
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalDocumentsSubmitted, activities.DocumentsSubmittedPayload{
			RequestID:         "REQ-UNMERGE-IMS-001",
			UploadedDocuments: []string{"DOC-001"},
			SubmittedBy:       "102",
		})
	}, 100*time.Millisecond)

	// 2. Data entry submitted (or docs resubmitted) -> moves to PENDING_QC
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalDocumentsSubmitted, activities.DocumentsSubmittedPayload{
			RequestID:         "REQ-UNMERGE-IMS-001",
			UploadedDocuments: []string{"DOC-001"},
			SubmittedBy:       "103",
		})
	}, 200*time.Millisecond)

	// 3. QC Forward -> moves to PENDING_APPROVAL
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalQCDecision, QCDecisionPayload{
			Decision:   QCDecisionForward,
			ReviewedBy: "201",
			Remarks:    "Data entry and docs verified",
		})
	}, 300*time.Millisecond)

	// 4. Approver approves -> executes unmerge -> COMPLETED
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalApprovalDecision, ApprovalDecisionPayload{
			Decision:   "APPROVE",
			ApprovedBy: "301",
			Reason:     "Unmerge granted",
		})
	}, 400*time.Millisecond)

	env.ExecuteWorkflow(ManualUnmergeWorkflow, input)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}
