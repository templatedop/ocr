// Package handler — Bank Detail NFS journey (migration 030).
//
// A single request_type (BANK_DETAIL_CHANGE) carries an operation flag driving
// three actions through the MANUAL workflow:
//
//	ADD        — add a new bank account
//	UPDATE     — update an existing bank account's details
//	DEACTIVATE — make an existing bank account inactive
//
// Flow: CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
// (QC SEND_BACK → DATA_ENTRY_IN_PROGRESS → re-submit → PENDING_QC).
//
// The QC (qc_decision) and approval (approval_decision) signals plus the
// data-entry (data_entry_submitted) signal are shared with the address / name
// change workflows.
package handler

import (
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

// BankDetailHandler handles HTTP endpoints for the bank-detail NFS journey.
type BankDetailHandler struct {
	*serverHandler.Base

	srRepo   *repo.ServiceRequestRepository
	bankRepo *repo.BankDetailChangeRepository
	docRepo  *repo.DocumentUploadRepository
	custRepo *repo.CustomerRepository
	tc       client.Client
	cfg      *config.Config
}

// NewBankDetailHandler constructs the handler and wires dependencies via Uber FX.
func NewBankDetailHandler(
	srRepo *repo.ServiceRequestRepository,
	bankRepo *repo.BankDetailChangeRepository,
	docRepo *repo.DocumentUploadRepository,
	custRepo *repo.CustomerRepository,
	tc client.Client,
	cfg *config.Config,
) *BankDetailHandler {
	base := serverHandler.New("BankDetail").
		SetPrefix("/v1").
		AddPrefix("")
	return &BankDetailHandler{
		Base:     base,
		srRepo:   srRepo,
		bankRepo: bankRepo,
		docRepo:  docRepo,
		custRepo: custRepo,
		tc:       tc,
		cfg:      cfg,
	}
}

// validBankDocTypes are the document types accepted for a bank-detail request.
var validBankDocTypes = map[string]bool{
	"CANCELLED_CHEQUE":                    true,
	"BANK_PASSBOOK":                       true,
	"BANK_STATEMENT":                      true,
	"BANK_DETAIL_CHANGE_APPLICATION_FORM": true,
}

// Routes registers all bank-detail HTTP routes.
func (h *BankDetailHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/bank-detail/initiate", h.InitiateBankDetail).Name("Initiate Bank Detail Change").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/bank-detail/initiate", h.InitiateBankDetail).Name("Initiate Bank Detail Change (CP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/bank-detail/initiate", h.InitiateBankDetail).Name("Initiate Bank Detail Change (AP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/bank-detail/initiate", h.InitiateBankDetail).Name("Initiate Bank Detail Change (CG)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/bank-detail/:request_id/confirm-2fa", h.ConfirmBankDetail2FA).Name("Confirm Bank Detail 2FA").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cp/nfs/bank-detail/:request_id/confirm-2fa", h.ConfirmBankDetail2FA).Name("Confirm Bank Detail 2FA (CP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/ap/nfs/bank-detail/:request_id/confirm-2fa", h.ConfirmBankDetail2FA).Name("Confirm Bank Detail 2FA (AP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cg/nfs/bank-detail/:request_id/confirm-2fa", h.ConfirmBankDetail2FA).Name("Confirm Bank Detail 2FA (CG)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.PUT("/nfs/bank-detail/:request_id/data-entry", h.DataEntryBankDetail).Name("Bank Detail Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/bank-detail/:request_id/data-entry", h.DataEntryBankDetail).Name("Bank Detail Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/bank-detail/:request_id/data-entry", h.DataEntryBankDetail).Name("Bank Detail Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/bank-detail/:request_id/data-entry", h.DataEntryBankDetail).Name("Bank Detail Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/bank-detail/:request_id/qc-review", h.QCReviewBankDetail).Name("QC Review Bank Detail").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/bank-detail/:request_id/qc-review", h.QCReviewBankDetail).Name("QC Review Bank Detail (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/bank-detail/:request_id/qc-review", h.QCReviewBankDetail).Name("QC Review Bank Detail (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/bank-detail/:request_id/qc-review", h.QCReviewBankDetail).Name("QC Review Bank Detail (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/bank-detail/:request_id/approve", h.ApproveBankDetail).Name("Approve Bank Detail").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/bank-detail/:request_id/approve", h.ApproveBankDetail).Name("Approve Bank Detail (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/bank-detail/:request_id/approve", h.ApproveBankDetail).Name("Approve Bank Detail (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/bank-detail/:request_id/approve", h.ApproveBankDetail).Name("Approve Bank Detail (CG)").UserId("approved_by"),
	}
}

// ─── initiate ─────────────────────────────────────────────────────────────────

// InitiateBankDetail creates a new bank-detail service request (ADD / UPDATE /
// DEACTIVATE) and starts the manual workflow.
func (h *BankDetailHandler) InitiateBankDetail(
	sctx *serverRoute.Context,
	req InitiateBankDetailRequest,
) (*resp.BankDetailInitiateResponse, error) {
	authMethod := req.AuthMethod
	if authMethod == "" {
		authMethod = "MANUAL"
	}

	// Office is mandatory for the MANUAL journey; optional for the eKYC (AADHAAR)
	// self-service journey. When supplied it must be 8 digits.
	if authMethod == "MANUAL" && (req.OfficeID == nil || *req.OfficeID == 0) {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for manual bank detail change"}
	}
	if req.OfficeID != nil && *req.OfficeID != 0 && len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}

	// Operation-shape validation.
	switch req.Operation {
	case "ADD":
		if req.BankDetail == nil {
			return nil, &apierrors.AppError{Code: 422, Message: "bank_detail is required for ADD"}
		}
	case "UPDATE":
		if req.BankAccountID == nil || *req.BankAccountID == 0 {
			return nil, &apierrors.AppError{Code: 422, Message: "bank_account_id is required for UPDATE"}
		}
		if req.BankDetail == nil {
			return nil, &apierrors.AppError{Code: 422, Message: "bank_detail is required for UPDATE"}
		}
	case "DEACTIVATE":
		if req.BankAccountID == nil || *req.BankAccountID == 0 {
			return nil, &apierrors.AppError{Code: 422, Message: "bank_account_id is required for DEACTIVATE"}
		}
	default:
		return nil, &apierrors.AppError{Code: 422, Message: "operation must be ADD, UPDATE or DEACTIVATE"}
	}

	// Validate customer exists.
	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID); err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "InitiateBankDetail: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	// eKYC gate: the AADHAAR (two-factor) journey requires a vaulted UIDAI
	// reference_key and an active email in customer_contact. Fail fast before
	// creating any request or workflow.
	if authMethod == "AADHAAR" {
		if _, err := h.custRepo.FetchReferenceKey(sctx.Ctx, req.CustomerID); err != nil {
			if errors.Is(err, repo.ErrEKYCNotDone) {
				return nil, &apierrors.AppError{Code: 422, Message: "eKYC not done: customer not allowed to process the bank detail change through Aadhaar"}
			}
			log.Error(sctx.Ctx, "InitiateBankDetail: failed to fetch reference_key for customer %d: %v", req.CustomerID, err)
			return nil, err
		}
		_, email, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateBankDetail: failed to fetch contact for customer %d: %v", req.CustomerID, err)
			return nil, err
		}
		if strings.TrimSpace(email) == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "Email address is not available. Please update the email address and try again, or proceed through CPC."}
		}
	}

	// VR-NFS-015: one active request per customer per type.
	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.CustomerID, "BANK_DETAIL_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateBankDetail: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending request exists: %s. Complete or withdraw it first", existingTicket)}
	}

	// Generate ticket number.
	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "BANK_DETAIL_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateBankDetail: ticket number generation failed: %v", err)
		return nil, err
	}

	// Map request to domain objects.
	sr, detail := req.ToDomain()
	sr.TicketNumber = ticketNumber
	sr.RequestID = uuid.New().String()
	sr.InitiatedBy = req.CustomerID
	customerIDStr := strconv.FormatInt(req.CustomerID, 10)
	createdBy := resolveCreatedBy(req.Channel, req.CreatedBy, customerIDStr) // channel=IMS → IMS user
	sr.CreatedBy = createdBy
	detail.DetailID = uuid.New().String()
	detail.RequestID = sr.RequestID
	detail.CreatedBy = resolveCreatedByID(req.Channel, req.CreatedBy, req.CustomerID)

	// For UPDATE / DEACTIVATE, snapshot the current active version into old_*.
	if req.BankAccountID != nil && (req.Operation == "UPDATE" || req.Operation == "DEACTIVATE") {
		if cur, err := h.bankRepo.GetActiveVersion(sctx.Ctx, *req.BankAccountID); err == nil && cur != nil {
			detail.OldAccountNumberMasked = &cur.AccountNumberMasked
			detail.OldIFSCCode = &cur.IFSCCode
			detail.OldBankName = &cur.BankName
			detail.OldBranchName = cur.BranchName
			detail.OldAccountType = &cur.AccountType
			detail.OldPurpose = &cur.Purpose
			detail.OldIsPrimary = &cur.IsPrimary
			detail.OldIsActive = &cur.IsActive
			detail.OldVersion = &cur.VersionNumber
		} else if err != nil {
			log.Info(sctx.Ctx, "InitiateBankDetail: no active version for account %d (continuing): %v", *req.BankAccountID, err)
		}
	}

	// Resolve the servicing office's Head Office (when an office was supplied).
	if req.OfficeID != nil && *req.OfficeID != 0 {
		hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateBankDetail: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
			return nil, officeLookupAppError(err)
		}
		sr.HOOfficeID = &hoID
	}

	// Initial audit entry (BR-NFS-016: INSERT-only).
	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","operation":"%s","channel":"%s"}`, ticketNumber, req.Operation, req.Channel),
		PerformedByID: createdBy,
		Notes:         strPtr("Bank detail request initiated"),
	}

	// Documents at request creation (indexing == request creation).
	//   - CP (MANUAL) : documents are MANDATORY at creation (index-with-upload); the
	//                   request then skips data-entry and goes straight to QC.
	//   - IMSCPC      : (and other manual channels) may omit documents here and upload
	//                   them at the data-entry stage instead.
	//   - AADHAAR     : documents are NOT mandatory at creation.
	if authMethod == "MANUAL" && req.Channel == workflows.ChannelCP && len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required at creation for the CP channel"}
	}
	var createdDocs []domain.DocumentUpload
	if len(req.File) > 0 {
		if req.DocumentType == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "document_type is required when uploading files"}
		}
		if !validBankDocTypes[req.DocumentType] {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q for bank detail", req.DocumentType)}
		}
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = customerIDStr
		}
		mimeTypes := make([]string, 0, len(req.File))
		for _, file := range req.File {
			mimeType, vErr := ValidateUploadDocument(sctx, file)
			if vErr != nil {
				return nil, vErr
			}
			mimeTypes = append(mimeTypes, mimeType)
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

	// Persist request + detail + audit (+ docs) atomically.
	docIDs, err := h.bankRepo.CreateBankDetailRequestWithDocs(sctx.Ctx, &sr, &detail, &audit, createdDocs)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateBankDetail: failed to create service request: %v", err)
		return nil, err
	}

	// Upload docs to ECMS after the local DB transaction succeeds.
	if len(createdDocs) > 0 && len(docIDs) > 0 {
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = customerIDStr
		}
		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, docIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiateBankDetail: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateBankDetail: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	wfInput := workflows.BankDetailChangeWorkflowInput{
		RequestID:     sr.RequestID,
		TicketNumber:  sr.TicketNumber,
		CustomerID:    req.CustomerID,
		Operation:     req.Operation,
		BankAccountID: req.BankAccountID,
		Channel:       req.Channel,
		OfficeID:      int64Deref(req.OfficeID),
		InitiatedBy:   customerIDStr,
		CreatedBy:     createdBy,
		SLADays:       slaDays,
	}
	wfInput.MissingDocReminderDays = h.cfg.GetInt(constants.MissingDocsConfigReminderDays)
	wfInput.MissingDocExpiryDays = h.cfg.GetInt(constants.MissingDocsConfigExpiryDays)

	// eKYC (AADHAAR) → two-factor workflow, applied immediately (no SLA / approver).
	if authMethod == "AADHAAR" {
		workflowID := fmt.Sprintf("nfs-bank-detail-ekyc-%s", sr.RequestID)
		options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
		if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.EKYCBankDetailChangeWorkflow, wfInput); err != nil {
			log.Error(sctx.Ctx, "InitiateBankDetail: failed to start EKYCBankDetailChangeWorkflow: %v", err)
			return nil, err
		}
		log.Info(sctx.Ctx, "InitiateBankDetail: started eKYC 2FA workflow %s", workflowID)
		// Only report the OTP as on its way once the workflow confirms the gateway issued it.
		sent, err := awaitAadhaarOTP(sctx.Ctx, h.tc, "InitiateBankDetail", workflowID)
		if err != nil {
			return nil, err
		}
		msg := "Bank detail request created. Awaiting two-factor authentication (Aadhaar + Email OTP)."
		if !sent {
			msg = otpPendingMessage
		}
		return resp.NewBankDetailInitiateResponse(&sr, req.Operation, nil, msg), nil
	}

	// MANUAL → data entry → QC → approval. SLA deadline applies (BR-NFS-002).
	dl := time.Now().AddDate(0, 0, slaDays)
	if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, sr.RequestID, dl); err != nil {
		log.Error(sctx.Ctx, "InitiateBankDetail: failed to set SLA deadline for %s: %v", sr.RequestID, err)
		return nil, err
	}
	deadline := dl.Format("2006-01-02")

	workflowID := fmt.Sprintf("nfs-bank-detail-%s-%s", req.Operation, sr.RequestID)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
	if _, err = h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualBankDetailChangeWorkflow, wfInput); err != nil {
		log.Error(sctx.Ctx, "InitiateBankDetail: failed to start ManualBankDetailChangeWorkflow: %v", err)
		return nil, err
	}
	log.Info(sctx.Ctx, "InitiateBankDetail: started workflow %s slaDeadline=%s", workflowID, deadline)

	// CP captures documents at creation and skips data-entry, going straight to QC.
	nextStep := "Bank detail request created. Awaiting data entry."
	if req.Channel == workflows.ChannelCP {
		nextStep = "Bank detail request created. Awaiting QC review."
	}
	return resp.NewBankDetailInitiateResponse(&sr, req.Operation, &deadline, nextStep), nil
}

// ─── confirm 2FA (eKYC journey) ─────────────────────────────────────────────

// ConfirmBankDetail2FA submits a single OTP for the eKYC two-factor flow. It
// first tries the email-OTP update (confirm_change); if the workflow is still in
// the Aadhaar phase it falls back to the Aadhaar-OTP update (submit_otp), then the
// email OTP is dispatched. Mirrors ConfirmWithdrawal2FA.
func (h *BankDetailHandler) ConfirmBankDetail2FA(
	sctx *serverRoute.Context,
	req ConfirmBankDetail2FARequest,
) (*port.StatusCodeAndMessage, error) {
	workflowID := fmt.Sprintf("nfs-bank-detail-ekyc-%s", req.RequestID)

	// updated_by: channel=IMS → IMS user from the payload; CP / others → customer id.
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "ConfirmBankDetail2FA: failed to load request %s: %v", req.RequestID, err)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Request %s not found", req.RequestID)}
		}
		return nil, err
	}
	updatedBy := resolveUpdatedBy(sr.Channel, req.UpdatedBy, sr.CustomerID)

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   workflowID,
		UpdateName:   workflows.UpdateConfirmChange,
		Args:         []any{workflows.ConfirmChangePayload{TwoFactorOTP: req.OTP, UpdatedBy: updatedBy}},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	var updateResult bool
	if err == nil {
		err = updateHandle.Get(sctx.Ctx, &updateResult)
	}

	// Still in the Aadhaar (factor 1) phase → submit_otp instead.
	if err != nil && strings.Contains(err.Error(), "unknown update") && strings.Contains(err.Error(), workflows.UpdateSubmitOTP) {
		updateHandle, err = h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
			WorkflowID:   workflowID,
			UpdateName:   workflows.UpdateSubmitOTP,
			Args:         []any{workflows.OTPSignalPayload{OTP: req.OTP, UpdatedBy: updatedBy}},
			WaitForStage: client.WorkflowUpdateStageCompleted,
		})
		if err != nil {
			log.Error(sctx.Ctx, "ConfirmBankDetail2FA: failed to submit Aadhaar OTP to workflow %s: %v", workflowID, err)
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid Aadhaar OTP or verification failed."}
		}
		if err := updateHandle.Get(sctx.Ctx, &updateResult); err != nil {
			log.Error(sctx.Ctx, "ConfirmBankDetail2FA: Aadhaar OTP verification failed in workflow %s: %v", workflowID, err)
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid Aadhaar OTP or verification failed."}
		}
		return &port.StatusCodeAndMessage{StatusCode: 200, Success: true, Message: "Aadhaar OTP verified. Email OTP sent to your registered email id."}, nil
	}

	if err != nil {
		log.Error(sctx.Ctx, "ConfirmBankDetail2FA: OTP verification failed in workflow %s: %v", workflowID, err)
		return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP or verification failed."}
	}

	// Determine whether the email factor is still pending via the workflow query.
	var currentStep string
	if q, qErr := h.tc.QueryWorkflow(sctx.Ctx, workflowID, "", "get_2fa_step"); qErr == nil && q != nil {
		_ = q.Get(&currentStep)
	}
	if currentStep == "WAITING_EMAIL_OTP" {
		return &port.StatusCodeAndMessage{StatusCode: 200, Success: true, Message: "OTP verified. Email OTP sent to your registered email id."}, nil
	}

	return &port.StatusCodeAndMessage{StatusCode: 200, Success: true, Message: "Two-factor authentication complete. Bank detail change is being applied."}, nil
}

// ─── data entry ───────────────────────────────────────────────────────────────

// DataEntryBankDetail records the operator's office selection + supporting
// documents and signals the workflow to advance to PENDING_QC.
func (h *BankDetailHandler) DataEntryBankDetail(
	sctx *serverRoute.Context,
	req BankDetailDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}
	if !validBankDocTypes[req.DocumentType] {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q — allowed: CANCELLED_CHEQUE, BANK_PASSBOOK, BANK_STATEMENT, BANK_DETAIL_CHANGE_APPLICATION_FORM", req.DocumentType)}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryBankDetail: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	// Data-entry actor → service_request.updated_by + audit_log.performed_by.
	dataEntryBy := resolveDataEntryBy(req.UpdatedBy, req.UploadedBy)
	if dataEntryBy == "" {
		return nil, errDataEntryActorRequired
	}
	// Missing-documents send-back (migration 053): documents are first recorded at
	// the post office via documents-received; the workflow then moves the request to
	// DATA_ENTRY_IN_PROGRESS, where their scans are uploaded here before QC.
	if sr.IsAwaitingMissingDocs() {
		return nil, missingDocsNotYetReceivedError(sctx, h.srRepo, sr)
	}
	if sr.Status != "DATA_ENTRY_IN_PROGRESS" && sr.Status != "CREATED" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; data entry is only allowed for DATA_ENTRY_IN_PROGRESS requests", req.RequestID, sr.Status)}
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
	missingDocsScans := sr.IsMissingDocsDataEntry()
	if missingDocsScans {
		if err := checkMissingDocsScanUpload(sctx, h.srRepo, sr, req.DocumentType); err != nil {
			return nil, err
		}
	}
	documentIDs, err := h.docRepo.CreateBatch(sctx.Ctx, createdDocs, &docAudit)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryBankDetail: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryBankDetail: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryBankDetail: files uploaded to ECMS with ref %s", ecmsRef)
	}

	// Persist office_id + ho_office_id BEFORE signalling the workflow.
	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryBankDetail: failed to persist office/ho_office for %s: %v", req.RequestID, err)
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
		if len(att.AwaitingUpload) > 0 {
			r := resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, "DATA_ENTRY_IN_PROGRESS", req.OfficeID, hoOfficeID, len(documentIDs))
			applyDataEntryMissingDocs(r, missingDocs, remarks)
			r.Data.Message = fmt.Sprintf("Scan uploaded. Scans still to upload before quality check: %s.", strings.Join(att.AwaitingUpload, ", "))
			return r, nil
		}
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryBankDetail: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryBankDetail: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryBankDetail: request %s → PENDING_QC (office=%d ho_office=%d), workflow %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── QC review ────────────────────────────────────────────────────────────────

// QCReviewBankDetail records the intermediate quality-check decision and signals
// the workflow with the qc_decision signal.
func (h *BankDetailHandler) QCReviewBankDetail(
	sctx *serverRoute.Context,
	req QCReviewBankDetailRequest,
) (*resp.QCReviewResponse, error) {
	if req.Decision == "REJECT" {
		return nil, &apierrors.AppError{Code: 422, Message: "REJECT is not allowed at the QC stage. Use FORWARD to send to the approver, who can then REJECT it. Use SEND_BACK to return to the customer for corrections."}
	}
	if req.Decision == "SEND_BACK" && len(req.MissingDocuments) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "QCReviewBankDetail: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	if sr.Status != "PENDING_QC" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; only PENDING_QC requests can be QC-reviewed", req.RequestID, sr.Status)}
	}

	if req.Decision == "SEND_BACK" {
		docs, vErr := validateMissingDocsForSendBack(sr, req.MissingDocuments)
		if vErr != nil {
			return nil, vErr
		}
		req.MissingDocuments = docs
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "QCReviewBankDetail: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewBankDetail: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "PENDING_APPROVAL"
	if req.Decision == "SEND_BACK" {
		newStatus = "PENDING_DOCUMENTS" // missing-documents send-back (migration 053)
	}
	log.Info(sctx.Ctx, "QCReviewBankDetail: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)
	
	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)
	detail, err := h.bankRepo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err == nil {
		r.Data.BankDetail = &resp.BankDetailChangeSummary{
			Operation:              detail.Operation,
			OldAccountNumberMasked: detail.OldAccountNumberMasked,
			NewAccountNumberMasked: detail.NewAccountNumberMasked,
			OldIFSCCode:            detail.OldIFSCCode,
			NewIFSCCode:            detail.NewIFSCCode,
			OldBankName:            detail.OldBankName,
			NewBankName:            detail.NewBankName,
			OldBranchName:          detail.OldBranchName,
			NewBranchName:          detail.NewBranchName,
		}
	}
	return r, nil
}

// ─── approve ──────────────────────────────────────────────────────────────────

// ApproveBankDetail records the approver's decision and signals the workflow with
// the approval_decision signal. On APPROVE the workflow applies the change and
// versions the account (ADD/UPDATE) or deactivates it (DEACTIVATE).
func (h *BankDetailHandler) ApproveBankDetail(
	sctx *serverRoute.Context,
	req ApproveBankDetailRequest,
) (*resp.BankDetailApproveResponse, error) {
	if req.Decision == "REJECT" && (req.RejectionReason == nil || *req.RejectionReason == "") {
		return nil, &apierrors.AppError{Code: 422, Message: "rejection_reason is required when decision is REJECT"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}
	if sr.Status != "PENDING_APPROVAL" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; only PENDING_APPROVAL requests can be approved", req.RequestID, sr.Status)}
	}

	if req.Decision == "SEND_BACK" {
		docs, vErr := validateMissingDocsForSendBack(sr, req.MissingDocuments)
		if vErr != nil {
			return nil, vErr
		}
		req.MissingDocuments = docs
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "ApproveBankDetail: failed to get workflow state for %s: %v", req.RequestID, err)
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
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalApprovalDecision, approvalPayload); err != nil {
		log.Error(sctx.Ctx, "ApproveBankDetail: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "ApproveBankDetail: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)
	r := resp.NewBankDetailApproveResponse(req.RequestID, sr.TicketNumber, newStatus, req.Decision, time.Now().Format(time.RFC3339))
	detail, err := h.bankRepo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err == nil {
		r.Data.BankDetail = &resp.BankDetailChangeSummary{
			Operation:              detail.Operation,
			OldAccountNumberMasked: detail.OldAccountNumberMasked,
			NewAccountNumberMasked: detail.NewAccountNumberMasked,
			OldIFSCCode:            detail.OldIFSCCode,
			NewIFSCCode:            detail.NewIFSCCode,
			OldBankName:            detail.OldBankName,
			NewBankName:            detail.NewBankName,
			OldBranchName:          detail.OldBranchName,
			NewBranchName:          detail.NewBranchName,
		}
	}
	return r, nil
}
