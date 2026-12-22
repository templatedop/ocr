package workflows

// Missing-documents send-back sub-flow (migration 053), shared by
// ManualNameChangeWorkflow (WF-NFS-004) and ManualAddressChangeWorkflow (WF-NFS-002).
//
//   QC SEND_BACK / approver SEND_BACK (with missing_documents)
//     → MarkDocumentsMissing: status PENDING_DOCUMENTS, document_status DOCUMENTS_MISSING,
//       one PENDING row per document type
//     → SMS + email "documents required" (deadline = send-back + expiry days)
//     → wait for:
//         documents_received  (sent once nothing is pending)
//             at_post_office = false: CP portal upload, scans already in
//                                                        → back to the stage that asked
//             at_post_office = true:  recorded at a post office (documents-received)
//                                                        → DATA_ENTRY_IN_PROGRESS: the scans are
//                                                          uploaded in data entry, then QC
//         withdrawal_requested                           → pending rows cancelled, workflow ends
//         reminder timer (day 3)                         → SMS + email reminder, keep waiting
//         expiry timer   (day 7)                         → AutoWithdrawMissingDocs
//                                                          → WITHDRAWN + SMS + email, workflow ends
//                                                          (not when every document was received
//                                                          and only the scans are still to come)

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
	"customer-service/core/constants"
)

// SignalDocumentsReceived is sent by the documents-received endpoint once every
// requested document has been confirmed.
const SignalDocumentsReceived = "documents_received"

// Version change IDs guarding the new send-back paths, so executions recorded
// before this change replay on the old path. The approver path has its own ID:
// an execution whose QC send-back already ran on the old path still gets the new
// approver send-back.
const (
	missingDocsVersionChangeID         = "missing-docs-send-back-v1"
	missingDocsApproverVersionChangeID = "missing-docs-approver-send-back-v1"
	// missingDocsDataEntryVersionChangeID guards the send-back raised from data
	// entry. It is only consulted when a data-entry signal carries missing documents,
	// which no execution recorded before this change has.
	missingDocsDataEntryVersionChangeID = "missing-docs-data-entry-send-back-v1"
)

// Send-back stages.
const (
	MissingDocsStageDataEntry = "DATA_ENTRY"
	MissingDocsStageQC        = "QC"
	MissingDocsStageApprover  = "APPROVER"
)

// DocumentsReceivedPayload is the payload of the documents_received signal.
// AtPostOffice: the documents were recorded at a post office and their scans are
// still to be uploaded, so the request goes to the data-entry stage (then QC)
// instead of straight back to the stage that sent it back.
type DocumentsReceivedPayload struct {
	ReceivedBy   string   `json:"received_by"`
	Received     []string `json:"received,omitempty"`
	Remarks      string   `json:"remarks,omitempty"`
	AtPostOffice bool     `json:"at_post_office,omitempty"`
}

// MissingDocsOutcome is how the missing-documents wait ended.
type MissingDocsOutcome int

const (
	MissingDocsReceived             MissingDocsOutcome = iota // every document and scan in (CP portal) → back to the stage that asked
	MissingDocsWithdrawn                                      // customer withdrew the request (or it left PENDING_DOCUMENTS some other way)
	MissingDocsAutoWithdrawn                                  // deadline passed, request withdrawn
	MissingDocsReceivedAtPostOffice                           // every document received at a post office → data entry, then QC
)

// missingDocsActivityOptions is used for the steps that change the request
// (mark missing, auto-withdraw, cancel). A failure there must not fail the
// workflow and strand the request, so they retry with back-off for up to 6 hours.
var missingDocsActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout:    30 * time.Second,
	ScheduleToCloseTimeout: 6 * time.Hour,
	RetryPolicy: &temporal.RetryPolicy{
		InitialInterval:    5 * time.Second,
		BackoffCoefficient: 2.0,
		MaximumInterval:    10 * time.Minute,
		MaximumAttempts:    0, // unlimited within ScheduleToCloseTimeout
	},
}

type missingDocsStageInput struct {
	RequestID    string
	TicketNumber string
	CustomerID   int64
	RequestType  string // NAME_CHANGE | ADDRESS_CHANGE
	Channel      string
	OfficeID     int64
	Stage        string // DATA_ENTRY | QC | APPROVER
	DocTypes     []string
	RequestedBy  string
	Remarks      string
	ReminderDays int
	ExpiryDays   int
}

// useMissingDocsFlow reports whether this execution runs the QC missing-documents
// send-back flow (false only for executions recorded before it existed).
func useMissingDocsFlow(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, missingDocsVersionChangeID, workflow.DefaultVersion, 1) == 1
}

// useApproverMissingDocsFlow reports whether this execution runs the approver
// send-back. Live executions always get 1; DefaultVersion is returned only when
// replaying a history in which the old code rejected an approver SEND_BACK.
func useApproverMissingDocsFlow(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, missingDocsApproverVersionChangeID, workflow.DefaultVersion, 1) == 1
}

// runMissingDocumentsStage runs the send-back sub-flow and blocks until the
// documents are received, the request is withdrawn, or the deadline passes.
func runMissingDocumentsStage(ctx workflow.Context, in missingDocsStageInput, withdrawCh workflow.ReceiveChannel) (MissingDocsOutcome, error) {
	logger := workflow.GetLogger(ctx)
	stepCtx := workflow.WithActivityOptions(ctx, missingDocsActivityOptions)
	notifyCtx := workflow.WithActivityOptions(ctx, defaultActivityOptions)

	reminderDays := in.ReminderDays
	if reminderDays <= 0 {
		reminderDays = constants.MissingDocsDefaultReminderDays
	}
	expiryDays := in.ExpiryDays
	if expiryDays <= 0 {
		expiryDays = constants.MissingDocsDefaultExpiryDays
	}

	// Drop documents_received signals left over from an earlier send-back so they
	// cannot release this one early.
	receivedCh := workflow.GetSignalChannel(ctx, SignalDocumentsReceived)
	for {
		var stale DocumentsReceivedPayload
		if !receivedCh.ReceiveAsync(&stale) {
			break
		}
		logger.Warn("missing-docs: dropped stale documents_received signal", "requestID", in.RequestID)
	}

	var marked activities.MarkDocumentsMissingResult
	if err := workflow.ExecuteActivity(stepCtx, "MarkDocumentsMissing", activities.MarkDocumentsMissingInput{
		RequestID:   in.RequestID,
		Stage:       in.Stage,
		DocTypes:    in.DocTypes,
		RequestedBy: in.RequestedBy,
		Remarks:     in.Remarks,
		Channel:     in.Channel,
		OfficeID:    in.OfficeID,
	}).Get(ctx, &marked); err != nil {
		return 0, err
	}

	deadline := workflow.Now(ctx).Add(time.Duration(expiryDays) * 24 * time.Hour)
	notify := func(kind string, docTypes []string) {
		_ = workflow.ExecuteActivity(notifyCtx, "SendMissingDocNotification", activities.MissingDocNotificationInput{
			RequestID:    in.RequestID,
			CustomerID:   in.CustomerID,
			TicketNumber: in.TicketNumber,
			RequestType:  in.RequestType,
			Channel:      in.Channel,
			Kind:         kind,
			Deadline:     deadline,
			DocTypes:     docTypes,
		}).Get(ctx, nil)
	}

	if marked.Skipped {
		// The request left QC / approval at the same moment (normally a customer
		// withdrawal, whose signal is picked up below). Nothing was sent back, so
		// the customer is not told to submit documents.
		logger.Warn("missing-docs: request no longer in QC / approval; send-back skipped", "requestID", in.RequestID, "stage", in.Stage)
	} else {
		logger.Info("missing-docs: sent back", "requestID", in.RequestID, "stage", in.Stage, "round", marked.Round, "documents", in.DocTypes)
		notify(constants.MissingDocNotificationRequested, nil)
	}

	timerCtx, cancelTimers := workflow.WithCancel(ctx)
	defer cancelTimers()

	var reminderTimer workflow.Future
	if reminderDays < expiryDays && !marked.Skipped {
		reminderTimer = workflow.NewTimer(timerCtx, time.Duration(reminderDays)*24*time.Hour)
	}
	expiryTimer := workflow.NewTimer(timerCtx, time.Duration(expiryDays)*24*time.Hour)

	reminderDone := reminderTimer == nil
	expired := false
	var outcome *MissingDocsOutcome
	var actErr error
	set := func(o MissingDocsOutcome) { outcome = &o }

	for outcome == nil && actErr == nil {
		sel := workflow.NewSelector(ctx)
		sel.AddReceive(receivedCh, func(c workflow.ReceiveChannel, _ bool) {
			var p DocumentsReceivedPayload
			c.Receive(ctx, &p)
			logger.Info("missing-docs: all documents received", "requestID", in.RequestID, "by", p.ReceivedBy, "atPostOffice", p.AtPostOffice)
			if p.AtPostOffice {
				set(MissingDocsReceivedAtPostOffice)
				return
			}
			set(MissingDocsReceived)
		})
		sel.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) {
			c.Receive(ctx, nil)
			logger.Info("missing-docs: withdrawal received while waiting for documents", "requestID", in.RequestID)
			// Close the PENDING rows so the request does not keep showing documents
			// as awaited. Best effort: the withdrawal itself is already recorded.
			if err := workflow.ExecuteActivity(stepCtx, "CancelMissingDocs", activities.CancelMissingDocsInput{
				RequestID: in.RequestID,
				Reason:    "WITHDRAWN",
			}).Get(ctx, nil); err != nil {
				logger.Warn("missing-docs: pending rows not cancelled after withdrawal", "requestID", in.RequestID, "error", err)
			}
			set(MissingDocsWithdrawn)
		})
		if !reminderDone {
			sel.AddFuture(reminderTimer, func(f workflow.Future) {
				reminderDone = true
				if f.Get(ctx, nil) != nil {
					return // timer cancelled
				}
				notify(constants.MissingDocNotificationReminder, nil)
			})
		}
		if !expired {
			sel.AddFuture(expiryTimer, func(f workflow.Future) {
				expired = true
				if f.Get(ctx, nil) != nil {
					return // timer cancelled
				}
				var res activities.AutoWithdrawMissingDocsResult
				if actErr = workflow.ExecuteActivity(stepCtx, "AutoWithdrawMissingDocs", activities.AutoWithdrawMissingDocsInput{
					RequestID:  in.RequestID,
					ExpiryDays: expiryDays,
				}).Get(ctx, &res); actErr != nil {
					return
				}
				switch res.Outcome {
				case activities.AutoWithdrawOutcomeWithdrawn, activities.AutoWithdrawOutcomeAlreadyWithdrawn:
					logger.Info("missing-docs: deadline passed — request auto-withdrawn", "requestID", in.RequestID, "pending", res.PendingDocTypes)
					notify(constants.MissingDocNotificationAutoWithdrawn, res.PendingDocTypes)
					set(MissingDocsAutoWithdrawn)
				case activities.AutoWithdrawOutcomeDocsReceived:
					// Every document was received in time, so the request is not
					// withdrawn; its documents_received signal is on its way (or queued).
					logger.Info("missing-docs: deadline reached, documents received; waiting for their scans", "requestID", in.RequestID)
				default:
					// No longer PENDING_DOCUMENTS (e.g. withdrawn without a signal) —
					// nothing left for this workflow to do.
					logger.Info("missing-docs: deadline reached; request no longer waiting for documents", "requestID", in.RequestID, "outcome", res.Outcome)
					set(MissingDocsWithdrawn)
				}
			})
		}
		sel.Select(ctx)
	}
	if actErr != nil {
		return 0, actErr
	}

	if *outcome == MissingDocsReceived || *outcome == MissingDocsReceivedAtPostOffice {
		// The QC / approve endpoints accept a decision only in PENDING_QC /
		// PENDING_APPROVAL, but a double-submitted decision can still be queued from
		// before the send-back. Drop it so it cannot act on the request the moment
		// it returns to QC / the approver.
		drainStaleDecisions(ctx, in.RequestID)
	}
	return *outcome, nil
}

// drainStaleDecisions drops queued qc_decision / approval_decision signals.
func drainStaleDecisions(ctx workflow.Context, requestID string) {
	logger := workflow.GetLogger(ctx)
	qcCh := workflow.GetSignalChannel(ctx, SignalQCDecision)
	for {
		var stale QCDecisionPayload
		if !qcCh.ReceiveAsync(&stale) {
			break
		}
		logger.Warn("missing-docs: dropped stale qc_decision signal", "requestID", requestID, "decision", stale.Decision)
	}
	approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
	for {
		var stale ApprovalDecisionPayload
		if !approvalCh.ReceiveAsync(&stale) {
			break
		}
		logger.Warn("missing-docs: dropped stale approval_decision signal", "requestID", requestID, "decision", stale.Decision)
	}
}

// missingDocsNext is where a send-back goes once the missing-documents stage ends.
type missingDocsNext int

const (
	missingDocsExit         missingDocsNext = iota // withdrawn or auto-withdrawn: the workflow ends
	missingDocsBackToSender                        // CP portal: documents and scans in → the stage that sent it back
	missingDocsToQC                                // post office: data entry submitted → quality check
)

// runMissingDocsSendBack runs the missing-documents stage for a QC or approver
// send-back and, when the documents were received at a post office, the data-entry
// stage: toDataEntry sets DATA_ENTRY_IN_PROGRESS, awaitDataEntryOrWithdraw waits for
// data_entry_submitted (false) or a withdrawal (true). Used by the bank detail,
// customer ID merge / unmerge and Form 121 workflows.
func runMissingDocsSendBack(
	ctx workflow.Context,
	in missingDocsStageInput,
	withdrawCh workflow.ReceiveChannel,
	toDataEntry func() error,
	awaitDataEntryOrWithdraw func() bool,
) (missingDocsNext, error) {
	logger := workflow.GetLogger(ctx)
	outcome, err := runMissingDocumentsStage(ctx, in, withdrawCh)
	if err != nil {
		return missingDocsExit, err
	}
	switch outcome {
	case MissingDocsReceived:
		return missingDocsBackToSender, nil
	case MissingDocsReceivedAtPostOffice:
		if err := toDataEntry(); err != nil {
			return missingDocsExit, err
		}
		if awaitDataEntryOrWithdraw() {
			logger.Info("missing-docs: withdrawal during data entry after send-back", "requestID", in.RequestID)
			return missingDocsExit, nil
		}
		return missingDocsToQC, nil
	default:
		logger.Info("missing-docs: request withdrawn while waiting for documents", "requestID", in.RequestID)
		return missingDocsExit, nil
	}
}

// useDataEntryMissingDocsFlow reports whether this execution sends a request back
// for documents listed missing at data entry. Call it only when a data-entry
// signal carries missing documents.
func useDataEntryMissingDocsFlow(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, missingDocsDataEntryVersionChangeID, workflow.DefaultVersion, 1) == 1
}

// runDataEntryMissingDocs sends a request back for the documents the operator
// listed as missing at data entry (submitted.MissingDocuments), together with the
// documents uploaded in the same call. The request goes PENDING_DOCUMENTS (customer
// SMS / email, reminder, auto-withdraw) exactly as for a QC send-back. When the
// documents are received at a post office the request returns to data entry
// (toDataEntry) for their scans; if the operator lists more missing documents
// there, it is sent back again. It returns once a data-entry submission carries no
// missing documents (the caller then moves the request to QC), or exit = true when
// the request was withdrawn. in carries the request details; its Stage, DocTypes,
// RequestedBy and Remarks are filled in here.
func runDataEntryMissingDocs(
	ctx workflow.Context,
	submitted *activities.DocumentsSubmittedPayload,
	in missingDocsStageInput,
	withdrawCh workflow.ReceiveChannel,
	toDataEntry func() error,
) (exit bool, err error) {
	logger := workflow.GetLogger(ctx)
	for len(submitted.MissingDocuments) > 0 {
		in.Stage = MissingDocsStageDataEntry
		in.DocTypes = submitted.MissingDocuments
		in.RequestedBy = submitted.SubmittedBy
		in.Remarks = submitted.Remarks
		outcome, err := runMissingDocumentsStage(ctx, in, withdrawCh)
		if err != nil {
			return true, err
		}
		switch outcome {
		case MissingDocsReceived:
			// Documents and scans already in (portal upload): on to QC.
			*submitted = activities.DocumentsSubmittedPayload{}
			return false, nil
		case MissingDocsReceivedAtPostOffice:
			if err := toDataEntry(); err != nil {
				return true, err
			}
			if awaitDataEntrySubmission(ctx, submitted, withdrawCh) {
				logger.Info("missing-docs: withdrawal during data entry after send-back", "requestID", in.RequestID)
				return true, nil
			}
		default:
			logger.Info("missing-docs: request withdrawn while waiting for documents", "requestID", in.RequestID)
			return true, nil
		}
	}
	return false, nil
}

// awaitDataEntrySubmission waits for the next data-entry submission into out, or a
// withdrawal (returns true).
func awaitDataEntrySubmission(ctx workflow.Context, out *activities.DocumentsSubmittedPayload, withdrawCh workflow.ReceiveChannel) bool {
	*out = activities.DocumentsSubmittedPayload{}
	withdrawn := false
	s := workflow.NewSelector(ctx)
	s.AddReceive(workflow.GetSignalChannel(ctx, SignalDataEntrySubmitted), func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, out) })
	s.AddReceive(workflow.GetSignalChannel(ctx, SignalDocumentsSubmitted), func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, out) })
	s.AddReceive(withdrawCh, func(c workflow.ReceiveChannel, _ bool) { c.Receive(ctx, nil); withdrawn = true })
	s.Select(ctx)
	return withdrawn
}
