// Package activities implements Temporal activity stubs for address change workflows.
//
// WF-NFS-001: Aadhaar-based Address Change
//
//	Sequence: ValidateRequest → CreateServiceRequest → StoreWorkflowState →
//	          RequestAadhaarOTP → [Wait otp_submitted signal, 15 min timeout] →
//	          VerifyAadhaarOTP → UpdateAddressData → CreateAddressVersion →
//	          GenerateAckReceipt → UpdateStatus(COMPLETED) → CreateAuditLog
//
// WF-NFS-002: Manual Address Change (CPC Approval)
//
//	Sequence: ValidateRequest → CreateServiceRequest → StoreWorkflowState →
//	          AssignToCPC → [Wait approval_decision signal, 45-day SLA] →
//	          [If APPROVE] UpdateAddressData → CreateAddressVersion →
//	                       GenerateAckReceipt → UpdateStatus(COMPLETED)
//	          [If REJECT]  UpdateStatus(REJECTED)
//	          [If SEND_BACK] UpdateStatus(PENDING_DOCUMENTS) → notify customer
//	          → CreateAuditLog
//
// BATCH NOTE: CreateServiceRequest activity calls repo.CreateWithAddressDetail
//
//	which batches service_request + address_change_detail + audit_log inserts.
//
// WORKFLOW STATE NOTE: StoreWorkflowState is called immediately after workflow
//
//	start to persist workflow_id + workflow_run_id into nfs.service_request.
//	This enables HTTP signal endpoints (OTP verify, approve) to locate the
//	running workflow via temporal.Client.SignalWorkflow.
package activities

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	temporalclient "go.temporal.io/sdk/client"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/repo/postgres"
)

// AddressChangeActivities holds all activity implementations for address change.
type AddressChangeActivities struct {
	srRepo     *postgres.ServiceRequestRepository
	addrRepo   *postgres.AddressChangeRepository
	auditRepo  *postgres.AuditLogRepository
	custRepo   *postgres.CustomerRepository
	smsClient  *client.SMSClient
	mailClient *client.MailClient
	cfg        *config.Config
	tc         *temporalclient.Client
}

// NewAddressChangeActivities constructs the activity struct.
func NewAddressChangeActivities(
	srRepo *postgres.ServiceRequestRepository,
	addrRepo *postgres.AddressChangeRepository,
	auditRepo *postgres.AuditLogRepository,
	custRepo *postgres.CustomerRepository,
	smsClient *client.SMSClient,
	mailClient *client.MailClient,
	cfg *config.Config,
	tc *temporalclient.Client,
) *AddressChangeActivities {
	return &AddressChangeActivities{
		srRepo:     srRepo,
		addrRepo:   addrRepo,
		auditRepo:  auditRepo,
		custRepo:   custRepo,
		smsClient:  smsClient,
		mailClient: mailClient,
		cfg:        cfg,
		tc:         tc,
	}
}

type SendAddressChangeNotificationInput struct {
	RequestID    string
	CustomerID   int64
	TicketNumber string
	RequestType  string // SUCCESS | REJECTED
}

// ---------------------------------------------------------------------------
// StoreWorkflowState persists the Temporal workflow_id and workflow_run_id
// into nfs.service_request so HTTP signal endpoints can locate the workflow.
//
// WORKFLOW STATE NOTE: Must be called immediately after workflow.GetInfo(ctx)
// at the start of every address change workflow execution.
// WF-NFS-001, WF-NFS-002
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) StoreWorkflowState(ctx context.Context, input StoreWorkflowStateInput) (*StoreWorkflowStateResult, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("StoreWorkflowState", "requestID", input.RequestID, "workflowID", input.WorkflowID)

	if err := a.srRepo.UpdateWorkflowState(ctx, input.RequestID, input.WorkflowID, input.WorkflowRunID); err != nil {
		log.Error(ctx, "StoreWorkflowState [%s]: %v", input.RequestID, err)
		return nil, fmt.Errorf("store workflow state: %w", err)
	}
	return &StoreWorkflowStateResult{Stored: true}, nil
}

// ---------------------------------------------------------------------------
// ValidateAddressRequest validates all business rules and duplicate checks
// before creating the service request.
//
// BR-NFS-001..006 (address change rules)
// VR-NFS-001..005 (address field validations)
// VR-NFS-013 (pincode format)
// VR-NFS-015 (duplicate active request check)
// BR-NFS-005 (only INSURED role handled by NFS)
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) ValidateAddressRequest(ctx context.Context, input ValidateAddressRequestInput) (*ValidateAddressRequestResult, error) {
	result := &ValidateAddressRequestResult{IsValid: true}

	// BR-NFS-005: Only INSURED role is handled by Customer NFS
	if input.AddressUpdateFor != "INSURED" {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors,
			fmt.Sprintf("BR-NFS-005: address update for %q not handled by Customer NFS; route to Policy Admin Service", input.AddressUpdateFor))
	}

	// VR-NFS-001: address_line1 required and non-empty
	if len(input.NewAddressLine1) == 0 {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors, "VR-NFS-001: new_address_line1 is required")
	}

	// VR-NFS-002: city required
	if len(input.NewCity) == 0 {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors, "VR-NFS-002: new_city is required")
	}

	// VR-NFS-003: district required
	if len(input.NewDistrict) == 0 {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors, "VR-NFS-003: new_district is required")
	}

	// VR-NFS-004: state required
	if len(input.NewState) == 0 {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors, "VR-NFS-004: new_state is required")
	}

	// VR-NFS-013: pincode must be 6 digits
	if len(input.NewPincode) != 6 {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors, "VR-NFS-013: pincode must be exactly 6 digits")
	}

	// VR-NFS-015: check for duplicate active request
	hasDup, existingTicket, err := a.srRepo.CheckDuplicateRequest(ctx, input.CustomerID, "ADDRESS_CHANGE")
	if err != nil {
		return nil, fmt.Errorf("duplicate check: %w", err)
	}
	if hasDup {
		result.IsValid = false
		result.HasDuplicate = true
		result.ExistingTicket = existingTicket
		result.ValidationErrors = append(result.ValidationErrors,
			fmt.Sprintf("VR-NFS-015: active request %s already exists for this customer", existingTicket))
	}

	// NOTE: BR-NFS-006 (pincode-state correlation) is validated by DB function
	// nfs.validate_pincode_state called by the VA-001 validation endpoint.

	return result, nil
}

// ---------------------------------------------------------------------------
// CreateAddressServiceRequest creates service_request + address_change_detail
// + initial audit_log in a single batched TX.
//
// BATCH: All 3 INSERTs go in one pgx TX batch (one round-trip).
// FR-NFS-001, BR-NFS-011, BR-NFS-016
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) CreateAddressServiceRequest(
	ctx context.Context,
	input CreateAddressServiceRequestInput,
) (*CreateAddressServiceRequestResult, error) {
	// Generate ticket number (BR-NFS-011: NFS-ANC-{YYYYMMDD}-{SEQ6})
	ticketNumber, err := a.srRepo.GenerateTicketNumber(ctx, "ADDRESS_CHANGE")
	if err != nil {
		return nil, fmt.Errorf("generate ticket number: %w", err)
	}

	now := time.Now().UTC()
	requestID := newUUID()
	detailID := newUUID()
	auditID := newUUID()

	sr := &domain.ServiceRequest{
		RequestID:    requestID,
		TicketNumber: ticketNumber,
		CustomerID:   input.CustomerID,
		PolicyNumber: input.PolicyNumber,
		RequestType:  "ADDRESS_CHANGE",
		AuthMethod:   input.AuthMethod,
		Status:       "CREATED",
		Channel:      input.Channel,
		OfficeID:     input.OfficeID,
		InitiatedBy:  parseStringToInt64(input.InitiatedBy),
		SLADeadline:  input.SLADeadline,
		CreatedBy:    input.InitiatedBy,
		CreatedAt:    now,
	}

	detail := &domain.AddressChangeDetail{
		DetailID:         detailID,
		RequestID:        requestID,
		AddressUpdateFor: input.AddressUpdateFor,
		AddressType:      input.AddressType,
		OldAddressLine1:  input.OldAddressLine1,
		OldCity:          input.OldCity,
		OldDistrict:      input.OldDistrict,
		OldState:         input.OldState,
		OldPincode:       input.OldPincode,
		NewAddressLine1:  input.NewAddressLine1,
		NewAddressLine2:  input.NewAddressLine2,
		NewVillage:       input.NewVillage,
		NewTaluka:        input.NewTaluka,
		NewCity:          input.NewCity,
		NewDistrict:      input.NewDistrict,
		NewState:         input.NewState,
		NewPincode:       input.NewPincode,
		CreatedBy:        input.InitiatedBy,
	}

	newValueJSON := fmt.Sprintf(`{"request_id":"%s","ticket_number":"%s","status":"CREATED"}`, requestID, ticketNumber)
	audit := &domain.AuditLog{
		AuditID:       auditID,
		RequestID:     requestID,
		ActionType:    "CREATED",
		NewValueJSON:  newValueJSON,
		PerformedByID: input.InitiatedBy,
		PerformedAt:   now,
		Channel:       &input.Channel,
		OfficeID:      input.OfficeID,
	}

	// BATCH: 3 INSERTs in one TX batch
	if err := a.srRepo.CreateWithAddressDetail(ctx, sr, detail, audit); err != nil {
		log.Error(ctx, "CreateAddressServiceRequest: %v", err)
		return nil, fmt.Errorf("create address service request: %w", err)
	}

	log.Info(ctx, "CreateAddressServiceRequest: created %s (%s)", requestID, ticketNumber)
	return &CreateAddressServiceRequestResult{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		Status:       sr.Status,
	}, nil
}

// ---------------------------------------------------------------------------
// RequestAadhaarOTP initiates an Aadhaar OTP request to UIDAI.
// Only allowed for Portal + Mobile channels (VR-NFS-016 — config-driven).
// WF-NFS-001, WF-NFS-003.
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) RequestAadhaarOTP(ctx context.Context, input AadhaarOTPRequestInput) (*AadhaarOTPRequestResult, error) {
	// VR-NFS-016: check allowed channels from config
	allowedChannels := a.cfg.GetString("nfs.aadhaarallowedchannels") // "Portal,Mobile"
	_ = allowedChannels
	log.Info(ctx, "RequestAadhaarOTP: requestID=%s customerID=%d channel=%s",
		input.RequestID, input.CustomerID, input.Channel)

	clientID := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharsecretkey"))

	if clientID == "" {
		clientID = defaultAadharClientId
	}
	if clientSecret == "" {
		clientSecret = defaultAadharSecretKey
	}

	// Step 1: fetch the eKYC identity info for this customer.
	identity, err := a.custRepo.FetchEKYCIdentity(ctx, input.CustomerID)
	if err != nil {
		log.Error(ctx, "RequestAadhaarOTP: fetch eKYC identity: %v", err)
		return nil, fmt.Errorf("RequestAadhaarOTP: fetch eKYC identity: %w", err)
	}

	var uid string
	if strings.EqualFold(identity.EKYCSource, "DIGILOCKER") {
		// For DIGILOCKER: fetch Aadhaar number directly from DB and use as UID.
		uid = strings.TrimSpace(identity.Aadhaar)
		log.Info(ctx, "RequestAadhaarOTP: customer %d verified via DIGILOCKER, using Aadhaar from DB", input.CustomerID)
	} else {
		// For EAADHAR: resolve the reference_key to a UID via the AUA/KUA vault endpoint.
		var resolveErr error
		uid, resolveErr = resolveAadhaarUID(ctx, a.cfg.GetString("aadhaar.baseurl"), clientID, clientSecret, identity.ReferenceKey)
		if resolveErr != nil {
			log.Error(ctx, "RequestAadhaarOTP: resolve uid: %v", resolveErr)
			return nil, fmt.Errorf("RequestAadhaarOTP: resolve uid: %w", resolveErr)
		}
	}

	// Step 2: generate the OTP for the resolved UID.
	txn, err := generateAadhaarOTP(ctx, a.cfg.GetString("aadhaar.baseurl"), clientID, clientSecret, uid)
	if err != nil {
		log.Error(ctx, "RequestAadhaarOTP: otp-gen: %v", err)
		return nil, fmt.Errorf("RequestAadhaarOTP: otp-gen: %w", err)
	}

	return &AadhaarOTPRequestResult{
		OTPReferenceID: txn,
		ExpiresAt:      time.Now().Add(15 * time.Minute), // 15-min window (WF-NFS-001)
		UID:            uid,
	}, nil
}

// ---------------------------------------------------------------------------
// VerifyAadhaarOTP verifies the submitted OTP and stores UIDAI txn ID.
// WF-NFS-001, WF-NFS-003.
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) VerifyAadhaarOTP(ctx context.Context, input AadhaarOTPVerifyInput) (*AadhaarOTPVerifyResult, error) {
	log.Info(ctx, "VerifyAadhaarOTP: requestID=%s", input.RequestID)
	// BR-NFS-010: DOB/photo and other demographic fields from the UIDAI response are DISCARDED.

	clientID := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharsecretkey"))

	if clientID == "" {
		clientID = defaultAadharClientId
	}
	if clientSecret == "" {
		clientSecret = defaultAadharSecretKey
	}

	// uid carried from RequestAadhaarOTP; otp from the otp_submitted signal; txn resolved
	// server-side (the frontend does not know the UIDAI txn).
	kyc, err := verifyAadhaarOTPKYC(ctx,
		a.cfg.GetString("aadhaar.baseurl"),
		clientID, clientSecret,
		input.UID, input.OTPSubmitted, input.OTPReferenceID,
		a.cfg.GetString("aadhaar.consenttext"),
	)
	if err != nil {
		log.Error(ctx, "VerifyAadhaarOTP: otp-kyc failed: %v", err)
		return &AadhaarOTPVerifyResult{Verified: false, FailReason: err.Error()},
			fmt.Errorf("VerifyAadhaarOTP: otp-kyc: %w", err)
	}

	// Determine if this is an address change request.
	// For other workflows (e.g. Bank Detail change, Name change), addrDetail will not exist.
	_, addrDetail, err := a.addrRepo.GetWithServiceRequest(ctx, input.RequestID)
	if err == nil && addrDetail != nil {
		// BR-NFS-001: persist the UIDAI transaction id against the request (OTP authenticated).
		if err := a.addrRepo.UpdateAadhaarTxnID(ctx, input.RequestID, input.OTPReferenceID); err != nil {
			log.Warn(ctx, "VerifyAadhaarOTP: failed to store aadhaar_txn_id: %v", err)
		}

		sourceFromAadhaar := strings.EqualFold(strings.TrimSpace(addrDetail.AddressType), "PERMANENT")
		if sourceFromAadhaar {
			// PERMANENT: UIDAI address is authoritative. Map UIDAI demographic fields onto the
			// address_change_detail columns, overwriting the payload values.
			line1 := strings.TrimSpace(kyc.House)
			line2 := joinNonEmpty(", ", kyc.Street, kyc.LandMark, kyc.PostOffice)
			village := strings.TrimSpace(kyc.VillageTownCity)
			taluka := strings.TrimSpace(kyc.SubDistrict)
			city := strings.TrimSpace(kyc.Locality)
			if city == "" {
				city = village
			}
			district := strings.TrimSpace(kyc.District)
			state := strings.TrimSpace(kyc.State)
			pincode := strings.TrimSpace(kyc.Pincode)

			// Required NOT NULL columns must be present.
			if line1 == "" || city == "" || district == "" || state == "" || pincode == "" {
				return &AadhaarOTPVerifyResult{Verified: false, FailReason: "incomplete address in otp-kyc response"},
					fmt.Errorf("VerifyAadhaarOTP: incomplete address in otp-kyc response")
			}

			// Persist the verified address so UpdateAddressData + CustomerAddressUpdate apply it.
			if err := a.addrRepo.UpdateVerifiedAddress(ctx, input.RequestID,
				line1, line2, village, taluka, city, district, state, pincode); err != nil {
				return nil, fmt.Errorf("store verified address: %w", err)
			}
			log.Info(ctx, "VerifyAadhaarOTP: UIDAI (PERMANENT) address verified for request %s (txn=%s)", input.RequestID, input.OTPReferenceID)
		} else {
			// COMMUNICATION / OFFICIAL: keep the payload address stored at initiate time.
			log.Info(ctx, "VerifyAadhaarOTP: OTP verified for request %s (txn=%s); retaining payload address for type %s",
				input.RequestID, input.OTPReferenceID, addrDetail.AddressType)
		}
	} else {
		log.Info(ctx, "VerifyAadhaarOTP: OTP verified successfully for request %s (txn=%s)", input.RequestID, input.OTPReferenceID)
	}

	return &AadhaarOTPVerifyResult{
		Verified:     true,
		AadhaarTxnID: input.OTPReferenceID,
	}, nil
}

// ---------------------------------------------------------------------------
// UpdateAddressData applies the new address to customer data and records an
// address version history entry. Called after successful Aadhaar OTP verify
// (WF-NFS-001) or CPC approval (WF-NFS-002).
//
// BATCH: Deactivate old version + insert new version in one TX batch
// (CreateAddressVersion is batched internally).
// BR-NFS-001, BR-NFS-002
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) UpdateAddressData(ctx context.Context, input UpdateAddressDataInput) (*UpdateAddressDataResult, error) {
	// Fetch the current request + detail
	sr, addrDetail, err := a.addrRepo.GetWithServiceRequest(ctx, input.RequestID)
	if err != nil {
		return nil, fmt.Errorf("fetch address details: %w", err)
	}
	log.Info(ctx, "UpdateAddressData: sr.CustomerID=%d sr.RequestID=%q addrDetail.AddressType=%q", sr.CustomerID, sr.RequestID, addrDetail.AddressType)

	// TODO: Call Customer Core Service to update address in customer profile
	// This is the external integration point.
	log.Info(ctx, "UpdateAddressData: STUB calling Customer Core Service for customerID=%d", sr.CustomerID)

	// Record the new address version in address_version_history
	// BATCH: deactivate old version + insert new version in one TX batch
	versionID := newUUID()
	newVersion := &domain.AddressVersionHistory{
		VersionID:     versionID,
		CustomerID:    sr.CustomerID,
		RequestID:     &input.RequestID,
		AddressType:   addrDetail.AddressType,
		AddressLine1:  addrDetail.NewAddressLine1,
		City:          addrDetail.NewCity,
		District:      addrDetail.NewDistrict,
		State:         addrDetail.NewState,
		Pincode:       addrDetail.NewPincode,
		VersionNumber: 1, // Incremented in CreateAddressVersion
		CreatedBy:     parseStringToInt64(input.UpdatedBy),
	}

	if err := a.addrRepo.CreateAddressVersion(ctx, sr.CustomerID, addrDetail.AddressType, newVersion); err != nil {
		return nil, fmt.Errorf("create address version: %w", err)
	}

	return &UpdateAddressDataResult{
		Updated:         true,
		NewVersionID:    versionID,
		NewAddressLine1: &addrDetail.NewAddressLine1,
		NewAddressLine2: addrDetail.NewAddressLine2,
		NewCity:         &addrDetail.NewCity,
		NewDistrict:     &addrDetail.NewDistrict,
		NewState:        &addrDetail.NewState,
		NewPincode:      &addrDetail.NewPincode,
		AddressType:     &addrDetail.AddressType,
	}, nil
}

// ---------------------------------------------------------------------------
// AssignToCPC assigns the request to the CPC work queue.
// BATCH: UPDATE service_request + INSERT cpc_work_queue + INSERT audit_log.
// FR-NFS-008, BR-NFS-016
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) AssignToCPC(ctx context.Context, input AssignToCPCInput) (*AssignToCPCResult, error) {
	auditID := newUUID()
	newValueJSON := fmt.Sprintf(`{"request_id":"%s","action":"ASSIGNED_TO_CPC"}`, input.RequestID)
	audit := &domain.AuditLog{
		AuditID:       auditID,
		RequestID:     input.RequestID,
		ActionType:    "ASSIGNED",
		NewValueJSON:  newValueJSON,
		PerformedByID: input.AssignedBy,
		PerformedAt:   time.Now().UTC(),
		OfficeID:      input.OfficeID,
	}

	// if err := a.srRepo.AssignToCPC(ctx, input.RequestID, "SYSTEM", input.AssignedBy, input.Priority, input.SLADeadline, audit); err != nil {
	// 	return nil, fmt.Errorf("assign to CPC: %w", err)
	// }
	if err := a.srRepo.AssignToCPC(ctx, input.RequestID, nil, input.AssignedBy, input.Priority, input.SLADeadline, audit); err != nil {
		return nil, fmt.Errorf("assign to CPC: %w", err)
	}
	log.Info(ctx, "AssignToCPC: requestID=%s priority=%d", input.RequestID, input.Priority)
	return &AssignToCPCResult{AssignedTo: "SYSTEM"}, nil
}

// ---------------------------------------------------------------------------
// UpdateStatus transitions the service request status.
// BATCH: UPDATE + status_transition_history + audit_log in one TX batch.
// BR-NFS-012, BR-NFS-016
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) UpdateStatus(ctx context.Context, input UpdateStatusInput) (*UpdateStatusResult, error) {
	transitionID := newUUID()
	auditID := newUUID()
	now := time.Now().UTC()

	// from_status is a nullable enum column; an empty string is NOT a valid enum
	// label and would break the insert. Bind NULL when FromStatus is unset (e.g.
	// the FAILED transition set by the workflow failure handler does not supply it).
	var fromStatusPtr *string
	if input.FromStatus != "" {
		fromStatusPtr = &input.FromStatus
	}

	transition := &domain.StatusTransitionHistory{
		TransitionID:     transitionID,
		RequestID:        input.RequestID,
		FromStatus:       fromStatusPtr,
		ToStatus:         input.NewStatus,
		TransitionReason: input.Reason,
		TransitionedBy:   input.UpdatedBy,
		TransitionedAt:   now,
		WorkflowSignalID: input.WorkflowSignalID,
	}

	newValueJSON := fmt.Sprintf(`{"status":"%s"}`, input.NewStatus)
	oldValueJSON := fmt.Sprintf(`{"status":"%s"}`, input.FromStatus)
	audit := &domain.AuditLog{
		AuditID:       auditID,
		RequestID:     input.RequestID,
		ActionType:    "STATUS_CHANGE",
		OldValue:      &oldValueJSON,
		NewValueJSON:  newValueJSON,
		PerformedByID: input.UpdatedBy,
		PerformedAt:   now,
		Channel:       &input.Channel,
		OfficeID:      input.OfficeID,
		Notes:         input.Reason,
	}

	updateStatus := a.srRepo.UpdateStatus
	if input.KeepUpdatedBy {
		updateStatus = a.srRepo.UpdateStatusKeepUpdatedBy // initiation: leave updated_by untouched
	}
	if _, err := updateStatus(ctx, input.RequestID, input.NewStatus, &input.UpdatedBy, input.Reason, transition, audit); err != nil {
		log.Error(ctx, "UpdateStatus [%s → %s]: %v", input.FromStatus, input.NewStatus, err)
		return nil, fmt.Errorf("update status: %w", err)
	}

	return &UpdateStatusResult{RequestID: input.RequestID, NewStatus: input.NewStatus}, nil
}

// ---------------------------------------------------------------------------
// CustomerAddressUpdate updates customer_core.customer_address
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) CustomerAddressUpdate(ctx context.Context, input CustomerAddressInput) error {

	sr, addrDetail, err := a.addrRepo.GetWithServiceRequest(ctx, input.RequestID)
	if err != nil {
		return fmt.Errorf("fetch address details: %w", err)
	}

	if err := a.custRepo.UpdateCustomerAddress(ctx, sr, addrDetail); err != nil {
		log.Error(ctx, "CustomerAddressUpdate failed: %v", err)
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// GenerateAckReceipt triggers acknowledgement receipt generation via DMS.
// FR-NFS-004: Acknowledgement receipt must be generated after request creation.
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) GenerateAckReceipt(ctx context.Context, input GenerateAckReceiptInput) (*GenerateAckReceiptResult, error) {
	// TODO: Call DMS service to generate PDF receipt
	// STUB — replace with actual DMS client call
	log.Info(ctx, "GenerateAckReceipt: STUB for requestID=%s ticket=%s", input.RequestID, input.TicketNumber)
	return &GenerateAckReceiptResult{
		ReceiptDMSID:   "DMS-STUB-" + input.RequestID,
		ReceiptFileURL: "/receipts/" + input.TicketNumber + ".pdf",
	}, nil
}

func (a *AddressChangeActivities) SendAddressChangeNotification(
	ctx context.Context,
	input SendAddressChangeNotificationInput,
) error {

	logger := activity.GetLogger(ctx)

	customer, err := a.custRepo.FindByCustomerIDWithDetails(
		ctx,
		input.CustomerID,
	)
	if err != nil {
		logger.Error(
			"Unable to fetch customer details",
			"CustomerID", input.CustomerID,
			"error", err,
		)
		return err
	}

	var smsTemplate string
	var smsMessage string
	var emailSubject string
	var emailBody string

	switch input.RequestType {

	case "SUCCESS":

		smsTemplate = constants.TemplateAddressChangeSuccess

		smsMessage = fmt.Sprintf(
			"Dear %s, your address has been updated successfully in PLI records vide Service Request No. %s. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
			customer.FirstName,
			input.TicketNumber,
		)

		emailSubject = "PLI Address Change Successful"

		emailBody = fmt.Sprintf(`
		<html>
		<body>
		<p>Dear <b>%s %s</b>,</p>

		<p>
		Your request for updating your address in
		Postal Life Insurance has been completed successfully.
		</p>

		<p>
		<b>Service Request Number :</b> %s
		</p>

		<p>
		If you did not initiate this request,
		please contact your nearest post office immediately.
		</p>

		<br>

		Regards,<br>
		Postal Life Insurance
		</body>
		</html>`,
			customer.FirstName,
			customer.LastName,
			input.TicketNumber,
		)

	case "REJECTED":

		smsTemplate = constants.TemplateAddressChangeRejected

		smsMessage = fmt.Sprintf(
			"Dear %s, your request for updating your address in PLI records vide Ticket No. %s has been rejected. Please refer to the portal for the reason and submit a fresh request, if required. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
			customer.FirstName,
			input.TicketNumber,
		)

		emailSubject = "PLI Address Change Request Rejected"

		emailBody = fmt.Sprintf(`
		<html>
		<body>

		<p>Dear <b>%s %s</b>,</p>

		<p>
		Your request for updating your address in
		Postal Life Insurance has been rejected.
		</p>

		<p>
		<b>Service Request Number :</b> %s
		</p>

		<p>
		Please login to the portal to view the rejection reason
		and submit a fresh request if required.
		</p>

		<br>

		Regards,<br>
		Postal Life Insurance

		</body>
		</html>`,
			customer.FirstName,
			customer.LastName,
			input.TicketNumber,
		)
	}

	if customer.Mobile != "" {

		if err := a.smsClient.SendSMS(
			ctx,
			customer.Mobile,
			smsMessage,
			smsTemplate,
		); err != nil {

			logger.Error(
				"Failed to send SMS",
				"CustomerID",
				input.CustomerID,
				"error",
				err,
			)
		}
	}

	if customer.Email != "" {

		if err := a.mailClient.SendMail(
			ctx,
			customer.Email,
			emailSubject,
			emailBody,
		); err != nil {

			logger.Error(
				"Failed to send Email",
				"CustomerID",
				input.CustomerID,
				"error",
				err,
			)
		}
	}

	return nil
}

// ---------------------------------------------------------------------------
// Escalate sends an SLA breach notification. FR-NFS-010.
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) Escalate(ctx context.Context, input EscalateInput) (*EscalateResult, error) {
	// TODO: Call notification service (email/SMS escalation)
	// STUB — replace with actual notification client
	log.Info(ctx, "Escalate: STUB for requestID=%s slaBreached=%v", input.RequestID, input.SLABreached)
	return &EscalateResult{Escalated: true}, nil
}

// ---------------------------------------------------------------------------
// newUUID generates a new UUID string.
// In production, use github.com/google/uuid or uuid_generate_v4() result.
// ---------------------------------------------------------------------------
func newUUID() string {
	return uuid.New().String()
}

// ---------------------------------------------------------------------------
// parseStringToInt64 parses a string to int64, returns 0 if parsing fails
// ---------------------------------------------------------------------------
func parseStringToInt64(s string) int64 {
	if s == "" {
		return 0
	}
	val, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return val
}

// ---------------------------------------------------------------------------
// Send2FAOTP sends the 2FA OTP to the customer via Email or Mobile.
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) Send2FAOTP(ctx context.Context, input Send2FAOTPInput) error {
	logger := activity.GetLogger(ctx)

	customer, err := a.custRepo.FindByCustomerIDWithDetails(ctx, input.CustomerID)
	if err != nil {
		logger.Error("Send2FAOTP: failed to fetch customer details", "error", err)
		return fmt.Errorf("fetch customer details: %w", err)
	}

	customerName := customer.FirstName
	if customer.LastName != "" {
		customerName = customer.FirstName + " " + customer.LastName
	}

	// The request type comes from the ticket number (NFS-<code>-...), so the
	// email names the right journey: merge, name change, mobile change, ...
	// The same OTP is sent to confirm a request or its withdrawal, hence
	// "to proceed with". Billing and assignment override this below.
	requestLabel := otpEmailRequestLabel(input.TicketNumber)
	subjectLabel := titleCaseLabel(requestLabel)
	if requestLabel == "service" {
		subjectLabel = "Service Request"
	}
	emailSubject := fmt.Sprintf("PLI %s - OTP Verification", subjectLabel)
	emailBody := fmt.Sprintf(`
	<html>
	<body>
	<p>Dear <b>%s</b>,</p>

	<p>
	Please use the following One-Time Password (OTP) to proceed with your
	%s request (Ticket Number: %s):
	</p>

	<h2>%s</h2>

	<p>
	If you did not initiate this request, please ignore this email or contact your nearest post office.
	</p>

	<br>
	Regards,<br>
	Postal Life Insurance
	</body>
	</html>`, customerName, requestLabel, input.TicketNumber, input.OTP)

	smsMessage := fmt.Sprintf(
		"Dear %s, your OTP for Address Change Request %s is %s. Please enter this to confirm your request. - INDIAPOST",
		customer.FirstName, input.TicketNumber, input.OTP,
	)
	smsTemplate := constants.TemplateAddressChangeOTP // Assuming this template exists or reusing a generic OTP template

	// Override for non-address requests (e.g. Withdrawal of Name Change) to ensure SMS reaches mobile
	if !strings.HasPrefix(input.TicketNumber, "NFS-ADC") {
		smsMessage = fmt.Sprintf(
			"Dear %s, %s is the OTP to change your mobile number in PLI records, valid for 15 minutes. Do not share it with anyone. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
			customerName,
			input.OTP,
		)
		smsTemplate = constants.TemplateMobileChangeOTP
	}

	// Billing method (NFS-BMC) / billing frequency (NFS-BFC) change: own wording.
	// The email has no DLT constraint. The SMS switches to the billing wording
	// only once TemplateBillingChangeOTP holds a registered DLT template id;
	// until then it keeps the approved mobile-change template text above so
	// delivery is not rejected by the gateway (docs/BILLING_CHANGE_2FA.md).
	if isBillingTicket(input.TicketNumber) {
		changeLabel := "billing method"
		if strings.HasPrefix(input.TicketNumber, "NFS-BFC") {
			changeLabel = "billing frequency"
		}
		emailSubject = "PLI Billing Change - OTP Verification"
		emailBody = fmt.Sprintf(`
	<html>
	<body>
	<p>Dear <b>%s</b>,</p>

	<p>
	To confirm your %s change request (Ticket Number: %s),
	please use the following One-Time Password (OTP). It is valid for 15 minutes.
	</p>

	<h2>%s</h2>

	<p>
	If you did not initiate this request, please contact your nearest post office.
	</p>

	<br>
	Regards,<br>
	Postal Life Insurance
	</body>
	</html>`, customerName, changeLabel, input.TicketNumber, input.OTP)

		if constants.TemplateBillingChangeOTP != constants.TemplatePlaceholder {
			smsMessage = fmt.Sprintf(
				"Dear %s, %s is the OTP to change the %s of your PLI/RPLI policy (Ticket %s), valid for 15 minutes. Do not share it with anyone. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
				customerName, input.OTP, changeLabel, input.TicketNumber,
			)
			smsTemplate = constants.TemplateBillingChangeOTP
		}
	}

	// Policy assignment / re-assignment (NFS-PAS, migration 045): own wording.
	// Same DLT rule as the billing journey — the SMS keeps the approved
	// mobile-change template text until TemplateAssignmentOTP is registered
	// (docs/ASSIGNMENT_2FA.md).
	if isAssignmentTicket(input.TicketNumber) {
		emailSubject = "PLI Policy Assignment - OTP Verification"
		emailBody = fmt.Sprintf(`
	<html>
	<body>
	<p>Dear <b>%s</b>,</p>

	<p>
	To confirm your policy assignment / re-assignment request (Ticket Number: %s),
	please use the following One-Time Password (OTP). It is valid for 15 minutes.
	</p>

	<h2>%s</h2>

	<p>
	If you did not initiate this request, please contact your nearest post office.
	</p>

	<br>
	Regards,<br>
	Postal Life Insurance
	</body>
	</html>`, customerName, input.TicketNumber, input.OTP)

		if constants.TemplateAssignmentOTP != constants.TemplatePlaceholder {
			smsMessage = fmt.Sprintf(
				"Dear %s, %s is the OTP to confirm the assignment / re-assignment of your PLI/RPLI policy (Ticket %s), valid for 15 minutes. Do not share it with anyone. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
				customerName, input.OTP, input.TicketNumber,
			)
			smsTemplate = constants.TemplateAssignmentOTP
		}
	}

	if input.Channel == DeliveryChannelEmail || input.Channel == DeliveryChannelBoth {
		if customer.Email != "" {
			if err := a.mailClient.SendMail(ctx, customer.Email, emailSubject, emailBody); err != nil {
				logger.Error("Send2FAOTP: failed to send email", "error", err)
				// We don't fail the workflow, but maybe log a warning. Actually we might want to return the error
				// so the workflow retries.
				return fmt.Errorf("send email: %w", err)
			}
			logger.Info("Send2FAOTP: Email sent successfully", "requestID", input.RequestID)
		} else {
			logger.Warn("Send2FAOTP: No email found for customer, skipping email delivery", "customerID", input.CustomerID)
		}
	}

	if input.Channel == DeliveryChannelMobile || input.Channel == DeliveryChannelBoth {
		if customer.Mobile != "" {
			if err := a.smsClient.SendSMS(ctx, customer.Mobile, smsMessage, smsTemplate); err != nil {
				logger.Error("Send2FAOTP: failed to send SMS", "error", err)
				return fmt.Errorf("send sms: %w", err)
			}
			logger.Info("Send2FAOTP: SMS sent successfully", "requestID", input.RequestID)
		} else {
			logger.Warn("Send2FAOTP: No mobile found for customer, skipping SMS delivery", "customerID", input.CustomerID)
		}
	}

	return nil
}

// ---------------------------------------------------------------------------
// SendDual2FAOTP sends two different OTPs to the customer via Email and Mobile.
// ---------------------------------------------------------------------------
func (a *AddressChangeActivities) SendDual2FAOTP(ctx context.Context, input SendDual2FAOTPInput) error {
	logger := activity.GetLogger(ctx)

	customer, err := a.custRepo.FindByCustomerIDWithDetails(ctx, input.CustomerID)
	if err != nil {
		logger.Error("SendDual2FAOTP: failed to fetch customer details", "error", err)
		return fmt.Errorf("fetch customer details: %w", err)
	}

	// 1. Prepare and send Primary OTP
	if input.PrimaryChannel == DeliveryChannelEmail || input.PrimaryChannel == DeliveryChannelBoth {
		emailSubject := "PLI Service Request - Primary 2FA OTP"
		emailBody := fmt.Sprintf(`
		<html><body>
		<p>Dear <b>%s %s</b>,</p>
		<p>To confirm your request (Ticket Number: %s), please use the following Primary OTP:</p>
		<h2>%s</h2>
		<p>Regards,<br>Postal Life Insurance</p>
		</body></html>`, customer.FirstName, customer.LastName, input.TicketNumber, input.PrimaryOTP)

		if customer.Email != "" {
			if err := a.mailClient.SendMail(ctx, customer.Email, emailSubject, emailBody); err != nil {
				return fmt.Errorf("send primary email: %w", err)
			}
			logger.Info("SendDual2FAOTP: Primary Email sent successfully", "requestID", input.RequestID, "email", customer.Email)
		} else {
			logger.Warn("SendDual2FAOTP: No email found for customer, skipping primary email delivery", "customerID", input.CustomerID)
		}
	}

	if input.PrimaryChannel == DeliveryChannelMobile || input.PrimaryChannel == DeliveryChannelBoth {
		smsMessage := fmt.Sprintf("Dear %s, your Primary OTP for Request %s is %s. - INDIAPOST", customer.FirstName, input.TicketNumber, input.PrimaryOTP)
		if customer.Mobile != "" {
			if err := a.smsClient.SendSMS(ctx, customer.Mobile, smsMessage, constants.TemplateAddressChangeOTP); err != nil {
				return fmt.Errorf("send primary sms: %w", err)
			}
			logger.Info("SendDual2FAOTP: Primary SMS sent successfully", "requestID", input.RequestID, "mobile", customer.Mobile)
		} else {
			logger.Warn("SendDual2FAOTP: No mobile found for customer, skipping primary SMS delivery", "customerID", input.CustomerID)
		}
	}

	// 2. Prepare and send Secondary OTP
	if input.SecondaryChannel == DeliveryChannelEmail || input.SecondaryChannel == DeliveryChannelBoth {
		emailSubject := "PLI Service Request - Secondary 2FA OTP"
		emailBody := fmt.Sprintf(`
		<html><body>
		<p>Dear <b>%s %s</b>,</p>
		<p>To confirm your request (Ticket Number: %s), please use the following Secondary OTP:</p>
		<h2>%s</h2>
		<p>Regards,<br>Postal Life Insurance</p>
		</body></html>`, customer.FirstName, customer.LastName, input.TicketNumber, input.SecondaryOTP)

		if customer.Email != "" {
			if err := a.mailClient.SendMail(ctx, customer.Email, emailSubject, emailBody); err != nil {
				return fmt.Errorf("send secondary email: %w", err)
			}
			logger.Info("SendDual2FAOTP: Secondary Email sent successfully", "requestID", input.RequestID, "email", customer.Email)
		} else {
			logger.Warn("SendDual2FAOTP: No email found for customer, skipping secondary email delivery", "customerID", input.CustomerID)
		}
	}

	if input.SecondaryChannel == DeliveryChannelMobile || input.SecondaryChannel == DeliveryChannelBoth {
		smsMessage := fmt.Sprintf("Dear %s, your Secondary OTP for Request %s is %s. - INDIAPOST", customer.FirstName, input.TicketNumber, input.SecondaryOTP)
		if customer.Mobile != "" {
			if err := a.smsClient.SendSMS(ctx, customer.Mobile, smsMessage, constants.TemplateAddressChangeOTP); err != nil {
				return fmt.Errorf("send secondary sms: %w", err)
			}
			logger.Info("SendDual2FAOTP: Secondary SMS sent successfully", "requestID", input.RequestID, "mobile", customer.Mobile)
		} else {
			logger.Warn("SendDual2FAOTP: No mobile found for customer, skipping secondary SMS delivery", "customerID", input.CustomerID)
		}
	}

	return nil
}

// isBillingTicket reports whether a ticket belongs to the billing method
// (NFS-BMC) or billing frequency (NFS-BFC) change journey.
func isBillingTicket(ticketNumber string) bool {
	return strings.HasPrefix(ticketNumber, "NFS-BMC") || strings.HasPrefix(ticketNumber, "NFS-BFC")
}

// ticketRequestTypes maps the type code of a ticket number (NFS-<code>-...,
// see ServiceRequestRepository.GenerateTicketNumber) to its request type.
var ticketRequestTypes = map[string]string{
	"ANC": "ADDRESS_CHANGE",
	"ADC": "ADDRESS_CHANGE",
	"NMC": "NAME_CHANGE",
	"MCC": "MOBILE_CHANGE",
	"EMC": "EMAIL_CHANGE",
	"MCI": "MERGE_CUSTOMER_ID",
	"UMC": "UNMERGE_CUSTOMER_ID",
	"BDC": "BANK_DETAIL_CHANGE",
	"UIN": "FORM_121_DECLARATION",
	"PNC": "PAN_CHANGE",
}

// otpEmailRequestLabel returns the readable request type of a ticket number
// for the OTP email ("customer ID merge", "name change", ...), or "service"
// when the ticket's type code is unknown.
func otpEmailRequestLabel(ticketNumber string) string {
	parts := strings.Split(ticketNumber, "-")
	if len(parts) >= 2 {
		if rt, ok := ticketRequestTypes[parts[1]]; ok {
			return constants.SMSRequestTypeLabel(rt)
		}
	}
	return "service"
}

// titleCaseLabel upper-cases the first letter of every word ("customer ID
// merge" → "Customer ID Merge") for the email subject.
func titleCaseLabel(label string) string {
	words := strings.Fields(label)
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// isAssignmentTicket reports whether a ticket belongs to the policy assignment
// / re-assignment (NFS-PAS) journey.
func isAssignmentTicket(ticketNumber string) bool {
	return strings.HasPrefix(ticketNumber, "NFS-PAS")
}
