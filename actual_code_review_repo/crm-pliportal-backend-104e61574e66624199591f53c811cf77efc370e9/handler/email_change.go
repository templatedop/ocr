// Package handler provides HTTP handlers for the Customer NFS service.
// Phase: Phase 3 — Email Change
// Handler: EmailChangeHandler — covers email change initiation (WF-NFS-007)
package handler

import (
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/client"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// EmailChangeHandler handles HTTP endpoints for email change.
// WF-NFS-007: OTP-based email change.
type EmailChangeHandler struct {
	*serverHandler.Base

	srRepo      *repo.ServiceRequestRepository
	ecRepo      *repo.EmailChangeRepository
	custRepo    *repo.CustomerRepository
	contactRepo *repo.ContactRepository
	tc          client.Client
	cfg         *config.Config
}

// NewEmailChangeHandler constructs the handler and wires dependencies via Uber FX.
func NewEmailChangeHandler(
	srRepo *repo.ServiceRequestRepository,
	ecRepo *repo.EmailChangeRepository,
	custRepo *repo.CustomerRepository,
	contactRepo *repo.ContactRepository,
	tc client.Client,
	cfg *config.Config,
) *EmailChangeHandler {
	base := serverHandler.New("EmailChange").
		SetPrefix("/v1").
		AddPrefix("")
	return &EmailChangeHandler{
		Base:        base,
		srRepo:      srRepo,
		ecRepo:      ecRepo,
		custRepo:    custRepo,
		contactRepo: contactRepo,
		tc:          tc,
		cfg:         cfg,
	}
}

// Routes registers all email-change HTTP routes.
func (h *EmailChangeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/email-change/initiate", h.InitiateEmailChange).Name("Initiate Email Change").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg)),
		serverRoute.POST("/cp/nfs/email-change/initiate", h.InitiateEmailChange).Name("Initiate Email Change (CP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg)),
		serverRoute.POST("/ap/nfs/email-change/initiate", h.InitiateEmailChange).Name("Initiate Email Change (AP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg)),
		serverRoute.POST("/cg/nfs/email-change/initiate", h.InitiateEmailChange).Name("Initiate Email Change (CG)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg)),
	}
}

// InitiateEmailChange handles POST /nfs/email-change/initiate.
// Creates a service request and starts WF-NFS-007.
func (h *EmailChangeHandler) InitiateEmailChange(
	sctx *serverRoute.Context,
	req InitiateEmailChangeRequest,
) (*resp.EmailChangeInitiateResponse, error) {

	// ------------------------------------------------------------------
	// Validate Office ID
	// ------------------------------------------------------------------
	if req.OfficeID != nil && len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		log.Error(sctx.Ctx, "InitiateEmailChange: office_id must be exactly 8 digits")
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "office_id must be exactly 8 digits",
		}
	}

	// ------------------------------------------------------------------
	// Validate Customer
	// ------------------------------------------------------------------
	customer, err := h.custRepo.FindByCustomerIDWithDetails(
		sctx.Ctx,
		req.CustomerID,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "Customer not found: %d", req.CustomerID)
			return nil, &apierrors.AppError{
				Code:    422,
				Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID),
			}
		}
		return nil, err
	}

	// ------------------------------------------------------------------
	// Validate eKYC
	// ------------------------------------------------------------------
	if req.Channel == "CP" && !customer.Ekyc {
		log.Info(
			sctx.Ctx,
			"InitiateMobileChange: eKYC not completed for customer_id=%d",
			req.CustomerID,
		)

		return nil, &apierrors.AppError{
			Code:    422,
			Message: "Email change is allowed only after eKYC verification. Please visit your nearest CPC (Post Office) to complete eKYC.",
		}
	}

	// ------------------------------------------------------------------
	// Fetch verification contacts
	// ------------------------------------------------------------------
	verificationContacts, err := h.contactRepo.GetVerificationContacts(
		sctx.Ctx,
		req.CustomerID,
	)
	if err != nil {
		log.Error(sctx.Ctx,
			"InitiateEmailChange: failed to fetch verification contacts: %v",
			err,
		)
		return nil, fmt.Errorf("CONTACT_FETCH_FAILED: %w", err)
	}

	// ------------------------------------------------------------------
	// Validate verification method
	// ------------------------------------------------------------------
	switch req.VerificationMethod {

	case "MOBILE":
		if verificationContacts.PrimaryMobile == nil {
			return nil, &apierrors.AppError{
				Code:    422,
				Message: "Primary mobile number is not registered for the customer",
			}
		}

	case "EMAIL":
		if verificationContacts.PrimaryEmail == nil {
			return nil, &apierrors.AppError{
				Code:    422,
				Message: "Primary email address is not registered for the customer",
			}
		}

	default:
		return nil, &apierrors.AppError{
			Code:    400,
			Message: "invalid verification_method",
		}
	}

	// ------------------------------------------------------------------
	// Check duplicate pending request
	// ------------------------------------------------------------------
	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(
		sctx.Ctx,
		req.CustomerID,
		"EMAIL_CHANGE",
	)
	if err != nil {
		return nil, err
	}

	if isDuplicate {
		return nil, &apierrors.AppError{
			Code: 409,
			Message: fmt.Sprintf(
				"pending request exists: %s. Complete or withdraw it first",
				existingTicket,
			),
		}
	}

	// ------------------------------------------------------------------
	// Validate Office ID for Post Office
	// ------------------------------------------------------------------
	if req.Channel == "PostOffice" &&
		(req.OfficeID == nil || *req.OfficeID == 0) {

		return nil, &apierrors.AppError{
			Code:    400,
			Message: "office_id is required when channel is PostOffice",
		}
	}

	// ------------------------------------------------------------------
	// Generate Ticket
	// ------------------------------------------------------------------
	ticketNumber, err := h.srRepo.GenerateTicketNumber(
		sctx.Ctx,
		"EMAIL_CHANGE",
	)
	if err != nil {
		return nil, err
	}

	customerIDStr := strconv.FormatInt(req.CustomerID, 10)
	createdBy := resolveCreatedBy(req.Channel, req.CreatedBy, customerIDStr) // channel=IMS → IMS user

	// ------------------------------------------------------------------
	// Create Service Request
	// ------------------------------------------------------------------
	sr := domain.ServiceRequest{
		RequestID:    uuid.New().String(),
		CustomerID:   req.CustomerID,
		RequestType:  "EMAIL_CHANGE",
		TicketNumber: ticketNumber,
		AuthMethod:   "OTP",
		Status:       "CREATED",
		Channel:      req.Channel,
		OfficeID:     req.OfficeID,
		InitiatedBy:  req.CustomerID,
		CreatedBy:    createdBy,
		PolicyNumber: req.PolicyNumber,
	}

	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","channel":"%s"}`, ticketNumber, req.Channel),
		PerformedByID: createdBy,
		Notes:         strPtr("Email change request created"),
	}

	if err := h.srRepo.Create(sctx.Ctx, &sr, &audit); err != nil {
		return nil, err
	}

	// ------------------------------------------------------------------
	// Create Mobile Change Detail
	// ------------------------------------------------------------------
	emailDetail := domain.EmailChangeDetail{
		DetailID:           uuid.New().String(),
		RequestID:          sr.RequestID,
		OldEmail:           verificationContacts.PrimaryEmail,
		NewEmail:           req.NewEmail,
		VerificationMethod: req.VerificationMethod,
		CreatedBy:          createdBy,
	}

	detailAudit := domain.AuditLog{
		AuditID:    uuid.New().String(),
		RequestID:  sr.RequestID,
		ActionType: "CREATED",
		NewValueJSON: fmt.Sprintf(
			`{
				"verification_method":"%s",
				"new_email":"%s"
			}`,
			req.VerificationMethod,
			req.NewEmail,
		),
		PerformedByID: createdBy,
		Notes:         strPtr("Email change detail created"),
	}

	if err := h.ecRepo.CreateEmailChangeDetail(
		sctx.Ctx,
		&emailDetail,
		&detailAudit,
	); err != nil {
		return nil, err
	}

	// ------------------------------------------------------------------
	// Start Workflow
	// ------------------------------------------------------------------
	wfInput := workflows.EmailChangeWorkflowInput{
		RequestID:          sr.RequestID,
		TicketNumber:       sr.TicketNumber,
		CustomerID:         req.CustomerID,
		PolicyNumber:       req.PolicyNumber,
		VerificationMethod: req.VerificationMethod,
		Channel:            req.Channel,
		InitiatedBy:        customerIDStr,
	}

	workflowID := fmt.Sprintf("nfs-email-%s", sr.RequestID)

	options := client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: workflows.TaskQueue,
	}

	_, err = h.tc.ExecuteWorkflow(
		sctx.Ctx,
		options,
		workflows.EmailChangeWorkflow,
		wfInput,
	)
	if err != nil {
		log.Error(sctx.Ctx,
			"InitiateEmailChange: failed to start workflow: %v",
			err,
		)
		return nil, err
	}

	log.Info(sctx.Ctx,
		"InitiateEmailChange: started workflow %s",
		workflowID,
	)

	// The workflow has only been started. Wait for it to report whether the OTP
	// was really issued, so otp_sent is not claimed when the SMS/mail gateway
	// rejected it.
	sent, err := awaitContactOTP(sctx.Ctx, h.tc, "InitiateEmailChange", workflowID)
	if err != nil {
		return nil, err
	}

	r := resp.NewEmailChangeInitiateResponse(&sr)
	r.Data.OTPSent = sent
	return r, nil
}
