// Package handler — Billing Method / Billing Frequency change NFS journey
// (migration 044).
//
// The customer portal used to post these changes straight to Policy
// Management. They are now fronted by this service so the change is gated by a
// sequential two-factor step — mobile OTP, then email OTP, both delivered to the
// customer's registered contacts — before the very same payload is forwarded
// to Policy Management by the workflow:
//
//	POST /nfs/billing-change/initiate              → CREATED, mobile OTP sent
//	POST /nfs/billing-change/:request_id/confirm   → submit OTP for the current step
//	GET  /nfs/billing-change/:request_id/status    → status + 2FA step
//	POST /nfs/otp/:request_id/resend-otp           → (generic) resend current OTP
//
// Flow: CREATED ──(mobile OTP)──(email OTP)──► ApplyBillingChange ──► COMPLETED
//
//	└─ window expired / attempts exhausted / apply rejected ─► FAILED
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/client"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/activities"
	apiclient "customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// billingApplyWait is how long the confirm endpoint waits for the workflow to
// finish applying the change in Policy Management after the final OTP, so the
// portal can show the real outcome instead of "being applied" where possible.
const billingApplyWait = 20 * time.Second

// BillingChangeHandler handles HTTP endpoints for the billing change journey.
type BillingChangeHandler struct {
	*serverHandler.Base

	srRepo     *repo.ServiceRequestRepository
	custRepo   *repo.CustomerRepository
	policyRepo *repo.PolicyLookupRepository
	tc         client.Client
	cfg        *config.Config
}

// NewBillingChangeHandler constructs the handler and wires dependencies via Uber FX.
func NewBillingChangeHandler(
	srRepo *repo.ServiceRequestRepository,
	custRepo *repo.CustomerRepository,
	policyRepo *repo.PolicyLookupRepository,
	tc client.Client,
	cfg *config.Config,
) *BillingChangeHandler {
	base := serverHandler.New("BillingChange").
		SetPrefix("/v1").
		AddPrefix("")
	return &BillingChangeHandler{
		Base:       base,
		srRepo:     srRepo,
		custRepo:   custRepo,
		policyRepo: policyRepo,
		tc:         tc,
		cfg:        cfg,
	}
}

// Routes registers all billing-change HTTP routes.
func (h *BillingChangeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/billing-change/initiate", h.InitiateBillingChange).Name("Initiate Billing Change").UserId("created_by").
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
		serverRoute.POST("/cp/nfs/billing-change/initiate", h.InitiateBillingChange).Name("Initiate Billing Change (CP)").UserId("created_by").
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
		serverRoute.POST("/ap/nfs/billing-change/initiate", h.InitiateBillingChange).Name("Initiate Billing Change (AP)").UserId("created_by").
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
		serverRoute.POST("/cg/nfs/billing-change/initiate", h.InitiateBillingChange).Name("Initiate Billing Change (CG)").UserId("created_by").
			DependsOn(port.PolicyMgmtVerify(h.cfg)),
		serverRoute.POST("/nfs/billing-change/:request_id/confirm", h.ConfirmBillingChange).Name("Confirm Billing Change OTP").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtBillingMethod(h.cfg), port.PolicyMgmtBillingFrequency(h.cfg)),
		serverRoute.POST("/cp/nfs/billing-change/:request_id/confirm", h.ConfirmBillingChange).Name("Confirm Billing Change OTP (CP)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtBillingMethod(h.cfg), port.PolicyMgmtBillingFrequency(h.cfg)),
		serverRoute.POST("/ap/nfs/billing-change/:request_id/confirm", h.ConfirmBillingChange).Name("Confirm Billing Change OTP (AP)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtBillingMethod(h.cfg), port.PolicyMgmtBillingFrequency(h.cfg)),
		serverRoute.POST("/cg/nfs/billing-change/:request_id/confirm", h.ConfirmBillingChange).Name("Confirm Billing Change OTP (CG)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtBillingMethod(h.cfg), port.PolicyMgmtBillingFrequency(h.cfg)),
		serverRoute.GET("/nfs/billing-change/:request_id/status", h.BillingChangeStatus).Name("Billing Change Status"),
		serverRoute.GET("/cp/nfs/billing-change/:request_id/status", h.BillingChangeStatus).Name("Billing Change Status (CP)"),
		serverRoute.GET("/ap/nfs/billing-change/:request_id/status", h.BillingChangeStatus).Name("Billing Change Status (AP)"),
		serverRoute.GET("/cg/nfs/billing-change/:request_id/status", h.BillingChangeStatus).Name("Billing Change Status (CG)"),
	}
}

// requestTypeForBillingChange maps the change type to the NFS request type.
func requestTypeForBillingChange(changeType string) (string, error) {
	switch changeType {
	case apiclient.BillingChangeTypeMethod:
		return constants.RequestTypeBillingMethodChange, nil
	case apiclient.BillingChangeTypeFrequency:
		return constants.RequestTypeBillingFrequencyChange, nil
	default:
		return "", &apierrors.AppError{Code: 422, Message: "change_type must be BILLING_METHOD or BILLING_FREQUENCY"}
	}
}

// billingChangeTypeOf recovers the change type from the request row.
func billingChangeTypeOf(sr *domain.ServiceRequest) string {
	switch sr.RequestType {
	case constants.RequestTypeBillingMethodChange:
		return apiclient.BillingChangeTypeMethod
	case constants.RequestTypeBillingFrequencyChange:
		return apiclient.BillingChangeTypeFrequency
	}
	return ""
}

// policyMgmtPayload builds the exact body forwarded to Policy Management. It
// is the contract the portal used to send directly (docs/NFS_BILLING_CHANGE.md
// in plicustomerportal-frontend), so nothing is re-mapped downstream.
func (r InitiateBillingChangeRequest) policyMgmtPayload() (json.RawMessage, string) {
	// created_by mirrors the service request's created_by: the caller's
	// created_by when given, else the customer id.
	createdBy := r.CustomerID
	if r.CreatedBy != nil && *r.CreatedBy > 0 {
		createdBy = *r.CreatedBy
	}
	// Policy Management binds created_by as a string and pincode as a number;
	// any other JSON type fails its binding ("Malformed request").
	body := map[string]any{
		"policy_number": strings.TrimSpace(r.PolicyNumber),
		"channel":       r.Channel,
		"created_by":    strconv.FormatInt(createdBy, 10),
	}
	requested := ""
	if r.ChangeType == apiclient.BillingChangeTypeMethod {
		requested = r.RequestedMethod
		body["requested_method"] = r.RequestedMethod
		if r.RequestedMethod == "PAY_RECOVERY" && r.PayRecoveryCategory != "" {
			body["pay_recovery_category"] = r.PayRecoveryCategory
		}
		if r.OrganizationName != "" {
			body["organization_name"] = r.OrganizationName
		}
		if r.EmployeeID != nil {
			body["employee_id"] = *r.EmployeeID
		}
		if r.GroupCode != "" {
			body["group_code"] = r.GroupCode
		}
	} else {
		requested = r.RequestedFrequency
		body["requested_frequency"] = r.RequestedFrequency
	}
	if r.EmployerCode != "" {
		body["employer_code"] = r.EmployerCode
	}
	if r.IndexingOfficeID != nil {
		body["indexing_office_id"] = *r.IndexingOfficeID
	}
	if r.CPCOfficeID != nil {
		body["cpc_office_id"] = *r.CPCOfficeID
	}
	if pin, err := strconv.ParseInt(strings.TrimSpace(r.Pincode), 10, 64); err == nil && pin > 0 {
		body["pincode"] = pin
	}
	if r.Remarks != nil && strings.TrimSpace(*r.Remarks) != "" {
		body["remarks"] = strings.TrimSpace(*r.Remarks)
	}
	raw, _ := json.Marshal(body)
	return raw, requested
}

// ─── initiate ─────────────────────────────────────────────────────────────────

// InitiateBillingChange validates the request, parks the Policy Management
// payload on a new service request and starts the two-factor workflow, which
// immediately sends the mobile OTP.
func (h *BillingChangeHandler) InitiateBillingChange(
	sctx *serverRoute.Context,
	req InitiateBillingChangeRequest,
) (*resp.BillingChangeResponse, error) {
	requestType, err := requestTypeForBillingChange(req.ChangeType)
	if err != nil {
		return nil, err
	}

	// Shape validation per change type.
	switch req.ChangeType {
	case apiclient.BillingChangeTypeMethod:
		if req.RequestedMethod == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "requested_method is required for BILLING_METHOD (CASH or PAY_RECOVERY)"}
		}
		// Policy Management refuses PAY_RECOVERY without these two; check them
		// here so the customer is not sent through both OTPs first.
		if req.RequestedMethod == "PAY_RECOVERY" {
			if strings.TrimSpace(req.EmployerCode) == "" {
				return nil, &apierrors.AppError{Code: 422, Message: "employer_code is required when requested_method is PAY_RECOVERY"}
			}
			if req.PayRecoveryCategory == "" {
				return nil, &apierrors.AppError{Code: 422, Message: "pay_recovery_category is required when requested_method is PAY_RECOVERY (DOP, SP_GROUP or OTHER)"}
			}
		}
	case apiclient.BillingChangeTypeFrequency:
		if req.RequestedFrequency == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "requested_frequency is required for BILLING_FREQUENCY"}
		}
	}
	policyNumber := strings.TrimSpace(req.PolicyNumber)

	// Customer must exist.
	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "InitiateBillingChange: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	// Both factors need a destination: registered mobile AND email.
	mobile, email, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateBillingChange: failed to fetch contact for customer %d: %v", req.CustomerID, err)
		return nil, err
	}
	if strings.TrimSpace(mobile) == "" {
		return nil, &apierrors.AppError{Code: 422, Message: "Registered mobile number is not available. Please update your mobile number and try again."}
	}
	if strings.TrimSpace(email) == "" {
		return nil, &apierrors.AppError{Code: 422, Message: "Email address is not available. Please update the email address and try again."}
	}

	// Policy must be mapped to this customer (fail closed).
	if err := h.assertPolicyOwnership(sctx, req.CustomerID, policyNumber); err != nil {
		return nil, err
	}

	// VR-NFS-015: one active request per customer per type.
	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.CustomerID, requestType)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateBillingChange: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending request exists: %s. Complete or withdraw it first", existingTicket)}
	}

	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, requestType)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateBillingChange: ticket number generation failed: %v", err)
		return nil, err
	}

	// Park the Policy Management payload on the request (applied after 2FA).
	pmPayload, requestedValue := req.policyMgmtPayload()
	metaRaw, err := json.Marshal(activities.BillingChangeMetadata{
		ChangeType:        req.ChangeType,
		PolicyNumber:      policyNumber,
		RequestedValue:    requestedValue,
		PolicyMgmtPayload: pmPayload,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal billing change metadata: %w", err)
	}
	metadata := string(metaRaw)
	customerIDStr := strconv.FormatInt(req.CustomerID, 10)
	createdBy := customerIDStr
	if req.CreatedBy != nil && *req.CreatedBy > 0 {
		createdBy = strconv.FormatInt(*req.CreatedBy, 10)
	}

	sr := domain.ServiceRequest{
		RequestID:    uuid.New().String(),
		TicketNumber: ticketNumber,
		CustomerID:   req.CustomerID,
		PolicyNumber: &policyNumber,
		RequestType:  requestType,
		AuthMethod:   "OTP",
		Status:       constants.RequestStatusCreated,
		Channel:      req.Channel,
		InitiatedBy:  req.CustomerID,
		CreatedBy:    createdBy,
		Metadata:     &metadata,
	}
	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","change_type":"%s","policy_number":"%s","requested_value":"%s","channel":"%s"}`, ticketNumber, req.ChangeType, policyNumber, requestedValue, req.Channel),
		PerformedByID: createdBy,
		Notes:         strPtr("Billing change request initiated; awaiting mobile + email OTP"),
	}
	if err := h.srRepo.Create(sctx.Ctx, &sr, &audit); err != nil {
		log.Error(sctx.Ctx, "InitiateBillingChange: failed to create service request: %v", err)
		return nil, err
	}

	wfInput := workflows.BillingChangeWorkflowInput{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   req.CustomerID,
		ChangeType:   req.ChangeType,
		PolicyNumber: policyNumber,
		Channel:      req.Channel,
		InitiatedBy:  customerIDStr,
	}
	workflowID := workflows.BillingWorkflowID(sr.RequestID)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
	if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.BillingChangeWorkflow, wfInput); err != nil {
		log.Error(sctx.Ctx, "InitiateBillingChange: failed to start BillingChangeWorkflow: %v", err)
		return nil, err
	}
	log.Info(sctx.Ctx, "InitiateBillingChange: started workflow %s for %s (%s, policy %s)",
		workflowID, sr.RequestID, req.ChangeType, policyNumber)

	return resp.NewBillingChangeResponse(
		port.CreateSuccess, &sr, req.ChangeType,
		workflows.BillingStepWaitingMobileOTP, maskMobile(mobile), "",
		fmt.Sprintf("Billing change request created. OTP sent to your registered mobile number %s.", maskMobile(mobile)),
	), nil
}

// assertPolicyOwnership fails closed unless the policy is actively mapped to
// the customer in policy_customer_mapping.
func (h *BillingChangeHandler) assertPolicyOwnership(sctx *serverRoute.Context, customerID int64, policyNumber string) error {
	mappings, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, customerID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateBillingChange: failed to load policy mappings for customer %d: %v", customerID, err)
		return err
	}
	want := strings.ToUpper(strings.TrimSpace(policyNumber))
	for _, m := range mappings {
		if strings.ToUpper(strings.TrimSpace(m.PolicyNumber)) == want {
			return nil
		}
	}
	return &apierrors.AppError{Code: 403, Message: fmt.Sprintf("Policy %s is not linked to this customer", policyNumber)}
}

// ─── confirm (both factors) ────────────────────────────────────────────────

// ConfirmBillingChange submits the OTP for the step in progress. The workflow
// decides which factor it is: first the mobile OTP, then the email OTP. After
// the final factor the handler waits briefly for the Policy Management apply so
// the caller sees the real outcome when it is quick.
func (h *BillingChangeHandler) ConfirmBillingChange(
	sctx *serverRoute.Context,
	req ConfirmBillingChangeRequest,
) (*resp.BillingChangeResponse, error) {
	sr, err := h.loadBillingRequest(sctx, req.RequestID)
	if err != nil {
		return nil, err
	}
	if sr.Status != constants.RequestStatusCreated {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("OTP verification not allowed for request in status %s", sr.Status)}
	}
	workflowID := workflows.BillingWorkflowID(sr.RequestID)
	changeType := billingChangeTypeOf(sr)

	stepBefore := h.queryStep(sctx, workflowID)

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   workflowID,
		UpdateName:   workflows.UpdateSubmitOTP,
		Args:         []any{workflows.OTPSignalPayload{OTP: req.OTP, CustomerID: sr.CustomerID, UpdatedBy: resolveUpdatedBy(sr.Channel, req.UpdatedBy, sr.CustomerID), Authorization: callerAuthorization(sctx.Ctx)}},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	var verified bool
	if err == nil {
		err = updateHandle.Get(sctx.Ctx, &verified)
	}
	if err != nil {
		log.Error(sctx.Ctx, "ConfirmBillingChange: OTP verification failed in workflow %s: %v", workflowID, err)
		return nil, billingOTPAppError(err)
	}

	stepAfter := h.queryStep(sctx, workflowID)

	// Factor 1 done → factor 2 pending.
	if stepAfter == workflows.BillingStepWaitingEmailOTP ||
		(stepAfter == "" && stepBefore == workflows.BillingStepWaitingMobileOTP) {
		_, email, _ := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, sr.CustomerID)
		masked := maskEmail(email)
		return resp.NewBillingChangeResponse(
			port.UpdateSuccess, sr, changeType,
			workflows.BillingStepWaitingEmailOTP, masked, "",
			fmt.Sprintf("Mobile OTP verified. OTP sent to your registered email id %s.", masked),
		), nil
	}

	// Factor 2 done → wait (briefly) for the Policy Management apply.
	return h.awaitApplyOutcome(sctx, sr, changeType, workflowID)
}

// awaitApplyOutcome waits up to billingApplyWait for the workflow to finish and
// reports COMPLETED / FAILED, or "being applied" when it takes longer.
func (h *BillingChangeHandler) awaitApplyOutcome(
	sctx *serverRoute.Context,
	sr *domain.ServiceRequest,
	changeType, workflowID string,
) (*resp.BillingChangeResponse, error) {
	waitCtx, cancel := context.WithTimeout(sctx.Ctx, billingApplyWait)
	defer cancel()

	wfErr := h.tc.GetWorkflow(waitCtx, workflowID, "").Get(waitCtx, nil)
	if wfErr != nil && waitCtx.Err() != nil {
		// Still applying — the caller can poll the status endpoint.
		return resp.NewBillingChangeResponse(
			port.UpdateSuccess, sr, changeType,
			workflows.BillingStepApplying, "", "",
			"Two-factor authentication complete. Your billing change is being applied; track it with your ticket number.",
		), nil
	}

	// Reload the row for the final status + audit-recorded reference.
	fresh, err := h.srRepo.GetByID(sctx.Ctx, sr.RequestID)
	if err == nil && fresh != nil {
		sr = fresh
	}

	if wfErr != nil {
		log.Error(sctx.Ctx, "ConfirmBillingChange: workflow %s failed after 2FA: %v", workflowID, wfErr)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: fmt.Sprintf("OTP verified but the billing change could not be applied: %s. Ticket %s has been marked failed; please retry or contact your nearest post office.", billingFailureReason(wfErr), sr.TicketNumber),
		}
	}

	return resp.NewBillingChangeResponse(
		port.UpdateSuccess, sr, changeType,
		workflows.BillingStepCompleted, "", "",
		fmt.Sprintf("Two-factor authentication complete. Your billing change request %s has been submitted successfully.", sr.TicketNumber),
	), nil
}

// ─── status ───────────────────────────────────────────────────────────────

// BillingChangeStatus returns the request status and the 2FA step in progress.
func (h *BillingChangeHandler) BillingChangeStatus(
	sctx *serverRoute.Context,
	req BillingChangeStatusRequest,
) (*resp.BillingChangeResponse, error) {
	sr, err := h.loadBillingRequest(sctx, req.RequestID)
	if err != nil {
		return nil, err
	}
	step := h.queryStep(sctx, workflows.BillingWorkflowID(sr.RequestID))
	if step == "" {
		switch sr.Status {
		case constants.RequestStatusCompleted:
			step = workflows.BillingStepCompleted
		case "FAILED", "WITHDRAWN", "REJECTED":
			step = workflows.BillingStepFailed
		default:
			step = workflows.BillingStepWaitingMobileOTP
		}
	}
	return resp.NewBillingChangeResponse(
		port.FetchSuccess, sr, billingChangeTypeOf(sr), step, "", "",
		fmt.Sprintf("Request %s is %s (%s).", sr.TicketNumber, sr.Status, step),
	), nil
}

// ─── helpers ──────────────────────────────────────────────────────────────

// loadBillingRequest fetches the request and checks it belongs to this journey.
func (h *BillingChangeHandler) loadBillingRequest(sctx *serverRoute.Context, requestID string) (*domain.ServiceRequest, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, requestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", requestID)}
		}
		log.Error(sctx.Ctx, "BillingChange: failed to fetch request %s: %v", requestID, err)
		return nil, err
	}
	if billingChangeTypeOf(sr) == "" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is not a billing change request", requestID)}
	}
	return sr, nil
}

// queryStep reads the workflow's get_2fa_step query; empty when unavailable
// (workflow already closed or query failed).
func (h *BillingChangeHandler) queryStep(sctx *serverRoute.Context, workflowID string) string {
	q, err := h.tc.QueryWorkflow(sctx.Ctx, workflowID, "", "get_2fa_step")
	if err != nil || q == nil {
		return ""
	}
	var step string
	_ = q.Get(&step)
	return step
}

// billingOTPAppError maps workflow update errors to customer-facing messages,
// mirroring OtpHandler.VerifyOTP.
func billingOTPAppError(err error) *apierrors.AppError {
	msg := err.Error()
	if idx := strings.Index(msg, "Invalid OTP."); idx >= 0 {
		return &apierrors.AppError{Code: 400, Message: msg[idx:]}
	}
	if strings.Contains(msg, "maximum OTP attempts exceeded") || strings.Contains(msg, "OTP verification closed") {
		return &apierrors.AppError{Code: 400, Message: "Invalid OTP. Max 3 attempts reached. Request has been rejected."}
	}
	if strings.Contains(msg, "unknown update") || strings.Contains(msg, "workflow execution already completed") || strings.Contains(msg, "not found") {
		return &apierrors.AppError{Code: 422, Message: "OTP verification is not open for this request. Please start a new request."}
	}
	return &apierrors.AppError{Code: 400, Message: "Invalid OTP or OTP verification failed. Please try again."}
}

// billingFailureReason extracts the upstream message from a failed workflow
// error chain without leaking Temporal internals.
func billingFailureReason(err error) string {
	msg := err.Error()
	if idx := strings.Index(msg, activities.ErrBillingChangeRejected); idx >= 0 {
		// Application error text follows the type marker in the SDK's message.
		if colon := strings.Index(msg[idx:], ":"); colon >= 0 {
			return strings.TrimSpace(msg[idx+colon+1:])
		}
	}
	parts := strings.Split(msg, ":")
	return strings.TrimSpace(parts[len(parts)-1])
}

// maskEmail keeps the first and last character of the local part.
func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	parts := strings.Split(email, "@")
	if len(parts) != 2 || parts[0] == "" {
		return "your registered email id"
	}
	id := parts[0]
	if len(id) > 2 {
		id = id[0:1] + strings.Repeat("*", len(id)-2) + id[len(id)-1:]
	}
	return id + "@" + parts[1]
}
