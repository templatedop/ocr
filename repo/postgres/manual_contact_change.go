// Package postgres — repository support for the MANUAL (no-OTP) Mobile Change
// and Email Change journeys (migration 043).
//
// The OTP journeys capture the new contact value once, at initiation, and never
// change it. The manual journeys add a data-entry stage where an operator
// transcribes the customer's signed application form and may correct the value
// captured at indexing before it reaches QC. These methods persist that
// correction against customer_core.{mobile,email}_change_detail together with
// the mandatory audit_log row (BR-NFS-016).
//
// BATCH NOTE: each update batches 2 statements in one TX:
//
//	UPDATE {mobile,email}_change_detail + INSERT audit_log
package postgres

import (
	"context"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// ---------------------------------------------------------------------------
// UpdateNewMobileNumber replaces the pending new_mobile_number on a mobile
// change request and writes the DATA_ENTRY audit row in the same transaction.
//
// Only called from the data-entry stage of ManualMobileChangeWorkflow, i.e.
// while the request is DATA_ENTRY_IN_PROGRESS (or PENDING_DOCUMENTS after a QC
// send-back). The HTTP layer enforces that status check; this method only
// guards against writing to a request that no longer exists.
// ---------------------------------------------------------------------------
func (r *MobileChangeRepository) UpdateNewMobileNumber(
	ctx context.Context,
	requestID string,
	newMobileNumber string,
	updatedBy string,
	audit *domain.AuditLog,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		updSQL, updArgs, err := dblib.Psql.Update("customer_core.mobile_change_detail").
			Set("new_mobile_number", newMobileNumber).
			Set("updated_by", updatedBy).
			Set("updated_at", sq.Expr("NOW()")).
			Set("version", sq.Expr("version + 1")).
			Where(sq.Eq{"request_id": requestID}).
			ToSql()
		if err != nil {
			return fmt.Errorf("build mobile_change_detail update: %w", err)
		}
		batch.Queue(updSQL, updArgs...)

		if audit != nil {
			auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
				Columns(
					"audit_id", "request_id", "action_type", "old_value", "new_value",
					"performed_by", "channel", "office_id", "remarks",
				).
				Values(
					audit.AuditID, audit.RequestID, audit.ActionType, audit.OldValue, audit.NewValueJSON,
					audit.PerformedByID, audit.Channel, audit.OfficeID, audit.Notes,
				).
				ToSql()
			if err != nil {
				return fmt.Errorf("build audit_log insert: %w", err)
			}
			batch.Queue(auditSQL, auditArgs...)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		tag, err := br.Exec()
		if err != nil {
			return fmt.Errorf("exec mobile_change_detail update: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("mobile_change_detail not found for request %s", requestID)
		}

		if audit != nil {
			if _, err := br.Exec(); err != nil {
				return fmt.Errorf("exec audit_log insert: %w", err)
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// GetNextMobileVersionNumber returns the version number the next
// mobile_version_history row should carry for a customer: one more than the
// highest existing version, or 1 when the customer has no history yet.
//
// The OTP journey hard-codes version 1 (a known gap in UpdateMobileData); the
// manual journey needs a correct sequence because an operator-assisted change
// can follow any number of earlier changes on the same customer.
// ---------------------------------------------------------------------------
func (r *MobileChangeRepository) GetNextMobileVersionNumber(ctx context.Context, customerID int64) (int, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sql, args, err := dblib.Psql.
		Select("COALESCE(MAX(version_number), 0) + 1").
		From("customer_core.mobile_version_history").
		Where(sq.Eq{"customer_id": customerID}).
		ToSql()
	if err != nil {
		return 0, fmt.Errorf("build mobile version number select: %w", err)
	}

	var next int
	if err := r.db.QueryRow(ctx, sql, args...).Scan(&next); err != nil {
		log.Error(ctx, "GetNextMobileVersionNumber [%d]: %v", customerID, err)
		return 0, fmt.Errorf("get next mobile version number: %w", err)
	}
	if next < 1 {
		next = 1
	}
	return next, nil
}

// ---------------------------------------------------------------------------
// UpdateNewEmail replaces the pending new_email on an email change request and
// writes the DATA_ENTRY audit row in the same transaction. Mirrors
// MobileChangeRepository.UpdateNewMobileNumber.
// ---------------------------------------------------------------------------
func (r *EmailChangeRepository) UpdateNewEmail(
	ctx context.Context,
	requestID string,
	newEmail string,
	updatedBy string,
	audit *domain.AuditLog,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		updSQL, updArgs, err := dblib.Psql.Update("customer_core.email_change_detail").
			Set("new_email", newEmail).
			Set("updated_by", updatedBy).
			Set("updated_at", sq.Expr("NOW()")).
			Set("version", sq.Expr("version + 1")).
			Where(sq.Eq{"request_id": requestID}).
			ToSql()
		if err != nil {
			return fmt.Errorf("build email_change_detail update: %w", err)
		}
		batch.Queue(updSQL, updArgs...)

		if audit != nil {
			auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
				Columns(
					"audit_id", "request_id", "action_type", "old_value", "new_value",
					"performed_by", "channel", "office_id", "remarks",
				).
				Values(
					audit.AuditID, audit.RequestID, audit.ActionType, audit.OldValue, audit.NewValueJSON,
					audit.PerformedByID, audit.Channel, audit.OfficeID, audit.Notes,
				).
				ToSql()
			if err != nil {
				return fmt.Errorf("build audit_log insert: %w", err)
			}
			batch.Queue(auditSQL, auditArgs...)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		tag, err := br.Exec()
		if err != nil {
			return fmt.Errorf("exec email_change_detail update: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("email_change_detail not found for request %s", requestID)
		}

		if audit != nil {
			if _, err := br.Exec(); err != nil {
				return fmt.Errorf("exec audit_log insert: %w", err)
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// GetNextEmailVersionNumber returns the version number the next
// email_version_history row should carry for a customer. See
// MobileChangeRepository.GetNextMobileVersionNumber.
// ---------------------------------------------------------------------------
func (r *EmailChangeRepository) GetNextEmailVersionNumber(ctx context.Context, customerID int64) (int, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sql, args, err := dblib.Psql.
		Select("COALESCE(MAX(version_number), 0) + 1").
		From("customer_core.email_version_history").
		Where(sq.Eq{"customer_id": customerID}).
		ToSql()
	if err != nil {
		return 0, fmt.Errorf("build email version number select: %w", err)
	}

	var next int
	if err := r.db.QueryRow(ctx, sql, args...).Scan(&next); err != nil {
		log.Error(ctx, "GetNextEmailVersionNumber [%d]: %v", customerID, err)
		return 0, fmt.Errorf("get next email version number: %w", err)
	}
	if next < 1 {
		next = 1
	}
	return next, nil
}
