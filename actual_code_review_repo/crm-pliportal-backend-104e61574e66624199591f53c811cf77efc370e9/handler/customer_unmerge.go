// Package handler — Customer ID (CID) Unmerge endpoints.
// FR-CIDM-005..007. Ticket prefix PSUMCI. Eligibility + maker-checker.
package handler

import (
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

// unmergeWindowOffice and unmergeWindowPortal are the default eligibility windows
// (BR-CIDM-020). They can be overridden via configuration
// (customer_core.unmergewindowoffice / customer_core.unmergewindowportal).
const (
	unmergeWindowOffice = 180
	unmergeWindowPortal = 90
)

// validCidUnmergeDocTypes are the document types accepted for a customer unmerge request.
var validCidUnmergeDocTypes = map[string]bool{
	"UNMERGING_FORM":               true,
	"UNMERGE_FORM":                 true,
	"ORIGINAL_MERGE_FORM_COPY":     true,
	"POLICY_BOND":                  true,
	"AADHAAR_CARD":                 true,
	"PAN_CARD":                     true,
	"IDENTITY_PROOF":               true,
	"ADDRESS_PROOF":                true,
	"CID_UNMERGE_APPLICATION_FORM": true,
	"OTHER":                        true,
}

// CIDUnmergeHandler handles the CID unmerge journey (FR-CIDM-005..007).
type CIDUnmergeHandler struct {
	*serverHandler.Base

	srRepo    *repo.ServiceRequestRepository
	mergeRepo *repo.MergeRepository
	custRepo  *repo.CustomerRepository
	docRepo   *repo.DocumentUploadRepository
	tc        client.Client
	cfg       *config.Config
}

// NewCIDUnmergeHandler constructs the handler and wires dependencies via Uber FX.
func NewCIDUnmergeHandler(
	srRepo *repo.ServiceRequestRepository,
	mergeRepo *repo.MergeRepository,
	custRepo *repo.CustomerRepository,
	docRepo *repo.DocumentUploadRepository,
	tc client.Client,
	cfg *config.Config,
) *CIDUnmergeHandler {
	base := serverHandler.New("CIDUnmerge").
		SetPrefix("/v1").
		AddPrefix("")
	return &CIDUnmergeHandler{
		Base:      base,
		srRepo:    srRepo,
		mergeRepo: mergeRepo,
		custRepo:  custRepo,
		docRepo:   docRepo,
		tc:        tc,
		cfg:       cfg,
	}
}

// Routes registers the CID unmerge HTTP routes.
func (h *CIDUnmergeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/cid-unmerge/initiate", h.InitiateCidUnmerge).Name("Initiate CID Unmerge").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/cid-unmerge/initiate", h.InitiateCidUnmerge).Name("Initiate CID Unmerge (CP)").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/cid-unmerge/initiate", h.InitiateCidUnmerge).Name("Initiate CID Unmerge (AP)").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/cid-unmerge/initiate", h.InitiateCidUnmerge).Name("Initiate CID Unmerge (CG)").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/nfs/cid-unmerge/:request_id/data-entry", h.DataEntryUnmerge).Name("Unmerge Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/cid-unmerge/:request_id/data-entry", h.DataEntryUnmerge).Name("Unmerge Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/cid-unmerge/:request_id/data-entry", h.DataEntryUnmerge).Name("Unmerge Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/cid-unmerge/:request_id/data-entry", h.DataEntryUnmerge).Name("Unmerge Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/cid-unmerge/:request_id/eligibility", h.EvaluateEligibility).Name("Evaluate Unmerge Eligibility").UserId("user_id"),
		serverRoute.POST("/cp/nfs/cid-unmerge/:request_id/eligibility", h.EvaluateEligibility).Name("Evaluate Unmerge Eligibility (CP)").UserId("user_id"),
		serverRoute.POST("/ap/nfs/cid-unmerge/:request_id/eligibility", h.EvaluateEligibility).Name("Evaluate Unmerge Eligibility (AP)").UserId("user_id"),
		serverRoute.POST("/cg/nfs/cid-unmerge/:request_id/eligibility", h.EvaluateEligibility).Name("Evaluate Unmerge Eligibility (CG)").UserId("user_id"),
		serverRoute.POST("/nfs/cid-unmerge/:request_id/verify-otp", h.VerifyUnmergeOTP).Name("Verify CID Unmerge OTP").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cp/nfs/cid-unmerge/:request_id/verify-otp", h.VerifyUnmergeOTP).Name("Verify CID Unmerge OTP (CP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/ap/nfs/cid-unmerge/:request_id/verify-otp", h.VerifyUnmergeOTP).Name("Verify CID Unmerge OTP (AP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cg/nfs/cid-unmerge/:request_id/verify-otp", h.VerifyUnmergeOTP).Name("Verify CID Unmerge OTP (CG)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/nfs/cid-unmerge/:request_id/submit", h.SubmitUnmerge).Name("Submit CID Unmerge").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/cid-unmerge/:request_id/submit", h.SubmitUnmerge).Name("Submit CID Unmerge (CP)").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/cid-unmerge/:request_id/submit", h.SubmitUnmerge).Name("Submit CID Unmerge (AP)").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/cid-unmerge/:request_id/submit", h.SubmitUnmerge).Name("Submit CID Unmerge (CG)").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/cid-unmerge/:request_id/approve", h.ApproveUnmerge).Name("Approve CID Unmerge").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/cid-unmerge/:request_id/approve", h.ApproveUnmerge).Name("Approve CID Unmerge (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/cid-unmerge/:request_id/approve", h.ApproveUnmerge).Name("Approve CID Unmerge (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/cid-unmerge/:request_id/approve", h.ApproveUnmerge).Name("Approve CID Unmerge (CG)").UserId("approved_by"),
		serverRoute.GET("/nfs/cid-unmerge/merged-list/:customer_id", h.GetMergedList).Name("Get Merged List for Unmerge"),
		serverRoute.GET("/cp/nfs/cid-unmerge/merged-list/:customer_id", h.GetMergedList).Name("Get Merged List for Unmerge (CP)"),
		serverRoute.GET("/ap/nfs/cid-unmerge/merged-list/:customer_id", h.GetMergedList).Name("Get Merged List for Unmerge (AP)"),
		serverRoute.GET("/cg/nfs/cid-unmerge/merged-list/:customer_id", h.GetMergedList).Name("Get Merged List for Unmerge (CG)"),
	}
}

// GetMergedList returns full details of all merged CIDs (request ID, primary policy, secondary policies) for unmerge.
func (h *CIDUnmergeHandler) GetMergedList(
	sctx *serverRoute.Context,
	req GetMergedListRequest,
) (*resp.MergedListResponse, error) {
	customerID := req.CustomerID
	if customerID == 0 {
		customerID = req.PrimaryCustomerID
	}
	if customerID == 0 {
		if authID, ok := cidAuthCustomerID(sctx); ok && authID > 0 {
			customerID = authID
		}
	}
	if customerID == 0 {
		return nil, &apierrors.AppError{Code: 400, Message: "customer_id is required (via path, query param, or X-Customer-Id header)"}
	}

	summary, err := h.mergeRepo.GetMergedCustomerDetails(sctx.Ctx, customerID)
	if err != nil {
		log.Error(sctx.Ctx, "GetMergedList: failed for customer %d: %v", customerID, err)
		return nil, err
	}
	return resp.NewMergedListResponse(summary), nil
}

// unmergeWindowDays returns the configured eligibility window (in days) for the
// given engine channel, falling back to the BR-CIDM-020 defaults.
func (h *CIDUnmergeHandler) unmergeWindowDays(engineChannel string) int {
	if engineChannel == "Portal" {
		if v := h.cfg.GetInt("customer_core.unmergewindowportal"); v > 0 {
			return v
		}
		return unmergeWindowPortal
	}
	if v := h.cfg.GetInt("customer_core.unmergewindowoffice"); v > 0 {
		return v
	}
	return unmergeWindowOffice
}

// ─── FR-CIDM-005: Initiate ───────────────────────────────────────────────────

// InitiateCidUnmerge creates an UNMERGE_CUSTOMER_ID request and starts the workflow.
func (h *CIDUnmergeHandler) InitiateCidUnmerge(
	sctx *serverRoute.Context,
	req InitiateCidUnmergeRequest,
) (*resp.UnmergeRequestResponse, error) {

	if len(req.MergedList) == 0 && req.MergedListRaw != "" {
		if err := json.Unmarshal([]byte(req.MergedListRaw), &req.MergedList); err != nil {
			log.Error(sctx.Ctx, "InitiateCidUnmerge: failed to parse merged_list JSON from form-data: %v", err)
			return nil, &apierrors.AppError{Code: 400, Message: fmt.Sprintf("invalid merged_list JSON in form-data: %v", err)}
		}
	}

	if len(req.MergedList) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "merged_list is required and must have at least 1 item"}
	}

	authMethod := req.AuthMethod
	if authMethod == "" {
		_, authMethod = cidChannelToEngine(req.Channel)
	}

	// VR-CIDM-024: reason_text is mandatory when reason_code = OTHER.
	if req.ReasonCode == "OTHER" && (req.ReasonText == nil || strings.TrimSpace(*req.ReasonText) == "") {
		return nil, &apierrors.AppError{Code: 422, Message: "VR-CIDM-024: reason_text is required when reason_code is OTHER"}
	}

	if authMethod == "AADHAAR" {
		if _, err := h.custRepo.FetchReferenceKey(sctx.Ctx, req.PrimaryCustomerID); err != nil {
			if errors.Is(err, repo.ErrEKYCNotDone) {
				log.Error(sctx.Ctx, "InitiateCidUnmerge: eKYC not done for customer %d — Aadhaar request not allowed", req.PrimaryCustomerID)
				return nil, &apierrors.AppError{Code: 422, Message: "eKYC not done: customer not allowed to process the modification request through Aadhaar"}
			}
			log.Error(sctx.Ctx, "InitiateCidUnmerge: failed to fetch reference_key for customer %d: %v", req.PrimaryCustomerID, err)
			return nil, err
		}
		_, email, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.PrimaryCustomerID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateCidUnmerge: failed to fetch contact for customer %d: %v", req.PrimaryCustomerID, err)
			return nil, err
		}
		if strings.TrimSpace(email) == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "Email address is not available. Please update the email address and try again, or proceed through CPC."}
		}
	}

	if authMethod == "MANUAL" && (req.OfficeID == nil || *req.OfficeID == 0) {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for manual customer unmerge"}
	}
	if req.OfficeID != nil && *req.OfficeID != 0 && len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}

	// BR-CIDM-009 / FR-CIDM-005: unmerge is privileged.
	if req.Channel == "PORTAL" || req.Channel == "CP" {
		if authID, ok := cidAuthCustomerID(sctx); ok && authID != req.PrimaryCustomerID {
			return nil, &apierrors.AppError{Code: 403, Message: "ERR-CIDM-008: portal customers may only unmerge their own CIDs"}
		}
	} else {
		role := cidActorRole(sctx)
		if role != "" && !cidIsSupervisor(role) {
			return nil, &apierrors.AppError{Code: 403, Message: "ERR-CIDM-008: unmerge can only be initiated by a CPC Supervisor, Divisional Head or admin"}
		}
	}

	// BR-CIDM-010/012, FR-CIDM-005: an unmerge must be scoped to the specific
	// original approved merge it reverses.
	firstOriginalMergeReqID := req.MergedList[0].OriginalMergeRequestID
	for _, item := range req.MergedList {
		if item.OriginalMergeRequestID != firstOriginalMergeReqID {
			return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-010: all items in merged_list must belong to the same original_merge_request_id"}
		}
	}

	originalMergeReqID, err := h.mergeRepo.ResolveOriginalMergeRequest(sctx.Ctx, req.PrimaryCustomerID, &firstOriginalMergeReqID)
	if err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("ERR-CIDM-010: %v", err)}
	}
	if originalMergeReqID == "" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("ERR-CIDM-010: no active merge found to reverse for primary CID %d", req.PrimaryCustomerID)}
	}

	// Validate the primary CID exists.
	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.PrimaryCustomerID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("primary customer %d not found", req.PrimaryCustomerID)}
		}
		log.Error(sctx.Ctx, "InitiateCidUnmerge: load customer %d: %v", req.PrimaryCustomerID, err)
		return nil, err
	}

	isDup, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.PrimaryCustomerID, "UNMERGE_CUSTOMER_ID")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateCidUnmerge: duplicate check failed: %v", err)
		return nil, err
	}
	if isDup {
		return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending unmerge request exists: %s. Complete or withdraw it first", existingTicket)}
	}

	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "UNMERGE_CUSTOMER_ID")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateCidUnmerge: ticket generation failed: %v", err)
		return nil, err
	}

	initiatedBy := req.InitiatedBy
	if initiatedBy == 0 {
		initiatedBy = req.PrimaryCustomerID
	}
	initiatedByStr := strconv.FormatInt(initiatedBy, 10)
	requestID := uuid.New().String()

	sr := domain.ServiceRequest{
		RequestID:    requestID,
		TicketNumber: ticketNumber,
		CustomerID:   req.PrimaryCustomerID,
		RequestType:  "UNMERGE_CUSTOMER_ID",
		AuthMethod:   authMethod,
		Status:       "CREATED",
		Channel:      req.Channel,
		OfficeID:     req.OfficeID,
		InitiatedBy:  initiatedBy,
		CreatedBy:    initiatedByStr,
	}

	// Resolve HO Office if office provided
	if req.OfficeID != nil && *req.OfficeID != 0 {
		hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateCidUnmerge: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
			return nil, officeLookupAppError(err)
		}
		sr.HOOfficeID = &hoID
	}

	var mergedItems []domain.UnmergeItem
	for _, item := range req.MergedList {
		mergedItems = append(mergedItems, domain.UnmergeItem{
			OriginalMergeRequestID: item.OriginalMergeRequestID,
			SecondaryCID:           item.SecondaryCID,
		})
	}

	detail := &domain.CIDUnmergeDetail{
		DetailID:               uuid.New().String(),
		RequestID:              requestID,
		PrimaryCustomerID:      req.PrimaryCustomerID,
		PrimaryPolicyNumber:    req.PrimaryPolicyNumber,
		OriginalMergeRequestID: &originalMergeReqID,
		MergedItems:            mergedItems,
		ReasonCode:             req.ReasonCode,
		ReasonText:             req.ReasonText,
		CreatedBy:              &initiatedByStr,
	}

	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     requestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","channel":"%s","auth_method":"%s","reason_code":"%s"}`, ticketNumber, req.Channel, authMethod, req.ReasonCode),
		PerformedByID: initiatedByStr,
		Notes:         strPtr("CID unmerge request initiated"),
	}

	// Channel routing for documents:
	//   - CP (MANUAL) : documents are MANDATORY at creation (index-with-upload);
	//                   the request skips data-entry and goes straight to QC.
	//   - IMS / others: documents are optional at creation and uploaded during data entry.
	//   - AADHAAR     : documents not mandatory at creation.
	if authMethod == "MANUAL" && req.Channel == workflows.ChannelCP && len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required at creation for the CP channel"}
	}

	var createdDocs []domain.DocumentUpload
	if len(req.File) > 0 {
		docType := req.DocumentType
		if docType == "" {
			docType = "UNMERGE_FORM"
		}
		if !validCidUnmergeDocTypes[docType] {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q for customer unmerge", docType)}
		}
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = initiatedByStr
		}
		for _, file := range req.File {
			mimeType, vErr := ValidateUploadDocument(sctx, file)
			if vErr != nil {
				return nil, vErr
			}
			createdDocs = append(createdDocs, domain.DocumentUpload{
				RequestID:          requestID,
				DocumentType:       docType,
				FileName:           file.Filename,
				FileSizeBytes:      file.Size,
				MimeType:           mimeType,
				FileURL:            fmt.Sprintf("ecms/nfs/%s/%s", requestID, file.Filename),
				VerificationStatus: "PENDING",
				UploadedBy:         uploadedBy,
				CreatedBy:          uploadedBy,
				UploadChannel:      req.Channel,
			})
		}
	}

	documentIDs, err := h.mergeRepo.CreateUnmergeRequestWithDocs(sctx.Ctx, &sr, detail, audit, createdDocs)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateCidUnmerge: create request with docs failed: %v", err)
		return nil, err
	}

	if len(req.File) > 0 {
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = initiatedByStr
		}
		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(
			sctx.Ctx, sr.CustomerID, requestID, documentIDs, req.File, uploadedBy,
		); err != nil {
			log.Error(sctx.Ctx, "InitiateCidUnmerge: failed to upload documents to ECMS: %v", err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateCidUnmerge: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	engineChannel, _ := cidChannelToEngine(req.Channel)
	windowDays := h.unmergeWindowDays(engineChannel)

	wfInput := workflows.CIDWorkflowInput{
		RequestID:    requestID,
		TicketNumber: ticketNumber,
		CustomerID:   req.PrimaryCustomerID,
		AuthMethod:   authMethod,
		Channel:      req.Channel,
		OfficeID:     int64Deref(req.OfficeID),
		InitiatedBy:  initiatedByStr,
		SLADays:      slaDays,
		WindowDays:   windowDays,
	}
	wfInput.MissingDocReminderDays = h.cfg.GetInt(constants.MissingDocsConfigReminderDays)
	wfInput.MissingDocExpiryDays = h.cfg.GetInt(constants.MissingDocsConfigExpiryDays)

	workflowID := fmt.Sprintf("cid-unmerge-%s-%s", authMethod, requestID)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}

	otpSent := false
	if authMethod == "AADHAAR" {
		if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.AadhaarUnmergeWorkflow, wfInput); err != nil {
			log.Error(sctx.Ctx, "InitiateCidUnmerge: start AadhaarUnmergeWorkflow failed: %v", err)
			return nil, err
		}
		// Only report the OTP as sent once the workflow confirms the gateway issued it.
		sent, err := awaitAadhaarOTP(sctx.Ctx, h.tc, "InitiateCidUnmerge", workflowID)
		if err != nil {
			return nil, err
		}
		otpSent = sent
	} else {
		dl := time.Now().AddDate(0, 0, slaDays)
		if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, requestID, dl); err != nil {
			log.Error(sctx.Ctx, "InitiateCidUnmerge: set SLA deadline failed: %v", err)
			return nil, err
		}
		if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualUnmergeWorkflow, wfInput); err != nil {
			log.Error(sctx.Ctx, "InitiateCidUnmerge: start ManualUnmergeWorkflow failed: %v", err)
			return nil, err
		}
	}

	now := time.Now()
	res := resp.NewUnmergeRequestResponse(port.CreateSuccess, requestID, ticketNumber, "CREATED", detail, nil, &now, nil)
	if authMethod == "AADHAAR" {
		if otpSent {
			res.Data.Message = "otp has been sent to your aadhar linked mobile number"
		} else {
			res.Data.Message = otpPendingMessage
		}
	} else if req.Channel == workflows.ChannelCP {
		res.Data.Message = "Customer unmerge request created. Awaiting QC review."
	} else {
		res.Data.Message = "Customer unmerge request created. Awaiting data entry."
	}
	return res, nil
}

// ─── Data Entry ────────────────────────────────────────────────────────────────

// DataEntryUnmerge performs the operator data-entry step for a manual unmerge.
// The request must be in CREATED or DATA_ENTRY_IN_PROGRESS state.
func (h *CIDUnmergeHandler) DataEntryUnmerge(
	sctx *serverRoute.Context,
	req UnmergeDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "DataEntryUnmerge: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryUnmerge: failed to fetch request %s: %v", req.RequestID, err)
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
	if sr.Status != "CREATED" && sr.Status != "DATA_ENTRY_IN_PROGRESS" {
		log.Error(sctx.Ctx, "DataEntryUnmerge: invalid status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; data entry requires CREATED or DATA_ENTRY_IN_PROGRESS", req.RequestID, sr.Status)}
	}

	hoOfficeID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryUnmerge: failed to resolve ho_office_id for office %d: %v", req.OfficeID, err)
		return nil, officeLookupAppError(err)
	}

	docType := req.DocumentType
	if docType == "" {
		docType = "UNMERGE_FORM"
	}
	if !validCidUnmergeDocTypes[docType] {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q for customer unmerge", docType)}
	}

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

	createdDocs := make([]domain.DocumentUpload, 0, len(req.File))
	for i, file := range req.File {
		createdDocs = append(createdDocs, domain.DocumentUpload{
			RequestID:          sr.RequestID,
			DocumentType:       docType,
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
		NewValueJSON:  dataEntryAuditJSON(fmt.Sprintf(`{"document_count": %d, "document_type": "%s"}`, len(createdDocs), docType), missingDocs, remarks),
		PerformedByID: dataEntryBy,
		Notes:         strPtr("Documents uploaded during unmerge data entry"),
		Channel:       &sr.Channel,
		OfficeID:      &req.OfficeID,
	}

	missingDocsScans := sr.IsMissingDocsDataEntry()
	if missingDocsScans {
		if err := checkMissingDocsScanUpload(sctx, h.srRepo, sr, docType); err != nil {
			return nil, err
		}
	}
	documentIDs, err := h.docRepo.CreateBatch(sctx.Ctx, createdDocs, &docAudit)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryUnmerge: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(
		sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy,
	); err != nil {
		log.Error(sctx.Ctx, "DataEntryUnmerge: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryUnmerge: files uploaded to ECMS with ref %s", ecmsRef)
	}

	// Optional operator edits to unmerge items or details
	if len(req.NewMergedList) == 0 && req.NewMergedListRaw != "" {
		if err := json.Unmarshal([]byte(req.NewMergedListRaw), &req.NewMergedList); err != nil {
			log.Error(sctx.Ctx, "DataEntryUnmerge: failed to parse new_merged_list JSON: %v", err)
			return nil, &apierrors.AppError{Code: 400, Message: fmt.Sprintf("invalid new_merged_list JSON in form-data: %v", err)}
		}
	}

	var mergedItems []domain.UnmergeItem
	if len(req.NewMergedList) > 0 {
		for _, item := range req.NewMergedList {
			mergedItems = append(mergedItems, domain.UnmergeItem{
				OriginalMergeRequestID: item.OriginalMergeRequestID,
				SecondaryCID:           item.SecondaryCID,
			})
		}
	}

	if req.NewPrimaryPolicyNumber != nil || req.NewReasonCode != nil || req.NewReasonText != nil || len(mergedItems) > 0 {
		if err := h.mergeRepo.UpdateUnmergeDetail(
			sctx.Ctx,
			req.RequestID,
			req.NewPrimaryPolicyNumber,
			req.NewReasonCode,
			req.NewReasonText,
			mergedItems,
			req.UploadedBy,
		); err != nil {
			log.Error(sctx.Ctx, "DataEntryUnmerge: failed to update unmerge detail for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryUnmerge: failed to persist office/ho_office for %s: %v", req.RequestID, err)
		return nil, err
	}

	// After a post-office receipt of missing documents, link the scans; the request
	// goes to QC only once every received document has its scan.
	if missingDocsScans {
		scans := make([]repo.MissingDocScan, 0, len(documentIDs))
		for _, id := range documentIDs {
			scans = append(scans, repo.MissingDocScan{DocType: docType, DocumentID: id})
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
		log.Error(sctx.Ctx, "DataEntryUnmerge: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryUnmerge: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryUnmerge: request %s → PENDING_QC (office=%d ho_office=%d), workflow %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── FR-CIDM-006: Eligibility ────────────────────────────────────────────────

// EvaluateEligibility runs the 7 system checks and persists the result.
func (h *CIDUnmergeHandler) EvaluateEligibility(
	sctx *serverRoute.Context,
	req EvaluateUnmergeEligibilityRequest,
) (*resp.EligibilityResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}

	engineChannel, _ := cidChannelToEngine(sr.Channel)
	windowDays := h.unmergeWindowDays(engineChannel)

	result, err := h.mergeRepo.EvaluateUnmergeEligibility(sctx.Ctx, req.RequestID, windowDays)
	if err != nil {
		log.Error(sctx.Ctx, "EvaluateEligibility: failed for %s: %v", req.RequestID, err)
		return nil, err
	}

	if eligibilityJSON, mErr := json.Marshal(result); mErr == nil {
		if sErr := h.mergeRepo.SaveEligibility(sctx.Ctx, req.RequestID, result.Eligible, eligibilityJSON); sErr != nil {
			log.Error(sctx.Ctx, "EvaluateEligibility: persist result for %s: %v", req.RequestID, sErr)
		}
	}

	return resp.NewEligibilityResponse(result), nil
}

// ─── FR-CIDM-005: Verify OTP (portal channel with 2FA) ───────────────────────

// VerifyUnmergeOTP signals the running Aadhaar unmerge workflow with the submitted OTP
// (handles sequential 2FA: first tries Email OTP confirm_change, falls back to Aadhaar OTP submit_otp).
func (h *CIDUnmergeHandler) VerifyUnmergeOTP(
	sctx *serverRoute.Context,
	req CidVerifyOTPRequest,
) (*resp.UnmergeRequestResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil || wfID == "" {
		wfID = fmt.Sprintf("cid-unmerge-AADHAAR-%s", req.RequestID)
	}

	// First try Factor 2 (Email OTP: confirm_change)
	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   wfID,
		RunID:        wfRunID,
		UpdateName:   workflows.UpdateConfirmChange,
		Args:         []any{workflows.ConfirmChangePayload{TwoFactorOTP: req.OTP}},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	var updateResult bool
	if err == nil {
		err = updateHandle.Get(sctx.Ctx, &updateResult)
	}

	// Still in Factor 1 (Aadhaar OTP phase) → try submit_otp instead
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "unknown update") {
		otpPayload := workflows.OTPSignalPayload{
			OTP:            req.OTP,
			OTPReferenceID: req.OTPRef,
			CustomerID:     sr.CustomerID,
		}
		updateHandle, err = h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
			WorkflowID:   wfID,
			RunID:        wfRunID,
			UpdateName:   workflows.UpdateSubmitOTP,
			Args:         []any{otpPayload},
			WaitForStage: client.WorkflowUpdateStageCompleted,
		})
		if err != nil {
			log.Error(sctx.Ctx, "VerifyUnmergeOTP: submit Aadhaar OTP update to %s: %v", wfID, err)
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid Aadhaar OTP or verification failed."}
		}
		if err := updateHandle.Get(sctx.Ctx, &updateResult); err != nil {
			errMsg := err.Error()
			if strings.Contains(errMsg, "maximum OTP attempts exceeded") || strings.Contains(errMsg, "OTP verification closed") {
				return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP. Max 3 attempts reached. Request has been rejected."}
			}
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP. Please check and try again."}
		}
		statusMsg := port.StatusCodeAndMessage{
			StatusCode: 200,
			Success:    true,
			Message:    "Aadhaar OTP verified. Email OTP sent to your registered email id.",
		}
		return h.buildUnmergeResponse(sctx, statusMsg, sr.RequestID, sr.TicketNumber, "IN_PROGRESS")
	}

	if err != nil {
		log.Error(sctx.Ctx, "VerifyUnmergeOTP: OTP verification failed in workflow %s: %v", wfID, err)
		return nil, &apierrors.AppError{Code: 400, Message: "Invalid OTP or verification failed."}
	}

	// Determine whether the email factor is still pending via the workflow query.
	var currentStep string
	if q, qErr := h.tc.QueryWorkflow(sctx.Ctx, wfID, wfRunID, "get_2fa_step"); qErr == nil && q != nil {
		_ = q.Get(&currentStep)
	}
	if currentStep == "WAITING_EMAIL_OTP" {
		statusMsg := port.StatusCodeAndMessage{
			StatusCode: 200,
			Success:    true,
			Message:    "Aadhaar OTP verified. Email OTP sent to your registered email id.",
		}
		return h.buildUnmergeResponse(sctx, statusMsg, sr.RequestID, sr.TicketNumber, "IN_PROGRESS")
	}

	statusMsg := port.StatusCodeAndMessage{
		StatusCode: 200,
		Success:    true,
		Message:    "Two-factor authentication complete. Customer unmerge is being applied.",
	}
	return h.buildUnmergeResponse(sctx, statusMsg, sr.RequestID, sr.TicketNumber, "COMPLETED")
}

// ─── FR-CIDM-005: Submit ─────────────────────────────────────────────────────

// SubmitUnmerge enforces the submission pre-conditions (FR-CIDM-007, BR-CIDM-011):
// eligibility must have been evaluated and passed before the request can be
// submitted, and — for the manual maker-checker channels — signals the running
// workflow that documents have been submitted so it advances into the DE/QC stage.
func (h *CIDUnmergeHandler) SubmitUnmerge(
	sctx *serverRoute.Context,
	req SubmitUnmergeRequest,
) (*resp.UnmergeRequestResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}

	if req.ReasonCode != nil {
		if *req.ReasonCode == "OTHER" && (req.ReasonText == nil || strings.TrimSpace(*req.ReasonText) == "") {
			return nil, &apierrors.AppError{Code: 422, Message: "VR-CIDM-024: reason_text is required when reason_code is OTHER"}
		}
		if err := h.mergeRepo.UpdateUnmergeReason(sctx.Ctx, req.RequestID, *req.ReasonCode, req.ReasonText); err != nil {
			log.Error(sctx.Ctx, "SubmitUnmerge: update reason for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	// BR-CIDM-010/011, FR-CIDM-006/007: eligibility must have been evaluated and
	// passed before the unmerge can be submitted for approval.
	detail, err := h.mergeRepo.GetUnmergeDetail(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "SubmitUnmerge: load detail for %s: %v", req.RequestID, err)
		return nil, err
	}
	if detail.Eligible == nil {
		return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-010: eligibility must be evaluated before submission"}
	}
	if !*detail.Eligible {
		return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-010: request is not eligible for unmerge and cannot be submitted"}
	}

	// For the manual maker-checker channels, advance the workflow into the DE/QC
	// stage by signalling documents_submitted.
	statusToReturn := sr.Status
	if sr.AuthMethod != "AADHAAR" {
		wfID, wfRunID, wErr := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
		if wErr != nil {
			log.Error(sctx.Ctx, "SubmitUnmerge: get workflow state for %s: %v", req.RequestID, wErr)
			return nil, wErr
		}
		submittedBy := req.SubmittedBy
		if submittedBy == 0 {
			submittedBy = sr.InitiatedBy
		}

		var documentIDs []string
		if len(req.File) > 0 {
			var createdDocs []*domain.DocumentUpload

			for i, file := range req.File {
				docType := "UNMERGE_FORM"
				if i < len(req.DocumentType) && req.DocumentType[i] != "" {
					docType = req.DocumentType[i]
				}

				mimeType, err := ValidateUploadDocument(sctx, file)
				if err != nil {
					log.Error(sctx.Ctx, "SubmitUnmerge: validate document %s failed: %v", file.Filename, err)
					return nil, err
				}

				doc := &domain.DocumentUpload{
					RequestID:          req.RequestID,
					DocumentType:       docType,
					FileName:           file.Filename,
					FileSizeBytes:      file.Size,
					MimeType:           mimeType,
					FileURL:            fmt.Sprintf("ecms/nfs/%s/%s", req.RequestID, file.Filename),
					VerificationStatus: "PENDING",
					UploadedBy:         strconv.FormatInt(req.SubmittedBy, 10),
					CreatedBy:          strconv.FormatInt(req.SubmittedBy, 10),
					UploadChannel:      sr.Channel,
				}

				created, err := h.docRepo.Create(sctx.Ctx, doc)
				if err != nil {
					log.Error(sctx.Ctx, "SubmitUnmerge: failed to save document metadata for %s: %v", req.RequestID, err)
					return nil, err
				}
				createdDocs = append(createdDocs, created)
			}

			for _, doc := range createdDocs {
				documentIDs = append(documentIDs, doc.DocumentID)
			}

			ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(
				sctx.Ctx,
				sr.CustomerID,
				req.RequestID,
				documentIDs,
				req.File,
				strconv.FormatInt(req.SubmittedBy, 10),
			)
			if err != nil {
				log.Error(sctx.Ctx, "SubmitUnmerge: failed to upload documents to ECMS: %v", err)
				return nil, ecmsAppError(err)
			}
			log.Info(sctx.Ctx, "SubmitUnmerge: files uploaded to ECMS with ref %s", ecmsRef)
		}

		payload := activities.DocumentsSubmittedPayload{
			RequestID:         req.RequestID,
			UploadedDocuments: documentIDs,
			SubmittedBy:       strconv.FormatInt(submittedBy, 10),
		}
		if sErr := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDocumentsSubmitted, payload); sErr != nil {
			log.Error(sctx.Ctx, "SubmitUnmerge: signal documents_submitted to %s: %v", wfID, sErr)
			return nil, sErr
		}
		statusToReturn = "PENDING_QC"
	}

	return h.buildUnmergeResponse(sctx, port.UpdateSuccess, sr.RequestID, sr.TicketNumber, statusToReturn)
}

// ─── FR-CIDM-007: Approve & execute ──────────────────────────────────────────

// ApproveUnmerge signals the running unmerge workflow with the approver decision.
func (h *CIDUnmergeHandler) ApproveUnmerge(
	sctx *serverRoute.Context,
	req CidDecisionRequest,
) (*resp.UnmergeRequestResponse, error) {
	// REDIRECT is the approver's send-back for missing documents (migration 053).
	if req.Decision == "REDIRECT" {
		req.Decision = "SEND_BACK"
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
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
		log.Error(sctx.Ctx, "ApproveUnmerge: get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	approvedBy := req.ApprovedBy
	if approvedBy == 0 {
		approvedBy = sr.InitiatedBy
	}
	approvalPayload := workflows.ApprovalDecisionPayload{
		Decision:   req.Decision,
		ApprovedBy: strconv.FormatInt(approvedBy, 10),
		Reason:     strDeref(req.Remarks),

		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalApprovalDecision, approvalPayload); err != nil {
		log.Error(sctx.Ctx, "ApproveUnmerge: signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "COMPLETED"
	switch req.Decision {
	case "REJECT":
		newStatus = "REJECTED"
	case "SEND_BACK":
		newStatus = "PENDING_DOCUMENTS"
	}
	return h.buildUnmergeResponse(sctx, port.UpdateSuccess, sr.RequestID, sr.TicketNumber, newStatus)
}

// ─── helpers ─────────────────────────────────────────────────────────────────

// buildUnmergeResponse loads the unmerge detail and builds the response.
func (h *CIDUnmergeHandler) buildUnmergeResponse(
	sctx *serverRoute.Context,
	status port.StatusCodeAndMessage,
	requestID, ticketNumber, reqStatus string,
) (*resp.UnmergeRequestResponse, error) {
	detail, err := h.mergeRepo.GetUnmergeDetail(sctx.Ctx, requestID)
	if err != nil {
		log.Error(sctx.Ctx, "buildUnmergeResponse: get detail for %s: %v", requestID, err)
		return nil, err
	}
	docs, _, err := h.docRepo.ListByRequestID(sctx.Ctx, requestID, 0, 100)
	if err != nil {
		log.Error(sctx.Ctx, "buildUnmergeResponse: list documents for %s: %v", requestID, err)
		docs = nil
	}
	return resp.NewUnmergeRequestResponse(status, requestID, ticketNumber, reqStatus, detail, nil, nil, docs), nil
}
