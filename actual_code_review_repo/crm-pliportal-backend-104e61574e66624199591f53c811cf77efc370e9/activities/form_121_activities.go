// Package activities — Form 121 / UIN journey activities.
//
// Activities served: Form121UpdateStatus (status transitions), IssueUIN (the
// §6.4 issuance transaction, wrapped here so a duplicate-CID conflict is
// surfaced as a non-retryable Temporal error rather than burning retries on
// a permanent data conflict), and NotifyUINIssued (SMS/email on success — see form_121_notify.go).
package activities

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/client"
	"customer-service/core/domain"
	"customer-service/repo/postgres"
)

// Form121Activities bundles the Temporal activities for the Form 121 / UIN
// journey.
type Form121Activities struct {
	srRepo      *postgres.ServiceRequestRepository
	form121Repo *postgres.Form121Repository
	custRepo    *postgres.CustomerRepository
	smsClient   *client.SMSClient
	mailClient  *client.MailClient
	cfg         config.Config
}

// NewForm121Activities creates the activities struct for DI injection.
func NewForm121Activities(
	srRepo *postgres.ServiceRequestRepository,
	form121Repo *postgres.Form121Repository,
	custRepo *postgres.CustomerRepository,
	smsClient *client.SMSClient,
	mailClient *client.MailClient,
	cfg config.Config,
) *Form121Activities {
	return &Form121Activities{
		srRepo:      srRepo,
		form121Repo: form121Repo,
		custRepo:    custRepo,
		smsClient:   smsClient,
		mailClient:  mailClient,
		cfg:         cfg,
	}
}

// Form121UpdateStatus updates the service_request status (batched status +
// status_transition_history + audit_log). Used by the workflow to move
// through intermediate states and to record a terminal FAILED / REJECTED
// outcome — including a duplicate-CID failure surfaced from IssueUIN.
func (a *Form121Activities) Form121UpdateStatus(ctx context.Context, in UpdateStatusInput) (*UpdateStatusResult, error) {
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
	if _, err := updateStatus(ctx, in.RequestID, in.NewStatus, &updatedBy, in.Reason, nil, audit); err != nil {
		return nil, fmt.Errorf("form121 update status %s → %s: %w", in.RequestID, in.NewStatus, err)
	}
	return &UpdateStatusResult{RequestID: in.RequestID, NewStatus: in.NewStatus}, nil
}

// IssueUINInput is the input for IssueUIN.
type IssueUINInput struct {
	RequestID string `json:"request_id"`
}

// IssueUINResult is the outcome of IssueUIN.
type IssueUINResult struct {
	RequestID  string `json:"request_id"`
	UIN        string `json:"uin"`
	CustomerID int64  `json:"customer_id"`
	Created    bool   `json:"created"`
}

// IssueUIN wraps Form121Repository.IssueUIN — the whole §6.4 transaction.
// Idempotent by construction: a Temporal retry of this activity re-enters the
// transaction and hits the reuse branch, returning the same UIN rather than
// allocating a second one. This is why the reuse/conflict check lives inside
// the repo transaction rather than in the workflow.
//
// A duplicate-CID conflict (customer_id and PAN disagree about which UIN
// applies — see postgres.ErrDuplicateCID) is translated into a non-retryable
// Temporal application error: it is a permanent data condition (two
// customer_id records for one person) that requires a CID merge
// (/nfs/cid-merge/*) to resolve, not something retrying the activity can fix.
// The workflow's unhandled-error path then marks the request FAILED with this
// reason, which the customer/CSR sees via GET /nfs/form-121/:request_id.
//
// Likewise postgres.ErrUINExistsForPANTAN (an active UIN already exists for
// the same PAN / tax year / TAN — migration 051) is non-retryable: the
// declaration is a duplicate of one already allotted a UIN, and the request
// is marked FAILED with that reason.
func (a *Form121Activities) IssueUIN(ctx context.Context, in IssueUINInput) (*IssueUINResult, error) {
	logger := activity.GetLogger(ctx)

	reg, created, err := a.form121Repo.IssueUIN(ctx, in.RequestID)
	if err != nil {
		var dup *postgres.ErrDuplicateCID
		if errors.As(err, &dup) {
			logger.Warn("IssueUIN: duplicate CID conflict", "requestID", in.RequestID, "detail", dup.Error())
			return nil, temporal.NewNonRetryableApplicationError(dup.Error(), "DuplicateCID", dup)
		}
		var exists *postgres.ErrUINExistsForPANTAN
		if errors.As(err, &exists) {
			logger.Warn("IssueUIN: UIN already issued for PAN/tax year/TAN", "requestID", in.RequestID, "detail", exists.Error())
			return nil, temporal.NewNonRetryableApplicationError(exists.Error(), "UINExistsForPANTAN", exists)
		}
		log.Error(ctx, "IssueUIN [%s]: %v", in.RequestID, err)
		return nil, fmt.Errorf("issue uin for %s: %w", in.RequestID, err)
	}

	logger.Info("IssueUIN: issued", "requestID", in.RequestID, "uin", reg.UIN, "created", created)
	var custID int64
	if reg.CustomerID != nil {
		custID = *reg.CustomerID
	}
	return &IssueUINResult{
		RequestID:  in.RequestID,
		UIN:        reg.UIN,
		CustomerID: custID,
		Created:    created,
	}, nil
}
