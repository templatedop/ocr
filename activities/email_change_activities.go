// Package activities implements Temporal activities for email change workflows
// in the customer-nfs-service.
//
// WF-NFS-007: Email Change (OTP/verification-based)
//
//	Sequence: StoreWorkflowState → RequestEmailOTP → [Wait otp_submitted signal, 15 min timeout] →
//	          VerifyEmailOTP → UpdateEmailData → GenerateAckReceipt → UpdateStatus(COMPLETED) →
//	          NotifyPolicyManagement
//
// WORKFLOW STATE NOTE: StoreWorkflowState is called immediately after workflow
//
//	start to persist workflow_id + workflow_run_id into nfs.service_request.
//	This enables HTTP signal endpoints (OTP verify) to locate the
//	running workflow via temporal.Client.SignalWorkflow.
package activities

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/repo/postgres"
	"customer-service/utils"
)

// EmailChangeActivities holds all activity implementations for email change.
type EmailChangeActivities struct {
	srRepo     *postgres.ServiceRequestRepository
	ecRepo     *postgres.EmailChangeRepository
	custRepo   *postgres.CustomerRepository
	otpRepo    *postgres.OTPRepository
	smsClient  *client.SMSClient
	mailClient *client.MailClient
	cfg        *config.Config
}

// NewEmailChangeActivities creates a new EmailChangeActivities instance.
func NewEmailChangeActivities(
	srRepo *postgres.ServiceRequestRepository,
	ecRepo *postgres.EmailChangeRepository,
	custRepo *postgres.CustomerRepository,
	otpRepo *postgres.OTPRepository,
	smsClient *client.SMSClient,
	mailClient *client.MailClient,
	cfg *config.Config,
) *EmailChangeActivities {
	return &EmailChangeActivities{
		srRepo:     srRepo,
		ecRepo:     ecRepo,
		custRepo:   custRepo,
		otpRepo:    otpRepo,
		smsClient:  smsClient,
		mailClient: mailClient,
		cfg:        cfg,
	}
}

// ---------------------------------------------------------------------------
// LoadEmailChangeRequest loads email change details required for OTP flow.
// WF-NFS-007 Step 2
// ---------------------------------------------------------------------------
func (a *EmailChangeActivities) LoadEmailChangeRequest(
	ctx context.Context,
	input LoadEmailChangeRequestInput,
) (*LoadEmailChangeRequestResult, error) {

	log.Info(ctx,
		"LoadEmailChangeRequest request=%s customer=%d",
		input.RequestID,
		input.CustomerID,
	)

	detail, err := a.ecRepo.GetByRequestID(
		ctx,
		input.RequestID,
	)

	if err != nil {
		return nil, fmt.Errorf(
			"load email change detail: %w",
			err,
		)
	}

	if detail == nil {
		return nil, fmt.Errorf(
			"email change request not found",
		)
	}

	customer, err := a.custRepo.FindByCustomerIDWithDetails(
		ctx,
		input.CustomerID,
	)

	if err != nil {
		return nil, fmt.Errorf(
			"load customer contact: %w",
			err,
		)
	}

	result := &LoadEmailChangeRequestResult{
		RequestID:          input.RequestID,
		CustomerID:         input.CustomerID,
		OldMobileNumber:    &customer.Mobile,
		OldEmailAddress:    &customer.Email,
		NewEmailAddress:    detail.NewEmail,
		VerificationMethod: input.VerificationMethod,
	}

	return result, nil
}

// ---------------------------------------------------------------------------
// SendOTP generates and sends OTP based on delivery type and purpose.
//
// Purpose:
// EXISTING_MOBILE
// EXISTING_EMAIL
// NEW_MOBILE
// NEW_EMAIL
//
// Used by:
// WF-NFS-006 Mobile Change
// WF-NFS-007 Email Change
// ---------------------------------------------------------------------------

func (a *EmailChangeActivities) SendOTP(
	ctx context.Context,
	input SendOTPInput,
) (*OTPRequestResult, error) {

	log.Info(
		ctx,
		"SendOTP request=%s purpose=%s delivery=%s",
		input.RequestID,
		input.Purpose,
		input.DeliveryType,
	)

	//------------------------------------------------------------------
	// Fetch Customer Details
	//------------------------------------------------------------------

	customer, err := a.custRepo.FindByCustomerIDWithDetails(
		ctx,
		input.CustomerID,
	)

	if err != nil {
		return nil,
			fmt.Errorf(
				"fetch customer details: %w",
				err,
			)
	}

	customerName := getFullName(customer)

	//------------------------------------------------------------------
	// OTP Generation Limit Check
	//------------------------------------------------------------------

	count, err := a.otpRepo.CountActiveOTPGenerations(
		ctx,
		input.RequestID,
	)

	if err != nil {
		return nil,
			fmt.Errorf(
				"count OTP generations: %w",
				err,
			)
	}

	if count >= constants.MaxOTPGenerations {

		return nil,
			&apierrors.AppError{
				Code: "429",
				Message: fmt.Sprintf(
					"Maximum OTP generation limit (%d) reached. Please try again after OTP expiry.",
					constants.MaxOTPGenerations,
				),
			}
	}

	//------------------------------------------------------------------
	// Cooldown Check
	//
	// Only successful deliveries are considered.
	//------------------------------------------------------------------

	latestOTP, err := a.otpRepo.GetLatestSuccessfulOTP(
		ctx,
		input.RequestID,
	)

	// The cooldown throttles RESENDS of the same OTP. It must not apply when the
	// workflow moves to the next stage (EXISTING_* -> NEW_*): that OTP goes to a
	// different contact, and is issued seconds after the first one is verified,
	// so a purpose-blind check rejected it (429) and failed the request.
	if err == nil && latestOTP.Purpose == input.Purpose {

		elapsed := time.Since(latestOTP.CreatedAt)

		if elapsed < constants.OTPResendCooldown {

			remaining := int(
				(constants.OTPResendCooldown - elapsed).Seconds(),
			)

			return nil,
				&apierrors.AppError{
					Code: "429",
					Message: fmt.Sprintf(
						"Please wait %d seconds before requesting another OTP.",
						remaining,
					),
				}
		}
	}

	//------------------------------------------------------------------
	// Generate OTP
	//------------------------------------------------------------------

	otp, err := utils.GenerateOTP()

	if err != nil {
		return nil,
			fmt.Errorf(
				"generate OTP: %w",
				err,
			)
	}

	hash := utils.HashOTP(otp)

	//------------------------------------------------------------------
	// Invalidate Previous Active OTPs
	//------------------------------------------------------------------

	if err := a.otpRepo.InvalidateActiveOTPs(
		ctx,
		input.RequestID,
	); err != nil {

		return nil,
			fmt.Errorf(
				"invalidate previous OTPs: %w",
				err,
			)
	}

	//------------------------------------------------------------------
	// Prepare OTP Record
	//
	// Save only after successful delivery.
	//------------------------------------------------------------------

	otpRecord := &domain.OTPVerification{

		OTPID: uuid.New().String(),

		RequestID: input.RequestID,

		CustomerID: input.CustomerID,

		OTPHash: hash,

		DeliveryType: input.DeliveryType,

		Purpose: input.Purpose,

		MobileNumber: input.MobileNumber,

		EmailAddress: input.EmailAddress,

		Attempts: 0,

		MaxAttempts: constants.OTPMaxAttempts,

		IsVerified: false,

		IsUsed: false,

		ExpiresAt: time.Now().
			Add(constants.OTPValidity),

		CreatedBy: input.CustomerID,
	}

	//------------------------------------------------------------------
	// Send OTP
	//------------------------------------------------------------------

	var result *OTPRequestResult

	switch input.Purpose {

	case "EXISTING_MOBILE":

		if input.MobileNumber == nil {
			return nil,
				fmt.Errorf(
					"mobile number required for EXISTING_MOBILE OTP",
				)
		}

		result, err = a.sendMobileOTP(
			ctx,
			otpRecord,
			*input.MobileNumber,
			customerName,
			otp,
		)

	case "NEW_MOBILE":

		if input.MobileNumber == nil {
			return nil,
				fmt.Errorf(
					"mobile number required for NEW_MOBILE OTP",
				)
		}

		result, err = a.sendMobileOTP(
			ctx,
			otpRecord,
			*input.MobileNumber,
			customerName,
			otp,
		)

	case "EXISTING_EMAIL":

		if input.EmailAddress == nil {
			return nil,
				fmt.Errorf(
					"email required for EXISTING_EMAIL OTP",
				)
		}

		result, err = a.sendEmailOTP(
			ctx,
			otpRecord,
			*input.EmailAddress,
			customerName,
			otp,
			"PLI Email Verification OTP",
			"email verification",
		)

	case "NEW_EMAIL":

		if input.EmailAddress == nil {
			return nil,
				fmt.Errorf(
					"email required for NEW_EMAIL OTP",
				)
		}

		result, err = a.sendEmailOTP(
			ctx,
			otpRecord,
			*input.EmailAddress,
			customerName,
			otp,
			"PLI Email Change OTP",
			"changing your email address",
		)

	default:

		return nil,
			fmt.Errorf(
				"unsupported OTP purpose %s",
				input.Purpose,
			)
	}

	//------------------------------------------------------------------
	// Delivery Failed
	//------------------------------------------------------------------

	if err != nil {

		log.Error(
			ctx,
			"OTP delivery failed request=%s error=%v",
			input.RequestID,
			err,
		)

		return nil,
			fmt.Errorf(
				"OTP delivery failed: %w",
				err,
			)
	}

	//------------------------------------------------------------------
	// Save OTP only after successful delivery
	//------------------------------------------------------------------

	// otp_verification.sms_status gates GetLatestSuccessfulOTP (used by
	// requireVerifiedNewContact and the resend cooldown check) for
	// delivery_type='SMS' rows. We only reach here after a verified
	// successful send, so stamp it now -- otherwise the row is saved with
	// sms_status NULL and a later "was this verified?" lookup never finds
	// it, even though IsVerified gets set to true after OTP verification.
	otpRecord.SMSStatus = strPtrAct(constants.OTPSMSStatusSuccess)

	if err := a.otpRepo.CreateOTP(
		ctx,
		otpRecord,
	); err != nil {

		return nil,
			fmt.Errorf(
				"save OTP after delivery: %w",
				err,
			)
	}

	return result, nil
}

func (a *EmailChangeActivities) sendMobileOTP(
	ctx context.Context,
	record *domain.OTPVerification,
	mobile string,
	customerName string,
	otp string,
) (*OTPRequestResult, error) {

	message := fmt.Sprintf(
		"Dear %s, %s is the OTP to change your mobile number in PLI records, valid for 15 minutes. Do not share it with anyone. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
		customerName,
		otp,
	)

	err := a.smsClient.SendSMS(
		ctx,
		mobile,
		message,
		constants.TemplateMobileChangeOTP,
	)

	if err != nil {
		return nil,
			fmt.Errorf(
				"send SMS OTP: %w",
				err,
			)
	}

	return &OTPRequestResult{
		OTPReferenceID: record.OTPID,
		ExpiresAt:      record.ExpiresAt,
	}, nil
}

func (a *EmailChangeActivities) sendEmailOTP(
	ctx context.Context,
	record *domain.OTPVerification,
	email string,
	customerName string,
	otp string,
	subject string,
	purpose string,
) (*OTPRequestResult, error) {

	emailBody := fmt.Sprintf(`
		<html>
		<body>

		<p>Dear <b>%s</b>,</p>

		<p>
		Your One Time Password (OTP) for %s in
		Postal Life Insurance records is:
		</p>

		<h2 style="letter-spacing:5px;">
		%s
		</h2>

		<p>
		This OTP is valid for <b>15 minutes</b>.
		</p>

		<p>
		Please do not share this OTP with anyone.
		</p>

		<p>
		If you did not initiate this request,
		please contact your nearest post office immediately.
		</p>

		<br>

		Regards,<br>
		<b>Postal Life Insurance</b>

		</body>
		</html>
		`,
		customerName,
		purpose,
		otp,
	)

	err := a.mailClient.SendMail(
		ctx,
		email,
		subject,
		emailBody,
	)

	if err != nil {
		return nil,
			fmt.Errorf(
				"send email OTP: %w",
				err,
			)
	}

	return &OTPRequestResult{
		OTPReferenceID: record.OTPID,
		ExpiresAt:      record.ExpiresAt,
	}, nil
}

// ---------------------------------------------------------------------------
// VerifyMobileOTP verifies the submitted OTP.
// WF-NFS-007 Step 4: Called after otp_submitted signal received.
// ---------------------------------------------------------------------------
func (a *EmailChangeActivities) VerifyOTP(
	ctx context.Context,
	input OTPVerifyInput,
) (*OTPVerifyResult, error) {

	log.Info(
		ctx,
		"VerifyOTP request=%s purpose=%s",
		input.RequestID,
	)

	otpRecord, err := a.otpRepo.GetActiveOTP(
		ctx,
		input.RequestID,
		input.Purpose,
	)
	if err != nil {
		return nil, err
	}

	if otpRecord == nil {
		return &OTPVerifyResult{
			Verified:   false,
			FailReason: "OTP not found",
		}, nil
	}

	if otpRecord.Purpose != input.Purpose {
		return &OTPVerifyResult{
			Verified:   false,
			FailReason: "Invalid OTP purpose",
		}, nil
	}

	if time.Now().After(otpRecord.ExpiresAt) {
		return &OTPVerifyResult{
			Verified:   false,
			FailReason: "OTP expired",
		}, nil
	}

	if otpRecord.Attempts >= otpRecord.MaxAttempts {

		_ = a.otpRepo.MarkUsed(
			ctx,
			otpRecord.OTPID,
		)

		return &OTPVerifyResult{
			Verified:   false,
			FailReason: "Maximum OTP attempts exceeded",
		}, nil
	}

	if !utils.CompareOTP(
		input.OTPSubmitted,
		otpRecord.OTPHash,
	) {

		_ = a.otpRepo.IncrementAttempts(
			ctx,
			otpRecord.OTPID,
		)

		// This wrong attempt reached the limit.
		if otpRecord.Attempts+1 >= otpRecord.MaxAttempts {

			_ = a.otpRepo.MarkUsed(
				ctx,
				otpRecord.OTPID,
			)

			return &OTPVerifyResult{
				Verified:   false,
				FailReason: "Maximum OTP attempts exceeded",
			}, nil
		}

		return &OTPVerifyResult{
			Verified:   false,
			FailReason: "Invalid OTP",
		}, nil
	}

	if err := a.otpRepo.MarkVerified(
		ctx,
		otpRecord.OTPID,
	); err != nil {
		return nil, err
	}

	txnID := "OTP-TXN-" + input.RequestID

	return &OTPVerifyResult{
		Verified: true,
		TxnID:    txnID,
	}, nil
}

// ---------------------------------------------------------------------------
// EmailUpdateStatus updates nfs.service_request.status for email change.
// WF-NFS-007: Used for status transitions (CREATED → DOCUMENTS_EXPIRED, COMPLETED).
// BR-NFS-012: Batched with status_transition_history + audit_log.
// ---------------------------------------------------------------------------
func (a *EmailChangeActivities) EmailUpdateStatus(ctx context.Context, input UpdateStatusInput) error {
	activity.GetLogger(ctx).Info("EmailUpdateStatus", "requestID", input.RequestID, "newStatus", input.NewStatus)

	// Get current status from service_request
	sr, err := a.srRepo.GetByID(ctx, input.RequestID)
	if err != nil {
		return fmt.Errorf("EmailUpdateStatus: get service request: %w", err)
	}

	input.FromStatus = sr.Status

	// Create transition and audit objects
	transitionID := uuid.New().String()
	auditID := uuid.New().String()
	now := time.Now().UTC()

	transition := &domain.StatusTransitionHistory{
		TransitionID:     transitionID,
		RequestID:        input.RequestID,
		FromStatus:       &input.FromStatus,
		ToStatus:         input.NewStatus,
		TransitionedBy:   input.UpdatedBy,
		TransitionedAt:   now,
		TransitionReason: input.Reason,
	}

	oldValue := fmt.Sprintf(`{"status":"%s"}`, input.FromStatus)
	newValue := fmt.Sprintf(`{"status":"%s"}`, input.NewStatus)
	audit := &domain.AuditLog{
		AuditID:       auditID,
		RequestID:     input.RequestID,
		ActionType:    "STATUS_CHANGE",
		OldValue:      &oldValue,
		NewValueJSON:  newValue,
		PerformedByID: input.UpdatedBy,
		PerformedAt:   now,
		Channel:       &input.Channel,
		OfficeID:      input.OfficeID,
		Notes:         input.Reason,
	}

	// Update status (batched with status_transition_history + audit_log)
	updateStatus := a.srRepo.UpdateStatus
	if input.KeepUpdatedBy {
		updateStatus = a.srRepo.UpdateStatusKeepUpdatedBy // initiation: leave updated_by untouched
	}
	if _, err := updateStatus(ctx, input.RequestID, input.NewStatus, &input.UpdatedBy, input.Reason, transition, audit); err != nil {
		return fmt.Errorf("EmailUpdateStatus: update status: %w", err)
	}

	return nil
}

// ---------------------------------------------------------------------------
// UpdateEmailData updates the customer's email address in the policy system.
// WF-NFS-007 Step 5: Called after successful OTP verification.
// ---------------------------------------------------------------------------
func (a *EmailChangeActivities) UpdateEmailData(ctx context.Context, input UpdateEmailDataInput) (*UpdateEmailDataResult, error) {
	log.Info(ctx, "UpdateEmailData: updating email address for customer %d", input.CustomerID)

	// Fetch email change detail to get the new email
	detail, err := a.ecRepo.GetByRequestID(ctx, input.RequestID)
	if err != nil {
		return nil, fmt.Errorf("UpdateEmailData: get email change detail: %w", err)
	}
	if detail == nil {
		return nil, fmt.Errorf("UpdateEmailData: email change detail not found for request %s", input.RequestID)
	}

	// TODO: call Policy Management Service: POST /policy/update-email
	// For now, log the actual email
	activity.GetLogger(ctx).Info("UpdateEmailData",
		"requestID", input.RequestID,
		"customerID", input.CustomerID,
		"newEmail", detail.NewEmail,
		"updatedBy", input.UpdatedBy)

	// Create email version history
	history := &domain.EmailVersionHistory{
		VersionID:     uuid.New().String(),
		CustomerID:    input.CustomerID,
		RequestID:     &input.RequestID,
		Email:         detail.NewEmail,
		VersionNumber: 1, // TODO: Get next version number from existing history
		IsActive:      true,
		EffectiveFrom: time.Now().UTC(),
		CreatedBy:     input.UpdatedBy,
	}

	if err := a.ecRepo.CreateEmailVersionHistory(ctx, history); err != nil {
		log.Error(ctx, "UpdateEmailData: failed to create email version history: %v", err)
		// Continue even if version history fails
	}

	return &UpdateEmailDataResult{
		Updated:      true,
		NewVersionID: history.VersionID,
		NewEmail:     &detail.NewEmail,
	}, nil
}

// strPtrAct returns a pointer to the given string.

// ---------------------------------------------------------------------------
// CustomerEmailUpdate updates customer_core.customer_contact
// ---------------------------------------------------------------------------
func (a *EmailChangeActivities) CustomerEmailUpdate(ctx context.Context, input UpdateCustomerEmailInput) error {

	detail, err := a.ecRepo.GetByRequestID(ctx, input.RequestID)
	if err != nil {
		return fmt.Errorf("CustomerEmailUpdate: get mobile change detail: %w", err)
	}
	if detail == nil {
		return fmt.Errorf("CustomerEmailUpdate: CustomerEmailUpdate change detail not found for request %s", input.RequestID)
	}

	emailDet := &domain.MobileChangeDetail{
		DetailID:        detail.DetailID,
		RequestID:       detail.RequestID,
		OldMobileNumber: detail.OldEmail,
		NewMobileNumber: detail.NewEmail,
		CreatedAt:       detail.CreatedAt,
		UpdatedAt:       detail.UpdatedAt,
		CreatedBy:       detail.CreatedBy,
		UpdatedBy:       &input.UpdatedBy,
	}
	contactType := "EMAIL"

	if err := a.custRepo.UpdateCustomerContact(ctx, emailDet, input.CustomerID, contactType); err != nil {
		log.Error(ctx, "CustomerAddressUpdate failed: %v", err)
		if strings.Contains(err.Error(), "unique constraint") {
			return temporal.NewNonRetryableApplicationError(
				"email already registered to an active customer",
				"UniqueConstraintViolation",
				err,
			)
		}
		return err
	}
	return nil
}

func (a *EmailChangeActivities) SendEmailChangeSuccessNotification(
	ctx context.Context,
	input EmailChangeSuccessNotificationInput,
) error {

	customer, err := a.custRepo.FindByCustomerIDWithDetails(
		ctx,
		input.CustomerID,
	)
	if err != nil {
		return fmt.Errorf("fetch customer: %w", err)
	}

	customerName := getFullName(customer)

	message := fmt.Sprintf(
		"Dear %s, your email address has been updated successfully in PLI records vide Service Request No. %s. If you did not initiate this request, please contact your nearest post office. - INDIAPOST",
		customerName,
		input.RequestID,
	)

	if err := a.smsClient.SendSMS(
		ctx,
		customer.Mobile,
		message,
		constants.TemplateEmailChangeSuccess,
	); err != nil {
		return fmt.Errorf("send email change success SMS: %w", err)
	}

	log.Info(
		ctx,
		"Email change success SMS sent. RequestID=%s",
		input.RequestID,
	)

	return nil
}
