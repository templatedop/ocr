// Package handler — Customer ID (CID) Merge endpoints.
// FR-CIDM-001..004. Ticket prefix PSMCI. Mirrors the NFS address-change engine.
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

// CIDMergeHandler handles the CID merge journey (FR-CIDM-001..004).
type CIDMergeHandler struct {
	*serverHandler.Base

	srRepo    *repo.ServiceRequestRepository
	mergeRepo *repo.MergeRepository
	custRepo  *repo.CustomerRepository
	docRepo   *repo.DocumentUploadRepository
	tc        client.Client
	cfg       *config.Config
}

// NewCIDMergeHandler constructs the handler and wires dependencies via Uber FX.
func NewCIDMergeHandler(
	srRepo *repo.ServiceRequestRepository,
	mergeRepo *repo.MergeRepository,
	custRepo *repo.CustomerRepository,
	docRepo *repo.DocumentUploadRepository,
	tc client.Client,
	cfg *config.Config,
) *CIDMergeHandler {
	base := serverHandler.New("CIDMerge").
		SetPrefix("/v1").
		AddPrefix("")
	return &CIDMergeHandler{
		Base:      base,
		srRepo:    srRepo,
		mergeRepo: mergeRepo,
		custRepo:  custRepo,
		docRepo:   docRepo,
		tc:        tc,
		cfg:       cfg,
	}
}

// Routes registers the CID merge HTTP routes.
func (h *CIDMergeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/cid-merge/initiate", h.InitiateCidMerge).Name("Initiate CID Merge").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/cid-merge/initiate", h.InitiateCidMerge).Name("Initiate CID Merge (CP)").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/cid-merge/initiate", h.InitiateCidMerge).Name("Initiate CID Merge (AP)").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/cid-merge/initiate", h.InitiateCidMerge).Name("Initiate CID Merge (CG)").UserId("initiated_by").
			DependsOn(port.MasterDataOfficeDetails(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/nfs/cid-merge/:request_id/data-entry", h.DataEntryMerge).Name("Merge Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/cid-merge/:request_id/data-entry", h.DataEntryMerge).Name("Merge Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/cid-merge/:request_id/data-entry", h.DataEntryMerge).Name("Merge Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/cid-merge/:request_id/data-entry", h.DataEntryMerge).Name("Merge Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.GET("/nfs/cid-merge/candidates", h.SearchMergeCandidates).Name("Search Merge Candidates"),
		serverRoute.GET("/cp/nfs/cid-merge/candidates", h.SearchMergeCandidates).Name("Search Merge Candidates (CP)"),
		serverRoute.GET("/ap/nfs/cid-merge/candidates", h.SearchMergeCandidates).Name("Search Merge Candidates (AP)"),
		serverRoute.GET("/cg/nfs/cid-merge/candidates", h.SearchMergeCandidates).Name("Search Merge Candidates (CG)"),
		// serverRoute.POST("/nfs/cid-merge/:request_id/items", h.AddMergeItem).Name("Add Merge Item"),
		// serverRoute.DELETE("/nfs/cid-merge/:request_id/items/:item_id", h.RemoveMergeItem).Name("Remove Merge Item"),
		serverRoute.POST("/nfs/cid-merge/:request_id/verify-otp", h.VerifyMergeOTP).Name("Verify CID Merge OTP").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cp/nfs/cid-merge/:request_id/verify-otp", h.VerifyMergeOTP).Name("Verify CID Merge OTP (CP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/ap/nfs/cid-merge/:request_id/verify-otp", h.VerifyMergeOTP).Name("Verify CID Merge OTP (AP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cg/nfs/cid-merge/:request_id/verify-otp", h.VerifyMergeOTP).Name("Verify CID Merge OTP (CG)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/nfs/cid-merge/:request_id/submit", h.SubmitMerge).Name("Submit CID Merge").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/cid-merge/:request_id/submit", h.SubmitMerge).Name("Submit CID Merge (CP)").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/cid-merge/:request_id/submit", h.SubmitMerge).Name("Submit CID Merge (AP)").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/cid-merge/:request_id/submit", h.SubmitMerge).Name("Submit CID Merge (CG)").UserId("submitted_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/cid/:request_id/qc-review", h.QCReviewCid).Name("QC Review CID Merge/Unmerge").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/cid/:request_id/qc-review", h.QCReviewCid).Name("QC Review CID Merge/Unmerge (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/cid/:request_id/qc-review", h.QCReviewCid).Name("QC Review CID Merge/Unmerge (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/cid/:request_id/qc-review", h.QCReviewCid).Name("QC Review CID Merge/Unmerge (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/cid-merge/:request_id/approve", h.ApproveMerge).Name("Approve CID Merge").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/cid-merge/:request_id/approve", h.ApproveMerge).Name("Approve CID Merge (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/cid-merge/:request_id/approve", h.ApproveMerge).Name("Approve CID Merge (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/cid-merge/:request_id/approve", h.ApproveMerge).Name("Approve CID Merge (CG)").UserId("approved_by"),
	}
}

// validCidDocTypes are the document types accepted for a customer merge request.
var validCidDocTypes = map[string]bool{
	"MERGING_FORM":               true,
	"POLICY_BOND":                true,
	"AADHAAR_CARD":               true,
	"PAN_CARD":                   true,
	"IDENTITY_PROOF":             true,
	"ADDRESS_PROOF":              true,
	"CID_MERGE_APPLICATION_FORM": true,
	"OTHER":                      true,
}

// ─── FR-CIDM-001: Initiate ───────────────────────────────────────────────────

// InitiateCidMerge creates a MERGE_CUSTOMER_ID request and starts the merge workflow.
func (h *CIDMergeHandler) InitiateCidMerge(
	sctx *serverRoute.Context,
	req InitiateCidMergeRequest,
) (*resp.MergeRequestResponse, error) {
	if req.PrimaryCustomerID == 0 && req.CustomerID > 0 {
		req.PrimaryCustomerID = req.CustomerID
	}

	if len(req.Items) == 0 && req.ItemsRaw != "" {
		if err := json.Unmarshal([]byte(req.ItemsRaw), &req.Items); err != nil {
			log.Error(sctx.Ctx, "InitiateCidMerge: failed to parse items JSON from form-data: %v", err)
			return nil, &apierrors.AppError{Code: 400, Message: fmt.Sprintf("invalid items JSON in form-data: %v", err)}
		}
	}

	authMethod := req.AuthMethod
	if authMethod == "" {
		_, authMethod = cidChannelToEngine(req.Channel)
	}

	if authMethod == "AADHAAR" {
		if _, err := h.custRepo.FetchReferenceKey(sctx.Ctx, req.PrimaryCustomerID); err != nil {
			if errors.Is(err, repo.ErrEKYCNotDone) {
				log.Error(sctx.Ctx, "InitiateCidMerge: eKYC not done for customer %d — Aadhaar request not allowed", req.PrimaryCustomerID)
				return nil, &apierrors.AppError{Code: 422, Message: "eKYC not done: customer not allowed to process the modification request through Aadhaar"}
			}
			log.Error(sctx.Ctx, "InitiateCidMerge: failed to fetch reference_key for customer %d: %v", req.PrimaryCustomerID, err)
			return nil, err
		}
		_, email, err := h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.PrimaryCustomerID)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateCidMerge: failed to fetch contact for customer %d: %v", req.PrimaryCustomerID, err)
			return nil, err
		}
		if strings.TrimSpace(email) == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "Email address is not available. Please update the email address and try again, or proceed through CPC."}
		}
	}

	// Office is mandatory for the MANUAL journey; optional for the eKYC (AADHAAR)
	// self-service journey. When supplied it must be 8 digits.
	if authMethod == "MANUAL" && (req.OfficeID == nil || *req.OfficeID == 0) {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for manual customer merge"}
	}
	if req.OfficeID != nil && *req.OfficeID != 0 && len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}

	// BR-CIDM-005 / FR-CIDM-001: the operator must explicitly confirm the primary's
	// attributes will override the secondaries before a merge can be raised.
	if !req.AttributeOverrideConfirmed {
		return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-005: attribute_override_confirmed must be true to initiate a merge"}
	}

	// BR-CIDM-017 / FR-CIDM-010: portal self-service merges may only be raised by
	// the authenticated owner of the primary CID.
	authCustomerID, hasAuth := cidAuthCustomerID(sctx)
	if req.Channel == "PORTAL" && hasAuth && authCustomerID != req.PrimaryCustomerID {
		return nil, &apierrors.AppError{Code: 403, Message: "ERR-CIDM-017: portal customers may only merge their own CIDs"}
	}

	// BR-CIDM-001: primary CID must exist and be an insured customer.
	info, err := h.mergeRepo.GetCustomerMergeInfo(sctx.Ctx, req.PrimaryCustomerID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("primary customer %d not found", req.PrimaryCustomerID)}
		}
		log.Error(sctx.Ctx, "InitiateCidMerge: load customer %d: %v", req.PrimaryCustomerID, err)
		return nil, err
	}
	// if !info.IsInsured {
	// 	return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-001: Primary CID must be an insured customer"}
	// }
	if info.Status == "MERGED" {
		return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-002: Primary CID is already merged into another customer"}
	}

	// Duplicate in-flight merge guard.
	isDup, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, req.PrimaryCustomerID, "MERGE_CUSTOMER_ID")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateCidMerge: duplicate check failed: %v", err)
		return nil, err
	}
	if isDup {
		return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending merge request exists: %s. Complete or withdraw it first", existingTicket)}
	}

	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "MERGE_CUSTOMER_ID")
	if err != nil {
		log.Error(sctx.Ctx, "InitiateCidMerge: ticket generation failed: %v", err)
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
		RequestType:  "MERGE_CUSTOMER_ID",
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
			log.Error(sctx.Ctx, "InitiateCidMerge: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
			return nil, officeLookupAppError(err)
		}
		sr.HOOfficeID = &hoID
	}

	detail := &domain.CIDMergeDetail{
		DetailID:                   uuid.New().String(),
		RequestID:                  requestID,
		PrimaryCustomerID:          req.PrimaryCustomerID,
		PrimaryPolicyNumber:        req.PrimaryPolicyNumber,
		ProductType:                req.ProductType,
		JointLifeInsured:           req.JointLifeInsured,
		AttributeOverrideConfirmed: req.AttributeOverrideConfirmed,
		CreatedBy:                  &initiatedByStr,
	}

	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     requestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","channel":"%s","auth_method":"%s"}`, ticketNumber, req.Channel, authMethod),
		PerformedByID: initiatedByStr,
		Notes:         strPtr("CID merge request initiated"),
	}

	var items []domain.CIDMergeItem
	if len(req.Items) > 0 {
		for _, reqItem := range req.Items {
			secID := reqItem.SecondaryCustomerID
			v, vErr := h.mergeRepo.ValidateMergeSecondary(sctx.Ctx, req.PrimaryCustomerID, secID)
			if vErr != nil {
				log.Error(sctx.Ctx, "InitiateCidMerge: validate %d: %v", secID, vErr)
				return nil, vErr
			}
			if !v.OK {
				return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("%s: secondary %d cannot be merged: %s", v.Code, secID, v.Reason)}
			}
			items = append(items, domain.CIDMergeItem{
				ItemID:              uuid.New().String(),
				RequestID:           requestID,
				SecondaryCustomerID: secID,
				MatchedCriteria:     reqItem.MatchedCriteria,
				MatchScore:          reqItem.MatchScore,
				CreatedBy:           &initiatedByStr,
			})
		}

		if authMethod == "AADHAAR" {
			secondaryIDs := make([]int64, 0, len(items))
			for _, it := range items {
				secondaryIDs = append(secondaryIDs, it.SecondaryCustomerID)
			}
			if pc, pcErr := h.mergeRepo.EvaluatePortalMergeControls(sctx.Ctx, req.PrimaryCustomerID, authCustomerID, secondaryIDs); pcErr == nil {
				detail.AutoApproved = pc.AutoApprove
			}
		}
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
		docType := req.DocumentType
		if docType == "" {
			docType = "MERGING_FORM"
		}
		if !validCidDocTypes[docType] {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q for customer merge", docType)}
		}
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = initiatedByStr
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
				DocumentType:       docType,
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

	docIDs, err := h.mergeRepo.CreateMergeRequestWithDocs(sctx.Ctx, &sr, detail, items, audit, createdDocs)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateCidMerge: create request failed: %v", err)
		return nil, err
	}

	// Upload docs to ECMS after the local DB transaction succeeds.
	if len(createdDocs) > 0 && len(docIDs) > 0 {
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = initiatedByStr
		}
		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, docIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiateCidMerge: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateCidMerge: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}

	wfInput := workflows.CIDWorkflowInput{
		RequestID:      requestID,
		TicketNumber:   ticketNumber,
		CustomerID:     req.PrimaryCustomerID,
		AuthMethod:     authMethod,
		Channel:        req.Channel,
		OfficeID:       int64Deref(req.OfficeID),
		InitiatedBy:    initiatedByStr,
		SLADays:        slaDays,
		AuthCustomerID: authCustomerID,
	}
	wfInput.MissingDocReminderDays = h.cfg.GetInt(constants.MissingDocsConfigReminderDays)
	wfInput.MissingDocExpiryDays = h.cfg.GetInt(constants.MissingDocsConfigExpiryDays)

	workflowID := fmt.Sprintf("cid-merge-%s-%s", authMethod, requestID)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}

	otpSent := false
	if authMethod == "AADHAAR" {
		if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.AadhaarMergeWorkflow, wfInput); err != nil {
			log.Error(sctx.Ctx, "InitiateCidMerge: start AadhaarMergeWorkflow failed: %v", err)
			return nil, err
		}
		// Only report the OTP as sent once the workflow confirms the gateway issued it.
		sent, err := awaitAadhaarOTP(sctx.Ctx, h.tc, "InitiateCidMerge", workflowID)
		if err != nil {
			return nil, err
		}
		otpSent = sent
	} else {
		dl := time.Now().AddDate(0, 0, slaDays)
		if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, requestID, dl); err != nil {
			log.Error(sctx.Ctx, "InitiateCidMerge: set SLA deadline failed: %v", err)
			return nil, err
		}
		if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.ManualMergeWorkflow, wfInput); err != nil {
			log.Error(sctx.Ctx, "InitiateCidMerge: start ManualMergeWorkflow failed: %v", err)
			return nil, err
		}
	}

	now := time.Now()
	res := resp.NewMergeRequestResponse(port.CreateSuccess, requestID, ticketNumber, "CREATED", detail, items, &now, nil)
	if authMethod == "AADHAAR" {
		if otpSent {
			res.Data.Message = "otp has been sent to your aadhar linked mobile number"
		} else {
			res.Data.Message = otpPendingMessage
		}
	} else if req.Channel == workflows.ChannelCP {
		res.Data.Message = "Customer merge request created. Awaiting QC review."
	} else {
		res.Data.Message = "Customer merge request created. Awaiting data entry."
	}
	return res, nil
}

// ─── FR-CIDM-002: Candidates ─────────────────────────────────────────────────

// SearchMergeCandidates returns scored secondary-CID candidates (BR-CIDM-015).
func (h *CIDMergeHandler) SearchMergeCandidates(
	sctx *serverRoute.Context,
	req SearchMergeCandidatesRequest,
) (*resp.CandidateListResponse, error) {
	query := strDeref(req.Query)
	by := strDeref(req.By)

	candidates, err := h.mergeRepo.SearchMergeCandidates(sctx.Ctx, req.PrimaryCustomerID, query, by)
	if err != nil {
		if errors.Is(err, repo.ErrPrimaryNoIdentity) {
			log.Error(sctx.Ctx, "SearchMergeCandidates: primary %d has no valid Aadhaar/PAN: %v", req.PrimaryCustomerID, err)
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("ERR-CIDM-021: Primary CID %d has no valid Aadhaar or PAN on record, so merge candidates cannot be searched. Search by the secondary CID directly (by=CID), or update the customer's Aadhaar/PAN first", req.PrimaryCustomerID)}
		}
		log.Error(sctx.Ctx, "SearchMergeCandidates: failed for primary %d: %v", req.PrimaryCustomerID, err)
		return nil, err
	}

	primaryPolicies, err := h.mergeRepo.GetActivePolicies(sctx.Ctx, req.PrimaryCustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "SearchMergeCandidates: failed to get active policies for primary %d: %v", req.PrimaryCustomerID, err)
		// Non-fatal, just log and continue
	}

	return resp.NewCandidateListResponse(candidates, primaryPolicies), nil
}

// ─── Data Entry ────────────────────────────────────────────────────────────────

// DataEntryMerge performs the operator data-entry step for a manual merge.
// The request must be in CREATED or DATA_ENTRY_IN_PROGRESS state.
func (h *CIDMergeHandler) DataEntryMerge(
	sctx *serverRoute.Context,
	req MergeDataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "DataEntryMerge: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryMerge: failed to fetch request %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryMerge: invalid status %s for request %s", sr.Status, req.RequestID)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; data entry requires CREATED or DATA_ENTRY_IN_PROGRESS", req.RequestID, sr.Status)}
	}

	hoOfficeID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "DataEntryMerge: failed to resolve ho_office_id for office %d: %v", req.OfficeID, err)
		return nil, officeLookupAppError(err)
	}

	docType := req.DocumentType
	if docType == "" {
		docType = "MERGING_FORM"
	}
	if !validCidDocTypes[docType] {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q for customer merge", docType)}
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
		Notes:         strPtr("Documents uploaded during data entry"),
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
		log.Error(sctx.Ctx, "DataEntryMerge: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, err
	}

	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(
		sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy,
	); err != nil {
		log.Error(sctx.Ctx, "DataEntryMerge: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryMerge: files uploaded to ECMS with ref %s", ecmsRef)
	}

	// Optional operator edits (data-entry corrections to merge detail).
	if req.NewPrimaryPolicyNumber != nil || req.NewProductType != nil || req.NewJointLifeInsured != nil || req.NewAttributeOverrideConfirmed != nil {
		if err := h.mergeRepo.UpdateMergeDetail(
			sctx.Ctx,
			req.RequestID,
			req.NewPrimaryPolicyNumber,
			req.NewProductType,
			req.NewJointLifeInsured,
			req.NewAttributeOverrideConfirmed,
			req.UploadedBy,
		); err != nil {
			log.Error(sctx.Ctx, "DataEntryMerge: failed to update merge detail for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	// Optional operator edits to merge items (secondary CIDs).
	if len(req.NewItems) == 0 && req.NewItemsRaw != "" {
		if err := json.Unmarshal([]byte(req.NewItemsRaw), &req.NewItems); err != nil {
			log.Error(sctx.Ctx, "DataEntryMerge: failed to parse new_items JSON from form-data: %v", err)
			return nil, &apierrors.AppError{Code: 400, Message: fmt.Sprintf("invalid new_items JSON in form-data: %v", err)}
		}
	}

	if len(req.NewItems) > 0 {
		items := make([]domain.CIDMergeItem, 0, len(req.NewItems))
		for _, it := range req.NewItems {
			v, vErr := h.mergeRepo.ValidateMergeSecondary(sctx.Ctx, sr.CustomerID, it.SecondaryCustomerID)
			if vErr != nil {
				log.Error(sctx.Ctx, "DataEntryMerge: validate secondary %d: %v", it.SecondaryCustomerID, vErr)
				return nil, vErr
			}
			if !v.OK {
				return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("%s: secondary %d cannot be merged: %s", v.Code, it.SecondaryCustomerID, v.Reason)}
			}
			items = append(items, domain.CIDMergeItem{
				ItemID:              uuid.New().String(),
				RequestID:           req.RequestID,
				SecondaryCustomerID: it.SecondaryCustomerID,
				MatchedCriteria:     it.MatchedCriteria,
				MatchScore:          it.MatchScore,
				CreatedBy:           strPtr(req.UploadedBy),
			})
		}
		if err := h.mergeRepo.ReplaceMergeItems(sctx.Ctx, req.RequestID, items); err != nil {
			log.Error(sctx.Ctx, "DataEntryMerge: failed to replace merge items for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryMerge: failed to persist office/ho_office for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryMerge: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryMerge: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryMerge: request %s → PENDING_QC (office=%d ho_office=%d), workflow %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── FR-CIDM-001: Add item ───────────────────────────────────────────────────

// AddMergeItem adds a secondary CID to a draft merge request.
func (h *CIDMergeHandler) AddMergeItem(
	sctx *serverRoute.Context,
	req AddMergeItemRequest,
) (*resp.MergeRequestResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}
	// Items are added during the data-entry stage. The manual workflow moves the
	// request to DATA_ENTRY_IN_PROGRESS almost immediately after initiate, so both
	// CREATED and DATA_ENTRY_IN_PROGRESS are valid windows for the maker to add CIDs.
	if sr.Status != "CREATED" && sr.Status != "DATA_ENTRY_IN_PROGRESS" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is in status %s; items can only be added during data entry (CREATED or DATA_ENTRY_IN_PROGRESS)", req.RequestID, sr.Status)}
	}
	// if sr.Channel == "Portal" {
	// 	count, cErr := h.mergeRepo.MergeItemCount(sctx.Ctx, req.RequestID)
	// 	if cErr != nil {
	// 		log.Error(sctx.Ctx, "AddMergeItem: count items for %s: %v", req.RequestID, cErr)
	// 		return nil, cErr
	// 	}
	// 	if count+len(req.Items) > 3 {
	// 		return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-019: a portal merge request may include at most 3 CIDs"}
	// 	}
	// }

	createdBy := strconv.FormatInt(sr.InitiatedBy, 10)

	for _, reqItem := range req.Items {
		if reqItem.SecondaryCustomerID == sr.CustomerID {
			return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-003: secondary CID cannot be the same as the primary CID"}
		}

		// BR-CIDM-002/003, FR-CIDM-004: validate the secondary CID is mergeable before
		// it is added to the draft request.
		v, vErr := h.mergeRepo.ValidateMergeSecondary(sctx.Ctx, sr.CustomerID, reqItem.SecondaryCustomerID)
		if vErr != nil {
			log.Error(sctx.Ctx, "AddMergeItem: validate secondary %d: %v", reqItem.SecondaryCustomerID, vErr)
			return nil, vErr
		}
		if !v.OK {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("%s: %s", v.Code, v.Reason)}
		}

		item := &domain.CIDMergeItem{
			ItemID:              uuid.New().String(),
			RequestID:           req.RequestID,
			SecondaryCustomerID: reqItem.SecondaryCustomerID,
			MatchedCriteria:     reqItem.MatchedCriteria,
			MatchScore:          reqItem.MatchScore,
			CreatedBy:           &createdBy,
		}
		if err := h.mergeRepo.AddMergeItem(sctx.Ctx, item); err != nil {
			log.Error(sctx.Ctx, "AddMergeItem: failed for %s: %v", req.RequestID, err)
			return nil, err
		}
	}

	return h.buildMergeResponse(sctx, port.UpdateSuccess, sr.RequestID, sr.TicketNumber, sr.Status)
}

// ─── FR-CIDM-001: Remove item ────────────────────────────────────────────────

// RemoveMergeItem removes a secondary CID from a draft merge request.
func (h *CIDMergeHandler) RemoveMergeItem(
	sctx *serverRoute.Context,
	req RemoveMergeItemRequest,
) (*resp.DeleteItemResponse, error) {
	rows, err := h.mergeRepo.RemoveMergeItem(sctx.Ctx, req.RequestID, req.ItemID)
	if err != nil {
		log.Error(sctx.Ctx, "RemoveMergeItem: failed for %s/%s: %v", req.RequestID, req.ItemID, err)
		return nil, err
	}
	if rows == 0 {
		return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("merge item %s not found on request %s", req.ItemID, req.RequestID)}
	}
	return resp.NewDeleteItemResponse(req.RequestID, req.ItemID), nil
}

// ─── FR-CIDM-001: Verify OTP (portal channel with 2FA) ──────────────────────

// VerifyMergeOTP signals the running Aadhaar merge workflow with the submitted OTP
// (handles sequential 2FA: first tries Email OTP confirm_change, falls back to Aadhaar OTP submit_otp).
func (h *CIDMergeHandler) VerifyMergeOTP(
	sctx *serverRoute.Context,
	req CidVerifyOTPRequest,
) (*resp.MergeRequestResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil || wfID == "" {
		wfID = fmt.Sprintf("cid-merge-AADHAAR-%s", req.RequestID)
	}

	// First try Factor 2 (Email OTP: confirm_change)
	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   wfID,
		RunID:        wfRunID,
		UpdateName:   workflows.UpdateConfirmChange,
		Args:         []any{workflows.ConfirmChangePayload{TwoFactorOTP: req.OTP, UpdatedBy: resolveUpdatedBy(sr.Channel, req.UpdatedBy, sr.CustomerID)}},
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
			UpdatedBy:      resolveUpdatedBy(sr.Channel, req.UpdatedBy, sr.CustomerID),
		}
		updateHandle, err = h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
			WorkflowID:   wfID,
			RunID:        wfRunID,
			UpdateName:   workflows.UpdateSubmitOTP,
			Args:         []any{otpPayload},
			WaitForStage: client.WorkflowUpdateStageCompleted,
		})
		if err != nil {
			log.Error(sctx.Ctx, "VerifyMergeOTP: submit Aadhaar OTP update to %s: %v", wfID, err)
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
		return h.buildMergeResponse(sctx, statusMsg, sr.RequestID, sr.TicketNumber, "IN_PROGRESS")
	}

	if err != nil {
		log.Error(sctx.Ctx, "VerifyMergeOTP: OTP verification failed in workflow %s: %v", wfID, err)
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
		return h.buildMergeResponse(sctx, statusMsg, sr.RequestID, sr.TicketNumber, "IN_PROGRESS")
	}

	detail, _ := h.mergeRepo.GetMergeDetail(sctx.Ctx, sr.RequestID)
	reqStatus := "COMPLETED"
	message := "Two-factor authentication complete. Customer merge is being applied."
	if detail != nil && !detail.AutoApproved {
		reqStatus = "PENDING_APPROVAL"
		message = "Two-factor authentication complete. Request forwarded to CPC Supervisor for approval."
	}

	statusMsg := port.StatusCodeAndMessage{
		StatusCode: 200,
		Success:    true,
		Message:    message,
	}
	return h.buildMergeResponse(sctx, statusMsg, sr.RequestID, sr.TicketNumber, reqStatus)
}

// ─── FR-CIDM-002: Submit ─────────────────────────────────────────────────────

// SubmitMerge enforces the submission pre-conditions (FR-CIDM-002, BR-CIDM-004/011)
// and, for the manual (maker-checker) channels, signals the running workflow that
// documents have been submitted so it advances from CREATED into the DE/QC stage.
func (h *CIDMergeHandler) SubmitMerge(
	sctx *serverRoute.Context,
	req SubmitMergeRequest,
) (*resp.MergeRequestResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}

	detail, err := h.mergeRepo.GetMergeDetail(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "SubmitMerge: load detail for %s: %v", req.RequestID, err)
		return nil, err
	}

	// FR-CIDM-002/BR-CIDM-005: at least one secondary CID and a confirmed attribute
	// override are required before the request can be submitted.
	items, err := h.mergeRepo.ListMergeItems(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "SubmitMerge: list items for %s: %v", req.RequestID, err)
		return nil, err
	}
	if len(items) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-004: at least one secondary CID must be added before submission"}
	}
	if !detail.AttributeOverrideConfirmed {
		return nil, &apierrors.AppError{Code: 422, Message: "ERR-CIDM-005: attribute_override_confirmed must be true before submission"}
	}

	// Re-validate every secondary CID at submission time.
	for _, it := range items {
		v, vErr := h.mergeRepo.ValidateMergeSecondary(sctx.Ctx, sr.CustomerID, it.SecondaryCustomerID)
		if vErr != nil {
			log.Error(sctx.Ctx, "SubmitMerge: validate %d: %v", it.SecondaryCustomerID, vErr)
			return nil, vErr
		}
		if !v.OK {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("%s: secondary %d cannot be merged: %s", v.Code, it.SecondaryCustomerID, v.Reason)}
		}
	}

	// For the manual maker-checker channels, advance the workflow into the DE/QC
	// stage by signalling documents_submitted. The Aadhaar (portal) channel is
	// self-driven via verify-otp and needs no submit signal.
	statusToReturn := sr.Status
	if sr.AuthMethod != "AADHAAR" {
		wfID, wfRunID, wErr := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
		if wErr != nil {
			log.Error(sctx.Ctx, "SubmitMerge: get workflow state for %s: %v", req.RequestID, wErr)
			return nil, wErr
		}
		submittedBy := req.SubmittedBy
		if submittedBy == 0 {
			submittedBy = sr.InitiatedBy
		}

		var documentIDs []string
		if len(req.File) > 0 {
			var mimeType string
			var createdDocs []*domain.DocumentUpload

			for i, file := range req.File {
				docType := "MERGING_FORM"
				if i < len(req.DocumentType) && req.DocumentType[i] != "" {
					docType = req.DocumentType[i]
				}

				mimeType, err = ValidateUploadDocument(sctx, file)
				if err != nil {
					log.Error(sctx.Ctx, "SubmitMerge: validate document %s failed: %v", file.Filename, err)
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
					log.Error(sctx.Ctx, "SubmitMerge: failed to save document metadata for %s: %v", req.RequestID, err)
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
				log.Error(sctx.Ctx, "SubmitMerge: failed to upload documents to ECMS: %v", err)
				return nil, ecmsAppError(err)
			}
			log.Info(sctx.Ctx, "SubmitMerge: files uploaded to ECMS with ref %s", ecmsRef)
		}

		payload := activities.DocumentsSubmittedPayload{
			RequestID:         req.RequestID,
			UploadedDocuments: documentIDs,
			SubmittedBy:       strconv.FormatInt(submittedBy, 10),
		}
		if sErr := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDocumentsSubmitted, payload); sErr != nil {
			log.Error(sctx.Ctx, "SubmitMerge: signal documents_submitted to %s: %v", wfID, sErr)
			return nil, sErr
		}
		statusToReturn = "PENDING_QC"
	}

	return h.buildMergeResponse(sctx, port.UpdateSuccess, sr.RequestID, sr.TicketNumber, statusToReturn)
}

// ─── FR-CIDM-007: Intermediate QC review (merge + unmerge) ───────────────────

// QCReviewCid records the intermediate quality-check decision for a CID merge or
// unmerge request and signals the running workflow with the qc_decision signal.
//
// It deliberately handles BOTH MERGE_CUSTOMER_ID and UNMERGE_CUSTOMER_ID so manual
// CID workflows cannot stall at PENDING_QC: both journeys share the same workflow
// state storage and the same SignalQCDecision mechanic.
//
// FORWARD   → request advances to PENDING_APPROVAL.
// SEND_BACK → request returns to DATA_ENTRY_IN_PROGRESS (missing_documents is required).
// FR-CIDM-002/003/007/013, BR-CIDM-004/011.
func (h *CIDMergeHandler) QCReviewCid(
	sctx *serverRoute.Context,
	req QCReviewCidRequest,
) (*resp.QCReviewResponse, error) {
	if req.Decision == "SEND_BACK" && len(req.MissingDocuments) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		return nil, err
	}
	if sr.RequestType != "MERGE_CUSTOMER_ID" && sr.RequestType != "UNMERGE_CUSTOMER_ID" {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("request %s is not a CID merge/unmerge request", req.RequestID)}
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
		log.Error(sctx.Ctx, "QCReviewCid: get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewCid: signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "PENDING_APPROVAL"
	if req.Decision == "SEND_BACK" {
		newStatus = "PENDING_DOCUMENTS" // missing-documents send-back (migration 053)
	}

	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)

	switch sr.RequestType {
	case "MERGE_CUSTOMER_ID":
		detail, err := h.mergeRepo.GetMergeDetail(sctx.Ctx, req.RequestID)
		if err == nil {
			items, _ := h.mergeRepo.ListMergeItems(sctx.Ctx, req.RequestID)
			itemSummaries := make([]resp.MergeItemSummary, len(items))
			for i, item := range items {
				itemSummaries[i] = resp.MergeItemSummary{
					SecondaryCustomerID: item.SecondaryCustomerID,
					MatchedCriteria:     item.MatchedCriteria,
					MatchScore:          item.MatchScore,
				}
			}
			r.Data.MergeDetail = &resp.MergeDetailSummary{
				PrimaryCustomerID:          detail.PrimaryCustomerID,
				PrimaryPolicyNumber:        detail.PrimaryPolicyNumber,
				AttributeOverrideConfirmed: detail.AttributeOverrideConfirmed,
				AutoApproved:               detail.AutoApproved,
				Items:                      itemSummaries,
			}
		}
	case "UNMERGE_CUSTOMER_ID":
		detail, err := h.mergeRepo.GetUnmergeDetail(sctx.Ctx, req.RequestID)
		if err == nil {
			itemSummaries := make([]resp.UnmergeItemSummary, len(detail.MergedItems))
			for i, item := range detail.MergedItems {
				itemSummaries[i] = resp.UnmergeItemSummary{
					OriginalMergeRequestID: item.OriginalMergeRequestID,
					SecondaryCID:           item.SecondaryCID,
				}
			}
			r.Data.UnmergeDetail = &resp.UnmergeDetailSummary{
				PrimaryCustomerID:      detail.PrimaryCustomerID,
				PrimaryPolicyNumber:    detail.PrimaryPolicyNumber,
				OriginalMergeRequestID: detail.OriginalMergeRequestID,
				ReasonCode:             detail.ReasonCode,
				MergedItems:            itemSummaries,
			}
		}
	}

	return r, nil
}

// ─── FR-CIDM-003: Approve ────────────────────────────────────────────────────

// ApproveMerge signals the running manual merge workflow with the approver decision.
func (h *CIDMergeHandler) ApproveMerge(
	sctx *serverRoute.Context,
	req CidDecisionRequest,
) (*resp.MergeRequestResponse, error) {
	// REDIRECT is the approver's send-back for missing documents (migration 053).
	if req.Decision == "REDIRECT" {
		req.Decision = "SEND_BACK"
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
		log.Error(sctx.Ctx, "ApproveMerge: get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "ApproveMerge: signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "COMPLETED"
	switch req.Decision {
	case "REJECT":
		newStatus = "REJECTED"
	case "SEND_BACK":
		newStatus = "PENDING_DOCUMENTS"
	}
	return h.buildMergeResponse(sctx, port.UpdateSuccess, sr.RequestID, sr.TicketNumber, newStatus)
}

// ─── helpers ─────────────────────────────────────────────────────────────────

// buildMergeResponse loads the merge detail + items and builds the response.
func (h *CIDMergeHandler) buildMergeResponse(
	sctx *serverRoute.Context,
	status port.StatusCodeAndMessage,
	requestID, ticketNumber, reqStatus string,
) (*resp.MergeRequestResponse, error) {
	detail, err := h.mergeRepo.GetMergeDetail(sctx.Ctx, requestID)
	if err != nil {
		log.Error(sctx.Ctx, "buildMergeResponse: get detail for %s: %v", requestID, err)
		return nil, err
	}
	items, err := h.mergeRepo.ListMergeItems(sctx.Ctx, requestID)
	if err != nil {
		log.Error(sctx.Ctx, "buildMergeResponse: list items for %s: %v", requestID, err)
		return nil, err
	}
	docs, _, err := h.docRepo.ListByRequestID(sctx.Ctx, requestID, 0, 100)
	if err != nil {
		log.Error(sctx.Ctx, "buildMergeResponse: list documents for %s: %v", requestID, err)
		// We shouldn't fail the whole response if docs fail, just log it.
		docs = nil
	}
	return resp.NewMergeRequestResponse(status, requestID, ticketNumber, reqStatus, detail, items, nil, docs), nil
}

// cidChannelToEngine maps an API channel to the engine channel_enum + auth method.
func cidChannelToEngine(apiChannel string) (engineChannel, authMethod string) {
	switch apiChannel {
	case "PORTAL", "CP", "Portal":
		return "CP", "AADHAAR"
	case "WEBSITE", "AA":
		return apiChannel, "AADHAAR"
	case "PROPOSAL", "AP", "AgentPortal":
		return "AP", "MANUAL"
	case "SERVICE_REQUEST", "IMSCPC", "PostOffice":
		return "IMSCPC", "MANUAL"
	case "IMS", "DAK_SEWA":
		return apiChannel, "MANUAL"
	default:
		return apiChannel, "MANUAL"
	}
}
