// Package handler — MANUAL (no-OTP) Email Change journey (migration 043).
//
// The OTP journey (WF-NFS-007, EmailChangeHandler.InitiateEmailChange) sends an
// OTP to the existing contact and a second OTP to the new address, then applies
// the change. This handler serves the operator-assisted alternative, in which
// the customer's signed application and supporting documents carry the evidence
// instead:
//
//	CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
//	(QC SEND_BACK → DATA_ENTRY_IN_PROGRESS → re-submit → PENDING_QC)
//
// Indexing == request creation. Channel drives document capture:
//   - CP     : documents are MANDATORY at creation; data-entry is SKIPPED.
//   - IMSCPC : (and every other manual channel) documents are uploaded at the
//     data-entry stage.
package handler

import (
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
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// ManualEmailChangeHandler serves the no-OTP email-change endpoints.
type ManualEmailChangeHandler struct {
	*serverHandler.Base

	srRepo   *repo.ServiceRequestRepository
	ecRepo   *repo.EmailChangeRepository
	docRepo  *repo.DocumentUploadRepository
	custRepo *repo.CustomerRepository
	otpRepo  *repo.OTPRepository
	tc       client.Client
	cfg      *config.Config
}

// NewManualEmailChangeHandler constructs the handler and wires dependencies via
// Uber FX.
func NewManualEmailChangeHandler(
	srRepo *repo.ServiceRequestRepository,
	ecRepo *repo.EmailChangeRepository,
	docRepo *repo.DocumentUploadRepository,
	custRepo *repo.CustomerRepository,
	otpRepo *repo.OTPRepository,
	tc client.Client,
	cfg *config.Config,
) *ManualEmailChangeHandler {
	base := serverHandler.New("ManualEmailChange").
		SetPrefix("/v1").
		AddPrefix("")
	return &ManualEmailChangeHandler{
		Base:     base,
		srRepo:   srRepo,
		ecRepo:   ecRepo,
		docRepo:  docRepo,
		custRepo: custRepo,
		otpRepo:  otpRepo,
		tc:       tc,
		cfg:      cfg,
	}
}

// validManualEmailDocTypes are the document types accepted for a manual
// email-change request (migration 043).
var validManualEmailDocTypes = map[string]bool{
	"EMAIL_CHANGE_APPLICATION_FORM":   true,
	"CONTACT_CHANGE_APPLICATION_FORM": true,
	"AADHAAR_CARD":                    true,
	"PAN_CARD":                        true,
	"IDENTITY_PROOF":                  true,
	"OTHER":                           true,
}

func manualEmailDocTypeError(documentType string) *apierrors.AppError {
	return &apierrors.AppError{
		Code: 422,
		Message: fmt.Sprintf(
			"invalid document_type %q — allowed: EMAIL_CHANGE_APPLICATION_FORM, CONTACT_CHANGE_APPLICATION_FORM, AADHAAR_CARD, PAN_CARD, IDENTITY_PROOF, OTHER",
			documentType,
		),
	}
}

// Routes registers the manual email-change HTTP routes. They sit alongside the
// OTP journey's POST /nfs/email-change/initiate, which is unchanged.
func (h *ManualEmailChangeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/email-change/manual-initiate", h.InitiateManualEmailChange).Name("Initiate Manual Email Change").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/email-change/manual-initiate", h.InitiateManualEmailChange).Name("Initiate Manual Email Change (CP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/email-change/manual-initiate", h.InitiateManualEmailChange).Name("Initiate Manual Email Change (AP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/email-change/manual-initiate", h.InitiateManualEmailChange).Name("Initiate Manual Email Change (CG)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/nfs/email-change/:request_id/data-entry", h.DataEntryEmailChange).Name("Email Change Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/email-change/:request_id/data-entry", h.DataEntryEmailChange).Name("Email Change Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/email-change/:request_id/data-entry", h.DataEntryEmailChange).Name("Email Change Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/email-change/:request_id/data-entry", h.DataEntryEmailChange).Name("Email Change Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/email-change/:request_id/qc-review", h.QCReviewEmailChange).Name("QC Review Email Change").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/email-change/:request_id/qc-review", h.QCReviewEmailChange).Name("QC Review Email Change (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/email-change/:request_id/qc-review", h.QCReviewEmailChange).Name("QC Review Email Change (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/email-change/:request_id/qc-review", h.QCReviewEmailChange).Name("QC Review Email Change (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/email-change/:request_id/approve", h.ApproveEmailChange).Name("Approve Email Change").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/email-change/:request_id/approve", h.ApproveEmailChange).Name("Approve Email Change (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/email-change/:request_id/approve", h.ApproveEmailChange).Name("Approve Email Change (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/email-change/:request_id/approve", h.ApproveEmailChange).Name("Approve Email Change (CG)").UserId("approved_by"),
	}
}

// ─── initiate (indexing) ─────────────────────────────────────────────────────

// InitiateManualEmailChange creates an EMAIL_CHANGE request with
// auth_method=MANUAL and starts ManualEmailChangeWorkflow. No OTP is sent.
func (h *ManualEmailChangeHandler) InitiateManualEmailChange(
	sctx *serverRoute.Context,
	req InitiateManualEmailChangeRequest,
) (*resp.ManualContactChangeInitiateResponse, error) {

	if req.OfficeID == nil || *req.OfficeID == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for manual email change"}
	}
	if len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}

	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID); err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	// Snapshot the current primary email so QC / the approver can see the delta.
	_, currentEmail, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to fetch contact for customer %d: %v", req.CustomerID, err)
		return nil, err
	}
	newEmail := strings.TrimSpace(req.NewEmail)
	if currentEmail != "" && strings.EqualFold(currentEmail, newEmail) {
		return nil, &apierrors.AppError{Code: 422, Message: "new_email is the same as the registered email address"}
	}

	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.CustomerID, "EMAIL_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		return nil, &apierrors.AppError{
			Code:    409,
			Message: fmt.Sprintf("pending request exists: %s. Complete or withdraw it first", existingTicket),
		}
	}

	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "EMAIL_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: ticket number generation failed: %v", err)
		return nil, err
	}

	sr, detail := req.ToDomain()
	sr.RequestID = uuid.New().String()
	sr.TicketNumber = ticketNumber
	sr.InitiatedBy = req.CustomerID
	customerIDStr := strconv.FormatInt(req.CustomerID, 10)
	createdBy := resolveCreatedBy(req.Channel, req.CreatedBy, customerIDStr) // channel=IMS → IMS user
	sr.CreatedBy = createdBy

	detail.DetailID = uuid.New().String()
	detail.RequestID = sr.RequestID
	detail.NewEmail = newEmail
	detail.CreatedBy = createdBy
	if currentEmail != "" {
		old := currentEmail
		detail.OldEmail = &old
	}

	hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
		return nil, officeLookupAppError(err)
	}
	sr.HOOfficeID = &hoID

	if req.Channel == workflows.ChannelCP && len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required at creation for the CP channel"}
	}
	uploadedBy := req.UploadedBy
	if uploadedBy == "" {
		uploadedBy = customerIDStr
	}
	var createdDocs []domain.DocumentUpload
	if len(req.File) > 0 {
		if req.DocumentType == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "document_type is required when uploading files"}
		}
		if !validManualEmailDocTypes[req.DocumentType] {
			return nil, manualEmailDocTypeError(req.DocumentType)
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

	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","channel":"%s","auth_method":"MANUAL"}`, ticketNumber, req.Channel),
		PerformedByID: createdBy,
		Channel:       &sr.Channel,
		OfficeID:      req.OfficeID,
		Notes:         strPtr("Manual email change request created (indexing)"),
	}
	if err := h.srRepo.Create(sctx.Ctx, &sr, &audit); err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to create service request: %v", err)
		return nil, err
	}

	detailAudit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"new_email":"%s"}`, newEmail),
		PerformedByID: createdBy,
		Channel:       &sr.Channel,
		OfficeID:      req.OfficeID,
		Notes:         strPtr("Manual email change detail created"),
	}
	if err := h.ecRepo.CreateEmailChangeDetail(sctx.Ctx, &detail, &detailAudit); err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to create email change detail: %v", err)
		return nil, err
	}

	documentsReceived := 0
	if len(createdDocs) > 0 {
		docAudit := domain.AuditLog{
			AuditID:       uuid.New().String(),
			RequestID:     sr.RequestID,
			ActionType:    "DOCUMENT_UPLOAD",
			NewValueJSON:  fmt.Sprintf(`{"documents":%d,"document_type":"%s","stage":"INDEXING"}`, len(createdDocs), req.DocumentType),
			PerformedByID: uploadedBy,
			Channel:       &sr.Channel,
			OfficeID:      req.OfficeID,
		}
		documentIDs, err := h.docRepo.CreateBatch(sctx.Ctx, createdDocs, &docAudit)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to persist documents for %s: %v", sr.RequestID, err)
			return nil, err
		}
		documentsReceived = len(documentIDs)

		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateManualEmailChange: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	dl := time.Now().AddDate(0, 0, slaDays)
	if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, sr.RequestID, dl); err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to set SLA deadline for %s: %v", sr.RequestID, err)
		return nil, err
	}
	deadline := dl.Format("2006-01-02")

	wfInput := workflows.ManualContactChangeWorkflowInput{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   req.CustomerID,
		PolicyNumber: req.PolicyNumber,
		NewValue:     newEmail,
		Channel:      req.Channel,
		OfficeID:     int64Deref(req.OfficeID),
		InitiatedBy:  customerIDStr,
		CreatedBy:    createdBy,
		SLADays:      slaDays,
	}
	workflowID := workflows.ManualEmailChangeWorkflowIDPrefix + sr.RequestID
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
	if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualEmailChangeWorkflow, wfInput); err != nil {
		log.Error(sctx.Ctx, "InitiateManualEmailChange: failed to start ManualEmailChangeWorkflow: %v", err)
		return nil, err
	}
	log.Info(sctx.Ctx, "InitiateManualEmailChange: started workflow %s slaDeadline=%s", workflowID, deadline)

	// The workflow has only been started. Wait for it to report whether the OTP
	// to the NEW email address was really issued before telling the caller to enter it.
	otpSent, err := awaitContactOTP(sctx.Ctx, h.tc, "InitiateManualEmailChange", workflowID)
	if err != nil {
		return nil, err
	}

	nextStep := "Request created. Enter the OTP sent to the new email address to verify it; data entry follows."
	if req.Channel == workflows.ChannelCP {
		nextStep = "Request created. Enter the OTP sent to the new email address to verify it; QC review follows."
	}
	r := resp.NewManualContactChangeInitiateResponse(
		&sr, resp.ContactChangeKindEmail, newEmail, &deadline, documentsReceived, nextStep, otpSent,
	)
	return r, nil
}

// ─── data entry ──────────────────────────────────────────────────────────────

// DataEntryEmailChange records the operator's office selection, supporting
// documents and any correction to the captured address, then signals the
// workflow to advance to PENDING_QC.
func (h *ManualEmailChangeHandler) DataEntryEmailChange(
	sctx *serverRoute.Context,
	req ManualEmailChangeDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}
	if !validManualEmailDocTypes[req.DocumentType] {
		return nil, manualEmailDocTypeError(req.DocumentType)
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryEmailChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	// Data-entry actor → service_request.updated_by + audit_log.performed_by.
	dataEntryBy := resolveDataEntryBy(req.UpdatedBy, req.UploadedBy)
	if dataEntryBy == "" {
		return nil, errDataEntryActorRequired
	}
	if sr.RequestType != "EMAIL_CHANGE" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is a %s request", req.RequestID, sr.RequestType)}
	}
	if sr.Status != "DATA_ENTRY_IN_PROGRESS" && sr.Status != "CREATED" && sr.Status != "PENDING_DOCUMENTS" {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("request %s is in status %s; data entry is only allowed for DATA_ENTRY_IN_PROGRESS requests", req.RequestID, sr.Status),
		}
	}

	if err := requireVerifiedNewContact(sctx.Ctx, h.otpRepo, sr.RequestID, manualOTPPurposeEmail); err != nil {
		return nil, err
	}

	mimeTypes := make([]string, 0, len(req.File))
	for _, file := range req.File {
		mimeType, vErr := ValidateUploadDocument(sctx, file)
		if vErr != nil {
			return nil, vErr
		}
		mimeTypes = append(mimeTypes, mimeType)
	}

	// Operator correction to the captured address, with its own audit row.
	if req.NewEmail != nil && strings.TrimSpace(*req.NewEmail) != "" {
		corrected := strings.TrimSpace(*req.NewEmail)
		existing, gErr := h.ecRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if gErr != nil {
			log.Error(sctx.Ctx, "DataEntryEmailChange: failed to load detail for %s: %v", req.RequestID, gErr)
			return nil, gErr
		}
		if existing == nil {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("email change detail not found for request %s", req.RequestID)}
		}
		if existing.NewEmail != corrected {
			return nil, errNewContactLocked
		}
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
		NewValueJSON:  dataEntryAuditJSON(fmt.Sprintf(`{"documents":%d,"document_type":"%s","stage":"DATA_ENTRY"}`, len(createdDocs), req.DocumentType), missingDocs, remarks),
		PerformedByID: dataEntryBy,
		Notes:         remarks,
		Channel:       &sr.Channel,
		OfficeID:      &req.OfficeID,
	}
	documentIDs, err := h.docRepo.CreateBatch(sctx.Ctx, createdDocs, &docAudit)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryEmailChange: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryEmailChange: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryEmailChange: files uploaded to ECMS with ref %s", ecmsRef)
	}

	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryEmailChange: failed to persist office/ho_office for %s: %v", req.RequestID, err)
		return nil, err
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryEmailChange: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryEmailChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryEmailChange: request %s → PENDING_QC (office=%d ho_office=%d), workflow %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── QC review ───────────────────────────────────────────────────────────────

// QCReviewEmailChange records the intermediate quality-check decision and
// signals the workflow with qc_decision.
func (h *ManualEmailChangeHandler) QCReviewEmailChange(
	sctx *serverRoute.Context,
	req QCReviewContactChangeRequest,
) (*resp.QCReviewResponse, error) {
	if req.Decision == "SEND_BACK" && len(req.MissingDocuments) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "QCReviewEmailChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	if sr.Status != "PENDING_QC" {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("request %s is in status %s; only PENDING_QC requests can be QC-reviewed", req.RequestID, sr.Status),
		}
	}
	if err := requireVerifiedNewContact(sctx.Ctx, h.otpRepo, sr.RequestID, manualOTPPurposeEmail); err != nil {
		return nil, err
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "QCReviewEmailChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewEmailChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "PENDING_APPROVAL"
	if req.Decision == "SEND_BACK" {
		if sr.Channel == "Portal" || sr.Channel == workflows.ChannelCP {
			newStatus = "PENDING_DOCUMENTS"
		} else {
			newStatus = "DATA_ENTRY_IN_PROGRESS"
		}
	}
	log.Info(sctx.Ctx, "QCReviewEmailChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)

	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)
	if detail, dErr := h.ecRepo.GetByRequestID(sctx.Ctx, req.RequestID); dErr == nil && detail != nil {
		r.Data.EmailDetail = &resp.EmailChangeSummary{
			OldEmail: detail.OldEmail,
			NewEmail: detail.NewEmail,
		}
	}
	return r, nil
}

// ─── approve ─────────────────────────────────────────────────────────────────

// ApproveEmailChange records the approver's decision and signals the workflow
// with approval_decision. On APPROVE the workflow applies the change, versions
// the contact and marks the request COMPLETED.
func (h *ManualEmailChangeHandler) ApproveEmailChange(
	sctx *serverRoute.Context,
	req ApproveContactChangeRequest,
) (*resp.ContactChangeApproveResponse, error) {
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
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("request %s is in status %s; only PENDING_APPROVAL requests can be approved", req.RequestID, sr.Status),
		}
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "ApproveEmailChange: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "ApproveEmailChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "ApproveEmailChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)
	r := resp.NewContactChangeApproveResponse(
		req.RequestID, sr.TicketNumber, resp.ContactChangeKindEmail,
		req.Decision, newStatus, time.Now().Format(time.RFC3339),
	)
	if detail, dErr := h.ecRepo.GetByRequestID(sctx.Ctx, req.RequestID); dErr == nil && detail != nil {
		r.Data.EmailDetail = &resp.EmailChangeSummary{
			OldEmail: detail.OldEmail,
			NewEmail: detail.NewEmail,
		}
	}
	return r, nil
}
