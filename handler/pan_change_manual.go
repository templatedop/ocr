// Package handler — manual PAN change journey (request_type PAN_CHANGE,
// migration 063).
//
//	CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
//
// Indexing == request creation. Channel drives document capture:
//   - CP     : documents are MANDATORY at indexing; data entry is SKIPPED and the
//     request goes straight to QC.
//   - IMS / IMSCPC (and every other manual channel): documents are uploaded at
//     the data-entry stage.
//
// Send-back for missing documents (migration 053) is available from data entry
// (missing_documents), QC (SEND_BACK) and the approver (SEND_BACK). Receipt,
// listing and withdrawal use the shared endpoints:
//
//	POST /nfs/requests/{request_id}/documents-received
//	GET  /nfs/requests/{request_id}/missing-documents
//	POST /nfs/requests/{request_id}/withdraw
//
// Only the PAN format is checked here; validating the PAN against the Income
// Tax service is a later stage.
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

// PANChangeHandler serves the manual PAN change endpoints.
type PANChangeHandler struct {
	*serverHandler.Base

	srRepo   *repo.ServiceRequestRepository
	panRepo  *repo.PANChangeRepository
	docRepo  *repo.DocumentUploadRepository
	custRepo *repo.CustomerRepository
	tc       client.Client
	cfg      *config.Config
}

// NewPANChangeHandler constructs the handler and wires dependencies via Uber FX.
func NewPANChangeHandler(
	srRepo *repo.ServiceRequestRepository,
	panRepo *repo.PANChangeRepository,
	docRepo *repo.DocumentUploadRepository,
	custRepo *repo.CustomerRepository,
	tc client.Client,
	cfg *config.Config,
) *PANChangeHandler {
	base := serverHandler.New("PANChange").
		SetPrefix("/v1").
		AddPrefix("")
	return &PANChangeHandler{
		Base:     base,
		srRepo:   srRepo,
		panRepo:  panRepo,
		docRepo:  docRepo,
		custRepo: custRepo,
		tc:       tc,
		cfg:      cfg,
	}
}

// validPANDocTypes are the document types accepted for a PAN change; they match
// the PAN_CHANGE rule in domain.NFSDocRules.
var validPANDocTypes = map[string]bool{
	string(domain.DocTypePANCard):                  true,
	string(domain.DocTypePANChangeApplicationForm): true,
	string(domain.DocTypeIdentityProof):            true,
}

func panDocTypeError(documentType string) *apierrors.AppError {
	return &apierrors.AppError{
		Code:    422,
		Message: fmt.Sprintf("invalid document_type %q — allowed: PAN_CARD, PAN_CHANGE_APPLICATION_FORM, IDENTITY_PROOF", documentType),
	}
}

// cleanPAN normalises a PAN and checks its format.
func cleanPAN(field, raw string) (string, error) {
	pan := domain.NormalizePAN(raw)
	if !domain.IsValidPANFormat(pan) {
		return "", &apierrors.AppError{Code: 422, Message: fmt.Sprintf("%s must be a valid PAN (5 letters, 4 digits, 1 letter, e.g. ABCDE1234F)", field)}
	}
	return pan, nil
}

// Routes registers the manual PAN change routes.
func (h *PANChangeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/pan-change/initiate", h.InitiatePANChange).Name("Initiate Manual PAN Change").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/pan-change/initiate", h.InitiatePANChange).Name("Initiate Manual PAN Change (CP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/pan-change/initiate", h.InitiatePANChange).Name("Initiate Manual PAN Change (AP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/pan-change/initiate", h.InitiatePANChange).Name("Initiate Manual PAN Change (CG)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/nfs/pan-change/:request_id/data-entry", h.DataEntryPANChange).Name("PAN Change Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/pan-change/:request_id/data-entry", h.DataEntryPANChange).Name("PAN Change Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/pan-change/:request_id/data-entry", h.DataEntryPANChange).Name("PAN Change Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/pan-change/:request_id/data-entry", h.DataEntryPANChange).Name("PAN Change Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/pan-change/:request_id/qc-review", h.QCReviewPANChange).Name("QC Review PAN Change").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/pan-change/:request_id/qc-review", h.QCReviewPANChange).Name("QC Review PAN Change (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/pan-change/:request_id/qc-review", h.QCReviewPANChange).Name("QC Review PAN Change (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/pan-change/:request_id/qc-review", h.QCReviewPANChange).Name("QC Review PAN Change (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/pan-change/:request_id/approve", h.ApprovePANChange).Name("Approve PAN Change").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/pan-change/:request_id/approve", h.ApprovePANChange).Name("Approve PAN Change (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/pan-change/:request_id/approve", h.ApprovePANChange).Name("Approve PAN Change (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/pan-change/:request_id/approve", h.ApprovePANChange).Name("Approve PAN Change (CG)").UserId("approved_by"),
	}
}

// getPANRequest loads a service request and checks it is a PAN change.
func (h *PANChangeHandler) getPANRequest(sctx *serverRoute.Context, op, requestID string) (*domain.ServiceRequest, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, requestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", requestID)}
		}
		log.Error(sctx.Ctx, "%s: failed to fetch request %s: %v", op, requestID, err)
		return nil, err
	}
	if sr.RequestType != domain.PANChangeRequestType {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is a %s request, not a PAN change", requestID, sr.RequestType)}
	}
	return sr, nil
}

// panSummary returns the PAN change summary of a request, or nil.
func (h *PANChangeHandler) panSummary(sctx *serverRoute.Context, requestID string) *resp.PANChangeSummary {
	detail, err := h.panRepo.GetByRequestID(sctx.Ctx, requestID)
	if err != nil {
		return nil
	}
	return resp.BuildPANChangeSummary(detail)
}

// ─── initiate (indexing) ─────────────────────────────────────────────────────

// InitiatePANChange creates a PAN_CHANGE request (auth_method MANUAL) and
// starts ManualPANChangeWorkflow. CP must attach the documents here; the other
// channels attach them at data entry.
func (h *PANChangeHandler) InitiatePANChange(
	sctx *serverRoute.Context,
	req InitiateManualPANChangeRequest,
) (*resp.PANChangeInitiateResponse, error) {
	// Office is mandatory for the manual journey and must be 8 digits.
	if req.OfficeID == nil || *req.OfficeID == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for manual PAN change"}
	}
	if len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}

	newPAN, err := cleanPAN("new_pan", req.NewPAN)
	if err != nil {
		return nil, err
	}

	// CP indexes with the documents (data entry is skipped for CP).
	if req.Channel == workflows.ChannelCP && len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required at creation for the CP channel"}
	}
	if len(req.File) > 0 {
		if req.DocumentType == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "document_type is required when uploading files"}
		}
		if !validPANDocTypes[req.DocumentType] {
			return nil, panDocTypeError(req.DocumentType)
		}
	}

	// Validate customer exists.
	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "InitiatePANChange: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	// Snapshot the PAN on file so QC / the approver see the change.
	currentPAN, currentEnc, currentMasked, hasPAN, err := h.panRepo.GetCurrentPAN(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiatePANChange: failed to fetch current PAN for customer %d: %v", req.CustomerID, err)
		return nil, err
	}
	if hasPAN && domain.NormalizePAN(currentPAN) == newPAN {
		return nil, &apierrors.AppError{Code: 422, Message: "new_pan is the same as the PAN already registered for the customer"}
	}

	// VR-NFS-015: one active request per customer per type.
	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.CustomerID, domain.PANChangeRequestType)
	if err != nil {
		log.Error(sctx.Ctx, "InitiatePANChange: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		return nil, &apierrors.AppError{
			Code:    409,
			Message: fmt.Sprintf("pending PAN change request exists: %s. Complete or withdraw it first", existingTicket),
		}
	}

	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, domain.PANChangeRequestType)
	if err != nil {
		log.Error(sctx.Ctx, "InitiatePANChange: ticket number generation failed: %v", err)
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
	detail.NewPAN = newPAN
	detail.CreatedBy = createdBy
	if hasPAN {
		detail.OldPANEncrypted = currentEnc
		detail.OldPANMasked = currentMasked
	}

	// Resolve the servicing office's Head Office.
	hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiatePANChange: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
		return nil, officeLookupAppError(err)
	}
	sr.HOOfficeID = &hoID

	// Documents at indexing (CP).
	uploadedBy := req.UploadedBy
	if uploadedBy == "" {
		uploadedBy = customerIDStr
	}
	var createdDocs []domain.DocumentUpload
	if len(req.File) > 0 {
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

	// SLA deadline (BR-NFS-002), stored with the request.
	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	dl := time.Now().AddDate(0, 0, slaDays)
	sr.SLADeadline = &dl
	deadline := dl.Format("2006-01-02")

	// Request + detail + audit (+ documents) in one transaction (BR-NFS-016).
	// The audit row carries the masked PAN only.
	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","channel":"%s","auth_method":"MANUAL","new_pan_masked":"%s"}`, ticketNumber, req.Channel, maskPANForAudit(newPAN)),
		PerformedByID: createdBy,
		Channel:       &sr.Channel,
		OfficeID:      req.OfficeID,
		Notes:         strPtr("Manual PAN change request created (indexing)"),
	}
	docIDs, err := h.panRepo.CreatePANChangeRequestWithDocs(sctx.Ctx, &sr, &detail, &audit, createdDocs)
	if err != nil {
		log.Error(sctx.Ctx, "InitiatePANChange: failed to create service request: %v", err)
		return nil, err
	}

	// Upload the indexing documents to ECMS after the DB transaction succeeds.
	if len(createdDocs) > 0 && len(docIDs) > 0 {
		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, docIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiatePANChange: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiatePANChange: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	wfInput := workflows.PANChangeWorkflowInput{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   req.CustomerID,
		PolicyNumber: req.PolicyNumber,
		Channel:      req.Channel,
		OfficeID:     int64Deref(req.OfficeID),
		InitiatedBy:  customerIDStr,
		CreatedBy:    createdBy,
		SLADays:      slaDays,
		// Missing-documents timers (migration 053); 0 → 3-day reminder / 7-day withdrawal.
		MissingDocReminderDays: h.cfg.GetInt(constants.MissingDocsConfigReminderDays),
		MissingDocExpiryDays:   h.cfg.GetInt(constants.MissingDocsConfigExpiryDays),
	}
	workflowID := workflows.ManualPANChangeWorkflowIDPrefix + sr.RequestID
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
	if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualPANChangeWorkflow, wfInput); err != nil {
		log.Error(sctx.Ctx, "InitiatePANChange: failed to start ManualPANChangeWorkflow: %v", err)
		return nil, err
	}
	log.Info(sctx.Ctx, "InitiatePANChange: started workflow %s slaDeadline=%s", workflowID, deadline)

	nextStep := "PAN change request created. Awaiting data entry."
	if req.Channel == workflows.ChannelCP {
		nextStep = "PAN change request created. Awaiting QC review."
	}
	return resp.NewPANChangeInitiateResponse(&sr, &detail, &deadline, len(docIDs), nextStep), nil
}

// maskPANForAudit masks a PAN for audit / log lines (AB******4F).
func maskPANForAudit(pan string) string {
	if len(pan) < 4 {
		return strings.Repeat("*", len(pan))
	}
	return pan[:2] + strings.Repeat("*", len(pan)-4) + pan[len(pan)-2:]
}

// ─── data entry ──────────────────────────────────────────────────────────────

// DataEntryPANChange records the office, the supporting documents and an
// optional correction of the PAN, then signals the workflow (→ PENDING_QC, or
// PENDING_DOCUMENTS when documents are listed as missing).
func (h *PANChangeHandler) DataEntryPANChange(
	sctx *serverRoute.Context,
	req PANChangeDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}
	if !validPANDocTypes[req.DocumentType] {
		return nil, panDocTypeError(req.DocumentType)
	}
	var correctedPAN string
	if req.NewPAN != nil && strings.TrimSpace(*req.NewPAN) != "" {
		p, err := cleanPAN("new_pan", *req.NewPAN)
		if err != nil {
			return nil, err
		}
		correctedPAN = p
	}

	sr, err := h.getPANRequest(sctx, "DataEntryPANChange", req.RequestID)
	if err != nil {
		return nil, err
	}
	// Data-entry actor → service_request.updated_by + audit_log.performed_by.
	dataEntryBy := resolveDataEntryBy(req.UpdatedBy, req.UploadedBy)
	if dataEntryBy == "" {
		return nil, errDataEntryActorRequired
	}
	// Missing-documents send-back: the documents are first recorded at the post
	// office via documents-received; the workflow then moves the request to
	// DATA_ENTRY_IN_PROGRESS, where their scans are uploaded here before QC.
	if sr.IsAwaitingMissingDocs() {
		return nil, missingDocsNotYetReceivedError(sctx, h.srRepo, sr)
	}
	if sr.Status != "DATA_ENTRY_IN_PROGRESS" && sr.Status != "CREATED" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; data entry is only allowed for DATA_ENTRY_IN_PROGRESS requests", req.RequestID, sr.Status)}
	}
	missingDocsScans := sr.IsMissingDocsDataEntry()
	if missingDocsScans {
		if err := checkMissingDocsScanUpload(sctx, h.srRepo, sr, req.DocumentType); err != nil {
			return nil, err
		}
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

	missingDocs, mdErr := resolveDataEntryMissingDocs(sr.RequestType, req.MissingDocuments)
	if mdErr != nil {
		return nil, mdErr
	}
	remarks, rmErr := cleanDataEntryRemarks(req.Remarks)
	if rmErr != nil {
		return nil, rmErr
	}

	// Operator correction of the PAN captured at indexing.
	if correctedPAN != "" {
		existing, gErr := h.panRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if gErr != nil {
			if errors.Is(gErr, pgx.ErrNoRows) {
				return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("PAN change detail not found for request %s", req.RequestID)}
			}
			log.Error(sctx.Ctx, "DataEntryPANChange: failed to load detail for %s: %v", req.RequestID, gErr)
			return nil, gErr
		}
		if existing.NewPAN != correctedPAN {
			if current, _, _, hasPAN, cErr := h.panRepo.GetCurrentPAN(sctx.Ctx, sr.CustomerID); cErr == nil && hasPAN && domain.NormalizePAN(current) == correctedPAN {
				return nil, &apierrors.AppError{Code: 422, Message: "new_pan is the same as the PAN already registered for the customer"}
			}
			oldValue := fmt.Sprintf(`{"new_pan_masked":"%s"}`, existing.NewPANMasked)
			corrAudit := &domain.AuditLog{
				AuditID:       uuid.New().String(),
				RequestID:     sr.RequestID,
				ActionType:    "COMMENT_ADDED",
				OldValue:      &oldValue,
				NewValueJSON:  fmt.Sprintf(`{"new_pan_masked":"%s","stage":"DATA_ENTRY"}`, maskPANForAudit(correctedPAN)),
				PerformedByID: dataEntryBy,
				Channel:       &sr.Channel,
				OfficeID:      &req.OfficeID,
				Notes:         strPtr("PAN corrected at data entry"),
			}
			if err := h.panRepo.UpdateNewPAN(sctx.Ctx, req.RequestID, correctedPAN, dataEntryBy, corrAudit); err != nil {
				log.Error(sctx.Ctx, "DataEntryPANChange: failed to update PAN for %s: %v", req.RequestID, err)
				return nil, err
			}
		}
	}

	var hoOfficeID int64
	if sr.HOOfficeID != nil {
		hoOfficeID = *sr.HOOfficeID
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
		log.Error(sctx.Ctx, "DataEntryPANChange: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryPANChange: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryPANChange: files uploaded to ECMS with ref %s", ecmsRef)
	}

	// Persist office_id + ho_office_id BEFORE signalling the workflow.
	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryPANChange: failed to persist office/ho_office for %s: %v", req.RequestID, err)
		return nil, err
	}

	// After a post-office receipt of missing documents, link the scans; the
	// request goes to QC only once every received document has its scan.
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
		log.Error(sctx.Ctx, "DataEntryPANChange: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryPANChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryPANChange: request %s submitted (office=%d ho_office=%d), workflow %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── QC review ───────────────────────────────────────────────────────────────

// QCReviewPANChange records the QC decision and signals the workflow with
// qc_decision. FORWARD → PENDING_APPROVAL; SEND_BACK → PENDING_DOCUMENTS.
func (h *PANChangeHandler) QCReviewPANChange(
	sctx *serverRoute.Context,
	req QCReviewPANChangeRequest,
) (*resp.QCReviewResponse, error) {
	if req.Decision == "SEND_BACK" && len(req.MissingDocuments) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}

	sr, err := h.getPANRequest(sctx, "QCReviewPANChange", req.RequestID)
	if err != nil {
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
		log.Error(sctx.Ctx, "QCReviewPANChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}
	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewPANChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "PENDING_APPROVAL"
	if req.Decision == "SEND_BACK" {
		newStatus = "PENDING_DOCUMENTS" // missing-documents send-back (migration 053)
	}
	log.Info(sctx.Ctx, "QCReviewPANChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)

	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)
	r.Data.PANDetail = h.panSummary(sctx, req.RequestID)
	return r, nil
}

// ─── approve ─────────────────────────────────────────────────────────────────

// ApprovePANChange records the approver's decision and signals the workflow
// with approval_decision. APPROVE applies the new PAN and completes the request;
// REJECT ends it; SEND_BACK asks for missing documents.
func (h *PANChangeHandler) ApprovePANChange(
	sctx *serverRoute.Context,
	req ApprovePANChangeRequest,
) (*resp.PANChangeApproveResponse, error) {
	if req.Decision == "REJECT" && (req.RejectionReason == nil || strings.TrimSpace(*req.RejectionReason) == "") {
		return nil, &apierrors.AppError{Code: 422, Message: "rejection_reason is required when decision is REJECT"}
	}

	sr, err := h.getPANRequest(sctx, "ApprovePANChange", req.RequestID)
	if err != nil {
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
		log.Error(sctx.Ctx, "ApprovePANChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}
	approvalPayload := workflows.ApprovalDecisionPayload{
		Decision:         req.Decision,
		ApprovedBy:       strconv.FormatInt(req.ApprovedBy, 10),
		Reason:           strDeref(req.Remarks),
		RejectionReason:  req.RejectionReason,
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalApprovalDecision, approvalPayload); err != nil {
		log.Error(sctx.Ctx, "ApprovePANChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "ApprovePANChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)
	r := resp.NewPANChangeApproveResponse(req.RequestID, sr.TicketNumber, req.Decision, decisionToStatus(req.Decision), time.Now().Format(time.RFC3339))
	r.Data.PANDetail = h.panSummary(sctx, req.RequestID)
	return r, nil
}
