// Package postgres — manual PAN change repository (migration 063).
//
// The PAN_CHANGE journey follows the manual name change / bank detail stage
// machine (CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL →
// COMPLETED). customer_core.pan_change_detail holds the old and the requested
// PAN; on approval ApplyPANChange copies the requested PAN to
// customer_core.customer_identity.
//
// PAN values use the same storage as customer_identity (see CreateCustomer /
// UpdateCustomer in customer_repo.go): pan_encrypted = encryptAccountNumber(PAN),
// pan_masked = maskPAN(PAN), pan_hash = utils.HashValue(PAN). Keeping one
// convention means the apply step copies the values across unchanged and the
// PAN search / dedup lookups keep matching.
//
// BATCH NOTE:
//
//	CreatePANChangeRequestWithDocs → one TX: service_request + pan_change_detail
//	                                 + audit_log (+ document_upload rows)
//	UpdateNewPAN                   → one TX: pan_change_detail + audit_log
//	ApplyPANChange                 → one TX: customer_identity + pan_change_detail
//	                                 + audit_log
package postgres

import (
	"context"
	"errors"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
	"customer-service/utils"
)

// PANChangeRepository handles customer_core.pan_change_detail and the PAN
// columns of customer_core.customer_identity.
type PANChangeRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewPANChangeRepository constructs the repository.
func NewPANChangeRepository(db *dblib.DB, cfg *config.Config) *PANChangeRepository {
	return &PANChangeRepository{db: db, cfg: cfg}
}

// panStorage derives the stored forms of a PAN: encrypted bytes, masked value
// and hash, exactly as customer_identity stores them.
func panStorage(pan string) ([]byte, string, string, error) {
	clean := domain.NormalizePAN(pan)
	enc, err := encryptAccountNumber(clean)
	if err != nil {
		return nil, "", "", fmt.Errorf("encrypt PAN: %w", err)
	}
	return enc, maskPAN(clean), utils.HashValue(clean), nil
}

// decodePAN returns the PAN held in a *_pan_encrypted column (the inverse of
// encryptAccountNumber as customer_identity uses it).
func decodePAN(stored []byte) string {
	return string(stored)
}

// ---------------------------------------------------------------------------
// GetCurrentPAN returns the PAN on file for a customer (customer_identity).
// found is false when the customer has no identity row or no PAN.
// ---------------------------------------------------------------------------
func (r *PANChangeRepository) GetCurrentPAN(ctx context.Context, customerID int64) (pan string, encrypted []byte, masked *string, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q, args, err := dblib.Psql.
		Select("pan_encrypted", "pan_masked").
		From("customer_core.customer_identity").
		Where(sq.Eq{"customer_id": customerID}).
		Where(sq.Or{sq.NotEq{"pan_encrypted": nil}, sq.NotEq{"pan_masked": nil}}).
		Limit(1).
		ToSql()
	if err != nil {
		return "", nil, nil, false, fmt.Errorf("build current PAN select: %w", err)
	}
	if err := r.db.QueryRow(ctx, q, args...).Scan(&encrypted, &masked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil, nil, false, nil
		}
		return "", nil, nil, false, fmt.Errorf("get current PAN for customer %d: %w", customerID, err)
	}
	return decodePAN(encrypted), encrypted, masked, true, nil
}

// ---------------------------------------------------------------------------
// CreatePANChangeRequestWithDocs creates the PAN_CHANGE service_request, its
// pan_change_detail, the CREATED audit row and any documents uploaded at
// indexing, in one transaction. detail.NewPAN must hold the requested PAN; the
// encrypted / masked / hash columns are derived here. Returns the document IDs.
// ---------------------------------------------------------------------------
func (r *PANChangeRepository) CreatePANChangeRequestWithDocs(
	ctx context.Context,
	sr *domain.ServiceRequest,
	detail *domain.PANChangeDetail,
	audit *domain.AuditLog,
	docs []domain.DocumentUpload,
) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	enc, masked, hash, err := panStorage(detail.NewPAN)
	if err != nil {
		return nil, err
	}
	detail.NewPANEncrypted = enc
	detail.NewPANMasked = masked
	detail.NewPANHash = hash
	if detail.PANValidationStatus == "" {
		detail.PANValidationStatus = domain.PANValidationNotValidated
	}

	var oldEnc interface{}
	if len(detail.OldPANEncrypted) > 0 {
		oldEnc = detail.OldPANEncrypted
	}

	var documentIDs []string
	err = r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		// 1. service_request.
		srSQL, srArgs, err := dblib.Psql.Insert("customer_core.service_request").
			Columns(
				"request_id", "ticket_number", "customer_id", "policy_number",
				"request_type", "auth_method", "status", "channel", "office_id", "ho_office_id",
				"initiated_by", "sla_deadline", "created_by", "metadata",
			).
			Values(
				sr.RequestID, sr.TicketNumber, sr.CustomerID, sr.PolicyNumber,
				sr.RequestType, sr.AuthMethod, sr.Status, sr.Channel, sr.OfficeID, sr.HOOfficeID,
				sr.InitiatedBy, sr.SLADeadline, sr.CreatedBy, nil,
			).
			Suffix("RETURNING request_id, ticket_number, status, created_at, version").
			ToSql()
		if err != nil {
			return fmt.Errorf("build service_request insert: %w", err)
		}
		batch.Queue(srSQL, srArgs...)

		// 2. pan_change_detail.
		detSQL, detArgs, err := dblib.Psql.Insert("customer_core.pan_change_detail").
			Columns(
				"detail_id", "request_id",
				"old_pan_encrypted", "old_pan_masked",
				"new_pan_encrypted", "new_pan_masked", "new_pan_hash",
				"pan_validation_status", "created_by",
			).
			Values(
				detail.DetailID, detail.RequestID,
				oldEnc, detail.OldPANMasked,
				detail.NewPANEncrypted, detail.NewPANMasked, detail.NewPANHash,
				detail.PANValidationStatus, detail.CreatedBy,
			).
			Suffix("RETURNING detail_id, created_at").
			ToSql()
		if err != nil {
			return fmt.Errorf("build pan_change_detail insert: %w", err)
		}
		batch.Queue(detSQL, detArgs...)

		// 3. audit_log (BR-NFS-016).
		auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id", "remarks").
			Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID, audit.Notes).
			ToSql()
		if err != nil {
			return fmt.Errorf("build audit_log insert: %w", err)
		}
		batch.Queue(auditSQL, auditArgs...)

		// 4. documents uploaded at indexing (CP channel).
		for i := range docs {
			docSQL, docArgs, err := dblib.Psql.Insert("customer_core.document_upload").
				Columns(
					"request_id", "document_type",
					"file_name", "file_url", "file_size_bytes", "mime_type",
					"uploaded_by", "upload_channel", "verification_status", "created_by",
				).
				Values(
					docs[i].RequestID, docs[i].DocumentType,
					docs[i].FileName, docs[i].FileURL, docs[i].FileSizeBytes, docs[i].MimeType,
					docs[i].UploadedBy, docs[i].UploadChannel, docs[i].VerificationStatus, docs[i].CreatedBy,
				).
				Suffix("RETURNING document_id, uploaded_at").
				ToSql()
			if err != nil {
				return fmt.Errorf("build document_upload insert: %w", err)
			}
			batch.Queue(docSQL, docArgs...)
		}

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		if err := br.QueryRow().Scan(&sr.RequestID, &sr.TicketNumber, &sr.Status, &sr.CreatedAt, &sr.Version); err != nil {
			return fmt.Errorf("scan service_request result: %w", err)
		}
		if err := br.QueryRow().Scan(&detail.DetailID, &detail.CreatedAt); err != nil {
			return fmt.Errorf("scan pan_change_detail result: %w", err)
		}
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec audit_log insert: %w", err)
		}
		for i := range docs {
			var documentID string
			if err := br.QueryRow().Scan(&documentID, &docs[i].UploadedAt); err != nil {
				return fmt.Errorf("scan document[%d] result: %w", i, err)
			}
			docs[i].DocumentID = documentID
			documentIDs = append(documentIDs, documentID)
		}
		return nil
	})
	return documentIDs, err
}

// panDetailColumns is the column list read by GetByRequestID.
var panDetailColumns = []string{
	"detail_id", "request_id",
	"old_pan_encrypted", "old_pan_masked",
	"new_pan_encrypted", "new_pan_masked", "new_pan_hash",
	"pan_validation_status", "pan_validated_at", "applied_at",
	"created_at", "updated_at", "created_by", "updated_by", "version",
}

// rowScanner is satisfied by pgx.Row and the dblib row type.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanPANDetail(row rowScanner) (*domain.PANChangeDetail, error) {
	var d domain.PANChangeDetail
	if err := row.Scan(
		&d.DetailID, &d.RequestID,
		&d.OldPANEncrypted, &d.OldPANMasked,
		&d.NewPANEncrypted, &d.NewPANMasked, &d.NewPANHash,
		&d.PANValidationStatus, &d.PANValidatedAt, &d.AppliedAt,
		&d.CreatedAt, &d.UpdatedAt, &d.CreatedBy, &d.UpdatedBy, &d.Version,
	); err != nil {
		return nil, err
	}
	d.NewPAN = decodePAN(d.NewPANEncrypted)
	return &d, nil
}

// ---------------------------------------------------------------------------
// GetByRequestID returns the pan_change_detail of a request, or pgx.ErrNoRows.
// ---------------------------------------------------------------------------
func (r *PANChangeRepository) GetByRequestID(ctx context.Context, requestID string) (*domain.PANChangeDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q, args, err := dblib.Psql.Select(panDetailColumns...).
		From("customer_core.pan_change_detail").
		Where(sq.Eq{"request_id": requestID}).
		Where(sq.Eq{"deleted_at": nil}).
		Limit(1).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("build pan_change_detail select: %w", err)
	}
	d, err := scanPANDetail(r.db.QueryRow(ctx, q, args...))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, pgx.ErrNoRows
		}
		log.Error(ctx, "PANChangeRepository.GetByRequestID %s: %v", requestID, err)
		return nil, fmt.Errorf("get pan_change_detail: %w", err)
	}
	return d, nil
}

// ---------------------------------------------------------------------------
// UpdateNewPAN replaces the requested PAN (data-entry correction) and writes
// the audit row in the same transaction. The handler allows this only while
// the request is in data entry, i.e. before QC has seen it.
// ---------------------------------------------------------------------------
func (r *PANChangeRepository) UpdateNewPAN(
	ctx context.Context,
	requestID string,
	newPAN string,
	updatedBy string,
	audit *domain.AuditLog,
) error {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	enc, masked, hash, err := panStorage(newPAN)
	if err != nil {
		return err
	}

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		updSQL, updArgs, err := dblib.Psql.Update("customer_core.pan_change_detail").
			Set("new_pan_encrypted", enc).
			Set("new_pan_masked", masked).
			Set("new_pan_hash", hash).
			// A new PAN has not been validated, whatever the old one's state was.
			Set("pan_validation_status", domain.PANValidationNotValidated).
			Set("pan_validated_at", nil).
			Set("pan_validation_response", nil).
			Set("updated_by", updatedBy).
			Set("version", sq.Expr("version + 1")).
			Where(sq.Eq{"request_id": requestID}).
			Where(sq.Eq{"applied_at": nil}).
			ToSql()
		if err != nil {
			return fmt.Errorf("build pan_change_detail update: %w", err)
		}
		tag, err := tx.Exec(ctx, updSQL, updArgs...)
		if err != nil {
			return fmt.Errorf("exec pan_change_detail update: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("pan_change_detail not found (or already applied) for request %s", requestID)
		}

		if audit != nil {
			auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
				Columns("audit_id", "request_id", "action_type", "old_value", "new_value", "performed_by", "channel", "office_id", "remarks").
				Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.OldValue, audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID, audit.Notes).
				ToSql()
			if err != nil {
				return fmt.Errorf("build audit_log insert: %w", err)
			}
			if _, err := tx.Exec(ctx, auditSQL, auditArgs...); err != nil {
				return fmt.Errorf("exec audit_log insert: %w", err)
			}
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// ApplyPANChange writes the approved PAN to customer_core.customer_identity,
// stamps pan_change_detail.applied_at and writes the audit row, in one
// transaction. It is idempotent: a retried activity rewrites the same values.
// The customer_identity row is created when the customer has none.
// ---------------------------------------------------------------------------
func (r *PANChangeRepository) ApplyPANChange(
	ctx context.Context,
	requestID string,
	customerID int64,
	audit *domain.AuditLog,
) (*domain.PANChangeDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	var detail *domain.PANChangeDetail
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// Lock the detail row so a concurrent correction cannot slip in.
		selSQL, selArgs, err := dblib.Psql.Select(panDetailColumns...).
			From("customer_core.pan_change_detail").
			Where(sq.Eq{"request_id": requestID}).
			Where(sq.Eq{"deleted_at": nil}).
			Suffix("FOR UPDATE").
			ToSql()
		if err != nil {
			return fmt.Errorf("build pan_change_detail select: %w", err)
		}
		d, err := scanPANDetail(tx.QueryRow(ctx, selSQL, selArgs...))
		if err != nil {
			return fmt.Errorf("load pan_change_detail for %s: %w", requestID, err)
		}
		if len(d.NewPANEncrypted) == 0 {
			return fmt.Errorf("pan_change_detail for %s has no new PAN", requestID)
		}

		// Make sure the customer has an identity row (same guard as UpdateCustomer).
		if _, err := tx.Exec(ctx, `
			INSERT INTO customer_core.customer_identity (customer_id)
			SELECT $1::int8
			WHERE NOT EXISTS (
				SELECT 1 FROM customer_core.customer_identity WHERE customer_id = $1::int8
			)`, customerID); err != nil {
			return fmt.Errorf("ensure customer_identity for customer %d: %w", customerID, err)
		}

		updSQL, updArgs, err := dblib.Psql.Update("customer_core.customer_identity").
			Set("pan_hash", d.NewPANHash).
			Set("pan_encrypted", d.NewPANEncrypted).
			Set("pan_masked", d.NewPANMasked).
			Where(sq.Eq{"customer_id": customerID}).
			ToSql()
		if err != nil {
			return fmt.Errorf("build customer_identity update: %w", err)
		}
		if _, err := tx.Exec(ctx, updSQL, updArgs...); err != nil {
			return fmt.Errorf("update customer_identity PAN for customer %d: %w", customerID, err)
		}

		appliedSQL, appliedArgs, err := dblib.Psql.Update("customer_core.pan_change_detail").
			Set("applied_at", sq.Expr("COALESCE(applied_at, NOW())")).
			Where(sq.Eq{"request_id": requestID}).
			Suffix("RETURNING applied_at").
			ToSql()
		if err != nil {
			return fmt.Errorf("build pan_change_detail applied update: %w", err)
		}
		if err := tx.QueryRow(ctx, appliedSQL, appliedArgs...).Scan(&d.AppliedAt); err != nil {
			return fmt.Errorf("mark pan_change_detail applied for %s: %w", requestID, err)
		}

		if audit != nil {
			auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
				Columns("audit_id", "request_id", "action_type", "old_value", "new_value", "performed_by", "channel", "office_id", "remarks").
				Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.OldValue, audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID, audit.Notes).
				ToSql()
			if err != nil {
				return fmt.Errorf("build audit_log insert: %w", err)
			}
			if _, err := tx.Exec(ctx, auditSQL, auditArgs...); err != nil {
				return fmt.Errorf("exec audit_log insert: %w", err)
			}
		}
		detail = d
		return nil
	})
	if err != nil {
		return nil, err
	}
	return detail, nil
}
