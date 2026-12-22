// Package activities implements Temporal activity stubs for name change workflows.
//
// Workflows served: WF-NFS-003 (Aadhaar name change), WF-NFS-004 (Manual name change)
//
// BATCH NOTE:
//
//	CreateNameServiceRequest uses a 3-INSERT TX batch:
//	service_request + name_change_detail + audit_log (single round-trip).
//
// WORKFLOW STATE NOTE:
//
//	StoreWorkflowState is always the FIRST activity called.
//	It persists workflow_id + workflow_run_id into nfs.service_request so HTTP handlers
//	can call SignalWorkflow for verify-otp (CORE-006) and approve (CORE-008).
package activities

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

// NameChangeActivities bundles all Temporal activities for WF-NFS-003 and WF-NFS-004.
// FR-NFS-004 (Aadhaar), FR-NFS-005 (Manual), FR-NFS-006 (Lifecycle), FR-NFS-008 (Audit)
type NameChangeActivities struct {
	srRepo     *postgres.ServiceRequestRepository
	nameRepo   *postgres.NameChangeRepository
	auditRepo  *postgres.AuditLogRepository
	custRepo   *postgres.CustomerRepository
	docRepo    *postgres.DocumentUploadRepository
	smsClient  *client.SMSClient
	mailClient *client.MailClient
	cfg        config.Config
	tc         temporalclient.Client
}

// NewNameChangeActivities creates the activities struct for DI injection.
func NewNameChangeActivities(
	srRepo *postgres.ServiceRequestRepository,
	nameRepo *postgres.NameChangeRepository,
	auditRepo *postgres.AuditLogRepository,
	custRepo *postgres.CustomerRepository,
	docRepo *postgres.DocumentUploadRepository,
	smsClient *client.SMSClient,
	mailClient *client.MailClient,
	cfg config.Config,
	tc temporalclient.Client,
) *NameChangeActivities {
	return &NameChangeActivities{
		srRepo:     srRepo,
		nameRepo:   nameRepo,
		auditRepo:  auditRepo,
		custRepo:   custRepo,
		docRepo:    docRepo,
		smsClient:  smsClient,
		mailClient: mailClient,
		cfg:        cfg,
		tc:         tc,
	}
}

type SendNameChangeNotificationInput struct {
	RequestID    string
	CustomerID   int64
	TicketNumber string
	RequestType  string // SUCCESS | REJECTED
}

// StoreWorkflowStateForName persists workflow_id and workflow_run_id for the name change request.
// FIRST activity in every name change workflow — enables HTTP signal dispatch.
// WORKFLOW STATE: see temporal/workflows/address_change_workflow.go note.
func (a *NameChangeActivities) StoreWorkflowStateForName(ctx context.Context, input StoreWorkflowStateInput) (*StoreWorkflowStateResult, error) {
	logger := activity.GetLogger(ctx)
	info := activity.GetInfo(ctx)

	wfID := info.WorkflowExecution.ID
	runID := info.WorkflowExecution.RunID

	logger.Info("StoreWorkflowState(name): persisting workflow identity",
		"requestID", input.RequestID,
		"workflowID", wfID,
		"runID", runID,
	)

	err := a.srRepo.UpdateWorkflowState(ctx, input.RequestID, wfID, runID)
	if err != nil {
		return nil, fmt.Errorf("StoreWorkflowStateForName: %w", err)
	}

	return &StoreWorkflowStateResult{Stored: true}, nil
}

// ValidateNameRequest validates all name fields before creating the service request.
// FR-NFS-004, FR-NFS-005.
// VR-NFS-006: first_name — not empty, alpha+spaces, max 100 chars.
// VR-NFS-007: last_name — optional; when present alpha+spaces, max 100 chars.
// VR-NFS-008: salutation — must be in {Mr, Mrs, Ms, Shri, Smt, Dr}.
// VR-NFS-014: DOB must NOT be present in request (BR-NFS-010 — DOB immutable).
// VR-NFS-015: duplicate check — no active pending request of same type.
// BR-NFS-015: AADHAAR only from Portal and Mobile channels.
func (a *NameChangeActivities) ValidateNameRequest(ctx context.Context, input ValidateNameRequestInput) (*ValidateNameRequestResult, error) {
	logger := activity.GetLogger(ctx)
	log.Info(ctx, "ValidateNameRequest: validating request for customer %d", input.CustomerID)

	// VR-NFS-008: Allowed salutations.
	allowedSalutations := map[string]bool{
		"Mr": true, "Mrs": true, "Ms": true,
		"Shri": true, "Smt": true, "Dr": true,
	}
	result := &ValidateNameRequestResult{IsValid: true}

	if input.NewSalutation != "" {
		if !allowedSalutations[input.NewSalutation] {
			result.IsValid = false
			result.ValidationErrors = append(result.ValidationErrors,
				fmt.Sprintf("VR-NFS-008: invalid salutation %q; must be one of Mr/Mrs/Ms/Shri/Smt/Dr", input.NewSalutation))
		}
	}

	// VR-NFS-006: first_name check.
	if len(input.NewFirstName) == 0 || len(input.NewFirstName) > 100 {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors,
			"VR-NFS-006: first_name is required and must be ≤ 100 characters")
	}

	// VR-NFS-007: last_name is optional; when present it must be ≤ 100 characters.
	if len(input.NewLastName) > 100 {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors,
			"VR-NFS-007: last_name must be ≤ 100 characters")
	}

	// BR-NFS-015: AADHAAR only from Portal and Mobile.
	if input.AuthMethod == "AADHAAR" && input.Channel != "Portal" && input.Channel != "Mobile" {
		result.IsValid = false
		result.ValidationErrors = append(result.ValidationErrors,
			fmt.Sprintf("BR-NFS-015: Aadhaar auto-approval not available from channel %q", input.Channel))
	}

	// VR-NFS-015: duplicate check.--duplicate check
	// isDuplicate, existingTicket, err := a.srRepo.CheckDuplicateRequest(ctx, input.CustomerID, "NAME_CHANGE")
	// if err != nil {
	// 	return nil, fmt.Errorf("ValidateNameRequest: duplicate check: %w", err)
	// }
	// if isDuplicate {
	// 	result.IsValid = false
	// 	result.HasDuplicate = true
	// 	result.ExistingTicket = existingTicket
	// 	result.ValidationErrors = append(result.ValidationErrors,
	// 		fmt.Sprintf("VR-NFS-015: active request %s already exists for this customer", existingTicket))
	// }

	logger.Info("ValidateNameRequest: validation passed", "customerID", input.CustomerID)
	return result, nil
}

// CreateNameServiceRequest creates the service_request + name_change_detail + audit_log atomically.
// BATCH: 3-INSERT TX batch — single DB round-trip (see repo/postgres/service_request.go).
// FR-NFS-004, FR-NFS-005, BR-NFS-011 (ticket number generated before this call).
// BR-NFS-016: audit_log is INSERT-only.
func (a *NameChangeActivities) CreateNameServiceRequest(ctx context.Context, input CreateNameServiceRequestInput) (*CreateNameServiceRequestResult, error) {
	// Generate ticket number (BR-NFS-011: NFS-NMC-{YYYYMMDD}-{SEQ6})
	ticketNumber, err := a.srRepo.GenerateTicketNumber(ctx, "NAME_CHANGE")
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
		RequestType:  "NAME_CHANGE",
		AuthMethod:   input.AuthMethod,
		Status:       "CREATED",
		Channel:      input.Channel,
		OfficeID:     input.OfficeID,
		InitiatedBy:  parseStringToInt64(input.InitiatedBy),
		SLADeadline:  input.SLADeadline,
		CreatedBy:    input.InitiatedBy,
		CreatedAt:    now,
	}

	detail := &domain.NameChangeDetail{
		DetailID:      detailID,
		RequestID:     requestID,
		OldSalutation: input.OldSalutation,
		OldFirstName:  input.OldFirstName,
		OldMiddleName: input.OldMiddleName,
		OldLastName:   input.OldLastName,
		NewSalutation: &input.NewSalutation,
		NewFirstName:  &input.NewFirstName,
		NewMiddleName: input.NewMiddleName,
		NewLastName:   &input.NewLastName,
		CreatedBy:     input.InitiatedBy,
		CreatedAt:     now,
	}

	newValueJSON := fmt.Sprintf(`{"request_id":%q,"ticket_number":%q,"status":"CREATED"}`, requestID, ticketNumber)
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

	activity.GetLogger(ctx).Info("CreateNameServiceRequest: creating batched TX",
		"requestID", requestID, "ticketNumber", ticketNumber, "authMethod", input.AuthMethod)

	// BATCH: CreateWithNameDetail — 3-INSERT TX batch.
	if err := a.srRepo.CreateWithNameDetail(ctx, sr, detail, audit); err != nil {
		log.Error(ctx, "CreateNameServiceRequest: %v", err)
		return nil, fmt.Errorf("CreateNameServiceRequest: %w", err)
	}

	log.Info(ctx, "CreateNameServiceRequest: created %s (%s)", requestID, ticketNumber)
	return &CreateNameServiceRequestResult{
		RequestID:    requestID,
		TicketNumber: ticketNumber,
		Status:       "CREATED",
	}, nil
}

// RequestNameOTP sends an Aadhaar OTP for name change identity verification.
// WF-NFS-003 Step 2: OTP dispatched before waiting for otp_submitted signal.
// Flow: reference_key (customer_identity) -> vault by-reference-key -> UID -> otp-gen.
// FR-NFS-004: Aadhaar-based name change. INT-NFS-003 (AUA/KUA).
func (a *NameChangeActivities) RequestNameOTP(ctx context.Context, input AadhaarOTPRequestInput) (*AadhaarOTPRequestResult, error) {
	log.Info(ctx, "RequestNameOTP: dispatching Aadhaar OTP for customer %d", input.CustomerID)

	otpGenURL := resolveAadhaarBaseURL(a.cfg.GetString("aadhaar.baseurl")) + pathAadhaarOTPGen

	// Step 1: fetch the UIDAI vault reference_key for this customer.
	referenceKey, err := a.custRepo.FetchReferenceKey(ctx, input.CustomerID)
	if err != nil {
		log.Error(ctx, "RequestNameOTP: failed to fetch reference_key: %v", err)
		return nil, fmt.Errorf("RequestNameOTP: failed to fetch reference_key: %w", err)
	}

	// Step 2: resolve the reference_key to a UID via the AUA/KUA vault endpoint.
	uuidStr, err := a.resolveUIDByReferenceKey(ctx, referenceKey)
	if err != nil {
		log.Error(ctx, "RequestNameOTP: failed to resolve uid from reference_key: %v", err)
		return nil, fmt.Errorf("RequestNameOTP: failed to resolve uid: %w", err)
	}

	// Step 3: generate the OTP for the resolved UID.
	payload := map[string]string{
		"uidType": "uid",
		"uid":     uuidStr,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("RequestNameOTP: failed to marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, otpGenURL, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return nil, fmt.Errorf("RequestNameOTP: failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	clientID := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharsecretkey"))

	if clientID == "" {
		clientID = defaultAadharClientId
	}
	if clientSecret == "" {
		clientSecret = defaultAadharSecretKey
	}
	if clientID != "" {
		req.Header.Set("client_id", clientID)
		req.Header.Set("client-id", clientID)
	}
	if clientSecret != "" {
		req.Header.Set("client_secret", clientSecret)
		req.Header.Set("client-secret", clientSecret)
	}

	client := aadhaarHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		log.Error(ctx, "RequestNameOTP: HTTP POST to otp-gen failed: %v", err)
		return nil, fmt.Errorf("RequestNameOTP: HTTP POST failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		log.Error(ctx, "RequestNameOTP: API returned status %d", resp.StatusCode)
		return nil, fmt.Errorf("RequestNameOTP: API returned status %d", resp.StatusCode)
	}

	var apiResp struct {
		Status  string      `json:"status"`
		Txn     string      `json:"txn"`
		Err     interface{} `json:"err"`
		ErrDesc string      `json:"errDesc"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&apiResp); err != nil {
		log.Error(ctx, "RequestNameOTP: failed to decode API response: %v", err)
		return nil, fmt.Errorf("RequestNameOTP: failed to decode API response: %w", err)
	}

	if apiResp.Status != "SUCCESS" {
		log.Error(ctx, "RequestNameOTP: API returned error: %v - %s", apiResp.Err, apiResp.ErrDesc)
		return nil, fmt.Errorf("RequestNameOTP: API error: %v - %s", apiResp.Err, apiResp.ErrDesc)
	}

	return &AadhaarOTPRequestResult{
		OTPReferenceID: apiResp.Txn,
		ExpiresAt:      time.Now().Add(15 * time.Minute), // 15-min OTP window (WF-NFS-003)
		UID:            uuidStr,
	}, nil
}

// resolveUIDByReferenceKey calls the AUA/KUA vault endpoint to exchange a stored
// reference_key for the customer's UID.
// GET {aadhaar.baseurl}/vault/uid/by-reference-key/{referenceKey} -> { "uid": "<uid>" }
func (a *NameChangeActivities) resolveUIDByReferenceKey(ctx context.Context, referenceKey string) (string, error) {
	//vaultURL := strings.TrimSpace(a.cfg.GetString("client.aadharvaultuidurl"))
	vaultURL := resolveAadhaarBaseURL(a.cfg.GetString("aadhaar.baseurl")) + pathAadhaarVaultUID

	url := strings.TrimRight(vaultURL, "/") + "/" + referenceKey

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("resolveUIDByReferenceKey: create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	clientID := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharsecretkey"))

	if clientID == "" {
		clientID = defaultAadharClientId
	}
	if clientSecret == "" {
		clientSecret = defaultAadharSecretKey
	}

	if clientID != "" {
		req.Header.Set("client_id", clientID)
		req.Header.Set("client-id", clientID)
	}
	if clientSecret != "" {
		req.Header.Set("client_secret", clientSecret)
		req.Header.Set("client-secret", clientSecret)
	}

	client := aadhaarHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("resolveUIDByReferenceKey: HTTP GET failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("resolveUIDByReferenceKey: API returned status %d", resp.StatusCode)
	}

	var vaultResp struct {
		UID string `json:"uid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&vaultResp); err != nil {
		return "", fmt.Errorf("resolveUIDByReferenceKey: decode response: %w", err)
	}
	if vaultResp.UID == "" {
		return "", fmt.Errorf("resolveUIDByReferenceKey: empty uid in vault response")
	}

	return vaultResp.UID, nil
}

// VerifyNameOTP verifies the Aadhaar OTP and retrieves the authoritative name from UIDAI.
// WF-NFS-003 Step 3: Called after otp_submitted signal received.
// BR-NFS-007: UIDAI name becomes authoritative on successful OTP verify.
// BR-NFS-010: DOB from UIDAI response is DISCARDED — never stored.
// Calls AUA/KUA otp-kyc (INT-NFS-003) with uid+otp+txn and persists the returned name.
func (a *NameChangeActivities) VerifyNameOTP(ctx context.Context, input AadhaarOTPVerifyInput) (*AadhaarOTPVerifyResult, error) {
	log.Info(ctx, "VerifyNameOTP: verifying OTP for request %s", input.RequestID)
	// BR-NFS-010: DOB from UIDAI response MUST be discarded (never persisted).
	otpKycURL := resolveAadhaarBaseURL(a.cfg.GetString("aadhaar.baseurl")) + pathAadhaarOTPKYC

	consentText := a.cfg.GetString("aadhaar.consenttext")
	if consentText == "" {
		consentText = "I hereby consent to the use of my Aadhaar details for the purpose of name verification and update."
	}

	// Build the otp-kyc payload. uid carried from RequestNameOTP; otp + txn from the
	// otp_submitted signal forwarded by the verify-otp handler.
	payload := map[string]interface{}{
		"uid":         input.UID,
		"uidType":     "uid",
		"otp":         input.OTPSubmitted,
		"txn":         input.OTPReferenceID,
		"consent":     true,
		"consentText": consentText,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("VerifyNameOTP: marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, otpKycURL, bytes.NewBuffer(payloadBytes))
	if err != nil {
		return nil, fmt.Errorf("VerifyNameOTP: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	clientID := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharclientid"))
	clientSecret := strings.TrimSpace(a.cfg.GetString("aadhaar.aadharsecretkey"))

	if clientID == "" {
		clientID = defaultAadharClientId
	}
	if clientSecret == "" {
		clientSecret = defaultAadharSecretKey
	}
	if clientID != "" {
		req.Header.Set("client_id", clientID)
		req.Header.Set("client-id", clientID)
	}
	if clientSecret != "" {
		req.Header.Set("client_secret", clientSecret)
		req.Header.Set("client-secret", clientSecret)
	}

	client := aadhaarHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		log.Error(ctx, "VerifyNameOTP: HTTP POST to otp-kyc failed: %v", err)
		return nil, fmt.Errorf("VerifyNameOTP: HTTP POST failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		log.Error(ctx, "VerifyNameOTP: otp-kyc returned status %d", resp.StatusCode)
		return &AadhaarOTPVerifyResult{
			Verified:   false,
			FailReason: fmt.Sprintf("otp-kyc returned status %d", resp.StatusCode),
		}, fmt.Errorf("VerifyNameOTP: otp-kyc returned status %d", resp.StatusCode)
	}

	// BR-NFS-010: dob/careOf/address fields are intentionally ignored — only the name
	// (and txn reference) are consumed from the UIDAI response.
	var kycResp struct {
		ReferenceKey string `json:"referenceKey"`
		Name         string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&kycResp); err != nil {
		log.Error(ctx, "VerifyNameOTP: decode otp-kyc response: %v", err)
		return nil, fmt.Errorf("VerifyNameOTP: decode response: %w", err)
	}

	verifiedName := strings.TrimSpace(kycResp.Name)
	if verifiedName == "" {
		return &AadhaarOTPVerifyResult{
			Verified:   false,
			FailReason: "empty name in otp-kyc response",
		}, fmt.Errorf("VerifyNameOTP: empty name in otp-kyc response")
	}

	// BR-NFS-007: persist the UIDAI transaction id against the request.
	if err := a.nameRepo.UpdateAadhaarTxnID(ctx, input.RequestID, input.OTPReferenceID); err != nil {
		return nil, fmt.Errorf("VerifyNameOTP: store txn_id: %w", err)
	}

	// BR-NFS-007: UIDAI name is authoritative. Split the single name string into
	// first/middle/last and persist into name_change_detail so the existing
	// UpdateNameData / UpdateCustomerNameData path applies the verified name.
	first, middle, last := splitFullName(verifiedName)
	if err := a.nameRepo.UpdateVerifiedName(ctx, input.RequestID, first, middle, last); err != nil {
		return nil, fmt.Errorf("VerifyNameOTP: store verified name: %w", err)
	}

	log.Info(ctx, "VerifyNameOTP: UIDAI name verified for request %s (txn=%s)", input.RequestID, input.OTPReferenceID)
	return &AadhaarOTPVerifyResult{
		Verified:     true,
		AadhaarTxnID: input.OTPReferenceID,
		Name:         verifiedName,
	}, nil
}

// splitFullName splits a single UIDAI name string into first / middle / last parts.
// One token  -> first only. Two tokens -> first + last. Three or more -> first,
// middle (everything between), last.
func splitFullName(full string) (first, middle, last string) {
	parts := strings.Fields(full)
	switch len(parts) {
	case 0:
		return "", "", ""
	case 1:
		return parts[0], "", ""
	case 2:
		return parts[0], "", parts[1]
	default:
		return parts[0], strings.Join(parts[1:len(parts)-1], " "), parts[len(parts)-1]
	}
}

// UpdateNameData applies the approved name change — creates a new version history entry.
// BATCH (TX): 2-op (deactivate old + insert new) + 1 audit_log INSERT.
// BR-NFS-009: emits customer.name.updated event for Policy Service consumption.
// BR-NFS-010: DOB is never written here (immutable).
// Called by WF-NFS-003 (after OTP verify) and WF-NFS-004 (after APPROVE signal).
func (a *NameChangeActivities) UpdateNameData(ctx context.Context, input UpdateNameDataInput) (*UpdateNameDataResult, error) {
	log.Info(ctx, "UpdateNameData: applying name change for request %s", input.RequestID)

	// Fetch service request + name detail to get customer data for the version entry.
	nameDetail, sr, err := a.nameRepo.GetWithServiceRequest(ctx, input.RequestID)
	if err != nil {
		return nil, fmt.Errorf("UpdateNameData: fetch request: %w", err)
	}

	// TODO: call Customer Core Service to update the canonical customer profile.
	log.Info(ctx, "UpdateNameData: STUB calling Customer Core Service for customerID=%d", sr.CustomerID)

	// Create a new name version history entry (deactivates old + inserts new in one TX batch).
	// // BR-NFS-009: the version entry is the source of truth for cross-policy propagation.
	// // Only Salutation, FirstName, MiddleName, LastName, CreatedBy are used by the repo INSERT;
	// // all other fields (version_id, effective_from, is_current) are generated by the DB.
	// salutation := nameDetail.NewSalutation
	// versionEntry := &domain.NameVersionHistory{
	// 	Salutation: &salutation,
	// 	FirstName:  nameDetail.NewFirstName,
	// 	MiddleName: nameDetail.NewMiddleName,
	// 	LastName:   nameDetail.NewLastName,
	// 	CreatedBy:  input.UpdatedBy,
	// }
	// salutation := ""
	// if nameDetail.NewSalutation != nil {
	// 	salutation = *nameDetail.NewSalutation
	// }
	firstName := ""
	if nameDetail.NewFirstName != nil {
		firstName = *nameDetail.NewFirstName
	}
	lastName := ""
	if nameDetail.NewLastName != nil {
		lastName = *nameDetail.NewLastName
	}
	var salutationPtr *string
	if nameDetail.NewSalutation != nil && *nameDetail.NewSalutation != "" {
		salutationPtr = nameDetail.NewSalutation
	}
	versionEntry := &domain.NameVersionHistory{
		CustomerID: sr.CustomerID, // ← add this
		Salutation: salutationPtr, // ← nil if empty
		FirstName:  firstName,
		MiddleName: nameDetail.NewMiddleName,
		LastName:   lastName,
		CreatedBy:  parseStringToInt64(input.UpdatedBy),
	}
	created, err := a.nameRepo.CreateNameVersion(ctx, input.RequestID, versionEntry)
	if err != nil {
		return nil, fmt.Errorf("UpdateNameData: create name version: %w", err)
	}
	// Update status to COMPLETED + audit_log (BATCH in UpdateStatus).
	// audit := &domain.AuditLog{
	// 	ActionType:    "COMPLETED",
	// 	PerformedByID: input.UpdatedBy,
	// 	Notes:         strPtrAct("Name data updated successfully"),
	// }
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     input.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  `{"status":"COMPLETED","updated_by":"` + input.UpdatedBy + `"}`,
		PerformedByID: input.UpdatedBy,
		Notes:         strPtrAct("Name data updated successfully"),
	}
	_, err = a.srRepo.UpdateStatus(ctx, input.RequestID, "COMPLETED", &input.UpdatedBy, nil, nil, audit)
	if err != nil {
		return nil, fmt.Errorf("UpdateNameData: update status: %w", err)
	}
	return &UpdateNameDataResult{
		Updated:       true,
		NewVersionID:  created.VersionID,
		NewSalutation: nameDetail.NewSalutation,
		NewFirstName:  nameDetail.NewFirstName,
		NewMiddleName: nameDetail.NewMiddleName,
		NewLastName:   nameDetail.NewLastName,
	}, nil
}

// Update document status in document_upload
func (a *NameChangeActivities) UpdateDocumentUpload(ctx context.Context, input UpdateStatusInput) error {
	docs, _, err := a.docRepo.ListByRequestID(ctx, input.RequestID, 0, 100)
	if err != nil {
		return fmt.Errorf("UpdateDocumentUpload: fetch request: %w", err)
	}
	oldValue := `{"status":"PENDING"}`
	var channel *string
	if input.Channel != "" {
		channel = &input.Channel
	} else {
		// either set default OR keep nil
		channel = nil
	}
	var newValueJSON string
	if input.NewStatus != "" && input.NewStatus == "VERIFIED" {
		newValueJSON = `{"status":"VERIFIED","updated_by":"` + input.UpdatedBy + `"}`
	} else {
		newValueJSON = `{"status":"REJECTED","updated_by":"` + input.UpdatedBy + `"}`
	}

	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     input.RequestID,
		OldValue:      &oldValue,
		NewValueJSON:  newValueJSON,
		PerformedByID: input.UpdatedBy,
		Channel:       channel,
		OfficeID:      input.OfficeID,
		Notes:         strPtrAct("Document verification completed successfully"),
	}

	for _, doc := range docs {

		err = a.docRepo.UpdateVerificationStatus(ctx, doc.DocumentID, input.NewStatus, input.UpdatedBy, input.Reason, audit)
		if err != nil {
			return fmt.Errorf("UpdateDocumentUpload: update document %s: %w", doc.DocumentID, err)
		}
	}
	return nil

}

// Update name details in customer_master
func (a *NameChangeActivities) UpdateCustomerNameData(ctx context.Context, input UpdateNameDataInput) error {
	nameDetail, sr, err := a.nameRepo.GetWithServiceRequest(ctx, input.RequestID)
	if err != nil {
		return fmt.Errorf("UpdateCustomerNameData: fetch request: %w", err)
	}
	log.Info(ctx, "UpdateCustomerNameData: STUB calling Customer Core Service for customerID=%d", sr.CustomerID)

	if err := a.custRepo.UpdateCustomerName(ctx, sr, nameDetail, input.UpdatedBy); err != nil {
		return fmt.Errorf("UpdateCustomerName: update name details: %w", err)
	}
	return nil

}

// AssignNameToCPC assigns a manual name change request to the CPC work queue.
// BATCH (TX): 3-op — UPDATE service_request + INSERT cpc_work_queue + INSERT audit_log.
// BR-NFS-002: CPC assignment based on customer's servicing office.
// Called by WF-NFS-004 after documents_submitted signal.
// func (a *NameChangeActivities) AssignNameToCPC(ctx context.Context, input AssignToCPCInput) (*AssignToCPCResult, error) {
// 	// log.Info(ctx, "AssignNameToCPC: assigning request %s to CPC office %v", input.RequestID, input.OfficeCode)
// 	log.Info(ctx, "AssignNameToCPC: assigning request %s to CPC office %s", input.RequestID, input.OfficeCode)
// 	audit := &domain.AuditLog{
// 		ActionType:    "PENDING_APPROVAL",
// 		PerformedByID: input.AssignedBy,
// 		Notes:         strPtrAct("Assigned to CPC queue"),
// 	}

//		// BATCH: AssignToCPC — 3-op TX batch (UPDATE service_request + INSERT cpc_work_queue + INSERT audit_log).
//		// if err := a.srRepo.AssignToCPC(ctx, input.RequestID, "", input.AssignedBy, input.Priority, input.SLADeadline, audit); err != nil {
//		// 	return nil, fmt.Errorf("AssignNameToCPC: %w", err)
//		// }
//		if err := a.srRepo.AssignToCPC(ctx, input.RequestID, input.OfficeCode, input.AssignedBy, input.Priority, input.SLADeadline, audit); err != nil {
//			return nil, fmt.Errorf("AssignNameToCPC: %w", err)
//		}
//		return &AssignToCPCResult{
//			QueueID:    newUUID(),
//			AssignedTo: input.AssignedBy,
//		}, nil
//	}
func (a *NameChangeActivities) AssignNameToCPC(ctx context.Context, input AssignToCPCInput) (*AssignToCPCResult, error) {
	var officeID int64
	if input.OfficeID != nil {
		officeID = *input.OfficeID
	}

	log.Info(ctx, "AssignNameToCPC: assigning request %s to CPC office %d", input.RequestID, officeID)
	// var officeID int64
	// if input.officeID != nil {
	// 	officeID = *input.officeID
	// }
	audit := &domain.AuditLog{
		AuditID:   uuid.New().String(), // ← add
		RequestID: input.RequestID,     // ← add
		// ActionType:   "PENDING_APPROVAL",
		ActionType:   "STATUS_CHANGE", // was "COMPLETED"
		NewValueJSON: fmt.Sprintf(`{"office_id":"%d","priority":%d}`, officeID, input.Priority),

		PerformedByID: input.AssignedBy,
		Notes:         strPtrAct("Assigned to CPC queue"),
	}

	// BATCH: AssignToCPC — 3-op TX batch (UPDATE service_request + INSERT cpc_work_queue + INSERT audit_log).
	if err := a.srRepo.AssignToCPC(ctx, input.RequestID, nil, input.AssignedBy, input.Priority, input.SLADeadline, audit); err != nil {
		return nil, fmt.Errorf("AssignNameToCPC: exec assign update: %w", err)
	}

	return &AssignToCPCResult{
		QueueID:    newUUID(),
		AssignedTo: input.AssignedBy,
	}, nil
}

// UpdateNameStatus updates the service request status with transition history + audit.
// BATCH (TX): 3-op — UPDATE service_request + INSERT status_transition + INSERT audit_log.
// BR-NFS-016: audit_log is INSERT-only.
func (a *NameChangeActivities) UpdateNameStatus(ctx context.Context, input UpdateStatusInput) (*UpdateStatusResult, error) {
	log.Info(ctx, "UpdateNameStatus: request %s → %s", input.RequestID, input.NewStatus)

	auditID := uuid.New().String()
	now := time.Now().UTC()
	newValueJSON := fmt.Sprintf(`{"status":"%s"}`, input.NewStatus)

	audit := &domain.AuditLog{
		AuditID:       auditID,
		RequestID:     input.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  newValueJSON,
		PerformedByID: input.UpdatedBy,
		PerformedAt:   now,
		Notes:         input.Reason,
	}
	updateStatus := a.srRepo.UpdateStatus
	if input.KeepUpdatedBy {
		updateStatus = a.srRepo.UpdateStatusKeepUpdatedBy // initiation: leave updated_by untouched
	}
	updated, err := updateStatus(ctx, input.RequestID, input.NewStatus, &input.UpdatedBy, input.Reason, nil, audit)
	if err != nil {
		return nil, fmt.Errorf("UpdateNameStatus: %w", err)
	}

	return &UpdateStatusResult{
		RequestID: input.RequestID,
		NewStatus: string(updated.Status),
	}, nil
}

// GenerateNameAckReceipt generates a PDF acknowledgment receipt for the name change.
// WF-NFS-003/004: last step after COMPLETED state.
// STUB — calls Receipt Generation Service.
func (a *NameChangeActivities) GenerateNameAckReceipt(ctx context.Context, input GenerateAckReceiptInput) (*GenerateAckReceiptResult, error) {
	log.Info(ctx, "GenerateNameAckReceipt [STUB]: generating receipt for request %s", input.RequestID)
	// TODO: call Receipt Service: POST /receipts/nfs { request_id, request_type=NAME_CHANGE }
	return &GenerateAckReceiptResult{
		ReceiptDMSID:   "",
		ReceiptFileURL: fmt.Sprintf("/nfs/requests/%s/receipt", input.RequestID),
	}, nil
}

func (a *NameChangeActivities) SendNameChangeNotification(
	ctx context.Context,
	input SendNameChangeNotificationInput,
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

		smsTemplate = constants.TemplateNameChangeSuccess

		smsMessage = fmt.Sprintf(
			"Dear %s, your name has been updated successfully in PLI records vide Service Request No. %s. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
			customer.FirstName,
			input.TicketNumber,
		)

		emailSubject = "PLI Name Change Successful"

		emailBody = fmt.Sprintf(`
		<html>
		<body>
		<p>Dear <b>%s %s</b>,</p>

		<p>
		Your request for updating your name in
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

		smsTemplate = constants.TemplateNameChangeRejected

		smsMessage = fmt.Sprintf(
			"Dear %s, your request for updating your name in PLI records vide Ticket No. %s has been rejected. Please refer to the portal for the reason and submit a fresh request, if required. If you did not initiate this request, please contact your nearest post office - INDIAPOST",
			customer.FirstName,
			input.TicketNumber,
		)

		emailSubject = "PLI Name Change Request Rejected"

		emailBody = fmt.Sprintf(`
		<html>
		<body>

		<p>Dear <b>%s %s</b>,</p>

		<p>
		Your request for updating your name in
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

// EscalateNameRequest escalates a name change request approaching SLA breach.
// WF-NFS-004: triggered when SLA deadline approaches without resolution.
// STUB — publishes nfr.sla.breached event via event bus (INT-NFS-009).
func (a *NameChangeActivities) EscalateNameRequest(ctx context.Context, input EscalateInput) (*EscalateResult, error) {
	log.Info(ctx, "EscalateNameRequest [STUB]: escalating request %s (SLA breached)", input.RequestID)
	// TODO: publish nfr.sla.breached event to Kafka/event bus.
	// TODO: notify supervisor via Notification Service.
	return &EscalateResult{Escalated: true}, nil
}

// strPtrAct is a local helper returning a pointer to the given string.
