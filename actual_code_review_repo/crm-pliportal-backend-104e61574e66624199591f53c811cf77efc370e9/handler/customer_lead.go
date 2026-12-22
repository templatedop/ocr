package handler

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	govalid "gitlab.cept.gov.in/it-2.0-common/n-api-validation"
	govaliderrors "gitlab.cept.gov.in/it-2.0-common/n-api-validation/validation/errors"

	apiClient "customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/utils"
)

// ─────────────────────────────────────────────────────────────────────────────
// Customer lead capture via mobile OTP (migration 047)
//
//	POST /v1/customer/lead/otp/request  — send OTP to a mobile number
//	POST /v1/customer/lead/otp/verify   — verify OTP; on success store details
//	POST /v1/customer/lead              — store details directly (no OTP, migration 048)
//
// No service request / ticket is created. request_id is the only correlation
// handle between the two calls.
// ─────────────────────────────────────────────────────────────────────────────

// RequestCustomerLeadOTPRequest is the body of the OTP request call.
type RequestCustomerLeadOTPRequest struct {
	MobileNumber string `json:"mobile_number" validate:"required,len=10,numeric"`
	UserID       int64  `json:"user_id,omitempty"`
}

// VerifyCustomerLeadOTPRequest is the body of the verify call. The applicant
// details travel with the OTP so they are stored only if the OTP is correct.
type VerifyCustomerLeadOTPRequest struct {
	RequestID          string `json:"request_id" validate:"required,uuid4"`
	OTP                string `json:"otp" validate:"required,len=6,numeric"`
	IsDefencePersonnel *bool  `json:"is_defence_personnel" validate:"required"`
	Gender             string `json:"gender" validate:"required,oneof=MALE FEMALE OTHER"`
	Name               string `json:"name" validate:"required"`
	MobileNumber       string `json:"mobile_number" validate:"required,len=10,numeric"`
	DOB                string `json:"dob" validate:"required"` // YYYY-MM-DD
	Pincode            string `json:"pincode" validate:"required,len=6,numeric"`
	IsRural            *bool  `json:"is_rural" validate:"required"`
	UserID             int64  `json:"user_id,omitempty"`
}

var (
	leadMobileRe  = regexp.MustCompile(`^[6-9][0-9]{9}$`)
	leadPincodeRe = regexp.MustCompile(`^[1-9][0-9]{5}$`)
	leadOTPRe     = regexp.MustCompile(`^[0-9]{6}$`)
	leadNameRe    = regexp.MustCompile(`^[\p{L}][\p{L} .'\-]*$`)
	leadUUIDRe    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-4[0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
)

var (
	_ govalid.Validator = (*RequestCustomerLeadOTPRequest)(nil)
	_ govalid.Validator = (*VerifyCustomerLeadOTPRequest)(nil)
)

func leadErr(typ, path, reason, value string) govaliderrors.ValidationError {
	return govaliderrors.ValidationError{Reason: reason, Path: path, Type: typ, Value: value}
}

// Validate implements govalid.Validator (hand-written; same error shape as the
// generated validators).
func (t *RequestCustomerLeadOTPRequest) Validate() error {
	if t == nil {
		return errors.New("input RequestCustomerLeadOTPRequest is nil")
	}
	const p = "RequestCustomerLeadOTPRequest."
	var errs govaliderrors.ValidationErrors
	if t.MobileNumber == "" {
		errs = append(errs, leadErr("required", p+"MobileNumber", "field MobileNumber is required", t.MobileNumber))
	} else if !leadMobileRe.MatchString(t.MobileNumber) {
		errs = append(errs, leadErr("format", p+"MobileNumber", "field MobileNumber must be a valid 10 digit Indian mobile number", t.MobileNumber))
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// Validate implements govalid.Validator.
func (t *VerifyCustomerLeadOTPRequest) Validate() error {
	if t == nil {
		return errors.New("input VerifyCustomerLeadOTPRequest is nil")
	}
	const p = "VerifyCustomerLeadOTPRequest."
	var errs govaliderrors.ValidationErrors

	if !leadUUIDRe.MatchString(t.RequestID) {
		errs = append(errs, leadErr("uuid4", p+"RequestID", "field RequestID must be a valid UUID v4", t.RequestID))
	}
	if !leadOTPRe.MatchString(t.OTP) {
		errs = append(errs, leadErr("length", p+"OTP", "field OTP must be exactly 6 digits", t.OTP))
	}
	if t.IsDefencePersonnel == nil {
		errs = append(errs, leadErr("required", p+"IsDefencePersonnel", "field IsDefencePersonnel is required", ""))
	}
	if t.IsRural == nil {
		errs = append(errs, leadErr("required", p+"IsRural", "field IsRural is required", ""))
	}
	switch t.Gender {
	case "MALE", "FEMALE", "OTHER":
	default:
		errs = append(errs, leadErr("oneof", p+"Gender", "field Gender must be one of MALE FEMALE OTHER", t.Gender))
	}
	name := strings.TrimSpace(t.Name)
	if n := utf8.RuneCountInString(name); n < 2 || n > 100 || !leadNameRe.MatchString(name) {
		errs = append(errs, leadErr("format", p+"Name", "field Name must be 2 to 100 letters (spaces, . ' - allowed)", t.Name))
	}
	if !leadMobileRe.MatchString(t.MobileNumber) {
		errs = append(errs, leadErr("format", p+"MobileNumber", "field MobileNumber must be a valid 10 digit Indian mobile number", t.MobileNumber))
	}
	if !leadPincodeRe.MatchString(t.Pincode) {
		errs = append(errs, leadErr("format", p+"Pincode", "field Pincode must be a valid 6 digit pincode", t.Pincode))
	}
	if _, err := parseLeadDOB(t.DOB); err != nil {
		errs = append(errs, leadErr("format", p+"DOB", err.Error(), t.DOB))
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

// CreateCustomerLeadRequest is the body of POST /v1/customer/lead: the applicant
// details stored directly, without a mobile OTP.
type CreateCustomerLeadRequest struct {
	IsDefencePersonnel *bool  `json:"is_defence_personnel" validate:"required"`
	Gender             string `json:"gender" validate:"required,oneof=MALE FEMALE OTHER"`
	Name               string `json:"name" validate:"required"`
	MobileNumber       string `json:"mobile_number" validate:"required,len=10,numeric"`
	DOB                string `json:"dob" validate:"required"` // YYYY-MM-DD
	Pincode            string `json:"pincode" validate:"required,len=6,numeric"`
	IsRural            *bool  `json:"is_rural" validate:"required"`
	CreatedBy          string `json:"created_by,omitempty"`
}

var _ govalid.Validator = (*CreateCustomerLeadRequest)(nil)

// Validate implements govalid.Validator.
func (t *CreateCustomerLeadRequest) Validate() error {
	if t == nil {
		return errors.New("input CreateCustomerLeadRequest is nil")
	}
	const p = "CreateCustomerLeadRequest."
	var errs govaliderrors.ValidationErrors

	if t.IsDefencePersonnel == nil {
		errs = append(errs, leadErr("required", p+"IsDefencePersonnel", "field IsDefencePersonnel is required", ""))
	}
	if t.IsRural == nil {
		errs = append(errs, leadErr("required", p+"IsRural", "field IsRural is required", ""))
	}
	switch t.Gender {
	case "MALE", "FEMALE", "OTHER":
	default:
		errs = append(errs, leadErr("oneof", p+"Gender", "field Gender must be one of MALE FEMALE OTHER", t.Gender))
	}
	name := strings.TrimSpace(t.Name)
	if n := utf8.RuneCountInString(name); n < 2 || n > 100 || !leadNameRe.MatchString(name) {
		errs = append(errs, leadErr("format", p+"Name", "field Name must be 2 to 100 letters (spaces, . ' - allowed)", t.Name))
	}
	if !leadMobileRe.MatchString(t.MobileNumber) {
		errs = append(errs, leadErr("format", p+"MobileNumber", "field MobileNumber must be a valid 10 digit Indian mobile number", t.MobileNumber))
	}
	if !leadPincodeRe.MatchString(t.Pincode) {
		errs = append(errs, leadErr("format", p+"Pincode", "field Pincode must be a valid 6 digit pincode", t.Pincode))
	}
	if _, err := parseLeadDOB(t.DOB); err != nil {
		errs = append(errs, leadErr("format", p+"DOB", err.Error(), t.DOB))
	}

	if len(errs) > 0 {
		return errs
	}
	return nil
}

// parseLeadDOB parses YYYY-MM-DD and rejects future / implausibly old dates.
func parseLeadDOB(s string) (time.Time, error) {
	dob, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, errors.New("field DOB must be a valid date in YYYY-MM-DD format")
	}
	if err := validateDOBRange(dob); err != nil {
		return time.Time{}, errors.New("field DOB is out of the allowed range: " + err.Error())
	}
	return dob, nil
}

// leadOTPSMSFormat is the SMS text for the lead OTP. INTERIM: it is the exact
// wording of the approved BIMA SEWA registration template
// (constants.TemplateBimaSewaRegistrationOTP, same as handler/customer.go);
// DLT drops messages that do not match a registered template. Args: name, OTP.
// Change this together with constants.TemplateCustomerLeadOTP.
const leadOTPSMSFormat = "Dear %s, OTP to complete your registration on BIMA SEWA PORTAL is %s. OTP is valid for 15 minutes. Please do not share it with anyone - INDIAPOST"

// CustomerLeadHandler serves the lead-capture OTP endpoints.
type CustomerLeadHandler struct {
	*serverHandler.Base

	leadRepo  *repo.CustomerLeadRepository
	smsClient *apiClient.SMSClient
	cfg       *config.Config
}

func NewCustomerLeadHandler(
	leadRepo *repo.CustomerLeadRepository,
	smsClient *apiClient.SMSClient,
	cfg *config.Config,
) *CustomerLeadHandler {
	base := serverHandler.New("CustomerLead").
		SetPrefix("/v1").
		AddPrefix("")
	return &CustomerLeadHandler{
		Base:      base,
		leadRepo:  leadRepo,
		smsClient: smsClient,
		cfg:       cfg,
	}
}

func (h *CustomerLeadHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/customer/lead/otp/request", h.RequestCustomerLeadOTP).Name("Request OTP for customer lead capture").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cp/customer/lead/otp/request", h.RequestCustomerLeadOTP).Name("Request OTP for customer lead capture (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/ap/customer/lead/otp/request", h.RequestCustomerLeadOTP).Name("Request OTP for customer lead capture (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cg/customer/lead/otp/request", h.RequestCustomerLeadOTP).Name("Request OTP for customer lead capture (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/customer/lead/otp/verify", h.VerifyCustomerLeadOTP).Name("Verify OTP and capture customer lead").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.POST("/cp/customer/lead/otp/verify", h.VerifyCustomerLeadOTP).Name("Verify OTP and capture customer lead (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.POST("/ap/customer/lead/otp/verify", h.VerifyCustomerLeadOTP).Name("Verify OTP and capture customer lead (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.POST("/cg/customer/lead/otp/verify", h.VerifyCustomerLeadOTP).Name("Verify OTP and capture customer lead (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.POST("/customer/lead", h.CreateCustomerLead).Name("Capture customer lead (no OTP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10"),
		serverRoute.POST("/cp/customer/lead", h.CreateCustomerLead).Name("Capture customer lead (no OTP) (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10"),
		serverRoute.POST("/ap/customer/lead", h.CreateCustomerLead).Name("Capture customer lead (no OTP) (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10"),
		serverRoute.POST("/cg/customer/lead", h.CreateCustomerLead).Name("Capture customer lead (no OTP) (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10"),
		serverRoute.POST("/crm/customer/lead", h.CreateCustomerLead).Name("Capture customer lead (no OTP) (CRM)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("10"),
	}
}

// RequestCustomerLeadOTP handles POST /customer/lead/otp/request.
// Generates an OTP, stores its hash and SMSes it. No service request is created.
func (h *CustomerLeadHandler) RequestCustomerLeadOTP(
	sctx *serverRoute.Context,
	req RequestCustomerLeadOTPRequest,
) (*resp.RequestCustomerLeadOTPResponse, error) {

	masked := maskLeadMobile(req.MobileNumber)
	log.Info(sctx.Ctx, "RequestCustomerLeadOTP: mobile=%s", masked)

	// Step 1: generate the OTP (HMAC hash only is ever stored).
	secret, err := h.otpSecret()
	if err != nil {
		log.Error(sctx.Ctx, "RequestCustomerLeadOTP: %v", err)
		return nil, &apierrors.AppError{Code: 500, Message: "OTP service is not configured"}
	}
	otp, err := utils.GenerateOTP()
	if err != nil {
		return nil, fmt.Errorf("generate OTP: %w", err)
	}
	requestID := uuid.New().String()
	rec := &domain.LeadOTP{
		OTPID:        uuid.New().String(),
		RequestID:    requestID,
		MobileNumber: req.MobileNumber,
		OTPHash:      utils.HashOTPHMAC(secret, requestID, otp),
		MaxAttempts:  constants.OTPMaxAttempts,
		ExpiresAt:    time.Now().Add(constants.OTPValidity),
	}

	// Step 2: rate limit + store atomically. The cooldown (stops rapid re-sends)
	// and the window limit (stops SMS bombing of one number) are checked under a
	// per-mobile lock, so concurrent requests cannot slip past them.
	outcome, err := h.leadRepo.CreateOTPRateLimited(
		sctx.Ctx, rec,
		constants.OTPResendCooldown,
		constants.LeadOTPRequestWindow,
		constants.LeadOTPMaxRequests,
	)
	if err != nil {
		log.Error(sctx.Ctx, "RequestCustomerLeadOTP: create OTP failed: %v", err)
		return nil, err
	}
	switch outcome {
	case domain.LeadOTPCooldown:
		return nil, &apierrors.AppError{
			Code:    429,
			Message: fmt.Sprintf("Please wait %d seconds before requesting another OTP", int(constants.OTPResendCooldown.Seconds())),
		}
	case domain.LeadOTPRateLimited:
		return nil, &apierrors.AppError{
			Code:    429,
			Message: "Too many OTP requests. Please try again later",
		}
	}

	// Step 3: send SMS. If it fails, burn the OTP so nothing usable is left.
	// The name is not known before verification, so the template's name variable
	// carries a generic salutation.
	message := fmt.Sprintf(leadOTPSMSFormat, "Customer", otp)
	if err := h.smsClient.SendSMS(
		sctx.Ctx, req.MobileNumber, message, constants.TemplateCustomerLeadOTP,
	); err != nil {
		log.Error(sctx.Ctx, "RequestCustomerLeadOTP: SMS failed for %s: %v", masked, err)
		_ = h.leadRepo.MarkOTPUsed(sctx.Ctx, rec.RequestID)
		return nil, &apierrors.AppError{Code: 502, Message: "Unable to send OTP. Please try again"}
	}

	log.Info(sctx.Ctx, "RequestCustomerLeadOTP: OTP sent RequestID=%s", rec.RequestID)

	return &resp.RequestCustomerLeadOTPResponse{
		RequestID:      rec.RequestID,
		OTPReferenceID: rec.OTPID,
		ExpiresAt:      rec.ExpiresAt,
	}, nil
}

// VerifyCustomerLeadOTP handles POST /customer/lead/otp/verify.
// On a correct OTP the applicant details are inserted; otherwise nothing is stored.
func (h *CustomerLeadHandler) VerifyCustomerLeadOTP(
	sctx *serverRoute.Context,
	req VerifyCustomerLeadOTPRequest,
) (*resp.VerifyCustomerLeadOTPResponse, error) {

	log.Info(sctx.Ctx, "VerifyCustomerLeadOTP: request=%s", req.RequestID)

	// Validate() already ran; parsing again cannot fail but we still check.
	dob, err := parseLeadDOB(req.DOB)
	if err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: err.Error()}
	}

	lead := &domain.CustomerLead{
		LeadID:             uuid.New().String(),
		RequestID:          req.RequestID,
		IsDefencePersonnel: *req.IsDefencePersonnel,
		Gender:             req.Gender,
		Name:               strings.TrimSpace(req.Name),
		MobileNumber:       req.MobileNumber,
		DOB:                dob,
		Pincode:            req.Pincode,
		IsRural:            *req.IsRural,
	}

	secret, err := h.otpSecret()
	if err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerLeadOTP: %v", err)
		return nil, &apierrors.AppError{Code: 500, Message: "OTP service is not configured"}
	}

	result, err := h.leadRepo.VerifyAndCreateLead(sctx.Ctx, req.OTP, secret, lead)
	if err != nil {
		log.Error(sctx.Ctx, "VerifyCustomerLeadOTP: request=%s failed: %v", req.RequestID, err)
		return nil, err
	}

	switch result.Outcome {
	case domain.LeadVerified:
		log.Info(sctx.Ctx, "VerifyCustomerLeadOTP: lead created LeadID=%s RequestID=%s", result.LeadID, req.RequestID)
		return &resp.VerifyCustomerLeadOTPResponse{
			RequestID: req.RequestID,
			Verified:  true,
			LeadID:    result.LeadID,
			Message:   "OTP verified successfully",
		}, nil
	case domain.LeadOTPNotFound:
		return nil, &apierrors.AppError{Code: 404, Message: "Request not found"}
	case domain.LeadOTPExpired:
		return nil, &apierrors.AppError{Code: 422, Message: "OTP has expired or has already been used"}
	case domain.LeadMobileMismatch:
		return nil, &apierrors.AppError{Code: 422, Message: "Mobile number does not match the OTP request"}
	case domain.LeadOTPLocked:
		return nil, &apierrors.AppError{Code: 422, Message: "Maximum OTP attempts exceeded"}
	case domain.LeadOTPInvalid:
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("Invalid OTP. %d attempt(s) left", result.AttemptsLeft),
		}
	default:
		return nil, fmt.Errorf("unexpected lead verify outcome %q", result.Outcome)
	}
}

// CreateCustomerLead handles POST /customer/lead.
// Stores the applicant details directly; no OTP and no service request.
func (h *CustomerLeadHandler) CreateCustomerLead(
	sctx *serverRoute.Context,
	req CreateCustomerLeadRequest,
) (*resp.CreateCustomerLeadResponse, error) {

	log.Info(sctx.Ctx, "CreateCustomerLead: mobile=%s", maskLeadMobile(req.MobileNumber))

	// Validate() already ran; parsing again cannot fail but we still check.
	dob, err := parseLeadDOB(req.DOB)
	if err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: err.Error()}
	}

	lead := &domain.CustomerLead{
		LeadID:             uuid.New().String(),
		IsDefencePersonnel: *req.IsDefencePersonnel,
		Gender:             req.Gender,
		Name:               strings.TrimSpace(req.Name),
		MobileNumber:       req.MobileNumber,
		DOB:                dob,
		Pincode:            req.Pincode,
		IsRural:            *req.IsRural,
	}

	if err := h.leadRepo.CreateLead(sctx.Ctx, lead); err != nil {
		log.Error(sctx.Ctx, "CreateCustomerLead: insert failed: %v", err)
		return nil, err
	}

	log.Info(sctx.Ctx, "CreateCustomerLead: lead created LeadID=%s", lead.LeadID)
	return &resp.CreateCustomerLeadResponse{
		LeadID:  lead.LeadID,
		Message: "Lead captured successfully",
	}, nil
}

// otpSecret loads the server-side HMAC secret (config key otp.hmac_secret).
// It fails closed: an empty or short secret is never used.
func (h *CustomerLeadHandler) otpSecret() ([]byte, error) {
	s := strings.TrimSpace(h.cfg.GetString("otp.hmac_secret"))
	if len(s) < utils.MinOTPHMACSecretLen {
		return nil, fmt.Errorf("config otp.hmac_secret must be at least %d characters", utils.MinOTPHMACSecretLen)
	}
	return []byte(s), nil
}

// maskLeadMobile returns 98XXXXXX29 style text for logs (never log full numbers).
func maskLeadMobile(m string) string {
	if len(m) != 10 {
		return "XXXXXXXXXX"
	}
	return m[:2] + "XXXXXX" + m[8:]
}
