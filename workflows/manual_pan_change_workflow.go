// Package workflows — manual PAN change (indexing → data entry → QC → approval).
//
// ManualPANChangeWorkflow drives the operator-assisted PAN change journey
// (request_type PAN_CHANGE, migration 063). It follows the manual name change
// (WF-NFS-004) / bank detail stage machine:
//
//	CREATED  (indexing == request creation)
//	  -> DATA_ENTRY_IN_PROGRESS   (await data_entry_submitted; skipped for CP)
//	  -> PENDING_QC               (await qc_decision: FORWARD | SEND_BACK)
//	  -> PENDING_APPROVAL         (await approval_decision: APPROVE | REJECT | SEND_BACK)
//	  -> COMPLETED                (ApplyPANChange: customer_identity.pan_*)
//
// Channel routing:
//   - CP     : documents are uploaded at indexing; the data-entry stage is
//     skipped and the request goes straight to QC.
//   - IMS / IMSCPC / others : documents are uploaded at the data-entry stage.
//
// Send-back (missing documents, migration 053) is available at every stage:
//   - data entry lists missing documents → PENDING_DOCUMENTS before QC;
//   - QC SEND_BACK → PENDING_DOCUMENTS → (CP portal) back to QC, or (post office)
//     data entry → QC;
//   - approver SEND_BACK → PENDING_DOCUMENTS → (CP portal) back to the approver,
//     or (post office) data entry → QC → approver.
//
// A reminder goes out after the reminder days and the request is withdrawn
// automatically after the expiry days if the documents never arrive.
//
// PAN validation (Income Tax / NSDL) is a later stage; when it is added it
// belongs between data entry and QC (see the PAN validation hook in the QC pass).
package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// ManualPANChangeWorkflowIDPrefix prefixes the workflow ID of a manual PAN
// change. The HTTP layer signals the workflow through
// service_request.workflow_id (StoreWorkflowState), so the prefix only matters
// when starting it.
const ManualPANChangeWorkflowIDPrefix = "nfs-pan-manual-"

// panStatusActivity is the registered status-update activity of the journey.
const panStatusActivity = "PANUpdateStatus"

// panNotifyPMChangeID gates the Policy Management notification added after the
// first release, so PAN change histories recorded before it replay unchanged.
const panNotifyPMChangeID = "pan-change-notify-pm-v1"

// notifyPMOfPANChange signals Policy Management (request_type PAN_CHANGE) at a
// terminal approval decision. Best-effort: the PAN change is already final in
// customer_core, so a delivery failure is recorded in the activity, not raised.
func notifyPMOfPANChange(ctx workflow.Context, input PANChangeWorkflowInput, outcome, reason string) {
	if workflow.GetVersion(ctx, panNotifyPMChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	_ = workflow.ExecuteActivity(ctx, "PANNotifyPolicyManagement", activities.PANNotifyPMInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Outcome:    outcome,
		Reason:     reason,
	}).Get(ctx, nil)
}

// decisionWait is how a wait for a QC / approval decision ended.
type decisionWait int

const (
	decisionReceived  decisionWait = iota // the decision signal arrived
	decisionTimedOut                      // SLA + grace period passed with no decision
	decisionWithdrawn                     // the request was withdrawn meanwhile
)

// PANChangeWorkflowInput is the input of ManualPANChangeWorkflow.
type PANChangeWorkflowInput struct {
	// CreatedBy is service_request.created_by (IMS user for channel=IMS, else the
	// customer id); recorded as the actor of the initiation-time transitions.
	CreatedBy string `json:"created_by,omitempty"`

	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	CustomerID   int64   `json:"customer_id"`
	PolicyNumber *string `json:"policy_number,omitempty"`
	Channel      string  `json:"channel"`
	OfficeID     int64   `json:"office_id,omitempty"`
	InitiatedBy  string  `json:"initiated_by"`
	SLADays      int     `json:"sla_days"`
	// Missing-documents send-back (migration 053); 0 = defaults (3 / 7 days).
	MissingDocReminderDays int `json:"missing_doc_reminder_days,omitempty"`
	MissingDocExpiryDays   int `json:"missing_doc_expiry_days,omitempty"`
}

// ManualPANChangeWorkflow implements the indexing → data entry → QC → approval
// journey for a PAN change.
func ManualPANChangeWorkflow(ctx workflow.Context, input PANChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("ManualPANChangeWorkflow start", "requestID", input.RequestID, "channel", input.Channel)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	// Mark FAILED on an unhandled failure before reaching a terminal state.
	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, panStatusActivity, input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Step 1: persist workflow state so the HTTP handlers can signal the workflow.
	if err = storeManualWorkflowState(ctx, input.RequestID); err != nil {
		return err
	}

	// The withdrawal signal can arrive at any stage.
	withdrawCh := workflow.GetSignalChannel(ctx, "withdrawal_requested")

	// deSubmitted is the latest data-entry submission; its MissingDocuments (documents
	// the operator listed as still missing) send the request back before QC.
	var deSubmitted activities.DocumentsSubmittedPayload

	// Step 2: data-entry stage (skipped for CP — documents captured at indexing).
	if input.Channel != ChannelCP {
		if err := workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
			RequestID:     input.RequestID,
			NewStatus:     "DATA_ENTRY_IN_PROGRESS",
			UpdatedBy:     decidedByOr(input.CreatedBy, input.InitiatedBy),
			KeepUpdatedBy: true, // initiation — do not stamp updated_by
			Channel:       input.Channel,
			OfficeID:      &input.OfficeID,
		}).Get(ctx, nil); err != nil {
			return fmt.Errorf("UpdateStatus DATA_ENTRY_IN_PROGRESS: %w", err)
		}

		if awaitDataEntrySubmission(ctx, &deSubmitted, withdrawCh) {
			logger.Info("ManualPANChangeWorkflow: withdrawal signal received during data entry — exiting", "requestID", input.RequestID)
			return nil
		}
	} else {
		logger.Info("ManualPANChangeWorkflow: CP channel — documents captured at indexing, skipping data entry", "requestID", input.RequestID)
	}

	slaDays := input.SLADays
	if slaDays == 0 {
		slaDays = 15
	}

	// awaitDecisionWithSLA waits for a decision signal, escalating once at the SLA
	// deadline then allowing a 7-day grace window. A withdrawal (allowed in
	// PENDING_QC / PENDING_APPROVAL) ends the wait too, so the workflow does not
	// later overwrite WITHDRAWN with an SLA rejection.
	awaitDecisionWithSLA := func(ch workflow.ReceiveChannel, out interface{}) decisionWait {
		gotDecision := false
		withdrawn := false
		slaBreached := false
		slaTimer := workflow.NewTimer(ctx, time.Duration(slaDays)*24*time.Hour)
		s := workflow.NewSelector(ctx)
		s.AddFuture(slaTimer, func(f workflow.Future) { slaBreached = true })
		s.AddReceive(ch, func(c workflow.ReceiveChannel, more bool) { c.Receive(ctx, out); gotDecision = true })
		s.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, more bool) { c.Receive(ctx, nil); withdrawn = true })
		s.Select(ctx)
		if withdrawn {
			return decisionWithdrawn
		}

		if slaBreached && !gotDecision {
			logger.Warn("ManualPANChangeWorkflow: SLA breached", "requestID", input.RequestID)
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
			s2.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, more bool) { c.Receive(ctx, nil); withdrawn = true })
			s2.Select(ctx)
		}
		switch {
		case withdrawn:
			return decisionWithdrawn
		case gotDecision:
			return decisionReceived
		default:
			return decisionTimedOut
		}
	}

	// awaitResubmitOrWithdraw waits for the data-entry re-submission after a
	// post-office receipt of missing documents, or a withdrawal (returns true).
	awaitResubmitOrWithdraw := func() bool {
		return awaitDataEntrySubmission(ctx, &deSubmitted, withdrawCh)
	}

	// toMissingDocsDataEntry moves a request whose missing documents were recorded
	// as received at a post office to the data-entry stage, where their scans are
	// uploaded before QC.
	toMissingDocsDataEntry := func() error {
		return workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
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
			RequestType:  "PAN_CHANGE",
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

	// initiationQC: when the data-entry stage is skipped, the first move to
	// PENDING_QC happens straight from CREATED as part of initiation, so it must
	// not stamp service_request.updated_by. Later entries (re-QC) do.
	initiationQC := input.Channel == ChannelCP
	for {
		// nextApprovalBy is the staff user whose action moves the request to
		// PENDING_APPROVAL: the QC reviewer on FORWARD, or the approver who sent it
		// back once the documents arrive.
		var nextApprovalBy string

		// ===== QC PASS =====
	qcStage:
		for {
			if len(deSubmitted.MissingDocuments) > 0 {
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

			// PAN validation hook (later stage): validate the requested PAN here,
			// before QC sees it, and record the outcome on pan_change_detail.

			keepUpdatedBy := initiationQC
			initiationQC = false
			qcActor := decidedByOr(deSubmitted.SubmittedBy, input.InitiatedBy) // data-entry submitter
			if keepUpdatedBy {
				qcActor = decidedByOr(input.CreatedBy, input.InitiatedBy) // initiation → created_by
			}
			if err := workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
				RequestID:     input.RequestID,
				NewStatus:     "PENDING_QC",
				UpdatedBy:     qcActor,
				KeepUpdatedBy: keepUpdatedBy,
				Channel:       input.Channel,
				OfficeID:      &input.OfficeID,
			}).Get(ctx, nil); err != nil {
				return fmt.Errorf("UpdateStatus PENDING_QC: %w", err)
			}

			qcCh := workflow.GetSignalChannel(ctx, SignalQCDecision)
			var qcPayload QCDecisionPayload
			switch awaitDecisionWithSLA(qcCh, &qcPayload) {
			case decisionWithdrawn:
				logger.Info("ManualPANChangeWorkflow: withdrawn while awaiting QC — exiting", "requestID", input.RequestID)
				completed = true
				return nil
			case decisionTimedOut:
				_ = workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_QC",
					UpdatedBy:  input.InitiatedBy,
					Reason:     strPtr("No QC decision within SLA + grace period"),
					Channel:    input.Channel,
				}).Get(ctx, nil)
				completed = true
				return nil
			case decisionReceived:
			}

			switch qcPayload.Decision {
			case QCDecisionForward:
				logger.Info("ManualPANChangeWorkflow: QC forwarded to approver", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				nextApprovalBy = qcPayload.ReviewedBy
				break qcStage

			case QCDecisionSendBack:
				logger.Info("ManualPANChangeWorkflow: QC sent back for missing documents", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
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

			default:
				return fmt.Errorf("unknown QC decision: %s", qcPayload.Decision)
			}
		}

		// ===== APPROVER PASS =====
		// The approver may also SEND_BACK for missing documents:
		// CP portal → back here; post office → data entry → QC → here.
	approverPass:
		for {
			approvalEntryBy := decidedByOr(nextApprovalBy, input.InitiatedBy)
			nextApprovalBy = ""
			if err := workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
				RequestID: input.RequestID,
				NewStatus: "PENDING_APPROVAL",
				UpdatedBy: approvalEntryBy,
				Channel:   input.Channel,
				OfficeID:  &input.OfficeID,
			}).Get(ctx, nil); err != nil {
				return fmt.Errorf("UpdateStatus PENDING_APPROVAL: %w", err)
			}

			approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
			var approvalPayload ApprovalDecisionPayload
			switch awaitDecisionWithSLA(approvalCh, &approvalPayload) {
			case decisionWithdrawn:
				logger.Info("ManualPANChangeWorkflow: withdrawn while awaiting approval — exiting", "requestID", input.RequestID)
				completed = true
				return nil
			case decisionTimedOut:
				_ = workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  input.InitiatedBy,
					Reason:     strPtr("No approval decision within SLA + grace period"),
					Channel:    input.Channel,
				}).Get(ctx, nil)
				completed = true
				return nil
			case decisionReceived:
			}

			switch approvalPayload.Decision {
			case "APPROVE":
				logger.Info("ManualPANChangeWorkflow: approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				appliedBy := decidedByOr(approvalPayload.ApprovedBy, input.InitiatedBy)

				var applyResult activities.ApplyPANChangeResult
				if err := workflow.ExecuteActivity(ctx, "ApplyPANChange", activities.ApplyPANChangeInput{
					RequestID:  input.RequestID,
					CustomerID: input.CustomerID,
					UpdatedBy:  appliedBy,
					Channel:    input.Channel,
					OfficeID:   &input.OfficeID,
				}).Get(ctx, &applyResult); err != nil {
					return fmt.Errorf("ApplyPANChange: %w", err)
				}

				// Acknowledgement receipt is best-effort.
				_ = workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   input.CustomerID,
					RequestType:  "PAN_CHANGE",
				}).Get(ctx, nil)

				if err := workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "COMPLETED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  appliedBy,
					Channel:    input.Channel,
					OfficeID:   &input.OfficeID,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
				}

				// Policy Management keeps its own copy of the PAN on each policy.
				notifyPMOfPANChange(ctx, input, "APPROVED", "")

				completed = true
				logger.Info("ManualPANChangeWorkflow COMPLETED", "requestID", input.RequestID, "newPAN", applyResult.NewPANMasked)
				return nil

			case "REJECT":
				reason := "Rejected by approver"
				if approvalPayload.RejectionReason != nil && *approvalPayload.RejectionReason != "" {
					reason = *approvalPayload.RejectionReason
				}
				_ = workflow.ExecuteActivity(ctx, panStatusActivity, activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  approvalPayload.ApprovedBy,
					Reason:     &reason,
					Channel:    input.Channel,
				}).Get(ctx, nil)
				notifyPMOfPANChange(ctx, input, "REJECTED", reason)
				completed = true
				logger.Info("ManualPANChangeWorkflow: REJECTED", "requestID", input.RequestID)
				return nil

			case "SEND_BACK":
				logger.Info("ManualPANChangeWorkflow: approver sent back for missing documents", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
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
