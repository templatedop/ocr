// Package handler — MANUAL (no-OTP) Mobile Change journey (migration 043).
//
// The OTP journey (WF-NFS-006, MobileChangeHandler.InitiateMobileChange) sends
// an OTP to the existing contact and a second OTP to the new number, then
// applies the change. This handler serves the operator-assisted alternative, in
// which the customer's signed application and supporting documents carry the
// evidence instead:
//
//	CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
//	(QC SEND_BACK → DATA_ENTRY_IN_PROGRESS → re-submit → PENDING_QC)
//
// Indexing == request creation. Channel drives document capture:
//   - CP     : documents are MANDATORY at creation; data-entry is SKIPPED.
//   - IMSCPC : (and every other manual channel) documents are uploaded at the
//     data-entry stage.
//
// The QC (qc_decision) and approval (approval_decision) signals plus the
// data-entry (data_entry_submitted) signal are shared with the address / name /
// bank-detail workflows.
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

// ManualMobileChangeHandler serves the no-OTP mobile-change endpoints.
type ManualMobileChangeHandler struct {
	*serverHandler.Base

	srRepo   *repo.ServiceRequestRepository
	mcRepo   *repo.MobileChangeRepository
	docRepo  *repo.DocumentUploadRepository
	custRepo *repo.CustomerRepository
	otpRepo  *repo.OTPRepository
	tc       client.Client
	cfg      *config.Config
}

// NewManualMobileChangeHandler constructs the handler and wires dependencies
// via Uber FX.
func NewManualMobileChangeHandler(
	srRepo *repo.ServiceRequestRepository,
	mcRepo *repo.MobileChangeRepository,
	docRepo *repo.DocumentUploadRepository,
	custRepo *repo.CustomerRepository,
	otpRepo *repo.OTPRepository,
	tc client.Client,
	cfg *config.Config,
) *ManualMobileChangeHandler {
	base := serverHandler.New("ManualMobileChange").
		SetPrefix("/v1").
		AddPrefix("")
	return &ManualMobileChangeHandler{
		Base:     base,
		srRepo:   srRepo,
		mcRepo:   mcRepo,
		docRepo:  docRepo,
		custRepo: custRepo,
		otpRepo:  otpRepo,
		tc:       tc,
		cfg:      cfg,
	}
}

// validManualMobileDocTypes are the document types accepted for a manual
// mobile-change request (migration 043).
var validManualMobileDocTypes = map[string]bool{
	"MOBILE_CHANGE_APPLICATION_FORM":  true,
	"CONTACT_CHANGE_APPLICATION_FORM": true,
	"AADHAAR_CARD":                    true,
	"PAN_CARD":                        true,
	"IDENTITY_PROOF":                  true,
	"OTHER":                           true,
}

func manualMobileDocTypeError(documentType string) *apierrors.AppError {
	return &apierrors.AppError{
		Code: 422,
		Message: fmt.Sprintf(
			"invalid document_type %q — allowed: MOBILE_CHANGE_APPLICATION_FORM, CONTACT_CHANGE_APPLICATION_FORM, AADHAAR_CARD, PAN_CARD, IDENTITY_PROOF, OTHER",
			documentType,
		),
	}
}

// Routes registers the manual mobile-change HTTP routes. They sit alongside the
// OTP journey's POST /nfs/mobile-change/initiate, which is unchanged.
func (h *ManualMobileChangeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/mobile-change/manual-initiate", h.InitiateManualMobileChange).Name("Initiate Manual Mobile Change").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/mobile-change/manual-initiate", h.InitiateManualMobileChange).Name("Initiate Manual Mobile Change (CP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/mobile-change/manual-initiate", h.InitiateManualMobileChange).Name("Initiate Manual Mobile Change (AP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/mobile-change/manual-initiate", h.InitiateManualMobileChange).Name("Initiate Manual Mobile Change (CG)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/nfs/mobile-change/:request_id/data-entry", h.DataEntryMobileChange).Name("Mobile Change Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/mobile-change/:request_id/data-entry", h.DataEntryMobileChange).Name("Mobile Change Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/mobile-change/:request_id/data-entry", h.DataEntryMobileChange).Name("Mobile Change Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/mobile-change/:request_id/data-entry", h.DataEntryMobileChange).Name("Mobile Change Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/mobile-change/:request_id/qc-review", h.QCReviewMobileChange).Name("QC Review Mobile Change").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/mobile-change/:request_id/qc-review", h.QCReviewMobileChange).Name("QC Review Mobile Change (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/mobile-change/:request_id/qc-review", h.QCReviewMobileChange).Name("QC Review Mobile Change (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/mobile-change/:request_id/qc-review", h.QCReviewMobileChange).Name("QC Review Mobile Change (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/mobile-change/:request_id/approve", h.ApproveMobileChange).Name("Approve Mobile Change").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/mobile-change/:request_id/approve", h.ApproveMobileChange).Name("Approve Mobile Change (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/mobile-change/:request_id/approve", h.ApproveMobileChange).Name("Approve Mobile Change (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/mobile-change/:request_id/approve", h.ApproveMobileChange).Name("Approve Mobile Change (CG)").UserId("approved_by"),
	}
}

// ─── initiate (indexing) ─────────────────────────────────────────────────────

// InitiateManualMobileChange creates a MOBILE_CHANGE request with
// auth_method=MANUAL and starts ManualMobileChangeWorkflow, which sends an OTP to the
// NEW number; verify it via POST /nfs/otp/:request_id/verify-otp before data entry.
func (h *ManualMobileChangeHandler) InitiateManualMobileChange(
	sctx *serverRoute.Context,
	req InitiateManualMobileChangeRequest,
) (*resp.ManualContactChangeInitiateResponse, error) {

	// Office is mandatory for the manual journey and must be 8 digits.
	if req.OfficeID == nil || *req.OfficeID == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for manual mobile change"}
	}
	if len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}

	// Validate customer exists.
	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID); err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	// Snapshot the current primary mobile so QC / the approver can see the delta.
	currentMobile, _, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to fetch contact for customer %d: %v", req.CustomerID, err)
		return nil, err
	}
	newMobile := strings.TrimSpace(req.NewMobileNumber)
	if currentMobile != "" && currentMobile == newMobile {
		return nil, &apierrors.AppError{Code: 422, Message: "new_mobile_number is the same as the registered mobile number"}
	}

	// VR-NFS-015: one active request per customer per type.
	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.CustomerID, "MOBILE_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		return nil, &apierrors.AppError{
			Code:    409,
			Message: fmt.Sprintf("pending request exists: %s. Complete or withdraw it first", existingTicket),
		}
	}

	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "MOBILE_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: ticket number generation failed: %v", err)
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
	detail.NewMobileNumber = newMobile
	detail.CreatedBy = createdBy
	if currentMobile != "" {
		old := currentMobile
		detail.OldMobileNumber = &old
	}

	// Resolve the servicing office's Head Office.
	hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
		return nil, officeLookupAppError(err)
	}
	sr.HOOfficeID = &hoID

	// Documents at request creation (indexing == request creation).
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
		if !validManualMobileDocTypes[req.DocumentType] {
			return nil, manualMobileDocTypeError(req.DocumentType)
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

	// Persist the request, then the change detail (BR-NFS-016: both audited).
	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","channel":"%s","auth_method":"MANUAL"}`, ticketNumber, req.Channel),
		PerformedByID: createdBy,
		Channel:       &sr.Channel,
		OfficeID:      req.OfficeID,
		Notes:         strPtr("Manual mobile change request created (indexing)"),
	}
	if err := h.srRepo.Create(sctx.Ctx, &sr, &audit); err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to create service request: %v", err)
		return nil, err
	}

	detailAudit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"new_mobile_number":"%s"}`, newMobile),
		PerformedByID: createdBy,
		Channel:       &sr.Channel,
		OfficeID:      req.OfficeID,
		Notes:         strPtr("Manual mobile change detail created"),
	}
	if err := h.mcRepo.CreateMobileChangeDetail(sctx.Ctx, &detail, &detailAudit); err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to create mobile change detail: %v", err)
		return nil, err
	}

	// Persist and upload the indexing documents.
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
			log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to persist documents for %s: %v", sr.RequestID, err)
			return nil, err
		}
		documentsReceived = len(documentIDs)

		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateManualMobileChange: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	// SLA deadline (BR-NFS-002).
	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	dl := time.Now().AddDate(0, 0, slaDays)
	if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, sr.RequestID, dl); err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to set SLA deadline for %s: %v", sr.RequestID, err)
		return nil, err
	}
	deadline := dl.Format("2006-01-02")

	wfInput := workflows.ManualContactChangeWorkflowInput{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   req.CustomerID,
		PolicyNumber: req.PolicyNumber,
		NewValue:     newMobile,
		Channel:      req.Channel,
		OfficeID:     int64Deref(req.OfficeID),
		InitiatedBy:  customerIDStr,
		CreatedBy:    createdBy,
		SLADays:      slaDays,
	}
	workflowID := workflows.ManualMobileChangeWorkflowIDPrefix + sr.RequestID
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
	if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualMobileChangeWorkflow, wfInput); err != nil {
		log.Error(sctx.Ctx, "InitiateManualMobileChange: failed to start ManualMobileChangeWorkflow: %v", err)
		return nil, err
	}
	log.Info(sctx.Ctx, "InitiateManualMobileChange: started workflow %s slaDeadline=%s", workflowID, deadline)

	// The workflow has only been started. Wait for it to report whether the OTP
	// to the NEW mobile number was really issued before telling the caller to enter it.
	otpSent, err := awaitContactOTP(sctx.Ctx, h.tc, "InitiateManualMobileChange", workflowID)
	if err != nil {
		return nil, err
	}

	nextStep := "Request created. Enter the OTP sent to the new number to verify it; data entry follows."
	if req.Channel == workflows.ChannelCP {
		nextStep = "Request created. Enter the OTP sent to the new number to verify it; QC review follows."
	}
	r := resp.NewManualContactChangeInitiateResponse(
		&sr, resp.ContactChangeKindMobile, newMobile, &deadline, documentsReceived, nextStep, otpSent,
	)
	return r, nil
}

// ─── data entry ──────────────────────────────────────────────────────────────

// DataEntryMobileChange records the operator's office selection, supporting
// documents and any correction to the captured number, then signals the
// workflow to advance to PENDING_QC.
func (h *ManualMobileChangeHandler) DataEntryMobileChange(
	sctx *serverRoute.Context,
	req ManualMobileChangeDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}
	if !validManualMobileDocTypes[req.DocumentType] {
		return nil, manualMobileDocTypeError(req.DocumentType)
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryMobileChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	// Data-entry actor → service_request.updated_by + audit_log.performed_by.
	dataEntryBy := resolveDataEntryBy(req.UpdatedBy, req.UploadedBy)
	if dataEntryBy == "" {
		return nil, errDataEntryActorRequired
	}
	if sr.RequestType != "MOBILE_CHANGE" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is a %s request", req.RequestID, sr.RequestType)}
	}
	if sr.Status != "DATA_ENTRY_IN_PROGRESS" && sr.Status != "CREATED" && sr.Status != "PENDING_DOCUMENTS" {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("request %s is in status %s; data entry is only allowed for DATA_ENTRY_IN_PROGRESS requests", req.RequestID, sr.Status),
		}
	}

	if err := requireVerifiedNewContact(sctx.Ctx, h.otpRepo, sr.RequestID, manualOTPPurposeMobile); err != nil {
		return nil, err
	}

	// Validate every file (size + mime) before any side effects.
	mimeTypes := make([]string, 0, len(req.File))
	for _, file := range req.File {
		mimeType, vErr := ValidateUploadDocument(sctx, file)
		if vErr != nil {
			return nil, vErr
		}
		mimeTypes = append(mimeTypes, mimeType)
	}

	// Operator correction to the captured number, recorded with its own audit row.
	if req.NewMobileNumber != nil && strings.TrimSpace(*req.NewMobileNumber) != "" {
		corrected := strings.TrimSpace(*req.NewMobileNumber)
		existing, gErr := h.mcRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if gErr != nil {
			log.Error(sctx.Ctx, "DataEntryMobileChange: failed to load detail for %s: %v", req.RequestID, gErr)
			return nil, gErr
		}
		if existing == nil {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("mobile change detail not found for request %s", req.RequestID)}
		}
		if existing.NewMobileNumber != corrected {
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
		log.Error(sctx.Ctx, "DataEntryMobileChange: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryMobileChange: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryMobileChange: files uploaded to ECMS with ref %s", ecmsRef)
	}

	// Persist office_id + ho_office_id BEFORE signalling the workflow.
	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryMobileChange: failed to persist office/ho_office for %s: %v", req.RequestID, err)
		return nil, err
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryMobileChange: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryMobileChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryMobileChange: request %s → PENDING_QC (office=%d ho_office=%d), workflow %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── QC review ───────────────────────────────────────────────────────────────

// QCReviewMobileChange records the intermediate quality-check decision and
// signals the workflow with qc_decision.
func (h *ManualMobileChangeHandler) QCReviewMobileChange(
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
		log.Error(sctx.Ctx, "QCReviewMobileChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	if sr.Status != "PENDING_QC" {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("request %s is in status %s; only PENDING_QC requests can be QC-reviewed", req.RequestID, sr.Status),
		}
	}
	if err := requireVerifiedNewContact(sctx.Ctx, h.otpRepo, sr.RequestID, manualOTPPurposeMobile); err != nil {
		return nil, err
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "QCReviewMobileChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewMobileChange: failed to signal workflow %s: %v", wfID, err)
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
	log.Info(sctx.Ctx, "QCReviewMobileChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)

	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)
	if detail, dErr := h.mcRepo.GetByRequestID(sctx.Ctx, req.RequestID); dErr == nil && detail != nil {
		r.Data.MobileDetail = &resp.MobileChangeSummary{
			OldMobileNumber: detail.OldMobileNumber,
			NewMobileNumber: detail.NewMobileNumber,
		}
	}
	return r, nil
}

// ─── approve ─────────────────────────────────────────────────────────────────

// ApproveMobileChange records the approver's decision and signals the workflow
// with approval_decision. On APPROVE the workflow applies the change, versions
// the contact and marks the request COMPLETED.
func (h *ManualMobileChangeHandler) ApproveMobileChange(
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
		log.Error(sctx.Ctx, "ApproveMobileChange: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "ApproveMobileChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "ApproveMobileChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)
	r := resp.NewContactChangeApproveResponse(
		req.RequestID, sr.TicketNumber, resp.ContactChangeKindMobile,
		req.Decision, newStatus, time.Now().Format(time.RFC3339),
	)
	if detail, dErr := h.mcRepo.GetByRequestID(sctx.Ctx, req.RequestID); dErr == nil && detail != nil {
		r.Data.MobileDetail = &resp.MobileChangeSummary{
			OldMobileNumber: detail.OldMobileNumber,
			NewMobileNumber: detail.NewMobileNumber,
		}
	}
	return r, nil
}
