// Package handler — Policy Assignment / Re-assignment NFS journey
// (migration 045).
//
// The customer portal used to post assignment / re-assignment requests
// straight to Policy Management (POST /beimspolicymgmt/api/v1/assignments).
// They are now fronted by this service so the request is gated by the same
// sequential two-factor step as the billing change — mobile OTP, then email
// OTP, both delivered to the customer's registered contacts — before the very
// same payload is forwarded to Policy Management by the workflow:
//
//	POST /nfs/assignment/initiate              → CREATED, mobile OTP sent
//	POST /nfs/assignment/:request_id/confirm   → submit OTP for the current step
//	GET  /nfs/assignment/:request_id/status    → status + 2FA step
//	POST /nfs/otp/:request_id/resend-otp       → (generic) resend current OTP
//
// Flow: CREATED ──(mobile OTP)──(email OTP)──► ApplyAssignment ──► COMPLETED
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
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// Assignment variants accepted on assignment_type and the Policy Management
// request_meta.service_type each maps to.
const (
	AssignmentTypeAbsolute     = "ABSOLUTE"
	AssignmentTypeReassignment = "REASSIGNMENT"

	assignmentServiceTypeAssignment   = "ASSIGNMENT"
	assignmentServiceTypeReassignment = "REASSIGNMENT"
)

// assignmentApplyWait is how long the confirm endpoint waits for the workflow
// to finish applying the assignment in Policy Management after the final OTP,
// so the portal can show the real outcome instead of "being applied" where
// possible.
const assignmentApplyWait = billingApplyWait

// AssignmentHandler handles HTTP endpoints for the assignment journey.
type AssignmentHandler struct {
	*serverHandler.Base

	srRepo     *repo.ServiceRequestRepository
	custRepo   *repo.CustomerRepository
	policyRepo *repo.PolicyLookupRepository
	tc         client.Client
	cfg        *config.Config
}

// NewAssignmentHandler constructs the handler and wires dependencies via Uber FX.
func NewAssignmentHandler(
	srRepo *repo.ServiceRequestRepository,
	custRepo *repo.CustomerRepository,
	policyRepo *repo.PolicyLookupRepository,
	tc client.Client,
	cfg *config.Config,
) *AssignmentHandler {
	base := serverHandler.New("Assignment").
		SetPrefix("/v1").
		AddPrefix("")
	return &AssignmentHandler{
		Base:       base,
		srRepo:     srRepo,
		custRepo:   custRepo,
		policyRepo: policyRepo,
		tc:         tc,
		cfg:        cfg,
	}
}

// Routes registers all assignment HTTP routes.
func (h *AssignmentHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/assignment/initiate", h.InitiateAssignment).Name("Initiate Policy Assignment").UserId("customer_id").
			DependsOn(port.PolicyMgmtVerify(h.cfg), port.MasterDataOfficeDetails(h.cfg)),
		serverRoute.POST("/cp/nfs/assignment/initiate", h.InitiateAssignment).Name("Initiate Policy Assignment (CP)").UserId("customer_id").
			DependsOn(port.PolicyMgmtVerify(h.cfg), port.MasterDataOfficeDetails(h.cfg)),
		serverRoute.POST("/ap/nfs/assignment/initiate", h.InitiateAssignment).Name("Initiate Policy Assignment (AP)").UserId("customer_id").
			DependsOn(port.PolicyMgmtVerify(h.cfg), port.MasterDataOfficeDetails(h.cfg)),
		serverRoute.POST("/cg/nfs/assignment/initiate", h.InitiateAssignment).Name("Initiate Policy Assignment (CG)").UserId("customer_id").
			DependsOn(port.PolicyMgmtVerify(h.cfg), port.MasterDataOfficeDetails(h.cfg)),
		serverRoute.POST("/nfs/assignment/:request_id/confirm", h.ConfirmAssignment).Name("Confirm Policy Assignment OTP").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtAssignment(h.cfg)),
		serverRoute.POST("/cp/nfs/assignment/:request_id/confirm", h.ConfirmAssignment).Name("Confirm Policy Assignment OTP (CP)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtAssignment(h.cfg)),
		serverRoute.POST("/ap/nfs/assignment/:request_id/confirm", h.ConfirmAssignment).Name("Confirm Policy Assignment OTP (AP)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtAssignment(h.cfg)),
		serverRoute.POST("/cg/nfs/assignment/:request_id/confirm", h.ConfirmAssignment).Name("Confirm Policy Assignment OTP (CG)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.PolicyMgmtAssignment(h.cfg)),
		serverRoute.GET("/nfs/assignment/:request_id/status", h.AssignmentStatus).Name("Policy Assignment Status"),
		serverRoute.GET("/cp/nfs/assignment/:request_id/status", h.AssignmentStatus).Name("Policy Assignment Status (CP)"),
		serverRoute.GET("/ap/nfs/assignment/:request_id/status", h.AssignmentStatus).Name("Policy Assignment Status (AP)"),
		serverRoute.GET("/cg/nfs/assignment/:request_id/status", h.AssignmentStatus).Name("Policy Assignment Status (CG)"),
	}
}

// assignmentServiceType maps the assignment variant to Policy Management's
// request_meta.service_type.
func assignmentServiceType(assignmentType string) string {
	if assignmentType == AssignmentTypeReassignment {
		return assignmentServiceTypeReassignment
	}
	return assignmentServiceTypeAssignment
}

// assignmentPolicyMgmtPayload is the exact body forwarded to Policy
// Management — the request minus the customer_id / channel envelope this
// service consumes. Field order and names follow the contract the portal used
// to send directly.
type assignmentPolicyMgmtPayload struct {
	RequestMeta         AssignmentRequestMeta   `json:"request_meta"`
	PolicyDetails       AssignmentPolicyDetails `json:"policy_details"`
	ServiceData         AssignmentServiceData   `json:"service_data"`
	Documents           []AssignmentDocument    `json:"documents"`
	MissingDocumentFlag bool                    `json:"missing_document_flag"`
	MissingDocuments    []AssignmentDocument    `json:"missing_documents"`
	AssigneeName        string                  `json:"assignee_name"`
	AssigneeType        string                  `json:"assignee_type"`
	AssignmentType      string                  `json:"assignment_type"`
	// Policy Management binds assignor_id / assignee_id as numbers (customer
	// ids) and missing_documents as document objects; any other JSON type
	// fails its binding ("Malformed request").
	AssignorID         int64  `json:"assignor_id"`
	AssigneeID         *int64 `json:"assignee_id,omitempty"`
	AssignorCustomerID int64  `json:"assignor_customer_id"`
}

// assignmentPartyID returns s as a positive customer id, or 0 when it is
// blank or not a positive number.
func assignmentPartyID(s string) int64 {
	id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// assignmentMissingDocuments turns the portal's list of missing document types
// into the document objects Policy Management expects.
func assignmentMissingDocuments(types []string) []AssignmentDocument {
	out := make([]AssignmentDocument, 0, len(types))
	for _, t := range types {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, AssignmentDocument{DocumentType: t, Submitted: false, Status: "MISSING"})
		}
	}
	return out
}

// policyMgmtPayload builds the body forwarded to Policy Management. The
// request_meta envelope is re-stamped from the validated fields (service_type,
// request_channel, created_by, timestamp) so the caller cannot submit on
// behalf of another customer; everything else is passed through unchanged.
func (r InitiateAssignmentRequest) policyMgmtPayload(now time.Time) json.RawMessage {
	customerIDStr := strconv.FormatInt(r.CustomerID, 10)

	meta := r.RequestMeta
	meta.ServiceType = assignmentServiceType(r.AssignmentType)
	meta.RequestChannel = r.Channel
	meta.CreatedBy = r.CustomerID
	if strings.TrimSpace(meta.Timestamp) == "" {
		meta.Timestamp = now.UTC().Format(time.RFC3339)
	}
	meta.Remarks = strings.TrimSpace(meta.Remarks)
	if meta.Remarks == "" {
		label := "Assignment"
		if r.AssignmentType == AssignmentTypeReassignment {
			label = "Reassignment"
		}
		meta.Remarks = fmt.Sprintf("%s Customer Portal %s submission", r.Channel, label)
	}
	// The portal sends 0 when no office was selected; Policy Management treats
	// the fields as optional, so drop zero values rather than forward them.
	if meta.OfficeID != nil && *meta.OfficeID <= 0 {
		meta.OfficeID = nil
		meta.OfficeName = ""
	}
	if meta.IndexingOfficeID != nil && *meta.IndexingOfficeID <= 0 {
		meta.IndexingOfficeID = nil
	}

	details := r.PolicyDetails
	details.PolicyNumber = strings.TrimSpace(details.PolicyNumber)
	if strings.TrimSpace(details.CustomerID) == "" {
		details.CustomerID = customerIDStr
	}

	documents := r.Documents
	if documents == nil {
		documents = []AssignmentDocument{}
	}
	missing := assignmentMissingDocuments(r.MissingDocuments)

	// The assignor is the policyholder raising the request: a numeric
	// assignor_id from the portal is kept, anything else (blank, a UUID) falls
	// back to the customer id. assignee_id is sent only when it is a numeric
	// customer id; otherwise Policy Management generates one.
	assignorID := assignmentPartyID(r.AssignorID)
	if assignorID == 0 {
		assignorID = r.CustomerID
	}
	var assigneeID *int64
	if id := assignmentPartyID(r.AssigneeID); id > 0 {
		assigneeID = &id
	}

	pmAssignmentType := r.AssignmentType
	if r.AssignmentType == AssignmentTypeReassignment {
		pmAssignmentType = "NONE"
	}

	raw, _ := json.Marshal(assignmentPolicyMgmtPayload{
		RequestMeta:         meta,
		PolicyDetails:       details,
		ServiceData:         r.ServiceData,
		Documents:           documents,
		MissingDocumentFlag: r.MissingDocumentFlag,
		MissingDocuments:    missing,
		AssigneeName:        strings.TrimSpace(r.AssigneeName),
		AssigneeType:        strings.ToLower(strings.TrimSpace(r.AssigneeType)),
		AssignmentType:      pmAssignmentType,
		AssignorID:          assignorID,
		AssigneeID:          assigneeID,
		AssignorCustomerID:  r.CustomerID,
	})
	return raw
}

// ─── initiate ─────────────────────────────────────────────────────────────────

// InitiateAssignment validates the request, parks the Policy Management payload
// on a new service request and starts the two-factor workflow, which
// immediately sends the mobile OTP.
func (h *AssignmentHandler) InitiateAssignment(
	sctx *serverRoute.Context,
	req InitiateAssignmentRequest,
) (*resp.AssignmentResponse, error) {
	if strings.TrimSpace(req.Channel) == "" {
		req.Channel = "CP"
	}
	requestType := constants.RequestTypePolicyAssignment
	policyNumber := strings.TrimSpace(req.PolicyDetails.PolicyNumber)
	assigneeName := strings.TrimSpace(req.AssigneeName)

	// Customer must exist.
	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "InitiateAssignment: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	// Both factors need a destination: registered mobile AND email.
	mobile, email, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateAssignment: failed to fetch contact for customer %d: %v", req.CustomerID, err)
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
		log.Error(sctx.Ctx, "InitiateAssignment: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending request exists: %s. Complete or withdraw it first", existingTicket)}
	}

	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, requestType)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateAssignment: ticket number generation failed: %v", err)
		return nil, err
	}

	// Park the Policy Management payload on the request (applied after 2FA).
	pmPayload := req.policyMgmtPayload(time.Now())
	metaRaw, err := json.Marshal(activities.AssignmentMetadata{
		AssignmentType:    req.AssignmentType,
		PolicyNumber:      policyNumber,
		AssigneeName:      assigneeName,
		AssigneeType:      strings.ToLower(strings.TrimSpace(req.AssigneeType)),
		PolicyMgmtPayload: pmPayload,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal assignment metadata: %w", err)
	}
	metadata := string(metaRaw)
	customerIDStr := strconv.FormatInt(req.CustomerID, 10)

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
		CreatedBy:    customerIDStr,
		Metadata:     &metadata,
	}
	auditNew, _ := json.Marshal(map[string]any{
		"ticket_number":   ticketNumber,
		"assignment_type": req.AssignmentType,
		"policy_number":   policyNumber,
		"assignee_name":   assigneeName,
		"assignee_type":   strings.ToLower(strings.TrimSpace(req.AssigneeType)),
		"channel":         req.Channel,
	})
	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  string(auditNew),
		PerformedByID: customerIDStr,
		Notes:         strPtr("Policy assignment request initiated; awaiting mobile + email OTP"),
	}
	if err := h.srRepo.Create(sctx.Ctx, &sr, &audit); err != nil {
		log.Error(sctx.Ctx, "InitiateAssignment: failed to create service request: %v", err)
		return nil, err
	}

	wfInput := workflows.AssignmentWorkflowInput{
		RequestID:      sr.RequestID,
		TicketNumber:   sr.TicketNumber,
		CustomerID:     req.CustomerID,
		AssignmentType: req.AssignmentType,
		PolicyNumber:   policyNumber,
		Channel:        req.Channel,
		InitiatedBy:    customerIDStr,
	}
	workflowID := workflows.AssignmentWorkflowID(sr.RequestID)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
	if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.AssignmentWorkflow, wfInput); err != nil {
		log.Error(sctx.Ctx, "InitiateAssignment: failed to start AssignmentWorkflow: %v", err)
		return nil, err
	}
	log.Info(sctx.Ctx, "InitiateAssignment: started workflow %s for %s (%s, policy %s)",
		workflowID, sr.RequestID, req.AssignmentType, policyNumber)

	return resp.NewAssignmentResponse(
		port.CreateSuccess, &sr, req.AssignmentType, assigneeName,
		workflows.AssignmentStepWaitingMobileOTP, maskMobile(mobile), "",
		fmt.Sprintf("Policy assignment request created. OTP sent to your registered mobile number %s.", maskMobile(mobile)),
	), nil
}

// assertPolicyOwnership fails closed unless the policy is actively mapped to
// the customer in policy_customer_mapping.
func (h *AssignmentHandler) assertPolicyOwnership(sctx *serverRoute.Context, customerID int64, policyNumber string) error {
	mappings, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, customerID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateAssignment: failed to load policy mappings for customer %d: %v", customerID, err)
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

// ConfirmAssignment submits the OTP for the step in progress. The workflow
// decides which factor it is: first the mobile OTP, then the email OTP. After
// the final factor the handler waits briefly for the Policy Management apply so
// the caller sees the real outcome when it is quick.
func (h *AssignmentHandler) ConfirmAssignment(
	sctx *serverRoute.Context,
	req ConfirmAssignmentRequest,
) (*resp.AssignmentResponse, error) {
	sr, meta, err := h.loadAssignmentRequest(sctx, req.RequestID)
	if err != nil {
		return nil, err
	}
	if sr.Status != constants.RequestStatusCreated {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("OTP verification not allowed for request in status %s", sr.Status)}
	}
	workflowID := workflows.AssignmentWorkflowID(sr.RequestID)

	stepBefore := queryTwoFactorStep(sctx, h.tc, workflowID)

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
		log.Error(sctx.Ctx, "ConfirmAssignment: OTP verification failed in workflow %s: %v", workflowID, err)
		return nil, billingOTPAppError(err)
	}

	stepAfter := queryTwoFactorStep(sctx, h.tc, workflowID)

	// Factor 1 done → factor 2 pending.
	if stepAfter == workflows.AssignmentStepWaitingEmailOTP ||
		(stepAfter == "" && stepBefore == workflows.AssignmentStepWaitingMobileOTP) {
		_, email, _ := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, sr.CustomerID)
		masked := maskEmail(email)
		return resp.NewAssignmentResponse(
			port.UpdateSuccess, sr, meta.AssignmentType, meta.AssigneeName,
			workflows.AssignmentStepWaitingEmailOTP, masked, "",
			fmt.Sprintf("Mobile OTP verified. OTP sent to your registered email id %s.", masked),
		), nil
	}

	// Factor 2 done → wait (briefly) for the Policy Management apply.
	return h.awaitApplyOutcome(sctx, sr, meta, workflowID)
}

// awaitApplyOutcome waits up to assignmentApplyWait for the workflow to finish
// and reports COMPLETED / FAILED, or "being applied" when it takes longer.
func (h *AssignmentHandler) awaitApplyOutcome(
	sctx *serverRoute.Context,
	sr *domain.ServiceRequest,
	meta activities.AssignmentMetadata,
	workflowID string,
) (*resp.AssignmentResponse, error) {
	waitCtx, cancel := context.WithTimeout(sctx.Ctx, assignmentApplyWait)
	defer cancel()

	wfErr := h.tc.GetWorkflow(waitCtx, workflowID, "").Get(waitCtx, nil)
	if wfErr != nil && waitCtx.Err() != nil {
		// Still applying — the caller can poll the status endpoint.
		return resp.NewAssignmentResponse(
			port.UpdateSuccess, sr, meta.AssignmentType, meta.AssigneeName,
			workflows.AssignmentStepApplying, "", "",
			"Two-factor authentication complete. Your assignment request is being applied; track it with your ticket number.",
		), nil
	}

	// Reload the row for the final status + the Policy Management reference
	// ApplyAssignment recorded on the metadata.
	fresh, err := h.srRepo.GetByID(sctx.Ctx, sr.RequestID)
	if err == nil && fresh != nil {
		sr = fresh
		if sr.Metadata != nil && *sr.Metadata != "" {
			var refreshed activities.AssignmentMetadata
			if json.Unmarshal([]byte(*sr.Metadata), &refreshed) == nil {
				meta = refreshed
			}
		}
	}

	if wfErr != nil {
		log.Error(sctx.Ctx, "ConfirmAssignment: workflow %s failed after 2FA: %v", workflowID, wfErr)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: fmt.Sprintf("OTP verified but the assignment request could not be applied: %s. Ticket %s has been marked failed; please retry or contact your nearest post office.", workflowFailureReason(wfErr, activities.ErrAssignmentRejected), sr.TicketNumber),
		}
	}

	return resp.NewAssignmentResponse(
		port.UpdateSuccess, sr, meta.AssignmentType, meta.AssigneeName,
		workflows.AssignmentStepCompleted, "", meta.Reference(),
		fmt.Sprintf("Two-factor authentication complete. Your assignment request %s has been submitted successfully.", sr.TicketNumber),
	), nil
}

// ─── status ───────────────────────────────────────────────────────────────

// AssignmentStatus returns the request status and the 2FA step in progress.
func (h *AssignmentHandler) AssignmentStatus(
	sctx *serverRoute.Context,
	req AssignmentStatusRequest,
) (*resp.AssignmentResponse, error) {
	sr, meta, err := h.loadAssignmentRequest(sctx, req.RequestID)
	if err != nil {
		return nil, err
	}
	step := queryTwoFactorStep(sctx, h.tc, workflows.AssignmentWorkflowID(sr.RequestID))
	if step == "" {
		switch sr.Status {
		case constants.RequestStatusCompleted:
			step = workflows.AssignmentStepCompleted
		case "FAILED", "WITHDRAWN", "REJECTED":
			step = workflows.AssignmentStepFailed
		default:
			step = workflows.AssignmentStepWaitingMobileOTP
		}
	}
	return resp.NewAssignmentResponse(
		port.FetchSuccess, sr, meta.AssignmentType, meta.AssigneeName, step, "", meta.Reference(),
		fmt.Sprintf("Request %s is %s (%s).", sr.TicketNumber, sr.Status, step),
	), nil
}

// ─── helpers ──────────────────────────────────────────────────────────────

// loadAssignmentRequest fetches the request, checks it belongs to this journey
// and decodes the parked metadata (assignment type / assignee for responses).
func (h *AssignmentHandler) loadAssignmentRequest(sctx *serverRoute.Context, requestID string) (*domain.ServiceRequest, activities.AssignmentMetadata, error) {
	var meta activities.AssignmentMetadata
	sr, err := h.srRepo.GetByID(sctx.Ctx, requestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, meta, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", requestID)}
		}
		log.Error(sctx.Ctx, "Assignment: failed to fetch request %s: %v", requestID, err)
		return nil, meta, err
	}
	if sr.RequestType != constants.RequestTypePolicyAssignment {
		return nil, meta, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is not a policy assignment request", requestID)}
	}
	if sr.Metadata != nil && *sr.Metadata != "" {
		_ = json.Unmarshal([]byte(*sr.Metadata), &meta)
	}
	return sr, meta, nil
}

// queryTwoFactorStep reads a workflow's get_2fa_step query; empty when
// unavailable (workflow already closed or query failed). Shared by the OTP
// gated journeys.
func queryTwoFactorStep(sctx *serverRoute.Context, tc client.Client, workflowID string) string {
	q, err := tc.QueryWorkflow(sctx.Ctx, workflowID, "", "get_2fa_step")
	if err != nil || q == nil {
		return ""
	}
	var step string
	_ = q.Get(&step)
	return step
}

// workflowFailureReason extracts the upstream message from a failed workflow
// error chain without leaking Temporal internals. marker is the application
// error type the apply activity raises on a deterministic rejection.
func workflowFailureReason(err error, marker string) string {
	msg := err.Error()
	if idx := strings.Index(msg, marker); idx >= 0 {
		// Application error text follows the type marker in the SDK's message.
		if colon := strings.Index(msg[idx:], ":"); colon >= 0 {
			return strings.TrimSpace(msg[idx+colon+1:])
		}
	}
	parts := strings.Split(msg, ":")
	return strings.TrimSpace(parts[len(parts)-1])
}
