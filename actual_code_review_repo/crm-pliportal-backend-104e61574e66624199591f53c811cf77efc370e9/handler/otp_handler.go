package handler

import (
	"context"
	"errors"
	"fmt"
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

	"customer-service/activities"
	apiClient "customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	"customer-service/repo/postgres"
	repo "customer-service/repo/postgres"
	"customer-service/utils"
	"customer-service/workflows"
)

// PolicyMappingHandler handles Policy Management callbacks after policy issue.
type OtpHandler struct {
	*serverHandler.Base

	policyRepo *repo.PolicyLookupRepository
	custRepo   *repo.CustomerRepository
	srRepo     *repo.ServiceRequestRepository
	otpRepo    *postgres.OTPRepository
	smsClient  *apiClient.SMSClient
	mailClient *apiClient.MailClient
	tc         client.Client
	cfg        *config.Config
}

func NewOtpHandler(
	policyRepo *repo.PolicyLookupRepository,
	custRepo *repo.CustomerRepository,
	srRepo *repo.ServiceRequestRepository,
	otpRepo *postgres.OTPRepository,
	smsClient *apiClient.SMSClient,
	mailClient *apiClient.MailClient,
	tc client.Client,
	cfg *config.Config) *OtpHandler {
	base := serverHandler.New("PolicyMapping").
		SetPrefix("/v1").
		AddPrefix("")
	return &OtpHandler{
		Base:       base,
		policyRepo: policyRepo,
		custRepo:   custRepo,
		srRepo:     srRepo,
		otpRepo:    otpRepo,
		smsClient:  smsClient,
		mailClient: mailClient,
		tc:         tc,
		cfg:        cfg,
	}
}

func (h *OtpHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		// Verify the OTP of a running workflow. Used by the manual mobile / email
		// change journeys to verify the NEW contact at indexing.
		serverRoute.POST("/nfs/otp/:request_id/verify-otp", h.VerifyOTP).Name("Verify OTP").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cp/nfs/otp/:request_id/verify-otp", h.VerifyOTP).Name("Verify OTP (CP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/ap/nfs/otp/:request_id/verify-otp", h.VerifyOTP).Name("Verify OTP (AP)").UserId("updated_by").
			RateLimit("5"),
		serverRoute.POST("/cg/nfs/otp/:request_id/verify-otp", h.VerifyOTP).Name("Verify OTP (CG)").UserId("updated_by").
			RateLimit("5"),
		// Resend the current OTP of a running workflow (mobile / email change,
		// billing change, assignment, name change, customer search). Needed when
		// the first OTP never arrived, e.g. a mail gateway failure.
		serverRoute.POST("/nfs/otp/:request_id/resend-otp", h.ResendOTP).Name("Resend OTP").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cp/nfs/otp/:request_id/resend-otp", h.ResendOTP).Name("Resend OTP (CP)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/ap/nfs/otp/:request_id/resend-otp", h.ResendOTP).Name("Resend OTP (AP)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cg/nfs/otp/:request_id/resend-otp", h.ResendOTP).Name("Resend OTP (CG)").UserId("updated_by").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),

		// Generic OTP
		serverRoute.POST("/otp/send", h.SendGenericOTP).Name("Send Generic OTP").UserId("user_id").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cp/otp/send", h.SendGenericOTP).Name("Send Generic OTP (CP)").UserId("user_id").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/ap/otp/send", h.SendGenericOTP).Name("Send Generic OTP (AP)").UserId("user_id").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/cg/otp/send", h.SendGenericOTP).Name("Send Generic OTP (CG)").UserId("user_id").
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/otp/verify", h.VerifyGenericOTP).Name("Verify Generic OTP").UserId("user_id").
			RateLimit("5"),
		serverRoute.POST("/cp/otp/verify", h.VerifyGenericOTP).Name("Verify Generic OTP (CP)").UserId("user_id").
			RateLimit("5"),
		serverRoute.POST("/ap/otp/verify", h.VerifyGenericOTP).Name("Verify Generic OTP (AP)").UserId("user_id").
			RateLimit("5"),
		serverRoute.POST("/cg/otp/verify", h.VerifyGenericOTP).Name("Verify Generic OTP (CG)").UserId("user_id").
			RateLimit("5"),
	}
}

func (h *OtpHandler) createOTP(
	sctx *serverRoute.Context,
	requestID string,
	customerID int64,
	deliveryType string,
	purpose string,
	mobile *string,
	email *string,
) (*domain.OTPVerification, string, error) {

	//------------------------------------------------------------------
	// Validate OTP generation rules
	//------------------------------------------------------------------

	if err := h.validateOTPGeneration(
		sctx.Ctx,
		requestID,
	); err != nil {
		return nil, "", err
	}

	//------------------------------------------------------------------
	// Generate OTP
	//------------------------------------------------------------------

	otp, err := utils.GenerateOTP()
	if err != nil {
		return nil, "", fmt.Errorf(
			"generate OTP: %w",
			err,
		)
	}

	hash := utils.HashOTP(otp)

	//------------------------------------------------------------------
	// Invalidate previous OTPs
	//------------------------------------------------------------------

	if err := h.otpRepo.InvalidateActiveOTPs(
		sctx.Ctx,
		requestID,
	); err != nil {

		return nil, "", fmt.Errorf(
			"invalidate active OTPs: %w",
			err,
		)
	}

	//------------------------------------------------------------------
	// Create OTP Record
	//------------------------------------------------------------------

	otpRecord := &domain.OTPVerification{
		OTPID:        uuid.New().String(),
		RequestID:    requestID,
		CustomerID:   customerID,
		OTPHash:      hash,
		DeliveryType: deliveryType,
		Purpose:      purpose,
		MobileNumber: mobile,
		EmailAddress: email,
		Attempts:     0,
		MaxAttempts:  constants.OTPMaxAttempts,
		IsVerified:   false,
		IsUsed:       false,
		ExpiresAt:    time.Now().Add(constants.OTPValidity),
		CreatedBy:    customerID,
	}

	//------------------------------------------------------------------
	// Save
	//------------------------------------------------------------------

	if err := h.otpRepo.CreateOTP(
		sctx.Ctx,
		otpRecord,
	); err != nil {

		return nil, "", fmt.Errorf(
			"create OTP: %w",
			err,
		)
	}

	return otpRecord, otp, nil
}

func (h *OtpHandler) validateOTPGeneration(
	ctx context.Context,
	requestID string,
) error {

	//------------------------------------------------------------------
	// Maximum OTP Generation Check
	//------------------------------------------------------------------

	count, err := h.otpRepo.CountActiveOTPGenerations(
		ctx,
		requestID,
	)
	if err != nil {
		return fmt.Errorf(
			"count OTP generations: %w",
			err,
		)
	}

	if count >= constants.MaxOTPGenerations {

		return &apierrors.AppError{
			Code: 429, //// Too Many Requests
			Message: fmt.Sprintf(
				"Maximum OTP generation limit (%d) reached. Please try again after the current OTP expires.",
				constants.MaxOTPGenerations,
			),
		}
	}

	//------------------------------------------------------------------
	// Cooldown Check
	//------------------------------------------------------------------

	latestOTP, err := h.otpRepo.GetLatestSuccessfulOTP(
		ctx,
		requestID,
	)

	// Ignore ErrNoRows.
	if err == nil {

		elapsed := time.Since(latestOTP.CreatedAt)

		if elapsed < constants.OTPResendCooldown {

			remaining := int(
				(constants.OTPResendCooldown - elapsed).Seconds(),
			)

			return &apierrors.AppError{
				Code: 429, // Too Many Requests
				Message: fmt.Sprintf(
					"Please wait %d seconds before requesting another OTP.",
					remaining,
				),
			}
		}
	}

	return nil
}

// VerifyOTPRequest is the generic request used to verify an OTP for any
// customer service request (Name, Mobile, Email, Address, etc.).
// TxnID is optional. For Aadhaar-based flows, the workflow resolves the
// transaction internally and the client does not need to provide it.
func (h *OtpHandler) VerifyOTP(
	sctx *serverRoute.Context,
	req VerifyOTPRequest,
) (*resp.VerifyOTPResponse, error) {

	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "VerifyNameOTP: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{
				Code:    404,
				Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx,
			"VerifyNameOTP: failed to fetch request %s: %v",
			req.RequestID,
			err,
		)
		return nil, err
	}

	if sr.Status != "CREATED" {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("OTP verification not allowed for request in status %s", sr.Status),
		}
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "VerifyNameOTP: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	otpPayload := workflows.OTPSignalPayload{
		OTP:            req.OTPCode,
		OTPReferenceID: req.TxnID,
		CustomerID:     sr.CustomerID,
		// channel=IMS → IMS user from the payload; CP / others → customer id.
		UpdatedBy: resolveUpdatedBy(sr.Channel, req.UpdatedBy, sr.CustomerID),
	}

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   wfID,
		RunID:        wfRunID,
		UpdateName:   workflows.UpdateSubmitOTP,
		Args:         []interface{}{otpPayload},
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	if err != nil {
		log.Error(sctx.Ctx, "VerifyNameOTP: failed to submit OTP update to workflow %s: %v", wfID, err)
		return nil, err
	}

	var updateResult bool
	if err := updateHandle.Get(sctx.Ctx, &updateResult); err != nil {
		log.Error(sctx.Ctx, "VerifyNameOTP: OTP verification failed in workflow %s: %v", wfID, err)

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

	log.Info(sctx.Ctx, "VerifyNameOTP: OTP successfully verified in WF-NFS-003 %s for request %s", wfID, req.RequestID)
	return resp.NewVerifyOTPResponse(
		sr.RequestID,
		sr.TicketNumber,
		"IN_PROGRESS",
	), nil
}

func (h *OtpHandler) ResendOTP(
	sctx *serverRoute.Context,
	req ResendOTPRequest,
) (*resp.ResendOTPResponse, error) {

	//---------------------------------------------------------
	// Load Service Request
	//---------------------------------------------------------

	sr, err := h.srRepo.GetByID(
		sctx.Ctx,
		req.RequestID,
	)
	if err != nil {

		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{
				Code: 404,
				Message: fmt.Sprintf(
					"request not found: %s",
					req.RequestID,
				),
			}
		}

		return nil, err
	}

	//---------------------------------------------------------
	// Request must still be active
	//---------------------------------------------------------

	if sr.Status != constants.RequestStatusCreated {

		return nil, &apierrors.AppError{
			Code: 422,
			Message: fmt.Sprintf(
				"OTP resend is not allowed for request status %s",
				sr.Status,
			),
		}
	}

	//---------------------------------------------------------
	// Dispatch
	//---------------------------------------------------------

	switch sr.RequestType {

	case constants.RequestTypeCustomerSearch:

		return h.resendCustomerSearchOTP(
			sctx,
			sr,
		)

	case constants.RequestTypeNameChange:
		if strings.EqualFold(strings.TrimSpace(sr.AuthMethod), "AADHAAR") {
			return h.resendWorkflowOTP(
				sctx,
				sr,
			)
		}

		return h.resendNameChangeOTP(
			sctx,
			sr,
		)

	case constants.RequestTypeAddressChange,
		constants.RequestTypeBankDetailChange,
		constants.RequestTypeMergeCustomerID,
		constants.RequestTypeUnmergeCustomerID:

		return h.resendWorkflowOTP(
			sctx,
			sr,
		)

	case constants.RequestTypeMobileChange:

		return h.resendWorkflowOTP(
			sctx,
			sr,
		)

	case constants.RequestTypeEmailChange:

		return h.resendWorkflowOTP(
			sctx,
			sr,
		)

	case constants.RequestTypeBillingMethodChange,
		constants.RequestTypeBillingFrequencyChange,
		constants.RequestTypePolicyAssignment:
		// Billing change 2FA (migration 044) and policy assignment 2FA
		// (migration 045): the workflow owns both internal OTPs (mobile, then
		// email) and serves the shared resend_otp update.
		return h.resendWorkflowOTP(
			sctx,
			sr,
		)

	default:

		return nil, &apierrors.AppError{
			Code:    422,
			Message: "OTP resend is not supported for this request type",
		}
	}
}

func (h *OtpHandler) resendWorkflowOTP(
	sctx *serverRoute.Context,
	sr *domain.ServiceRequest,
) (*resp.ResendOTPResponse, error) {

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, sr.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "ResendOTP: failed to get workflow state for %s: %v", sr.RequestID, err)
		return nil, err
	}

	updateHandle, err := h.tc.UpdateWorkflow(sctx.Ctx, client.UpdateWorkflowOptions{
		WorkflowID:   wfID,
		RunID:        wfRunID,
		UpdateName:   workflows.UpdateResendOTP,
		WaitForStage: client.WorkflowUpdateStageCompleted,
	})
	if err != nil {
		log.Error(sctx.Ctx, "ResendOTP: failed to request resend in workflow %s: %v", wfID, err)
		if strings.Contains(err.Error(), "unknown update") {
			return nil, &apierrors.AppError{Code: 422, Message: "OTP resend is not allowed at this stage"}
		}
		return nil, err
	}

	var result activities.OTPRequestResult
	if err := updateHandle.Get(sctx.Ctx, &result); err != nil {
		log.Error(sctx.Ctx, "ResendOTP: workflow resend failed %s: %v", wfID, err)

		errMsg := err.Error()
		if strings.Contains(errMsg, "Maximum OTP generation limit") ||
			strings.Contains(errMsg, "Please wait") {
			return nil, &apierrors.AppError{Code: 429, Message: errMsg}
		}
		if strings.Contains(errMsg, "OTP verification closed") {
			return nil, &apierrors.AppError{Code: 422, Message: "OTP resend is not allowed at this stage"}
		}

		return nil, &apierrors.AppError{Code: 400, Message: "OTP resend failed. Please try again."}
	}

	return &resp.ResendOTPResponse{
		RequestID:      sr.RequestID,
		OTPReferenceID: result.OTPReferenceID,
		ExpiresAt:      result.ExpiresAt,
		Message:        "OTP resent successfully",
	}, nil
}

// ---------------------------------------------------------------------------
// resendCustomerSearchOTP resends OTP for customer search request.
// Uses common createOTP() framework.
// ---------------------------------------------------------------------------
func (h *OtpHandler) resendCustomerSearchOTP(
	sctx *serverRoute.Context,
	sr *domain.ServiceRequest,
) (*resp.ResendOTPResponse, error) {

	log.Info(
		sctx.Ctx,
		"resendCustomerSearchOTP request=%s customer=%d",
		sr.RequestID,
		sr.CustomerID,
	)

	//------------------------------------------------------------------
	// Step 1 : Fetch Customer Details
	//------------------------------------------------------------------

	customer, err := h.custRepo.FindByCustomerIDWithDetails(
		sctx.Ctx,
		sr.CustomerID,
	)

	if err != nil {
		log.Error(
			sctx.Ctx,
			"resendCustomerSearchOTP: failed to fetch customer details: %v",
			err,
		)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Customer %d not found or not active", sr.CustomerID)}
		}

		return nil, err
	}

	if customer.Mobile == "" {
		return nil, fmt.Errorf(
			"registered mobile number not found",
		)
	}

	//------------------------------------------------------------------
	// Step 2 : Create OTP
	//------------------------------------------------------------------

	if err := h.otpRepo.ExpireActiveOTPs(
		sctx.Ctx,
		sr.RequestID,
		"NEW_MOBILE", // or EXISTING_MOBILE / EXISTING_EMAIL / NEW_EMAIL
	); err != nil {
		return nil, err
	}

	otpRecord, otp, err := h.createOTP(
		sctx,
		sr.RequestID,
		sr.CustomerID,
		constants.OTPDeliverySMS,
		constants.OTPPurposeCustomerSearch,
		&customer.Mobile,
		nil,
	)

	if err != nil {
		return nil, err
	}

	//------------------------------------------------------------------
	// Step 3 : Send SMS
	//------------------------------------------------------------------

	customerName := getFullName(customer)

	templateID := constants.TemplateBimaSewaRegistrationOTP
	if constants.TemplateCustomerSearchOTP != "" && constants.TemplateCustomerSearchOTP != constants.TemplatePlaceholder {
		templateID = constants.TemplateCustomerSearchOTP
	}

	message := fmt.Sprintf(
		"Dear %s, OTP to complete your registration on BIMA SEWA PORTAL is %s. OTP is valid for 15 minutes. Please do not share it with anyone - INDIAPOST",
		customerName,
		otp,
	)

	if h.smsClient != nil && customer.Mobile != "" {
		if err := h.smsClient.SendSMS(
			sctx.Ctx,
			customer.Mobile,
			message,
			templateID,
		); err != nil {
			log.Warn(
				sctx.Ctx,
				"resendCustomerSearchOTP: failed to send SMS: %v",
				err,
			)
		} else {
			log.Info(
				sctx.Ctx,
				"resendCustomerSearchOTP: SMS sent successfully. Mobile=%s RequestID=%s OTPID=%s",
				customer.Mobile,
				sr.RequestID,
				otpRecord.OTPID,
			)
		}
	}

	//------------------------------------------------------------------
	// Step 4 : Response
	//------------------------------------------------------------------

	log.Info(
		sctx.Ctx,
		"resendCustomerSearchOTP completed request=%s OTPID=%s",
		sr.RequestID,
		otpRecord.OTPID,
	)

	return &resp.ResendOTPResponse{
		RequestID:      sr.RequestID,
		OTPReferenceID: otpRecord.OTPID,
		ExpiresAt:      otpRecord.ExpiresAt,
		Message:        "OTP resent successfully",
	}, nil
}

// ---------------------------------------------------------------------------
// resendNameChangeOTP resends OTP for name change request.
// Uses registered mobile verification.
// ---------------------------------------------------------------------------
func (h *OtpHandler) resendNameChangeOTP(
	sctx *serverRoute.Context,
	sr *domain.ServiceRequest,
) (*resp.ResendOTPResponse, error) {

	log.Info(
		sctx.Ctx,
		"resendNameChangeOTP request=%s customer=%d",
		sr.RequestID,
		sr.CustomerID,
	)

	//------------------------------------------------------------------
	// Step 1 : Fetch Customer Details
	//------------------------------------------------------------------

	customer, err := h.custRepo.FindByCustomerIDWithDetails(
		sctx.Ctx,
		sr.CustomerID,
	)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Customer %d not found or not active", sr.CustomerID)}
		}
		return nil, fmt.Errorf(
			"fetch customer details: %w",
			err,
		)
	}

	if customer.Mobile == "" {
		return nil, fmt.Errorf(
			"registered mobile number not found",
		)
	}

	//------------------------------------------------------------------
	// Step 2 : Create OTP
	//------------------------------------------------------------------

	if err := h.otpRepo.ExpireActiveOTPs(
		sctx.Ctx,
		sr.RequestID,
		"NEW_MOBILE", // or EXISTING_MOBILE / EXISTING_EMAIL / NEW_EMAIL
	); err != nil {
		return nil, err
	}

	otpRecord, otp, err := h.createOTP(
		sctx,
		sr.RequestID,
		sr.CustomerID,
		constants.OTPDeliverySMS,
		"EXISTING_MOBILE",
		&customer.Mobile,
		nil,
	)

	if err != nil {
		return nil, err
	}

	//------------------------------------------------------------------
	// Step 3 : Send SMS
	//------------------------------------------------------------------

	customerName := getFullName(customer)

	message := fmt.Sprintf(
		"Dear %s, %s is the OTP to change your name in PLI records, valid for 15 minutes. Do not share it with anyone. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
		customerName,
		otp,
	)

	if err := h.smsClient.SendSMS(
		sctx.Ctx,
		customer.Mobile,
		message,
		constants.TemplateMobileChangeOTP,
	); err != nil {

		return nil, fmt.Errorf(
			"send name change OTP SMS: %w",
			err,
		)
	}

	//------------------------------------------------------------------
	// Step 4 : Response
	//------------------------------------------------------------------

	return &resp.ResendOTPResponse{
		RequestID:      sr.RequestID,
		OTPReferenceID: otpRecord.OTPID,
		ExpiresAt:      otpRecord.ExpiresAt,
		Message:        "Name change OTP resent successfully",
	}, nil
}

// ─────────────────────────────────────────────────────────────────────────────
// Generic OTP — Send & Verify by Mobile Number
// ─────────────────────────────────────────────────────────────────────────────

// SendGenericOTP handles POST /v1/otp/send and POST /v1/otp/request-otp.
// Generates and sends an OTP to the given mobile number. Uses the approved
// DLT registration template so messages pass the SMS gateway.
func (h *OtpHandler) SendGenericOTP(
	sctx *serverRoute.Context,
	req GenericSendOTPRequest,
) (*resp.GenericSendOTPResponse, error) {

	mobile := strings.TrimSpace(req.MobileNumber)

	if len(mobile) != 10 || !isNumeric(mobile) {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "mobile_number is required and must be a 10-digit number",
		}
	}

	log.Info(sctx.Ctx, "SendGenericOTP: mobile=%s", maskMobile(mobile))

	// Step 1: Check if customer exists in DB by mobile (optional lookup)
	var (
		customerID    int64
		customerIDPtr *int64
		customerName  = "Customer"
	)

	cid, err := h.custRepo.GetCustomerIDByMobile(sctx.Ctx, mobile)
	if err == nil && cid > 0 {
		customerID = cid
		customerIDPtr = &cid

		custDetails, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, customerID)
		if err == nil {
			if custDetails.FirstName != "" {
				customerName = custDetails.FirstName
				if custDetails.LastName != "" {
					customerName += " " + custDetails.LastName
				}
			}
		}

		// Reuse pending request if any
		existingSR, err := h.srRepo.GetPendingCustomerSearch(sctx.Ctx, customerID)
		if err == nil && existingSR != nil {
			log.Info(sctx.Ctx, "SendGenericOTP: reusing pending request %s for customer=%d", existingSR.RequestID, customerID)

			// Invalidate previous OTPs for this mobile
			_ = h.otpRepo.InvalidateActiveOTPsByMobile(sctx.Ctx, mobile)

			otp, err := utils.GenerateOTP()
			if err != nil {
				return nil, fmt.Errorf("failed to generate OTP: %w", err)
			}
			hash := utils.HashOTP(otp)
			otpID := uuid.New().String()
			expiresAt := time.Now().Add(constants.OTPValidity)

			otpRecord := &domain.OTPVerification{
				OTPID:        otpID,
				RequestID:    existingSR.RequestID,
				CustomerID:   customerID,
				OTPHash:      hash,
				DeliveryType: constants.OTPDeliverySMS,
				Purpose:      constants.OTPPurposeCustomerSearch,
				MobileNumber: &mobile,
				Attempts:     0,
				MaxAttempts:  constants.OTPMaxAttempts,
				IsVerified:   false,
				IsUsed:       false,
				ExpiresAt:    expiresAt,
				CreatedBy:    customerID,
			}

			if err := h.otpRepo.CreateOTP(sctx.Ctx, otpRecord); err != nil {
				log.Error(sctx.Ctx, "SendGenericOTP: failed to create OTP: %v", err)
				return nil, fmt.Errorf("failed to create OTP: %w", err)
			}

			h.dispatchGenericSMS(sctx, mobile, customerName, otp, existingSR.RequestID, otpID)

			return &resp.GenericSendOTPResponse{
				RequestID:      existingSR.RequestID,
				TicketNumber:   existingSR.TicketNumber,
				OTPReferenceID: otpID,
				MobileNumber:   maskMobile(mobile),
				CustomerID:     customerIDPtr,
				ExpiresAt:      expiresAt,
				Message:        fmt.Sprintf("OTP sent successfully to %s", maskMobile(mobile)),
			}, nil
		}
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) && !strings.Contains(err.Error(), "no rows") {
		log.Warn(sctx.Ctx, "SendGenericOTP: customer lookup by mobile failed: %v", err)
	}

	// Step 2: Generate Ticket Number
	ticketNumber, err := h.srRepo.GenerateTicketNumber(
		sctx.Ctx,
		constants.RequestTypeCustomerSearch,
	)
	if err != nil {
		ticketNumber = fmt.Sprintf("NFS-OTP-%s-%s", time.Now().Format("20060102"), uuid.New().String()[:6])
	}

	customerIDStr := strconv.FormatInt(customerID, 10)
	requestID := uuid.New().String()

	// Step 3: Create Service Request (satisfies foreign key)
	sr := domain.ServiceRequest{
		RequestID:    requestID,
		CustomerID:   customerID,
		RequestType:  constants.RequestTypeCustomerSearch,
		TicketNumber: ticketNumber,
		AuthMethod:   "OTP",
		Status:       constants.RequestStatusCreated,
		Channel:      "Portal",
		InitiatedBy:  customerID,
		CreatedBy:    customerIDStr,
	}

	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s"}`, ticketNumber),
		PerformedByID: customerIDStr,
		Notes:         strPtr("Generic OTP request created"),
	}

	if err := h.srRepo.Create(sctx.Ctx, &sr, &audit); err != nil {
		log.Error(sctx.Ctx, "SendGenericOTP: failed to create service request: %v", err)
		return nil, &apierrors.AppError{
			Code:    500,
			Message: "failed to initiate OTP request",
		}
	}

	// Step 4: Invalidate previous active OTPs for this mobile
	_ = h.otpRepo.InvalidateActiveOTPsByMobile(sctx.Ctx, mobile)

	// Step 5: Generate and save OTP
	otp, err := utils.GenerateOTP()
	if err != nil {
		return nil, fmt.Errorf("failed to generate OTP: %w", err)
	}
	hash := utils.HashOTP(otp)
	otpID := uuid.New().String()
	expiresAt := time.Now().Add(constants.OTPValidity)

	otpRecord := &domain.OTPVerification{
		OTPID:        otpID,
		RequestID:    requestID,
		CustomerID:   customerID,
		OTPHash:      hash,
		DeliveryType: constants.OTPDeliverySMS,
		Purpose:      constants.OTPPurposeCustomerSearch,
		MobileNumber: &mobile,
		Attempts:     0,
		MaxAttempts:  constants.OTPMaxAttempts,
		IsVerified:   false,
		IsUsed:       false,
		ExpiresAt:    expiresAt,
		CreatedBy:    customerID,
	}

	if err := h.otpRepo.CreateOTP(sctx.Ctx, otpRecord); err != nil {
		log.Error(sctx.Ctx, "SendGenericOTP: failed to save OTP: %v", err)
		return nil, fmt.Errorf("failed to create OTP: %w", err)
	}

	// Step 6: Dispatch SMS
	h.dispatchGenericSMS(sctx, mobile, customerName, otp, requestID, otpID)

	return &resp.GenericSendOTPResponse{
		RequestID:      requestID,
		TicketNumber:   ticketNumber,
		OTPReferenceID: otpID,
		MobileNumber:   maskMobile(mobile),
		CustomerID:     customerIDPtr,
		ExpiresAt:      expiresAt,
		Message:        fmt.Sprintf("OTP sent successfully to %s", maskMobile(mobile)),
	}, nil
}

// VerifyGenericOTP handles POST /v1/otp/verify and POST /v1/otp/verify-otp.
// Verifies OTP submitted with mobile_number, request_id, or both.
func (h *OtpHandler) VerifyGenericOTP(
	sctx *serverRoute.Context,
	req GenericVerifyOTPRequest,
) (*resp.GenericVerifyOTPResponse, error) {

	otp := strings.TrimSpace(req.OTP)
	if len(otp) != 6 || !isNumeric(otp) {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "otp is required and must be 6 digits",
		}
	}

	mobile := strings.TrimSpace(req.MobileNumber)
	requestID := strings.TrimSpace(req.RequestID)

	if mobile == "" && requestID == "" {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "either mobile_number or request_id is required",
		}
	}

	// Step 1: Find active OTP record
	var (
		otpRecord *domain.OTPVerification
		err       error
	)

	if requestID != "" {
		otpRecord, err = h.otpRepo.GetActiveOTP(sctx.Ctx, requestID, constants.OTPPurposeCustomerSearch)
		if err != nil && (errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "no rows")) {
			otpRecord, err = h.otpRepo.GetActiveOTP(sctx.Ctx, requestID, constants.OTPPurposeCustomerVerification)
		}
	}

	if (otpRecord == nil || err != nil) && mobile != "" {
		otpRecord, err = h.otpRepo.GetActiveOTPByMobile(sctx.Ctx, mobile)
	}

	if err != nil || otpRecord == nil {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "active OTP not found or already verified",
		}
	}

	// Step 2: Check expiry
	if time.Now().After(otpRecord.ExpiresAt) {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "OTP has expired",
		}
	}

	// Step 3: Check maximum attempts
	if otpRecord.Attempts >= otpRecord.MaxAttempts {
		_ = h.otpRepo.MarkUsed(sctx.Ctx, otpRecord.OTPID)
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "Maximum OTP attempts exceeded",
		}
	}

	// Step 4: Compare OTP
	if !utils.CompareOTP(otp, otpRecord.OTPHash) {
		_ = h.otpRepo.IncrementAttempts(sctx.Ctx, otpRecord.OTPID)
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

	// Step 5: Mark OTP verified
	if err := h.otpRepo.MarkVerified(sctx.Ctx, otpRecord.OTPID); err != nil {
		log.Error(sctx.Ctx, "VerifyGenericOTP: failed to mark OTP verified: %v", err)
		return nil, err
	}

	// Step 6: Complete Service Request
	updatedBy := strconv.FormatInt(otpRecord.CustomerID, 10)
	if updatedBy == "0" {
		updatedBy = "SYSTEM"
	}

	transition := &domain.StatusTransitionHistory{
		TransitionID:   uuid.New().String(),
		RequestID:      otpRecord.RequestID,
		FromStatus:     strPtr(constants.RequestStatusCreated),
		ToStatus:       constants.RequestStatusCompleted,
		TransitionedBy: updatedBy,
	}

	channel := "Portal"
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     otpRecord.RequestID,
		ActionType:    "STATUS_CHANGE",
		OldValue:      strPtr(`{"status":"CREATED"}`),
		NewValueJSON:  `{"status":"COMPLETED"}`,
		PerformedByID: updatedBy,
		Channel:       &channel,
		Notes:         strPtr("Generic OTP verified successfully"),
	}

	_, _ = h.srRepo.UpdateStatus(
		sctx.Ctx,
		otpRecord.RequestID,
		constants.RequestStatusCompleted,
		&updatedBy,
		nil,
		transition,
		audit,
	)

	var custIDPtr *int64
	if otpRecord.CustomerID > 0 {
		cid := otpRecord.CustomerID
		custIDPtr = &cid
	}

	verifiedMobile := mobile
	if verifiedMobile == "" && otpRecord.MobileNumber != nil {
		verifiedMobile = *otpRecord.MobileNumber
	}

	log.Info(sctx.Ctx, "VerifyGenericOTP: OTP successfully verified for RequestID=%s Mobile=%s", otpRecord.RequestID, maskMobile(verifiedMobile))

	return &resp.GenericVerifyOTPResponse{
		RequestID:    otpRecord.RequestID,
		MobileNumber: maskMobile(verifiedMobile),
		CustomerID:   custIDPtr,
		Verified:     true,
		Message:      "OTP verified successfully",
	}, nil
}

// dispatchGenericSMS delivers the OTP via SMS using the approved DLT registration template.
func (h *OtpHandler) dispatchGenericSMS(
	sctx *serverRoute.Context,
	mobile string,
	customerName string,
	otp string,
	requestID string,
	otpID string,
) {
	templateID := constants.TemplateBimaSewaRegistrationOTP
	if constants.TemplateCustomerSearchOTP != "" && constants.TemplateCustomerSearchOTP != constants.TemplatePlaceholder {
		templateID = constants.TemplateCustomerSearchOTP
	}

	message := fmt.Sprintf(
		"Dear %s, OTP to complete your registration on BIMA SEWA PORTAL is %s. OTP is valid for 15 minutes. Please do not share it with anyone - INDIAPOST",
		customerName,
		otp,
	)

	if h.smsClient != nil && mobile != "" {
		if err := h.smsClient.SendSMS(
			sctx.Ctx,
			mobile,
			message,
			templateID,
		); err != nil {
			log.Warn(
				sctx.Ctx,
				"dispatchGenericSMS: failed to send OTP SMS to %s: %v",
				mobile,
				err,
			)
		} else {
			log.Info(
				sctx.Ctx,
				"dispatchGenericSMS: OTP SMS sent successfully. RequestID=%s OTPID=%s Mobile=%s",
				requestID,
				otpID,
				maskMobile(mobile),
			)
		}
	}
}

// isNumeric reports whether string s contains only ASCII digit characters (0-9).
func isNumeric(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(s) > 0
}
