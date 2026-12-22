package handler

import (
	"context"
	apiClient "customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/core/port"
	"customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/utils"
	"customer-service/workflows"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	"go.temporal.io/sdk/client"
)

type CustomerHandler struct {
	*serverHandler.Base

	srRepo       *repo.ServiceRequestRepository
	auditRepo    *repo.AuditLogRepository
	contactRepo  *repo.ContactRepository
	policyRepo   *repo.PolicyLookupRepository
	docRepo      *repo.DocumentUploadRepository
	noticeRepo   *repo.ConsentNoticeRepository
	customerRepo *repo.CustomerRepository
	dedupRepo    *repo.DeduplicationRepository
	otpRepo      *repo.OTPRepository
	mailClient   *apiClient.MailClient
	smsClient    *apiClient.SMSClient
	// roleMgmtClient provisions the customer's Keycloak account at the end of
	// portal registration (POST /v1/customer/verify-otp).
	roleMgmtClient *apiClient.RoleMgmtClient
	tc             client.Client
	cfg            *config.Config
}

func NewCustomerHandler(
	srRepo *repo.ServiceRequestRepository,
	auditRepo *repo.AuditLogRepository,
	contactRepo *repo.ContactRepository,
	policyRepo *repo.PolicyLookupRepository,
	docRepo *repo.DocumentUploadRepository,
	noticeRepo *repo.ConsentNoticeRepository,
	customerRepo *repo.CustomerRepository,
	dedupRepo *repo.DeduplicationRepository,
	otpRepo *repo.OTPRepository,
	mailClient *apiClient.MailClient,
	smsClient *apiClient.SMSClient,
	roleMgmtClient *apiClient.RoleMgmtClient,
	tc client.Client,
	cfg *config.Config,
) *CustomerHandler {
	base := serverHandler.New("CPC").
		SetPrefix("/v1").
		AddPrefix("")
	return &CustomerHandler{
		Base:           base,
		srRepo:         srRepo,
		auditRepo:      auditRepo,
		contactRepo:    contactRepo,
		policyRepo:     policyRepo,
		docRepo:        docRepo,
		noticeRepo:     noticeRepo,
		customerRepo:   customerRepo,
		dedupRepo:      dedupRepo,
		otpRepo:        otpRepo,
		mailClient:     mailClient,
		smsClient:      smsClient,
		roleMgmtClient: roleMgmtClient,
		tc:             tc,
		cfg:            cfg,
	}
}

// AllowedChannels are the permitted customer origination channels.
var AllowedChannels = []string{"IMSCPC", "IMS", "CP", "AP", "DAK_SEWA", "WEBSITE"}

// validateChannel enforces that the origination channel is present and valid.
func validateChannel(channel string) error {
	if channel == "" {
		return &apierrors.AppError{Code: 422, Message: "channel is required (IMSCPC, IMS, CP, AP,DAK_SEWA,WEBSITE"}
	}
	for _, c := range AllowedChannels {
		if channel == c {
			return nil
		}
	}
	return &apierrors.AppError{
		Code:    422,
		Message: "channel must be one of IMSCPC, IMS, CP, AP,DAK_SEWA,WEBSITE",
	}
}

// stampConsentVersions overwrites each consent's NoticeVersion with the version
// currently active in consent_notice for that consent_type, making the server
// the source of truth for which notice the customer agreed to rather than
// trusting a client-supplied value. Consent types with no active notice are
// left unchanged.
func stampConsentVersions(ctx context.Context, noticeRepo *repo.ConsentNoticeRepository, consents []ConsentInput) error {
	if len(consents) == 0 {
		return nil
	}
	active, err := noticeRepo.ActiveVersions(ctx)
	if err != nil {
		return err
	}
	for i := range consents {
		if v, ok := active[consents[i].ConsentType]; ok {
			consents[i].NoticeVersion = v
		}
	}
	return nil
}

// ensureDataProcessingConsent enforces that the mandatory DATA_PROCESSING
// consent is present and granted before customer creation can proceed.
func ensureDataProcessingConsent(consents []ConsentInput) error {
	for _, c := range consents {
		if c.ConsentType == "DATA_PROCESSING" {
			if !c.Granted {
				return &apierrors.AppError{Code: 422, Message: "DATA_PROCESSING consent must be granted to create a customer"}
			}
			if c.NoticeVersion == "" {
				return &apierrors.AppError{Code: 422, Message: "no active DATA_PROCESSING consent notice configured"}
			}
			return nil
		}
	}
	return &apierrors.AppError{Code: 422, Message: "DATA_PROCESSING consent is required to create a customer"}
}

// Routes registers all CPC operations HTTP routes.
func (h *CustomerHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/customer/create", h.CreateCustomer).Name("Create Customer Identity").UserId("created_by").
			DependsOn(port.AadhaarVaultByRefKey(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/customer/create", h.CreateCustomer).Name("Create Customer Identity (CP)").UserId("created_by").
			DependsOn(port.AadhaarVaultByRefKey(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/customer/create", h.CreateCustomer).Name("Create Customer Identity (AP)").UserId("created_by").
			DependsOn(port.AadhaarVaultByRefKey(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/customer/create", h.CreateCustomer).Name("Create Customer Identity (CG)").UserId("created_by").
			DependsOn(port.AadhaarVaultByRefKey(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/crm/customer/create", h.CreateCustomer).Name("Create Customer Identity").UserId("created_by").
			DependsOn(port.AadhaarVaultByRefKey(h.cfg), port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/customer/create-with-document", h.CreateCustomerWithDocument).Name("Create Customer With Document").UserId("created_by"),
		serverRoute.POST("/cp/customer/create-with-document", h.CreateCustomerWithDocument).Name("Create Customer With Document (CP)").UserId("created_by"),
		serverRoute.POST("/ap/customer/create-with-document", h.CreateCustomerWithDocument).Name("Create Customer With Document (AP)").UserId("created_by"),
		serverRoute.POST("/cg/customer/create-with-document", h.CreateCustomerWithDocument).Name("Create Customer With Document (CG)").UserId("created_by"),
		//serverRoute.POST("/customer/contact/create", h.CreateContact).Name("Create Customer Contact"),
		// serverRoute.POST("/customer/create/full", h.CreateCustomerFull).Name("Create Customer with Full Details").UserId("created_by"),
		serverRoute.POST("/customer/verify", h.VerifyCustomerDetails).Name("Verify Customer Details").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cp/customer/verify", h.VerifyCustomerDetails).Name("Verify Customer Details (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/ap/customer/verify", h.VerifyCustomerDetails).Name("Verify Customer Details (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cg/customer/verify", h.VerifyCustomerDetails).Name("Verify Customer Details (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/crm/customer/verify", h.VerifyCustomerDetails).Name("Verify Customer Details (CRM)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/customer/verify-otp", h.VerifyCustomerOTP).Name("Verify Customer OTP").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.RoleMgmtCreateUser(h.cfg)),
		serverRoute.POST("/cp/customer/verify-otp", h.VerifyCustomerOTP).Name("Verify Customer OTP (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.RoleMgmtCreateUser(h.cfg)),
		serverRoute.POST("/ap/customer/verify-otp", h.VerifyCustomerOTP).Name("Verify Customer OTP (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.RoleMgmtCreateUser(h.cfg)),
		serverRoute.POST("/cg/customer/verify-otp", h.VerifyCustomerOTP).Name("Verify Customer OTP (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.RoleMgmtCreateUser(h.cfg)),
		serverRoute.POST("/crm/customer/verify-otp", h.VerifyCustomerOTP).Name("Verify Customer OTP (CRM)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10").
			DependsOn(port.RoleMgmtCreateUser(h.cfg)),
		serverRoute.GET("/customer/:customer_id/photo", h.GetCustomerPhoto).Name("Get Customer Photo").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cp/customer/:customer_id/photo", h.GetCustomerPhoto).Name("Get Customer Photo (CP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/ap/customer/:customer_id/photo", h.GetCustomerPhoto).Name("Get Customer Photo (AP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cg/customer/:customer_id/photo", h.GetCustomerPhoto).Name("Get Customer Photo (CG)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		// serverRoute.POST("/customer/dedup/name-dob", h.DedupByNameAndDOB).Name("Dedup by Name and DOB"),
	}
}

func (h *CustomerHandler) CreateCustomer(sctx *serverRoute.Context, req CreateCustomerIdentityRequest) (*response.CustomerCreate, error) {

	if err := validateCustomerPAN(req); err != nil {
		return nil, err
	}

	if req.Identity.DOB != "" {
		dobParsed, err := time.Parse("2006-01-02", req.Identity.DOB)
		if err != nil {
			log.Error(sctx.Ctx, "CreateCustomer: invalid date of birth format. Expected YYYY-MM-DD")
			return nil, &apierrors.AppError{Code: 422, Message: "date_of_birth format must be YYYY-MM-DD"}
		}
		if err := validateDOBRange(dobParsed); err != nil {
			log.Error(sctx.Ctx, "CreateCustomer: date of birth out of range: %v", err)
			return nil, &apierrors.AppError{Code: 422, Message: "date_of_birth: " + err.Error()}
		}
	}

	if req.Ekyc == nil {
		log.Error(sctx.Ctx, "CreateCustomer:ekyc is required either true or false")
		return nil, &apierrors.AppError{Code: 422, Message: "ekyc is required either true or false"}

	}
	// Normalise once so the validation, the workflow branch and the stored value
	// all see the same canonical form.
	req.Source = strings.ToUpper(strings.TrimSpace(req.Source))
	if req.Ekyc != nil && *req.Ekyc && req.Source == "" && strings.TrimSpace(req.ReferenceKey) != "" {
		req.Source = constants.EKYCSourceEAadhar
	}

	// The eKYC source decides what else the request must carry: EAADHAR always
	// yields a UIDAI vault reference_key, DIGILOCKER never does.
	if err := validateEKYCSource(req); err != nil {
		log.Error(sctx.Ctx, "CreateCustomer: eKYC source validation failed: %v", err)
		return nil, err
	}

	// eKYC update path: when an existing customer_id is supplied together with
	// eKYC evidence (a reference_key, or a DigiLocker source that has none),
	// this updates that customer's eKYC and ekyc must be true.
	if req.CustomerID != nil && (req.ReferenceKey != "" || req.Source != "") && !*req.Ekyc {
		log.Error(sctx.Ctx, "CreateCustomer: ekyc must be true when customer_id and an eKYC source are provided")
		return nil, &apierrors.AppError{Code: 422, Message: "ekyc must be true when customer_id and an eKYC source are provided"}
	}

	// eKYC update: the date of birth and gender already on record must match
	// those received from Aadhaar, otherwise nothing is updated.
	if isEKYCUpdateRequest(req.CustomerID, *req.Ekyc, req.ReferenceKey, req.Source) {
		if err := h.ensureEKYCDOBMatches(sctx.Ctx, *req.CustomerID, req.Identity.DOB); err != nil {
			return nil, err
		}
		if err := h.ensureEKYCGenderMatches(sctx.Ctx, *req.CustomerID, req.Identity.Gender); err != nil {
			return nil, err
		}
	}

	// if req.File == nil && *req.Ekyc == false {
	// 	log.Error(sctx.Ctx, "CreateCustomer: file is required for customer creation through kyc")
	// 	return nil, &apierrors.AppError{Code: 422, Message: "file is required for customer creation through kyc"}
	// }
	if len(req.File) > 0 {
		if strings.TrimSpace(req.DocumentType) == "" {
			return nil, &apierrors.AppError{Code: 422, Message: "document_type is required when file is uploaded"}
		}
		for _, file := range req.File {
			if _, err := ValidateUploadDocument(sctx, file); err != nil {
				return nil, err
			}
		}
	}
	if req.FileBase64 != "" && strings.TrimSpace(req.DocumentType) == "" {
		return nil, &apierrors.AppError{Code: 422, Message: "document_type is required when file_base64 is provided"}
	}

	// Decode inline base64 payloads up front, before the workflow runs. Decoding
	// only after the customer was created meant a malformed photo/file returned
	// 422 while the customer had already been persisted.
	if req.FileBase64 != "" {
		if _, err := decodeBase64Payload(req.FileBase64); err != nil {
			log.Error(sctx.Ctx, "CreateCustomer: invalid file_base64: %v", err)
			return nil, &apierrors.AppError{Code: 422, Message: "invalid file_base64 encoding"}
		}
	}
	// The photo is supplementary: a missing or undecodable photo_base64 must not
	// block customer creation. It is logged and the PHOTO upload is skipped.
	var photoData []byte
	photoSkipReason := ""
	if strings.TrimSpace(req.PhotoBase64) == "" {
		photoSkipReason = "photo_base64 not provided"
	} else {
		data, err := decodeBase64Payload(req.PhotoBase64)
		if err != nil {
			// Not clean base64 (e.g. stray "..." or other junk): strip the
			// invalid characters and decode what remains so the upload still
			// happens. The result may not be a viewable image if the payload
			// was truncated.
			log.Warn(sctx.Ctx, "CreateCustomer: photo_base64 not valid base64 (%v); uploading sanitized payload", err)
			data, err = decodeBase64Lenient(req.PhotoBase64)
		}
		if err != nil {
			log.Warn(sctx.Ctx, "CreateCustomer: photo_base64 has no decodable content, skipping photo upload: %v", err)
			photoSkipReason = "photo_base64 has no decodable base64 content"
		} else {
			photoData = data
		}
	}

	// Origination channel is mandatory and must be one of the allowed values.
	if err := validateChannel(req.Channel); err != nil {
		log.Error(sctx.Ctx, "CreateCustomer: channel validation failed: %v", err)
		return nil, err
	}

	// Stamp the authoritative active notice version server-side (never trust the
	// client-supplied value), captured at request time.
	if err := stampConsentVersions(sctx.Ctx, h.noticeRepo, req.Consents); err != nil {
		log.Error(sctx.Ctx, "CreateCustomer: consent notice lookup failed: %v", err)
		return nil, err
	}

	// DPDP Act 2023 — a granted DATA_PROCESSING consent is mandatory when
	// creating a new customer. Existing-customer eKYC updates (CustomerID set)
	// are not gated, but any consents supplied are still recorded.
	if req.CustomerID == nil {
		if err := ensureDataProcessingConsent(req.Consents); err != nil {
			log.Error(sctx.Ctx, "CreateCustomer: consent validation failed: %v", err)
			return nil, err
		}
	}

	Audit := dto.AuditFields{
		CreatedBy: req.CreatedBy,
		UpdatedBy: req.UpdatedBy,
	}
	// Existing-customer (KYC/eKYC) update: the route only carries the acting
	// user as created_by (.UserId("created_by")), so fall back to it for
	// updated_by instead of leaving the column untouched.
	if req.CustomerID != nil && Audit.UpdatedBy == nil {
		Audit.UpdatedBy = req.CreatedBy
	}

	var docs *dto.DocumentRefsInput
	if req.Documents != nil {
		docs = &dto.DocumentRefsInput{
			Aadhaar:     req.Documents.Aadhaar,
			PAN:         normalizePAN(req.Documents.PAN),
			AuditFields: Audit,
		}
		dropPANUntilValidation(sctx.Ctx, docs)
	}

	if *req.Ekyc == true && len(req.Addresses) == 0 {
		log.Error(sctx.Ctx, "CreateCustomer: address is required")
		return nil, &apierrors.AppError{Code: 422, Message: "address is required"}

	}
	if req.CustomerID != nil {
		if err := h.policyRepo.ValidateCustomerExists(sctx.Ctx, *req.CustomerID); err != nil {
			log.Error(sctx.Ctx, "CreateCustomer: customer validation failed: %v", err)
			return nil, &apierrors.AppError{Code: 422, Message: err.Error()}
		}
		if docs != nil {
			if err := h.checkPANNotTaken(sctx, *req.CustomerID, docs.PAN); err != nil {
				return nil, err
			}
		}
	}
	addresses := make([]dto.AddressInput, 0, len(req.Addresses))
	for _, a := range req.Addresses {
		addresses = append(addresses, dto.AddressInput{
			AddressType: a.AddressType,
			Line1:       a.AddressLine1,
			Line2:       a.AddressLine2,
			Village:     a.Village,
			Mandal:      a.Mandal,
			District:    a.District,
			City:        a.City,
			State:       a.State,
			Country:     a.Country,
			PinCode:     a.Pincode,
			AuditFields: Audit,
		})
	}

	contacts := make([]dto.ContactInput, 0, len(req.Contacts))
	for _, c := range req.Contacts {
		// if c.ContactType == "MOBILE" || c.ContactType == "EMAIL" {
		// 	var excludeCustID int64
		// 	if req.CustomerID != nil {
		// 		excludeCustID = *req.CustomerID
		// 	}
		// 	exists, err := h.contactRepo.CheckContactExists(sctx.Ctx, c.ContactType, c.ContactValue, excludeCustID)
		// 	if err != nil {
		// 		return nil, err
		// 	}
		// 	if exists {
		// 		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("%s %s already exists", c.ContactType, c.ContactValue)}
		// 	}
		// }

		contacts = append(contacts, dto.ContactInput{
			ContactType:  c.ContactType,
			ContactValue: c.ContactValue,
			IsPrimary:    c.IsPrimary,
			AuditFields:  Audit,
		})
	}

	consents := make([]dto.ConsentInput, 0, len(req.Consents))
	for _, cs := range req.Consents {
		consents = append(consents, dto.ConsentInput{
			ConsentType:   cs.ConsentType,
			Granted:       cs.Granted,
			NoticeVersion: cs.NoticeVersion,
			Purpose:       cs.Purpose,
			CapturedBy:    cs.CapturedBy,
		})
	}

	workflowInput := dto.CustomerCreateInput{
		IdempotencyKey: req.IdempotencyKey,
		ProductType:    req.ProductType,
		Identity: dto.CustomerIdentityInput{
			Salutation:          req.Identity.Salutation,
			FirstName:           req.Identity.FirstName,
			MiddleName:          req.Identity.MiddleName,
			LastName:            req.Identity.LastName,
			DOB:                 req.Identity.DOB,
			Gender:              req.Identity.Gender,
			MaritalStatus:       req.Identity.MaritalStatus,
			FatherName:          req.Identity.FatherName,
			HusbandName:         req.Identity.HusbandName,
			InsuredProposerSame: req.Identity.InsuredProposerSame,
			AuditFields:         Audit,
		},
		Documents:    docs,
		ReferenceKey: req.ReferenceKey,
		EKYC:         *req.Ekyc,
		Source:       req.Source,
		CustomerID:   req.CustomerID,
		Addresses:    addresses,
		Contacts:     contacts,
		Consents:     consents,
		Channel:      req.Channel,
		FileBase64:   req.FileBase64,
		FileName:     req.FileName,
		DocumentType: req.DocumentType,
		PhotoBase64:  req.PhotoBase64,
	}

	// If a multipart file was provided instead of inline base64, read it into FileBase64
	if workflowInput.FileBase64 == "" && len(req.File) > 0 {
		if rc, err := req.File[0].Open(); err == nil {
			if data, err := io.ReadAll(rc); err == nil && len(data) > 0 {
				workflowInput.FileBase64 = base64.StdEncoding.EncodeToString(data)
				if workflowInput.FileName == "" {
					workflowInput.FileName = req.File[0].Filename
				}
			}
			rc.Close()
		}
	}

	// Unique workflow ID per request. A fixed ID (e.g. "create-customer-PLI")
	// is reused across every create call, so a second request collides with the
	// previous run and can surface a stale execution's result instead of
	// processing its own input. The idempotency_key keeps it unique per request
	// while still de-duplicating genuine retries of the same request.
	workflowID := fmt.Sprintf("create-customer-%s-%s", req.ProductType, req.IdempotencyKey)
	options := client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: workflows.TaskQueue,
	}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.CustomerCreateWorkflowSplit, workflowInput)
	if err != nil {
		log.Error(sctx.Ctx, "InitiateNameChange: failed to start CustomerCreateWorkflow: %v", err)
		return nil, err
	}
	// Get Workflow Result
	var result dto.CustomerCreateOutput

	err = we.Get(sctx.Ctx, &result)
	if err != nil {
		log.Error(sctx.Ctx, "CreateCustomer: workflow execution failed: %v", err)
		return nil, err
	}

	resp := response.NewCustomerCreateResponse(result)
	if (result.Status == "ACTIVE" || result.Status == "CREATED") && result.CustomerID > 0 {
		if result.PhotoUploaded != nil {
			resp.Data.PhotoUploaded = result.PhotoUploaded
		} else {
			uploaded := len(photoData) > 0
			resp.Data.PhotoUploaded = &uploaded
		}
		if len(result.Warnings) > 0 {
			resp.Data.Warnings = append(resp.Data.Warnings, result.Warnings...)
		} else if len(photoData) == 0 && photoSkipReason != "" {
			resp.Data.Warnings = append(resp.Data.Warnings, "photo skipped: "+photoSkipReason)
		}
	}
	return resp, nil

}

// CreateCustomerWithDocument is the single-call multipart/form-data entry point.
// The full create payload arrives as a JSON string in the `data` form field and
// the document in `file` — a flat shape the framework can form-bind (it can't
// form-bind the nested CreateCustomerIdentityRequest directly). It decodes
// `data`, validates it, attaches the uploaded file, then runs the normal create
// flow, which uploads the file to ECMS.
func (h *CustomerHandler) CreateCustomerWithDocument(
	sctx *serverRoute.Context, wreq CreateCustomerWithDocumentRequest,
) (*response.CustomerCreate, error) {
	if strings.TrimSpace(wreq.Data) == "" {
		return nil, &apierrors.AppError{Code: 422, Message: "data is required"}
	}

	var req CreateCustomerIdentityRequest
	if err := json.Unmarshal([]byte(wreq.Data), &req); err != nil {
		log.Error(sctx.Ctx, "CreateCustomerWithDocument: invalid data JSON: %v", err)
		return nil, &apierrors.AppError{Code: 422, Message: "invalid data JSON: " + err.Error()}
	}

	if err := ValidateCreateCustomerIdentityRequest(&req); err != nil {
		return nil, err
	}

	req.File = wreq.File
	return h.CreateCustomer(sctx, req)
}

// Validate satisfies the framework's Validator requirement for this request DTO.
// The nested create payload is validated after `data` is decoded in the handler.
func (t *CreateCustomerWithDocumentRequest) Validate() error {
	if strings.TrimSpace(t.Data) == "" {
		return &apierrors.AppError{Code: 422, Message: "data is required"}
	}
	return nil
}

// decodeBase64Payload decodes a base64 string sent by clients, tolerating the
// common variants: a "data:<mime>;base64," prefix, embedded whitespace/newlines,
// URL-safe alphabet and missing padding. It rejects empty results.
func decodeBase64Payload(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if i := strings.Index(s, ","); i >= 0 {
			s = s[i+1:]
		}
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r':
			return -1
		}
		return r
	}, s)
	if s == "" {
		return nil, errors.New("empty base64 payload")
	}
	var lastErr error
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		data, err := enc.DecodeString(s)
		if err == nil {
			if len(data) == 0 {
				return nil, errors.New("empty base64 payload")
			}
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// decodeBase64Lenient is a last-resort decoder: it drops any "data:" prefix and
// every character outside the base64 alphabets (whitespace, "...", quotes,
// padding), trims an impossible trailing character, and decodes the rest
// without padding. Used only for the supplementary customer photo.
func decodeBase64Lenient(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if i := strings.Index(s, ","); i >= 0 {
			s = s[i+1:]
		}
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '+', r == '/':
			b.WriteRune(r)
		case r == '-':
			b.WriteRune('+')
		case r == '_':
			b.WriteRune('/')
		}
	}
	clean := b.String()
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	if clean == "" {
		return nil, errors.New("empty base64 payload")
	}
	data, err := base64.RawStdEncoding.DecodeString(clean)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("empty base64 payload")
	}
	return data, nil
}

func customerDocumentFileFormat(fileName string) string {
	ext := strings.TrimPrefix(filepath.Ext(fileName), ".")
	if ext == "" {
		return "unknown"
	}
	if len(ext) > 10 {
		return ext[:10]
	}
	return ext
}

func auditUserID(userID *int64) string {
	if userID == nil {
		return ""
	}
	return fmt.Sprintf("%v", *userID)
}

func (h *CustomerHandler) CreateContact(sctx *serverRoute.Context, req CreateCustomerContact) (*response.CustomerContactCreateResponse, error) {

	var action string
	contacts, err := h.contactRepo.Get(sctx.Ctx, req.CustomerID, req.ContactType)
	if err != nil {
		return nil, err
	}
	if len(contacts) > 0 {
		action = "UPDATE"
	} else {
		action = "CREATE"
	}

	workflowInput := dto.CustomerContactInput{
		CustomerID: req.CustomerID,
		Action:     action,
		Contacts: []dto.ContactInput{
			{
				ContactType:  req.ContactType,
				ContactValue: req.ContactValue,
				IsPrimary:    req.IsPrimary,
			},
		},
	}

	workflowID := fmt.Sprintf("create-customer-contact%d", req.CustomerID)
	options := client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: workflows.TaskQueue,
	}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.CustomerContactWorkflow, workflowInput)
	if err != nil {
		log.Error(sctx.Ctx, "CreateContact: failed to start CustomerCreateWorkflow: %v", err)
		return nil, err
	}
	var result dto.CustomerContactOutput
	err = we.Get(sctx.Ctx, &result)
	if err != nil {
		log.Error(
			sctx.Ctx,
			"CreateContact: workflow execution failed: %v",
			err,
		)
		return nil, err
	}
	// fmt.Printf("ACTION: %s\n", action)
	// fmt.Printf("RESULT: %+v\n", result)
	// fmt.Printf("CONTACT: %+v\n", result.Contact)
	// request := domain.CustomerContact{
	// 	ContactValue: req.ContactValue,
	// }

	return response.NewCustomerContactCreateResponse(result, action), nil
}

func (h *CustomerHandler) CreateCustomerFull(
	sctx *serverRoute.Context, req CreateCustomerFullRequest,
) (*response.CustomerCreate, error) {

	if req.Identity.DOB != "" {
		dobParsed, err := time.Parse("2006-01-02", req.Identity.DOB)
		if err != nil {
			log.Error(sctx.Ctx, "CreateCustomerFull: invalid date of birth format. Expected YYYY-MM-DD")
			return nil, &apierrors.AppError{Code: 422, Message: "dob format must be YYYY-MM-DD"}
		}
		if err := validateDOBRange(dobParsed); err != nil {
			log.Error(sctx.Ctx, "CreateCustomerFull: date of birth out of range: %v", err)
			return nil, &apierrors.AppError{Code: 422, Message: "dob: " + err.Error()}
		}
	}

	// Same eKYC source contract as /customer/create — normalised once, then
	// validated, so both routes store the channel in the same canonical form.
	req.Source = strings.ToUpper(strings.TrimSpace(req.Source))
	if req.Ekyc && req.Source == "" && strings.TrimSpace(req.ReferenceKey) != "" {
		req.Source = constants.EKYCSourceEAadhar
	}
	if err := validateEKYCSourceFields(req.Ekyc, req.Source, req.ReferenceKey); err != nil {
		log.Error(sctx.Ctx, "CreateCustomerFull: eKYC source validation failed: %v", err)
		return nil, err
	}

	// eKYC update: the date of birth and gender already on record must match
	// those received from Aadhaar, otherwise nothing is updated.
	if isEKYCUpdateRequest(req.CustomerID, req.Ekyc, req.ReferenceKey, req.Source) {
		if err := h.ensureEKYCDOBMatches(sctx.Ctx, *req.CustomerID, req.Identity.DOB); err != nil {
			return nil, err
		}
		if err := h.ensureEKYCGenderMatches(sctx.Ctx, *req.CustomerID, req.Identity.Gender); err != nil {
			return nil, err
		}
	}

	Audit := dto.AuditFields{
		CreatedBy: req.CreatedBy,
		UpdatedBy: req.UpdatedBy,
	}
	// Existing-customer (KYC/eKYC) update: the route only carries the acting
	// user as created_by (.UserId("created_by")), so fall back to it for
	// updated_by instead of leaving the column untouched.
	if req.CustomerID != nil && Audit.UpdatedBy == nil {
		Audit.UpdatedBy = req.CreatedBy
	}

	var docs *dto.DocumentRefsInput
	if req.Documents != nil {
		docs = &dto.DocumentRefsInput{
			Aadhaar:       req.Documents.Aadhaar,
			AadhaarHash:   req.Documents.AadhaarHash,
			AadhaarMasked: req.Documents.AadhaarMasked,
			PAN:           req.Documents.PAN,
			PANHash:       req.Documents.PANHash,
			PANMasked:     req.Documents.PANMasked,
			AuditFields:   Audit,
		}
		dropPANUntilValidation(sctx.Ctx, docs)
	}

	contacts := make([]dto.ContactInput, 0, len(req.Contacts))
	for _, c := range req.Contacts {
		if c.ContactType == "MOBILE" || c.ContactType == "EMAIL" {
			var excludeCustID int64
			if req.CustomerID != nil {
				excludeCustID = *req.CustomerID
			}
			exists, err := h.contactRepo.CheckContactExists(sctx.Ctx, c.ContactType, c.ContactValue, excludeCustID)
			if err != nil {
				return nil, err
			}
			if exists {
				return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("%s %s already exists", c.ContactType, c.ContactValue)}
			}
		}

		contacts = append(contacts, dto.ContactInput{
			ContactType:  c.ContactType,
			ContactValue: c.ContactValue,
			IsPrimary:    c.IsPrimary,
			AuditFields:  Audit,
		})
	}

	addresses := make([]dto.AddressInput, 0, len(req.Addresses))
	for _, a := range req.Addresses {
		addresses = append(addresses, dto.AddressInput{
			AddressType: a.AddressType,
			Line1:       a.AddressLine1,
			Line2:       a.AddressLine2,
			Village:     a.Village,
			Mandal:      a.Mandal,
			District:    a.District,
			City:        a.City,
			State:       a.State,
			Country:     a.Country,
			PinCode:     a.Pincode,
			AuditFields: Audit,
		})
	}

	var employment *dto.EmploymentInput
	if req.Employment != nil {
		employment = &dto.EmploymentInput{
			Occupation:          req.Employment.Occupation,
			PAODDOCode:          req.Employment.PAODDOCode,
			Organization:        req.Employment.Organization,
			Designation:         req.Employment.Designation,
			DateOfEntry:         req.Employment.DateOfEntry,
			SuperiorDesignation: req.Employment.SuperiorDesignation,
			MonthlyIncome:       req.Employment.MonthlyIncome,
			Qualification:       req.Employment.Qualification,
			AuditFields:         Audit,
		}
	}

	workflowInput := dto.CustomerCreateInput{
		ProductType: req.ProductType,
		Identity: dto.CustomerIdentityInput{
			Salutation:    req.Identity.Salutation,
			FirstName:     req.Identity.FirstName,
			MiddleName:    req.Identity.MiddleName,
			LastName:      req.Identity.LastName,
			DOB:           req.Identity.DOB,
			Gender:        req.Identity.Gender,
			Nationality:   req.Identity.Nationality,
			MaritalStatus: req.Identity.MaritalStatus,
			FatherName:    req.Identity.FatherName,
			HusbandName:   req.Identity.HusbandName,
			AuditFields:   Audit,
		},
		Documents:    docs,
		Contacts:     contacts,
		Addresses:    addresses,
		Employment:   employment,
		ReferenceKey: req.ReferenceKey,
		EKYC:         req.Ekyc,
		Source:       req.Source,
		CustomerID:   req.CustomerID,
	}

	workflowID := fmt.Sprintf("create-customer-full-%s-%d",
		req.ProductType, time.Now().UnixNano())

	options := client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: workflows.TaskQueue,
	}

	we, err := h.tc.ExecuteWorkflow(
		sctx.Ctx, options,
		workflows.CustomerCreateWorkflowSplit,
		workflowInput,
	)
	if err != nil {
		log.Error(sctx.Ctx, "CreateCustomerFull: failed to start workflow: %v", err)
		return nil, err
	}

	var result dto.CustomerCreateOutput
	if err := we.Get(sctx.Ctx, &result); err != nil {
		log.Error(sctx.Ctx, "CreateCustomerFull: workflow execution failed: %v", err)
		return nil, err
	}

	return response.NewCustomerCreateResponse(result), nil
}

// validateEKYCSource enforces the contract between `ekyc`, `source` and
// `reference_key`.
//
// Two eKYC channels exist and they differ in exactly one respect: the Aadhaar
// OTP flow (EAADHAR) exchanges the customer's UID for a UIDAI vault handle and
// returns it as reference_key, which downstream Aadhaar-authenticated services
// (name change, address change, bank detail) resolve back to a UID. The
// DigiLocker e-Aadhaar pull (DIGILOCKER) returns the verified profile directly
// and issues no such handle, so those flows are not available for a customer
// KYC'd that way. Recording the source is what makes that distinction
// recoverable after the fact — an empty reference_key alone cannot be used as a
// proxy, since a legacy row may be missing one too.
func validateEKYCSource(req CreateCustomerIdentityRequest) error {
	return validateEKYCSourceFields(
		req.Ekyc != nil && *req.Ekyc,
		req.Source,
		req.ReferenceKey,
	)
}

// validateEKYCSourceFields holds the rule itself, shared by /customer/create and
// /customer/create/full so the two entry points cannot drift apart.
func validateEKYCSourceFields(isEKYC bool, source, referenceKey string) error {
	source = strings.ToUpper(strings.TrimSpace(source))

	if !isEKYC {
		// Nothing was verified, so there is no source to record.
		if source != "" {
			return &apierrors.AppError{
				Code:    422,
				Message: "source is only allowed when ekyc is true",
			}
		}
		return nil
	}

	// Default to EAADHAR when eKYC is true and reference_key is provided without an explicit source.
	if source == "" && strings.TrimSpace(referenceKey) != "" {
		source = constants.EKYCSourceEAadhar
	}

	switch source {
	case constants.EKYCSourceEAadhar:
		if strings.TrimSpace(referenceKey) == "" {
			return &apierrors.AppError{
				Code:    422,
				Message: "reference_key is required when source is " + constants.EKYCSourceEAadhar,
			}
		}
	case constants.EKYCSourceDigiLocker:
		// DigiLocker issues no vault handle. Reject a reference_key here rather
		// than silently storing one, so a DIGILOCKER row can never look like it
		// supports the Aadhaar-authenticated NFS flows.
		if strings.TrimSpace(referenceKey) != "" {
			return &apierrors.AppError{
				Code:    422,
				Message: "reference_key is not applicable when source is " + constants.EKYCSourceDigiLocker,
			}
		}
	case "":
		return &apierrors.AppError{
			Code:    422,
			Message: "source is required when ekyc is true (" + constants.EKYCSourceDigiLocker + " or " + constants.EKYCSourceEAadhar + ")",
		}
	default:
		return &apierrors.AppError{
			Code:    422,
			Message: "source must be one of " + constants.EKYCSourceDigiLocker + ", " + constants.EKYCSourceEAadhar,
		}
	}

	return nil
}

// isEKYCUpdateRequest mirrors the eKYC-update detection in
// CustomerCreateWorkflowSplit: an existing customer_id plus eKYC evidence (an
// EAADHAR reference_key, or the DIGILOCKER source, which carries none).
func isEKYCUpdateRequest(customerID *int64, ekyc bool, referenceKey, source string) bool {
	return customerID != nil && *customerID > 0 && ekyc &&
		(referenceKey != "" || source == constants.EKYCSourceDigiLocker)
}

// ensureEKYCGenderMatches allows an eKYC update only when the gender on record
// for the customer equals the gender received from Aadhaar (identity.gender).
// Like the DOB check it runs before the workflow starts, so on a mismatch, a
// missing gender on either side, or an unknown customer nothing is changed.
func (h *CustomerHandler) ensureEKYCGenderMatches(ctx context.Context, customerID int64, aadhaarGender string) error {
	aadhaar := strings.ToUpper(strings.TrimSpace(aadhaarGender))
	if aadhaar == "" {
		return &apierrors.AppError{Code: 422, Message: "gender from Aadhaar is required for kyc updation"}
	}

	existing, err := h.customerRepo.GetGender(ctx, customerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &apierrors.AppError{Code: 404, Message: "customer not found"}
		}
		log.Error(ctx, "ensureEKYCGenderMatches: failed to fetch gender for customer_id=%d: %v", customerID, err)
		return &apierrors.AppError{Code: 500, Message: "failed to fetch existing customer details"}
	}

	if strings.ToUpper(strings.TrimSpace(existing)) != aadhaar {
		log.Warn(ctx, "ensureEKYCGenderMatches: gender on record does not match Aadhaar gender for customer_id=%d; eKYC update rejected", customerID)
		return &apierrors.AppError{Code: 422, Message: "gender does not match, ekyc updation not allowed"}
	}
	return nil
}

// ensureEKYCDOBMatches allows an eKYC update only when the date of birth on
// record for the customer equals the DOB received from Aadhaar (identity.dob,
// taken from the eKYC response). It runs before the workflow starts, so on a
// mismatch, a missing DOB on either side, or an unknown customer nothing is
// changed. DOB values are deliberately not logged.
func (h *CustomerHandler) ensureEKYCDOBMatches(ctx context.Context, customerID int64, aadhaarDOB string) error {
	aadhaar, err := time.Parse("2006-01-02", strings.TrimSpace(aadhaarDOB))
	if err != nil {
		return &apierrors.AppError{Code: 422, Message: "date of birth from Aadhaar is required in YYYY-MM-DD format for kyc updation"}
	}

	existing, err := h.customerRepo.GetDateOfBirth(ctx, customerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &apierrors.AppError{Code: 404, Message: "customer not found"}
		}
		log.Error(ctx, "ensureEKYCDOBMatches: failed to fetch date of birth for customer_id=%d: %v", customerID, err)
		return &apierrors.AppError{Code: 500, Message: "failed to fetch existing customer details"}
	}

	if existing == "" || existing != aadhaar.Format("2006-01-02") {
		log.Warn(ctx, "ensureEKYCDOBMatches: DOB on record does not match Aadhaar DOB for customer_id=%d; eKYC update rejected", customerID)
		return &apierrors.AppError{Code: 422, Message: "dob does not match, ekyc updation not allowed"}
	}
	return nil
}

// panFormat is the PAN format AAAAA9999A.
var panFormat = regexp.MustCompile(`^[A-Z]{5}[0-9]{4}[A-Z]$`)

// normalizePAN trims and upper-cases a PAN as it is stored and hashed.
func normalizePAN(pan string) string {
	return strings.ToUpper(strings.TrimSpace(pan))
}

// validateCustomerPAN checks the PAN of a create request while PAN capture is
// on (constants.PANCaptureEnabled); while it is off the PAN is dropped by
// dropPANUntilValidation, so it is not checked here either.
//
//   - Any PAN sent, eKYC or not, must be in the format AAAAA9999A: it is
//     stored and used for de-duplication.
//   - A new eKYC customer (no customer_id) who sends Aadhaar must send PAN.
func validateCustomerPAN(req CreateCustomerIdentityRequest) error {
	if !constants.PANCaptureEnabled || req.Documents == nil {
		return nil
	}

	pan := normalizePAN(req.Documents.PAN)
	if pan != "" && !panFormat.MatchString(pan) {
		return &apierrors.AppError{
			Code:    422,
			Message: "Invalid PAN number format",
		}
	}

	isEKYC := req.Ekyc != nil && *req.Ekyc
	if pan == "" && isEKYC && req.Documents.Aadhaar != "" && req.CustomerID == nil {
		return &apierrors.AppError{
			Code:    422,
			Message: "PAN is required when eKYC is enabled and Aadhaar is provided",
		}
	}

	return nil
}

// checkPANNotTaken refuses to write a PAN to an existing customer when it
// already belongs to another (non-MERGED) customer. A new customer is covered
// by the de-duplication workflow, which blocks on a PAN match; the
// existing-customer (eKYC update) path skips that workflow. A PAN this
// customer already holds is let through even if others share it: writing it
// again changes nothing.
func (h *CustomerHandler) checkPANNotTaken(sctx *serverRoute.Context, customerID int64, pan string) error {
	if !constants.PANCaptureEnabled || pan == "" {
		return nil
	}
	others, bySelf, err := h.customerRepo.PANHolders(sctx.Ctx, pan, customerID)
	if err != nil {
		log.Error(sctx.Ctx, "CreateCustomer: customer_id=%d: PAN duplicate check: %v", customerID, err)
		return &apierrors.AppError{Code: 500, Message: "failed to check the PAN against other customers"}
	}
	if len(others) > 0 && !bySelf {
		log.Warn(sctx.Ctx, "CreateCustomer: customer_id=%d: PAN already belongs to customer(s) %v; not saved", customerID, others)
		return &apierrors.AppError{Code: 409, Message: "PAN already belongs to another customer"}
	}
	return nil
}

// dropPANUntilValidation clears every PAN field on the document refs while
// constants.PANCaptureEnabled is false. An unverified PAN must not be
// persisted to customer_identity, used for de-duplication or forwarded to
// Policy Management, so it is removed before the workflow input is built.
func dropPANUntilValidation(ctx context.Context, docs *dto.DocumentRefsInput) {
	if constants.PANCaptureEnabled || docs == nil {
		return
	}
	if docs.PAN != "" || docs.PANHash != "" || docs.PANMasked != "" || docs.PANNumber != "" {
		log.Info(ctx, "PAN supplied but not stored: PAN capture is disabled until PAN validation is available")
	}
	docs.PAN = ""
	docs.PANHash = ""
	docs.PANMasked = ""
	docs.PANNumber = ""
}

// defaultCustomerRealm is the Keycloak realm portal customers are created in
// when the caller does not name one.
const defaultCustomerRealm = "pli-customer"

// registrationIdentity is the Keycloak account the customer is registering
// for: captured at POST /v1/customer/verify and replayed verbatim at POST
// /v1/customer/verify-otp once the mobile has been proved.
//
// It is stashed on the service_request row (metadata) rather than held in
// process memory so that the two calls may land on different instances behind
// the load balancer, and so a restart between them does not strand a
// half-finished registration.
type registrationIdentity struct {
	UserID    string `json:"user_id"`
	UserName  string `json:"user_name"`
	UserEmail string `json:"user_email"`
	Realm     string `json:"realm"`
	Mobile    string `json:"mobile"`
}

// registrationMetadata is the service_request.metadata envelope holding it.
type registrationMetadata struct {
	Registration *registrationIdentity `json:"registration,omitempty"`
}

// VerifyCustomerDetails handles POST /v1/customer/verify — step two of customer
// portal registration.
//
// Registration order, enforced on the backend:
//
//  1. policy match  - beimspolicymgmt POST /v1/common/policies/verify, run here
//     (requireRegistrationPolicyMatch) before anything else; no OTP is created
//     or sent unless it returns matched=true
//  2. send OTP      - this endpoint
//  3. verify OTP    - POST /v1/customer/verify-otp
//  4. Keycloak      - inside step 3, only after the OTP is correct
//
// So the policy check cannot be skipped by calling this endpoint directly.
func (h *CustomerHandler) VerifyCustomerDetails(sctx *serverRoute.Context, req VerifyCustomerDetailsRequest) (*response.VerifyCustomerDetailsResponse, error) {
	customerID, err := strconv.ParseInt(strings.TrimSpace(req.UserID), 10, 64)
	if err != nil || customerID <= 0 {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "user_id must be a numeric customer id",
		}
	}

	realm := strings.TrimSpace(req.Realm)
	if realm == "" {
		realm = defaultCustomerRealm
	}

	// Step 1 - the policy match gates everything below (service request, OTP,
	// SMS/e-mail). Refuses with 422 on a mismatch, 502/503 when policy
	// management cannot answer.
	if err := requireRegistrationPolicyMatch(sctx, h.cfg, req); err != nil {
		return nil, err
	}

	result, err := h.policyRepo.VerifyCustomerDetails(sctx.Ctx, customerID)
	if err != nil || result == nil {
		log.Warn(sctx.Ctx, "VerifyCustomerDetails: DB customer lookup skipped/failed (%v), using payload details for OTP delivery", err)
		result = &dto.VerifyCustomerDetailsResult{
			CustomerID:   customerID,
			CustomerName: fmt.Sprintf("Customer %d", customerID),
		}
	}

	// customer_master is the source of truth for the display name — a
	// client-supplied one is spoofable — so req.UserName is only used when the
	// lookup produced nothing better than the "Customer <id>" placeholder.
	placeholderName := fmt.Sprintf("Customer %d", customerID)
	if strings.TrimSpace(req.UserName) != "" &&
		(strings.TrimSpace(result.CustomerName) == "" || result.CustomerName == placeholderName) {
		result.CustomerName = strings.TrimSpace(req.UserName)
	}

	// The policy-management service already validated the e-mail in
	// requireRegistrationPolicyMatch above. Here we ensure customer_contact
	// also has the address — legacy sync gaps can leave it absent or with a
	// slightly different spelling. If it is missing we deactivate the old row,
	// insert the correct one with a discrepancy remark, and log a warning so
	// the data team can investigate the source mismatch.
	enteredEmail := strings.TrimSpace(req.UserEmail)
	registered, eErr := h.policyRepo.IsCustomerEmailRegistered(sctx.Ctx, customerID, enteredEmail)
	if eErr != nil {
		log.Error(sctx.Ctx, "VerifyCustomerDetails: customer_contact email check failed for customer_id=%d: %v", customerID, eErr)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: "We could not verify your e-mail address right now. Please try again.",
		}
	}
	if !registered {
		// Email validated by policy management but absent/different in customer_contact
		// — data sync discrepancy. Deactivate old row, insert corrected one.
		log.Warn(sctx.Ctx, "VerifyCustomerDetails: email not in customer_contact for customer_id=%d — syncing from policy management", customerID)
		if sErr := h.customerRepo.SyncEmailContact(sctx.Ctx, customerID, enteredEmail); sErr != nil {
			log.Error(sctx.Ctx, "VerifyCustomerDetails: SyncEmailContact failed for customer_id=%d: %v", customerID, sErr)
			// Non-fatal: log and continue — the email was already validated by policy management.
		}
	}
	result.CustomerEmail = enteredEmail

	// Generate Ticket Number
	ticketNumber, err := h.srRepo.GenerateTicketNumber(
		sctx.Ctx,
		constants.RequestTypeCustomerSearch,
	)
	if err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerDetails: ticket generation failed: %v", err)
		ticketNumber = fmt.Sprintf("NFS-CSR-%s-%s", time.Now().Format("20060102"), uuid.New().String()[:6])
	}

	customerIDStr := strconv.FormatInt(result.CustomerID, 10)
	requestID := uuid.New().String()

	// The identity to replay once the OTP is verified. Parked on the request
	// row so verify-otp needs nothing from the client but the OTP itself.
	identity := registrationIdentity{
		UserID:    customerIDStr,
		UserName:  result.CustomerName,
		UserEmail: strings.TrimSpace(result.CustomerEmail),
		Realm:     realm,
		Mobile:    strings.TrimSpace(req.Mobile),
	}
	var metadata *string
	if raw, mErr := json.Marshal(registrationMetadata{Registration: &identity}); mErr != nil {
		log.Warn(sctx.Ctx, "VerifyCustomerDetails: failed to marshal registration metadata: %v", mErr)
	} else {
		stash := string(raw)
		metadata = &stash
	}

	// Create Service Request to satisfy foreign key constraint otp_verification_request_id_fkey
	sr := domain.ServiceRequest{
		RequestID:    requestID,
		CustomerID:   result.CustomerID,
		RequestType:  constants.RequestTypeCustomerSearch,
		TicketNumber: ticketNumber,
		AuthMethod:   "OTP",
		Status:       constants.RequestStatusCreated,
		Channel:      "Portal",
		InitiatedBy:  result.CustomerID,
		CreatedBy:    customerIDStr,
		Metadata:     metadata,
	}

	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s"}`, ticketNumber),
		PerformedByID: customerIDStr,
		Notes:         strPtr("Customer verification request created"),
	}

	// Unlike the other journeys this one cannot carry on without the request
	// row: the OTP has a foreign key to it, and the identity to provision the
	// Keycloak account with lives in its metadata.
	if err := h.srRepo.Create(sctx.Ctx, &sr, &audit); err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerDetails: failed to create service request: %v", err)
		return nil, &apierrors.AppError{
			Code:    500,
			Message: "failed to initiate customer verification",
		}
	}

	// Generate OTP
	otp, err := utils.GenerateOTP()
	if err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerDetails: failed to generate OTP: %v", err)
		return nil, fmt.Errorf("failed to generate OTP: %w", err)
	}

	hash := utils.HashOTP(otp)
	otpID := uuid.New().String()
	expiresAt := time.Now().Add(constants.OTPValidity)

	var emailPtr *string
	if strings.TrimSpace(result.CustomerEmail) != "" {
		emailPtr = &result.CustomerEmail
	}

	otpRecord := &domain.OTPVerification{
		OTPID:        otpID,
		RequestID:    requestID,
		CustomerID:   result.CustomerID,
		OTPHash:      hash,
		DeliveryType: "BOTH",
		Purpose:      constants.OTPPurposeCustomerVerification,
		MobileNumber: &req.Mobile,
		EmailAddress: emailPtr,
		Attempts:     0,
		MaxAttempts:  constants.OTPMaxAttempts,
		IsVerified:   false,
		IsUsed:       false,
		ExpiresAt:    expiresAt,
		CreatedBy:    result.CustomerID,
	}

	if err := h.otpRepo.CreateOTP(sctx.Ctx, otpRecord); err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerDetails: failed to save OTP: %v", err)
		return nil, fmt.Errorf("failed to create OTP: %w", err)
	}

	// smsSent / mailSent record what the gateways actually accepted, so the
	// response does not claim an OTP was sent when neither channel took it.
	smsSent, mailSent := false, false

	// 1. Send OTP via SMS to Mobile (using registered DLT template).
	//
	// The wording and template ID are the mobile-change ones: DLT only accepts
	// text matching a registered template, and the customer-registration OTP
	// template is still pending (constants.TemplateCustomerSearchOTP). Swap
	// both together once it is issued.
	if h.smsClient != nil && req.Mobile != "" {
		smsMsg := fmt.Sprintf(
			"Dear %s, OTP to complete your registration on BIMA SEWA PORTAL is %s. OTP is valid for 15 minutes. Please do not share it with anyone - INDIAPOST",
			result.CustomerName,
			otp,
		)
		if err := h.smsClient.SendSMS(sctx.Ctx, req.Mobile, smsMsg, constants.TemplateBimaSewaRegistrationOTP); err != nil {
			log.Warn(sctx.Ctx, "VerifyCustomerDetails: failed to send OTP SMS to %s: %v", req.Mobile, err)
		} else {
			smsSent = true
			log.Info(sctx.Ctx, "VerifyCustomerDetails: OTP SMS sent successfully to %s", req.Mobile)
		}
	}

	// 2. Send OTP via Email
	if h.mailClient != nil && strings.TrimSpace(result.CustomerEmail) != "" {
		subject := "PLI/RPLI Customer Verification OTP"
		emailBody := fmt.Sprintf(`
			<html>
			<body>
			<p>Dear <b>%s</b>,</p>
			<p>Your One Time Password (OTP) for customer verification in Postal Life Insurance records is:</p>
			<h2 style="letter-spacing:5px;">%s</h2>
			<p>This OTP is valid for <b>15 minutes</b>.</p>
			<p>Please do not share this OTP with anyone.</p>
			<p>If you did not initiate this request, please contact your nearest post office immediately.</p>
			<br>
			Regards,<br>
			<b>Postal Life Insurance</b>
			</body>
			</html>
		`, result.CustomerName, otp)

		if err := h.mailClient.SendMail(sctx.Ctx, result.CustomerEmail, subject, emailBody); err != nil {
			log.Warn(sctx.Ctx, "VerifyCustomerDetails: failed to send OTP email to %s: %v", result.CustomerEmail, err)
		} else {
			mailSent = true
			log.Info(sctx.Ctx, "VerifyCustomerDetails: OTP Email sent successfully to %s", result.CustomerEmail)
		}
	}

	log.Info(
		sctx.Ctx,
		"VerifyCustomerDetails: OTP generated for CustomerID=%d (sent to mobile=%s, realm=%s)",
		result.CustomerID,
		maskMobile(req.Mobile),
		realm,
	)

	// Neither channel took the OTP: do not tell the customer to wait for it.
	// Test/training environments hand out a fixed OTP and often have no
	// gateway, so they keep the previous behaviour.
	msg, deliverable := registrationOTPMessage(smsSent, mailSent, utils.FixedOTPEnabled(), maskMobile(req.Mobile))
	if !deliverable {
		log.Error(sctx.Ctx,
			"VerifyCustomerDetails: OTP not delivered on any channel for request %s (sms configured=%t, mail configured=%t)",
			requestID, h.smsClient != nil, h.mailClient != nil)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: "OTP could not be sent. Please try again after some time.",
		}
	}

	result.RequestID = requestID
	result.TicketNumber = ticketNumber
	result.OTPReferenceID = otpID
	result.ExpiresAt = &expiresAt
	// Mask the e-mail before sending it back; the full address was used for
	// delivery above and must not appear in the response payload.
	result.CustomerEmail = maskEmail(result.CustomerEmail)

	return response.NewVerifyCustomerDetailsResponse(result, msg), nil
}

// maskMobile keeps only the last three digits, the form the portal shows back
// to the customer ("XXXXXXX955").
func maskMobile(mobile string) string {
	if len(mobile) < 3 {
		return mobile
	}
	return "XXXXXXX" + mobile[len(mobile)-3:]
}

// registrationIdentityFor recovers the identity parked by VerifyCustomerDetails.
//
// The request row is the primary source. A row whose metadata is missing or
// unreadable (an older request, or a marshalling failure at creation) falls
// back to what the OTP record and customer_master can supply, because the
// customer has already proved the mobile by then and should not be sent back
// to the start of the journey.
func (h *CustomerHandler) registrationIdentityFor(
	ctx context.Context,
	requestID string,
	otpRecord *domain.OTPVerification,
) (*registrationIdentity, error) {
	customerIDStr := strconv.FormatInt(otpRecord.CustomerID, 10)

	if sr, err := h.srRepo.GetByID(ctx, requestID); err == nil && sr != nil && sr.Metadata != nil {
		var meta registrationMetadata
		if err := json.Unmarshal([]byte(*sr.Metadata), &meta); err != nil {
			log.Warn(ctx, "registrationIdentityFor: unreadable metadata on request %s: %v", requestID, err)
		} else if meta.Registration != nil && isValidEmail(meta.Registration.UserEmail) {
			identity := *meta.Registration
			if strings.TrimSpace(identity.UserID) == "" {
				identity.UserID = customerIDStr
			}
			if strings.TrimSpace(identity.Realm) == "" {
				identity.Realm = defaultCustomerRealm
			}
			identity.Mobile = strings.TrimSpace(identity.Mobile)
			if identity.Mobile == "" && otpRecord.MobileNumber != nil {
				identity.Mobile = strings.TrimSpace(*otpRecord.MobileNumber)
			}
			return &identity, nil
		}
	} else if err != nil {
		log.Warn(ctx, "registrationIdentityFor: failed to load request %s: %v", requestID, err)
	}

	identity := registrationIdentity{
		UserID: customerIDStr,
		Realm:  defaultCustomerRealm,
	}
	if otpRecord.EmailAddress != nil {
		if e := strings.TrimSpace(*otpRecord.EmailAddress); isValidEmail(e) {
			identity.UserEmail = e
		} else if e != "" {
			log.Warn(ctx, "registrationIdentityFor: e-mail on the OTP record for request %s is not a valid address; ignoring it", requestID)
		}
	}
	if otpRecord.MobileNumber != nil {
		identity.Mobile = strings.TrimSpace(*otpRecord.MobileNumber)
	}
	if lookup, err := h.policyRepo.VerifyCustomerDetails(ctx, otpRecord.CustomerID); err == nil && lookup != nil {
		identity.UserName = lookup.CustomerName
		// No fallback to the stored contact value: the OTP and the login use only
		// the e-mail entered at /customer/verify (matched against customer_contact).
	}
	if identity.UserName == "" {
		identity.UserName = fmt.Sprintf("Customer %d", otpRecord.CustomerID)
	}
	if identity.UserEmail == "" {
		log.Warn(ctx, "registrationIdentityFor: no e-mail on request %s / customer_id=%d; portal login cannot be created", requestID, otpRecord.CustomerID)
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "no valid email address is linked to this customer; the portal login cannot be created",
		}
	}
	return &identity, nil
}

// isValidEmail reports whether s is a bare, well-formed e-mail address.
// Values such as "@" or "NA" exist in the customer data and are rejected by
// role management, so they must not be sent as the Keycloak e-mail.
func isValidEmail(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	addr, err := mail.ParseAddress(s)
	return err == nil && addr.Address == s
}

// duplicateUserRe matches the wording Keycloak / role management use when the
// username or e-mail is already taken ("User exists with same email",
// "already registered", ...).
var duplicateUserRe = regexp.MustCompile(`(?i)already|exist|duplicate|conflict`)

// roleMgmtRefusalCode maps a role-management refusal to the status this API
// answers with: 409 for an already-registered user / e-mail, else 422.
func roleMgmtRefusalCode(err *apiClient.RoleMgmtError) int {
	if err.StatusCode == 409 || duplicateUserRe.MatchString(err.Message) {
		return 409
	}
	return 422
}

// VerifyCustomerOTP handles POST /v1/customer/verify-otp.
//
// Verifying the OTP is what completes registration: the account is created in
// Keycloak (role management, CreatePLICustomerUser) in the same call, so the
// customer can go straight to the IDAM login screen when this returns.
func (h *CustomerHandler) VerifyCustomerOTP(sctx *serverRoute.Context, req VerifyCustomerOTPRequest) (*response.VerifyCustomerOTPResponse, error) {
	otpRecord, err := h.otpRepo.GetActiveOTP(
		sctx.Ctx,
		req.RequestID,
		constants.OTPPurposeCustomerVerification,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "no rows") {
			log.Warn(sctx.Ctx, "VerifyCustomerOTP: no active OTP for request_id=%s (already used, replaced by a resend, or unknown request)", req.RequestID)
			return nil, &apierrors.AppError{
				Code:    422,
				Message: "active OTP not found or already verified",
			}
		}
		log.Error(sctx.Ctx, "VerifyCustomerOTP: failed to fetch active OTP: %v", err)
		return nil, err
	}

	if time.Now().After(otpRecord.ExpiresAt) {
		log.Warn(sctx.Ctx, "VerifyCustomerOTP: OTP expired for request_id=%s otp_id=%v expires_at=%s", req.RequestID, otpRecord.OTPID, otpRecord.ExpiresAt.Format(time.RFC3339))
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "OTP has expired",
		}
	}

	if otpRecord.Attempts >= otpRecord.MaxAttempts {
		log.Warn(sctx.Ctx, "VerifyCustomerOTP: max attempts already reached for request_id=%s otp_id=%v (%d/%d)", req.RequestID, otpRecord.OTPID, otpRecord.Attempts, otpRecord.MaxAttempts)
		_ = h.otpRepo.MarkUsed(sctx.Ctx, otpRecord.OTPID)
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "Maximum OTP attempts exceeded",
		}
	}

	if !utils.CompareOTP(req.OTP, otpRecord.OTPHash) {
		_ = h.otpRepo.IncrementAttempts(sctx.Ctx, otpRecord.OTPID)
		log.Warn(sctx.Ctx, "VerifyCustomerOTP: wrong OTP for request_id=%s otp_id=%v (attempt %d/%d)", req.RequestID, otpRecord.OTPID, otpRecord.Attempts+1, otpRecord.MaxAttempts)
		if otpRecord.Attempts+1 >= otpRecord.MaxAttempts {
			_ = h.otpRepo.MarkUsed(sctx.Ctx, otpRecord.OTPID)
			return nil, &apierrors.AppError{
				Code:    422,
				Message: "Maximum OTP attempts exceeded",
			}
		}
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "Invalid OTP",
		}
	}

	// The OTP is correct. Provision the Keycloak account BEFORE burning it:
	// GetActiveOTP only returns unverified, unused OTPs, so marking it first
	// and then failing at role management would leave the customer holding a
	// valid OTP the service refuses to look at again.
	identity, err := h.registrationIdentityFor(sctx.Ctx, req.RequestID, otpRecord)
	if err != nil {
		return nil, err
	}

	// Pre-flight: check whether this e-mail is already registered for a
	// DIFFERENT customer_id (is_customer_registered = true in customer_contact).
	// If so, Keycloak will refuse with a 409 anyway — but returning our own
	// message here is clearer and avoids leaking Keycloak internals.
	if taken, tErr := h.customerRepo.IsEmailRegisteredByAnotherCustomer(
		sctx.Ctx, otpRecord.CustomerID, identity.UserEmail,
	); tErr != nil {
		log.Error(sctx.Ctx, "VerifyCustomerOTP: email conflict check failed for customer_id=%d: %v", otpRecord.CustomerID, tErr)
		// Non-fatal: log and continue — role management will catch a real duplicate.
	} else if taken {
		log.Warn(sctx.Ctx, "VerifyCustomerOTP: email %s is already registered for another customer; refusing registration for customer_id=%d", identity.UserEmail, otpRecord.CustomerID)
		return nil, &apierrors.AppError{
			Code:    409,
			Message: "This e-mail is already linked to another portal account. Please contact your post office to update your registered e-mail address.",
		}
	}

	if h.roleMgmtClient == nil {
		log.Error(sctx.Ctx, "VerifyCustomerOTP: role management client is not configured")
		return nil, &apierrors.AppError{
			Code:    500,
			Message: "portal login creation is not available right now. Please try again later",
		}
	}

	if _, err := h.roleMgmtClient.CreatePLICustomerUser(
		sctx.Ctx,
		apiClient.CreatePLICustomerUserRequest{
			UserID:       identity.UserID,
			UserName:     identity.UserName,
			UserEmail:    identity.UserEmail,
			Realm:        identity.Realm,
			MobileNumber: identity.Mobile,
		},
	); err != nil {
		// The OTP is deliberately left active: the customer proved the mobile,
		// the failure is on our side, and a retry must not cost them a new OTP.
		log.Error(sctx.Ctx, "VerifyCustomerOTP: CreatePLICustomerUser failed for user_id=%s: %v", identity.UserID, err)

		// Role management (Keycloak) refused - e.g. a user already exists with
		// this e-mail. Its own reason goes back to the customer as-is: a
		// generic "try again later" would send them retrying something that
		// cannot succeed. A duplicate answers 409; any other refusal 422.
		// A 5xx from role management is a failure on their side, not a
		// refusal: it answers 502, still carrying their actual message.
		var rmErr *apiClient.RoleMgmtError
		if errors.As(err, &rmErr) {
			code := roleMgmtRefusalCode(rmErr)
			if rmErr.StatusCode >= 500 {
				code = 502
			}
			log.Warn(sctx.Ctx, "VerifyCustomerOTP: role management refused user_id=%s (upstream status=%d, answering %d): %s", identity.UserID, rmErr.StatusCode, code, rmErr.Message)
			return nil, &apierrors.AppError{
				Code:    code,
				Message: rmErr.Message,
			}
		}
		return nil, &apierrors.AppError{
			Code:    502,
			Message: "could not create your portal login. Please try again in a few minutes",
		}
	}

	// Record that this customer_id now exists in Keycloak. The account is
	// already created, so a failure here is logged and does not fail the
	// registration.
	if err := h.policyRepo.MarkKeycloakRegistered(sctx.Ctx, otpRecord.CustomerID); err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerOTP: failed to flag customer_id=%d as keycloak registered: %v", otpRecord.CustomerID, err)
	}
	if err := h.policyRepo.MarkContactRegistered(sctx.Ctx, otpRecord.CustomerID, identity.UserEmail, identity.Mobile); err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerOTP: failed to flag registered contact for customer_id=%d: %v", otpRecord.CustomerID, err)
	}
	if err := h.policyRepo.MarkAddressRegistered(sctx.Ctx, otpRecord.CustomerID); err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerOTP: failed to flag registered address for customer_id=%d: %v", otpRecord.CustomerID, err)
	}

	if err := h.otpRepo.MarkVerified(sctx.Ctx, otpRecord.OTPID); err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerOTP: failed to mark OTP verified: %v", err)
		return nil, err
	}

	_ = h.otpRepo.MarkUsed(sctx.Ctx, otpRecord.OTPID)

	// Complete the service request
	updatedBy := strconv.FormatInt(otpRecord.CustomerID, 10)
	channel := "Portal"
	transition := &domain.StatusTransitionHistory{
		TransitionID:   uuid.New().String(),
		RequestID:      req.RequestID,
		FromStatus:     strPtr(constants.RequestStatusCreated),
		ToStatus:       constants.RequestStatusCompleted,
		TransitionedBy: updatedBy,
	}
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     req.RequestID,
		ActionType:    "STATUS_CHANGE",
		OldValue:      strPtr(`{"status":"CREATED"}`),
		NewValueJSON:  `{"status":"COMPLETED"}`,
		PerformedByID: updatedBy,
		Channel:       &channel,
		Notes:         strPtr("Customer verification OTP verified and portal login created"),
	}
	_, _ = h.srRepo.UpdateStatus(
		sctx.Ctx,
		req.RequestID,
		constants.RequestStatusCompleted,
		&updatedBy,
		nil,
		transition,
		audit,
	)

	log.Info(sctx.Ctx, "VerifyCustomerOTP: registration completed for customer_id=%s in realm=%s", identity.UserID, identity.Realm)

	return response.NewVerifyCustomerOTPResponse(req.RequestID, otpRecord.CustomerID, true, "customer verified and portal login created successfully"), nil
}

func (h *CustomerHandler) GetCustomerPhoto(sctx *serverRoute.Context, req GetCustomerPhotoRequest) (*response.GetCustomerPhotoResponse, error) {
	if h.docRepo == nil {
		return nil, &apierrors.AppError{Code: 500, Message: "document repository not available"}
	}

	photoBytes, source, err := h.docRepo.DownloadLatestCustomerPhoto(sctx.Ctx, req.CustomerID)
	if err != nil {
		if err.Error() == "no rows in result set" || err.Error() == "no active photo found" {
			return nil, &apierrors.AppError{Code: 404, Message: "photo not found"}
		}
		log.Error(sctx.Ctx, "GetCustomerPhoto: failed to download photo for %d: %v", req.CustomerID, err)
		return nil, &apierrors.AppError{Code: 500, Message: "failed to retrieve photo"}
	}

	if len(photoBytes) == 0 {
		return nil, &apierrors.AppError{Code: 404, Message: "photo is empty"}
	}

	encoded := base64.StdEncoding.EncodeToString(photoBytes)
	return response.NewGetCustomerPhotoResponse(encoded, source), nil
}

func (h *CustomerHandler) DedupByNameAndDOB(sctx *serverRoute.Context, req DedupByNameAndDOBRequest) (*response.DedupByNameAndDOBResponse, error) {
	if req.FirstName == "" {
		return nil, &apierrors.AppError{Code: 400, Message: "first_name is required"}
	}
	if req.DOB == "" {
		return nil, &apierrors.AppError{Code: 400, Message: "dob is required"}
	}

	if _, err := time.Parse("2006-01-02", req.DOB); err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: "date_of_birth format must be YYYY-MM-DD"}
	}

	matches, err := h.dedupRepo.FindDuplicatesByNameAndDOB(sctx.Ctx, req.FirstName, req.LastName, req.DOB)
	if err != nil {
		log.Error(sctx.Ctx, "failed to execute FindDuplicatesByNameAndDOB", "error", err)
		return nil, &apierrors.AppError{Code: 500, Message: "Internal server error during deduplication check"}
	}

	return response.NewDedupByNameAndDOBResponse(matches), nil
}
