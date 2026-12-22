// Package workflows implements Temporal workflow stubs for name change and withdrawal.
//
// WF-NFS-003: Aadhaar-based Name Change
//   - OTP window: 15 minutes (configurable)
//   - Signal: "otp_submitted" carries OTP value
//   - On timeout: status → DOCUMENTS_EXPIRED
//   - On verify success: UpdateNameData → COMPLETED (BR-NFS-007)
//   - BR-NFS-010: DOB from UIDAI response DISCARDED
//
// WF-NFS-004: Manual Name Change (CPC Approval Workflow)
//   - BR-NFS-008: At least one legal document required
//   - Signal: "documents_submitted" moves to AssignToCPC
//   - Signal: "approval_decision" — APPROVE → UpdateNameData → COMPLETED
//     — REJECT → REJECTED
//     — SEND_BACK → PENDING_DOCUMENTS
//   - On SLA breach: Escalate activity
//   - BR-NFS-009: On APPROVE, customer.name.updated event propagated to all policies
//
// WF-NFS-005: Customer Withdrawal
//   - BR-NFS-013: Withdrawal only allowed for CREATED/PENDING_DOCUMENTS/PENDING_APPROVAL
//   - Auto-approved if partial_processing_flag=FALSE
//   - Manual CPC approval required if partial_processing_flag=TRUE
//   - On completion: CancelPendingActivities cancels missing-doc links + CPC queue entries
//
// WORKFLOW STATE NOTE:
//
//	StoreWorkflowState is always the FIRST activity. It persists workflow_id + workflow_run_id
//	into nfs.service_request. HTTP handlers use tc.SignalWorkflow with these IDs.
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

// NameChangeWorkflowInput is the input type for WF-NFS-003 and WF-NFS-004.
type NameChangeWorkflowInput struct {
	// CreatedBy is service_request.created_by (IMS user for channel=IMS, else the
	// customer id); recorded as the actor of the initiation-time transitions.
	CreatedBy string `json:"created_by,omitempty"`

	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	CustomerID   int64   `json:"customer_id"`
	PolicyNumber *string `json:"policy_number,omitempty"`
	AuthMethod   string  `json:"auth_method"` // AADHAAR or MANUAL
	Channel      string  `json:"channel"`
	OfficeID     int64   `json:"office_id,omitempty"`
	InitiatedBy  string  `json:"initiated_by"`
	SLADays      int     `json:"sla_days"` // 15 or 30
	// Missing-documents send-back timers (migration 053). Zero means the
	// defaults (3-day reminder, 7-day auto-withdrawal).
	MissingDocReminderDays int `json:"missing_doc_reminder_days,omitempty"`
	MissingDocExpiryDays   int `json:"missing_doc_expiry_days,omitempty"`
}

// WithdrawalWorkflowInput is the input type for WF-NFS-005.
type WithdrawalWorkflowInput struct {
	RequestID             string `json:"request_id"`
	TicketNumber          string `json:"ticket_number"`
	CustomerID            int64  `json:"customer_id"`
	WithdrawalReason      string `json:"withdrawal_reason"`
	RequestedBy           string `json:"requested_by"`
	PartialProcessingFlag bool   `json:"partial_processing_flag"`
	AuthMethod            string `json:"auth_method,omitempty"`
}

// SignalWithdrawalDecision is the signal name for CPC withdrawal approval.
const SignalWithdrawalDecision = "withdrawal_decision"

// withdrawalActivityOpts is the standard activity options for withdrawal operations.
var withdrawalActivityOpts = workflow.ActivityOptions{
	StartToCloseTimeout: 30 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
		InitialInterval: 2 * time.Second,
	},
}

// ===========================================================================
// WF-NFS-003: AadhaarNameChangeWorkflow
// ===========================================================================

// AadhaarNameChangeWorkflow handles Aadhaar-based name change (immediate path).
// Triggered by CORE-005 POST /nfs/name-change/initiate when auth_method=AADHAAR.
//
// FR-NFS-004: Aadhaar name change.
// BR-NFS-007: UIDAI name is authoritative on successful OTP verification.
// BR-NFS-010: DOB from UIDAI response must be discarded.
// BR-NFS-009: customer.name.updated event propagated to all policies on COMPLETE.
//
// State machine: CREATED → [OTP sent] → [Signal: otp_submitted / 15-min timeout]
//
//	→ [VerifyOTP] → UpdateNameData → COMPLETED
//	                                → DOCUMENTS_EXPIRED (on timeout)
func AadhaarNameChangeWorkflow(ctx workflow.Context, input NameChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("WF-NFS-003 AadhaarNameChangeWorkflow started",
		"requestID", input.RequestID,
		"ticketNumber", input.TicketNumber,
	)

	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
			InitialInterval: 2 * time.Second,
		},
	})

	// Point 5: mark FAILED on an unhandled activity failure.
	defer func() {
		if err != nil {
			markRequestFailed(ctx, "UpdateNameStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	var act *activities.NameChangeActivities

	// Step 1: Store workflow state — enables HTTP signal dispatch.
	// WORKFLOW STATE: workflow_id + workflow_run_id persisted to DB.
	var storeResult activities.StoreWorkflowStateResult
	if err := workflow.ExecuteActivity(actCtx, act.StoreWorkflowStateForName,
		activities.StoreWorkflowStateInput{RequestID: input.RequestID},
	).Get(ctx, &storeResult); err != nil {
		return err
	}

	// Step 2: Send Aadhaar OTP (BR-NFS-007: Aadhaar identity verification).
	var otpResult activities.AadhaarOTPRequestResult
	if err := workflow.ExecuteActivity(actCtx, act.RequestNameOTP,
		activities.AadhaarOTPRequestInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
		},
	).Get(ctx, &otpResult); err != nil {
		return err
	}

	// Step 3+4: OTP submit + verify with bounded retry (point 1).
	// BR-NFS-010: DOB from UIDAI response DISCARDED inside VerifyNameOTP.
	// Customer may re-submit the OTP up to maxOTPAttempts times within the window.
	// Timeout → DOCUMENTS_EXPIRED; attempts exhausted → REJECTED.
	verifyOTP := func(uctx workflow.Context, p OTPSignalPayload) error {
		var verifyResult activities.AadhaarOTPVerifyResult
		vctx := workflow.WithActivityOptions(uctx, otpVerifyAttemptOpts)
		if err := workflow.ExecuteActivity(vctx, act.VerifyNameOTP,
			activities.AadhaarOTPVerifyInput{
				RequestID:    input.RequestID,
				OTPSubmitted: p.OTP,
				// Frontend does not know the UIDAI txn — use the txn returned by otp-gen,
				// which the workflow holds in memory across the otp_submitted wait.
				OTPReferenceID: otpResult.OTPReferenceID,
				CustomerID:     input.CustomerID,
				UID:            otpResult.UID,
			},
		).Get(uctx, &verifyResult); err != nil {
			return err
		}
		if !verifyResult.Verified {
			return fmt.Errorf("invalid OTP: %s", verifyResult.FailReason)
		}
		return nil
	}

	switch waitAndVerifyAadhaarOTPWithResend(ctx, &otpResult, act.RequestNameOTP, activities.AadhaarOTPRequestInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
	}, verifyOTP) {
	case otpLoopExpired:
		// OTP window expired → DOCUMENTS_EXPIRED (BR-NFS-012).
		logger.Warn("WF-NFS-003: OTP window expired — transitioning to DOCUMENTS_EXPIRED",
			"requestID", input.RequestID)
		_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
			activities.UpdateStatusInput{
				RequestID: input.RequestID,
				NewStatus: "DOCUMENTS_EXPIRED",
				UpdatedBy: "000000",
			},
		).Get(ctx, nil)
		return nil
	case otpLoopRejected:
		logger.Warn("WF-NFS-003: OTP verification failed after max attempts — REJECTED",
			"requestID", input.RequestID)
		rejReason := fmt.Sprintf("OTP verification failed after %d attempts", maxOTPAttempts)
		_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
			activities.UpdateStatusInput{
				RequestID: input.RequestID,
				NewStatus: "REJECTED",
				UpdatedBy: "000000",
				Reason:    &rejReason,
			},
		).Get(ctx, nil)
		return nil
	}
	// otpLoopVerified — proceed to wait for confirmation.

	// Add confirmation step
	var confirmationDecision string
	err = workflow.SetUpdateHandlerWithOptions(ctx, UpdateConfirmChange,
		func(uctx workflow.Context, p ConfirmChangePayload) (bool, error) {
			if confirmationDecision != "" {
				return false, fmt.Errorf("decision already recorded")
			}
			confirmationDecision = "CONFIRM"
			return true, nil
		},
		workflow.UpdateHandlerOptions{})
	if err != nil {
		logger.Error("Failed to set confirm update handler", "error", err)
	}

	err = workflow.SetUpdateHandlerWithOptions(ctx, UpdateCancelChange,
		func(uctx workflow.Context, p CancelChangePayload) (bool, error) {
			if confirmationDecision != "" {
				return false, fmt.Errorf("decision already recorded")
			}
			confirmationDecision = "CANCEL"
			return true, nil
		},
		workflow.UpdateHandlerOptions{})
	if err != nil {
		logger.Error("Failed to set cancel update handler", "error", err)
	}

	logger.Info("Waiting for confirmation", "requestID", input.RequestID)
	// Wait up to 15 mins for confirmation
	ok, _ := workflow.AwaitWithTimeout(ctx, 15*time.Minute, func() bool {
		return confirmationDecision != ""
	})

	if !ok || confirmationDecision == "CANCEL" {
		logger.Info("Change cancelled or timed out", "requestID", input.RequestID, "decision", confirmationDecision)
		reason := "Request withdrawn by user"
		if !ok {
			reason = "Confirmation timeout"
		}
		_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus, activities.UpdateStatusInput{
			RequestID: input.RequestID,
			NewStatus: "WITHDRAWN",
			UpdatedBy: input.InitiatedBy,
			Reason:    &reason,
		}).Get(ctx, nil)
		return nil
	}

	logger.Info("Change confirmed, proceeding with updates", "requestID", input.RequestID)

	// Step 5: Apply name change — create new version history entry.
	// BR-NFS-007: UIDAI name is now authoritative.
	// BR-NFS-009: UpdateNameData activity publishes customer.name.updated event.
	var updateResult activities.UpdateNameDataResult
	if err := workflow.ExecuteActivity(actCtx, act.UpdateNameData,
		activities.UpdateNameDataInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
			UpdatedBy:  input.InitiatedBy,
		},
	).Get(ctx, &updateResult); err != nil {
		return err
	}

	if err := workflow.ExecuteActivity(actCtx, act.UpdateCustomerNameData,
		activities.UpdateNameDataInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
			UpdatedBy:  input.InitiatedBy,
		},
	).Get(ctx, nil); err != nil {
		return err
	}

	// Step 6: Generate acknowledgment receipt (PDF).
	if err := workflow.ExecuteActivity(actCtx, act.GenerateNameAckReceipt,
		activities.GenerateAckReceiptInput{
			RequestID:   input.RequestID,
			RequestType: "NAME_CHANGE",
		},
	).Get(ctx, nil); err != nil {
		logger.Warn("WF-NFS-003: receipt generation failed (non-fatal)", "error", err)
	}

	logger.Info("WF-NFS-003 AadhaarNameChangeWorkflow COMPLETED", "requestID", input.RequestID)

	// Notify Policy Management of completed name change.
	payload := map[string]interface{}{}
	if updateResult.NewSalutation != nil {
		payload["salutation"] = *updateResult.NewSalutation
	}
	if updateResult.NewFirstName != nil {
		payload["first_name"] = *updateResult.NewFirstName
	}
	// A name change replaces the whole name: always send middle_name and
	// last_name, as null when not given, so Policy Management clears the
	// old value instead of keeping it.
	payload["middle_name"] = nameChangePart(updateResult.NewMiddleName)
	payload["last_name"] = nameChangePart(updateResult.NewLastName)

	_ = workflow.ExecuteActivity(
		actCtx,
		"SendNameChangeNotification",
		activities.SendNameChangeNotificationInput{
			RequestID:    input.RequestID,
			CustomerID:   input.CustomerID,
			TicketNumber: input.TicketNumber,
			RequestType:  "SUCCESS",
		},
	).Get(ctx, nil)

	_ = workflow.ExecuteActivity(actCtx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "NAME_CHANGE",
		Outcome:        "APPROVED",
		OutcomePayload: mustMarshalJSON(payload),
	}).Get(ctx, nil)

	return nil
}

// ===========================================================================
// WF-NFS-004: ManualNameChangeWorkflow
// ===========================================================================

// ManualNameChangeWorkflow handles manual name change with CPC approval.
// Triggered by CORE-005 POST /nfs/name-change/initiate when auth_method=MANUAL.
//
// FR-NFS-005: Manual name change.
// BR-NFS-008: At least ONE legal document required (Gazette/Newspaper/Application Form).
// BR-NFS-009: customer.name.updated event published on APPROVE.
// BR-NFS-010: DOB remains immutable throughout.
// BR-NFS-012: State machine — CREATED → PENDING_APPROVAL → IN_PROGRESS → COMPLETED/REJECTED/PENDING_DOCUMENTS.
//
// State machine:
//
//	CREATED → [Signal: documents_submitted] → PENDING_APPROVAL
//	        → AssignToCPC → IN_PROGRESS
//	        → [Signal: approval_decision / SLA timeout]
//	        → APPROVE        → UpdateNameData → COMPLETED
//	        → REJECT         → REJECTED
//	        → SEND_BACK      → PENDING_DOCUMENTS (missing-doc sub-flow)
//	        → SLA breach     → Escalate → continue waiting
//
// ManualNameChangeWorkflow handles manual name change with CPC approval.
// Triggered by CORE-005 POST /nfs/name-change/initiate when auth_method=MANUAL.
//
// FR-NFS-005: Manual name change.
// BR-NFS-008: At least ONE legal document required (Gazette/Newspaper/Application Form).
// BR-NFS-009: customer.name.updated event published on APPROVE.
// BR-NFS-010: DOB remains immutable throughout.
// BR-NFS-012: State machine — CREATED → PENDING_APPROVAL → IN_PROGRESS → COMPLETED/REJECTED/PENDING_DOCUMENTS.
//
// State machine:
//
//	CREATED → [Signal: documents_submitted] → PENDING_APPROVAL
//	        → AssignToCPC → IN_PROGRESS
//	        → [Signal: approval_decision / SLA timeout]
//	        → APPROVE        → UpdateNameData → COMPLETED
//	        → REJECT         → REJECTED
//	        → SEND_BACK      → PENDING_DOCUMENTS → [Signal: documents_submitted] → loop
//	        → SLA breach     → Escalate → continue waiting
//	        → Total deadline → DOCUMENTS_EXPIRED
func ManualNameChangeWorkflow(ctx workflow.Context, input NameChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("WF-NFS-004 ManualNameChangeWorkflow started",
		"requestID", input.RequestID,
		"ticketNumber", input.TicketNumber,
		"slaDays", input.SLADays,
	)

	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: 3,
			InitialInterval: 2 * time.Second,
		},
	})

	// Point 5: mark FAILED on an unhandled activity failure.
	defer func() {
		if err != nil {
			markRequestFailed(ctx, "UpdateNameStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	var act *activities.NameChangeActivities

	// Step 1: Store workflow state for HTTP signaling.
	var storeResult activities.StoreWorkflowStateResult
	if err := workflow.ExecuteActivity(actCtx, act.StoreWorkflowStateForName,
		activities.StoreWorkflowStateInput{RequestID: input.RequestID},
	).Get(ctx, &storeResult); err != nil {
		return err
	}

	// The withdrawal signal can arrive at any stage.
	withdrawCh := workflow.GetSignalChannel(ctx, "withdrawal_requested")

	// deSubmitted is the latest data-entry submission; its MissingDocuments (documents the
	// operator listed as still missing) send the request back before QC.
	var deSubmitted activities.DocumentsSubmittedPayload

	// Step 2: Data-entry stage.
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
		if err := workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
			activities.UpdateStatusInput{
				RequestID:     input.RequestID,
				NewStatus:     "DATA_ENTRY_IN_PROGRESS",
				UpdatedBy:     decidedByOr(input.CreatedBy, input.InitiatedBy),
				KeepUpdatedBy: true, // initiation — do not stamp updated_by
				Channel:       input.Channel,
				OfficeID:      &input.OfficeID,
			},
		).Get(ctx, nil); err != nil {
			return err
		}

		dataEntryCh := workflow.GetSignalChannel(ctx, SignalDataEntrySubmitted)
		docsCh := workflow.GetSignalChannel(ctx, SignalDocumentsSubmitted)
		var dataEntryPayload activities.DocumentsSubmittedPayload
		var withdrawn bool
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(dataEntryCh, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, &dataEntryPayload)
		})
		sel.AddReceive(docsCh, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, &dataEntryPayload)
		})
		sel.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, nil)
			withdrawn = true
		})
		sel.Select(ctx)
		deSubmitted = dataEntryPayload
		if withdrawn {
			logger.Info("WF-NFS-004: withdrawal signal received — exiting", "requestID", input.RequestID)
			return nil
		}
	} else {
		logger.Info("WF-NFS-004: CP channel — documents captured at creation, skipping data-entry", "requestID", input.RequestID)
	}
	if input.SLADays == 0 {
		input.SLADays = 15
	}
	gracePeriod := 7 * 24 * time.Hour

	// awaitDecisionWithSLA waits for a decision signal on ch. At the SLA deadline it
	// escalates once, then keeps waiting until the total deadline (SLA + 7-day grace).
	// Returns true if a value was received into out before the total deadline.
	//
	// NOTE: selector.Select fires for exactly ONE case per call (Temporal guarantee).
	// Do NOT collapse selector2 into selector — the re-wait must reuse the same
	// totalTimer so the deadline is not reset after escalation.
	awaitDecisionWithSLA := func(ch workflow.ReceiveChannel, out interface{}) bool {
		decided := false
		slaTimer := workflow.NewTimer(ctx, time.Duration(input.SLADays)*24*time.Hour)
		totalTimer := workflow.NewTimer(ctx, time.Duration(input.SLADays)*24*time.Hour+gracePeriod)
		selector := workflow.NewSelector(ctx)

		selector.AddFuture(slaTimer, func(f workflow.Future) {
			logger.Warn("WF-NFS-004: SLA deadline reached — escalating",
				"requestID", input.RequestID,
				"slaDays", input.SLADays,
			)
			_ = workflow.ExecuteActivity(actCtx, act.EscalateNameRequest,
				activities.EscalateInput{RequestID: input.RequestID},
			).Get(ctx, nil)
		})
		selector.AddFuture(totalTimer, func(f workflow.Future) {})
		selector.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) {
			c.Receive(ctx, out)
			decided = true
		})
		selector.Select(ctx)

		// Re-wait after SLA escalation — reuse totalTimer so deadline is not reset.
		if !decided {
			selector2 := workflow.NewSelector(ctx)
			selector2.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) {
				c.Receive(ctx, out)
				decided = true
			})
			selector2.AddFuture(totalTimer, func(f workflow.Future) {})
			selector2.Select(ctx)
		}
		return decided
	}

	// awaitResubmitOrWithdraw blocks after a SEND_BACK until the customer re-submits
	// documents (documents_submitted) or withdraws the request. Returns true on
	// withdrawal so the caller can exit the workflow.
	// After a QC SEND_BACK the request returns to the DATA_ENTRY_IN_PROGRESS stage.
	// The operator re-does data entry via PUT .../data-entry (data_entry_submitted);
	// the legacy secure-upload path (documents_submitted) is also accepted so either
	// re-submission channel returns the request to the QC stage.
	awaitResubmitOrWithdraw := func() bool {
		dataEntryResubmitCh := workflow.GetSignalChannel(ctx, SignalDataEntrySubmitted)
		docsResubmitCh := workflow.GetSignalChannel(ctx, SignalDocumentsSubmitted)
		var resubmitPayload activities.DocumentsSubmittedPayload
		withdrawnNow := false
		s := workflow.NewSelector(ctx)
		s.AddReceive(dataEntryResubmitCh, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, &resubmitPayload)
		})
		s.AddReceive(docsResubmitCh, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, &resubmitPayload)
		})
		s.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, nil)
			withdrawnNow = true
		})
		s.Select(ctx)
		deSubmitted = resubmitPayload
		return withdrawnNow
	}

	// toMissingDocsDataEntry moves a request whose missing documents were recorded as
	// received at a post office to the data-entry stage; the scans are uploaded there
	// (data_entry_submitted), then the request goes to QC (migration 053).
	toMissingDocsDataEntry := func() error {
		return workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
			activities.UpdateStatusInput{
				RequestID: input.RequestID,
				NewStatus: "DATA_ENTRY_IN_PROGRESS",
				UpdatedBy: input.InitiatedBy,
				Channel:   input.Channel,
				OfficeID:  &input.OfficeID,
			},
		).Get(ctx, nil)
	}

	// Step 3+: QC review pass, then approver pass. The QC stage re-runs on each QC
	// SEND_BACK + document re-submission; once QC FORWARDs, the approver acts
	// (APPROVE / REJECT only — SEND_BACK is QC-only). A request reaches the approver
	// only via QC.
	// initiationQC: when the data-entry stage is skipped, the first move to
	// PENDING_QC happens straight from CREATED as part of initiation, so it must
	// not stamp service_request.updated_by. Later entries (re-QC) do.
	initiationQC := input.Channel == ChannelCP
	for {
		// nextApprovalBy is the staff user whose action moves the request to
		// PENDING_APPROVAL: the QC reviewer on FORWARD, or the approver who sent it
		// back once the documents arrive. Stamped into service_request.updated_by
		// and audit_log.performed_by — never the customer id.
		var nextApprovalBy string
		// ===== QC PASS (intermediate quality check) =====
	qcStage:
		for {
			if len(deSubmitted.MissingDocuments) > 0 && useDataEntryMissingDocsFlow(ctx) {
				// Documents listed missing at data entry: send the request back for them
				// (PENDING_DOCUMENTS) instead of moving it to QC.
				exit, mdErr := runDataEntryMissingDocs(ctx, &deSubmitted, missingDocsStageInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   input.CustomerID,
					RequestType:  "NAME_CHANGE",
					Channel:      input.Channel,
					OfficeID:     input.OfficeID,
					ReminderDays: input.MissingDocReminderDays,
					ExpiryDays:   input.MissingDocExpiryDays,
				}, withdrawCh, toMissingDocsDataEntry)
				if mdErr != nil {
					return mdErr
				}
				if exit {
					return nil
				}
			}
			// Status → PENDING_QC (from CREATED on first entry, or PENDING_DOCUMENTS
			// after a QC send-back re-submission). No CPC assignment happens here —
			// the request is handed to the approver only on FORWARD. (AssignNameToCPC
			// forces status to IN_PROGRESS, so it must not run during the QC wait, or
			// qc-review — which requires PENDING_QC — would be blocked.)
			keepUpdatedBy := initiationQC
			initiationQC = false
			qcActor := decidedByOr(deSubmitted.SubmittedBy, input.InitiatedBy) // data-entry submitter
			if keepUpdatedBy {
				qcActor = decidedByOr(input.CreatedBy, input.InitiatedBy) // initiation → created_by
			}
			if err := workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
				activities.UpdateStatusInput{
					RequestID:     input.RequestID,
					NewStatus:     "PENDING_QC",
					UpdatedBy:     qcActor,
					KeepUpdatedBy: keepUpdatedBy,
					Channel:       input.Channel,
					OfficeID:      &input.OfficeID,
				},
			).Get(ctx, nil); err != nil {
				return err
			}

			qcCh := workflow.GetSignalChannel(ctx, SignalQCDecision)
			var qcPayload QCDecisionPayload
			if !awaitDecisionWithSLA(qcCh, &qcPayload) {
				logger.Warn("WF-NFS-004: total deadline reached at QC — auto-closing", "requestID", input.RequestID)
				_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
					activities.UpdateStatusInput{
						RequestID: input.RequestID,
						NewStatus: "DOCUMENTS_EXPIRED",
						UpdatedBy: "system",
					},
				).Get(ctx, nil)
				return nil
			}

			switch qcPayload.Decision {
			case QCDecisionForward:
				logger.Info("WF-NFS-004: QC forwarded to approver", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				nextApprovalBy = qcPayload.ReviewedBy
				break qcStage
			case QCDecisionSendBack:
				logger.Info("WF-NFS-004: QC sent back for data-entry corrections", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				if useMissingDocsFlow(ctx) {
					// Missing-documents send-back (migration 053): wait until every
					// requested document is confirmed, then re-enter QC.
					outcome, mdErr := runMissingDocumentsStage(ctx, missingDocsStageInput{
						RequestID:    input.RequestID,
						TicketNumber: input.TicketNumber,
						CustomerID:   input.CustomerID,
						RequestType:  "NAME_CHANGE",
						Channel:      input.Channel,
						OfficeID:     input.OfficeID,
						Stage:        MissingDocsStageQC,
						DocTypes:     qcPayload.MissingDocuments,
						RequestedBy:  qcPayload.ReviewedBy,
						Remarks:      qcPayload.Remarks,
						ReminderDays: input.MissingDocReminderDays,
						ExpiryDays:   input.MissingDocExpiryDays,
					}, withdrawCh)
					if mdErr != nil {
						return mdErr
					}
					switch outcome {
					case MissingDocsReceived:
						continue // CP portal: documents and scans in → re-enter QC (PENDING_QC)
					case MissingDocsReceivedAtPostOffice:
						// Received at a post office: data entry (scans), then QC.
						if err := toMissingDocsDataEntry(); err != nil {
							return err
						}
						if awaitResubmitOrWithdraw() {
							logger.Info("WF-NFS-004: withdrawal during data entry after send-back — exiting", "requestID", input.RequestID)
							return nil
						}
						continue // data entry submitted → re-enter QC (PENDING_QC)
					default:
						logger.Info("WF-NFS-004: request withdrawn while waiting for documents — exiting", "requestID", input.RequestID)
						return nil
					}
				}
				qcRemarks := qcPayload.Remarks

				sendBackStatus := "DATA_ENTRY_IN_PROGRESS"
				if input.Channel == "Portal" || input.Channel == ChannelCP {
					sendBackStatus = "PENDING_DOCUMENTS"
				}

				_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
					activities.UpdateStatusInput{
						RequestID: input.RequestID,
						NewStatus: sendBackStatus,
						UpdatedBy: qcPayload.ReviewedBy,
						Reason:    &qcRemarks,
					},
				).Get(ctx, nil)
				if awaitResubmitOrWithdraw() {
					logger.Info("WF-NFS-004: withdrawal during QC send-back — exiting", "requestID", input.RequestID)
					return nil
				}
				// loop → re-enter QC (PENDING_QC + re-assign).
			default:
				return fmt.Errorf("unknown QC decision: %s", qcPayload.Decision)
			}
		}

		// ===== APPROVER PASS =====
		// QC FORWARD: the request rests in PENDING_APPROVAL and the approver acts on
		// it directly via /approve. There is no assignment / IN_PROGRESS step.
		// The approver may also SEND_BACK for missing documents (migration 053); once
		// the documents are received the request returns here, to the approver.
	approverPass:
		for {
			approvalEntryBy := decidedByOr(nextApprovalBy, input.InitiatedBy)
			nextApprovalBy = ""
			if err := workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
				activities.UpdateStatusInput{
					RequestID: input.RequestID,
					NewStatus: "PENDING_APPROVAL",
					UpdatedBy: approvalEntryBy,
					Channel:   input.Channel,
					OfficeID:  &input.OfficeID,
				},
			).Get(ctx, nil); err != nil {
				return err
			}

			approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
			var approvalPayload ApprovalDecisionPayload
			if !awaitDecisionWithSLA(approvalCh, &approvalPayload) {
				// Total deadline reached — auto-close (DOCUMENTS_EXPIRED as terminal state).
				logger.Warn("WF-NFS-004: total deadline reached — auto-closing", "requestID", input.RequestID)
				_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
					activities.UpdateStatusInput{
						RequestID: input.RequestID,
						NewStatus: "DOCUMENTS_EXPIRED",
						UpdatedBy: "system",
					},
				).Get(ctx, nil)
				return nil
			}

			// Step 5: Process approval decision (BR-NFS-012).
			switch approvalPayload.Decision {
			case "APPROVE":
				logger.Info("WF-NFS-004: CPC approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				// BR-NFS-009: UpdateNameData → publishes customer.name.updated event.
				// BR-NFS-010: DOB is never modified.
				var updateResult activities.UpdateNameDataResult
				if err := workflow.ExecuteActivity(actCtx, act.UpdateNameData,
					activities.UpdateNameDataInput{
						RequestID:  input.RequestID,
						CustomerID: input.CustomerID,
						UpdatedBy:  approvalPayload.ApprovedBy,
					},
				).Get(ctx, &updateResult); err != nil {
					return err
				}

				if err := workflow.ExecuteActivity(actCtx, act.UpdateDocumentUpload,
					activities.UpdateStatusInput{
						RequestID: input.RequestID,
						NewStatus: "VERIFIED",
						UpdatedBy: approvalPayload.ApprovedBy,
					},
				).Get(ctx, nil); err != nil {
					return err
				}

				if err := workflow.ExecuteActivity(actCtx, act.UpdateCustomerNameData,
					activities.UpdateNameDataInput{
						RequestID:  input.RequestID,
						CustomerID: input.CustomerID,
						UpdatedBy:  input.InitiatedBy,
					},
				).Get(ctx, nil); err != nil {
					return err
				}
				// Generate receipt.
				_ = workflow.ExecuteActivity(actCtx, act.GenerateNameAckReceipt,
					activities.GenerateAckReceiptInput{
						RequestID:   input.RequestID,
						RequestType: "NAME_CHANGE",
					},
				).Get(ctx, nil)
				// Notify Policy Management of completed name change.
				payload := map[string]interface{}{}
				if updateResult.NewSalutation != nil {
					payload["salutation"] = *updateResult.NewSalutation
				}
				if updateResult.NewFirstName != nil {
					payload["first_name"] = *updateResult.NewFirstName
				}
				// A name change replaces the whole name: always send middle_name and
				// last_name, as null when not given, so Policy Management clears the
				// old value instead of keeping it.
				payload["middle_name"] = nameChangePart(updateResult.NewMiddleName)
				payload["last_name"] = nameChangePart(updateResult.NewLastName)

				_ = workflow.ExecuteActivity(actCtx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:      input.RequestID,
					CustomerID:     input.CustomerID,
					RequestType:    "NAME_CHANGE",
					Outcome:        "APPROVED",
					OutcomePayload: mustMarshalJSON(payload),
				}).Get(ctx, nil)

				_ = workflow.ExecuteActivity(
					actCtx,
					"SendNameChangeNotification",
					activities.SendNameChangeNotificationInput{
						RequestID:    input.RequestID,
						CustomerID:   input.CustomerID,
						TicketNumber: input.TicketNumber,
						RequestType:  "SUCCESS",
					},
				).Get(ctx, nil)

				// Terminal — exit loop.
				logger.Info("WF-NFS-004 ManualNameChangeWorkflow COMPLETED", "requestID", input.RequestID)
				return nil

			case "REJECT":
				// BR-NFS-012: IN_PROGRESS → REJECTED (terminal).
				// BR-NFS-016: audit log created.
				logger.Info("WF-NFS-004: CPC rejected", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				if approvalPayload.RejectionReason == nil || *approvalPayload.RejectionReason == "" {
					return fmt.Errorf("rejection reason is required for REJECT decision")
				}
				rejReason := *approvalPayload.RejectionReason
				_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
					activities.UpdateStatusInput{
						RequestID: input.RequestID,
						NewStatus: "REJECTED",
						UpdatedBy: approvalPayload.ApprovedBy,
						Reason:    &rejReason,
					},
				).Get(ctx, nil)

				if err := workflow.ExecuteActivity(actCtx, act.UpdateDocumentUpload,
					activities.UpdateStatusInput{
						RequestID: input.RequestID,
						NewStatus: "REJECTED",
						UpdatedBy: approvalPayload.ApprovedBy,
						Reason:    &rejReason,
					},
				).Get(ctx, nil); err != nil {
					return err
				}

				_ = workflow.ExecuteActivity(
					actCtx,
					"SendNameChangeNotification",
					activities.SendNameChangeNotificationInput{
						RequestID:    input.RequestID,
						CustomerID:   input.CustomerID,
						TicketNumber: input.TicketNumber,
						RequestType:  "REJECTED",
					},
				).Get(ctx, nil)

				// Notify Policy Management of rejected name change.
				_ = workflow.ExecuteActivity(actCtx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:   input.RequestID,
					CustomerID:  input.CustomerID,
					RequestType: "NAME_CHANGE",
					Outcome:     "REJECTED",
					// Reason only: blank name fields here would read as values to apply.
					OutcomePayload: mustMarshalJSON(map[string]interface{}{
						"reason": rejReason,
					}),
				}).Get(ctx, nil)

				// Terminal — exit loop.
				return nil

			case "SEND_BACK":
				// Approver send-back for missing documents (migration 053). Once every
				// document is confirmed the request returns to the approver.
				if !useApproverMissingDocsFlow(ctx) {
					// Reached only when replaying a history in which the old code
					// rejected an approver SEND_BACK; keep that result for determinism.
					return fmt.Errorf("unsupported approver decision %q (approver may only APPROVE or REJECT)", approvalPayload.Decision)
				}
				logger.Info("WF-NFS-004: approver sent back for missing documents", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				outcome, mdErr := runMissingDocumentsStage(ctx, missingDocsStageInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   input.CustomerID,
					RequestType:  "NAME_CHANGE",
					Channel:      input.Channel,
					OfficeID:     input.OfficeID,
					Stage:        MissingDocsStageApprover,
					DocTypes:     approvalPayload.MissingDocuments,
					RequestedBy:  approvalPayload.ApprovedBy,
					Remarks:      approvalPayload.Reason,
					ReminderDays: input.MissingDocReminderDays,
					ExpiryDays:   input.MissingDocExpiryDays,
				}, withdrawCh)
				if mdErr != nil {
					return mdErr
				}
				switch outcome {
				case MissingDocsReceived:
					// The approver who asked for the documents is the actor of the move back.
					nextApprovalBy = approvalPayload.ApprovedBy
					continue approverPass // CP portal: documents and scans in → back to PENDING_APPROVAL
				case MissingDocsReceivedAtPostOffice:
					// Received at a post office: data entry (scans), then QC, then the
					// approver again — data entry is always quality-checked.
					if err := toMissingDocsDataEntry(); err != nil {
						return err
					}
					if awaitResubmitOrWithdraw() {
						logger.Info("WF-NFS-004: withdrawal during data entry after send-back — exiting", "requestID", input.RequestID)
						return nil
					}
					break approverPass // data entry submitted → QC (PENDING_QC)
				default:
					logger.Info("WF-NFS-004: request withdrawn while waiting for documents — exiting", "requestID", input.RequestID)
					return nil
				}

			default:
				// The approver may APPROVE, REJECT or SEND_BACK (missing documents).
				return fmt.Errorf("unsupported approver decision %q (approver may only APPROVE, REJECT or SEND_BACK)", approvalPayload.Decision)
			}
		}
	}
}

// func ManualNameChangeWorkflow(ctx workflow.Context, input NameChangeWorkflowInput) error {
// 	logger := workflow.GetLogger(ctx)
// 	logger.Info("WF-NFS-004 ManualNameChangeWorkflow started",
// 		"requestID", input.RequestID,
// 		"ticketNumber", input.TicketNumber,
// 		"slaDays", input.SLADays,
// 	)

// 	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
// 		StartToCloseTimeout: 30 * time.Second,
// 		RetryPolicy: &temporal.RetryPolicy{
// 			MaximumAttempts: 3,
// 			InitialInterval: 2 * time.Second,
// 		},
// 	})

// 	var act *activities.NameChangeActivities

// 	// Step 1: Store workflow state for HTTP signaling.
// 	var storeResult activities.StoreWorkflowStateResult
// 	if err := workflow.ExecuteActivity(actCtx, act.StoreWorkflowStateForName,
// 		activities.StoreWorkflowStateInput{RequestID: input.RequestID},
// 	).Get(ctx, &storeResult); err != nil {
// 		return err
// 	}

// 	// Step 2: Wait for documents_submitted signal from CORE-007.
// 	// This allows the customer to upload documents before CPC assignment.
// 	docsCh := workflow.GetSignalChannel(ctx, SignalDocumentsSubmitted)
// 	var docsPayload activities.DocumentsSubmittedPayload
// 	docsCh.Receive(ctx, &docsPayload)

// 	// Step 3: Assign to CPC pool (BR-NFS-002: assignment based on office).
// 	// BATCH (TX): AssignNameToCPC — 3-op TX batch.
// 	var assignResult activities.AssignToCPCResult
// 	if err := workflow.ExecuteActivity(actCtx, act.AssignNameToCPC,
// 		activities.AssignToCPCInput{
// 			RequestID:  input.RequestID,
// 			OfficeCode: &input.OfficeCode,
// 		},
// 	).Get(ctx, &assignResult); err != nil {
// 		return err
// 	}

// 	// Step 4: Wait for CPC approval_decision signal with SLA deadline + 7-day grace.
// 	if input.SLADays == 0 {
// 		input.SLADays = 15
// 	}
// 	slaDeadline := workflow.Now(ctx).AddDate(0, 0, input.SLADays)
// 	gracePeriod := 7 * 24 * time.Hour
// 	totalWait := slaDeadline.Sub(workflow.Now(ctx)) + gracePeriod

// 	approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
// 	var approvalPayload ApprovalDecisionPayload

// 	slaTimer := workflow.NewTimer(ctx, time.Duration(input.SLADays)*24*time.Hour)
// 	totalTimer := workflow.NewTimer(ctx, totalWait)
// 	selector := workflow.NewSelector(ctx)
// 	approved := false

// 	// SLA breach alert (non-terminal — keep waiting with escalation).
// 	selector.AddFuture(slaTimer, func(f workflow.Future) {
// 		logger.Warn("WF-NFS-004: SLA deadline reached — escalating",
// 			"requestID", input.RequestID,
// 			"slaDays", input.SLADays,
// 		)
// 		_ = workflow.ExecuteActivity(actCtx, act.EscalateNameRequest,
// 			activities.EscalateInput{RequestID: input.RequestID},
// 		).Get(ctx, nil)
// 	})

// 	// Total deadline (SLA + 7-day grace) — auto-close.
// 	selector.AddFuture(totalTimer, func(f workflow.Future) {})

// 	// Approval decision signal.
// 	selector.AddReceive(approvalCh, func(c workflow.ReceiveChannel, more bool) {
// 		c.Receive(ctx, &approvalPayload)
// 		approved = true
// 	})

// 	selector.Select(ctx)

// 	// If SLA breach was selected first (not approval), continue waiting for approval or total deadline.
// 	if !approved && workflow.Now(ctx).Before(slaDeadline.Add(gracePeriod)) {
// 		// Re-wait for approval signal after escalation.
// 		selector2 := workflow.NewSelector(ctx)
// 		selector2.AddReceive(approvalCh, func(c workflow.ReceiveChannel, more bool) {
// 			c.Receive(ctx, &approvalPayload)
// 			approved = true
// 		})
// 		// NOTE: selector.Select fires for exactly ONE ready case per call (Temporal guarantee).
// 		// Case 1: approvalCh fires → approved=true → skip re-wait, process decision.
// 		// Case 2: slaTimer fires → escalate → re-wait via selector2 for approvalCh or totalTimer.
// 		// Case 3: totalTimer fires → auto-close. slaTimer escalation is skipped in this case
// 		//         which is acceptable — if total deadline is reached, escalation is moot.
// 		// Do NOT collapse selector2 into selector1 — re-wait must use the same totalTimer
// 		// future so the deadline is not reset after escalation.
// 		selector2.AddFuture(totalTimer, func(f workflow.Future) {})
// 		selector2.Select(ctx)
// 	}

// 	if !approved {
// 		// Total deadline reached — auto-close (DOCUMENTS_EXPIRED as terminal state).
// 		logger.Warn("WF-NFS-004: total deadline reached — auto-closing", "requestID", input.RequestID)
// 		_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
// 			activities.UpdateStatusInput{
// 				RequestID: input.RequestID,
// 				NewStatus: "DOCUMENTS_EXPIRED",
// 				UpdatedBy: "system",
// 			},
// 		).Get(ctx, nil)
// 		return nil
// 	}

// 	// Step 5: Process approval decision (BR-NFS-012).
// 	switch approvalPayload.Decision {
// 	case "APPROVE":
// 		logger.Info("WF-NFS-004: CPC approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
// 		// BR-NFS-009: UpdateNameData → publishes customer.name.updated event.
// 		// BR-NFS-010: DOB is never modified.
// 		if err := workflow.ExecuteActivity(actCtx, act.UpdateNameData,
// 			activities.UpdateAddressDataInput{
// 				RequestID: input.RequestID,
// 				UpdatedBy: approvalPayload.ApprovedBy,
// 			},
// 		).Get(ctx, nil); err != nil {
// 			return err
// 		}
// 		// Generate receipt.
// 		_ = workflow.ExecuteActivity(actCtx, act.GenerateNameAckReceipt,
// 			activities.GenerateAckReceiptInput{
// 				RequestID:   input.RequestID,
// 				RequestType: "NAME_CHANGE",
// 			},
// 		).Get(ctx, nil)

// 	case "REJECT":
// 		// BR-NFS-012: IN_PROGRESS → REJECTED (terminal).
// 		// BR-NFS-016: audit log created.
// 		logger.Info("WF-NFS-004: CPC rejected", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
// 		rejReason := ""
// 		if approvalPayload.RejectionReason != nil {
// 			rejReason = *approvalPayload.RejectionReason
// 		}
// 		_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
// 			activities.UpdateStatusInput{
// 				RequestID: input.RequestID,
// 				NewStatus: "REJECTED",
// 				UpdatedBy: approvalPayload.ApprovedBy,
// 				Reason:    &rejReason,
// 			},
// 		).Get(ctx, nil)

// 	case "SEND_BACK":
// 		// BR-NFS-012: IN_PROGRESS → PENDING_DOCUMENTS.
// 		// BR-NFS-014: missing doc link generated, 7-day expiry.
// 		logger.Info("WF-NFS-004: CPC sent back for documents", "requestID", input.RequestID)
// 		_ = workflow.ExecuteActivity(actCtx, act.UpdateNameStatus,
// 			activities.UpdateStatusInput{
// 				RequestID: input.RequestID,
// 				NewStatus: "PENDING_DOCUMENTS",
// 				UpdatedBy: approvalPayload.ApprovedBy,
// 			},
// 		).Get(ctx, nil)
// 	}

// 	logger.Info("WF-NFS-004 ManualNameChangeWorkflow completed", "requestID", input.RequestID, "decision", approvalPayload.Decision)
// 	return nil
// }

// ===========================================================================
// WF-NFS-005: WithdrawalWorkflow
// ===========================================================================

// WithdrawalWorkflow handles customer-initiated withdrawal of NFS requests.
// Triggered by CORE-009 POST /nfs/requests/:request_id/withdraw.
//
// FR-NFS-007: Withdrawal support.
// BR-NFS-013: Only allowed for CREATED / PENDING_DOCUMENTS / PENDING_APPROVAL.
//
//	NOT allowed for IN_PROGRESS, COMPLETED, REJECTED, WITHDRAWN, DOCUMENTS_EXPIRED.
//
// BR-NFS-013: If partial_processing_flag=TRUE → manual CPC approval required.
// BR-NFS-016: Audit log created (action_type=WITHDRAWN).
//
// State machine:
//
//	partial_processing_flag=FALSE → auto-WITHDRAWN (no human approval)
//	partial_processing_flag=TRUE  → PENDING_WITHDRAWAL_APPROVAL
//	                              → [Signal: withdrawal_decision]
//	                              → APPROVED → WITHDRAWN
//	                              → REJECTED → back to original status
func WithdrawalWorkflow(ctx workflow.Context, input WithdrawalWorkflowInput) error {
	logger := workflow.GetLogger(ctx)
	logger.Info("WF-NFS-005 WithdrawalWorkflow started",
		"requestID", input.RequestID,
		"partialProcessing", input.PartialProcessingFlag,
	)

	actCtx := workflow.WithActivityOptions(ctx, withdrawalActivityOpts)

	// Step 1: Check withdrawal eligibility (BR-NFS-013).
	var eligResult activities.CheckWithdrawalEligibilityResult
	if err := workflow.ExecuteActivity(actCtx, "CheckWithdrawalEligibility",
		activities.CheckWithdrawalEligibilityInput{
			RequestID: input.RequestID,
		},
	).Get(ctx, &eligResult); err != nil {
		return err
	}
	if !eligResult.Eligible {
		logger.Error("WF-NFS-005: withdrawal not eligible",
			"requestID", input.RequestID,
			"reason", eligResult.Reason,
		)
		return temporal.NewApplicationError(eligResult.Reason, "ERR-NFS-SR-002")
	}

	var currentStep = "INIT"
	_ = workflow.SetQueryHandler(ctx, "get_withdrawal_step", func() (string, error) {
		return currentStep, nil
	})

	// Step 2: 2FA Verification before proceeding with withdrawal
	logger.Info("WF-NFS-005: Initiating 2FA verification")
	
	if input.AuthMethod == "AADHAAR" {
		logger.Info("WF-NFS-005: Using Aadhaar + Email Sequential 2FA")
		
		// 1. Request Aadhaar OTP
		var otpResult activities.AadhaarOTPRequestResult
		if err := workflow.ExecuteActivity(actCtx, "RequestAadhaarOTP", activities.AadhaarOTPRequestInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
			Channel:    "MOBILE",
		}).Get(ctx, &otpResult); err != nil {
			return fmt.Errorf("RequestAadhaarOTP: %w", err)
		}
		
		// 2. Wait and verify Aadhaar OTP (using the shared helper from address_change_workflow)
		verifyOTP := func(uctx workflow.Context, p OTPSignalPayload) error {
			var verifyResult activities.AadhaarOTPVerifyResult
			vctx := workflow.WithActivityOptions(uctx, otpVerifyAttemptOpts)
			if err := workflow.ExecuteActivity(vctx, "VerifyAadhaarOTP", activities.AadhaarOTPVerifyInput{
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
		
		switch waitAndVerifyAadhaarOTPWithResend(ctx, &otpResult, "RequestAadhaarOTP", activities.AadhaarOTPRequestInput{
			RequestID:  input.RequestID,
			CustomerID: input.CustomerID,
			Channel:    "MOBILE",
		}, verifyOTP) {
		case otpLoopExpired:
			return temporal.NewApplicationError("Aadhaar OTP window expired", "ERR-NFS-2FA-FAILED")
		case otpLoopRejected:
			return temporal.NewApplicationError("Aadhaar OTP verification failed", "ERR-NFS-2FA-FAILED")
		}
		
		// 3. Aadhaar verified, now request Email OTP (Internal)
		currentStep = "WAITING_EMAIL_OTP"
		confirmed, err := WaitFor2FAConfirmation(ctx, TFAConfig{
			RequestID:        input.RequestID,
			TicketNumber:     input.TicketNumber,
			CustomerID:       input.CustomerID,
			Mode:             TFAModeSingle,
			PrimaryChannel:   activities.DeliveryChannelEmail,
		})
		
		if err != nil || !confirmed {
			logger.Info("WF-NFS-005: Email 2FA verification failed or cancelled", "requestID", input.RequestID)
			return temporal.NewApplicationError("Email 2FA verification failed or cancelled", "ERR-NFS-2FA-FAILED")
		}
		
	} else {
		// Scenario B: Internal Mobile OTP -> Internal Email OTP sequentially
		logger.Info("WF-NFS-005: Using Sequential Internal 2FA (Mobile then Email)")
		
		// 1. Send & Verify Mobile OTP
		currentStep = "WAITING_MOBILE_OTP"
		mobileConfirmed, err := WaitFor2FAConfirmation(ctx, TFAConfig{
			RequestID:        input.RequestID,
			TicketNumber:     input.TicketNumber,
			CustomerID:       input.CustomerID,
			Mode:             TFAModeSingle, 
			PrimaryChannel:   activities.DeliveryChannelMobile,
		})
		
		if err != nil || !mobileConfirmed {
			logger.Info("WF-NFS-005: Mobile 2FA verification failed or cancelled", "requestID", input.RequestID)
			return temporal.NewApplicationError("Mobile 2FA verification failed or cancelled", "ERR-NFS-2FA-FAILED")
		}

		// 2. Send & Verify Email OTP
		currentStep = "WAITING_EMAIL_OTP"
		emailConfirmed, err := WaitFor2FAConfirmation(ctx, TFAConfig{
			RequestID:        input.RequestID,
			TicketNumber:     input.TicketNumber,
			CustomerID:       input.CustomerID,
			Mode:             TFAModeSingle, 
			PrimaryChannel:   activities.DeliveryChannelEmail,
		})
		
		if err != nil || !emailConfirmed {
			logger.Info("WF-NFS-005: Email 2FA verification failed or cancelled", "requestID", input.RequestID)
			return temporal.NewApplicationError("Email 2FA verification failed or cancelled", "ERR-NFS-2FA-FAILED")
		}
	}

	currentStep = "WAITING_APPROVAL"

	if !input.PartialProcessingFlag {
		// Auto-approved withdrawal (BR-NFS-013: no partial processing).
		if err := workflow.ExecuteActivity(actCtx, "ProcessWithdrawal",
			activities.ProcessWithdrawalInput{
				RequestID:        input.RequestID,
				WithdrawalType:   "AUTO",
				WithdrawalReason: input.WithdrawalReason,
				RequestedBy:      input.RequestedBy,
			},
		).Get(ctx, nil); err != nil {
			return err
		}
		logger.Info("WF-NFS-005: auto-withdrawal completed", "requestID", input.RequestID)

		// Signal parent workflow to exit.
		var parentWfID string
		switch eligResult.RequestType {
		case "ADDRESS_CHANGE":
			parentWfID = fmt.Sprintf("nfs-address-%s-%s", eligResult.AuthMethod, input.RequestID)
		case "NAME_CHANGE":
			parentWfID = fmt.Sprintf("nfs-name-%s-%s", eligResult.AuthMethod, input.RequestID)
		case "MOBILE_CHANGE":
			parentWfID = fmt.Sprintf("nfs-mobile-%s", input.RequestID)
		case "EMAIL_CHANGE":
			parentWfID = fmt.Sprintf("nfs-email-%s", input.RequestID)
		}

		if parentWfID != "" {
			if err := workflow.SignalExternalWorkflow(ctx, parentWfID, "", "withdrawal_requested",
				WithdrawalSignalPayload{UpdatedBy: input.RequestedBy}).Get(ctx, nil); err != nil {
				logger.Warn("WF-NFS-005: could not signal parent workflow", "parentWfID", parentWfID, "error", err)
			}
		}
		return nil
	}

	// Manual CPC approval path (partial_processing_flag=TRUE).
	// Move to PENDING_WITHDRAWAL_APPROVAL — signal: withdrawal_decision.
	if err := workflow.ExecuteActivity(actCtx, "WithdrawalUpdateStatus",
		activities.UpdateStatusInput{
			RequestID: input.RequestID,
			NewStatus: "PENDING_WITHDRAWAL_APPROVAL",
			UpdatedBy: input.RequestedBy,
		},
	).Get(ctx, nil); err != nil {
		return err
	}

	// Wait for CPC withdrawal decision signal (30-day max).
	withdrawalCh := workflow.GetSignalChannel(ctx, SignalWithdrawalDecision)
	var withdrawPayload ApprovalDecisionPayload
	timer := workflow.NewTimer(ctx, 30*24*time.Hour)
	selector := workflow.NewSelector(ctx)
	decided := false

	selector.AddReceive(withdrawalCh, func(c workflow.ReceiveChannel, more bool) {
		c.Receive(ctx, &withdrawPayload)
		decided = true
	})
	selector.AddFuture(timer, func(f workflow.Future) {})
	selector.Select(ctx)

	if !decided {
		logger.Warn("WF-NFS-005: withdrawal decision timeout — auto-rejecting", "requestID", input.RequestID)
		return nil
	}

	if withdrawPayload.Decision == "APPROVE" {
		if err := workflow.ExecuteActivity(actCtx, "ProcessWithdrawal",
			activities.ProcessWithdrawalInput{
				RequestID:        input.RequestID,
				WithdrawalType:   "MANUAL",
				WithdrawalReason: input.WithdrawalReason,
				RequestedBy:      input.RequestedBy,
				ApprovedBy:       parseStringToInt64Ptr(withdrawPayload.ApprovedBy),
			},
		).Get(ctx, nil); err != nil {
			return err
		}

		_ = workflow.ExecuteActivity(
			actCtx,
			"SendWithdrawalNotification",
			activities.SendWithdrawalNotificationInput{
				CustomerID:   input.CustomerID,
				RequestType:  eligResult.RequestType,
				TicketNumber: input.TicketNumber,
			},
		).Get(ctx, nil)

		logger.Info("WF-NFS-005: manual withdrawal approved", "requestID", input.RequestID)
	} else {
		logger.Info("WF-NFS-005: withdrawal rejected by CPC", "requestID", input.RequestID)
	}

	return nil
}

// parseStringToInt64Ptr parses a string to *int64, returns nil if empty or parsing fails
func parseStringToInt64Ptr(s string) *int64 {
	if s == "" {
		return nil
	}
	val, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &val
}

// mustMarshalJSON marshals v to JSON, returning nil on error.
func mustMarshalJSON(v interface{}) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// nameChangePart returns the trimmed name part, or nil (JSON null) when it is
// absent or blank, for the customer-nfr-completed NAME_CHANGE payload.
func nameChangePart(v *string) interface{} {
	if v == nil {
		return nil
	}
	t := strings.TrimSpace(*v)
	if t == "" {
		return nil
	}
	return t
}
