// // Package workflows implements Temporal workflow stubs for address change.
// //
// // WF-NFS-001: Aadhaar-based Address Change
// //   - OTP window: 15 minutes (configurable)
// //   - Signal: "otp_submitted" carries OTP value
// //   - On timeout: status → DOCUMENTS_EXPIRED
// //   - On verify success: UpdateAddressData → COMPLETED
// //
// // WF-NFS-002: Manual Address Change (CPC Approval Workflow)
// //   - SLA deadline: 15 days (Regional) / 30 days (Circle HQ) from config
// //   - Signal: "approval_decision" carries { decision, reason, approved_by }
// //   - On approve: UpdateAddressData → COMPLETED
// //   - On reject:  status → REJECTED
// //   - On send-back: status → PENDING_DOCUMENTS (customer re-upload sub-flow)
// //   - On SLA breach: Escalate → sla_breached = TRUE
// //
// // WORKFLOW STATE NOTE:
// //
// //	Both workflows call StoreWorkflowState activity immediately after start.
// //	This persists workflow_id + workflow_run_id into nfs.service_request.
// //	HTTP handlers use these values with temporal.Client.SignalWorkflow.
// //
// // BATCH NOTE:
// //
// //	CreateAddressServiceRequest activity uses a single batched TX:
// //	service_request INSERT + address_change_detail INSERT + audit_log INSERT.
// package workflows

// import (
// 	"fmt"
// 	"time"

// 	"go.temporal.io/sdk/temporal"
// 	"go.temporal.io/sdk/workflow"

// 	"customer-nfs-service/temporal/activities"
// )

// // Signal names
// const (
// 	SignalOTPSubmitted       = "otp_submitted"
// 	SignalApprovalDecision   = "approval_decision"
// 	SignalWithdrawalApproved = "withdrawal_approved"
// 	SignalDocumentsSubmitted = "documents_submitted"
// )

// // Task queue
// const TaskQueue = "customer-nfs-tq"

// // OTPSignalPayload is the payload for the otp_submitted signal.
// type OTPSignalPayload struct {
// 	OTP            string `json:"otp"`
// 	OTPReferenceID string `json:"otp_reference_id"`
// 	CustomerID     string `json:"customer_id"`
// }

// // ApprovalDecisionPayload is the payload for the approval_decision signal.
// type ApprovalDecisionPayload struct {
// 	Decision         string   `json:"decision"`
// 	ApprovedBy       string   `json:"approved_by"`
// 	Reason           string   `json:"reason,omitempty"`
// 	RejectionReason  *string  `json:"rejection_reason,omitempty"`
// 	MissingDocuments []string `json:"missing_documents,omitempty"`
// }

// // AddressChangeWorkflowInput is the WF input type for both WF-NFS-001 and WF-NFS-002.
// type AddressChangeWorkflowInput struct {
// 	RequestID    string  `json:"request_id"`
// 	TicketNumber string  `json:"ticket_number"`
// 	CustomerID   string  `json:"customer_id"`
// 	PolicyNumber *string `json:"policy_number,omitempty"`
// 	AuthMethod   string  `json:"auth_method"`
// 	AddressType  string  `json:"address_type"`
// 	Channel      string  `json:"channel"`
// 	OfficeCode   string  `json:"office_id,omitempty"`
// 	InitiatedBy  string  `json:"initiated_by"`
// 	SLADays      int     `json:"sla_days"`
// }

// // defaultActivityOptions is the standard RetryPolicy for NFS activities.
// var defaultActivityOptions = workflow.ActivityOptions{
// 	StartToCloseTimeout: 30 * time.Second,
// 	RetryPolicy: &temporal.RetryPolicy{
// 		MaximumAttempts: 3,
// 		InitialInterval: 2 * time.Second,
// 	},
// }

// // ===========================================================================
// // WF-NFS-001: AadhaarAddressChangeWorkflow
// // ===========================================================================

// func AadhaarAddressChangeWorkflow(ctx workflow.Context, input AddressChangeWorkflowInput) error {
// 	logger := workflow.GetLogger(ctx)
// 	logger.Info("AadhaarAddressChangeWorkflow start", "requestID", input.RequestID)

// 	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

// 	// Step 1: Store workflow state
// 	wfInfo := workflow.GetInfo(ctx)
// 	if err := workflow.ExecuteActivity(ctx, "StoreWorkflowState", activities.StoreWorkflowStateInput{
// 		RequestID:     input.RequestID,
// 		WorkflowID:    wfInfo.WorkflowExecution.ID,
// 		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
// 	}).Get(ctx, nil); err != nil {
// 		return fmt.Errorf("StoreWorkflowState: %w", err)
// 	}

// 	// Step 2: Request Aadhaar OTP
// 	var otpResult activities.AadhaarOTPRequestResult
// 	if err := workflow.ExecuteActivity(ctx, "RequestAadhaarOTP", activities.AadhaarOTPRequestInput{
// 		RequestID:  input.RequestID,
// 		CustomerID: input.CustomerID,
// 		Channel:    input.Channel,
// 	}).Get(ctx, &otpResult); err != nil {
// 		return fmt.Errorf("RequestAadhaarOTP: %w", err)
// 	}
// 	logger.Info("OTP requested", "referenceID", otpResult.OTPReferenceID)

// 	// Step 3: Wait for otp_submitted signal (15-min timeout)
// 	otpCh := workflow.GetSignalChannel(ctx, SignalOTPSubmitted)
// 	var otpPayload OTPSignalPayload
// 	otpTimeout := 15 * time.Minute

// 	sel := workflow.NewSelector(ctx)
// 	var timedOut bool
// 	var gotOTP bool
// 	timer := workflow.NewTimer(ctx, otpTimeout)
// 	sel.AddFuture(timer, func(f workflow.Future) { timedOut = true })
// 	sel.AddReceive(otpCh, func(c workflow.ReceiveChannel, more bool) {
// 		c.Receive(ctx, &otpPayload)
// 		gotOTP = true
// 	})
// 	sel.Select(ctx)

// 	if timedOut || !gotOTP {
// 		logger.Info("OTP timeout", "requestID", input.RequestID)
// 		_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 			RequestID:  input.RequestID,
// 			NewStatus:  "DOCUMENTS_EXPIRED",
// 			FromStatus: "CREATED",
// 			UpdatedBy:  input.InitiatedBy,
// 			Reason:     strPtr("OTP window expired after 15 minutes"),
// 			Channel:    input.Channel,
// 		}).Get(ctx, nil)
// 		return nil
// 	}

// 	// Step 4: Verify Aadhaar OTP
// 	var verifyResult activities.AadhaarOTPVerifyResult
// 	if err := workflow.ExecuteActivity(ctx, "VerifyAadhaarOTP", activities.AadhaarOTPVerifyInput{
// 		RequestID:      input.RequestID,
// 		OTPReferenceID: otpPayload.OTPReferenceID,
// 		OTPSubmitted:   otpPayload.OTP,
// 		CustomerID:     input.CustomerID,
// 	}).Get(ctx, &verifyResult); err != nil {
// 		return fmt.Errorf("VerifyAadhaarOTP: %w", err)
// 	}

// 	if !verifyResult.Verified {
// 		logger.Info("OTP verification failed", "reason", verifyResult.FailReason)
// 		_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 			RequestID:  input.RequestID,
// 			NewStatus:  "REJECTED",
// 			FromStatus: "CREATED",
// 			UpdatedBy:  input.InitiatedBy,
// 			Reason:     &verifyResult.FailReason,
// 			Channel:    input.Channel,
// 		}).Get(ctx, nil)
// 		return nil
// 	}

// 	// Step 5: Apply new address data
// 	if err := workflow.ExecuteActivity(ctx, "UpdateAddressData", activities.UpdateAddressDataInput{
// 		RequestID:   input.RequestID,
// 		CustomerID:  input.CustomerID,
// 		AddressType: "COMMUNICATION",
// 		UpdatedBy:   input.InitiatedBy,
// 	}).Get(ctx, nil); err != nil {
// 		logger.Error("UpdateAddressData failed (partial)", "error", err)
// 		return fmt.Errorf("UpdateAddressData: %w", err)
// 	}

// 	// Step 6: Generate acknowledgement receipt
// 	if err := workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
// 		RequestID:    input.RequestID,
// 		TicketNumber: input.TicketNumber,
// 		CustomerID:   input.CustomerID,
// 		RequestType:  "ADDRESS_CHANGE",
// 	}).Get(ctx, nil); err != nil {
// 		logger.Error("GenerateAckReceipt failed (non-fatal)", "error", err)
// 	}

// 	// Step 7: Status → COMPLETED
// 	if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 		RequestID:  input.RequestID,
// 		NewStatus:  "COMPLETED",
// 		FromStatus: "CREATED",
// 		UpdatedBy:  input.InitiatedBy,
// 		Channel:    input.Channel,
// 	}).Get(ctx, nil); err != nil {
// 		return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
// 	}

// 	logger.Info("AadhaarAddressChangeWorkflow COMPLETED", "requestID", input.RequestID)
// 	return nil
// }

// // ===========================================================================
// // WF-NFS-002: ManualAddressChangeWorkflow
// // ===========================================================================

// func ManualAddressChangeWorkflow(ctx workflow.Context, input AddressChangeWorkflowInput) error {
// 	logger := workflow.GetLogger(ctx)
// 	logger.Info("ManualAddressChangeWorkflow start", "requestID", input.RequestID)

// 	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

// 	// Step 1: Store workflow state
// 	wfInfo := workflow.GetInfo(ctx)
// 	if err := workflow.ExecuteActivity(ctx, "StoreWorkflowState", activities.StoreWorkflowStateInput{
// 		RequestID:     input.RequestID,
// 		WorkflowID:    wfInfo.WorkflowExecution.ID,
// 		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
// 	}).Get(ctx, nil); err != nil {
// 		return fmt.Errorf("StoreWorkflowState: %w", err)
// 	}

// 	// Step 2: Status → PENDING_APPROVAL
// 	if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 		RequestID:  input.RequestID,
// 		NewStatus:  "PENDING_APPROVAL",
// 		FromStatus: "CREATED",
// 		UpdatedBy:  input.InitiatedBy,
// 		Channel:    input.Channel,
// 		OfficeCode: &input.OfficeCode,
// 	}).Get(ctx, nil); err != nil {
// 		return fmt.Errorf("UpdateStatus PENDING_APPROVAL: %w", err)
// 	}

// 	// Step 3: Assign to CPC queue
// 	slaDays := input.SLADays
// 	if slaDays == 0 {
// 		slaDays = 15
// 	}
// 	slaDeadline := workflow.Now(ctx).Add(time.Duration(slaDays) * 24 * time.Hour)
// 	if err := workflow.ExecuteActivity(ctx, "AssignToCPC", activities.AssignToCPCInput{
// 		RequestID:   input.RequestID,
// 		OfficeCode:  &input.OfficeCode,
// 		Priority:    5,
// 		SLADeadline: &slaDeadline,
// 		AssignedBy:  input.InitiatedBy,
// 	}).Get(ctx, nil); err != nil {
// 		return fmt.Errorf("AssignToCPC: %w", err)
// 	}

// 	// Step 4+5: CPC approval loop — handles SEND_BACK re-submissions.
// 	for {
// 		approvalCh := workflow.GetSignalChannel(ctx, SignalApprovalDecision)
// 		var approvalPayload ApprovalDecisionPayload
// 		var gotDecision bool

// 		slaTimer := workflow.NewTimer(ctx, time.Duration(slaDays)*24*time.Hour)
// 		sel := workflow.NewSelector(ctx)
// 		var slaBreached bool

// 		sel.AddFuture(slaTimer, func(f workflow.Future) { slaBreached = true })
// 		sel.AddReceive(approvalCh, func(c workflow.ReceiveChannel, more bool) {
// 			c.Receive(ctx, &approvalPayload)
// 			gotDecision = true
// 		})
// 		sel.Select(ctx)

// 		if slaBreached && !gotDecision {
// 			logger.Warn("SLA breached", "requestID", input.RequestID)
// 			_ = workflow.ExecuteActivity(ctx, "Escalate", activities.EscalateInput{
// 				RequestID:    input.RequestID,
// 				TicketNumber: input.TicketNumber,
// 				SLABreached:  true,
// 				EscalateTo:   "CIRCLE_HQ",
// 			}).Get(ctx, nil)

// 			graceTimer := workflow.NewTimer(ctx, 7*24*time.Hour)
// 			sel2 := workflow.NewSelector(ctx)
// 			sel2.AddFuture(graceTimer, func(f workflow.Future) {})
// 			sel2.AddReceive(approvalCh, func(c workflow.ReceiveChannel, more bool) {
// 				c.Receive(ctx, &approvalPayload)
// 				gotDecision = true
// 			})
// 			sel2.Select(ctx)
// 		}

// 		if !gotDecision {
// 			_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 				RequestID:  input.RequestID,
// 				NewStatus:  "REJECTED",
// 				FromStatus: "PENDING_APPROVAL",
// 				UpdatedBy:  input.InitiatedBy,
// 				Reason:     strPtr("No CPC decision within SLA + grace period"),
// 				Channel:    input.Channel,
// 			}).Get(ctx, nil)
// 			return nil
// 		}

// 		switch approvalPayload.Decision {
// 		case "APPROVE":
// 			logger.Info("CPC approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
// 			if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 				RequestID:  input.RequestID,
// 				NewStatus:  "IN_PROGRESS",
// 				FromStatus: "PENDING_APPROVAL",
// 				UpdatedBy:  approvalPayload.ApprovedBy,
// 				Channel:    input.Channel,
// 			}).Get(ctx, nil); err != nil {
// 				return fmt.Errorf("UpdateStatus IN_PROGRESS: %w", err)
// 			}
// 			if err := workflow.ExecuteActivity(ctx, "UpdateAddressData", activities.UpdateAddressDataInput{
// 				RequestID:   input.RequestID,
// 				CustomerID:  input.CustomerID,
// 				AddressType: "COMMUNICATION",
// 				UpdatedBy:   approvalPayload.ApprovedBy,
// 			}).Get(ctx, nil); err != nil {
// 				return fmt.Errorf("UpdateAddressData: %w", err)
// 			}
// 			_ = workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
// 				RequestID:    input.RequestID,
// 				TicketNumber: input.TicketNumber,
// 				CustomerID:   input.CustomerID,
// 				RequestType:  "ADDRESS_CHANGE",
// 			}).Get(ctx, nil)
// 			if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 				RequestID:  input.RequestID,
// 				NewStatus:  "COMPLETED",
// 				FromStatus: "IN_PROGRESS",
// 				UpdatedBy:  approvalPayload.ApprovedBy,
// 				Channel:    input.Channel,
// 			}).Get(ctx, nil); err != nil {
// 				return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
// 			}
// 			logger.Info("ManualAddressChangeWorkflow COMPLETED", "requestID", input.RequestID)
// 			return nil

// 		case "REJECT":
// 			if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 				RequestID:  input.RequestID,
// 				NewStatus:  "REJECTED",
// 				FromStatus: "PENDING_APPROVAL",
// 				UpdatedBy:  approvalPayload.ApprovedBy,
// 				Reason:     &approvalPayload.Reason,
// 				Channel:    input.Channel,
// 			}).Get(ctx, nil); err != nil {
// 				return fmt.Errorf("UpdateStatus REJECTED: %w", err)
// 			}
// 			logger.Info("ManualAddressChangeWorkflow REJECTED", "requestID", input.RequestID)
// 			return nil

// 		case "SEND_BACK":
// 			if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
// 				RequestID:  input.RequestID,
// 				NewStatus:  "PENDING_DOCUMENTS",
// 				FromStatus: "PENDING_APPROVAL",
// 				UpdatedBy:  approvalPayload.ApprovedBy,
// 				Reason:     &approvalPayload.Reason,
// 				Channel:    input.Channel,
// 			}).Get(ctx, nil); err != nil {
// 				return fmt.Errorf("UpdateStatus PENDING_DOCUMENTS: %w", err)
// 			}
// 			// Wait for customer to re-submit documents.
// 			resubmitCh := workflow.GetSignalChannel(ctx, SignalDocumentsSubmitted)
// 			var resubmitPayload activities.DocumentsSubmittedPayload
// 			resubmitCh.Receive(ctx, &resubmitPayload)
// 			// Re-assign to CPC.
// 			if err := workflow.ExecuteActivity(ctx, "AssignToCPC", activities.AssignToCPCInput{
// 				RequestID:   input.RequestID,
// 				OfficeCode:  &input.OfficeCode,
// 				Priority:    5,
// 				SLADeadline: &slaDeadline,
// 				AssignedBy:  input.InitiatedBy,
// 			}).Get(ctx, nil); err != nil {
// 				return fmt.Errorf("AssignToCPC re-assign: %w", err)
// 			}
// 			// Continue loop → back to top for new approval wait.

// 		default:
// 			return fmt.Errorf("unknown approval decision: %s", approvalPayload.Decision)
// 		}
// 	}
// }

// // strPtr is a helper to convert string literal to *string.
// func strPtr(s string) *string { return &s }

// Package workflows implements Temporal workflow stubs for address change.
//
// WF-NFS-001: Aadhaar-based Address Change
//   - OTP window: 15 minutes (configurable)
//   - Signal: "otp_submitted" carries OTP value
//   - On timeout: status → DOCUMENTS_EXPIRED
//   - On verify success: UpdateAddressData → COMPLETED
//
// WF-NFS-002: Manual Address Change (CPC Approval Workflow)
//   - SLA deadline: 15 days (Regional) / 30 days (Circle HQ) from config
//   - Signal: "approval_decision" carries { decision, reason, approved_by }
//   - On approve: UpdateAddressData → COMPLETED
//   - On reject:  status → REJECTED
//   - On send-back: status → PENDING_DOCUMENTS (customer re-upload sub-flow)
//   - On SLA breach: Escalate → sla_breached = TRUE
//
// WORKFLOW STATE NOTE:
//
//	Both workflows call StoreWorkflowState activity immediately after start.
//	This persists workflow_id + workflow_run_id into nfs.service_request.
//	HTTP handlers use these values with temporal.Client.SignalWorkflow.
//
// BATCH NOTE:
//
//	CreateAddressServiceRequest activity uses a single batched TX:
//	service_request INSERT + address_change_detail INSERT + audit_log INSERT.
package workflows

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// Signal and Update names
const (
	SignalOTPSubmitted       = "otp_submitted"
	UpdateSubmitOTP          = "submit_otp"
	UpdateResendOTP          = "resend_otp"
	UpdateConfirmChange      = "confirm_change"
	UpdateCancelChange       = "cancel_change"
	SignalApprovalDecision   = "approval_decision"
	SignalWithdrawalApproved = "withdrawal_approved"
	SignalDocumentsSubmitted = "documents_submitted"
	// SignalDataEntrySubmitted advances a freshly-created (indexed) manual request
	// out of the DATA_ENTRY_IN_PROGRESS stage into PENDING_QC. It is sent by the
	// data-entry endpoints (PUT .../data-entry) once the operator has selected the
	// servicing office (office_id + resolved ho_office_id) and uploaded the
	// supporting documents. The payload reuses activities.DocumentsSubmittedPayload.
	SignalDataEntrySubmitted = "data_entry_submitted"
	// SignalQCDecision carries the intermediate quality-check decision for the
	// manual NFS journeys (WF-NFS-002 address, WF-NFS-004 name). A QC reviewer
	// either FORWARDs the request to the approver or SEND_BACKs it for additional
	// documents / data-entry corrections. See QCDecisionPayload.
	SignalQCDecision = "qc_decision"
)

// QC decision values carried by the qc_decision signal.
const (
	// QCDecisionForward routes the request from PENDING_QC to the approver
	// (PENDING_APPROVAL). It is the QC equivalent of "approve to next stage".
	QCDecisionForward = "FORWARD"
	// QCDecisionSendBack returns the request to PENDING_DOCUMENTS so the customer
	// can supply additional documents or correct data entry. After re-submission
	// the request re-enters the QC stage (never straight to the approver).
	QCDecisionSendBack = "SEND_BACK"
)

// QCDecisionPayload is the payload for the qc_decision signal. It mirrors the
// shape of ApprovalDecisionPayload so the HTTP layer can build it the same way.
type QCDecisionPayload struct {
	// Decision is FORWARD or SEND_BACK (QCDecisionForward / QCDecisionSendBack).
	Decision string `json:"decision"`
	// ReviewedBy is the QC user ID that submitted the decision.
	ReviewedBy string `json:"reviewed_by"`
	// Remarks are optional free-text notes from the QC reviewer.
	Remarks string `json:"remarks,omitempty"`
	// MissingDocuments lists the document types / data-entry fixes requested when
	// Decision is SEND_BACK.
	MissingDocuments []string `json:"missing_documents,omitempty"`
}

// Task queue
const TaskQueue = "customer-tq"

// OTPSignalPayload is the payload for the otp_submitted signal.
type OTPSignalPayload struct {
	OTP            string `json:"otp"`
	OTPReferenceID string `json:"otp_reference_id"`
	CustomerID     int64  `json:"customer_id"`
	// UpdatedBy is who confirmed / cancelled (IMS user for channel=IMS, else the
	// customer id); written to service_request.updated_by by the workflow.
	UpdatedBy string `json:"updated_by,omitempty"`
	// Authorization is the caller's Authorization header on this OTP
	// submission. Only the billing change / assignment journeys use it: their
	// apply step forwards the customer's token to Policy Management, whose mesh
	// policy refuses anonymous POSTs with 403 "RBAC: access denied" (the
	// portal used to call those endpoints directly with the same token).
	Authorization string `json:"authorization,omitempty"`
}

type ConfirmChangePayload struct {
	TwoFactorOTP string `json:"two_factor_otp"`
	// UpdatedBy is who confirmed / cancelled (IMS user for channel=IMS, else the
	// customer id); written to service_request.updated_by by the workflow.
	UpdatedBy string `json:"updated_by,omitempty"`
}

type CancelChangePayload struct {
	TwoFactorOTP string `json:"two_factor_otp"`
	// UpdatedBy is who confirmed / cancelled (IMS user for channel=IMS, else the
	// customer id); written to service_request.updated_by by the workflow.
	UpdatedBy string `json:"updated_by,omitempty"`
}

// ApprovalDecisionPayload is the payload for the approval_decision signal.
type ApprovalDecisionPayload struct {
	Decision         string   `json:"decision"`
	ApprovedBy       string   `json:"approved_by"`
	Reason           string   `json:"reason,omitempty"`
	RejectionReason  *string  `json:"rejection_reason,omitempty"`
	MissingDocuments []string `json:"missing_documents,omitempty"`
}

// AddressChangeWorkflowInput is the WF input type for both WF-NFS-001 and WF-NFS-002.
type AddressChangeWorkflowInput struct {
	// CreatedBy is service_request.created_by (IMS user for channel=IMS, else the
	// customer id); recorded as the actor of the initiation-time transitions.
	CreatedBy string `json:"created_by,omitempty"`

	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	CustomerID   int64   `json:"customer_id"`
	PolicyNumber *string `json:"policy_number,omitempty"`
	AuthMethod   string  `json:"auth_method"`
	AddressType  string  `json:"address_type"`
	Channel      string  `json:"channel"`
	OfficeID     int64   `json:"office_id,omitempty"`
	InitiatedBy  string  `json:"initiated_by"`
	SLADays      int     `json:"sla_days"`
	// Missing-documents send-back timers (migration 053). Zero means the
	// defaults (3-day reminder, 7-day auto-withdrawal).
	MissingDocReminderDays int `json:"missing_doc_reminder_days,omitempty"`
	MissingDocExpiryDays   int `json:"missing_doc_expiry_days,omitempty"`
}

// defaultActivityOptions is the standard RetryPolicy for NFS activities.
var defaultActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 30 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
		InitialInterval: 2 * time.Second,
	},
}

// ---------------------------------------------------------------------------
// OTP submit retry (shared by all OTP-based NFS workflows).
//
// A wrong OTP is a recoverable, customer-driven failure — not a workflow failure.
// The customer may re-submit the OTP up to maxOTPAttempts times within otpWindow
// before the request is rejected. Each verification attempt runs with NO Temporal
// auto-retry: the same OTP must never be silently re-sent to the provider (UIDAI /
// SMS / email gateways may invalidate or lock it). Instead the customer submits a
// fresh OTP, which the loop below picks up.
// ---------------------------------------------------------------------------
const (
	// maxOTPAttempts is the number of OTP submissions allowed per request.
	maxOTPAttempts = 3
	// otpWindow is the total time the customer has to complete OTP verification.
	otpWindow = 15 * time.Minute
)

// otpVerifyAttemptOpts disables Temporal auto-retry for the verify activity so a
// rejected OTP is surfaced to the loop immediately instead of being re-sent.
var otpVerifyAttemptOpts = workflow.ActivityOptions{
	StartToCloseTimeout: 75 * time.Second,
	RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
}

// otpLoopResult is the outcome of waitAndVerifyOTP.
type otpLoopResult int

const (
	otpLoopVerified otpLoopResult = iota // OTP verified — proceed
	otpLoopExpired                       // window elapsed before a valid OTP — DOCUMENTS_EXPIRED
	otpLoopRejected                      // all attempts used with invalid OTP — REJECTED
)

// waitAndVerifyOTP waits for the otp_submitted signal and verifies it, allowing up
// to maxOTPAttempts submissions within otpWindow. verify runs a single verification
// attempt for the submitted OTP and returns a non-nil error when the OTP is invalid
// (or verification could not be completed); the loop then waits for the next
// submission while attempts remain.
func waitAndVerifyOTP(ctx workflow.Context, verify func(uctx workflow.Context, p OTPSignalPayload) error) otpLoopResult {
	logger := workflow.GetLogger(ctx)
	deadline := workflow.Now(ctx).Add(otpWindow)

	attempts := 0
	var finalResult otpLoopResult = otpLoopExpired
	done := false

	err := workflow.SetUpdateHandlerWithOptions(ctx, UpdateSubmitOTP,
		func(uctx workflow.Context, p OTPSignalPayload) (bool, error) {
			if done {
				return false, fmt.Errorf("OTP verification closed")
			}
			attempts++
			if attempts > maxOTPAttempts {
				return false, fmt.Errorf("maximum OTP attempts exceeded")
			}

			if err := verify(uctx, p); err != nil {
				logger.Warn("OTP verification attempt failed",
					"attempt", attempts, "maxAttempts", maxOTPAttempts, "error", err)

				if strings.Contains(err.Error(), "invalid OTP") || strings.Contains(err.Error(), "otp-kyc returned status 400") || strings.Contains(err.Error(), "OTP verification") {
					if attempts >= maxOTPAttempts {
						done = true
						finalResult = otpLoopRejected
						return false, fmt.Errorf("Invalid OTP. Max %d attempts reached. Request has been rejected.", maxOTPAttempts)
					}
					return false, fmt.Errorf("Invalid OTP. Attempt %d of %d failed. Please try again.", attempts, maxOTPAttempts)
				}

				attempts--
				return false, fmt.Errorf("OTP service unavailable: %v", err)
			}

			done = true
			finalResult = otpLoopVerified
			return true, nil
		},
		workflow.UpdateHandlerOptions{
			Validator: func(ctx workflow.Context, p OTPSignalPayload) error {
				if done {
					return fmt.Errorf("OTP verification closed")
				}
				if attempts >= maxOTPAttempts {
					return fmt.Errorf("maximum OTP attempts exceeded")
				}
				return nil
			},
		},
	)
	if err != nil {
		logger.Error("Failed to set update handler", "error", err)
		return otpLoopRejected
	}

	// Wait until done OR deadline exceeded
	timeout := deadline.Sub(workflow.Now(ctx))
	if timeout <= 0 {
		return otpLoopExpired
	}

	ok, _ := workflow.AwaitWithTimeout(ctx, timeout, func() bool {
		return done
	})

	if !ok {
		finalResult = otpLoopExpired
		done = true // Prevent further updates from being processed
	}

	return finalResult
}

const (
	aadhaarMaxOTPResends     = 3
	aadhaarOTPResendCooldown = 30 * time.Second
)

func checkOTPResendPolicy(now, lastSentAt time.Time, resends int) error {
	if resends >= aadhaarMaxOTPResends {
		return fmt.Errorf("Maximum OTP generation limit (%d) reached for this request", aadhaarMaxOTPResends)
	}
	if elapsed := now.Sub(lastSentAt); elapsed < aadhaarOTPResendCooldown {
		remaining := int((aadhaarOTPResendCooldown - elapsed + time.Second - 1) / time.Second)
		if remaining < 1 {
			remaining = 1
		}
		return fmt.Errorf("Please wait %d seconds before requesting another OTP", remaining)
	}
	return nil
}

func waitAndVerifyAadhaarOTPWithResend(
	ctx workflow.Context,
	otpResult *activities.AadhaarOTPRequestResult,
	requestActivity interface{},
	requestInput activities.AadhaarOTPRequestInput,
	verify func(uctx workflow.Context, p OTPSignalPayload) error,
) otpLoopResult {
	resends := 0
	lastSentAt := workflow.Now(ctx)

	return waitAndVerifyOTPWithResend(ctx, verify, func(uctx workflow.Context) (*activities.OTPRequestResult, error) {
		if err := checkOTPResendPolicy(workflow.Now(uctx), lastSentAt, resends); err != nil {
			return nil, err
		}

		actCtx := workflow.WithActivityOptions(uctx, defaultActivityOptions)
		var next activities.AadhaarOTPRequestResult
		if err := workflow.ExecuteActivity(actCtx, requestActivity, requestInput).Get(uctx, &next); err != nil {
			return nil, err
		}

		*otpResult = next
		resends++
		lastSentAt = workflow.Now(uctx)

		return &activities.OTPRequestResult{
			OTPReferenceID: next.OTPReferenceID,
			ExpiresAt:      next.ExpiresAt,
		}, nil
	})
}

func waitAndVerifyOTPWithResend(
	ctx workflow.Context,
	verify func(uctx workflow.Context, p OTPSignalPayload) error,
	resend func(uctx workflow.Context) (*activities.OTPRequestResult, error),
) otpLoopResult {
	logger := workflow.GetLogger(ctx)
	deadline := workflow.Now(ctx).Add(otpWindow)

	attempts := 0
	var finalResult otpLoopResult = otpLoopExpired
	done := false

	err := workflow.SetUpdateHandlerWithOptions(ctx, UpdateSubmitOTP,
		func(uctx workflow.Context, p OTPSignalPayload) (bool, error) {
			if done {
				return false, fmt.Errorf("OTP verification closed")
			}
			attempts++
			if attempts > maxOTPAttempts {
				return false, fmt.Errorf("maximum OTP attempts exceeded")
			}

			if err := verify(uctx, p); err != nil {
				logger.Warn("OTP verification attempt failed",
					"attempt", attempts, "maxAttempts", maxOTPAttempts, "error", err)

				if strings.Contains(err.Error(), "invalid OTP") || strings.Contains(err.Error(), "otp-kyc returned status 400") || strings.Contains(err.Error(), "OTP verification") {
					if attempts >= maxOTPAttempts {
						done = true
						finalResult = otpLoopRejected
						return false, fmt.Errorf("Invalid OTP. Max %d attempts reached. Request has been rejected.", maxOTPAttempts)
					}
					return false, fmt.Errorf("Invalid OTP. Attempt %d of %d failed. Please try again.", attempts, maxOTPAttempts)
				}

				attempts--
				return false, fmt.Errorf("OTP service unavailable: %v", err)
			}

			done = true
			finalResult = otpLoopVerified
			return true, nil
		},
		workflow.UpdateHandlerOptions{
			Validator: func(ctx workflow.Context, p OTPSignalPayload) error {
				if done {
					return fmt.Errorf("OTP verification closed")
				}
				if attempts >= maxOTPAttempts {
					return fmt.Errorf("maximum OTP attempts exceeded")
				}
				return nil
			},
		},
	)
	if err != nil {
		logger.Error("Failed to set OTP submit update handler", "error", err)
		return otpLoopRejected
	}

	err = workflow.SetUpdateHandlerWithOptions(ctx, UpdateResendOTP,
		func(uctx workflow.Context) (*activities.OTPRequestResult, error) {
			if done {
				return nil, fmt.Errorf("OTP verification closed")
			}
			return resend(uctx)
		},
		workflow.UpdateHandlerOptions{
			Validator: func(ctx workflow.Context) error {
				if done {
					return fmt.Errorf("OTP verification closed")
				}
				return nil
			},
		},
	)
	if err != nil {
		logger.Error("Failed to set OTP resend update handler", "error", err)
		return otpLoopRejected
	}

	timeout := deadline.Sub(workflow.Now(ctx))
	if timeout <= 0 {
		return otpLoopExpired
	}

	ok, _ := workflow.AwaitWithTimeout(ctx, timeout, func() bool {
		return done
	})

	if !ok {
		finalResult = otpLoopExpired
		done = true
	}

	return finalResult
}

// ---------------------------------------------------------------------------
// FAILED status on unhandled workflow failure (point 5).
//
// When a change workflow returns a non-nil error AFTER the request was created
// (a genuine activity failure — not a graceful DOCUMENTS_EXPIRED / REJECTED
// outcome, which return nil), the request is moved to the terminal FAILED status.
// This keeps WITHDRAWN (deliberate withdrawal) and REJECTED meaningful.
//
// markRequestFailed runs on a disconnected context so it executes even while the
// workflow is failing, using the flow's registered status-update activity.
// ---------------------------------------------------------------------------
func markRequestFailed(ctx workflow.Context, statusActivity, requestID, updatedBy, channel string, cause error) {
	dctx, _ := workflow.NewDisconnectedContext(ctx)
	dctx = workflow.WithActivityOptions(dctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3, InitialInterval: 2 * time.Second},
	})
	reason := fmt.Sprintf("workflow failed: %v", cause)
	if e := workflow.ExecuteActivity(dctx, statusActivity, activities.UpdateStatusInput{
		RequestID: requestID,
		NewStatus: "FAILED",
		UpdatedBy: updatedBy,
		Reason:    &reason,
		Channel:   channel,
	}).Get(dctx, nil); e != nil {
		workflow.GetLogger(ctx).Error("markRequestFailed: could not set FAILED status",
			"requestID", requestID, "error", e)
		return
	}
	workflow.GetLogger(ctx).Error("request marked FAILED after workflow failure",
		"requestID", requestID, "cause", cause.Error())
}

// ===========================================================================
// WF-NFS-001: AadhaarAddressChangeWorkflow
// ===========================================================================

func AadhaarAddressChangeWorkflow(ctx workflow.Context, input AddressChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("AadhaarAddressChangeWorkflow start", "requestID", input.RequestID)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	// Lets the HTTP layer learn whether the OTP was really requested.
	otpRequest := newOTPRequestTracker(ctx)
	defer func() { otpRequest.settle(err) }()

	// Point 5: on an unhandled failure (genuine activity error) before the request
	// reaches COMPLETED, transition it to FAILED.
	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, "AddressUpdateStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Step 1: Store workflow state
	wfInfo := workflow.GetInfo(ctx)
	if err := workflow.ExecuteActivity(ctx, "StoreWorkflowState", activities.StoreWorkflowStateInput{
		RequestID:     input.RequestID,
		WorkflowID:    wfInfo.WorkflowExecution.ID,
		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("StoreWorkflowState: %w", err)
	}

	// Step 2: Request Aadhaar OTP
	var otpResult activities.AadhaarOTPRequestResult
	if err := workflow.ExecuteActivity(ctx, "RequestAadhaarOTP", activities.AadhaarOTPRequestInput{
		RequestID:  input.RequestID,
		CustomerID: input.CustomerID,
		Channel:    input.Channel,
	}).Get(ctx, &otpResult); err != nil {
		return fmt.Errorf("RequestAadhaarOTP: %w", err)
	}
	otpRequest.sent()
	logger.Info("OTP requested", "referenceID", otpResult.OTPReferenceID)

	// Step 3+4: OTP submit + verify with bounded retry (point 1).
	// Customer may re-submit the OTP up to maxOTPAttempts times within the window.
	// Timeout → DOCUMENTS_EXPIRED; attempts exhausted → REJECTED.
	verifyOTP := func(uctx workflow.Context, p OTPSignalPayload) error {
		var verifyResult activities.AadhaarOTPVerifyResult
		vctx := workflow.WithActivityOptions(uctx, otpVerifyAttemptOpts)
		if err := workflow.ExecuteActivity(vctx, "VerifyAadhaarOTP", activities.AadhaarOTPVerifyInput{
			RequestID: input.RequestID,
			// Frontend does not know the UIDAI txn — use the txn returned by otp-gen, which the
			// workflow holds in memory across the otp_submitted wait.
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
		Channel:    input.Channel,
	}, verifyOTP) {
	case otpLoopExpired:
		logger.Info("OTP window expired", "requestID", input.RequestID)
		_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "DOCUMENTS_EXPIRED",
			FromStatus: "CREATED",
			UpdatedBy:  input.InitiatedBy,
			Reason:     strPtr("OTP window expired after 15 minutes"),
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return nil
	case otpLoopRejected:
		logger.Info("OTP verification failed after max attempts", "requestID", input.RequestID)
		reason := fmt.Sprintf("OTP verification failed after %d attempts", maxOTPAttempts)
		_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "REJECTED",
			FromStatus: "CREATED",
			UpdatedBy:  input.InitiatedBy,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return nil
	}
	// otpLoopVerified — proceed to wait for confirmation.

	// NEW 2FA LOGIC (Refactored to use reusable component)
	var decidedBy string // who confirmed / cancelled (IMS user / customer id)
	confirmed, err := WaitFor2FAConfirmation(ctx, TFAConfig{
		DecidedBy:      &decidedBy,
		RequestID:      input.RequestID,
		TicketNumber:   input.TicketNumber,
		CustomerID:     input.CustomerID,
		Mode:           TFAModeSingle,
		PrimaryChannel: activities.DeliveryChannelEmail, // default
		// 2nd OTP window: 30 minutes. Mirrors the 1st (aadhaar) OTP's 15-min
		// expiry — if the confirmation OTP is not entered within 30 minutes the
		// request is expired (DOCUMENTS_EXPIRED below).
		Timeout: 30 * time.Minute,
		// Allow the customer to withdraw the request manually (no 2nd OTP
		// required) any time during the 30-min window → WITHDRAWN below.
		AllowWithdrawal: true,
	})
	actor := decidedByOr(decidedBy, input.InitiatedBy)

	if err != nil || !confirmed {
		// 2nd-OTP window expired → DOCUMENTS_EXPIRED (mirrors the 1st OTP's
		// 15-min expiry). A deliberate cancel or other error → WITHDRAWN.
		if errors.Is(err, ErrTFATimeout) {
			logger.Info("2FA (2nd OTP) window expired", "requestID", input.RequestID)
			_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
				RequestID:  input.RequestID,
				NewStatus:  "DOCUMENTS_EXPIRED",
				FromStatus: "CREATED",
				UpdatedBy:  actor,
				Reason:     strPtr("2FA OTP window expired after 30 minutes"),
				Channel:    input.Channel,
			}).Get(ctx, nil)
			return nil
		}
		logger.Info("Change cancelled or errored", "requestID", input.RequestID)
		reason := "Request withdrawn by user"
		if err != nil {
			reason = "Confirmation error"
		}
		_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "WITHDRAWN",
			FromStatus: "CREATED",
			UpdatedBy:  actor,
			Reason:     &reason,
			Channel:    input.Channel,
		}).Get(ctx, nil)
		return nil
	}

	logger.Info("Change confirmed, proceeding with updates", "requestID", input.RequestID)

	// Step 5: Apply new address data
	var updateResult activities.UpdateAddressDataResult
	if err := workflow.ExecuteActivity(ctx, "UpdateAddressData", activities.UpdateAddressDataInput{
		RequestID:   input.RequestID,
		CustomerID:  input.CustomerID,
		AddressType: "COMMUNICATION",
		UpdatedBy:   input.InitiatedBy,
	}).Get(ctx, &updateResult); err != nil {
		logger.Error("UpdateAddressData failed (partial)", "error", err)
		return fmt.Errorf("UpdateAddressData: %w", err)
	}

	// Step 6: Generate acknowledgement receipt
	if err := workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
		RequestID:    input.RequestID,
		TicketNumber: input.TicketNumber,
		CustomerID:   input.CustomerID,
		RequestType:  "ADDRESS_CHANGE",
	}).Get(ctx, nil); err != nil {
		logger.Error("GenerateAckReceipt failed (non-fatal)", "error", err)
	}

	// Step 7: Status → COMPLETED
	if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
		RequestID:  input.RequestID,
		NewStatus:  "COMPLETED",
		FromStatus: "CREATED",
		UpdatedBy:  actor,
		Channel:    input.Channel,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
	}
	// Request has reached the terminal COMPLETED status — do not let the FAILED
	// handler overwrite it if a downstream best-effort step errors.
	completed = true

	//step 8: update in address details in customer_core.customer_address
	if err := workflow.ExecuteActivity(ctx, "CustomerAddressUpdate", activities.CustomerAddressInput{
		RequestID: input.RequestID,
		UpdatedBy: input.InitiatedBy,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("CustomerAddressUpdate COMPLETED: %w", err)
	}

	logger.Info("AadhaarAddressChangeWorkflow COMPLETED", "requestID", input.RequestID)

	//
	_ = workflow.ExecuteActivity(
		ctx,
		"SendAddressChangeNotification",
		activities.SendAddressChangeNotificationInput{
			RequestID:    input.RequestID,
			CustomerID:   input.CustomerID,
			TicketNumber: input.TicketNumber,
			RequestType:  "SUCCESS",
		},
	).Get(ctx, nil)

	// Notify Policy Management of completed address change.
	payload := map[string]interface{}{}
	if updateResult.AddressType != nil {
		payload["address_type"] = *updateResult.AddressType
	}
	if updateResult.NewAddressLine1 != nil {
		payload["address_line1"] = *updateResult.NewAddressLine1
	}
	if updateResult.NewAddressLine2 != nil {
		payload["address_line2"] = *updateResult.NewAddressLine2
	}
	if updateResult.NewCity != nil {
		payload["city"] = *updateResult.NewCity
	}
	if updateResult.NewDistrict != nil {
		payload["district"] = *updateResult.NewDistrict
	}
	if updateResult.NewState != nil {
		payload["state"] = *updateResult.NewState
	}
	if updateResult.NewPincode != nil {
		pin, _ := strconv.Atoi(*updateResult.NewPincode)
		payload["pincode"] = pin
	}

	_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
		RequestID:      input.RequestID,
		CustomerID:     input.CustomerID,
		RequestType:    "ADDRESS_CHANGE",
		Outcome:        "APPROVED",
		OutcomePayload: mustMarshalJSON(payload),
	}).Get(ctx, nil)

	return nil
}

// ===========================================================================
// WF-NFS-002: ManualAddressChangeWorkflow
// ===========================================================================

func ManualAddressChangeWorkflow(ctx workflow.Context, input AddressChangeWorkflowInput) (err error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("ManualAddressChangeWorkflow start", "requestID", input.RequestID)

	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	// Point 5: mark FAILED on an unhandled failure before reaching COMPLETED.
	var completed bool
	defer func() {
		if err != nil && !completed {
			markRequestFailed(ctx, "AddressUpdateStatus", input.RequestID, input.InitiatedBy, input.Channel, err)
		}
	}()

	// Step 1: Store workflow state
	wfInfo := workflow.GetInfo(ctx)
	if err := workflow.ExecuteActivity(ctx, "StoreWorkflowState", activities.StoreWorkflowStateInput{
		RequestID:     input.RequestID,
		WorkflowID:    wfInfo.WorkflowExecution.ID,
		WorkflowRunID: wfInfo.WorkflowExecution.RunID,
	}).Get(ctx, nil); err != nil {
		return fmt.Errorf("StoreWorkflowState: %w", err)
	}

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
	withdrawCh := workflow.GetSignalChannel(ctx, "withdrawal_requested")

	// deSubmitted is the latest data-entry submission; its MissingDocuments (documents the
	// operator listed as still missing) send the request back before QC.
	var deSubmitted activities.DocumentsSubmittedPayload
	if input.Channel != ChannelCP {
		if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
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
			logger.Info("WF-NFS-002: withdrawal signal received — exiting", "requestID", input.RequestID)
			return nil
		}
	} else {
		logger.Info("WF-NFS-002: CP channel — documents captured at creation, skipping data-entry", "requestID", input.RequestID)
	}

	// SLA configuration for the QC and approver waits.
	slaDays := input.SLADays
	if slaDays == 0 {
		slaDays = 15
	}

	// awaitDecisionWithSLA waits for a decision signal on ch, escalating once at the
	// SLA deadline and then allowing a 7-day grace window. It returns true if a
	// value was received into out before the grace window elapsed.
	awaitDecisionWithSLA := func(ch workflow.ReceiveChannel, out interface{}) bool {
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
			logger.Warn("SLA breached", "requestID", input.RequestID)
			_ = workflow.ExecuteActivity(ctx, "Escalate", activities.EscalateInput{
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
		return workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
			RequestID:  input.RequestID,
			NewStatus:  "DATA_ENTRY_IN_PROGRESS",
			FromStatus: "PENDING_DOCUMENTS",
			UpdatedBy:  input.InitiatedBy,
			Channel:    input.Channel,
			OfficeID:   &input.OfficeID,
		}).Get(ctx, nil)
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
					RequestType:  "ADDRESS_CHANGE",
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
			// the request is handed to the approver only on FORWARD. (The AssignToCPC
			// activity forces status to IN_PROGRESS, so it must not run during the QC
			// wait, or qc-review — which requires PENDING_QC — would be blocked.)
			keepUpdatedBy := initiationQC
			initiationQC = false
			qcActor := decidedByOr(deSubmitted.SubmittedBy, input.InitiatedBy) // data-entry submitter
			if keepUpdatedBy {
				qcActor = decidedByOr(input.CreatedBy, input.InitiatedBy) // initiation → created_by
			}
			if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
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
				_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_QC",
					UpdatedBy:  input.InitiatedBy,
					Reason:     strPtr("No QC decision within SLA + grace period"),
					Channel:    input.Channel,
				}).Get(ctx, nil)
				return nil
			}

			switch qcPayload.Decision {
			case QCDecisionForward:
				logger.Info("WF-NFS-002: QC forwarded to approver", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				nextApprovalBy = qcPayload.ReviewedBy
				break qcStage
			case QCDecisionSendBack:
				logger.Info("WF-NFS-002: QC sent back for data-entry corrections", "requestID", input.RequestID, "by", qcPayload.ReviewedBy)
				if useMissingDocsFlow(ctx) {
					// Missing-documents send-back (migration 053): wait until every
					// requested document is confirmed, then re-enter QC.
					outcome, mdErr := runMissingDocumentsStage(ctx, missingDocsStageInput{
						RequestID:    input.RequestID,
						TicketNumber: input.TicketNumber,
						CustomerID:   input.CustomerID,
						RequestType:  "ADDRESS_CHANGE",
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
							logger.Info("WF-NFS-002: withdrawal during data entry after send-back — exiting", "requestID", input.RequestID)
							return nil
						}
						continue // data entry submitted → re-enter QC (PENDING_QC)
					default:
						logger.Info("WF-NFS-002: request withdrawn while waiting for documents — exiting", "requestID", input.RequestID)
						return nil
					}
				}
				
				sendBackStatus := "DATA_ENTRY_IN_PROGRESS"
				if input.Channel == "Portal" || input.Channel == ChannelCP {
					sendBackStatus = "PENDING_DOCUMENTS"
				}

				if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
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
					logger.Info("WF-NFS-002: withdrawal during QC send-back — exiting", "requestID", input.RequestID)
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
			if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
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
				_ = workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  input.InitiatedBy,
					Reason:     strPtr("No CPC decision within SLA + grace period"),
					Channel:    input.Channel,
				}).Get(ctx, nil)
				return nil
			}

			switch approvalPayload.Decision {
			case "APPROVE":
				logger.Info("CPC approved", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				var updateResult activities.UpdateAddressDataResult
				if err := workflow.ExecuteActivity(ctx, "UpdateAddressData", activities.UpdateAddressDataInput{
					RequestID:   input.RequestID,
					CustomerID:  input.CustomerID,
					AddressType: "COMMUNICATION",
					UpdatedBy:   approvalPayload.ApprovedBy,
				}).Get(ctx, &updateResult); err != nil {
					return fmt.Errorf("UpdateAddressData: %w", err)
				}
				_ = workflow.ExecuteActivity(ctx, "GenerateAckReceipt", activities.GenerateAckReceiptInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   input.CustomerID,
					RequestType:  "ADDRESS_CHANGE",
				}).Get(ctx, nil)
				if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "COMPLETED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  approvalPayload.ApprovedBy,
					Channel:    input.Channel,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("UpdateStatus COMPLETED: %w", err)
				}
				// Terminal COMPLETED reached — protect it from the FAILED handler.
				completed = true

				if err := workflow.ExecuteActivity(ctx, "UpdateDocumentUpload", activities.UpdateStatusInput{
					RequestID: input.RequestID,
					NewStatus: "VERIFIED",
					UpdatedBy: approvalPayload.ApprovedBy,
				},
				).Get(ctx, nil); err != nil {
					return err
				}

				//Update in address details in customer_core.customer_address
				if err := workflow.ExecuteActivity(ctx, "CustomerAddressUpdate", activities.CustomerAddressInput{
					CustomerID: input.CustomerID,
					RequestID:  input.RequestID,
					UpdatedBy:  input.InitiatedBy,
					ApprovedBy: approvalPayload.ApprovedBy,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("CustomerAddressUpdate COMPLETED: %w", err)
				}

				logger.Info("ManualAddressChangeWorkflow COMPLETED", "requestID", input.RequestID)

				// Notify Policy Management of completed address change.
				payload := map[string]interface{}{}
				if updateResult.AddressType != nil {
					payload["address_type"] = *updateResult.AddressType
				}
				if updateResult.NewAddressLine1 != nil {
					payload["address_line1"] = *updateResult.NewAddressLine1
				}
				if updateResult.NewAddressLine2 != nil {
					payload["address_line2"] = *updateResult.NewAddressLine2
				}
				if updateResult.NewCity != nil {
					payload["city"] = *updateResult.NewCity
				}
				if updateResult.NewDistrict != nil {
					payload["district"] = *updateResult.NewDistrict
				}
				if updateResult.NewState != nil {
					payload["state"] = *updateResult.NewState
				}
				if updateResult.NewPincode != nil {
					pin, _ := strconv.Atoi(*updateResult.NewPincode)
					payload["pincode"] = pin
				}

				_ = workflow.ExecuteActivity(
					ctx,
					"SendAddressChangeNotification",
					activities.SendAddressChangeNotificationInput{
						RequestID:    input.RequestID,
						CustomerID:   input.CustomerID,
						TicketNumber: input.TicketNumber,
						RequestType:  "SUCCESS",
					},
				).Get(ctx, nil)

				_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:      input.RequestID,
					CustomerID:     input.CustomerID,
					RequestType:    "ADDRESS_CHANGE",
					Outcome:        "APPROVED",
					OutcomePayload: mustMarshalJSON(payload),
				}).Get(ctx, nil)

				return nil

			case "REJECT":
				if approvalPayload.RejectionReason == nil || *approvalPayload.RejectionReason == "" {
					return fmt.Errorf("rejection reason is required for REJECT decision")
				}
				if err := workflow.ExecuteActivity(ctx, "AddressUpdateStatus", activities.UpdateStatusInput{
					RequestID:  input.RequestID,
					NewStatus:  "REJECTED",
					FromStatus: "PENDING_APPROVAL",
					UpdatedBy:  approvalPayload.ApprovedBy,
					Reason:     approvalPayload.RejectionReason,
					Channel:    input.Channel,
				}).Get(ctx, nil); err != nil {
					return fmt.Errorf("UpdateStatus REJECTED: %w", err)
				}

				if err := workflow.ExecuteActivity(ctx, "UpdateDocumentUpload", activities.UpdateStatusInput{
					RequestID: input.RequestID,
					NewStatus: "REJECTED",
					UpdatedBy: approvalPayload.ApprovedBy,
					Reason:    approvalPayload.RejectionReason,
				},
				).Get(ctx, nil); err != nil {
					return err
				}
				logger.Info("ManualAddressChangeWorkflow REJECTED", "requestID", input.RequestID)

				_ = workflow.ExecuteActivity(
					ctx,
					"SendAddressChangeNotification",
					activities.SendAddressChangeNotificationInput{
						RequestID:    input.RequestID,
						CustomerID:   input.CustomerID,
						TicketNumber: input.TicketNumber,
						RequestType:  "REJECTED",
					},
				).Get(ctx, nil)

				// Notify Policy Management of rejected address change.
				_ = workflow.ExecuteActivity(ctx, "NotifyPolicyManagement", activities.NotifyPMInput{
					RequestID:   input.RequestID,
					CustomerID:  input.CustomerID,
					RequestType: "ADDRESS_CHANGE",
					Outcome:     "REJECTED",
					// Reason only: blank address fields here would read as values to apply.
					OutcomePayload: mustMarshalJSON(map[string]interface{}{
						"reason": *approvalPayload.RejectionReason,
					}),
				}).Get(ctx, nil)

				return nil

			case "SEND_BACK":
				// Approver send-back for missing documents (migration 053). Once every
				// document is confirmed the request returns to the approver.
				if !useApproverMissingDocsFlow(ctx) {
					// Reached only when replaying a history in which the old code
					// rejected an approver SEND_BACK; keep that result for determinism.
					return fmt.Errorf("unsupported approver decision %q (approver may only APPROVE or REJECT)", approvalPayload.Decision)
				}
				logger.Info("WF-NFS-002: approver sent back for missing documents", "requestID", input.RequestID, "by", approvalPayload.ApprovedBy)
				outcome, mdErr := runMissingDocumentsStage(ctx, missingDocsStageInput{
					RequestID:    input.RequestID,
					TicketNumber: input.TicketNumber,
					CustomerID:   input.CustomerID,
					RequestType:  "ADDRESS_CHANGE",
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
						logger.Info("WF-NFS-002: withdrawal during data entry after send-back — exiting", "requestID", input.RequestID)
						return nil
					}
					break approverPass // data entry submitted → QC (PENDING_QC)
				default:
					logger.Info("WF-NFS-002: request withdrawn while waiting for documents — exiting", "requestID", input.RequestID)
					return nil
				}

			default:
				// The approver may APPROVE, REJECT or SEND_BACK (missing documents).
				return fmt.Errorf("unsupported approver decision %q (approver may only APPROVE, REJECT or SEND_BACK)", approvalPayload.Decision)
			}
		}
	}
}

// strPtr is a helper to convert string literal to *string.
func strPtr(s string) *string { return &s }

// mustMarshalJSON marshals v to JSON, returning nil on error.
// func mustMarshalJSON(v interface{}) json.RawMessage {
// 	b, err := json.Marshal(v)
// 	if err != nil {
// 		return nil
// 	}
// 	return b
// }
