// Package activities — Customer ID Merge/Unmerge activity implementations.
//
// WF-CIDM-001: Aadhaar-based CID Merge
//
//	StoreWorkflowState → RequestAadhaarOTP → [otp loop] → VerifyAadhaarOTP →
//	ExecuteMerge → GenerateAckReceipt → UpdateStatus(COMPLETED)
//
// WF-CIDM-002: Manual CID Merge (maker-checker)
//
//	StoreWorkflowState → AssignToCPC → [approval_decision] →
//	[APPROVE] ExecuteMerge → GenerateAckReceipt → UpdateStatus(COMPLETED)
//	[REJECT]  UpdateStatus(REJECTED)
//
// WF-CIDM-003/004: CID Unmerge (Aadhaar / Manual) — same shape, ExecuteUnmerge.
//
// BATCH NOTE: ExecuteMerge / ExecuteUnmerge wrap all policy re-tagging, status
// flips and ledger writes in a single TX inside MergeRepository.
//
// The Aadhaar OTP helpers (resolveAadhaarUID, generateAadhaarOTP,
// verifyAadhaarOTPKYC) and utilities (newUUID, parseStringToInt64) are shared
// package-level functions defined in address_change_activities.go.
package activities

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	temporalclient "go.temporal.io/sdk/client"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
	"customer-service/repo/postgres"
)

// MergeActivities holds activity implementations for the CID merge/unmerge journeys.
type MergeActivities struct {
	srRepo    *postgres.ServiceRequestRepository
	mergeRepo *postgres.MergeRepository
	custRepo  *postgres.CustomerRepository
	cfg       *config.Config
	tc        *temporalclient.Client
}

// NewMergeActivities constructs the activity struct.
func NewMergeActivities(
	srRepo *postgres.ServiceRequestRepository,
	mergeRepo *postgres.MergeRepository,
	custRepo *postgres.CustomerRepository,
	cfg *config.Config,
	tc *temporalclient.Client,
) *MergeActivities {
	return &MergeActivities{
		srRepo:    srRepo,
		mergeRepo: mergeRepo,
		custRepo:  custRepo,
		cfg:       cfg,
		tc:        tc,
	}
}

// ---------------------------------------------------------------------------
// StoreWorkflowState persists workflow_id + workflow_run_id so the HTTP signal
// endpoints (verify-otp, approve) can locate the running workflow.
// Registered as "CIDStoreWorkflowState".
// ---------------------------------------------------------------------------
func (a *MergeActivities) StoreWorkflowState(ctx context.Context, input StoreWorkflowStateInput) (*StoreWorkflowStateResult, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("CIDStoreWorkflowState", "requestID", input.RequestID, "workflowID", input.WorkflowID)

	if err := a.srRepo.UpdateWorkflowState(ctx, input.RequestID, input.WorkflowID, input.WorkflowRunID); err != nil {
		log.Error(ctx, "CIDStoreWorkflowState [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("store workflow state: %w", err)
	}
	return &StoreWorkflowStateResult{Stored: true}, nil
}

// ---------------------------------------------------------------------------
// RequestAadhaarOTP resolves the customer's vault reference_key to a UID and
// generates an OTP. Registered as "CIDRequestAadhaarOTP".
// ---------------------------------------------------------------------------
func (a *MergeActivities) RequestAadhaarOTP(ctx context.Context, input AadhaarOTPRequestInput) (*AadhaarOTPRequestResult, error) {
	log.Info(ctx, "CIDRequestAadhaarOTP: requestID=%s customerID=%d channel=%s",
		input.RequestID, input.CustomerID, input.Channel)

	referenceKey, err := a.custRepo.FetchReferenceKey(ctx, input.CustomerID)
	if err != nil {
		log.Error(ctx, "CIDRequestAadhaarOTP: fetch reference_key: %v", err)
		return nil, fmt.Errorf("CIDRequestAadhaarOTP: fetch reference_key: %w", err)
	}

	clientID := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharsecretkey"))
	if clientID == "" {
		clientID = defaultAadharClientId
	}
	if clientSecret == "" {
		clientSecret = defaultAadharSecretKey
	}

	uid, err := resolveAadhaarUID(ctx, a.cfg.GetString("aadhaar.baseurl"), clientID, clientSecret, referenceKey)
	if err != nil {
		log.Error(ctx, "CIDRequestAadhaarOTP: resolve uid: %v", err)
		return nil, fmt.Errorf("CIDRequestAadhaarOTP: resolve uid: %w", err)
	}

	txn, err := generateAadhaarOTP(ctx, a.cfg.GetString("aadhaar.baseurl"), clientID, clientSecret, uid)
	if err != nil {
		log.Error(ctx, "CIDRequestAadhaarOTP: otp-gen: %v", err)
		return nil, fmt.Errorf("CIDRequestAadhaarOTP: otp-gen: %w", err)
	}

	return &AadhaarOTPRequestResult{
		OTPReferenceID: txn,
		ExpiresAt:      time.Now().Add(15 * time.Minute),
		UID:            uid,
	}, nil
}

// ---------------------------------------------------------------------------
// VerifyAadhaarOTP authenticates the submitted OTP via UIDAI otp-kyc.
// Unlike the address flow, the CID journeys use OTP purely for authentication —
// no demographic data is persisted. Registered as "CIDVerifyAadhaarOTP".
// ---------------------------------------------------------------------------
func (a *MergeActivities) VerifyAadhaarOTP(ctx context.Context, input AadhaarOTPVerifyInput) (*AadhaarOTPVerifyResult, error) {
	log.Info(ctx, "CIDVerifyAadhaarOTP: requestID=%s", input.RequestID)

	clientID := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharsecretkey"))
	if clientID == "" {
		clientID = defaultAadharClientId
	}
	if clientSecret == "" {
		clientSecret = defaultAadharSecretKey
	}

	if _, err := verifyAadhaarOTPKYC(ctx,
		a.cfg.GetString("aadhaar.baseurl"),
		clientID, clientSecret,
		input.UID, input.OTPSubmitted, input.OTPReferenceID,
		a.cfg.GetString("aadhaar.consenttext"),
	); err != nil {
		log.Error(ctx, "CIDVerifyAadhaarOTP: otp-kyc failed: %v", err)
		return &AadhaarOTPVerifyResult{Verified: false, FailReason: err.Error()},
			fmt.Errorf("CIDVerifyAadhaarOTP: otp-kyc: %w", err)
	}

	return &AadhaarOTPVerifyResult{Verified: true, AadhaarTxnID: input.OTPReferenceID}, nil
}

// ---------------------------------------------------------------------------
// AssignToCPC routes a manual CID request to the CPC work queue (maker-checker).
// Registered as "CIDAssignToCPC".
// ---------------------------------------------------------------------------
func (a *MergeActivities) AssignToCPC(ctx context.Context, input AssignToCPCInput) (*AssignToCPCResult, error) {
	auditID := newUUID()
	newValueJSON := fmt.Sprintf(`{"request_id":"%s","action":"ASSIGNED_TO_CPC"}`, input.RequestID)
	audit := &domain.AuditLog{
		AuditID:       auditID,
		RequestID:     input.RequestID,
		ActionType:    "ASSIGNED",
		NewValueJSON:  newValueJSON,
		PerformedByID: input.AssignedBy,
		PerformedAt:   time.Now().UTC(),
		OfficeID:      input.OfficeID,
	}

	if err := a.srRepo.AssignToCPC(ctx, input.RequestID, nil, input.AssignedBy, input.Priority, input.SLADeadline, audit); err != nil {
		return nil, fmt.Errorf("assign to CPC: %w", err)
	}
	log.Info(ctx, "CIDAssignToCPC: requestID=%s priority=%d", input.RequestID, input.Priority)
	return &AssignToCPCResult{AssignedTo: "SYSTEM"}, nil
}

// ---------------------------------------------------------------------------
// UpdateStatus transitions the service request status (+ history + audit).
// Registered as "CIDUpdateStatus".
// ---------------------------------------------------------------------------
func (a *MergeActivities) UpdateStatus(ctx context.Context, input UpdateStatusInput) (*UpdateStatusResult, error) {
	transitionID := newUUID()
	auditID := newUUID()
	now := time.Now().UTC()

	var fromStatusPtr *string
	if input.FromStatus != "" {
		fromStatusPtr = &input.FromStatus
	}

	transition := &domain.StatusTransitionHistory{
		TransitionID:     transitionID,
		RequestID:        input.RequestID,
		FromStatus:       fromStatusPtr,
		ToStatus:         input.NewStatus,
		TransitionReason: input.Reason,
		TransitionedBy:   input.UpdatedBy,
		TransitionedAt:   now,
		WorkflowSignalID: input.WorkflowSignalID,
	}

	newValueJSON := fmt.Sprintf(`{"status":"%s"}`, input.NewStatus)
	oldValueJSON := fmt.Sprintf(`{"status":"%s"}`, input.FromStatus)
	audit := &domain.AuditLog{
		AuditID:       auditID,
		RequestID:     input.RequestID,
		ActionType:    "STATUS_CHANGE",
		OldValue:      &oldValueJSON,
		NewValueJSON:  newValueJSON,
		PerformedByID: input.UpdatedBy,
		PerformedAt:   now,
		Channel:       &input.Channel,
		OfficeID:      input.OfficeID,
		Notes:         input.Reason,
	}

	if _, err := a.srRepo.UpdateStatus(ctx, input.RequestID, input.NewStatus, &input.UpdatedBy, input.Reason, transition, audit); err != nil {
		log.Error(ctx, "CIDUpdateStatus [%s → %s]: %v", input.FromStatus, input.NewStatus, err)
		return nil, fmt.Errorf("update status: %w", err)
	}
	return &UpdateStatusResult{RequestID: input.RequestID, NewStatus: input.NewStatus}, nil
}

// ---------------------------------------------------------------------------
// ValidateDocuments enforces the mandatory-document gate before a manual CID
// merge/unmerge request may advance from PENDING_DOCUMENTS to PENDING_QC.
//   - MERGE_CUSTOMER_ID   → MERGING_FORM
//   - UNMERGE_CUSTOMER_ID → UNMERGE_FORM + ORIGINAL_MERGE_FORM_COPY
//
// Registered as "CIDValidateDocuments". FR-CIDM-002/013, BR-CIDM-002/012.
// ---------------------------------------------------------------------------
func (a *MergeActivities) ValidateDocuments(ctx context.Context, input ValidateDocumentsInput) (*ValidateDocumentsResult, error) {
	missing, err := a.mergeRepo.MissingMandatoryDocuments(ctx, input.RequestID, input.RequestType)
	if err != nil {
		log.Error(ctx, "CIDValidateDocuments [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("validate mandatory documents: %w", err)
	}
	if len(missing) > 0 {
		log.Info(ctx, "CIDValidateDocuments: requestID=%s missing=%v", input.RequestID, missing)
		return &ValidateDocumentsResult{Valid: false, MissingDocuments: missing}, nil
	}
	return &ValidateDocumentsResult{Valid: true}, nil
}

// ---------------------------------------------------------------------------
// ExecuteMerge re-tags policies, marks secondary CIDs MERGED and writes the
// merge ledger in one TX. Registered as "ExecuteMerge". FR-CIDM-007.
// ---------------------------------------------------------------------------
func (a *MergeActivities) ExecuteMerge(ctx context.Context, input ExecuteMergeInput) (*ExecuteMergeResult, error) {
	log.Info(ctx, "ExecuteMerge: requestID=%s approvedBy=%d", input.RequestID, input.ApprovedBy)
	taggedTo, merged, err := a.mergeRepo.ExecuteMerge(ctx, input.RequestID, input.ApprovedBy)
	if err != nil {
		log.Error(ctx, "ExecuteMerge [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("execute merge: %w", err)
	}
	result := &ExecuteMergeResult{NewPolicyTaggedTo: taggedTo}
	for _, m := range merged {
		result.MergedCustomers = append(result.MergedCustomers, MergedCustomer{
			SecondaryCustomerID: m.SecondaryCustomerID,
			PoliciesMoved:       m.PoliciesMoved,
		})
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// ExecuteUnmerge restores moved policies and reactivates secondary CIDs in one
// TX. Registered as "ExecuteUnmerge". FR-CIDM-007.
// ---------------------------------------------------------------------------
func (a *MergeActivities) ExecuteUnmerge(ctx context.Context, input ExecuteUnmergeInput) (*ExecuteUnmergeResult, error) {
	log.Info(ctx, "ExecuteUnmerge: requestID=%s approvedBy=%d", input.RequestID, input.ApprovedBy)
	restored, err := a.mergeRepo.ExecuteUnmerge(ctx, input.RequestID, input.ApprovedBy)
	if err != nil {
		log.Error(ctx, "ExecuteUnmerge [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("execute unmerge: %w", err)
	}
	result := &ExecuteUnmergeResult{Restored: true}
	for _, rc := range restored {
		result.RestoredCustomers = append(result.RestoredCustomers, RestoredCustomer{
			CustomerID:       rc.CustomerID,
			PoliciesRestored: rc.PoliciesRestored,
		})
	}
	return result, nil
}

// ---------------------------------------------------------------------------
// EvaluateUnmergeEligibility runs the 7 unmerge checks and persists the result.
// Registered as "EvaluateUnmergeEligibility". FR-CIDM-006.
// ---------------------------------------------------------------------------
func (a *MergeActivities) EvaluateUnmergeEligibility(ctx context.Context, input EvaluateEligibilityInput) (*EvaluateEligibilityResult, error) {
	log.Info(ctx, "EvaluateUnmergeEligibility: requestID=%s window=%d", input.RequestID, input.WindowDays)

	res, err := a.mergeRepo.EvaluateUnmergeEligibility(ctx, input.RequestID, input.WindowDays)
	if err != nil {
		log.Error(ctx, "EvaluateUnmergeEligibility [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("evaluate eligibility: %w", err)
	}

	checksJSON, _ := json.Marshal(res.Checks)
	if err := a.mergeRepo.SaveEligibility(ctx, input.RequestID, res.Eligible, checksJSON); err != nil {
		log.Error(ctx, "EvaluateUnmergeEligibility persist [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("persist eligibility: %w", err)
	}

	return &EvaluateEligibilityResult{
		Eligible:       res.Eligible,
		BlockingReason: res.BlockingReason,
		ErrorCode:      res.ErrorCode,
		NextSteps:      res.NextSteps,
		ChecksJSON:     string(checksJSON),
	}, nil
}

// ---------------------------------------------------------------------------
// EvaluatePortalControls applies the portal self-service merge guardrails
// (BR-CIDM-017/018/019) for the request's secondary CIDs and reports whether the
// merge may auto-approve or must fall back to CPC supervisor review.
// Registered as "CIDEvaluatePortalControls". FR-CIDM-010/011.
// ---------------------------------------------------------------------------
func (a *MergeActivities) EvaluatePortalControls(ctx context.Context, input EvaluatePortalControlsInput) (*EvaluatePortalControlsResult, error) {
	log.Info(ctx, "CIDEvaluatePortalControls: requestID=%s primary=%d auth=%d", input.RequestID, input.PrimaryCustomerID, input.AuthCustomerID)

	items, err := a.mergeRepo.ListMergeItems(ctx, input.RequestID)
	if err != nil {
		log.Error(ctx, "CIDEvaluatePortalControls list items [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("list merge items: %w", err)
	}
	secondaryIDs := make([]int64, 0, len(items))
	for _, it := range items {
		secondaryIDs = append(secondaryIDs, it.SecondaryCustomerID)
	}

	res, err := a.mergeRepo.EvaluatePortalMergeControls(ctx, input.PrimaryCustomerID, input.AuthCustomerID, secondaryIDs)
	if err != nil {
		log.Error(ctx, "CIDEvaluatePortalControls [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("evaluate portal controls: %w", err)
	}

	if err := a.mergeRepo.UpdateMergeAutoApprove(ctx, input.RequestID, res.AutoApprove); err != nil {
		log.Error(ctx, "CIDEvaluatePortalControls update auto_approve [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("update auto approve: %w", err)
	}

	return &EvaluatePortalControlsResult{
		OwnershipOK:    res.OwnershipOK,
		MaxCIDExceeded: res.MaxCIDExceeded,
		AutoApprove:    res.AutoApprove,
		BlockReason:    res.BlockReason,
	}, nil
}

// ---------------------------------------------------------------------------
// ValidateMerge re-validates that every secondary CID in the request is mergeable
// (BR-CIDM-002/003). Registered as "CIDValidateMerge". FR-CIDM-004.
// ---------------------------------------------------------------------------
func (a *MergeActivities) ValidateMerge(ctx context.Context, input ValidateMergeInput) (*ValidateMergeResult, error) {
	log.Info(ctx, "CIDValidateMerge: requestID=%s primary=%d", input.RequestID, input.PrimaryCustomerID)

	items, err := a.mergeRepo.ListMergeItems(ctx, input.RequestID)
	if err != nil {
		log.Error(ctx, "CIDValidateMerge list items [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("list merge items: %w", err)
	}
	for _, it := range items {
		v, vErr := a.mergeRepo.ValidateMergeSecondary(ctx, input.PrimaryCustomerID, it.SecondaryCustomerID)
		if vErr != nil {
			log.Error(ctx, "CIDValidateMerge validate %d [%s]: %v", it.SecondaryCustomerID, input.RequestID, vErr)
			return nil, fmt.Errorf("validate secondary %d: %w", it.SecondaryCustomerID, vErr)
		}
		if !v.OK {
			return &ValidateMergeResult{OK: false, ErrorCode: v.Code, Reason: fmt.Sprintf("secondary %d: %s", it.SecondaryCustomerID, v.Reason)}, nil
		}
	}
	return &ValidateMergeResult{OK: true}, nil
}

// ---------------------------------------------------------------------------
// GenerateAckReceipt triggers acknowledgement receipt generation via DMS.
// Registered as "CIDGenerateAckReceipt".
// ---------------------------------------------------------------------------
func (a *MergeActivities) GenerateAckReceipt(ctx context.Context, input GenerateAckReceiptInput) (*GenerateAckReceiptResult, error) {
	log.Info(ctx, "CIDGenerateAckReceipt: STUB for requestID=%s ticket=%s", input.RequestID, input.TicketNumber)
	return &GenerateAckReceiptResult{
		ReceiptDMSID:   "DMS-STUB-" + input.RequestID,
		ReceiptFileURL: "/receipts/" + input.TicketNumber + ".pdf",
	}, nil
}

// ---------------------------------------------------------------------------
// Escalate sends an SLA breach notification. Registered as "CIDEscalate".
// ---------------------------------------------------------------------------
func (a *MergeActivities) Escalate(ctx context.Context, input EscalateInput) (*EscalateResult, error) {
	log.Info(ctx, "CIDEscalate: STUB for requestID=%s slaBreached=%v", input.RequestID, input.SLABreached)
	return &EscalateResult{Escalated: true}, nil
}
