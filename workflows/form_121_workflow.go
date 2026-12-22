// Package workflows — Form 121 / UIN declaration journey.
//
// Form121DeclarationWorkflow drives the Form 121 declaration through the
// standard NFS journey, modelled directly on ManualBankDetailChangeWorkflow:
//
//	CREATED
//	  -> DATA_ENTRY_IN_PROGRESS   (skipped for ChannelCP; await data_entry_submitted)
//	  -> PENDING_QC               (await qc_decision: FORWARD | SEND_BACK)
//	  -> PENDING_APPROVAL         (await approval_decision: APPROVE | REJECT)
//	  -> COMPLETED                (IssueUIN → Form121UpdateStatus COMPLETED → notify)
//
// A QC SEND_BACK returns the request to DATA_ENTRY_IN_PROGRESS; it can only
// reach the approver via QC FORWARD.
//
// On APPROVE, IssueUIN runs the §6.4 issuance transaction (see
// activities/form_121_activities.go and repo/postgres/form_121.go). A
// duplicate-CID conflict (customer_id and PAN disagree about which UIN
// applies) comes back as a non-retryable activity error, which this
// workflow does NOT swallow: it propagates, and the deferred
// markRequestFailed moves the request to FAILED with the conflict detail as
// the reason — visible to the customer/CSR via
// GET /nfs/form-121/:request_id. Resolution is the existing CID merge
// journey (/nfs/cid-merge/*), not anything this workflow retries.
package workflows

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// Form121DeclarationWorkflow implements the data-entry → QC → approval → UIN
// issuance journey.
func Form121DeclarationWorkflow(ctx workflow.Context, input Form121WorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("Form121DeclarationWorkflow start", "requestID", input.RequestID, "customerID", input.CustomerID)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	// Mark FAILED on an unhandled failure before reaching a terminal state —
	// this is also the path a duplicate-CID conflict from IssueUIN takes.
	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, "Form121UpdateStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Step 1: persist workflow state so HTTP handlers can signal the workflow.
	wfInfo := workflow.GetInfo(ctx)
	if err := workflow.ExecuteActivity(ctx, "StoreWorkflowState", activities.StoreWorkflowStateInput{
		RequestID:     input.RequestID,
		WorkflowID:    wfInfo.WorkflowExecution.ID,
		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("StoreWorkflowState: %w", err)
	}

	// The withdrawal signal can arrive at any stage.
	withdrawCh := workflow.GetSignalChannel(ctx, "withdrawal_requested")

	// deSubmitted is the latest data-entry submission; its MissingDocuments (documents the
	// operator listed as still missing) send the request back before QC.
	var deSubmitted activities.DocumentsSubmittedPayload

	// Step 2: data-entry stage. CP and AP capture documents at creation and skip
	// straight to QC; every other channel captures them here.
	if input.Channel != ChannelCP && input.Channel != ChannelAP {
		if err := workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
			RequestID:     input.RequestID,
			NewStatus:     "DATA_ENTRY_IN_PROGRESS",
			UpdatedBy:     decidedByOr(input.CreatedBy, input.InitiatedBy),
			KeepUpdatedBy: true, // initiation — do not stamp updated_by
			Channel:       input.Channel,
			OfficeID:      &input.OfficeID,
		}).Get(ctx, nil); err != nil {
			return fmt.Errorf("UpdateStatus DATA_ENTRY_IN_PROGRESS: %w", err)
		}

		dataEntryCh := workflow.GetSignalChannel(ctx, SignalDataEntrySubmitted)
		var dataEntryPayload activities.DocumentsSubmittedPayload
		var withdrawn bool
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(dataEntryCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, &dataEntryPayload) })
		sel.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, nil); withdrawn = true })
		sel.Select(ctx)
		deSubmitted = dataEntryPayload
		if withdrawn {
			logger.Info("Form121DeclarationWorkflow: withdrawal signal received — exiting", "requestID", input.RequestID)
			return nil
		}
	} else {
		logger.Info("Form121DeclarationWorkflow: "+input.Channel+" channel — documents captured at creation, skipping data-entry", "requestID", input.RequestID)
	}

	slaDays := input.SLADays
	if slaDays == 0 {
		slaDays = 15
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
	// re-submits data entry or the request is withdrawn. Returns true on
	// withdrawal.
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
		return workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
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
			RequestType:  "FORM_121_DECLARATION",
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
	initiationQC := input.Channel == ChannelCP || input.Channel == ChannelAP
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
			keepUpdatedBy := initiationQC
			initiationQC = false
			qcActor := decidedByOr(deSubmitted.SubmittedBy, input.InitiatedBy) // data-entry submitter
			if keepUpdatedBy {
				qcActor = decidedByOr(input.CreatedBy, input.InitiatedBy) // initiation → created_by
			}
			if err := workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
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
			if !awaitDecisionWithSLA(qcCh, &qcPayload) {
				_ = workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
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
				logger.Info("Form121DeclarationWorkflow: QC forwarded to approver", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				nextApprovalBy = qcPayload.ReviewedBy
				break qcStage
			case QCDecisionSendBack:
				logger.Info("Form121DeclarationWorkflow: QC sent back for data-entry corrections", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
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
				if input.Channel == "Portal" || input.Channel == ChannelCP || input.Channel == ChannelAP {
					sendBackStatus = "PENDING_DOCUMENTS"
				}

				if err := workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  sendBackStatus,
					FromStatus: "PENDING_QC",
					UpdatedBy:  qcPayload.ReviewedBy,
					Reason:     &qcPayload.Remarks,
					Channel:    input.Channel,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("UpdateStatus %s (QC send-back): %w", sendBackStatus, err)
				}
				if awaitResubmitOrWithdraw() {
					logger.Info("Form121DeclarationWorkflow: withdrawal during QC send-back — exiting", "requestID", input.RequestID)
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
			if err := workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  "PENDING_APPROVAL",
				FromStatus: "PENDING_QC",
				UpdatedBy:  approvalEntryBy,
				Channel:    input.Channel,
				OfficeID:   &input.OfficeID,
			}).Get(ctx, nil); err != nil {
				return fmt.Errorf("UpdateStatus PENDING_APPROVAL: %w", err)
			}

			approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
			var approvalPayload ApprovalDecisionPayload
			if !awaitDecisionWithSLA(approvalCh, &approvalPayload) {
				_ = workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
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
				logger.Info("Form121DeclarationWorkflow: approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)

				// IssueUIN runs the §6.4 transaction. A duplicate-CID conflict comes
				// back as a non-retryable error and is NOT swallowed here — it
				// propagates so the deferred markRequestFailed records it.
				var issueResult activities.IssueUINResult
				if err := workflow.ExecuteActivity(ctx, "IssueUIN", activities.IssueUINInput{
					RequestID: input.RequestID,
				}).Get(ctx, &issueResult); err != nil {
					return fmt.Errorf("IssueUIN: %w", err)
				}

				if err := workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "COMPLETED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  approvalPayload.ApprovedBy,
					Channel:    input.Channel,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
				}
				completed = true

				// Best-effort notification — a failure here must not un-issue the UIN.
				_ = workflow.ExecuteActivity(ctx, "NotifyUINIssued", activities.NotifyUINIssuedInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   issueResult.CustomerID,
					UIN:          issueResult.UIN,
				}).Get(ctx, nil)

				logger.Info("Form121DeclarationWorkflow COMPLETED", "requestID", input.RequestID, "uin", issueResult.UIN, "created", issueResult.Created)
				return nil

			case "REJECT":
				reason := "Rejected by approver"
				if approvalPayload.RejectionReason != nil && *approvalPayload.RejectionReason != "" {
					reason = *approvalPayload.RejectionReason
				}
				_ = workflow.ExecuteActivity(ctx, "Form121UpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  approvalPayload.ApprovedBy,
					Reason:     &reason,
					Channel:    input.Channel,
				}).Get(ctx, nil)
				completed = true
				logger.Info("Form121DeclarationWorkflow: REJECTED", "requestID", input.RequestID)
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
