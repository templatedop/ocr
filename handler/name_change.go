// Package handler provides HTTP handlers for the Customer NFS service.
// Phase: Phase 2 — Name Change
// Handler: NameChangeHandler — covers CORE-005..010
//
// WF-NFS-003: Aadhaar name change (CORE-005 with auth_method=AADHAAR + CORE-006)
// WF-NFS-004: Manual name change (CORE-005 with auth_method=MANUAL + CORE-007 + CORE-008)
// WF-NFS-005: Withdrawal (CORE-009 — both address and name change requests)
// Sub-workflow: Missing documents (CORE-010 — BR-NFS-014)
package handler

import (
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"path/filepath"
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
	apiClient "customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

var validNameDocTypes = map[string]bool{
	"GAZETTE_NOTIFICATION":         true,
	"NEWSPAPER_NOTIFICATION":       true,
	"NAME_CHANGE_APPLICATION_FORM": true,
}

// NameChangeHandler handles HTTP endpoints for the name change core journey.
type NameChangeHandler struct {
	*serverHandler.Base

	srRepo     *repo.ServiceRequestRepository
	nameRepo   *repo.NameChangeRepository
	docRepo    *repo.DocumentUploadRepository
	custRepo   *repo.CustomerRepository
	smsClient  *apiClient.SMSClient
	mailClient *apiClient.MailClient
	tc         client.Client
	cfg        *config.Config
}

// NewNameChangeHandler constructs the handler and wires dependencies via Uber FX.
func NewNameChangeHandler(
	srRepo *repo.ServiceRequestRepository,
	nameRepo *repo.NameChangeRepository,
	docRepo *repo.DocumentUploadRepository,
	custRepo *repo.CustomerRepository,
	smsClient *apiClient.SMSClient,
	mailClient *apiClient.MailClient,
	tc client.Client,
	cfg *config.Config,
) *NameChangeHandler {
	base := serverHandler.New("NameChange").
		SetPrefix("/v1").
		AddPrefix("")
	return &NameChangeHandler{
		Base:       base,
		srRepo:     srRepo,
		nameRepo:   nameRepo,
		docRepo:    docRepo,
		custRepo:   custRepo,
		smsClient:  smsClient,
		mailClient: mailClient,
		tc:         tc,
		cfg:        cfg,
	}
}

// Routes registers all name-change HTTP routes.
func (h *NameChangeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/name-change/initiate", h.InitiateNameChange).Name("Initiate Name Change").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/name-change/initiate", h.InitiateNameChange).Name("Initiate Name Change (CP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/name-change/initiate", h.InitiateNameChange).Name("Initiate Name Change (AP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/name-change/initiate", h.InitiateNameChange).Name("Initiate Name Change (CG)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/name-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Name Change OTP").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cp/nfs/name-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Name Change OTP (CP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/ap/nfs/name-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Name Change OTP (AP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cg/nfs/name-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Name Change OTP (CG)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.PUT("/nfs/name-change/:request_id/data-entry", h.DataEntryNameChange).Name("Name Change Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/name-change/:request_id/data-entry", h.DataEntryNameChange).Name("Name Change Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/name-change/:request_id/data-entry", h.DataEntryNameChange).Name("Name Change Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/name-change/:request_id/data-entry", h.DataEntryNameChange).Name("Name Change Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/name-change/:request_id/submit", h.SubmitNameChange).Name("Submit Manual Name Change").UserId("submitted_by"),
		serverRoute.POST("/cp/nfs/name-change/:request_id/submit", h.SubmitNameChange).Name("Submit Manual Name Change (CP)").UserId("submitted_by"),
		serverRoute.POST("/ap/nfs/name-change/:request_id/submit", h.SubmitNameChange).Name("Submit Manual Name Change (AP)").UserId("submitted_by"),
		serverRoute.POST("/cg/nfs/name-change/:request_id/submit", h.SubmitNameChange).Name("Submit Manual Name Change (CG)").UserId("submitted_by"),
		serverRoute.POST("/nfs/name-change/:request_id/qc-review", h.QCReviewNameChange).Name("QC Review Name Change").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/name-change/:request_id/qc-review", h.QCReviewNameChange).Name("QC Review Name Change (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/name-change/:request_id/qc-review", h.QCReviewNameChange).Name("QC Review Name Change (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/name-change/:request_id/qc-review", h.QCReviewNameChange).Name("QC Review Name Change (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/name-change/:request_id/approve", h.ApproveNameChange).Name("CPC Approve Name Change").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/name-change/:request_id/approve", h.ApproveNameChange).Name("CPC Approve Name Change (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/name-change/:request_id/approve", h.ApproveNameChange).Name("CPC Approve Name Change (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/name-change/:request_id/approve", h.ApproveNameChange).Name("CPC Approve Name Change (CG)").UserId("approved_by"),
		serverRoute.POST("/nfs/requests/:request_id/withdraw", h.WithdrawRequest).Name("Withdraw NFS Request").UserId("requested_by"),
		serverRoute.POST("/cp/nfs/requests/:request_id/withdraw", h.WithdrawRequest).Name("Withdraw NFS Request (CP)").UserId("requested_by"),
		serverRoute.POST("/ap/nfs/requests/:request_id/withdraw", h.WithdrawRequest).Name("Withdraw NFS Request (AP)").UserId("requested_by"),
		serverRoute.POST("/cg/nfs/requests/:request_id/withdraw", h.WithdrawRequest).Name("Withdraw NFS Request (CG)").UserId("requested_by"),
		serverRoute.POST("/nfs/requests/:request_id/withdraw/confirm", h.ConfirmWithdrawal2FA).Name("Confirm Withdrawal 2FA").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cp/nfs/requests/:request_id/withdraw/confirm", h.ConfirmWithdrawal2FA).Name("Confirm Withdrawal 2FA (CP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/ap/nfs/requests/:request_id/withdraw/confirm", h.ConfirmWithdrawal2FA).Name("Confirm Withdrawal 2FA (AP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cg/nfs/requests/:request_id/withdraw/confirm", h.ConfirmWithdrawal2FA).Name("Confirm Withdrawal 2FA (CG)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/nfs/requests/ticket/:ticket_number/withdraw", h.WithdrawRequestByTicket).Name("Withdraw NFS Request by Ticket Number").UserId("updated_by"),
		serverRoute.POST("/cp/nfs/requests/ticket/:ticket_number/withdraw", h.WithdrawRequestByTicket).Name("Withdraw NFS Request by Ticket Number (CP)").UserId("updated_by"),
		serverRoute.POST("/ap/nfs/requests/ticket/:ticket_number/withdraw", h.WithdrawRequestByTicket).Name("Withdraw NFS Request by Ticket Number (AP)").UserId("updated_by"),
		serverRoute.POST("/cg/nfs/requests/ticket/:ticket_number/withdraw", h.WithdrawRequestByTicket).Name("Withdraw NFS Request by Ticket Number (CG)").UserId("updated_by"),
		serverRoute.POST("/nfs/requests/ticket/:ticket_number/withdraw/confirm", h.ConfirmWithdrawal2FAByTicket).Name("Confirm Withdrawal 2FA by Ticket Number").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cp/nfs/requests/ticket/:ticket_number/withdraw/confirm", h.ConfirmWithdrawal2FAByTicket).Name("Confirm Withdrawal 2FA by Ticket Number (CP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/ap/nfs/requests/ticket/:ticket_number/withdraw/confirm", h.ConfirmWithdrawal2FAByTicket).Name("Confirm Withdrawal 2FA by Ticket Number (AP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cg/nfs/requests/ticket/:ticket_number/withdraw/confirm", h.ConfirmWithdrawal2FAByTicket).Name("Confirm Withdrawal 2FA by Ticket Number (CG)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/nfs/requests/:request_id/request-documents", h.RequestMissingDocuments).Name("Request Missing Documents").UserId("requested_by"),
		serverRoute.POST("/cp/nfs/requests/:request_id/request-documents", h.RequestMissingDocuments).Name("Request Missing Documents (CP)").UserId("requested_by"),
		serverRoute.POST("/ap/nfs/requests/:request_id/request-documents", h.RequestMissingDocuments).Name("Request Missing Documents (AP)").UserId("requested_by"),
		serverRoute.POST("/cg/nfs/requests/:request_id/request-documents", h.RequestMissingDocuments).Name("Request Missing Documents (CG)").UserId("requested_by"),
		// Missing-documents send-back (migration 053) — name and address change.
		serverRoute.POST("/nfs/requests/:request_id/documents-received", h.DocumentsReceived).Name("Confirm Missing Documents Received").UserId("received_by"),
		serverRoute.POST("/cp/nfs/requests/:request_id/documents-received", h.DocumentsReceived).Name("Confirm Missing Documents Received (CP)").UserId("received_by"),
		serverRoute.POST("/ap/nfs/requests/:request_id/documents-received", h.DocumentsReceived).Name("Confirm Missing Documents Received (AP)").UserId("received_by"),
		serverRoute.POST("/cg/nfs/requests/:request_id/documents-received", h.DocumentsReceived).Name("Confirm Missing Documents Received (CG)").UserId("received_by"),
		serverRoute.GET("/nfs/requests/:request_id/missing-documents", h.ListMissingDocuments).Name("List Missing Documents"),
		serverRoute.GET("/cp/nfs/requests/:request_id/missing-documents", h.ListMissingDocuments).Name("List Missing Documents (CP)"),
		serverRoute.GET("/ap/nfs/requests/:request_id/missing-documents", h.ListMissingDocuments).Name("List Missing Documents (AP)"),
		serverRoute.GET("/cg/nfs/requests/:request_id/missing-documents", h.ListMissingDocuments).Name("List Missing Documents (CG)"),
	}
}

// ─── CORE-005 ─────────────────────────────────────────────────────────────────

func (h *NameChangeHandler) InitiateNameChange(
	sctx *serverRoute.Context,
	req InitiateNameChangeRequest,
) (*resp.NameChangeInitiateResponse, error) {

	if req.OfficeID != nil && len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		log.Error(sctx.Ctx, "InitiateNameChange: office_id must be exactly 8 digits")
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}

	if req.AuthMethod == "MANUAL" && (req.OfficeID == nil || *req.OfficeID == 0) {
		log.Error(sctx.Ctx, "InitiateNameChange: office_id is required for Manual Name change")
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for Manual Name change"}
	}

	// BR-NFS-015: AADHAAR only allowed from Portal and Mobile channels.
	if req.AuthMethod == "AADHAAR" && req.Channel != "IMS" && req.Channel != "CP" && req.Channel != "IMSCPC" {
		log.Error(sctx.Ctx, "InitiateNameChange: AADHAAR not allowed from channel: %s", req.Channel)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Aadhaar auto-approval not available from %s. Use MANUAL method", req.Channel)}
	}

	if req.AuthMethod == "MANUAL" && req.NewName == nil {
		log.Error(sctx.Ctx, "InitiateNameChange: new_name required for MANUAL auth_method")
		return nil, &apierrors.AppError{Code: 422, Message: "new_name is required for MANUAL name change"}
	}
	// NOTE: Documents are NOT uploaded at initiation/indexing anymore. The manual
	// journey creates the request in CREATED, then the operator uploads the
	// supporting documents during the data-entry step
	// (PUT /nfs/name-change/{request_id}/data-entry).

	//validate customer id
	cust, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetCustomerbyID: customer not found: %d", req.CustomerID)
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "GetCustomerbyID: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	// eKYC gate: for the AADHAAR path, the customer MUST have a vaulted UIDAI
	// reference_key and an active email in customer_contact. If either is missing,
	// do NOT create the request at all — fail fast here before any service request
	// row or workflow is created.
	if req.AuthMethod == "AADHAAR" {
		if _, err := h.custRepo.FetchReferenceKey(sctx.Ctx, req.CustomerID); err != nil {
			if errors.Is(err, repo.ErrEKYCNotDone) {
				log.Error(sctx.Ctx, "InitiateNameChange: eKYC not done for customer %d — Aadhaar request not allowed", req.CustomerID)
				return nil, &apierrors.AppError{Code: 422, Message: "eKYC not done: customer not allowed to process the modification request through Aadhaar"}
			}
			log.Error(sctx.Ctx, "InitiateNameChange: failed to fetch reference_key for customer %d: %v", req.CustomerID, err)
			return nil, err
		}
		_, email, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateNameChange: failed to fetch contact for customer %d: %v", req.CustomerID, err)
			return nil, err
		}
		if strings.TrimSpace(email) == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "Email address is not available. Please update the email address and try again, or proceed through CPC."}
		}
	}

	// VR-NFS-015: Duplicate pending request check.
	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.CustomerID, "NAME_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateNameChange: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		log.Error(sctx.Ctx, "InitiateNameChange: duplicate pending request %s for customer %d", existingTicket, req.CustomerID)
		return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending name change request exists: %s. Complete or withdraw it first", existingTicket)}
	}

	// BR-NFS-011: Generate ticket number.
	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "NAME_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateNameChange: ticket number generation failed: %v", err)
		return nil, err
	}

	requestID := newUUID()

	sr, nameDetail := req.ToDomain(ticketNumber, domain.SLADeadline{})
	sr.RequestID = requestID
	customerIDStr := strconv.FormatInt(req.CustomerID, 10)
	sr.InitiatedBy = req.CustomerID
	createdBy := resolveCreatedBy(req.Channel, req.CreatedBy, customerIDStr) // channel=IMS → IMS user
	sr.CreatedBy = createdBy
	nameDetail.RequestID = requestID
	nameDetail.DetailID = uuid.New().String()
	nameDetail.CreatedBy = createdBy

	// Populate old name from customer_master (main table)
	if cust.FirstName != "" {
		nameDetail.OldFirstName = strPtr(cust.FirstName)
	}
	if cust.MiddleName != nil && *cust.MiddleName != "" {
		nameDetail.OldMiddleName = cust.MiddleName
	}
	if cust.LastName != "" {
		nameDetail.OldLastName = strPtr(cust.LastName)
	}

	if req.OfficeID != nil {
		hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateNameChange: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
			return nil, officeLookupAppError(err)
		}
		sr.HOOfficeID = &hoID
	}

	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","auth_method":"%s","channel":"%s"}`, ticketNumber, req.AuthMethod, req.Channel),
		PerformedByID: createdBy,
		IPAddress:     nil,
		Channel:       &req.Channel,
		OfficeID:      req.OfficeID,
		Notes:         strPtr("Name change request initiated"),
	}

	// Documents at request creation (indexing == request creation).
	//   - CP (MANUAL) : documents are MANDATORY at creation (index-with-upload); the
	//                   request then skips data-entry and goes straight to QC.
	//   - IMSCPC / IMS / others : may omit documents here and upload them at the
	//                             data-entry stage instead.
	//   - AADHAAR     : documents are NOT mandatory at creation.
	if req.AuthMethod == "MANUAL" && req.Channel == workflows.ChannelCP && len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required at creation for the CP channel"}
	}

	var createdDocs []domain.DocumentUpload
	if len(req.File) > 0 {
		if req.DocumentType == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "document_type is required when uploading files"}
		}
		if !validNameDocTypes[req.DocumentType] {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q — allowed: GAZETTE_NOTIFICATION, NEWSPAPER_NOTIFICATION, NAME_CHANGE_APPLICATION_FORM", req.DocumentType)}
		}

		mimeTypes := make([]string, 0, len(req.File))
		for _, file := range req.File {
			mimeType, vErr := ValidateUploadDocument(sctx, file)
			if vErr != nil {
				return nil, vErr
			}
			mimeTypes = append(mimeTypes, mimeType)
		}

		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = customerIDStr
		}

		createdDocs = make([]domain.DocumentUpload, 0, len(req.File))
		for i, file := range req.File {
			createdDocs = append(createdDocs, domain.DocumentUpload{
				RequestID:          sr.RequestID,
				DocumentType:       req.DocumentType,
				FileName:           file.Filename,
				FileSizeBytes:      file.Size,
				MimeType:           mimeTypes[i],
				FileURL:            fmt.Sprintf("ecms/nfs/%s/%s", sr.RequestID, file.Filename),
				VerificationStatus: "PENDING",
				UploadedBy:         uploadedBy,
				CreatedBy:          uploadedBy,
				UploadChannel:      sr.Channel,
			})
		}
	}

	docIDs, err := h.srRepo.CreateNameRequestWithDocs(sctx.Ctx, sr, nameDetail, &audit, createdDocs)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateNameChange: failed to create service request: %v", err)
		return nil, err
	}

	// If docs were created, upload them to ECMS
	if len(createdDocs) > 0 && len(docIDs) > 0 {
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = customerIDStr
		}
		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, docIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiateNameChange: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateNameChange: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	wfInput := workflows.NameChangeWorkflowInput{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   req.CustomerID,
		//PolicyNumber: req.PolicyNumber,
		AuthMethod:  req.AuthMethod,
		Channel:     req.Channel,
		OfficeID:    int64Deref(req.OfficeID),
		InitiatedBy: customerIDStr,
		CreatedBy:   createdBy,
		SLADays:     slaDays,
		// Missing-documents timers (migration 053); 0 → 3-day reminder / 7-day withdrawal.
		MissingDocReminderDays: h.cfg.GetInt(constants.MissingDocsConfigReminderDays),
		MissingDocExpiryDays:   h.cfg.GetInt(constants.MissingDocsConfigExpiryDays),
	}

	workflowID := fmt.Sprintf("nfs-name-%s-%s", req.AuthMethod, sr.RequestID)
	options := client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: workflows.TaskQueue,
	}

	var otpSent bool
	var slaDeadline *time.Time
	var status string

	if req.AuthMethod == "AADHAAR" {
		status = "CREATED"
		_, err = h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.AadhaarNameChangeWorkflow, wfInput)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateNameChange: failed to start AadhaarNameChangeWorkflow: %v", err)
			return nil, err
		}
		otpSent = true
		log.Info(sctx.Ctx, "InitiateNameChange: started WF-NFS-003 workflowID=%s", workflowID)
	} else {
		// Manual journey: the request is created in CREATED. For CP, data entry is skipped
		// and it goes straight to QC. For other channels, the workflow moves it to
		// DATA_ENTRY_IN_PROGRESS, awaiting operator data entry before QC.
		status = "CREATED"
		_, err = h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualNameChangeWorkflow, wfInput)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateNameChange: failed to start ManualNameChangeWorkflow: %v", err)
			return nil, err
		}
		dl := time.Now().AddDate(0, 0, slaDays)
		slaDeadline = &dl
		sr.SLADeadline = slaDeadline
		if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, sr.RequestID, dl); err != nil {
			log.Error(sctx.Ctx, "InitiateNameChange: failed to update SLA deadline for %s: %v", sr.RequestID, err)
			return nil, err
		}
		log.Info(sctx.Ctx, "InitiateNameChange: started WF-NFS-004 workflowID=%s slaDeadline=%s", workflowID, dl.Format("2006-01-02"))
	}

	r := resp.NewNameChangeInitiateResponse(sr.RequestID, sr.TicketNumber, sr.RequestType, req.AuthMethod, status, otpSent, slaDeadline, createdDocs)
	if req.AuthMethod == "MANUAL" {
		if req.Channel == workflows.ChannelCP {
			r.Data.Message = "Name change request created. Awaiting QC review."
		} else {
			r.Data.Message = "Name change request created. Awaiting data entry."
		}
	}
	return r, nil
}

// ─── CORE-006 ─────────────────────────────────────────────────────────────────

// VerifyOTPRequest is the generic request used to verify an OTP for any
// customer service request (Name, Mobile, Email, Address, etc.).
//
// TxnID is optional. For Aadhaar-based flows, the workflow resolves the
// transaction internally and the client does not need to provide it.
func (h *NameChangeHandler) VerifyOTP(
	sctx *serverRoute.Context,
	req VerifyOTPRequest,
) (*resp.VerifyOTPResponse, error) {

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "VerifyNameOTP: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{
				Code:    404,
				Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx,
			"VerifyNameOTP: failed to fetch request %s: %v",
			req.RequestID,
			err,
		)
		return nil, err
	}

	if sr.Status != "CREATED" {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("OTP verification not allowed for request in status %s", sr.Status),
		}
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "VerifyNameOTP: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	otpPayload := workflows.OTPSignalPayload{
		OTP:            req.OTPCode,
		OTPReferenceID: req.TxnID,
		CustomerID:     sr.CustomerID,
	}

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   wfID,
		RunID:        wfRunID,
		UpdateName:   workflows.UpdateSubmitOTP,
		Args:         []interface{}{otpPayload},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	if err != nil {
		log.Error(sctx.Ctx, "VerifyNameOTP: failed to submit OTP update to workflow %s: %v", wfID, err)
		return nil, err
	}

	var updateResult bool
	if err := updateHandle.Get(sctx.Ctx, &updateResult); err != nil {
		log.Error(sctx.Ctx, "VerifyNameOTP: OTP verification failed in workflow %s: %v", wfID, err)

		errMsg := err.Error()
		if strings.Contains(errMsg, "Invalid OTP.") {
			idx := strings.Index(errMsg, "Invalid OTP.")
			return nil, &apierrors.AppError{Code: 400, Message: errMsg[idx:]}
		}
		if strings.Contains(errMsg, "maximum OTP attempts exceeded") || strings.Contains(errMsg, "OTP verification closed") {
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP. Max 3 attempts reached. Request has been rejected."}
		}
		if strings.Contains(errMsg, "invalid OTP") || strings.Contains(errMsg, "OTP verification") || strings.Contains(errMsg, "otp-kyc returned status 400") {
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP. Please check and try again."}
		}
		return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP or OTP verification failed. Please try again."}
	}

	log.Info(sctx.Ctx, "VerifyNameOTP: OTP successfully verified in WF-NFS-003 %s for request %s", wfID, req.RequestID)
	return resp.NewVerifyOTPResponse(
		sr.RequestID,
		sr.TicketNumber,
		"IN_PROGRESS",
	), nil
}

// ─── Data Entry (manual name change) ──────────────────────────────────────────

// DataEntryNameChange performs the operator data-entry step for a manual name
// change (WF-NFS-004). The request must be in DATA_ENTRY_IN_PROGRESS (or the
// freshly-created CREATED state, before the workflow's first status update lands).
//
// Flow:
//  1. Parse the multipart payload (office_id + document file(s) + optional name edits).
//  2. Resolve the Head Office id (ho_office_id) from the office-details API using office_id.
//  3. Upload the documents to ECMS and persist the document rows.
//  4. Persist office_id + ho_office_id (and any name edits) on the request.
//  5. Only AFTER the DB is updated, signal the workflow with data_entry_submitted
//     so it advances the request to PENDING_QC.
func (h *NameChangeHandler) DataEntryNameChange(
	sctx *serverRoute.Context,
	req NameChangeDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}
	if !validNameDocTypes[req.DocumentType] {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q — allowed: GAZETTE_NOTIFICATION, NEWSPAPER_NOTIFICATION, NAME_CHANGE_APPLICATION_FORM", req.DocumentType)}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "DataEntryNameChange: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryNameChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	// Data-entry actor → service_request.updated_by + audit_log.performed_by.
	dataEntryBy := resolveDataEntryBy(req.UpdatedBy, req.UploadedBy)
	if dataEntryBy == "" {
		return nil, errDataEntryActorRequired
	}
	if sr.AuthMethod != "MANUAL" {
		return nil, &apierrors.AppError{Code: 422, Message: "data entry is only applicable to MANUAL name change requests"}
	}
	// Missing-documents send-back (migration 053): the documents are first recorded at
	// the post office via documents-received; the workflow then moves the request to
	// DATA_ENTRY_IN_PROGRESS, where their scans are uploaded here before QC.
	if sr.IsAwaitingMissingDocs() {
		return nil, missingDocsNotYetReceivedError(sctx, h.srRepo, sr)
	}
	if sr.Status != "DATA_ENTRY_IN_PROGRESS" && sr.Status != "CREATED" {
		log.Error(sctx.Ctx, "DataEntryNameChange: invalid status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; data entry is only allowed for DATA_ENTRY_IN_PROGRESS requests", req.RequestID, sr.Status)}
	}
	missingDocsScans := sr.IsMissingDocsDataEntry()
	if missingDocsScans {
		if err := checkMissingDocsScanUpload(sctx, h.srRepo, sr, req.DocumentType); err != nil {
			return nil, err
		}
	}

	// Validate each uploaded file (size + mime) before any side effects.
	mimeTypes := make([]string, 0, len(req.File))
	for _, file := range req.File {
		mimeType, vErr := ValidateUploadDocument(sctx, file)
		if vErr != nil {
			return nil, vErr
		}
		mimeTypes = append(mimeTypes, mimeType)
	}

	var hoOfficeID int64
	if sr.HOOfficeID != nil {
		hoOfficeID = *sr.HOOfficeID
	}

	// Build + persist the document rows for the existing request.
	missingDocs, mdErr := resolveDataEntryMissingDocs(sr.RequestType, req.MissingDocuments)
	if mdErr != nil {
		return nil, mdErr
	}
	remarks, rmErr := cleanDataEntryRemarks(req.Remarks)
	if rmErr != nil {
		return nil, rmErr
	}

	createdDocs := make([]domain.DocumentUpload, 0, len(req.File))
	for i, file := range req.File {
		createdDocs = append(createdDocs, domain.DocumentUpload{
			RequestID:          sr.RequestID,
			DocumentType:       req.DocumentType,
			FileName:           file.Filename,
			FileSizeBytes:      file.Size,
			MimeType:           mimeTypes[i],
			FileURL:            fmt.Sprintf("ecms/nfs/%s/%s", sr.RequestID, file.Filename),
			VerificationStatus: "PENDING",
			UploadedBy:         req.UploadedBy,
			CreatedBy:          req.UploadedBy,
			UploadChannel:      sr.Channel,
		})
	}
	docAudit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "DOCUMENT_UPLOAD",
		NewValueJSON:  dataEntryAuditJSON(fmt.Sprintf(`{"documents":%d,"document_type":"%s"}`, len(createdDocs), req.DocumentType), missingDocs, remarks),
		PerformedByID: dataEntryBy,
		Notes:         remarks,
		Channel:       &sr.Channel,
		OfficeID:      &req.OfficeID,
	}
	documentIDs, err := h.docRepo.CreateBatch(sctx.Ctx, createdDocs, &docAudit)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryNameChange: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	// Upload to ECMS after the local DB transaction succeeds.
	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(
		sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy,
	); err != nil {
		log.Error(sctx.Ctx, "DataEntryNameChange: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryNameChange: files uploaded to ECMS with ref %s", ecmsRef)
	}

	// Optional operator edits to the captured name.
	if req.NewFirstName != nil {
		if err := h.nameRepo.UpdateVerifiedName(sctx.Ctx, req.RequestID,
			*req.NewFirstName, strDeref(req.NewMiddleName), strDeref(req.NewLastName)); err != nil {
			log.Error(sctx.Ctx, "DataEntryNameChange: failed to update name detail for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	// Persist office_id + ho_office_id BEFORE signalling the workflow.
	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryNameChange: failed to persist office/ho_office for %s: %v", req.RequestID, err)
		return nil, err
	}

	// After a post-office receipt of missing documents, link the scans; the request
	// goes to QC only once every received document has its scan.
	if missingDocsScans {
		scans := make([]repo.MissingDocScan, 0, len(documentIDs))
		for _, id := range documentIDs {
			scans = append(scans, repo.MissingDocScan{DocType: req.DocumentType, DocumentID: id})
		}
		att, err := attachMissingDocScans(sctx, h.srRepo, sr, scans, req.UploadedBy)
		if err != nil {
			return nil, err
		}
		log.Info(sctx.Ctx, "DataEntryNameChange: scans for %s attached=%v awaiting_upload=%v", req.RequestID, att.Attached, att.AwaitingUpload)
		if len(att.AwaitingUpload) > 0 {
			r := resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, "DATA_ENTRY_IN_PROGRESS", req.OfficeID, hoOfficeID, len(documentIDs))
			applyDataEntryMissingDocs(r, missingDocs, remarks)
			r.Data.Message = fmt.Sprintf("Scan uploaded. Scans still to upload before quality check: %s.", strings.Join(att.AwaitingUpload, ", "))
			return r, nil
		}
	}

	// Only after the DB is updated, signal the workflow to advance to PENDING_QC.
	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryNameChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}
	submitPayload := activities.DocumentsSubmittedPayload{
		RequestID:         req.RequestID,
		UploadedDocuments: documentIDs,
		SubmittedBy:       dataEntryBy,
		MissingDocuments:  missingDocs,
		Remarks:           strDeref(remarks),
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDataEntrySubmitted, submitPayload); err != nil {
		log.Error(sctx.Ctx, "DataEntryNameChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryNameChange: request %s → PENDING_QC (office=%d ho_office=%d), WF-NFS-004 %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── CORE-007 ─────────────────────────────────────────────────────────────────

func (h *NameChangeHandler) SubmitNameChange(
	sctx *serverRoute.Context,
	req SubmitNameChangeRequest,
) (*resp.NameSubmitResponse, error) {

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "SubmitNameChange: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "SubmitNameChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	if sr.Status != "CREATED" {
		log.Error(sctx.Ctx, "SubmitNameChange: invalid status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; only CREATED requests can be submitted", req.RequestID, sr.Status)}
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "SubmitNameChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	submitPayload := activities.DocumentsSubmittedPayload{
		RequestID:         req.RequestID,
		UploadedDocuments: req.UploadedDocuments,
		SubmittedBy:       req.SubmittedBy,
	}
	err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDocumentsSubmitted, submitPayload)
	if err != nil {
		log.Error(sctx.Ctx, "SubmitNameChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "SubmitNameChange: request %s → PENDING_APPROVAL, WF-NFS-004 %s signaled", req.RequestID, wfID)
	r := resp.NewNameSubmitResponse(req.RequestID, sr.TicketNumber, "PENDING_APPROVAL", len(req.UploadedDocuments))
	return r, nil
}

// ─── CORE-008 ─────────────────────────────────────────────────────────────────

func (h *NameChangeHandler) ApproveNameChange(
	sctx *serverRoute.Context,
	req ApproveNameChangeRequest,
) (*resp.NameApproveResponse, error) {
	if req.Decision == "REJECT" && (req.RejectionReason == nil || *req.RejectionReason == "") {
		log.Error(sctx.Ctx, "ApproveNameChange: rejection reason missing for REJECT decision on %s", req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: "rejection_reason is required when decision is REJECT"}
	}
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "ApproveNameChange: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "ApproveNameChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	if sr.Status != "PENDING_APPROVAL" {
		log.Error(sctx.Ctx, "ApproveNameChange: invalid status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; only PENDING_APPROVAL requests can be approved", req.RequestID, sr.Status)}
	}
	// Approver send-back for missing documents (migration 053).
	if req.Decision == "SEND_BACK" {
		docs, vErr := validateMissingDocsForSendBack(sr, req.MissingDocuments)
		if vErr != nil {
			return nil, vErr
		}
		req.MissingDocuments = docs
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "ApproveNameChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	newStatus := decisionToStatus(req.Decision)

	approvalPayload := workflows.ApprovalDecisionPayload{
		Decision:         req.Decision,
		ApprovedBy:       strconv.FormatInt(req.ApprovedBy, 10),
		Reason:           strDeref(req.Remarks),
		RejectionReason:  req.RejectionReason,
		MissingDocuments: req.MissingDocuments,
	}
	err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalApprovalDecision, approvalPayload)
	if err != nil {
		log.Error(sctx.Ctx, "ApproveNameChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "ApproveNameChange: decision %s for request %s, WF-NFS-004 %s signaled", req.Decision, req.RequestID, wfID)

	r := resp.NewNameApproveResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus, 0)
	detail, err := h.nameRepo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err == nil {
		oldName := ""
		if detail.OldFirstName != nil {
			oldName = fmt.Sprintf("%s %s", strDeref(detail.OldSalutation), strDeref(detail.OldFirstName))
			if detail.OldLastName != nil {
				oldName += " " + strDeref(detail.OldLastName)
			}
		}
		newSalutation := ""
		if detail.NewSalutation != nil {
			newSalutation = *detail.NewSalutation
		}
		newFirstName := ""
		if detail.NewFirstName != nil {
			newFirstName = *detail.NewFirstName
		}
		newMiddleName := ""
		if detail.NewMiddleName != nil {
			newMiddleName = *detail.NewMiddleName
		}
		newLastName := ""
		if detail.NewLastName != nil {
			newLastName = *detail.NewLastName
		}

		var newNameParts []string
		if newSalutation != "" {
			newNameParts = append(newNameParts, newSalutation)
		}
		if newFirstName != "" {
			newNameParts = append(newNameParts, newFirstName)
		}
		if newMiddleName != "" {
			newNameParts = append(newNameParts, newMiddleName)
		}
		if newLastName != "" {
			newNameParts = append(newNameParts, newLastName)
		}
		newName := strings.Join(newNameParts, " ")

		r.Data.NameDetail = &resp.NameDetailSummary{
			OldName:          oldName,
			NewName:          newName,
			Salutation:       newSalutation,
			FirstName:        newFirstName,
			MiddleName:       newMiddleName,
			LastName:         newLastName,
			PoliciesAffected: detail.PoliciesAffected,
		}
	}
	return r, nil
}

// ─── QC review (intermediate quality check) ───────────────────────────────────

// QCReviewNameChange records the intermediate quality-check decision for a manual
// name change and signals WF-NFS-004 with the qc_decision signal.
//
// The request must be in PENDING_QC. A QC reviewer either FORWARDs it to the
// approver (→ PENDING_APPROVAL) or SEND_BACKs it for additional documents /
// data-entry corrections (→ PENDING_DOCUMENTS). On re-submission the request
// re-enters the QC stage — it can only reach the approver via QC.
func (h *NameChangeHandler) QCReviewNameChange(
	sctx *serverRoute.Context,
	req QCReviewNameChangeRequest,
) (*resp.QCReviewResponse, error) {
	// missing_documents is mandatory when sending a request back.
	if req.Decision == "SEND_BACK" && len(req.MissingDocuments) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "QCReviewNameChange: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "QCReviewNameChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	if sr.Status != "PENDING_QC" {
		log.Error(sctx.Ctx, "QCReviewNameChange: invalid status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; only PENDING_QC requests can be QC-reviewed", req.RequestID, sr.Status)}
	}
	// QC send-back for missing documents (migration 053): document types must be valid.
	if req.Decision == "SEND_BACK" {
		docs, vErr := validateMissingDocsForSendBack(sr, req.MissingDocuments)
		if vErr != nil {
			return nil, vErr
		}
		req.MissingDocuments = docs
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "QCReviewNameChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewNameChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "PENDING_APPROVAL" // FORWARD hands the request to the approver
	if req.Decision == "SEND_BACK" {
		// Missing-documents send-back (migration 053) — every channel waits in
		// PENDING_DOCUMENTS / DOCUMENTS_MISSING.
		newStatus = "PENDING_DOCUMENTS"
	}
	log.Info(sctx.Ctx, "QCReviewNameChange: decision %s for request %s, WF-NFS-004 %s signaled", req.Decision, req.RequestID, wfID)

	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)
	detail, err := h.nameRepo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err == nil {
		oldName := ""
		if detail.OldFirstName != nil {
			oldName = fmt.Sprintf("%s %s", strDeref(detail.OldSalutation), strDeref(detail.OldFirstName))
			if detail.OldLastName != nil {
				oldName += " " + strDeref(detail.OldLastName)
			}
		}
		newSalutation := ""
		if detail.NewSalutation != nil {
			newSalutation = *detail.NewSalutation
		}
		newFirstName := ""
		if detail.NewFirstName != nil {
			newFirstName = *detail.NewFirstName
		}
		newMiddleName := ""
		if detail.NewMiddleName != nil {
			newMiddleName = *detail.NewMiddleName
		}
		newLastName := ""
		if detail.NewLastName != nil {
			newLastName = *detail.NewLastName
		}

		var newNameParts []string
		if newSalutation != "" {
			newNameParts = append(newNameParts, newSalutation)
		}
		if newFirstName != "" {
			newNameParts = append(newNameParts, newFirstName)
		}
		if newMiddleName != "" {
			newNameParts = append(newNameParts, newMiddleName)
		}
		if newLastName != "" {
			newNameParts = append(newNameParts, newLastName)
		}
		newName := strings.Join(newNameParts, " ")

		r.Data.NameDetail = &resp.NameDetailSummary{
			OldName:          oldName,
			NewName:          newName,
			Salutation:       newSalutation,
			FirstName:        newFirstName,
			MiddleName:       newMiddleName,
			LastName:         newLastName,
			PoliciesAffected: detail.PoliciesAffected,
		}
	}

	return r, nil
}

// ─── CORE-009 ─────────────────────────────────────────────────────────────────

func (h *NameChangeHandler) WithdrawRequest(
	sctx *serverRoute.Context,
	req WithdrawRequest,
) (*resp.WithdrawResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "WithdrawRequest: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "WithdrawRequest: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	// BR-NFS-013: Validate withdrawal eligibility by current status.
	eligibleStatuses := map[string]bool{
		"CREATED":                true,
		"DATA_ENTRY_IN_PROGRESS": true,
		"PENDING_DOCUMENTS":      true,
		"PENDING_QC":             true,
		"PENDING_APPROVAL":       true,
	}
	if !eligibleStatuses[string(sr.Status)] {
		log.Error(sctx.Ctx, "WithdrawRequest: ineligible status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("withdrawal not allowed for request in status %s (BR-NFS-013)", sr.Status)}
	}

	// Determine channel from service request stored in DB
	channel := strings.ToUpper(strings.TrimSpace(sr.Channel))

	if channel == "CP" || channel == "AP" {
		partialProcessing := sr.PartialProcessingFlag

		wfInput := workflows.WithdrawalWorkflowInput{
			RequestID:             req.RequestID,
			TicketNumber:          sr.TicketNumber,
			CustomerID:            sr.CustomerID,
			WithdrawalReason:      req.WithdrawalReason,
			RequestedBy:           req.RequestedBy,
			PartialProcessingFlag: partialProcessing,
			AuthMethod:            sr.AuthMethod,
		}

		workflowID := fmt.Sprintf("nfs-withdrawal-%s", req.RequestID)
		options := client.StartWorkflowOptions{
			ID:        workflowID,
			TaskQueue: workflows.TaskQueue,
		}

		_, err = h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.WithdrawalWorkflow, wfInput)
		if err != nil {
			log.Error(sctx.Ctx, "WithdrawRequest: failed to start WithdrawalWorkflow: %v", err)
			return nil, err
		}

		log.Info(sctx.Ctx, "WithdrawRequest: started WF-NFS-005 workflowID=%s for request %s (channel=%s)", workflowID, req.RequestID, channel)

		newStatus := "CREATED"
		if partialProcessing {
			newStatus = "PENDING_WITHDRAWAL_APPROVAL"
		}

		r := resp.NewWithdrawResponse(req.RequestID, sr.TicketNumber, newStatus, workflowID)

		if sr.AuthMethod == "AADHAAR" {
			r.Data.Message = "otp was sent to your aadhar linked mobile number."
		} else {
			// Fetch customer to get mobile for masking
			if cust, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, sr.CustomerID); err == nil {
				last4 := ""
				if len(cust.Mobile) >= 4 {
					last4 = cust.Mobile[len(cust.Mobile)-4:]
				} else {
					last4 = cust.Mobile
				}
				r.Data.Message = fmt.Sprintf("SMS/Email will be sent to XXXXXX%s", last4)
			} else {
				r.Data.Message = "SMS/Email will be sent to your registered contacts"
			}
		}

		return r, nil
	}

	// Direct withdrawal for IMS, IMSCPC, PORTAL (or non-CP/AP channels) without 2FA
	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     req.RequestID,
		ActionType:    "WITHDRAWN",
		NewValueJSON:  fmt.Sprintf(`{"withdrawal_type":"DIRECT","reason":%q,"channel":%q}`, req.WithdrawalReason, channel),
		PerformedByID: req.RequestedBy,
		Notes:         strPtr(fmt.Sprintf("Direct withdrawal (%s): %s", channel, req.WithdrawalReason)),
	}

	_, err = h.srRepo.UpdateStatus(sctx.Ctx, req.RequestID, "WITHDRAWN", strPtr(req.RequestedBy), strPtr(req.WithdrawalReason), nil, &audit)
	if err != nil {
		log.Error(sctx.Ctx, "WithdrawRequest: failed to update status to WITHDRAWN for request %s: %v", req.RequestID, err)
		return nil, err
	}

	// Signal running parent workflow if any
	wfID, wfRunID, errWf := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if errWf == nil && wfID != "" {
		if sErr := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalWithdrawalRequested, workflows.WithdrawalSignalPayload{UpdatedBy: req.RequestedBy}); sErr != nil {
			log.Warn(sctx.Ctx, "WithdrawRequest: could not signal running workflow %s: %v", wfID, sErr)
		} else {
			log.Info(sctx.Ctx, "WithdrawRequest: signaled workflow %s with withdrawal_requested", wfID)
		}
	}

	log.Info(sctx.Ctx, "WithdrawRequest: direct withdrawal processed for request %s (channel=%s)", req.RequestID, channel)

	return resp.NewWithdrawResponse(req.RequestID, sr.TicketNumber, "WITHDRAWN", ""), nil
}

// ConfirmWithdrawal2FA confirms the withdrawal request by validating a single OTP (sequentially).
func (h *NameChangeHandler) ConfirmWithdrawal2FA(
	sctx *serverRoute.Context,
	req ConfirmWithdrawal2FARequest,
) (*resp.WithdrawConfirmResponse, error) {

	workflowID := fmt.Sprintf("nfs-withdrawal-%s", req.RequestID)

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   workflowID,
		UpdateName:   "confirm_change",
		Args:         []any{workflows.ConfirmChangePayload{TwoFactorOTP: req.OTP}},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})

	// If UpdateWorkflow didn't error, the error might still be caught by Get()
	var updateResult bool
	if err == nil {
		err = updateHandle.Get(sctx.Ctx, &updateResult)
	}

	if err != nil && strings.Contains(err.Error(), "unknown update") && strings.Contains(err.Error(), "submit_otp") {
		// Workflow is in Aadhaar OTP validation phase, fallback to submit_otp
		updateHandle, err = h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
			WorkflowID:   workflowID,
			UpdateName:   "submit_otp",
			Args:         []any{workflows.OTPSignalPayload{OTP: req.OTP}},
			WaitForStage: client.WorkflowUpdateStageCompleted,
		})

		if err != nil {
			log.Error(sctx.Ctx, "ConfirmWithdrawal2FA: failed to submit Aadhaar OTP update to workflow %s: %v", workflowID, err)
			return nil, err
		}

		if err := updateHandle.Get(sctx.Ctx, &updateResult); err != nil {
			log.Error(sctx.Ctx, "ConfirmWithdrawal2FA: Aadhaar OTP verification failed in workflow %s: %v", workflowID, err)
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid Aadhaar OTP or verification failed."}
		}

		maskedEmail := "your registered email id"
		ticketNumber := ""
		if sr, getErr := h.srRepo.GetByID(sctx.Ctx, req.RequestID); getErr == nil && sr != nil {
			ticketNumber = sr.TicketNumber
			if cust, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, sr.CustomerID); err == nil && cust.Email != "" {
				parts := strings.Split(cust.Email, "@")
				if len(parts) == 2 {
					id := parts[0]
					if len(id) > 2 {
						id = id[0:1] + strings.Repeat("*", len(id)-2) + id[len(id)-1:]
					}
					maskedEmail = id + "@" + parts[1]
				}
			}
		}

		return resp.NewWithdrawConfirmResponse(200, true, fmt.Sprintf("OTP verified, email OTP sent to your email id %s", maskedEmail), req.RequestID, ticketNumber, "CREATED"), nil
	}

	if err != nil {
		log.Error(sctx.Ctx, "ConfirmWithdrawal2FA: OTP verification failed in workflow %s: %v", workflowID, err)
		return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP or verification failed."}
	}

	sr, getErr := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if getErr != nil {
		log.Error(sctx.Ctx, "ConfirmWithdrawal2FA: failed to get request details for %s: %v", req.RequestID, getErr)
		return nil, getErr
	}

	var currentStep string
	queryResp, queryErr := h.tc.QueryWorkflow(sctx.Ctx, workflowID, "", "get_withdrawal_step")
	if queryErr == nil && queryResp != nil {
		_ = queryResp.Get(&currentStep)
	}

	if currentStep == "WAITING_EMAIL_OTP" {
		maskedEmail := "your registered email id"
		if cust, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, sr.CustomerID); err == nil && cust.Email != "" {
			parts := strings.Split(cust.Email, "@")
			if len(parts) == 2 {
				id := parts[0]
				if len(id) > 2 {
					id = id[0:1] + strings.Repeat("*", len(id)-2) + id[len(id)-1:]
				}
				maskedEmail = id + "@" + parts[1]
			}
		}

		log.Info(sctx.Ctx, "ConfirmWithdrawal2FA: first OTP successfully verified for request %s, awaiting email OTP", req.RequestID)
		return resp.NewWithdrawConfirmResponse(200, true, fmt.Sprintf("OTP verified, email OTP sent to your email id %s", maskedEmail), req.RequestID, sr.TicketNumber, "CREATED"), nil
	}

	log.Info(sctx.Ctx, "ConfirmWithdrawal2FA: final OTP successfully verified for request %s", req.RequestID)
	return resp.NewWithdrawConfirmResponse(200, true, fmt.Sprintf("the ticket number %s has been withdrawn successfully", sr.TicketNumber), req.RequestID, sr.TicketNumber, "WITHDRAWN"), nil
}

// WithdrawRequestByTicket resolves the request by ticket_number and delegates to WithdrawRequest.
func (h *NameChangeHandler) WithdrawRequestByTicket(
	sctx *serverRoute.Context,
	req WithdrawByTicketRequest,
) (*resp.WithdrawResponse, error) {
	sr, err := h.srRepo.GetByTicketNumber(sctx.Ctx, req.TicketNumber)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "WithdrawRequestByTicket: request not found for ticket: %s", req.TicketNumber)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found for ticket: %s", req.TicketNumber)}
		}
		log.Error(sctx.Ctx, "WithdrawRequestByTicket: failed to fetch request for ticket %s: %v", req.TicketNumber, err)
		return nil, err
	}

	return h.WithdrawRequest(sctx, WithdrawRequest{
		RequestID:        sr.RequestID,
		WithdrawalReason: req.WithdrawalReason,
		RequestedBy:      req.RequestedBy,
		Channel:          req.Channel,
	})
}

// ConfirmWithdrawal2FAByTicket resolves the request by ticket_number and delegates to ConfirmWithdrawal2FA.
func (h *NameChangeHandler) ConfirmWithdrawal2FAByTicket(
	sctx *serverRoute.Context,
	req ConfirmWithdrawal2FAByTicketRequest,
) (*resp.WithdrawConfirmResponse, error) {
	sr, err := h.srRepo.GetByTicketNumber(sctx.Ctx, req.TicketNumber)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "ConfirmWithdrawal2FAByTicket: request not found for ticket: %s", req.TicketNumber)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found for ticket: %s", req.TicketNumber)}
		}
		log.Error(sctx.Ctx, "ConfirmWithdrawal2FAByTicket: failed to fetch request for ticket %s: %v", req.TicketNumber, err)
		return nil, err
	}

	return h.ConfirmWithdrawal2FA(sctx, ConfirmWithdrawal2FARequest{
		RequestID: sr.RequestID,
		OTP:       req.OTP,
	})
}

// ─── CORE-010 ─────────────────────────────────────────────────────────────────

func (h *NameChangeHandler) RequestMissingDocuments(
	sctx *serverRoute.Context,
	req RequestMissingDocumentsRequest,
) (*resp.RequestMissingDocumentsResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "RequestMissingDocuments: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "RequestMissingDocuments: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	// Manual name / address change (migration 053): the send-back goes through the
	// running workflow — never a direct status update — so the request cannot get
	// stuck. The secure upload link is on hold for these request types.
	if _, ok := domain.NFSDocRules[sr.RequestType]; ok && sr.AuthMethod != "AADHAAR" {
		return h.requestMissingDocumentsViaWorkflow(sctx, req, sr)
	}

	attemptCount, err := h.srRepo.GetDocumentRequestAttemptCount(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "RequestMissingDocuments: failed to get attempt count for %s: %v", req.RequestID, err)
		return nil, err
	}

	// BR-NFS-014: Max 3 attempts.
	if attemptCount >= 3 {
		log.Error(sctx.Ctx, "RequestMissingDocuments: max attempts reached for %s (attempt %d)", req.RequestID, attemptCount)
		audit := domain.AuditLog{
			RequestID: req.RequestID,
			// ActionType:    "DOCUMENTS_EXPIRED",
			ActionType:    "STATUS_CHANGE", // was "DOCUMENTS_EXPIRED"
			NewValueJSON:  `{"reason":"max_attempts_reached"}`,
			PerformedByID: req.RequestedBy,
			Notes:         strPtr("Maximum document request attempts exceeded (BR-NFS-014)"),
		}
		_, _ = h.srRepo.UpdateStatus(sctx.Ctx, req.RequestID, "DOCUMENTS_EXPIRED", strPtr(req.RequestedBy), nil, nil, &audit)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("maximum document request attempts (%d/3) reached; request expired (BR-NFS-014)", attemptCount)}
	}

	expiresAt := time.Now().AddDate(0, 0, 7)
	token, err := h.srRepo.CreateSecureUploadLink(sctx.Ctx, req.RequestID, req.MissingDocuments, req.RequestedBy, expiresAt)
	if err != nil {
		log.Error(sctx.Ctx, "RequestMissingDocuments: failed to create secure upload link for %s: %v", req.RequestID, err)
		return nil, err
	}
	baseURL := h.cfg.GetString("customer_core.secureupload.baseurl")
	secureURL := fmt.Sprintf("%s/%s", baseURL, token)

	audit := domain.AuditLog{
		RequestID: req.RequestID,
		// ActionType:    "PENDING_DOCUMENTS",
		ActionType:    "MISSING_DOC_REQUESTED", // was "PENDING_DOCUMENTS"
		NewValueJSON:  fmt.Sprintf(`{"missing_docs":%d,"message":"%s","attempt":%d}`, len(req.MissingDocuments), req.MessageToCustomer, attemptCount+1),
		PerformedByID: req.RequestedBy,
		Notes:         strPtr("Missing documents requested from customer"),
	}
	_, err = h.srRepo.UpdateStatus(sctx.Ctx, req.RequestID, "PENDING_DOCUMENTS", strPtr(req.RequestedBy), nil, nil, &audit)
	if err != nil {
		log.Error(sctx.Ctx, "RequestMissingDocuments: failed to update status for %s: %v", req.RequestID, err)
		return nil, err
	}

	customer, err := h.custRepo.FindByCustomerIDWithDetails(
		sctx.Ctx,
		sr.CustomerID,
	)
	if err != nil {
		log.Error(
			sctx.Ctx,
			"RequestMissingDocuments: unable to fetch customer details: %v",
			err,
		)
	} else {
		h.sendMissingDocumentsNotification(
			sctx.Ctx,
			customer,
			sr,
			secureURL,
		)
	}

	_ = sr
	// baseURL := h.cfg.GetString("customer_core.secureupload.baseurl")
	// secureURL := fmt.Sprintf("%s/%s", baseURL, token)
	log.Info(sctx.Ctx, "RequestMissingDocuments: secure upload link created for request %s attempt %d", req.RequestID, attemptCount+1)

	r := resp.NewRequestMissingDocumentsResponse(
		req.RequestID,
		sr.TicketNumber,
		"PENDING_DOCUMENTS",
		token,
		secureURL,
		expiresAt.Format(time.RFC3339),
		attemptCount+1,
		req.MissingDocuments,
	)
	return r, nil
}

// ✅
func newUUID() string {
	return uuid.New().String()
}

func ValidateUploadDocument(sctx *serverRoute.Context, file *multipart.FileHeader) (string, error) {
	if file == nil {
		return "", &apierrors.AppError{Code: 422, Message: "file field is required in the multipart form"}
	}

	// VAL-DOC-001: validate file size (max 5 MB).
	const maxSize = int64(5 * 1024 * 1024)
	if file.Size > maxSize {
		return "", &apierrors.AppError{Code: 422, Message: fmt.Sprintf("file %q is %d bytes, which exceeds the 5 MB limit", file.Filename, file.Size)}
	}

	// Ensure the uploaded file can actually be opened.
	fileNew, err := file.Open()
	if err != nil {
		return "", &apierrors.AppError{Code: 422, Message: fmt.Sprintf("uploaded file %q could not be opened", file.Filename)}
	}
	defer func(f multipart.File) { _ = f.Close() }(fileNew)

	// VAL-DOC-002: map the file extension to an allowed MIME type. Only PDF, JPG,
	// JPEG and PNG are accepted (mime_type_enum). Anything else is rejected with a
	// clear 422 instead of letting a bad value hit the DB enum.
	ext := strings.ToUpper(strings.TrimPrefix(filepath.Ext(file.Filename), "."))
	switch ext {
	case "PDF":
		return "application/pdf", nil
	case "JPG", "JPEG":
		return "image/jpeg", nil
	case "PNG":
		return "image/png", nil
	default:
		return "", &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid file type %q — allowed types: PDF, JPG, JPEG, PNG", ext)}
	}
}

func (h *NameChangeHandler) sendMissingDocumentsNotification(
	ctx context.Context,
	customer domain.CustomerWithContactAddress,
	sr *domain.ServiceRequest,
	secureURL string,
) {

	var (
		templateID string
		subject    string
		smsMessage string
		body       string
	)

	// Portal requests can also upload the documents online (160-character SMS).
	resubmitPlace := "at post office"
	if constants.IsPortalChannel(sr.Channel) {
		resubmitPlace = "on portal/post office"
	}

	switch string(sr.RequestType) {

	case "ADDRESS_CHANGE":

		templateID = constants.TemplateAddressChangeAdditionalDocumentsRequired

		subject = "PLI Address Change - Additional Documents Required"

		smsMessage = fmt.Sprintf(
			"Dear %s, additional documents are required for your address change request %s. Please resubmit %s. -INDIAPOST",
			constants.SMSName(customer.FirstName),
			sr.TicketNumber,
			resubmitPlace,
		)

		body = fmt.Sprintf(`
			<html>
			<body style="font-family:Arial,sans-serif;line-height:1.6">

			<p>Dear <strong>%s %s</strong>,</p>

			<p>
			Additional documents are required to process your
			<strong>Address Change</strong> request.
			</p>

			<p>
			<b>Ticket Number:</b> %s
			</p>

			<p>
			Please upload the required documents using the secure link below:
			</p>

			<p>
			<a href="%s">%s</a>
			</p>

			<p>
			The link is valid for 7 days.
			</p>

			<p>
			Regards,<br>
			<b>Postal Life Insurance</b>
			</p>

			<hr>

			<p style="font-size:12px;color:#777">
			This is a system generated email. Please do not reply.
			</p>

			</body>
			</html>`,
			customer.FirstName,
			customer.LastName,
			sr.TicketNumber,
			secureURL,
			secureURL,
		)

	case "NAME_CHANGE":

		templateID = constants.TemplateNameChangeAdditionalDocumentsRequired

		subject = "PLI Name Change - Additional Documents Required"

		smsMessage = fmt.Sprintf(
			"Dear %s, additional documents are required for your name change request %s. Please resubmit %s. -INDIAPOST",
			constants.SMSName(customer.FirstName),
			sr.TicketNumber,
			resubmitPlace,
		)

		body = fmt.Sprintf(`
			<html>
			<body style="font-family:Arial,sans-serif;line-height:1.6">

			<p>Dear <strong>%s %s</strong>,</p>

			<p>
			Additional documents are required to process your
			<strong>Name Change</strong> request.
			</p>

			<p>
			<b>Ticket Number:</b> %s
			</p>

			<p>
			Please upload the required documents using the secure link below:
			</p>

			<p>
			<a href="%s">%s</a>
			</p>

			<p>
			The link is valid for 7 days.
			</p>

			<p>
			Regards,<br>
			<b>Postal Life Insurance</b>
			</p>

			<hr>

			<p style="font-size:12px;color:#777">
			This is a system generated email. Please do not reply.
			</p>

			</body>
			</html>`,
			customer.FirstName,
			customer.LastName,
			sr.TicketNumber,
			secureURL,
			secureURL,
		)

	default:
		return
	}

	if customer.Mobile != "" {
		if err := h.smsClient.SendSMS(
			ctx,
			customer.Mobile,
			smsMessage,
			templateID,
		); err != nil {
			log.Error(
				ctx,
				"Failed to send additional documents SMS: %v",
				err,
			)
		}
	}

	if customer.Email != "" {
		if err := h.mailClient.SendMail(
			ctx,
			customer.Email,
			subject,
			body,
		); err != nil {
			log.Error(
				ctx,
				"Failed to send additional documents email: %v",
				err,
			)
		}
	}
}
