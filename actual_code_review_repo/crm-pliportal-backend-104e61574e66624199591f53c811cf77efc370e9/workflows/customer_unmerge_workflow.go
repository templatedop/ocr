package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// WF-CIDM-003 / WF-CIDM-004: Customer ID Unmerge workflows.
//
// AadhaarUnmergeWorkflow — self-service: Sequential 2FA (Aadhaar OTP + Email OTP) then restore.
// ManualUnmergeWorkflow  — maker-checker: Channel-based data-entry (IMS: DE required, CP: DE skipped) → QC → CPC approval → restore.
//
// The 7-check eligibility (FR-CIDM-006) is evaluated up-front via the
// /eligibility endpoint and re-confirmed by EvaluateUnmergeEligibility before
// execution. Both reuse the shared primitives and CIDWorkflowInput defined in
// customer_merge_workflow.go / address_change_workflow.go.

// ===========================================================================
// WF-CIDM-003: AadhaarUnmergeWorkflow (2FA: Aadhaar OTP + Email OTP)
// ===========================================================================

func AadhaarUnmergeWorkflow(ctx workflow.Context, input CIDWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("AadhaarUnmergeWorkflow start", "requestID", input.RequestID)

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

	// Step 2: re-confirm eligibility (FR-CIDM-006).
	if rejected, err := cidConfirmUnmergeEligibility(ctx, input); err != nil {
		return err
	} else if rejected {
		return nil
	}

	// Step 3: request Aadhaar OTP (Factor 1).
	var otpResult activities.AadhaarOTPRequestResult
	if err := workflow.ExecuteActivity(ctx, "CIDRequestAadhaarOTP", activities.AadhaarOTPRequestInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Channel:    input.Channel,
	}).Get(ctx, &otpResult); err != nil {
		return fmt.Errorf("CIDRequestAadhaarOTP: %w", err)
	}
	otpRequest.sent()

	// Step 4: bounded OTP submit + verify loop for Aadhaar OTP.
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
	logger.Info("AadhaarUnmergeWorkflow: factor 1 (Aadhaar) verified", "requestID", input.RequestID)

	// ── Factor 2: Email OTP ──────────────────────────────────────────────────
	currentStep = "WAITING_EMAIL_OTP"
	confirmed, err := WaitFor2FAConfirmation(ctx, TFAConfig{
		RequestID:      input.RequestID,
		TicketNumber:   input.TicketNumber,
		CustomerID:     input.CustomerID,
		Mode:           TFAModeSingle,
		PrimaryChannel: activities.DeliveryChannelEmail,
	})
	if err != nil || !confirmed {
		reason := "Email 2FA verification failed or cancelled"
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "CREATED",
			UpdatedBy:  input.InitiatedBy,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return temporal.NewApplicationError("Email 2FA verification failed or cancelled", "ERR-NFS-2FA-FAILED")
	}
	logger.Info("AadhaarUnmergeWorkflow: factor 2 (Email) verified", "requestID", input.RequestID)

	// Step 5: execute the unmerge.
	currentStep = "APPLYING"
	var unmergeRes activities.ExecuteUnmergeResult
	if err := workflow.ExecuteActivity(ctx, "ExecuteUnmerge", activities.ExecuteUnmergeInput{
		RequestID:  input.RequestID,
		ApprovedBy: input.CustomerID,
	}).Get(ctx, &unmergeRes); err != nil {
		return fmt.Errorf("ExecuteUnmerge: %w", err)
	}

	_ = workflow.ExecuteActivity(ctx, "CIDGenerateAckReceipt", activities.GenerateAckReceiptInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		RequestType:  "UNMERGE_CUSTOMER_ID",
	}).Get(ctx, nil)

	if err := workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  "COMPLETED",
		FromStatus: "CREATED",
		UpdatedBy:  input.InitiatedBy,
		Channel:    input.Channel,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CIDUpdateStatus COMPLETED: %w", err)
	}

	// Notify Policy Management of completed customer unmerge.
	unmergePayload := cidUnmergeApprovedPayload(input.CustomerID, unmergeRes)
	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "UNMERGE_CUSTOMER_ID",
		Outcome:        "APPROVED",
		OutcomePayload: unmergePayload,
		PolicyNumbers:  cidUnmergeRestoredPolicies(unmergeRes),
	}).Get(ctx, nil)

	completed = true
	currentStep = "COMPLETED"

	logger.Info("AadhaarUnmergeWorkflow COMPLETED", "requestID", input.RequestID)
	return nil
}

// ===========================================================================
// WF-CIDM-004: ManualUnmergeWorkflow (maker-checker)
// ===========================================================================

func ManualUnmergeWorkflow(ctx workflow.Context, input CIDWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("ManualUnmergeWorkflow start", "requestID", input.RequestID)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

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

	// Step 2: re-confirm eligibility (FR-CIDM-006).
	if rejected, err := cidConfirmUnmergeEligibility(ctx, input); err != nil {
		return err
	} else if rejected {
		return nil
	}

	// Step 3: assign to CPC.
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

	// Step 4: data-entry stage based on channel.
	//
	// Channel routing:
	//   - CP     : supporting documents are captured at request creation/indexing,
	//              so data-entry stage is SKIPPED and goes straight to QC.
	//   - IMS/IMSCPC/others : capture documents in the data-entry stage below.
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
			logger.Info("ManualUnmergeWorkflow: withdrawal signal received — exiting", "requestID", input.RequestID)
			return nil
		}
	} else {
		logger.Info("ManualUnmergeWorkflow: CP channel — documents captured at creation, skipping data-entry", "requestID", input.RequestID)
	}

	slaDays := input.SLADays
	if slaDays == 0 {
		slaDays = 15
	}

	// awaitDecisionWithSLA waits for a decision signal, escalating once at the SLA
	// deadline then allowing a 7-day grace window.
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

	// awaitResubmitOrWithdraw blocks after a SEND_BACK until operator re-submits or withdraws.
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
			RequestType:  "UNMERGE_CUSTOMER_ID",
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
				logger.Info("ManualUnmergeWorkflow: QC forwarded to approver", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				nextApprovalBy = qcPayload.ReviewedBy
				break qcStage
			case QCDecisionSendBack:
				logger.Info("ManualUnmergeWorkflow: QC sent back for data-entry corrections", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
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
					logger.Info("ManualUnmergeWorkflow: withdrawal during QC send-back — exiting", "requestID", input.RequestID)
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
				logger.Info("ManualUnmergeWorkflow approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				var unmergeRes activities.ExecuteUnmergeResult
				if err := workflow.ExecuteActivity(ctx, "ExecuteUnmerge", activities.ExecuteUnmergeInput{
					RequestID:  input.RequestID,
					ApprovedBy: cidParseInt64(approvalPayload.ApprovedBy),
				}).Get(ctx, &unmergeRes); err != nil {
					return fmt.Errorf("ExecuteUnmerge: %w", err)
				}
				_ = workflow.ExecuteActivity(ctx, "CIDGenerateAckReceipt", activities.GenerateAckReceiptInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   input.CustomerID,
					RequestType:  "UNMERGE_CUSTOMER_ID",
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

				// Notify Policy Management of completed customer unmerge.
				unmergePayload := cidUnmergeApprovedPayload(input.CustomerID, unmergeRes)
				_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:      input.RequestID,
					CustomerID:     input.CustomerID,
					RequestType:    "UNMERGE_CUSTOMER_ID",
					Outcome:        "APPROVED",
					OutcomePayload: unmergePayload,
					PolicyNumbers:  cidUnmergeRestoredPolicies(unmergeRes),
				}).Get(ctx, nil)

				completed = true
				logger.Info("ManualUnmergeWorkflow COMPLETED", "requestID", input.RequestID)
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

				// Notify Policy Management of rejected customer unmerge.
				_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:      input.RequestID,
					CustomerID:     input.CustomerID,
					RequestType:    "UNMERGE_CUSTOMER_ID",
					Outcome:        "REJECTED",
					OutcomePayload: mustMarshalJSON(map[string]interface{}{"reason": reason}),
				}).Get(ctx, nil)

				completed = true
				logger.Info("ManualUnmergeWorkflow: REJECTED", "requestID", input.RequestID)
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

// cidConfirmUnmergeEligibility re-runs the 7-check eligibility just before
// execution. Returns rejected=true (and transitions the request to REJECTED) when
// the request is no longer eligible.
func cidConfirmUnmergeEligibility(ctx workflow.Context, input CIDWorkflowInput) (rejected bool, err error) {
	windowDays := input.WindowDays
	if windowDays == 0 {
		windowDays = 180
	}
	var elig activities.EvaluateEligibilityResult
	if e := workflow.ExecuteActivity(ctx, "EvaluateUnmergeEligibility", activities.EvaluateEligibilityInput{
		RequestID:  input.RequestID,
		WindowDays: windowDays,
	}).Get(ctx, &elig); e != nil {
		return false, fmt.Errorf("EvaluateUnmergeEligibility: %w", e)
	}
	if !elig.Eligible {
		reason := elig.BlockingReason
		if reason == "" {
			reason = "unmerge eligibility checks failed"
		}
		_ = workflow.ExecuteActivity(ctx, "CIDUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "CREATED",
			UpdatedBy:  input.InitiatedBy,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return true, nil
	}
	return false, nil
}
