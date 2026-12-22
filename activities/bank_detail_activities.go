// Package activities — Bank Detail eKYC 2FA activities.
//
// Activities served: EKYCBankDetailChangeWorkflow (Aadhaar OTP + Email OTP → apply).
// After both factors pass the workflow calls ApplyBankDetailChange, which versions
// the account (ADD / UPDATE) or deactivates it (DEACTIVATE) and marks the request
// COMPLETED. There is no QC / approver stage.
package activities

import (
	"context"
	"fmt"
	"strconv"

	"github.com/google/uuid"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
	"customer-service/repo/postgres"
)

// BankDetailActivities bundles the Temporal activities for the eKYC 2FA bank
// journey. It reuses the shared OTP activities (RequestAadhaarOTP / VerifyAadhaarOTP
// / Send2FAOTP) registered by AddressChangeActivities; only the apply + status
// activities are specific to bank detail.
type BankDetailActivities struct {
	srRepo   *postgres.ServiceRequestRepository
	bankRepo *postgres.BankDetailChangeRepository
	acctRepo *postgres.BankAccountRepository
	custRepo *postgres.CustomerRepository
	cfg      config.Config
}

// NewBankDetailActivities creates the activities struct for DI injection.
func NewBankDetailActivities(
	srRepo *postgres.ServiceRequestRepository,
	bankRepo *postgres.BankDetailChangeRepository,
	acctRepo *postgres.BankAccountRepository,
	custRepo *postgres.CustomerRepository,
	cfg config.Config,
) *BankDetailActivities {
	return &BankDetailActivities{
		srRepo:   srRepo,
		bankRepo: bankRepo,
		acctRepo: acctRepo,
		custRepo: custRepo,
		cfg:      cfg,
	}
}

// ApplyBankDetailInput is the input for ApplyBankDetailChange.
type ApplyBankDetailInput struct {
	RequestID  string `json:"request_id"`
	CustomerID int64  `json:"customer_id"`
	UpdatedBy  string `json:"updated_by"`
}

// ApplyBankDetailResult is the outcome of ApplyBankDetailChange.
type ApplyBankDetailResult struct {
	RequestID     string `json:"request_id"`
	Operation     string `json:"operation"`
	BankAccountID int64  `json:"bank_account_id"`
	VersionNumber int    `json:"version_number"`
	Status        string `json:"status"`
}

// ApplyBankDetailChange applies the approved-by-2FA bank change and marks the
// request COMPLETED. It keeps BOTH the canonical account row
// (customer_core.customer_bank_account, via BankAccountRepository) and the
// effective-dated version history (bank_detail_version_history) in sync:
//
//   - ADD        : insert a new canonical row (RETURNING bank_id), then record
//     version 1 against that bank_id.
//   - UPDATE     : overwrite the canonical row's fields, then record the next
//     incremented version.
//   - DEACTIVATE : mark the canonical row inactive, then flip the active version
//     to inactive.
func (a *BankDetailActivities) ApplyBankDetailChange(ctx context.Context, in ApplyBankDetailInput) (*ApplyBankDetailResult, error) {
	detail, err := a.bankRepo.GetByRequestID(ctx, in.RequestID)
	if err != nil {
		return nil, fmt.Errorf("load bank detail for %s: %w", in.RequestID, err)
	}

	// Actor recorded on the canonical row / audit (falls back to the customer id).
	updatedBy := in.UpdatedBy
	if updatedBy == "" {
		updatedBy = strconv.FormatInt(in.CustomerID, 10)
	}

	// Originator of the request (the IMS user for channel=IMS, else the customer),
	// as resolved at initiation and stored on the change-detail. Recorded as
	// created_by on the canonical account row and on its version history.
	createdBy := detail.CreatedBy
	if createdBy <= 0 {
		createdBy = in.CustomerID
	}

	var bankAccountID int64
	if detail.BankAccountID != nil {
		bankAccountID = *detail.BankAccountID
	}
	versionNumber := 0

	switch detail.Operation {
	case "ADD", "UPDATE":
		if detail.Operation == "ADD" {
			// Insert the canonical account first so the version history and the
			// service response carry the real generated bank_id.
			newID, err := a.acctRepo.InsertFromChange(ctx, in.CustomerID, detail, createdBy, updatedBy)
			if err != nil {
				return nil, fmt.Errorf("insert bank account for %s: %w", in.RequestID, err)
			}
			bankAccountID = newID
		} else { // UPDATE
			if bankAccountID == 0 {
				return nil, fmt.Errorf("UPDATE requires bank_account_id for %s", in.RequestID)
			}
			if err := a.acctRepo.UpdateFromChange(ctx, bankAccountID, detail, updatedBy); err != nil {
				return nil, fmt.Errorf("update bank account for %s: %w", in.RequestID, err)
			}
		}

		// Determine the next version number from the current active version.
		vn := 1
		if detail.Operation == "UPDATE" && bankAccountID != 0 {
			if cur, err := a.bankRepo.GetActiveVersion(ctx, bankAccountID); err == nil && cur != nil {
				vn = cur.VersionNumber + 1
			}
		}
		versionNumber = vn

		vh := &domain.BankDetailVersionHistory{
			VersionID:              uuid.New().String(),
			CustomerID:             in.CustomerID,
			RequestID:              &in.RequestID,
			Operation:              detail.Operation,
			AccountNumberEncrypted: detail.NewAccountNumberEncrypted,
			AccountNumberMasked:    strDerefA(detail.NewAccountNumberMasked),
			IFSCCode:               strDerefA(detail.NewIFSCCode),
			BankName:               strDerefA(detail.NewBankName),
			BranchName:             detail.NewBranchName,
			AccountType:            strDerefA(detail.NewAccountType),
			Purpose:                strDerefA(detail.NewPurpose),
			IsPrimary:              boolDerefA(detail.NewIsPrimary),
			VersionNumber:          vn,
			IsActive:               true,
			CreatedBy:              createdBy,
		}
		if err := a.bankRepo.CreateBankDetailVersion(ctx, bankAccountID, vh); err != nil {
			return nil, fmt.Errorf("create bank version for %s: %w", in.RequestID, err)
		}

	case "DEACTIVATE":
		if bankAccountID == 0 {
			return nil, fmt.Errorf("DEACTIVATE requires bank_account_id for %s", in.RequestID)
		}
		// Mark the canonical row inactive first, then the version history.
		if err := a.acctRepo.DeactivateAccount(ctx, bankAccountID, strDerefA(detail.DeactivationReason), updatedBy); err != nil {
			return nil, fmt.Errorf("deactivate bank account for %s: %w", in.RequestID, err)
		}
		if err := a.bankRepo.DeactivateBankDetail(ctx, bankAccountID); err != nil {
			return nil, fmt.Errorf("deactivate bank detail for %s: %w", in.RequestID, err)
		}

	default:
		return nil, fmt.Errorf("unknown bank operation %q for %s", detail.Operation, in.RequestID)
	}

	// Mark the request COMPLETED (batched status + transition + audit).
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     in.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  fmt.Sprintf(`{"status":"COMPLETED","operation":"%s"}`, detail.Operation),
		PerformedByID: updatedBy,
	}
	if _, err := a.srRepo.UpdateStatus(ctx, in.RequestID, "COMPLETED", &updatedBy, nil, nil, audit); err != nil {
		return nil, fmt.Errorf("mark completed for %s: %w", in.RequestID, err)
	}

	log.Info(ctx, "ApplyBankDetailChange: %s %s applied (account=%d version=%d) → COMPLETED", detail.Operation, in.RequestID, bankAccountID, versionNumber)
	return &ApplyBankDetailResult{
		RequestID:     in.RequestID,
		Operation:     detail.Operation,
		BankAccountID: bankAccountID,
		VersionNumber: versionNumber,
		Status:        "COMPLETED",
	}, nil
}

// BankUpdateStatus updates the service_request status (batched status +
// status_transition_history + audit_log). Used by the workflow to move through
// intermediate states and to record a terminal FAILED / REJECTED outcome.
func (a *BankDetailActivities) BankUpdateStatus(ctx context.Context, in UpdateStatusInput) (*UpdateStatusResult, error) {
	var reason *string
	if in.Reason != nil {
		reason = in.Reason
	}
	updatedBy := in.UpdatedBy
	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     in.RequestID,
		ActionType:    "STATUS_CHANGE",
		NewValueJSON:  fmt.Sprintf(`{"status":"%s"}`, in.NewStatus),
		PerformedByID: updatedBy,
	}
	updateStatus := a.srRepo.UpdateStatus
	if in.KeepUpdatedBy {
		updateStatus = a.srRepo.UpdateStatusKeepUpdatedBy // initiation: leave updated_by untouched
	}
	if _, err := updateStatus(ctx, in.RequestID, in.NewStatus, &updatedBy, reason, nil, audit); err != nil {
		return nil, fmt.Errorf("bank update status %s → %s: %w", in.RequestID, in.NewStatus, err)
	}
	return &UpdateStatusResult{RequestID: in.RequestID, NewStatus: in.NewStatus}, nil
}

// strDerefA safely dereferences a *string.
func strDerefA(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// boolDerefA safely dereferences a *bool.
func boolDerefA(b *bool) bool {
	return b != nil && *b
}
