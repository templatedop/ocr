package workflows

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// WF-CIDM-001 / WF-CIDM-002: Customer ID Merge workflows.
//
// AadhaarMergeWorkflow  — self-service: OTP authentication then immediate merge.
// ManualMergeWorkflow   — maker-checker: CPC approval then merge.
//
// Both reuse the shared workflow primitives defined in address_change_workflow.go:
// TaskQueue, OTPSignalPayload, ApprovalDecisionPayload, defaultActivityOptions,
// waitAndVerifyOTP, markRequestFailed, strPtr, the otp / signal / decision
// constants, and the SLA grace pattern.
//
// CID activities are registered under distinct names (CIDStoreWorkflowState,
// CIDRequestAadhaarOTP, CIDVerifyAadhaarOTP, CIDUpdateStatus, CIDAssignToCPC,
// CIDGenerateAckReceipt, ExecuteMerge) so they never collide with the address flow.

// CIDWorkflowInput is the shared input for all four CID merge/unmerge workflows.
type CIDWorkflowInput struct {
	RequestID      string `json:"request_id"`
	TicketNumber   string `json:"ticket_number"`
	CustomerID     int64  `json:"customer_id"` // primary CID
	AuthMethod     string `json:"auth_method"` // AADHAAR | MANUAL
	Channel        string `json:"channel"`
	OfficeID       int64  `json:"office_id,omitempty"`
	InitiatedBy    string `json:"initiated_by"`
	SLADays        int    `json:"sla_days"`
	WindowDays     int    `json:"window_days,omitempty"`      // unmerge eligibility window (180 office / 90 portal)
	AuthCustomerID int64  `json:"auth_customer_id,omitempty"` // authenticated portal customer (BR-CIDM-017)
	// Missing-documents send-back (migration 053); 0 = defaults (3 / 7 days).
	MissingDocReminderDays int `json:"missing_doc_reminder_days,omitempty"`
	MissingDocExpiryDays   int `json:"missing_doc_expiry_days,omitempty"`
}

// cidMergeApprovedPayload builds the outcome_payload of the MERGE_CUSTOMER_ID
// customer-nfr-completed signal sent to Policy Management. merged_customers
// lists each secondary CID and the policies re-tagged from it, so PM can move
// those policies' customer_id from the secondary to the primary CID.
//
// It is always a list (never null). It is empty only when ExecuteMerge ran on a
// worker build that did not yet return MergedCustomers (in-flight replay).
func cidMergeApprovedPayload(primary int64, res activities.ExecuteMergeResult) json.RawMessage {
	merged := res.MergedCustomers
	if merged == nil {
		merged = []activities.MergedCustomer{}
	}
	return mustMarshalJSON(map[string]interface{}{
		"primary_customer_id": primary,
		"status":              "COMPLETED",
		"merged_customers":    merged,
	})
}

// cidUnmergeApprovedPayload builds the outcome_payload of the UNMERGE_CUSTOMER_ID
// customer-nfr-completed signal. restored_customers lists each reactivated
// secondary CID and the policies handed back to it, so PM can move those
// policies' customer_id from the primary back to that CID. Always a list; empty
// only when ExecuteUnmerge ran on a worker build that did not return it yet.
func cidUnmergeApprovedPayload(primary int64, res activities.ExecuteUnmergeResult) json.RawMessage {
	restored := res.RestoredCustomers
	if restored == nil {
		restored = []activities.RestoredCustomer{}
	}
	return mustMarshalJSON(map[string]interface{}{
		"primary_customer_id": primary,
		"status":              "COMPLETED",
		"restored_customers":  restored,
	})
}

// cidUnmergeRestoredPolicies lists every policy handed back by an unmerge. They
// are signalled explicitly because they are no longer mapped to the primary CID.
func cidUnmergeRestoredPolicies(res activities.ExecuteUnmergeResult) []string {
	var out []string
	for _, rc := range res.RestoredCustomers {
		out = append(out, rc.PoliciesRestored...)
	}
	return out
}

// cidParseInt64 parses a user-id string deterministically (workflow-safe).
func cidParseInt64(s string) int64 {
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// ===========================================================================
// WF-CIDM-001: AadhaarMergeWorkflow
// ===========================================================================

func AadhaarMergeWorkflow(ctx workflow.Context, input CIDWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("AadhaarMergeWorkflow start", "requestID", input.RequestID)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	// Lets the HTTP layer learn whether the OTP was really requested.
	otpRequest := newOTPRequestTracker(ctx)
	defer func() { otpRequest.settle(err) }()

	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, "CIDUpdateStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Step 1: persist workflow state.
	wfInfo := workflow.GetInfo(ctx)
	if err := workflow.ExecuteActivity(ctx, "CIDStoreWorkflowState", activities.StoreWorkflowStateInput{
		RequestID:     input.RequestID,
		WorkflowID:    wfInfo.WorkflowExecution.ID,
		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CIDStoreWorkflowState: %w", err)
	}

	// Expose the current 2FA step for the HTTP layer (get_2fa_step query).
	currentStep := "WAITING_AADHAAR_OTP"
	_ = workflow.SetQueryHandler(ctx, "get_2fa_step", func() (string, error) {
		return currentStep, nil
	})

	// Step 2: request Aadhaar OTP.
	var otpResult activities.AadhaarOTPRequestResult
	if err := workflow.ExecuteActivity(ctx, "CIDRequestAadhaarOTP", activities.AadhaarOTPRequestInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Channel:    input.Channel,
	}).Get(ctx, &otpResult); err != nil {
		return fmt.Errorf("CIDRequestAadhaarOTP: %w", err)
	}
	otpRequest.sent()

	// Step 3+4: bounded OTP submit + verify loop.
	verifyOTP := func(uctx workflow.Context, p OTPSignalPayload) error {
		var verifyResult activities.AadhaarOTPVerifyResult
		vctx := workflow.WithActivityOptions(uctx, otpVerifyAttemptOpts)
		if err := workflow.ExecuteActivity(vctx, "CIDVerifyAadhaarOTP", activities.AadhaarOTPVerifyInput{
			RequestID:      input.RequestID,
			OTPReferenceID: otpResult.OTPReferenceID,
			OTPSubmitted:   p.OTP,
			CustomerID:     input.CustomerID,
			UID:            otpResult.UID,
		}).Get(uctx, &verifyResult); err != nil {
			return err
		}
		if !verifyResult.Verified {
			return fmt.Errorf("invalid OTP: %s", verifyResult.FailReason)
		}
		return nil
	}

	switch waitAndVerifyAadhaarOTPWithResend(ctx, &otpResult, "CIDRequestAadhaarOTP", activities.AadhaarOTPRequestInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Channel:    input.Channel,
	}, verifyOTP) {
	case otpLoopExpired:
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "DOCUMENTS_EXPIRED",
			FromStatus: "CREATED",
			UpdatedBy:  input.InitiatedBy,
			Reason:     strPtr("OTP window expired after 15 minutes"),
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return nil
	case otpLoopRejected:
		reason := fmt.Sprintf("OTP verification failed after %d attempts", maxOTPAttempts)
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "CREATED",
			UpdatedBy:  input.InitiatedBy,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return nil
	}
	logger.Info("AadhaarMergeWorkflow: factor 1 (Aadhaar) verified", "requestID", input.RequestID)

	// ── Factor 2: Email OTP ──────────────────────────────────────────────────
	currentStep = "WAITING_EMAIL_OTP"
	var decidedBy string // who confirmed / cancelled (IMS user / customer id)
	confirmed, err := WaitFor2FAConfirmation(ctx, TFAConfig{
		RequestID:      input.RequestID,
		TicketNumber:   input.TicketNumber,
		CustomerID:     input.CustomerID,
		Mode:           TFAModeSingle,
		PrimaryChannel: activities.DeliveryChannelEmail,
		DecidedBy:      &decidedBy,
	})
	actor := decidedByOr(decidedBy, input.InitiatedBy)
	if err != nil || !confirmed {
		reason := "Email 2FA verification failed or cancelled"
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "CREATED",
			UpdatedBy:  actor,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return temporal.NewApplicationError("Email 2FA verification failed or cancelled", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("AadhaarMergeWorkflow: factor 2 (Email) verified", "requestID", input.RequestID)

	// Step 5 (BR-CIDM-017/018/019, FR-CIDM-010/011): portal self-service controls.
	// Confirm ownership, the 3-CID cap, identity-match and KYC status before deciding
	// whether the merge can complete straight-through or must fall back to CPC review.
	currentStep = "APPLYING"
	var pc activities.EvaluatePortalControlsResult
	if err := workflow.ExecuteActivity(ctx, "CIDEvaluatePortalControls", activities.EvaluatePortalControlsInput{
		RequestID:         input.RequestID,
		PrimaryCustomerID: input.CustomerID,
		AuthCustomerID:    input.AuthCustomerID,
	}).Get(ctx, &pc); err != nil {
		return fmt.Errorf("CIDEvaluatePortalControls: %w", err)
	}

	if !pc.OwnershipOK {
		reason := pc.BlockReason
		if reason == "" {
			reason = "Portal merge controls failed"
		}
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "CREATED",
			UpdatedBy:  actor,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return nil
	}

	if !pc.AutoApprove {
		// BR-CIDM-018: identity/KYC criteria not fully met → route to CPC supervisor.
		logger.Info("AadhaarMergeWorkflow falling back to CPC review", "requestID", input.RequestID, "reason", pc.BlockReason)
		if !cidManualApprovalFallback(ctx, input) {
			return nil
		}
		completed = true
		currentStep = "COMPLETED"
		logger.Info("AadhaarMergeWorkflow COMPLETED via CPC review", "requestID", input.RequestID)
		return nil
	}

	// Step 6: execute the merge (auto-approved straight-through).
	var mergeRes activities.ExecuteMergeResult
	if err := workflow.ExecuteActivity(ctx, "ExecuteMerge", activities.ExecuteMergeInput{
		RequestID:  input.RequestID,
		ApprovedBy: input.CustomerID,
	}).Get(ctx, &mergeRes); err != nil {
		return fmt.Errorf("ExecuteMerge: %w", err)
	}

	// Step 7: acknowledgement receipt (best-effort).
	_ = workflow.ExecuteActivity(ctx, "CIDGenerateAckReceipt", activities.GenerateAckReceiptInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		RequestType:  "MERGE_CUSTOMER_ID",
	}).Get(ctx, nil)

	// Step 8: status → COMPLETED.
	if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  "COMPLETED",
		FromStatus: "CREATED",
		UpdatedBy:  actor,
		Channel:    input.Channel,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CIDUpdateStatus COMPLETED: %w", err)
	}

	// Notify Policy Management of completed customer merge.
	mergePayload := cidMergeApprovedPayload(input.CustomerID, mergeRes)
	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "MERGE_CUSTOMER_ID",
		Outcome:        "APPROVED",
		OutcomePayload: mergePayload,
	}).Get(ctx, nil)

	completed = true
	currentStep = "COMPLETED"

	logger.Info("AadhaarMergeWorkflow COMPLETED", "requestID", input.RequestID)
	return nil
}

// ===========================================================================
// WF-CIDM-002: ManualMergeWorkflow (maker-checker)
// ===========================================================================

func ManualMergeWorkflow(ctx workflow.Context, input CIDWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("ManualMergeWorkflow start", "requestID", input.RequestID)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, "CIDUpdateStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Step 1: persist workflow state so HTTP handlers can signal the workflow.
	wfInfo := workflow.GetInfo(ctx)
	if err := workflow.ExecuteActivity(ctx, "CIDStoreWorkflowState", activities.StoreWorkflowStateInput{
		RequestID:     input.RequestID,
		WorkflowID:    wfInfo.WorkflowExecution.ID,
		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CIDStoreWorkflowState: %w", err)
	}

	// Step 2: assign to CPC.
	if err := workflow.ExecuteActivity(ctx, "CIDAssignToCPC", activities.AssignToCPCInput{
		RequestID:  input.RequestID,
		OfficeID:   &input.OfficeID,
		Priority:   1,
		AssignedBy: input.InitiatedBy,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CIDAssignToCPC: %w", err)
	}

	// The withdrawal signal can arrive at any stage.
	withdrawCh := workflow.GetSignalChannel(ctx, "withdrawal_requested")

	// deSubmitted is the latest data-entry submission; its MissingDocuments (documents the
	// operator listed as still missing) send the request back before QC.
	var deSubmitted activities.DocumentsSubmittedPayload

	// Step 3: data-entry stage.
	//
	// Channel routing (indexing == request creation):
	//   - CP     : supporting documents are captured at request creation, so the
	//              data-entry stage is SKIPPED and the request goes straight to QC.
	//   - IMSCPC : (and every other manual channel) capture documents in the
	//              data-entry stage below before QC.
	//
	// A QC SEND_BACK still routes back through DATA_ENTRY_IN_PROGRESS for
	// corrections regardless of channel.
	if input.Channel != ChannelCP {
		if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID: input.RequestID,
			NewStatus: "DATA_ENTRY_IN_PROGRESS",
			UpdatedBy: input.InitiatedBy,
			Channel:   input.Channel,
			OfficeID:  &input.OfficeID,
		}).Get(ctx, nil); err != nil {
			return fmt.Errorf("CIDUpdateStatus DATA_ENTRY_IN_PROGRESS: %w", err)
		}

		dataEntryCh := workflow.GetSignalChannel(ctx, SignalDataEntrySubmitted)
		docsCh := workflow.GetSignalChannel(ctx, SignalDocumentsSubmitted)
		var dataEntryPayload activities.DocumentsSubmittedPayload
		var withdrawn bool
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(dataEntryCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &dataEntryPayload) })
		sel.AddReceive(docsCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &dataEntryPayload) })
		sel.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, nil); withdrawn = true })
		sel.Select(ctx)
		deSubmitted = dataEntryPayload
		if withdrawn {
			logger.Info("ManualMergeWorkflow: withdrawal signal received — exiting", "requestID", input.RequestID)
			return nil
		}
	} else {
		logger.Info("ManualMergeWorkflow: CP channel — documents captured at creation, skipping data-entry", "requestID", input.RequestID)
	}

	slaDays := input.SLADays
	if slaDays == 0 {
		slaDays = 15
	}

	// awaitDecisionWithSLA waits for a decision signal, escalating once at the SLA
	// deadline then allowing a 7-day grace window. Returns true if a value arrived.
	awaitDecisionWithSLA := func(ch workflow.ReceiveChannel, out interface{}) bool {
		gotDecision := false
		slaBreached := false
		slaTimer := workflow.NewTimer(ctx, time.Duration(slaDays)*24*time.Hour)
		s := workflow.NewSelector(ctx)
		s.AddFuture(slaTimer, func(f workflow.Future) { slaBreached = true })
		s.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) { c.Receive(ctx, out); gotDecision = true })
		s.Select(ctx)

		if slaBreached && !gotDecision {
			logger.Warn("CID SLA breached", "requestID", input.RequestID)
			_ = workflow.ExecuteActivity(ctx, "CIDEscalate", activities.EscalateInput{
				RequestID:    input.RequestID,
				TicketNumber: input.TicketNumber,
				SLABreached:  true,
				EscalateTo:   "CIRCLE_HQ",
			}).Get(ctx, nil)

			graceTimer := workflow.NewTimer(ctx, 7*24*time.Hour)
			s2 := workflow.NewSelector(ctx)
			s2.AddFuture(graceTimer, func(f workflow.Future) {})
			s2.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) { c.Receive(ctx, out); gotDecision = true })
			s2.Select(ctx)
		}
		return gotDecision
	}

	// awaitResubmitOrWithdraw blocks after a SEND_BACK until the operator re-submits
	// data entry (data_entry_submitted / documents_submitted) or the request is
	// withdrawn. Returns true on withdrawal.
	awaitResubmitOrWithdraw := func() bool {
		dataEntryResubmitCh := workflow.GetSignalChannel(ctx, SignalDataEntrySubmitted)
		docsResubmitCh := workflow.GetSignalChannel(ctx, SignalDocumentsSubmitted)
		var resubmitPayload activities.DocumentsSubmittedPayload
		withdrawnNow := false
		s := workflow.NewSelector(ctx)
		s.AddReceive(dataEntryResubmitCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &resubmitPayload) })
		s.AddReceive(docsResubmitCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &resubmitPayload) })
		s.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, nil); withdrawnNow = true })
		s.Select(ctx)
		deSubmitted = resubmitPayload
		return withdrawnNow
	}

	// Missing-documents send-back (migration 053). toMissingDocsDataEntry moves a
	// request whose documents were recorded as received at a post office to the
	// data-entry stage for their scans; data entry then sends it to QC.
	toMissingDocsDataEntry := func() error {
		return workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "DATA_ENTRY_IN_PROGRESS",
			FromStatus: "PENDING_DOCUMENTS",
			UpdatedBy:  input.InitiatedBy,
			Channel:    input.Channel,
			OfficeID:   &input.OfficeID,
		}).Get(ctx, nil)
	}
	missingDocsInput := func(stage string, docTypes []string, requestedBy, remarks string) missingDocsStageInput {
		return missingDocsStageInput{
			RequestID:    input.RequestID,
			TicketNumber: input.TicketNumber,
			CustomerID:   input.CustomerID,
			RequestType:  "MERGE_CUSTOMER_ID",
			Channel:      input.Channel,
			OfficeID:     input.OfficeID,
			Stage:        stage,
			DocTypes:     docTypes,
			RequestedBy:  requestedBy,
			Remarks:      remarks,
			ReminderDays: input.MissingDocReminderDays,
			ExpiryDays:   input.MissingDocExpiryDays,
		}
	}

	for {
		// nextApprovalBy is the staff user whose action moves the request to
		// PENDING_APPROVAL: the QC reviewer on FORWARD, or the approver who sent it
		// back once the documents arrive. Stamped into service_request.updated_by
		// and audit_log.performed_by — never the customer id.
		var nextApprovalBy string
		// ===== QC PASS =====
	qcStage:
		for {
			if len(deSubmitted.MissingDocuments) > 0 && useDataEntryMissingDocsFlow(ctx) {
				// Documents listed missing at data entry: send the request back for them
				// (PENDING_DOCUMENTS) instead of moving it to QC.
				exit, mdErr := runDataEntryMissingDocs(ctx, &deSubmitted, missingDocsInput(MissingDocsStageDataEntry, nil, "", ""), withdrawCh, toMissingDocsDataEntry)
				if mdErr != nil {
					return mdErr
				}
				if exit {
					return nil
				}
			}
			if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
				RequestID: input.RequestID,
				NewStatus: "PENDING_QC",
				UpdatedBy: decidedByOr(deSubmitted.SubmittedBy, input.InitiatedBy), // data-entry submitter
				Channel:   input.Channel,
				OfficeID:  &input.OfficeID,
			}).Get(ctx, nil); err != nil {
				return fmt.Errorf("CIDUpdateStatus PENDING_QC: %w", err)
			}

			qcCh := workflow.GetSignalChannel(ctx, SignalQCDecision)
			var qcPayload QCDecisionPayload
			if !awaitDecisionWithSLA(qcCh, &qcPayload) {
				_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_QC",
					UpdatedBy:  input.InitiatedBy,
					Reason:     strPtr("No QC decision within SLA + grace period"),
					Channel:    input.Channel,
				}).Get(ctx, nil)
				completed = true
				return nil
			}

			switch qcPayload.Decision {
			case QCDecisionForward:
				logger.Info("ManualMergeWorkflow: QC forwarded to approver", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				nextApprovalBy = qcPayload.ReviewedBy
				break qcStage
			case QCDecisionSendBack:
				logger.Info("ManualMergeWorkflow: QC sent back for data-entry corrections", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				if useMissingDocsFlow(ctx) {
					next, mdErr := runMissingDocsSendBack(ctx,
						missingDocsInput(MissingDocsStageQC, qcPayload.MissingDocuments, qcPayload.ReviewedBy, qcPayload.Remarks),
						withdrawCh, toMissingDocsDataEntry, awaitResubmitOrWithdraw)
					if mdErr != nil {
						return mdErr
					}
					if next == missingDocsExit {
						return nil
					}
					continue // documents in (CP portal) or data entry submitted → re-enter QC
				}

				sendBackStatus := "DATA_ENTRY_IN_PROGRESS"
				if input.Channel == "Portal" || input.Channel == ChannelCP {
					sendBackStatus = "PENDING_DOCUMENTS"
				}

				if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  sendBackStatus,
					FromStatus: "PENDING_QC",
					UpdatedBy:  qcPayload.ReviewedBy,
					Reason:     &qcPayload.Remarks,
					Channel:    input.Channel,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("CIDUpdateStatus %s (QC send-back): %w", sendBackStatus, err)
				}
				if awaitResubmitOrWithdraw() {
					logger.Info("ManualMergeWorkflow: withdrawal during QC send-back — exiting", "requestID", input.RequestID)
					return nil
				}
				// loop → re-enter QC.
			default:
				return fmt.Errorf("unknown QC decision: %s", qcPayload.Decision)
			}
		}

		// ===== APPROVER PASS =====
		// The approver may also SEND_BACK for missing documents (migration 053):
		// CP portal → back here; post office → data entry → QC → here.
	approverPass:
		for {
			approvalEntryBy := decidedByOr(nextApprovalBy, input.InitiatedBy)
			nextApprovalBy = ""
			if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  "PENDING_APPROVAL",
				FromStatus: "PENDING_QC",
				UpdatedBy:  approvalEntryBy,
				Channel:    input.Channel,
				OfficeID:   &input.OfficeID,
			}).Get(ctx, nil); err != nil {
				return fmt.Errorf("CIDUpdateStatus PENDING_APPROVAL: %w", err)
			}

			approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
			var approvalPayload ApprovalDecisionPayload
			if !awaitDecisionWithSLA(approvalCh, &approvalPayload) {
				_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  input.InitiatedBy,
					Reason:     strPtr("No approval decision within SLA + grace period"),
					Channel:    input.Channel,
				}).Get(ctx, nil)
				completed = true
				return nil
			}

			switch approvalPayload.Decision {
			case "APPROVE":
				logger.Info("ManualMergeWorkflow: approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				var mergeRes activities.ExecuteMergeResult
				if err := workflow.ExecuteActivity(ctx, "ExecuteMerge", activities.ExecuteMergeInput{
					RequestID:  input.RequestID,
					ApprovedBy: cidParseInt64(approvalPayload.ApprovedBy),
				}).Get(ctx, &mergeRes); err != nil {
					return fmt.Errorf("ExecuteMerge: %w", err)
				}
				_ = workflow.ExecuteActivity(ctx, "CIDGenerateAckReceipt", activities.GenerateAckReceiptInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   input.CustomerID,
					RequestType:  "MERGE_CUSTOMER_ID",
				}).Get(ctx, nil)
				if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "COMPLETED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  approvalPayload.ApprovedBy,
					Channel:    input.Channel,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("CIDUpdateStatus COMPLETED: %w", err)
				}

				// Notify Policy Management of approved customer merge.
				mergePayload := cidMergeApprovedPayload(input.CustomerID, mergeRes)
				_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:      input.RequestID,
					CustomerID:     input.CustomerID,
					RequestType:    "MERGE_CUSTOMER_ID",
					Outcome:        "APPROVED",
					OutcomePayload: mergePayload,
				}).Get(ctx, nil)

				completed = true
				logger.Info("ManualMergeWorkflow COMPLETED", "requestID", input.RequestID)
				return nil

			case "REJECT":
				reason := "Rejected by approver"
				if approvalPayload.RejectionReason != nil && *approvalPayload.RejectionReason != "" {
					reason = *approvalPayload.RejectionReason
				} else if approvalPayload.Reason != "" {
					reason = approvalPayload.Reason
				}
				_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  approvalPayload.ApprovedBy,
					Reason:     &reason,
					Channel:    input.Channel,
				}).Get(ctx, nil)

				// Notify Policy Management of rejected customer merge.
				_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:      input.RequestID,
					CustomerID:     input.CustomerID,
					RequestType:    "MERGE_CUSTOMER_ID",
					Outcome:        "REJECTED",
					OutcomePayload: mustMarshalJSON(map[string]interface{}{"reason": reason}),
				}).Get(ctx, nil)

				completed = true
				logger.Info("ManualMergeWorkflow: REJECTED", "requestID", input.RequestID)
				return nil
			case "SEND_BACK":
				if !useApproverMissingDocsFlow(ctx) {
					// Replaying a history in which the old code rejected this decision.
					return fmt.Errorf("unknown approval decision: %s", approvalPayload.Decision)
				}
				next, mdErr := runMissingDocsSendBack(ctx,
					missingDocsInput(MissingDocsStageApprover, approvalPayload.MissingDocuments, approvalPayload.ApprovedBy, approvalPayload.Reason),
					withdrawCh, toMissingDocsDataEntry, awaitResubmitOrWithdraw)
				if mdErr != nil {
					return mdErr
				}
				switch next {
				case missingDocsBackToSender:
					// The approver who asked for the documents is the actor of the move back.
					nextApprovalBy = approvalPayload.ApprovedBy
					continue approverPass // CP portal: documents in → back to PENDING_APPROVAL
				case missingDocsToQC:
					break approverPass // data entry submitted → QC, then the approver
				default:
					return nil
				}

			default:
				return fmt.Errorf("unknown approval decision: %s", approvalPayload.Decision)
			}
		}
	}
}

// cidAwaitDecisionWithSLA waits for a decision signal, escalating once at the SLA
// deadline and then granting a 7-day grace window. Returns true if a value was
// received into out before the grace window elapsed. Shared by the manual merge
// and unmerge workflows.
func cidAwaitDecisionWithSLA(ctx workflow.Context, input CIDWorkflowInput, signalName string, out interface{}) bool {
	logger := workflow.GetLogger(ctx)
	slaDays := input.SLADays
	if slaDays == 0 {
		slaDays = 15
	}

	ch := workflow.GetSignalChannel(ctx, signalName)
	gotDecision := false
	slaBreached := false

	slaTimer := workflow.NewTimer(ctx, time.Duration(slaDays)*24*time.Hour)
	sel := workflow.NewSelector(ctx)
	sel.AddFuture(slaTimer, func(f workflow.Future) { slaBreached = true })
	sel.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) {
		c.Receive(ctx, out)
		gotDecision = true
	})
	sel.Select(ctx)

	if slaBreached && !gotDecision {
		logger.Warn("CID SLA breached", "requestID", input.RequestID)
		_ = workflow.ExecuteActivity(ctx, "CIDEscalate", activities.EscalateInput{
			RequestID:    input.RequestID,
			TicketNumber: input.TicketNumber,
			SLABreached:  true,
			EscalateTo:   "CIRCLE_HQ",
		}).Get(ctx, nil)

		graceTimer := workflow.NewTimer(ctx, 7*24*time.Hour)
		sel2 := workflow.NewSelector(ctx)
		sel2.AddFuture(graceTimer, func(f workflow.Future) {})
		sel2.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) {
			c.Receive(ctx, out)
			gotDecision = true
		})
		sel2.Select(ctx)
	}
	return gotDecision
}

// cidRunDocsAndQCStage drives the maker → data-entry → QC review gate shared by
// the manual merge and unmerge workflows (BR-CIDM-008/004/011, FR-CIDM-002/003/007/013).
func cidRunDocsAndQCStage(ctx workflow.Context, input CIDWorkflowInput, requestType string) bool {
	fromStatus := "DATA_ENTRY_IN_PROGRESS"

	if input.Channel != "CP" {
		if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "DATA_ENTRY_IN_PROGRESS",
			FromStatus: "CREATED",
			UpdatedBy:  input.InitiatedBy,
			Channel:    input.Channel,
			OfficeID:   &input.OfficeID,
		}).Get(ctx, nil); err != nil {
			return false
		}

		// Wait for a document submission that satisfies the mandatory-document gate.
		if !cidAwaitValidDocuments(ctx, input, requestType) {
			return false
		}
	} else {
		// For CP channel, document upload happens at initiation; skip DE and go directly to QC.
		fromStatus = "CREATED"
	}

	for {
		if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "PENDING_QC",
			FromStatus: fromStatus,
			UpdatedBy:  input.InitiatedBy,
			Channel:    input.Channel,
			OfficeID:   &input.OfficeID,
		}).Get(ctx, nil); err != nil {
			return false
		}

		var qc QCDecisionPayload
		if !cidAwaitDecisionWithSLA(ctx, input, SignalQCDecision, &qc) {
			_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  "REJECTED",
				FromStatus: "PENDING_QC",
				UpdatedBy:  input.InitiatedBy,
				Reason:     strPtr("No QC decision within SLA + grace period"),
				Channel:    input.Channel,
			}).Get(ctx, nil)
			return false
		}

		switch qc.Decision {
		case QCDecisionForward:
			return true
		case QCDecisionSendBack:
			sendBackStatus := "DATA_ENTRY_IN_PROGRESS"
			if input.Channel == "Portal" || input.Channel == ChannelCP {
				sendBackStatus = "PENDING_DOCUMENTS"
			}

			_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  sendBackStatus,
				FromStatus: "PENDING_QC",
				UpdatedBy:  qc.ReviewedBy,
				Reason:     strPtr("QC send-back for correction"),
				Channel:    input.Channel,
			}).Get(ctx, nil)
			// Re-await a submission that again satisfies the mandatory-document gate.
			if !cidAwaitValidDocuments(ctx, input, requestType) {
				return false
			}
			fromStatus = sendBackStatus
			continue
		default:
			return false
		}
	}
}

// cidAwaitValidDocuments waits for a documents_submitted signal and enforces the
// mandatory-document gate via CIDValidateDocuments. If a submission is missing any
// mandatory document the request is held in PENDING_DOCUMENTS (with the missing set
// recorded) and the stage awaits a fresh submission. It returns true once a
// submission satisfies the gate, or false when the SLA + grace period expires
// (after marking the request DOCUMENTS_EXPIRED). FR-CIDM-002/013, BR-CIDM-002/012.
func cidAwaitValidDocuments(ctx workflow.Context, input CIDWorkflowInput, requestType string) bool {
	for {
		var docs activities.DocumentsSubmittedPayload
		if !cidAwaitDecisionWithSLA(ctx, input, SignalDocumentsSubmitted, &docs) {
			_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  "DOCUMENTS_EXPIRED",
				FromStatus: "PENDING_DOCUMENTS",
				UpdatedBy:  input.InitiatedBy,
				Reason:     strPtr("No document submission within SLA + grace period"),
				Channel:    input.Channel,
			}).Get(ctx, nil)
			return false
		}

		var vres activities.ValidateDocumentsResult
		if err := workflow.ExecuteActivity(ctx, "CIDValidateDocuments", activities.ValidateDocumentsInput{
			RequestID:   input.RequestID,
			RequestType: requestType,
		}).Get(ctx, &vres); err != nil {
			return false
		}
		if vres.Valid {
			return true
		}

		// Mandatory documents still missing — hold in PENDING_DOCUMENTS and wait for
		// the maker to upload the outstanding statutory forms.
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "PENDING_DOCUMENTS",
			FromStatus: "PENDING_DOCUMENTS",
			UpdatedBy:  input.InitiatedBy,
			Reason:     strPtr("Mandatory documents missing: " + strings.Join(vres.MissingDocuments, ", ")),
			Channel:    input.Channel,
		}).Get(ctx, nil)
	}
}

// cidManualApprovalFallback routes a portal merge that failed the straight-through
// criteria (BR-CIDM-018) to a CPC supervisor: it assigns the request, moves it to
// PENDING_APPROVAL and awaits the approver decision with SLA. On APPROVE it executes
// the merge, generates the receipt and marks the request COMPLETED (returns true).
// On REJECT or SLA expiry it sets the terminal status (returns false).
func cidManualApprovalFallback(ctx workflow.Context, input CIDWorkflowInput) bool {
	if err := workflow.ExecuteActivity(ctx, "CIDAssignToCPC", activities.AssignToCPCInput{
		RequestID:  input.RequestID,
		OfficeID:   &input.OfficeID,
		Priority:   1,
		AssignedBy: input.InitiatedBy,
	}).Get(ctx, nil); err != nil {
		return false
	}

	if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  "PENDING_APPROVAL",
		FromStatus: "CREATED",
		UpdatedBy:  input.InitiatedBy,
		Channel:    input.Channel,
	}).Get(ctx, nil); err != nil {
		return false
	}

	var decision ApprovalDecisionPayload
	if !cidAwaitDecisionWithSLA(ctx, input, SignalApprovalDecision, &decision) {
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "PENDING_APPROVAL",
			UpdatedBy:  input.InitiatedBy,
			Reason:     strPtr("No CPC decision within SLA + grace period"),
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return false
	}

	if decision.Decision != "APPROVE" {
		reason := decision.Reason
		if decision.RejectionReason != nil {
			reason = *decision.RejectionReason
		}
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "PENDING_APPROVAL",
			UpdatedBy:  decision.ApprovedBy,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
			RequestID:      input.RequestID,
			CustomerID:     input.CustomerID,
			RequestType:    "MERGE_CUSTOMER_ID",
			Outcome:        "REJECTED",
			OutcomePayload: mustMarshalJSON(map[string]interface{}{"reason": reason}),
		}).Get(ctx, nil)
		return false
	}

	var mergeRes activities.ExecuteMergeResult
	if err := workflow.ExecuteActivity(ctx, "ExecuteMerge", activities.ExecuteMergeInput{
		RequestID:  input.RequestID,
		ApprovedBy: cidParseInt64(decision.ApprovedBy),
	}).Get(ctx, &mergeRes); err != nil {
		return false
	}
	_ = workflow.ExecuteActivity(ctx, "CIDGenerateAckReceipt", activities.GenerateAckReceiptInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		RequestType:  "MERGE_CUSTOMER_ID",
	}).Get(ctx, nil)
	if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  "COMPLETED",
		FromStatus: "PENDING_APPROVAL",
		UpdatedBy:  decision.ApprovedBy,
		Channel:    input.Channel,
	}).Get(ctx, nil); err != nil {
		return false
	}

	// Notify Policy Management of completed customer merge.
	mergePayload := cidMergeApprovedPayload(input.CustomerID, mergeRes)
	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "MERGE_CUSTOMER_ID",
		Outcome:        "APPROVED",
		OutcomePayload: mergePayload,
	}).Get(ctx, nil)

	return true
}
