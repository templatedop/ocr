// Package handler — Form 121 / UIN journey (migrations 035, 037).
//
// Flow: CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL →
// COMPLETED (QC SEND_BACK → DATA_ENTRY_IN_PROGRESS → re-submit → PENDING_QC),
// reusing the same signal set as bank-detail / address / name change.
//
// This service is the UIN system of record (see
// docs/Form121_UIN_Customer_Portal_Implementation.md). The UIN is issued
// asynchronously inside the workflow when the approver signals APPROVE — see
// ApproveForm121 and Form121DeclarationWorkflow.
//
// UNIQUENESS. Two rules, both backed by the schema:
//
//	037 — one UIN per DECLARATION (uq_uin_registry_request). The 035 indexes
//	      (one per customer_id per tax year, one per pan_number per tax year)
//	      were dropped because the notified form permits several Form 121s
//	      in a tax year (Part A fields 11, 11(a), 11(b)).
//
//	051 — one active UIN per (PAN, tax year, TAN). A declarant may file one
//	      Form 121 per deductor TAN per tax year; the same PAN against the
//	      same TAN twice is a duplicate. Enforced here at initiation by
//	      GetExistingByPANTaxYearAndTAN -> 409 (rejected, withdrawn, failed
//	      and expired declarations do not count, so a declarant can always
//	      correct and refile), and at issuance by IssueUIN's locking
//	      pre-check + uq_uin_registry_pan_taxyear_tan.
//
// Also blocking at initiation: a PAN whose existing UIN belongs to a DIFFERENT
// customer_id — a duplicate-CID signal. See detectDuplicateCID and IssueUIN.
//
// ACCEPTANCE: Notes 9 and 11 are applied in checkAcceptance, immediately
// before the APPROVE signal — the last point at which the declaration can
// still be refused, since an issued UIN cannot be withdrawn.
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
	apiclient "customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/utils"
	"customer-service/workflows"
)

// Form121Handler handles HTTP endpoints for the Form 121 / UIN journey.
type Form121Handler struct {
	*serverHandler.Base

	srRepo         *repo.ServiceRequestRepository
	form121Repo    *repo.Form121Repository
	docRepo        *repo.DocumentUploadRepository
	custRepo       *repo.CustomerRepository
	agentClient    *apiclient.AgentClient
	payrollClient  *apiclient.PayrollClient
	taxationClient *apiclient.TaxationClient
	tc             client.Client
	cfg            *config.Config
}

// NewForm121Handler constructs the handler and wires dependencies via Uber FX.
func NewForm121Handler(
	srRepo *repo.ServiceRequestRepository,
	form121Repo *repo.Form121Repository,
	docRepo *repo.DocumentUploadRepository,
	custRepo *repo.CustomerRepository,
	agentClient *apiclient.AgentClient,
	payrollClient *apiclient.PayrollClient,
	taxationClient *apiclient.TaxationClient,
	tc client.Client,
	cfg *config.Config,
) *Form121Handler {
	base := serverHandler.New("Form121").
		SetPrefix("/v1").
		AddPrefix("")
	return &Form121Handler{
		Base:           base,
		srRepo:         srRepo,
		form121Repo:    form121Repo,
		docRepo:        docRepo,
		custRepo:       custRepo,
		agentClient:    agentClient,
		payrollClient:  payrollClient,
		taxationClient: taxationClient,
		tc:             tc,
		cfg:            cfg,
	}
}

// validForm121DocTypes are the document types accepted for a Form 121 request.
var validForm121DocTypes = map[string]bool{
	"FORM_121_DECLARATION": true,
	"PAN_CARD":             true,
}

// Routes registers all Form 121 / UIN HTTP routes.
func (h *Form121Handler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/form-121/initiate", h.InitiateForm121).Name("Initiate Form 121 Declaration").UserId("created_by").
			DependsOn(
				port.PayrollBankDetails(h.cfg),
				port.AgentVerification(h.cfg),
				port.TaxationDeductorDetails(h.cfg),
				port.MasterDataOfficeDetails(h.cfg),
				port.ECMSToken(h.cfg),
				port.ECMSDocumentUpload(h.cfg),
			),
		serverRoute.POST("/cp/nfs/form-121/initiate", h.InitiateForm121).Name("Initiate Form 121 Declaration (CP)").UserId("created_by").
			DependsOn(
				port.PayrollBankDetails(h.cfg),
				port.AgentVerification(h.cfg),
				port.TaxationDeductorDetails(h.cfg),
				port.MasterDataOfficeDetails(h.cfg),
				port.ECMSToken(h.cfg),
				port.ECMSDocumentUpload(h.cfg),
			),
		serverRoute.POST("/ap/nfs/form-121/initiate", h.InitiateForm121).Name("Initiate Form 121 Declaration (AP)").UserId("created_by").
			DependsOn(
				port.PayrollBankDetails(h.cfg),
				port.AgentVerification(h.cfg),
				port.TaxationDeductorDetails(h.cfg),
				port.MasterDataOfficeDetails(h.cfg),
				port.ECMSToken(h.cfg),
				port.ECMSDocumentUpload(h.cfg),
			),
		serverRoute.POST("/cg/nfs/form-121/initiate", h.InitiateForm121).Name("Initiate Form 121 Declaration (CG)").UserId("created_by").
			DependsOn(
				port.PayrollBankDetails(h.cfg),
				port.AgentVerification(h.cfg),
				port.TaxationDeductorDetails(h.cfg),
				port.MasterDataOfficeDetails(h.cfg),
				port.ECMSToken(h.cfg),
				port.ECMSDocumentUpload(h.cfg),
			),
		serverRoute.PUT("/nfs/form-121/:request_id/data-entry", h.DataEntryForm121).Name("Form 121 Data Entry").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cp/nfs/form-121/:request_id/data-entry", h.DataEntryForm121).Name("Form 121 Data Entry (CP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/ap/nfs/form-121/:request_id/data-entry", h.DataEntryForm121).Name("Form 121 Data Entry (AP)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.PUT("/cg/nfs/form-121/:request_id/data-entry", h.DataEntryForm121).Name("Form 121 Data Entry (CG)").UserId("updated_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/nfs/form-121/:request_id/qc-review", h.QCReviewForm121).Name("QC Review Form 121").UserId("reviewed_by"),
		serverRoute.POST("/cp/nfs/form-121/:request_id/qc-review", h.QCReviewForm121).Name("QC Review Form 121 (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/nfs/form-121/:request_id/qc-review", h.QCReviewForm121).Name("QC Review Form 121 (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/nfs/form-121/:request_id/qc-review", h.QCReviewForm121).Name("QC Review Form 121 (CG)").UserId("reviewed_by"),
		serverRoute.POST("/nfs/form-121/:request_id/approve", h.ApproveForm121).Name("Approve Form 121").UserId("approved_by"),
		serverRoute.POST("/cp/nfs/form-121/:request_id/approve", h.ApproveForm121).Name("Approve Form 121 (CP)").UserId("approved_by"),
		serverRoute.POST("/ap/nfs/form-121/:request_id/approve", h.ApproveForm121).Name("Approve Form 121 (AP)").UserId("approved_by"),
		serverRoute.POST("/cg/nfs/form-121/:request_id/approve", h.ApproveForm121).Name("Approve Form 121 (CG)").UserId("approved_by"),
		serverRoute.GET("/nfs/form-121/:request_id", h.GetForm121).Name("Get Form 121 Declaration"),
		serverRoute.GET("/cp/nfs/form-121/:request_id", h.GetForm121).Name("Get Form 121 Declaration (CP)"),
		serverRoute.GET("/ap/nfs/form-121/:request_id", h.GetForm121).Name("Get Form 121 Declaration (AP)"),
		serverRoute.GET("/cg/nfs/form-121/:request_id", h.GetForm121).Name("Get Form 121 Declaration (CG)"),

		// UIN read model.
		serverRoute.GET("/tds/uin/customer/:customer_id", h.GetCustomerUIN).Name("Get Customer UIN"),
		serverRoute.GET("/cp/tds/uin/customer/:customer_id", h.GetCustomerUIN).Name("Get Customer UIN (CP)"),
		serverRoute.GET("/ap/tds/uin/customer/:customer_id", h.GetCustomerUIN).Name("Get Customer UIN (AP)"),
		serverRoute.GET("/cg/tds/uin/customer/:customer_id", h.GetCustomerUIN).Name("Get Customer UIN (CG)"),
		serverRoute.GET("/tds/uin/agent/:agent_code", h.GetAgentUIN).Name("Get Agent UIN"),
		serverRoute.GET("/cp/tds/uin/agent/:agent_code", h.GetAgentUIN).Name("Get Agent UIN (CP)"),
		serverRoute.GET("/ap/tds/uin/agent/:agent_code", h.GetAgentUIN).Name("Get Agent UIN (AP)"),
		serverRoute.GET("/cg/tds/uin/agent/:agent_code", h.GetAgentUIN).Name("Get Agent UIN (CG)"),
		serverRoute.GET("/tds/uin/policy/:policy_number", h.GetPolicyUIN).Name("Get Policy UIN"),
		serverRoute.GET("/cp/tds/uin/policy/:policy_number", h.GetPolicyUIN).Name("Get Policy UIN (CP)"),
		serverRoute.GET("/ap/tds/uin/policy/:policy_number", h.GetPolicyUIN).Name("Get Policy UIN (AP)"),
		serverRoute.GET("/cg/tds/uin/policy/:policy_number", h.GetPolicyUIN).Name("Get Policy UIN (CG)"),
		serverRoute.GET("/tds/uin/check", h.CheckUINByPANAndOffice).Name("Check UIN by PAN and Office ID"),
		serverRoute.GET("/cp/tds/uin/check", h.CheckUINByPANAndOffice).Name("Check UIN by PAN and Office ID (CP)"),
		serverRoute.GET("/ap/tds/uin/check", h.CheckUINByPANAndOffice).Name("Check UIN by PAN and Office ID (AP)"),
		serverRoute.GET("/cg/tds/uin/check", h.CheckUINByPANAndOffice).Name("Check UIN by PAN and Office ID (CG)"),
	}
}

// allowedTANs reads tds.allowedtans as a comma-separated list of TANs (see
// configs/config.dev.yaml). A comma-separated string is used rather than a
// YAML list because the config wrapper's confirmed API surface in this repo
// is limited to GetString/GetInt/GetBool/GetDuration — there is no
// precedent for GetStringSlice, so this avoids depending on an unverified
// method.
func (h *Form121Handler) allowedTANs() []string {
	raw := h.cfg.GetString("tds.allowedtans")
	if raw == "" {
		return nil
	}
	return splitAndTrim(raw, ",")
}

// splitAndTrim splits s on sep and trims whitespace from each part, dropping
// empty entries.
func splitAndTrim(s, sep string) []string {
	raw := strings.Split(s, sep)
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ─── initiate ─────────────────────────────────────────────────────────────────

// InitiateForm121 creates a new Form 121 declaration request and starts the
// declaration workflow.
func (h *Form121Handler) InitiateForm121(
	sctx *serverRoute.Context,
	req InitiateForm121Request,
) (*resp.Form121InitiateResponse, error) {
	// Office is mandatory for this manual-only journey (matches bank-detail's
	// convention).
	if req.OfficeID == nil || *req.OfficeID == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id is required for Form 121 declaration"}
	}
	if len(strconv.FormatInt(*req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	// govalid does not generate checks for pointer fields, so the tag's gt=0
	// is enforced here.
	if req.DDOOfficeID != nil && *req.DDOOfficeID <= 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "ddo_office_id must be greater than 0"}
	}

	// §6.2: TAN is client-supplied, so it must be validated against the
	// allowlist before it can enter a UIN — reject with 400 before any
	// request or workflow is created.
	validatedTAN, err := domain.ValidateTAN(req.TAN)
	if err != nil {
		return nil, &apierrors.AppError{
			Code:    400,
			Message: fmt.Sprintf("invalid tan: %v", err),
		}
	}

	validatedPAN, err := domain.ValidatePAN(req.PANNumber)
	if err != nil {
		return nil, &apierrors.AppError{
			Code:    400,
			Message: fmt.Sprintf("invalid pan_number: %v", err),
		}
	}

	switch req.DeclarantType {
	case "POLICY_HOLDER":
		if req.CustomerID == nil || *req.CustomerID <= 0 {
			return nil, &apierrors.AppError{Code: 422, Message: "customer_id is required for POLICY_HOLDER"}
		}
		custID := *req.CustomerID

		// PAN is stored in customer_identity as SHA-256 hash.
		// Normalize the PAN first through ValidatePAN, then hash it.
		panHash := utils.HashValue(validatedPAN)

		customerIDs, err := h.custRepo.GetCustomerIDsByPAN(
			sctx.Ctx,
			panHash,
		)
		if err != nil {
			log.Error(
				sctx.Ctx,
				"InitiateForm121: failed to lookup customer IDs for PAN %s: %v",
				validatedPAN,
				err,
			)
			return nil, err
		}

		// No customer is associated with this PAN.
		if len(customerIDs) == 0 {
			return nil, &apierrors.AppError{
				Code: 422,
				Message: fmt.Sprintf(
					"no customer is associated with PAN %s",
					validatedPAN,
				),
			}
		}

		// A single PAN must not be associated with multiple customer IDs.
		// This indicates duplicate/inconsistent customer records.
		if len(customerIDs) > 1 {
			return nil, &apierrors.AppError{
				Code: 409,
				Message: fmt.Sprintf(
					"multiple customer IDs are associated with PAN %s; Form 121 cannot be initiated",
					validatedPAN,
				),
			}
		}

		// The PAN supplied in the request must belong to the customer
		// initiating this Form 121 request.
		if customerIDs[0] != custID {
			return nil, &apierrors.AppError{
				Code: 422,
				Message: fmt.Sprintf(
					"PAN %s is not associated with customer ID %d",
					validatedPAN,
					custID,
				),
			}
		}

		// Validate customer exists.
		if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, custID); err != nil {
			if err == pgx.ErrNoRows {
				return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", custID)}
			}
			log.Error(sctx.Ctx, "InitiateForm121: failed to fetch customer %d: %v", custID, err)
			return nil, err
		}

		// Early duplicate-CID check, so a known conflict is rejected immediately
		// instead of after the customer has been through data entry and QC.
		byPAN, err := h.form121Repo.GetActiveUINByPAN(sctx.Ctx, validatedPAN, req.TaxYear)
		if err != nil {
			log.Error(sctx.Ctx, "InitiateForm121: GetActiveUINByPAN failed for %s/%s: %v", validatedPAN, req.TaxYear, err)
			return nil, err
		}
		if conflict, msg := detectDuplicateCID(custID, validatedPAN, req.TaxYear, byPAN); conflict {
			return nil, &apierrors.AppError{Code: 409, Message: msg}
		}

		// VR-NFS-015-style guard: one active FORM_121_DECLARATION request per
		// customer at a time (mirrors every other NFS journey in this repo).
		isDuplicate, existingTicket, err := h.srRepo.CheckDuplicateRequest(sctx.Ctx, custID, "FORM_121_DECLARATION")
		if err != nil {
			log.Error(sctx.Ctx, "InitiateForm121: duplicate check failed: %v", err)
			return nil, err
		}
		if isDuplicate {
			return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("pending request exists: %s. Complete or withdraw it first", existingTicket)}
		}
	case "AGENT":
		if req.AgentCode == nil || *req.AgentCode == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "agent_code is required for AGENT"}
		}
		agentCode := strings.TrimSpace(*req.AgentCode)
		if h.agentClient != nil && h.agentClient.BaseURL != "" {
			valResp, err := h.agentClient.VerifyAgentPAN(sctx.Ctx, agentCode, validatedPAN)
			if err != nil {
				log.Error(
					sctx.Ctx,
					"InitiateForm121: agent PAN verification failed for agent %s, PAN %s: %v",
					agentCode,
					validatedPAN,
					err,
				)
				return nil, &apierrors.AppError{
					Code:    503,
					Message: "validation service is unavailable; please retry",
				}
			}
			if !valResp.IsMapped {
				msg := valResp.Message
				if msg == "" {
					msg = "PAN number does not match the given agent_code"
				}
				return nil, &apierrors.AppError{Code: 422, Message: msg}
			}
		}
	case "EMPLOYEE":
		if req.EmployeeID == nil || *req.EmployeeID <= 0 {
			return nil, &apierrors.AppError{Code: 422, Message: "employee_id is required for EMPLOYEE"}
		}
		// The declared PAN must be the PAN payroll holds for this employee.
		if err := h.verifyEmployeePAN(sctx, *req.EmployeeID, validatedPAN); err != nil {
			return nil, err
		}
	default:
		return nil, &apierrors.AppError{Code: 422, Message: "declarant_type must be POLICY_HOLDER, AGENT or EMPLOYEE"}
	}

	// 051 uniqueness: one Form 121 per PAN per tax year per deductor TAN.
	existingForm121, err := h.form121Repo.GetExistingByPANTaxYearAndTAN(
		sctx.Ctx,
		validatedPAN,
		req.TaxYear,
		validatedTAN,
	)
	if err != nil {
		log.Error(
			sctx.Ctx,
			"InitiateForm121: failed to check existing Form 121 for PAN %s/%s/TAN %s: %v",
			validatedPAN,
			req.TaxYear,
			validatedTAN,
			err,
		)
		return nil, err
	}

	if existingForm121 != nil {
		return nil, &apierrors.AppError{
			Code: 409,
			Message: fmt.Sprintf(
				"Form 121 declaration already exists for PAN %s for financial year %s against TAN %s (ticket %s)",
				validatedPAN,
				req.TaxYear,
				validatedTAN,
				existingForm121.RequestID,
			),
		}
	}

	// ToDomain enforces the cross-field rules from the Notes to Form 121
	// (address completeness, status/residency coherence, the 11(a)/11(b)
	// pairing, date ordering, and the field 14 group) — all client-input
	// errors, so they surface as 422.
	//
	// This runs BEFORE GenerateTicketNumber: the ticket sequence is a
	// monotonic counter with no rollback, so validating afterwards would burn
	// a ticket number on every rejected payload. Form 121 has enough
	// cross-field rules to make that a routine occurrence rather than an edge
	// case.
	sr, decl, err := req.ToDomain()
	if err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: err.Error()}
	}

	// Generate ticket number. Form 121 uses the same NFS-{TYPE}-{DATE}-{SEQ}
	// scheme; falls back to the generic ANC prefix since no dedicated 3-letter
	// code has been carved out in GenerateTicketNumber yet — functionally
	// fine, cosmetic only.
	ticketNumber, err := h.srRepo.GenerateTicketNumber(sctx.Ctx, "FORM_121_DECLARATION")
	log.Info(
		sctx.Ctx,
		"InitiateForm121: generated ticket number %s",
		ticketNumber,
	)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateForm121: ticket number generation failed: %v", err)
		return nil, err
	}

	var initiatorIDStr string
	var initiatorID int64
	var custID int64
	if req.CustomerID != nil {
		custID = *req.CustomerID
	}
	if req.CustomerID != nil && *req.CustomerID > 0 {
		initiatorID = *req.CustomerID
		initiatorIDStr = strconv.FormatInt(*req.CustomerID, 10)
	} else if req.DeclarantType == "EMPLOYEE" && req.EmployeeID != nil && *req.EmployeeID > 0 {
		initiatorID = *req.EmployeeID
		initiatorIDStr = strconv.FormatInt(*req.EmployeeID, 10)
	} else if req.AgentCode != nil && *req.AgentCode != "" {
		initiatorIDStr = *req.AgentCode
	}

	sr.TicketNumber = ticketNumber
	sr.RequestID = uuid.New().String()
	sr.CustomerID = custID
	sr.AgentCode = req.AgentCode
	sr.InitiatedBy = initiatorID
	createdBy := resolveCreatedBy(req.Channel, req.CreatedBy, initiatorIDStr) // channel=IMS → IMS user
	sr.CreatedBy = createdBy
	decl.RequestID = sr.RequestID
	// The declaration id must be allocated HERE, not left to the column
	// default: since 037 the Part A field 14 rows (form_121_prior_itr) carry
	// it as their foreign key, and they are queued in the same pgx.Batch as
	// the parent insert — a DB-generated default would not be readable in
	// time to populate them.
	decl.DeclarationID = uuid.New().String()
	decl.PANNumber = validatedPAN
	decl.TAN = validatedTAN
	decl.DDOOfficeID = req.DDOOfficeID
	decl.CreatedBy = createdBy

	// Resolve the servicing office's Head Office.
	hoID, err := fetchHOOfficeID(sctx.Ctx, h.cfg, *req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateForm121: failed to resolve ho_office_id for office %d: %v", *req.OfficeID, err)
		return nil, officeLookupAppError(err)
	}
	sr.HOOfficeID = &hoID

	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s","tax_year":"%s","channel":"%s"}`, ticketNumber, req.TaxYear, req.Channel),
		PerformedByID: createdBy,
		Notes:         strPtr("Form 121 declaration initiated"),
	}

	// Documents at request creation (indexing == request creation), same rule
	// as bank-detail: CP and AP require at least one document up front.
	if (req.Channel == workflows.ChannelCP || req.Channel == workflows.ChannelAP) && len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("at least one document file is required at creation for the %s channel", req.Channel)}
	}
	var createdDocs []domain.DocumentUpload
	if len(req.File) > 0 {
		if req.DocumentType == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "document_type is required when uploading files"}
		}
		if !validForm121DocTypes[req.DocumentType] {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q for Form 121", req.DocumentType)}
		}
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = initiatorIDStr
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

	docIDs, err := h.form121Repo.CreateForm121RequestWithDocs(sctx.Ctx, &sr, &decl, &audit, createdDocs)
	if err != nil {
		// The full driver error (SQLSTATE, constraint, detail) stays in the
		// log; TranslatePGError gives the caller a message that names the
		// field instead of n-api-errors' "Duplicate Record" / "Data
		// Exception". See handler/pg_error.go.
		log.Error(sctx.Ctx, "InitiateForm121: failed to create service request: %v", err)
		return nil, TranslatePGError(err)
	}

	if len(createdDocs) > 0 && len(docIDs) > 0 {
		uploadedBy := req.UploadedBy
		if uploadedBy == "" {
			uploadedBy = initiatorIDStr
		}
		if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, docIDs, req.File, uploadedBy); err != nil {
			log.Error(sctx.Ctx, "InitiateForm121: failed to upload documents to ECMS for %s: %v", sr.RequestID, err)
			return nil, ecmsAppError(err)
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "InitiateForm121: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	slaDays := h.cfg.GetInt("customer_core.sladeadlineregional")
	if slaDays == 0 {
		slaDays = 15
	}
	dl := time.Now().AddDate(0, 0, slaDays)
	if err := h.srRepo.UpdateSLADeadline(sctx.Ctx, sr.RequestID, dl); err != nil {
		log.Error(sctx.Ctx, "InitiateForm121: failed to set SLA deadline for %s: %v", sr.RequestID, err)
		return nil, err
	}
	deadline := dl.Format("2006-01-02")

	wfInput := workflows.Form121WorkflowInput{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   custID,
		TaxYear:      req.TaxYear,
		PANNumber:    validatedPAN,
		Channel:      req.Channel,
		OfficeID:     int64Deref(req.OfficeID),
		InitiatedBy:  initiatorIDStr,
		CreatedBy:    createdBy,
		SLADays:      slaDays,
	}
	wfInput.MissingDocReminderDays = h.cfg.GetInt(constants.MissingDocsConfigReminderDays)
	wfInput.MissingDocExpiryDays = h.cfg.GetInt(constants.MissingDocsConfigExpiryDays)

	workflowID := fmt.Sprintf("nfs-form-121-%s", sr.RequestID)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}
	if _, err = h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.Form121DeclarationWorkflow, wfInput); err != nil {
		log.Error(sctx.Ctx, "InitiateForm121: failed to start Form121DeclarationWorkflow: %v", err)
		return nil, err
	}
	log.Info(sctx.Ctx, "InitiateForm121: started workflow %s slaDeadline=%s", workflowID, deadline)

	nextStep := "Form 121 declaration created. Awaiting data entry."
	if req.Channel == workflows.ChannelCP || req.Channel == workflows.ChannelAP {
		nextStep = "Form 121 declaration created. Awaiting QC review."
	}
	return resp.NewForm121InitiateResponse(&sr, req.TaxYear, &deadline, nextStep), nil
}

// verifyEmployeePAN confirms that the PAN declared on an EMPLOYEE Form 121 is
// the PAN payroll holds for employee_id (bepayroll GET
// /v1/bank-details/{employee_id}).
//
// Fails CLOSED: unlike the agent check (skipped when agent.baseurl is unset),
// an unconfigured or unreachable payroll service blocks initiation, because
// the PAN match is the only thing tying the declarant to the employee record.
//
// Returns nil on a match, otherwise an AppError ready to return:
//
//	422 — employee not in payroll, no PAN on the payroll record, or PAN mismatch
//	503 — payroll not configured or not reachable
func (h *Form121Handler) verifyEmployeePAN(sctx *serverRoute.Context, employeeID int64, pan string) error {
	if h.payrollClient == nil || h.payrollClient.BaseURL == "" {
		log.Error(sctx.Ctx, "InitiateForm121: payroll.baseurl is not configured — cannot verify employee %d", employeeID)
		return &apierrors.AppError{Code: 503, Message: "employee validation service is not configured"}
	}

	details, err := h.payrollClient.GetEmployeeBankDetails(sctx.Ctx, employeeID)
	if err != nil {
		if errors.Is(err, apiclient.ErrPayrollEmployeeNotFound) {
			return &apierrors.AppError{Code: 422, Message: fmt.Sprintf("employee_id %d was not found in payroll", employeeID)}
		}
		log.Error(sctx.Ctx, "InitiateForm121: payroll lookup failed for employee %d, PAN %s: %v", employeeID, pan, err)
		return &apierrors.AppError{Code: 503, Message: "employee validation service is unavailable; please retry"}
	}

	payrollHasPAN := false
	for _, rec := range details.Data {
		// Ignore any row that belongs to a different employee.
		if rec.EmployeeID != 0 && rec.EmployeeID != employeeID {
			continue
		}
		recPAN := strings.ToUpper(strings.TrimSpace(rec.PANNumber))
		if recPAN == "" {
			continue
		}
		payrollHasPAN = true
		if recPAN == pan {
			log.Info(sctx.Ctx, "InitiateForm121: PAN verified against payroll for employee %d", employeeID)
			return nil
		}
	}

	if !payrollHasPAN {
		return &apierrors.AppError{Code: 422, Message: fmt.Sprintf("no PAN is registered in payroll for employee_id %d", employeeID)}
	}
	return &apierrors.AppError{Code: 422, Message: fmt.Sprintf("PAN %s does not match the PAN registered in payroll for employee_id %d", pan, employeeID)}
}

// checkAcceptance applies Notes 9 and 11 to a declaration before the APPROVE
// signal is sent. Returns a 422 when the declaration must be refused, nil when
// it may be accepted.
//
// Note 9 needs a tax figure for the declarant's estimated total income, which
// this service does not compute (no tax engine here — it is an open item with
// DOP). When that figure is absent the threshold test in Note 11 is still
// applied and the Note 9 gap is logged rather than treated as a refusal;
// refusing would block every approval.
func (h *Form121Handler) checkAcceptance(sctx *serverRoute.Context, requestID string) error {
	decl, err := h.form121Repo.GetByRequestID(sctx.Ctx, requestID)
	if err != nil {
		log.Error(sctx.Ctx, "ApproveForm121: failed to load declaration %s for acceptance check: %v", requestID, err)
		return err
	}

	in := domain.Form121AcceptanceInput{
		IsSeniorCitizen: decl.IsSeniorCitizen,
		// AggregateDeclaredIncome is the database's generated value for Part A
		// field 12, not a recomputation — the two must not be able to drift.
		AggregateDeclaredIncome: decl.AggregateDeclaredIncome,
		EstimatedTotalIncome:    decl.EstimatedTotalIncome,
		BasicExemptionLimit:     float64(h.cfg.GetInt("tds.basicexemptionlimit")),
		// TaxOnTotalIncome intentionally left nil — see the doc comment.
	}
	if decl.DeclarantStatus != nil {
		in.DeclarantStatus = *decl.DeclarantStatus
	}
	if decl.ResidentialStatus != nil {
		in.ResidentialStatus = *decl.ResidentialStatus
	}

	// Both sentinels mean "the rule could not be evaluated", not "the rule was
	// broken". They are logged and allowed through: a missing tax engine or an
	// unpopulated exemption limit is a gap in this service's configuration,
	// and failing closed on it would block every approval in every environment
	// until DOP supplies the figures.
	switch err := domain.CheckForm121Acceptance(in); {
	case err == nil:
		return nil
	case errors.Is(err, domain.ErrNote9NotComputable):
		log.Warn(sctx.Ctx, "ApproveForm121 [%s]: Note 11 passed; Note 9 not verified (%v)", requestID, err)
		return nil
	case errors.Is(err, domain.ErrNote11NotConfigured):
		log.Warn(sctx.Ctx, "ApproveForm121 [%s]: Note 11 not verified (%v)", requestID, err)
		return nil
	default:
		return &apierrors.AppError{Code: 422, Message: err.Error()}
	}
}

// Since migration 037 the mere existence of a UIN for this customer or PAN in
// the tax year is NOT a conflict: Part A fields 11, 11(a) and 11(b) of the
// notified form exist precisely because a declarant may file more than one
// Form 121 in a tax year (typically one per nature of income, or one per
// deductor). Blocking on that made the second filing impossible.
//
// Exactly one condition still blocks: the PAN's existing UIN belongs to a
// DIFFERENT customer_id. That is a duplicate-CID signal — two customer records
// for one person — and it must be resolved by the CID merge journey, not by
// issuing a second UIN under the wrong record.
//
// The mirror-image case (this customer_id already has a UIN issued against a
// different PAN) no longer blocks: a customer can legitimately declare under
// only one PAN, but a PAN correction between filings is a data fix, not a
// merge. It is recorded on the issued row as uin_registry.cid_mismatch_flag
// by IssueUIN and surfaced as a warning.
func detectDuplicateCID(customerID int64, pan, taxYear string, byPAN *domain.UINRegistry) (bool, string) {
	if byPAN == nil || byPAN.CustomerID == nil || *byPAN.CustomerID == customerID {
		return false, ""
	}
	existingCID := *byPAN.CustomerID
	return true, fmt.Sprintf(
		"PAN %s is already linked to customer_id %d (existing UIN: %s) for tax year %s, but this request was submitted for customer_id %d. "+
			"These appear to be duplicate customer records for the same person — merge customer_id %d and customer_id %d via the CID merge journey (/nfs/cid-merge/*) before resubmitting Form 121.",
		pan, existingCID, byPAN.UIN, taxYear, customerID, customerID, existingCID,
	)
}

// ─── data entry ───────────────────────────────────────────────────────────────

// DataEntryForm121 records the operator's office selection + supporting
// documents and signals the workflow to advance to PENDING_QC.
func (h *Form121Handler) DataEntryForm121(
	sctx *serverRoute.Context,
	req Form121DataEntryRequest,
) (*resp.DataEntryResponse, error) {
	if len(strconv.FormatInt(req.OfficeID, 10)) != 8 {
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be exactly 8 digits"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "at least one document file is required for data entry"}
	}
	if !validForm121DocTypes[req.DocumentType] {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid document_type %q — allowed: FORM_121_DECLARATION, PAN_CARD", req.DocumentType)}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DataEntryForm121: failed to fetch request %s: %v", req.RequestID, err)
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

	// Same BIGINT columns as the initiation path (migration 020) — reject a
	// non-numeric uploaded_by by name rather than letting Postgres return
	// SQLSTATE 22P02. See validateUploadedBy in request.go.
	if err := validateUploadedBy(req.UploadedBy); err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: err.Error()}
	}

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
		log.Error(sctx.Ctx, "DataEntryForm121: failed to persist documents for %s: %v", req.RequestID, err)
		return nil, TranslatePGError(err)
	}

	if ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(sctx.Ctx, sr.CustomerID, sr.RequestID, documentIDs, req.File, req.UploadedBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryForm121: failed to upload documents to ECMS for %s: %v", req.RequestID, err)
		return nil, ecmsAppError(err)
	} else if ecmsRef != "" {
		log.Info(sctx.Ctx, "DataEntryForm121: files uploaded to ECMS with ref %s", ecmsRef)
	}

	if err := h.srRepo.UpdateOfficeAndHOOffice(sctx.Ctx, req.RequestID, req.OfficeID, hoOfficeID, dataEntryBy); err != nil {
		log.Error(sctx.Ctx, "DataEntryForm121: failed to persist office/ho_office for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryForm121: failed to get workflow state for %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "DataEntryForm121: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DataEntryForm121: request %s → PENDING_QC (office=%d ho_office=%d), workflow %s signaled", req.RequestID, req.OfficeID, hoOfficeID, wfID)
	return applyDataEntryMissingDocs(resp.NewDataEntryResponse(req.RequestID, sr.TicketNumber, dataEntryResultStatus(sr.RequestType, missingDocs), req.OfficeID, hoOfficeID, len(documentIDs)), missingDocs, remarks), nil
}

// ─── QC review ────────────────────────────────────────────────────────────────

// QCReviewForm121 records the intermediate quality-check decision and signals
// the workflow with the qc_decision signal.
func (h *Form121Handler) QCReviewForm121(
	sctx *serverRoute.Context,
	req QCForm121Request,
) (*resp.QCReviewResponse, error) {
	if req.Decision == "SEND_BACK" && len(req.MissingDocuments) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "QCReviewForm121: failed to fetch request %s: %v", req.RequestID, err)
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
		log.Error(sctx.Ctx, "QCReviewForm121: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	qcPayload := workflows.QCDecisionPayload{
		Decision:         req.Decision,
		ReviewedBy:       strconv.FormatInt(req.ReviewedBy, 10),
		Remarks:          strDeref(req.Remarks),
		MissingDocuments: req.MissingDocuments,
	}
	if err := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, qcPayload); err != nil {
		log.Error(sctx.Ctx, "QCReviewForm121: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	newStatus := "PENDING_APPROVAL"
	if req.Decision == "SEND_BACK" {
		newStatus = "PENDING_DOCUMENTS" // missing-documents send-back (migration 053)
	}
	log.Info(sctx.Ctx, "QCReviewForm121: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)

	r := resp.NewQCReviewResponse(req.RequestID, sr.TicketNumber, req.Decision, newStatus)
	detail, err := h.form121Repo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err == nil {
		r.Data.Form121Detail = resp.BuildForm121DetailSummary(detail)
	}
	return r, nil
}

// ─── approve ──────────────────────────────────────────────────────────────────

// ApproveForm121 records the approver's decision and signals the workflow
// with the approval_decision signal. On APPROVE, UIN issuance (§6.4) runs
// asynchronously inside the workflow — this call returns immediately after
// signalling. A duplicate-CID conflict discovered at issuance moves the
// request to FAILED with the conflict detail as the reason (see
// Form121DeclarationWorkflow); poll GET /nfs/form-121/:request_id for the
// final outcome.
func (h *Form121Handler) ApproveForm121(
	sctx *serverRoute.Context,
	req ApproveForm121Request,
) (*resp.Form121ApproveResponse, error) {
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
		log.Error(sctx.Ctx, "ApproveForm121: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	// Notes 9 and 11 — the statutory acceptance test. This is the last point
	// at which the declaration can be refused on its own merits: once the
	// APPROVE signal is sent, the workflow issues a UIN, and a UIN cannot be
	// un-issued (the row is the system of record and is reported in the
	// quarter's TDS statement).
	if req.Decision == "APPROVE" {
		if err := h.checkAcceptance(sctx, req.RequestID); err != nil {
			return nil, err
		}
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
		log.Error(sctx.Ctx, "ApproveForm121: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "ApproveForm121: decision %s recorded for request %s, workflow %s signaled", req.Decision, req.RequestID, wfID)
	return resp.NewForm121ApproveResponse(req.RequestID, sr.TicketNumber, newStatus, req.Decision, time.Now().Format(time.RFC3339)), nil
}

// ─── read ─────────────────────────────────────────────────────────────────────

// GetForm121 returns the declaration detail (including the UIN once issued)
// for a request.
func (h *Form121Handler) GetForm121(
	sctx *serverRoute.Context,
	req GetForm121Request,
) (*resp.Form121DeclarationResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "GetForm121: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	decl, err := h.form121Repo.GetByRequestID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("declaration not found for request: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "GetForm121: failed to fetch declaration %s: %v", req.RequestID, err)
		return nil, err
	}
	return resp.NewForm121DeclarationResponse(sr, decl), nil
}

// GetCustomerUIN returns a customer's active UINs for a tax year (defaults to
// the current Indian financial year when tax_year is omitted).
func (h *Form121Handler) GetCustomerUIN(
	sctx *serverRoute.Context,
	req GetCustomerUINRequest,
) (*resp.UINListResponse, error) {
	taxYear := req.TaxYear
	if taxYear == "" {
		taxYear = domain.TaxYearFor(time.Now())
	}
	regs, err := h.form121Repo.GetActiveUINsByCustomer(sctx.Ctx, req.CustomerID, taxYear)
	if err != nil {
		log.Error(sctx.Ctx, "GetCustomerUIN: failed for customer %d/%s: %v", req.CustomerID, taxYear, err)
		return nil, err
	}
	if len(regs) == 0 {
		return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("no active UIN for customer %d in tax year %s", req.CustomerID, taxYear)}
	}
	return resp.NewUINListResponse(regs), nil
}

// GetAgentUIN returns an agent's active UIN for a tax year (defaults to
// the current Indian financial year when tax_year is omitted).
func (h *Form121Handler) GetAgentUIN(
	sctx *serverRoute.Context,
	req GetAgentUINRequest,
) (*resp.UINResponse, error) {
	taxYear := req.TaxYear
	if taxYear == "" {
		taxYear = domain.TaxYearFor(time.Now())
	}
	reg, err := h.form121Repo.GetActiveUINByAgent(sctx.Ctx, req.AgentCode, taxYear)
	if err != nil {
		log.Error(sctx.Ctx, "GetAgentUIN: failed for agent %s/%s: %v", req.AgentCode, taxYear, err)
		return nil, err
	}
	if reg == nil {
		return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("no active UIN for agent %s in tax year %s", req.AgentCode, taxYear)}
	}
	return resp.NewUINResponse(reg), nil
}

// GetPolicyUIN resolves a policy to the UIN of the customer who holds it —
// used by PSWD to populate the UIN placeholder on sanctioned letters.
func (h *Form121Handler) GetPolicyUIN(
	sctx *serverRoute.Context,
	req GetPolicyUINRequest,
) (*resp.UINResponse, error) {
	taxYear := req.TaxYear
	if taxYear == "" {
		taxYear = domain.TaxYearFor(time.Now())
	}
	reg, err := h.form121Repo.GetUINByPolicy(sctx.Ctx, req.PolicyNumber, taxYear)
	if err != nil {
		log.Error(sctx.Ctx, "GetPolicyUIN: failed for policy %s/%s: %v", req.PolicyNumber, taxYear, err)
		return nil, err
	}
	if reg == nil {
		return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("no active UIN for policy %s in tax year %s", req.PolicyNumber, taxYear)}
	}
	return resp.NewUINResponse(reg), nil
}

// CheckUINByPANAndOffice checks whether an active UIN exists for a given PAN and Office ID.
// It queries the betaxation service (GET /deductor/by-office?office_id={office_id}) to get the deductor TAN,
// and then checks customer_core.uin_registry for the (pan, tan, tax_year) combination.
func (h *Form121Handler) CheckUINByPANAndOffice(
	sctx *serverRoute.Context,
	req CheckUINByPANAndOfficeRequest,
) (*resp.UINCheckResponse, error) {
	// Execute govalid generated validator
	if err := req.Validate(); err != nil {
		return nil, err
	}

	pan, err := domain.ValidatePAN(req.PAN)
	if err != nil {
		log.Error(sctx.Ctx, "CheckUINByPANAndOffice: invalid PAN %q: %v", req.PAN, err)
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid PAN %q: %v", req.PAN, err)}
	}
	if req.OfficeID <= 0 {
		log.Error(sctx.Ctx, "CheckUINByPANAndOffice: office_id must be greater than 0, got %d", req.OfficeID)
		return nil, &apierrors.AppError{Code: 422, Message: "office_id must be greater than 0"}
	}

	taxYear := strings.TrimSpace(req.TaxYear)
	if taxYear == "" {
		taxYear = domain.TaxYearFor(time.Now())
	} else if len(taxYear) != 6 {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid tax_year %q: must be 6 digits (e.g. 202627)", taxYear)}
	}

	// 1. Call betaxation service to resolve office_id to deductor TAN
	deductor, err := h.taxationClient.GetDeductorByOffice(sctx.Ctx, req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "CheckUINByPANAndOffice: failed to get deductor for office %d: %v", req.OfficeID, err)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: fmt.Sprintf("failed to resolve deductor TAN for office_id %d: %v", req.OfficeID, err),
		}
	}
	tan := strings.TrimSpace(deductor.DeductorTAN)
	if tan == "" {
		log.Error(sctx.Ctx, "CheckUINByPANAndOffice: no deductor TAN returned for office %d", req.OfficeID)
		return nil, &apierrors.AppError{
			Code:    404,
			Message: fmt.Sprintf("no deductor TAN configured for office_id %d", req.OfficeID),
		}
	}

	// 2. Query uin_registry by PAN, TAN, and TaxYear
	reg, err := h.form121Repo.GetActiveUINByPANTAN(sctx.Ctx, pan, tan, taxYear)
	if err != nil {
		log.Error(sctx.Ctx, "CheckUINByPANAndOffice: failed for %s/%s/%s: %v", pan, tan, taxYear, err)
		return nil, err
	}

	hasUIN := reg != nil
	return resp.NewUINCheckResponse(hasUIN, pan, req.OfficeID, deductor.OfficeID, deductor.DDOCode, tan, deductor.DDOName, taxYear, reg), nil
}

