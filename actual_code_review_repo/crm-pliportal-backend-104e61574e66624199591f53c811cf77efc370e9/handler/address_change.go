// Package handler provides HTTP handlers for the Customer NFS service.
// Phase: Phase 1 — Address Change
// Handler: AddressChangeHandler — covers CORE-001..004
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

// validAddrDocTypes defines the document types accepted for manual address change,
// built from domain.NFSDocRules["ADDRESS_CHANGE"]: ADDRESS_PROOF or any one of the
// SOP address proofs (AADHAAR_CARD, VOTER_ID, PASSPORT, DRIVING_LICENCE,
// RATION_CARD, GOVT_ACCOMMODATION_ALLOTMENT_LETTER, ELECTRICITY_BILL, WATER_BILL,
// COMPETENT_AUTHORITY_CERTIFICATE), RENTAL_AGREEMENT and
// ADDRESS_CHANGE_APPLICATION_FORM.
var validAddrDocTypes = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range domain.AllowedNFSUploadTypes("ADDRESS_CHANGE") {
		m[t] = true
	}
	return m
}()

// invalidAddrDocTypeError is the 422 returned for a document_type that is not
// accepted for address change.
func invalidAddrDocTypeError(docType string) error {
	return &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q — allowed: %s",
		docType, strings.Join(domain.AllowedNFSUploadTypes("ADDRESS_CHANGE"), ", "))}
}

// AddressChangeHandler handles HTTP endpoints for the address change core journey.
// FR-NFS-001 (Aadhaar path), FR-NFS-002 (Manual path), FR-NFS-010 (Multi-channel).
// WF-NFS-001 (Aadhaar workflow), WF-NFS-002 (Manual workflow).
type AddressChangeHandler struct {
	*serverHandler.Base

	srRepo   *repo.ServiceRequestRepository
	addrRepo *repo.AddressChangeRepository
	docRepo  *repo.DocumentUploadRepository
	custRepo *repo.CustomerRepository
	tc       client.Client
	cfg      *config.Config
}

// NewAddressChangeHandler constructs the handler and wires dependencies via Uber FX.
// Template: serverHandler.New("AddressChange").SetPrefix("/v1").AddPrefix("")
func NewAddressChangeHandler(
	srRepo *repo.ServiceRequestRepository,
	addrRepo *repo.AddressChangeRepository,
	docRepo *repo.DocumentUploadRepository,
	custRepo *repo.CustomerRepository,
	tc client.Client,
	cfg *config.Config,
) *AddressChangeHandler {
	base := serverHandler.New("AddressChange").
		SetPrefix("/v1").
		AddPrefix("")
	return &AddressChangeHandler{
		Base:     base,
		srRepo:   srRepo,
		addrRepo: addrRepo,
		docRepo:  docRepo,
		custRepo: custRepo,
		tc:       tc,
		cfg:      cfg,
	}
}

// Routes registers all address-change HTTP routes.
// CORE-001: POST /nfs/address-change/initiate
// CORE-002: POST /nfs/address-change/:request_id/verify-otp
// CORE-003: POST /nfs/address-change/:request_id/submit
// CORE-004: POST /nfs/address-change/:request_id/approve
func (h *AddressChangeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/address-change/initiate", h.InitiateAddressChange).Name("Initiate Address Change").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/address-change/initiate", h.InitiateAddressChange).Name("Initiate Address Change (CP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/address-change/initiate", h.InitiateAddressChange).Name("Initiate Address Change (AP)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/address-change/initiate", h.InitiateAddressChange).Name("Initiate Address Change (CG)").UserId("created_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/address-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Address Change OTP").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cp/nfs/address-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Address Change OTP (CP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/ap/nfs/address-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Address Change OTP (AP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cg/nfs/address-change/:request_id/verify-otp", h.VerifyOTP).Name("Verify Address Change OTP (CG)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/nfs/address-change/:request_id/confirm", h.ConfirmAddressChange).Name("Confirm Address Change").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cp/nfs/address-change/:request_id/confirm", h.ConfirmAddressChange).Name("Confirm Address Change (CP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/ap/nfs/address-change/:request_id/confirm", h.ConfirmAddressChange).Name("Confirm Address Change (AP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cg/nfs/address-change/:request_id/confirm", h.ConfirmAddressChange).Name("Confirm Address Change (CG)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/nfs/address-change/:request_id/cancel", h.CancelAddressChange).Name("Cancel Address Change").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cp/nfs/address-change/:request_id/cancel", h.CancelAddressChange).Name("Cancel Address Change (CP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/ap/nfs/address-change/:request_id/cancel", h.CancelAddressChange).Name("Cancel Address Change (AP)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/cg/nfs/address-change/:request_id/cancel", h.CancelAddressChange).Name("Cancel Address Change (CG)").UserId("updated_by").
			RateLimit("10"),
		serverRoute.POST("/nfs/address-change/:request_id/withdraw", h.WithdrawAddressChange).Name("Withdraw Address Change").UserId("updated_by"),
		serverRoute.POST("/cp/nfs/address-change/:request_id/withdraw", h.WithdrawAddressChange).Name("Withdraw Address Change (CP)").UserId("updated_by"),
		serverRoute.POST("/ap/nfs/address-change/:request_id/withdraw", h.WithdrawAddressChange).Name("Withdraw Address Change (AP)").UserId("updated_by"),
		serverRoute.POST("/cg/nfs/address-change/:request_id/withdraw", h.WithdrawAddressChange).Name("Withdraw Address Change (CG)").UserId("updated_by"),
		serverRoute.PUT("/nfs/address-change/:request_id/data-entry", h.DataEntryAddressChange).Name("Address Change Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/address-change/:request_id/data-entry", h.DataEntryAddressChange).Name("Address Change Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/address-change/:request_id/data-entry", h.DataEntryAddressChange).Name("Address Change Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/address-change/:request_id/data-entry", h.DataEntryAddressChange).Name("Address Change Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/address-change/:request_id/submit", h.SubmitAddressChange).Name("Submit Manual Address Change").UserId("submitted_by"),
		serverRoute.POST("/cp/nfs/address-change/:request_id/submit", h.SubmitAddressChange).Name("Submit Manual Address Change (CP)").UserId("submitted_by"),
		serverRoute.POST("/ap/nfs/address-change/:request_id/submit", h.SubmitAddressChange).Name("Submit Manual Address Change (AP)").UserId("submitted_by"),
		serverRoute.POST("/cg/nfs/address-change/:request_id/submit", h.SubmitAddressChange).Name("Submit Manual Address Change (CG)").UserId("submitted_by"),
		serverRoute.POST("/nfs/address-change/:request_id/qc-review", h.QCReviewAddressChange).Name("QC Review Address Change").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/address-change/:request_id/qc-review", h.QCReviewAddressChange).Name("QC Review Address Change (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/address-change/:request_id/qc-review", h.QCReviewAddressChange).Name("QC Review Address Change (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/address-change/:request_id/qc-review", h.QCReviewAddressChange).Name("QC Review Address Change (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/address-change/:request_id/approve", h.ApproveAddressChange).Name("CPC Approve Address Change").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/address-change/:request_id/approve", h.ApproveAddressChange).Name("CPC Approve Address Change (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/address-change/:request_id/approve", h.ApproveAddressChange).Name("CPC Approve Address Change (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/address-change/:request_id/approve", h.ApproveAddressChange).Name("CPC Approve Address Change (CG)").UserId("approved_by"),
	}
}

// ─── CORE-001 ─────────────────────────────────────────────────────────────────

// InitiateAddressChange creates a new address change service request and starts the
// appropriate Temporal workflow.
//
// FR-NFS-001 (Aadhaar path), FR-NFS-002 (Manual path).
// BR-NFS-001: AADHAAR → immediate via OTP; BR-NFS-002: MANUAL → SLA-driven CPC approval.
// BR-NFS-005: only INSURED is handled; other roles returned as 422.
// BR-NFS-006: pincode-state validation delegated to ValidateAddressRequest activity.
// BR-NFS-011: ticket number generated as NFS-ANC-{YYYYMMDD}-{SEQ6}.
// BR-NFS-015: AADHAAR only from Portal/Mobile channels.
// VR-NFS-015: duplicate pending request check.
// WF-NFS-001 started for AADHAAR; WF-NFS-002 started for MANUAL.
func (h *AddressChangeHandler) InitiateAddressChange(
	sctx *serverRoute.Context,
	req InitiateAddressChangeRequest,
) (*resp.AddressChangeInitiateResponse, error) {

	if req.OfficeID != nil && len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		log.Error(sctx.Ctx, "InitiateAddressChange: office_id must be exactly 8 digits")
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}

	}

	if req.AuthMethod == "MANUAL" && (req.OfficeID == nil || *req.OfficeID == 0) {
		log.Error(sctx.Ctx, "InitiateAddressChange: office_id is required for Manual Address change")
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for Manual Address change"}
	}
	// BR-NFS-005: Reject non-INSURED roles immediately — Policy Service handles them.
	if req.AuthMethod == "MANUAL" {
		if err := validateManualAddressRequest(req); err != nil {
			log.Error(sctx.Ctx, "InitiateAddressChange: manual validation failed: %v", err)
			return nil, err
		}
	}
	// BR-NFS-015: AADHAAR only allowed from Portal and Mobile (WEBSITE, AA, Portal, Mobile).
	if req.AuthMethod == "AADHAAR" && req.Channel != "WEBSITE" && req.Channel != "AA" && req.Channel != "IMS" && req.Channel != "IMSCP" && req.Channel != "CP" {
		log.Error(sctx.Ctx, "InitiateAddressChange: AADHAAR not allowed from channel: %s", req.Channel)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Aadhaar auto-approval not available from %s. Use MANUAL method", req.Channel)}
	}

	//validate customer id
	_, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID)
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
				log.Error(sctx.Ctx, "InitiateAddressChange: eKYC not done for customer %d — Aadhaar request not allowed", req.CustomerID)
				return nil, &apierrors.AppError{Code: 422, Message: "eKYC not done: customer not allowed to process the modification request through Aadhaar"}
			}
			log.Error(sctx.Ctx, "InitiateAddressChange: failed to fetch reference_key for customer %d: %v", req.CustomerID, err)
			return nil, err
		}
		_, email, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateAddressChange: failed to fetch contact for customer %d: %v", req.CustomerID, err)
			return nil, err
		}
		if strings.TrimSpace(email) == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "Email address is not available. Please update the email address and try again, or proceed through CPC."}
		}
	}

	// VR-NFS-015: Check for duplicate pending request.
	isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.CustomerID, "ADDRESS_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateAddressChange: duplicate check failed: %v", err)
		return nil, err
	}
	if isDuplicate {
		log.Error(sctx.Ctx, "InitiateAddressChange: duplicate pending request %s for customer %d", existingTicket, req.CustomerID)
		return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending request exists: %s. Complete or withdraw it first", existingTicket)}
	}

	// BR-NFS-011: Generate ticket number.
	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "ADDRESS_CHANGE")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateAddressChange: ticket number generation failed: %v", err)
		return nil, err
	}

	// Map request to domain objects.
	sr, addr := req.ToDomain()
	sr.TicketNumber = ticketNumber
	sr.RequestID = uuid.New().String()
	customerIDStr := strconv.FormatInt(req.CustomerID, 10)
	sr.InitiatedBy = req.CustomerID
	createdBy := resolveCreatedBy(req.Channel, req.CreatedBy, customerIDStr) // channel=IMS → IMS user
	sr.CreatedBy = createdBy
	addr.DetailID = uuid.New().String()
	addr.RequestID = sr.RequestID
	addr.CreatedBy = createdBy

	if req.OfficeID != nil {
		hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateAddressChange: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
			return nil, officeLookupAppError(err)
		}
		sr.HOOfficeID = &hoID
	}

	// Prepare initial audit log entry (BR-NFS-016: INSERT-only).
	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","auth_method":"%s","channel":"%s"}`, ticketNumber, req.AuthMethod, req.Channel),
		PerformedByID: createdBy,
		IPAddress:     nil,
		Channel:       &req.Channel,
		OfficeID:      req.OfficeID,
		Notes:         strPtr("Address change request initiated"),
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
		if !validAddrDocTypes[req.DocumentType] {
			return nil, invalidAddrDocTypeError(req.DocumentType)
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

	docIDs, err := h.srRepo.CreateAddressRequestWithDocs(sctx.Ctx, &sr, &addr, &audit, createdDocs)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateAddressChange: failed to create service request: %v", err)
		return nil, err
	}

	// If docs were created, upload them to ECMS
	if len(createdDocs) > 0 && len(docIDs) > 0 {
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = customerIDStr
		}
		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, docIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiateAddressChange: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateAddressChange: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	// Build workflow input.
	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	addressType := ""
	if req.AuthMethod == "MANUAL" && req.NewAddress != nil {
		addressType = req.NewAddress.AddressType
	}

	wfInput := workflows.AddressChangeWorkflowInput{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   req.CustomerID,
		AuthMethod:   req.AuthMethod,
		AddressType:  addressType,
		Channel:      req.Channel,
		OfficeID:     int64Deref(req.OfficeID),
		InitiatedBy:  customerIDStr,
		CreatedBy:    createdBy,
		SLADays:      slaDays,
		// Missing-documents timers (migration 053); 0 → 3-day reminder / 7-day withdrawal.
		MissingDocReminderDays: h.cfg.GetInt(constants.MissingDocsConfigReminderDays),
		MissingDocExpiryDays:   h.cfg.GetInt(constants.MissingDocsConfigExpiryDays),
	}

	workflowID := fmt.Sprintf("nfs-address-%s-%s", req.AuthMethod, sr.RequestID)
	options := client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: workflows.TaskQueue,
	}

	var otpSent bool
	var slaDeadline *string
	var msg string

	if req.AuthMethod == "AADHAAR" {
		// WF-NFS-001: Aadhaar address change workflow.
		_, err = h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.AadhaarAddressChangeWorkflow, wfInput)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateAddressChange: failed to start AadhaarAddressChangeWorkflow: %v", err)
			return nil, err
		}

		// The workflow has only been started. Wait for it to report whether the
		// OTP was really issued, so a gateway failure is not shown as "OTP sent".
		otpSent, err = awaitAadhaarOTP(sctx.Ctx, h.tc, "InitiateAddressChange", workflowID)
		if err != nil {
			return nil, err
		}
		if otpSent {
			msg = "otp was sent to your aadhar linked mobile number."
		} else {
			msg = otpPendingMessage
		}

		log.Info(sctx.Ctx, "InitiateAddressChange: started WF-NFS-001 workflowID=%s", workflowID)
	} else {
		// WF-NFS-002: Manual address change workflow.
		// BR-NFS-002: Set SLA deadline before workflow starts to satisfy chk_sla_for_manual.
		dl := time.Now().AddDate(0, 0, slaDays)
		if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, sr.RequestID, dl); err != nil {
			log.Error(sctx.Ctx, "InitiateAddressChange: failed to set SLA deadline for %s: %v", sr.RequestID, err)
			return nil, err
		}
		deadline := dl.Format("2006-01-02")
		slaDeadline = &deadline

		if req.Channel == workflows.ChannelCP {
			msg = "Address change request created. Awaiting QC review."
		} else {
			msg = "Address change request created. Awaiting data entry."
		}

		// Manual journey: the request is created in CREATED and the workflow moves it
		// to DATA_ENTRY_IN_PROGRESS (for non-CP channels) or straight to PENDING_QC (CP channel).
		_, err = h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualAddressChangeWorkflow, wfInput)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateAddressChange: failed to start ManualAddressChangeWorkflow: %v", err)
			return nil, err
		}
		log.Info(sctx.Ctx, "InitiateAddressChange: started WF-NFS-002 workflowID=%s slaDeadline=%s", workflowID, deadline)
	}

	r := resp.NewAddressChangeInitiateResponse(&sr, slaDeadline, otpSent, msg, createdDocs)
	return r, nil
}

// ─── CORE-002 ─────────────────────────────────────────────────────────────────

// VerifyOTP accepts the Aadhaar OTP from the customer and signals the running Temporal
// workflow (WF-NFS-001) to proceed with OTP verification and address update.
//
// FR-NFS-001: Aadhaar OTP step.
// BR-NFS-001: successful OTP → status immediately COMPLETED.
// WF-NFS-001: signal "otp_submitted" dispatched to the workflow.
// WORKFLOW STATE: workflow_id/workflow_run_id fetched from DB (stored by StoreWorkflowState activity).
func (h *AddressChangeHandler) VerifyOTP(
	sctx *serverRoute.Context,
	req VerifyOTPRequest,
) (*resp.AddressChangeVerifyOTPResponse, error) {
	// Fetch the current service request to validate existence and current status.
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "VerifyOTP: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "VerifyOTP: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	// WORKFLOW STATE: Retrieve workflow_id and workflow_run_id stored by StoreWorkflowState activity.
	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "VerifyOTP: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	// Signal WF-NFS-001 with the OTP payload so the workflow can call VerifyAadhaarOTPActivity.
	otpPayload := workflows.OTPSignalPayload{
		OTP:            req.OTPCode,
		OTPReferenceID: req.TxnID,
		CustomerID:     sr.CustomerID,
	}

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   wfID,
		RunID:        wfRunID,
		UpdateName:   workflows.UpdateSubmitOTP,
		Args:         []any{otpPayload},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	if err != nil {
		log.Error(sctx.Ctx, "VerifyOTP: failed to submit OTP update to workflow %s: %v", wfID, err)
		return nil, err
	}

	var updateResult bool
	if err := updateHandle.Get(sctx.Ctx, &updateResult); err != nil {
		log.Error(sctx.Ctx, "VerifyOTP: OTP verification failed in workflow %s: %v", wfID, err)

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

	log.Info(sctx.Ctx, "VerifyOTP: OTP successfully verified in workflow %s for request %s", wfID, req.RequestID)

	_, addrDetail, err := h.addrRepo.GetWithServiceRequest(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "VerifyOTP: failed to fetch updated address detail for %s: %v", req.RequestID, err)
		return nil, err
	}

	var oldAddr *resp.AadhaarAddressData
	if addrDetail.OldAddressLine1 != nil {
		oldAddr = &resp.AadhaarAddressData{
			AddressLine1: *addrDetail.OldAddressLine1,
		}
		if addrDetail.OldAddressLine2 != nil {
			oldAddr.AddressLine2 = *addrDetail.OldAddressLine2
		}
		if addrDetail.OldVillage != nil {
			oldAddr.Village = *addrDetail.OldVillage
		}
		if addrDetail.OldTaluka != nil {
			oldAddr.Taluka = *addrDetail.OldTaluka
		}
		if addrDetail.OldCity != nil {
			oldAddr.City = *addrDetail.OldCity
		}
		if addrDetail.OldDistrict != nil {
			oldAddr.District = *addrDetail.OldDistrict
		}
		if addrDetail.OldState != nil {
			oldAddr.State = *addrDetail.OldState
		}
		if addrDetail.OldPincode != nil {
			oldAddr.Pincode = *addrDetail.OldPincode
		}
	} else {
		cust, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, sr.CustomerID)
		if err == nil && len(cust.Addresses) > 0 {
			var matchingAddr domain.Addresses
			for _, a := range cust.Addresses {
				if strings.EqualFold(a.AddressType, addrDetail.AddressType) {
					matchingAddr = a
					break
				}
			}
			if matchingAddr.AddressType == "" {
				matchingAddr = cust.Addresses[0]
			}

			oldAddr = &resp.AadhaarAddressData{
				AddressLine1: matchingAddr.AddressLine1,
				AddressLine2: matchingAddr.AddressLine2,
				Village:      matchingAddr.Village,
				Taluka:       matchingAddr.Mandal,
				City:         matchingAddr.City,
				District:     matchingAddr.District,
				State:        matchingAddr.State,
				Pincode:      matchingAddr.Pincode,
			}
		} else {
			log.Error(sctx.Ctx, "VerifyOTP: failed to fetch customer %d for old address fallback: %v", sr.CustomerID, err)
		}
	}

	newAddr := &resp.AadhaarAddressData{
		AddressLine1: addrDetail.NewAddressLine1,
		City:         addrDetail.NewCity,
		District:     addrDetail.NewDistrict,
		State:        addrDetail.NewState,
		Pincode:      addrDetail.NewPincode,
	}
	if addrDetail.NewAddressLine2 != nil {
		newAddr.AddressLine2 = *addrDetail.NewAddressLine2
	}
	if addrDetail.NewVillage != nil {
		newAddr.Village = *addrDetail.NewVillage
	}
	if addrDetail.NewTaluka != nil {
		newAddr.Taluka = *addrDetail.NewTaluka
	}

	var additionalDetails *resp.AdditionalAadhaarDetailsData
	if cust, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, sr.CustomerID); err == nil {
		name := cust.FirstName
		if cust.MiddleName != "" {
			name += " " + cust.MiddleName
		}
		name += " " + cust.LastName

		additionalDetails = &resp.AdditionalAadhaarDetailsData{
			Name: name,
			DOB:  cust.DateOfBirth.Format("2006-01-02"),
		}
		if cust.Gender != nil {
			additionalDetails.Gender = *cust.Gender
		}
	}

	r := resp.NewAddressVerifyOTPResponse(
		sr.RequestID,
		sr.TicketNumber,
		"WAITING_CONFIRMATION",
		"OTP successfully verified. Please review and confirm the updated address details.",
		oldAddr,
		newAddr,
		additionalDetails,
	)
	return r, nil
}

// ─── CORE-002A: Confirm/Cancel Address Change ───────────────────────────────────

func (h *AddressChangeHandler) ConfirmAddressChange(
	sctx *serverRoute.Context,
	req ConfirmChangeRequest,
) (*port.StatusCodeAndMessage, error) {
	return h.handleConfirmationDecision(sctx, req.RequestID, req.TwoFactorOTP, req.UpdatedBy, workflows.UpdateConfirmChange)
}

func (h *AddressChangeHandler) CancelAddressChange(
	sctx *serverRoute.Context,
	req CancelChangeRequest,
) (*port.StatusCodeAndMessage, error) {
	return h.handleConfirmationDecision(sctx, req.RequestID, req.TwoFactorOTP, req.UpdatedBy, workflows.UpdateCancelChange)
}

// WithdrawAddressChange lets a customer manually withdraw an Aadhaar address
// change that is still awaiting 2FA confirmation, without submitting the 2nd
// OTP. It signals the running workflow with withdrawal_requested; the workflow
// then moves the request to WITHDRAWN.
func (h *AddressChangeHandler) WithdrawAddressChange(
	sctx *serverRoute.Context,
	req WithdrawChangeRequest,
) (*port.StatusCodeAndMessage, error) {
	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "WithdrawAddressChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	// Withdrawing actor: channel=IMS → IMS user from the payload; CP / others → customer id.
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "WithdrawAddressChange: failed to get service request for %s: %v", req.RequestID, err)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Request %s not found", req.RequestID)}
		}
		return nil, err
	}
	signal := workflows.WithdrawalSignalPayload{UpdatedBy: resolveUpdatedBy(sr.Channel, req.UpdatedBy, sr.CustomerID)}

	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalWithdrawalRequested, signal); err != nil {
		log.Error(sctx.Ctx, "WithdrawAddressChange: failed to signal workflow %s: %v", wfID, err)
		if strings.Contains(err.Error(), "workflow execution already completed") || strings.Contains(err.Error(), "workflow execution not found") {
			return nil, &apierrors.AppError{Code: 422, Message: "workflow has already completed or expired for this request"}
		}
		return nil, err
	}

	log.Info(sctx.Ctx, "WithdrawAddressChange: request %s withdrawn by customer, workflow %s signaled", req.RequestID, wfID)

	return &port.StatusCodeAndMessage{
		StatusCode: 200,
		Success:    true,
		Message:    "Request withdrawn successfully. The address remains unchanged.",
	}, nil
}

func (h *AddressChangeHandler) handleConfirmationDecision(
	sctx *serverRoute.Context,
	requestID string,
	twoFactorOTP string,
	updatedBy *int64,
	updateName string,
) (*port.StatusCodeAndMessage, error) {
	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, requestID)
	if err != nil {
		log.Error(sctx.Ctx, "handleConfirmationDecision: failed to get workflow state for %s: %v", requestID, err)
		return nil, err
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, requestID)
	if err != nil {
		log.Error(sctx.Ctx, "handleConfirmationDecision: failed to get service request for %s: %v", requestID, err)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Request %s not found", requestID)}
		}
		return nil, err
	}

	mobile, _, _ := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, sr.CustomerID)
	maskedMobile := "your registered mobile number"
	if len(mobile) >= 4 {
		maskedMobile = "XXXXXX" + mobile[len(mobile)-4:]
	}

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   wfID,
		RunID:        wfRunID,
		UpdateName:   updateName,
		Args: []any{map[string]any{
			"two_factor_otp": twoFactorOTP,
			// channel=IMS → IMS user from the payload; CP / others → customer id.
			"updated_by": resolveUpdatedBy(sr.Channel, updatedBy, sr.CustomerID),
		}},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	if err != nil {
		log.Error(sctx.Ctx, "handleConfirmationDecision: failed to submit %s update to workflow %s: %v", updateName, wfID, err)
		if strings.Contains(err.Error(), "workflow execution already completed") || strings.Contains(err.Error(), "workflow execution not found") {
			return nil, &apierrors.AppError{Code: 422, Message: "workflow has already completed or expired for this request"}
		}
		return nil, err
	}

	var updateResult bool
	if err := updateHandle.Get(sctx.Ctx, &updateResult); err != nil {
		log.Error(sctx.Ctx, "handleConfirmationDecision: update %s failed in workflow %s: %v", updateName, wfID, err)
		return nil, &apierrors.AppError{Code: 400, Message: fmt.Sprintf("Confirmation failed: %v", err)}
	}

	log.Info(sctx.Ctx, "handleConfirmationDecision: successfully applied %s in workflow %s for request %s", updateName, wfID, requestID)

	msg := "Decision recorded successfully."
	switch updateName {
	case workflows.UpdateConfirmChange:
		msg = fmt.Sprintf("Decision recorded and address updated successfully. SMS/Email will be sent to %s", maskedMobile)
	case workflows.UpdateCancelChange:
		msg = "Decision recorded. The Address remains unchanged"
	}

	return &port.StatusCodeAndMessage{
		StatusCode: 200,
		Success:    true,
		Message:    msg,
	}, nil
}

// ─── Data Entry (manual address change) ───────────────────────────────────────

// DataEntryAddressChange performs the operator data-entry step for a manual
// address change (WF-NFS-002). The request must be in DATA_ENTRY_IN_PROGRESS (or
// the freshly-created CREATED state, before the workflow's first status update
// lands).
//
// Flow:
//  1. Parse the multipart payload (office_id + document file(s) + optional address edits).
//  2. Resolve the Head Office id (ho_office_id) from the office-details API using office_id.
//  3. Upload the documents to ECMS and persist the document rows.
//  4. Persist office_id + ho_office_id (and any address edits) on the request.
//  5. Only AFTER the DB is updated, signal the workflow with data_entry_submitted
//     so it advances the request to PENDING_QC.
func (h *AddressChangeHandler) DataEntryAddressChange(
	sctx *serverRoute.Context,
	req AddressChangeDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}
	if !validAddrDocTypes[req.DocumentType] {
		return nil, invalidAddrDocTypeError(req.DocumentType)
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "DataEntryAddressChange: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryAddressChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	// Data-entry actor → service_request.updated_by + audit_log.performed_by.
	dataEntryBy := resolveDataEntryBy(req.UpdatedBy, req.UploadedBy)
	if dataEntryBy == "" {
		return nil, errDataEntryActorRequired
	}
	if sr.AuthMethod != "MANUAL" {
		return nil, &apierrors.AppError{Code: 422, Message: "data entry is only applicable to MANUAL address change requests"}
	}
	// Missing-documents send-back (migration 053): the documents are first recorded at
	// the post office via documents-received; the workflow then moves the request to
	// DATA_ENTRY_IN_PROGRESS, where their scans are uploaded here before QC.
	if sr.IsAwaitingMissingDocs() {
		return nil, missingDocsNotYetReceivedError(sctx, h.srRepo, sr)
	}
	if sr.Status != "DATA_ENTRY_IN_PROGRESS" && sr.Status != "CREATED" {
		log.Error(sctx.Ctx, "DataEntryAddressChange: invalid status %s for request %s", sr.Status, req.RequestID)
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
		log.Error(sctx.Ctx, "DataEntryAddressChange: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	// Upload to ECMS after the local DB transaction succeeds.
	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(
		sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy,
	); err != nil {
		log.Error(sctx.Ctx, "DataEntryAddressChange: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryAddressChange: files uploaded to ECMS with ref %s", ecmsRef)
	}

	// Optional operator edits to the captured address (all core fields required together).
	if req.NewAddressLine1 != nil && req.NewCity != nil && req.NewDistrict != nil && req.NewState != nil && req.NewPincode != nil {
		if err := h.addrRepo.UpdateVerifiedAddress(sctx.Ctx, req.RequestID,
			*req.NewAddressLine1, strDeref(req.NewAddressLine2), strDeref(req.NewVillage), strDeref(req.NewTaluka),
			*req.NewCity, *req.NewDistrict, *req.NewState, *req.NewPincode); err != nil {
			log.Error(sctx.Ctx, "DataEntryAddressChange: failed to update address detail for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	// Persist office_id + ho_office_id BEFORE signalling the workflow.
	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryAddressChange: failed to persist office/ho_office for %s: %v", req.RequestID, err)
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
		log.Info(sctx.Ctx, "DataEntryAddressChange: scans for %s attached=%v awaiting_upload=%v", req.RequestID, att.Attached, att.AwaitingUpload)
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
		log.Error(sctx.Ctx, "DataEntryAddressChange: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryAddressChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryAddressChange: request %s → PENDING_QC (office=%d ho_office=%d), WF-NFS-002 %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── CORE-003 ─────────────────────────────────────────────────────────────────

// SubmitAddressChange finalises the manual address change request after document upload.
// Validates documents are present and signals the running WF-NFS-002 workflow.
// For PENDING_DOCUMENTS status (SEND_BACK scenario): transitions status to PENDING_APPROVAL
// For CREATED status: workflow will transition status to PENDING_APPROVAL after receiving signal
//
// FR-NFS-002: Manual path — submission after document upload.
// BR-NFS-002: status → PENDING_APPROVAL; SLA clock starts.
// BR-NFS-012: valid transition CREATED → PENDING_APPROVAL.
// VR-NFS-009, VR-NFS-010: document validation is handled during DM upload (not repeated here).
// WF-NFS-002: signal "documents_submitted" sent so workflow can move to AssignToCPC phase.
// func (h *AddressChangeHandler) SubmitAddressChange(
// 	sctx *serverRoute.Context,
// 	req SubmitAddressChangeRequest,
// ) (*resp.AddressChangeSubmitResponse, error) {
// 	// Validate request exists and is in CREATED status.
// 	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
// 	if err != nil {
// 		if err == pgx.ErrNoRows {
// 			log.Error(sctx.Ctx, "SubmitAddressChange: request not found: %s", req.RequestID)
// 			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
// 		}
// 		log.Error(sctx.Ctx, "SubmitAddressChange: failed to fetch request %s: %v", req.RequestID, err)
// 		return nil, err
// 	}

// 	// BR-NFS-012: only CREATED requests can be submitted.
// 	if sr.Status != "CREATED" {
// 		log.Error(sctx.Ctx, "SubmitAddressChange: invalid status %s for request %s", sr.Status, req.RequestID)
// 		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; only CREATED requests can be submitted", req.RequestID, sr.Status)}
// 	}

// 	// ERR-NFS-ANC-004: At least one document (Address Proof) is required.
// 	if len(req.UploadedDocuments) == 0 {
// 		log.Error(sctx.Ctx, "SubmitAddressChange: no documents uploaded for request %s", req.RequestID)
// 		return nil, &apierrors.AppError{Code: 422, Message: "at least one document is required for manual address change submission"}
// 	}

// 	// Build audit log for status transition (BR-NFS-016: INSERT-only).
// 	audit := domain.AuditLog{
// 		AuditID:       uuid.New().String(), // ← add
// 		RequestID:     req.RequestID,
// 		ActionType:    "PENDING_APPROVAL",
// 		NewValueJSON:  fmt.Sprintf(`{"documents_count":%d,"submitted_by":"%s"}`, len(req.UploadedDocuments), req.SubmittedBy),
// 		PerformedByID: req.SubmittedBy,
// 		Notes:         strPtr("Manual submission with documents"),
// 	}

// 	// BATCH: UpdateStatus performs TX batch: UPDATE service_request + INSERT status_transition + INSERT audit_log.
// 	updatedSR, err := h.srRepo.UpdateStatus(sctx.Ctx, req.RequestID, "PENDING_APPROVAL", strPtr(req.SubmittedBy), nil, nil, &audit)
// 	if err != nil {
// 		log.Error(sctx.Ctx, "SubmitAddressChange: failed to update status for %s: %v", req.RequestID, err)
// 		return nil, err
// 	}

// 	// WORKFLOW STATE: Signal WF-NFS-002 so it can proceed to AssignToCPC.
// 	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
// 	if err != nil {
// 		log.Error(sctx.Ctx, "SubmitAddressChange: failed to get workflow state for %s: %v", req.RequestID, err)
// 		return nil, err
// 	}

// 	// Signal the workflow with the document submission payload.
// 	submitPayload := activities.DocumentsSubmittedPayload{
// 		RequestID:         req.RequestID,
// 		UploadedDocuments: req.UploadedDocuments,
// 		SubmittedBy:       req.SubmittedBy,
// 	}
// 	err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDocumentsSubmitted, submitPayload)
// 	if err != nil {
// 		log.Error(sctx.Ctx, "SubmitAddressChange: failed to signal workflow %s: %v", wfID, err)
// 		return nil, err
// 	}

// 	log.Info(sctx.Ctx, "SubmitAddressChange: request %s moved to PENDING_APPROVAL, workflow %s signaled", req.RequestID, wfID)

// 	// BR-NFS-002: calculate SLA deadline from now.
// 	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
// 	if slaDays == 0 {
// 		slaDays = 15
// 	}
// 	slaDeadline := time.Now().AddDate(0, 0, slaDays).Format("2006-01-02")

//		r := resp.NewAddressSubmitResponse(
//			updatedSR.RequestID,
//			updatedSR.TicketNumber,
//			updatedSR.UpdatedAt.Format(time.RFC3339),
//			slaDeadline,
//		)
//		return r, nil
//	}
func (h *AddressChangeHandler) SubmitAddressChange(
	sctx *serverRoute.Context,
	req SubmitAddressChangeRequest,
) (*resp.AddressChangeSubmitResponse, error) {
	// Validate request exists and is in CREATED status.
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "SubmitAddressChange: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "SubmitAddressChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	// BR-NFS-012: only CREATED or PENDING_DOCUMENTS requests can be submitted.
	if sr.Status != "CREATED" && sr.Status != "PENDING_DOCUMENTS" {
		log.Error(sctx.Ctx, "SubmitAddressChange: invalid status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; only CREATED or PENDING_DOCUMENTS requests can be submitted", req.RequestID, sr.Status)}
	}

	// ERR-NFS-ANC-004: At least one document (Address Proof) is required.
	if len(req.UploadedDocuments) == 0 {
		log.Error(sctx.Ctx, "SubmitAddressChange: no documents uploaded for request %s", req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document is required for manual address change submission"}
	}

	// BR-NFS-002: Set SLA deadline before status transition (required by chk_sla_for_manual).
	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	dl := time.Now().AddDate(0, 0, slaDays)
	// Only set SLA deadline for PENDING_DOCUMENTS (re-submission after SEND_BACK)
	// For CREATED, workflow will set SLA deadline in AssignToCPC activity
	if sr.Status == "PENDING_DOCUMENTS" {
		if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, req.RequestID, dl); err != nil {
			log.Error(sctx.Ctx, "SubmitAddressChange: failed to set SLA deadline for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	// For PENDING_DOCUMENTS status (SEND_BACK scenario), we need to update status
	// For CREATED status, workflow will update status after receiving signal
	var updatedSR *domain.ServiceRequest
	if sr.Status == "PENDING_DOCUMENTS" {
		// Build audit log for status transition (BR-NFS-016: INSERT-only).
		audit := domain.AuditLog{
			AuditID:       uuid.New().String(),
			RequestID:     req.RequestID,
			ActionType:    "STATUS_CHANGE",
			NewValueJSON:  fmt.Sprintf(`{"documents_count":%d,"submitted_by":"%s"}`, len(req.UploadedDocuments), req.SubmittedBy),
			PerformedByID: req.SubmittedBy,
			Notes:         strPtr("Manual submission with documents"),
		}

		// BATCH: UpdateStatus performs TX batch: UPDATE service_request + INSERT status_transition + INSERT audit_log.
		updatedSR, err = h.srRepo.UpdateStatus(sctx.Ctx, req.RequestID, "PENDING_APPROVAL", strPtr(req.SubmittedBy), nil, nil, &audit)
		if err != nil {
			log.Error(sctx.Ctx, "SubmitAddressChange: failed to update status for %s: %v", req.RequestID, err)
			return nil, err
		}
	} else {
		// For CREATED status, just get the request for response
		updatedSR = sr
	}

	// WORKFLOW STATE: Signal WF-NFS-002 so it can proceed to AssignToCPC.
	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "SubmitAddressChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	// Signal the workflow with the document submission payload.
	submitPayload := activities.DocumentsSubmittedPayload{
		RequestID:         req.RequestID,
		UploadedDocuments: req.UploadedDocuments,
		SubmittedBy:       req.SubmittedBy,
	}
	err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDocumentsSubmitted, submitPayload)
	if err != nil {
		if strings.Contains(err.Error(), "workflow execution already completed") {
			return nil, &apierrors.AppError{Code: 422, Message: "workflow has already completed for this request"}
		}
		log.Error(sctx.Ctx, "SubmitAddressChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "SubmitAddressChange: request %s moved to PENDING_APPROVAL, workflow %s signaled", req.RequestID, wfID)

	// For CREATED, workflow will set SLA deadline, so use empty string
	// For PENDING_DOCUMENTS, we set SLA deadline above
	slaDeadlineStr := ""
	if sr.Status == "PENDING_DOCUMENTS" {
		slaDeadlineStr = dl.Format("2006-01-02")
	}

	r := resp.NewAddressSubmitResponse(
		updatedSR.RequestID,
		updatedSR.TicketNumber,
		updatedSR.UpdatedAt.Format(time.RFC3339),
		slaDeadlineStr,
	)
	return r, nil
}

// ─── CORE-004 ─────────────────────────────────────────────────────────────────

// ApproveAddressChange records the CPC decision and signals the running WF-NFS-002 workflow
// to complete the address change, reject it, or request missing documents.
//
// FR-NFS-002, FR-NFS-006, FR-NFS-008, FR-NFS-011.
// BR-NFS-002: CPC approval required for manual path.
// BR-NFS-003: on APPROVE → address propagated to downstream services via workflow.
// BR-NFS-004: address versioning handled inside the workflow activity.
// BR-NFS-012: IN_PROGRESS → COMPLETED / REJECTED / PENDING_DOCUMENTS.
// BR-NFS-016: audit log created (action_type = APPROVED / REJECTED).
// WF-NFS-002: signal "approval_decision" sent to the workflow.
// ERR-NFS-SR-004: access control (CPC role) enforced by middleware.
// ERR-NFS-SR-005: rejection_reason is mandatory when decision=REJECT.
func (h *AddressChangeHandler) ApproveAddressChange(
	sctx *serverRoute.Context,
	req ApproveAddressChangeRequest,
) (*resp.AddressChangeApproveResponse, error) {
	// ERR-NFS-SR-005: rejection_reason is mandatory when decision=REJECT.
	if req.Decision == "REJECT" && (req.RejectionReason == nil || *req.RejectionReason == "") {
		log.Error(sctx.Ctx, "ApproveAddressChange: rejection reason missing for REJECT decision on %s", req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: "rejection_reason is required when decision is REJECT"}
	}

	// Validate request exists.
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}
	if sr.Status != "PENDING_APPROVAL" {
		log.Error(sctx.Ctx, "ApproveAddressChange: invalid status %s for request %s", sr.Status, req.RequestID)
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

	// WORKFLOW STATE: Retrieve workflow_id and workflow_run_id stored by StoreWorkflowState activity.
	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "ApproveAddressChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	// Map decision to the new status for response construction.
	// BR-NFS-012: IN_PROGRESS → COMPLETED / REJECTED / PENDING_DOCUMENTS.
	newStatus := decisionToStatus(req.Decision)

	// Signal WF-NFS-002 with the approval decision payload.
	approvalPayload := workflows.ApprovalDecisionPayload{
		Decision:         req.Decision,
		ApprovedBy:       strconv.FormatInt(req.ApprovedBy, 10),
		Reason:           strDeref(req.Remarks),
		RejectionReason:  req.RejectionReason,
		MissingDocuments: req.MissingDocuments,
	}
	err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalApprovalDecision, approvalPayload)
	if err != nil {
		log.Error(sctx.Ctx, "ApproveAddressChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "ApproveAddressChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)

	_ = sr // sr used for future access-control checks (ERR-NFS-SR-004)

	r := resp.NewAddressApproveResponse(
		req.RequestID,
		sr.TicketNumber,
		newStatus,
		req.Decision,
		time.Now().Format(time.RFC3339),
	)

	detail, err := h.addrRepo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err == nil {
		r.Data.AddressDetail = &resp.AddressDetailSummary{
			AddressType:     detail.AddressType,
			NewAddressLine1: detail.NewAddressLine1,
			NewAddressLine2: detail.NewAddressLine2,
			NewVillage:      detail.NewVillage,
			NewTaluka:       detail.NewTaluka,
			NewCity:         detail.NewCity,
			NewDistrict:     detail.NewDistrict,
			NewState:        detail.NewState,
			NewPincode:      detail.NewPincode,
		}
	}

	return r, nil
}

// ─── QC review (intermediate quality check) ───────────────────────────────────

// QCReviewAddressChange records the intermediate quality-check decision for a
// manual address change and signals WF-NFS-002 with the qc_decision signal.
//
// The request must be in PENDING_QC. A QC reviewer either FORWARDs it to the
// approver (→ PENDING_APPROVAL) or SEND_BACKs it for additional documents /
// data-entry corrections (→ PENDING_DOCUMENTS). On re-submission the request
// re-enters the QC stage — it can only reach the approver via QC.
func (h *AddressChangeHandler) QCReviewAddressChange(
	sctx *serverRoute.Context,
	req QCReviewAddressChangeRequest,
) (*resp.QCReviewResponse, error) {
	// missing_documents is mandatory when sending a request back.
	if req.Decision == "SEND_BACK" && len(req.MissingDocuments) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "QCReviewAddressChange: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	if sr.Status != "PENDING_QC" {
		log.Error(sctx.Ctx, "QCReviewAddressChange: invalid status %s for request %s", sr.Status, req.RequestID)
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

	// WORKFLOW STATE: retrieve workflow_id and workflow_run_id stored by StoreWorkflowState.
	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "QCReviewAddressChange: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewAddressChange: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "PENDING_APPROVAL" // FORWARD hands the request to the approver
	if req.Decision == "SEND_BACK" {
		// Missing-documents send-back (migration 053) — every channel waits in
		// PENDING_DOCUMENTS / DOCUMENTS_MISSING.
		newStatus = "PENDING_DOCUMENTS"
	}
	log.Info(sctx.Ctx, "QCReviewAddressChange: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)
	
	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)
	detail, err := h.addrRepo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err == nil {
		r.Data.AddressDetail = &resp.AddressDetailSummary{
			AddressType:     detail.AddressType,
			NewAddressLine1: detail.NewAddressLine1,
			NewAddressLine2: detail.NewAddressLine2,
			NewVillage:      detail.NewVillage,
			NewTaluka:       detail.NewTaluka,
			NewCity:         detail.NewCity,
			NewDistrict:     detail.NewDistrict,
			NewState:        detail.NewState,
			NewPincode:      detail.NewPincode,
		}
	}
	
	return r, nil
}

// ─── helpers ─────────────────────────────────────────────────────────────────

// decisionToStatus maps CPC decision strings to expected new request statuses.
// BR-NFS-012: state transition rules.
func decisionToStatus(decision string) string {
	switch decision {
	case "APPROVE":
		return "COMPLETED"
	case "REJECT":
		return "REJECTED"
	case "SEND_BACK":
		return "PENDING_DOCUMENTS"
	default:
		return "UNKNOWN"
	}
}

// strPtr returns a pointer to the given string.
func strPtr(s string) *string { return &s }

// strDeref safely dereferences a string pointer, returning "" if nil.
func strDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func int64Deref(s *int64) int64 {
	if s == nil {
		return 0
	}
	return *s
}

func validateManualAddressRequest(req InitiateAddressChangeRequest) error {

	if req.NewAddress.AddressUpdateFor != "INSURED" {
		return &apierrors.AppError{
			Code: 422,
			Message: fmt.Sprintf(
				"address change for %s is handled by Policy Service",
				req.NewAddress.AddressUpdateFor,
			),
		}
	}

	if req.NewAddress.AddressType == "" {
		return &apierrors.AppError{
			Code:    422,
			Message: "address_type is required",
		}
	}

	if req.NewAddress.NewAddressLine1 == "" {
		return &apierrors.AppError{
			Code:    422,
			Message: "new_address_line1 is required",
		}
	}

	if req.NewAddress.NewCity == "" {
		return &apierrors.AppError{
			Code:    422,
			Message: "new_city is required",
		}
	}

	if req.NewAddress.NewDistrict == "" {
		return &apierrors.AppError{
			Code:    422,
			Message: "new_district is required",
		}
	}

	if req.NewAddress.NewState == "" {
		return &apierrors.AppError{
			Code:    422,
			Message: "new_state is required",
		}
	}

	if req.NewAddress.NewPincode == "" {
		return &apierrors.AppError{
			Code:    422,
			Message: "new_pincode is required",
		}
	}

	if len(req.NewAddress.NewPincode) != 6 {
		return &apierrors.AppError{
			Code:    422,
			Message: "new_pincode must be exactly 6 digits",
		}
	}

	return nil
}
