// Package workflows — manual (no-OTP) Mobile Change and Email Change journeys.
//
// ManualMobileChangeWorkflow and ManualEmailChangeWorkflow drive the
// operator-assisted contact-change journey:
//
//	CREATED  (indexing == request creation)
//	  -> DATA_ENTRY_IN_PROGRESS   (await data_entry_submitted)
//	  -> PENDING_QC               (await qc_decision: FORWARD | SEND_BACK)
//	  -> PENDING_APPROVAL         (await approval_decision: APPROVE | REJECT)
//	  -> COMPLETED                (apply the new contact + version history)
//
// They are the two-step-OTP-free counterparts of WF-NFS-006 (MobileChangeWorkflow)
// and WF-NFS-007 (EmailChangeWorkflow), which stay in place unchanged for the
// self-service OTP journeys. No OTP is sent or verified anywhere below: the
// customer's identity is established by the supporting documents captured at
// indexing / data entry and checked by the QC reviewer and the approver.
//
// A QC SEND_BACK returns the request to the data-entry stage; it can only reach
// the approver via a QC FORWARD. The state machine mirrors
// ManualBankDetailChangeWorkflow so the QC and approver screens, the SLA
// escalation and the withdrawal signal behave identically across journeys.
package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// ---------------------------------------------------------------------------
// Shared stage machine
// ---------------------------------------------------------------------------

// manualStageOutcome is how the data-entry → QC → approval stage machine ended.
type manualStageOutcome int

const (
	// manualStageApproved — the approver said APPROVE; the caller must now apply
	// the change and mark the request COMPLETED.
	manualStageApproved manualStageOutcome = iota
	// manualStageRejected — QC or the approver rejected it, or the SLA + grace
	// window elapsed with no decision. The stage machine has already written the
	// terminal REJECTED status.
	manualStageRejected
	// manualStageWithdrawn — a withdrawal_requested signal arrived. The
	// withdrawal workflow owns the terminal status.
	manualStageWithdrawn
)

// manualStageResult carries the stage machine's outcome plus the actor to
// record against the applied change.
type manualStageResult struct {
	Outcome    manualStageOutcome
	DecidedBy  string
	Remarks    string
	RejectedAt string // PENDING_QC or PENDING_APPROVAL, for logging only
}

// runManualContactChangeStages runs the shared data-entry → QC → approval stage
// machine for the manual contact-change journeys.
//
// statusActivity is the journey's registered status-update activity
// ("MobileUpdateStatus" or "EmailUpdateStatus"); it is passed in rather than
// hard-coded so each journey's status transitions keep their own audit trail.
//
// The caller is responsible for StoreWorkflowState (so the HTTP layer can
// signal the workflow before this function is entered) and for applying the
// change once manualStageApproved is returned.
func runManualContactChangeStages(
	ctx workflow.Context,
	input ManualContactChangeWorkflowInput,
	statusActivity string,
) (manualStageResult, error) {
	logger := workflow.GetLogger(ctx)

	// The withdrawal signal can arrive at any stage.
	withdrawCh := workflow.GetSignalChannel(ctx, "withdrawal_requested")

	// -----------------------------------------------------------------------
	// Stage 1 — data entry.
	//
	// Channel routing (indexing == request creation):
	//   - CP     : supporting documents are captured at request creation, so the
	//              data-entry stage is SKIPPED and the request goes straight to QC.
	//   - IMSCPC : (and every other manual channel) capture documents in the
	//              data-entry stage below before QC.
	// -----------------------------------------------------------------------
	// deSubmittedBy is who submitted the latest data entry / re-submission; it is
	// the actor of the following PENDING_QC transition.
	var deSubmittedBy string
	if input.Channel != ChannelCP {
		if err := workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
			RequestID:     input.RequestID,
			NewStatus:     "DATA_ENTRY_IN_PROGRESS",
			UpdatedBy:     decidedByOr(input.CreatedBy, input.InitiatedBy),
			KeepUpdatedBy: true, // initiation — do not stamp updated_by
			Channel:       input.Channel,
			OfficeID:      &input.OfficeID,
		}).Get(ctx, nil); err != nil {
			return manualStageResult{}, fmt.Errorf("UpdateStatus DATA_ENTRY_IN_PROGRESS: %w", err)
		}

		dataEntryCh := workflow.GetSignalChannel(ctx, SignalDataEntrySubmitted)
		var dataEntryPayload activities.DocumentsSubmittedPayload
		var withdrawn bool
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(dataEntryCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &dataEntryPayload) })
		sel.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, nil); withdrawn = true })
		sel.Select(ctx)
		if withdrawn {
			logger.Info("manual contact change: withdrawal signal received during data entry — exiting",
				"requestID", input.RequestID)
			return manualStageResult{Outcome: manualStageWithdrawn}, nil
		}
		logger.Info("manual contact change: data entry submitted",
			"requestID", input.RequestID, "documents", len(dataEntryPayload.UploadedDocuments),
			"by", dataEntryPayload.SubmittedBy)
		deSubmittedBy = dataEntryPayload.SubmittedBy
	} else {
		logger.Info("manual contact change: CP channel — documents captured at creation, skipping data-entry",
			"requestID", input.RequestID)
	}

	slaDays := input.SLADays
	if slaDays == 0 {
		slaDays = defaultManualSLADays
	}

	// awaitDecisionWithSLA waits for a decision signal, escalating once at the
	// SLA deadline then allowing a 7-day grace window. Returns true if a value
	// arrived.
	awaitDecisionWithSLA := func(ch workflow.ReceiveChannel, out interface{}) bool {
		gotDecision := false
		slaBreached := false
		slaTimer := workflow.NewTimer(ctx, time.Duration(slaDays)*24*time.Hour)
		s := workflow.NewSelector(ctx)
		s.AddFuture(slaTimer, func(f workflow.Future) { slaBreached = true })
		s.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) { c.Receive(ctx, out); gotDecision = true })
		s.Select(ctx)

		if slaBreached && !gotDecision {
			logger.Warn("SLA breached", "requestID", input.RequestID)
			_ = workflow.ExecuteActivity(ctx, "Escalate", activities.EscalateInput{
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

	// awaitResubmitOrWithdraw blocks after a SEND_BACK until the operator
	// re-submits data entry (data_entry_submitted / documents_submitted) or the
	// request is withdrawn. Returns true on withdrawal.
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
		if !withdrawnNow {
			deSubmittedBy = resubmitPayload.SubmittedBy
		}
		return withdrawnNow
	}

	// initiationQC: when the data-entry stage is skipped, the first move to
	// PENDING_QC happens straight from CREATED as part of initiation, so it must
	// not stamp service_request.updated_by. Later entries (re-QC) do.
	initiationQC := input.Channel == ChannelCP
	for {
		// qcReviewedBy is the QC user who forwarded the request: the move to
		// PENDING_APPROVAL that follows is their action, so it is stamped into
		// service_request.updated_by and audit_log.performed_by — never the customer id.
		var qcReviewedBy string
		// ===== Stage 2 — QC PASS =====
	qcStage:
		for {
			keepUpdatedBy := initiationQC
			initiationQC = false
			qcActor := decidedByOr(deSubmittedBy, input.InitiatedBy) // data-entry submitter
			if keepUpdatedBy {
				qcActor = decidedByOr(input.CreatedBy, input.InitiatedBy) // initiation → created_by
			}
			if err := workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
				RequestID:     input.RequestID,
				NewStatus:     "PENDING_QC",
				UpdatedBy:     qcActor,
				KeepUpdatedBy: keepUpdatedBy,
				Channel:       input.Channel,
				OfficeID:      &input.OfficeID,
			}).Get(ctx, nil); err != nil {
				return manualStageResult{}, fmt.Errorf("UpdateStatus PENDING_QC: %w", err)
			}

			qcCh := workflow.GetSignalChannel(ctx, SignalQCDecision)
			var qcPayload QCDecisionPayload
			if !awaitDecisionWithSLA(qcCh, &qcPayload) {
				_ = workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_QC",
					UpdatedBy:  input.InitiatedBy,
					Reason:     strPtr("No QC decision within SLA + grace period"),
					Channel:    input.Channel,
				}).Get(ctx, nil)
				return manualStageResult{
					Outcome:    manualStageRejected,
					DecidedBy:  input.InitiatedBy,
					Remarks:    "No QC decision within SLA + grace period",
					RejectedAt: "PENDING_QC",
				}, nil
			}

			switch qcPayload.Decision {
			case QCDecisionForward:
				logger.Info("manual contact change: QC forwarded to approver",
					"requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				qcReviewedBy = qcPayload.ReviewedBy
				break qcStage

			case QCDecisionSendBack:
				logger.Info("manual contact change: QC sent back for data-entry corrections",
					"requestID", input.RequestID, "by", qcPayload.ReviewedBy)

				sendBackStatus := "DATA_ENTRY_IN_PROGRESS"
				if input.Channel == "Portal" || input.Channel == ChannelCP {
					sendBackStatus = "PENDING_DOCUMENTS"
				}

				if err := workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  sendBackStatus,
					FromStatus: "PENDING_QC",
					UpdatedBy:  qcPayload.ReviewedBy,
					Reason:     &qcPayload.Remarks,
					Channel:    input.Channel,
				}).Get(ctx, nil); err != nil {
					return manualStageResult{}, fmt.Errorf("UpdateStatus %s (QC send-back): %w", sendBackStatus, err)
				}
				if awaitResubmitOrWithdraw() {
					logger.Info("manual contact change: withdrawal during QC send-back — exiting",
						"requestID", input.RequestID)
					return manualStageResult{Outcome: manualStageWithdrawn}, nil
				}
				// loop → re-enter QC.

			default:
				return manualStageResult{}, fmt.Errorf("unknown QC decision: %s", qcPayload.Decision)
			}
		}

		// ===== Stage 3 — APPROVER PASS =====
		if err := workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "PENDING_APPROVAL",
			FromStatus: "PENDING_QC",
			UpdatedBy:  decidedByOr(qcReviewedBy, input.InitiatedBy),
			Channel:    input.Channel,
			OfficeID:   &input.OfficeID,
		}).Get(ctx, nil); err != nil {
			return manualStageResult{}, fmt.Errorf("UpdateStatus PENDING_APPROVAL: %w", err)
		}

		approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
		var approvalPayload ApprovalDecisionPayload
		if !awaitDecisionWithSLA(approvalCh, &approvalPayload) {
			_ = workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  "REJECTED",
				FromStatus: "PENDING_APPROVAL",
				UpdatedBy:  input.InitiatedBy,
				Reason:     strPtr("No approval decision within SLA + grace period"),
				Channel:    input.Channel,
			}).Get(ctx, nil)
			return manualStageResult{
				Outcome:    manualStageRejected,
				DecidedBy:  input.InitiatedBy,
				Remarks:    "No approval decision within SLA + grace period",
				RejectedAt: "PENDING_APPROVAL",
			}, nil
		}

		switch approvalPayload.Decision {
		case "APPROVE":
			logger.Info("manual contact change: approved",
				"requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
			return manualStageResult{
				Outcome:   manualStageApproved,
				DecidedBy: approvalPayload.ApprovedBy,
				Remarks:   approvalPayload.Reason,
			}, nil

		case "REJECT":
			reason := "Rejected by approver"
			if approvalPayload.RejectionReason != nil && *approvalPayload.RejectionReason != "" {
				reason = *approvalPayload.RejectionReason
			}
			_ = workflow.ExecuteActivity(ctx, statusActivity, activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  "REJECTED",
				FromStatus: "PENDING_APPROVAL",
				UpdatedBy:  approvalPayload.ApprovedBy,
				Reason:     &reason,
				Channel:    input.Channel,
			}).Get(ctx, nil)
			return manualStageResult{
				Outcome:    manualStageRejected,
				DecidedBy:  approvalPayload.ApprovedBy,
				Remarks:    reason,
				RejectedAt: "PENDING_APPROVAL",
			}, nil

		default:
			return manualStageResult{}, fmt.Errorf("unknown approval decision: %s", approvalPayload.Decision)
		}
	}
}

// storeManualWorkflowState persists workflow_id / workflow_run_id on the
// service request so the HTTP data-entry / QC / approval endpoints can signal
// this workflow.
func storeManualWorkflowState(ctx workflow.Context, requestID string) error {
	wfInfo := workflow.GetInfo(ctx)
	if err := workflow.ExecuteActivity(ctx, "StoreWorkflowState", activities.StoreWorkflowStateInput{
		RequestID:     requestID,
		WorkflowID:    wfInfo.WorkflowExecution.ID,
		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("StoreWorkflowState: %w", err)
	}
	return nil
}

// ===========================================================================
// WF-NFS-006M: ManualMobileChangeWorkflow (no OTP)
// ===========================================================================

// ManualMobileChangeWorkflow implements the indexing → data entry → QC →
// approval journey for a mobile-number change. It is the operator-assisted
// counterpart of MobileChangeWorkflow (WF-NFS-006). Its only OTP is the one
// to the NEW number at indexing; the existing number is not verified.
func ManualMobileChangeWorkflow(ctx workflow.Context, input ManualContactChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("ManualMobileChangeWorkflow start", "requestID", input.RequestID, "channel", input.Channel)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	// Mark FAILED on an unhandled failure before reaching a terminal state.
	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, "MobileUpdateStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Register the OTP-state query before the first activity: the HTTP layer
	// queries it right after starting the workflow, and a query that arrives
	// before the handler exists fails as "unknown queryType", which the
	// handler reads as an old worker and reports otp_sent=false at once.
	otpRequest := newOTPRequestTracker(ctx)
	defer func() { otpRequest.settle(err) }()

	if err = storeManualWorkflowState(ctx, input.RequestID); err != nil {
		return err
	}

	// Indexing: prove the person at the counter controls the NEW mobile number before
	// any data entry is allowed. Versioned — workflows started earlier skip it.
	if workflow.GetVersion(ctx, manualContactOTPVersion, workflow.DefaultVersion, 1) >= 1 {
		if err = verifyManualNewContactOTP(ctx, input, "NEW_MOBILE", otpRequest); err != nil {
			// OTP never verified → close the request (DOCUMENTS_EXPIRED / REJECTED)
			// instead of failing it; system errors still end as FAILED.
			if closeOnManualContactOTPOutcome(ctx, input, "MobileUpdateStatus", err) {
				completed = true
				return nil
			}
			return err
		}
	}

	stage, err := runManualContactChangeStages(ctx, input, "MobileUpdateStatus")
	if err != nil {
		return err
	}
	switch stage.Outcome {
	case manualStageWithdrawn:
		completed = true
		return nil
	case manualStageRejected:
		completed = true
		logger.Info("ManualMobileChangeWorkflow: REJECTED", "requestID", input.RequestID, "at", stage.RejectedAt)
		return nil
	}

	appliedBy := stage.DecidedBy
	if appliedBy == "" {
		appliedBy = input.InitiatedBy
	}

	// -----------------------------------------------------------------------
	// Apply — version history, then the canonical customer_contact row.
	// -----------------------------------------------------------------------
	var updateResult activities.UpdateMobileDataResult
	if err = workflow.ExecuteActivity(ctx, "UpdateMobileData", activities.UpdateMobileDataInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		UpdatedBy:  appliedBy,
	}).Get(ctx, &updateResult); err != nil {
		return fmt.Errorf("UpdateMobileData: %w", err)
	}

	newMobile := input.NewValue
	if updateResult.NewMobileNumber != nil {
		newMobile = *updateResult.NewMobileNumber
	}

	if err = workflow.ExecuteActivity(ctx, "CustomerMobileUpdate", activities.UpdateCustomerMobileInput{
		RequestID:       input.RequestID,
		CustomerID:      input.CustomerID,
		UpdatedBy:       appliedBy,
		NewMobileNumber: newMobile,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CustomerMobileUpdate: %w", err)
	}

	// Acknowledgement receipt is best-effort.
	_ = workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		RequestType:  "MOBILE_CHANGE",
	}).Get(ctx, nil)

	if err = workflow.ExecuteActivity(ctx, "MobileUpdateStatus", activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  "COMPLETED",
		FromStatus: "PENDING_APPROVAL",
		UpdatedBy:  appliedBy,
		Channel:    input.Channel,
		OfficeID:   &input.OfficeID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
	}
	// Terminal COMPLETED reached — protect it from the FAILED handler.
	completed = true

	// Notifications are best-effort; a failure must not undo a COMPLETED change.
	if nErr := workflow.ExecuteActivity(ctx, "SendMobileChangeSuccessNotification",
		activities.MobileChangeSuccessNotificationInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
		}).Get(ctx, nil); nErr != nil {
		logger.Warn("ManualMobileChangeWorkflow: success notification failed",
			"requestID", input.RequestID, "error", nErr)
	}

	payload := map[string]interface{}{"contact_value": newMobile}
	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "MOBILE_CHANGE",
		Outcome:        "APPROVED",
		OutcomePayload: mustMarshalJSON(payload),
	}).Get(ctx, nil)

	logger.Info("ManualMobileChangeWorkflow COMPLETED", "requestID", input.RequestID)
	return nil
}

// ===========================================================================
// WF-NFS-007M: ManualEmailChangeWorkflow (no OTP)
// ===========================================================================

// ManualEmailChangeWorkflow implements the indexing → data entry → QC →
// approval journey for an email-address change. It is the operator-assisted
// counterpart of EmailChangeWorkflow (WF-NFS-007) and sends no OTP at any
// point.
func ManualEmailChangeWorkflow(ctx workflow.Context, input ManualContactChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("ManualEmailChangeWorkflow start", "requestID", input.RequestID, "channel", input.Channel)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, "EmailUpdateStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Register the OTP-state query before the first activity: the HTTP layer
	// queries it right after starting the workflow, and a query that arrives
	// before the handler exists fails as "unknown queryType", which the
	// handler reads as an old worker and reports otp_sent=false at once.
	otpRequest := newOTPRequestTracker(ctx)
	defer func() { otpRequest.settle(err) }()

	if err = storeManualWorkflowState(ctx, input.RequestID); err != nil {
		return err
	}

	// Indexing: prove the person at the counter controls the NEW email address before
	// any data entry is allowed. Versioned — workflows started earlier skip it.
	if workflow.GetVersion(ctx, manualContactOTPVersion, workflow.DefaultVersion, 1) >= 1 {
		if err = verifyManualNewContactOTP(ctx, input, "NEW_EMAIL", otpRequest); err != nil {
			// OTP never verified → close the request (DOCUMENTS_EXPIRED / REJECTED)
			// instead of failing it; system errors still end as FAILED.
			if closeOnManualContactOTPOutcome(ctx, input, "EmailUpdateStatus", err) {
				completed = true
				return nil
			}
			return err
		}
	}

	stage, err := runManualContactChangeStages(ctx, input, "EmailUpdateStatus")
	if err != nil {
		return err
	}
	switch stage.Outcome {
	case manualStageWithdrawn:
		completed = true
		return nil
	case manualStageRejected:
		completed = true
		logger.Info("ManualEmailChangeWorkflow: REJECTED", "requestID", input.RequestID, "at", stage.RejectedAt)
		return nil
	}

	appliedBy := stage.DecidedBy
	if appliedBy == "" {
		appliedBy = input.InitiatedBy
	}

	var updateResult activities.UpdateEmailDataResult
	if err = workflow.ExecuteActivity(ctx, "UpdateEmailData", activities.UpdateEmailDataInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		UpdatedBy:  appliedBy,
	}).Get(ctx, &updateResult); err != nil {
		return fmt.Errorf("UpdateEmailData: %w", err)
	}

	newEmail := input.NewValue
	if updateResult.NewEmail != nil {
		newEmail = *updateResult.NewEmail
	}

	if err = workflow.ExecuteActivity(ctx, "CustomerEmailUpdate", activities.UpdateCustomerEmailInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		UpdatedBy:  appliedBy,
		NewEmail:   newEmail,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CustomerEmailUpdate: %w", err)
	}

	_ = workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		RequestType:  "EMAIL_CHANGE",
	}).Get(ctx, nil)

	if err = workflow.ExecuteActivity(ctx, "EmailUpdateStatus", activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  "COMPLETED",
		FromStatus: "PENDING_APPROVAL",
		UpdatedBy:  appliedBy,
		Channel:    input.Channel,
		OfficeID:   &input.OfficeID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
	}
	completed = true

	if nErr := workflow.ExecuteActivity(ctx, "SendEmailChangeSuccessNotification",
		activities.EmailChangeSuccessNotificationInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
		}).Get(ctx, nil); nErr != nil {
		logger.Warn("ManualEmailChangeWorkflow: success notification failed",
			"requestID", input.RequestID, "error", nErr)
	}

	// "email" is the key Policy Management applies for EMAIL_CHANGE (see
	// EmailChangeWorkflow); contact_value is kept so the shape matches MOBILE_CHANGE.
	payload := map[string]interface{}{"email": newEmail, "contact_value": newEmail}
	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "EMAIL_CHANGE",
		Outcome:        "APPROVED",
		OutcomePayload: mustMarshalJSON(payload),
	}).Get(ctx, nil)

	logger.Info("ManualEmailChangeWorkflow COMPLETED", "requestID", input.RequestID)
	return nil
}
