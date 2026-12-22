// Package postgres — bank_detail repository.
//
// Bank Detail NFS journey (migration 030_bank_detail_nfs.sql). A single
// request_type (BANK_DETAIL_CHANGE) carries an operation flag driving three
// actions through the standard workflow
// (CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED):
//
//	ADD        — add a new bank account
//	UPDATE     — update an existing account's details
//	DEACTIVATE — make an existing account inactive
//
// Versioning is effective-dated, identical to the address_version_history model:
// on approval the current active version for the account is deactivated and a new
// version row is inserted with an incremented version_number.
//
// BATCH NOTE:
//
//	CreateBankDetailVersion → single TX batch: deactivate old + insert new version.
package postgres

import (
	"context"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// Bank operation constants (match customer_core.bank_operation_enum).
const (
	BankOpAdd        = "ADD"
	BankOpUpdate     = "UPDATE"
	BankOpDeactivate = "DEACTIVATE"
)

// BankDetailChangeRepository handles DB operations for
// customer_core.bank_detail_change_detail and
// customer_core.bank_detail_version_history.
type BankDetailChangeRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewBankDetailChangeRepository constructs the repository.
func NewBankDetailChangeRepository(db *dblib.DB, cfg *config.Config) *BankDetailChangeRepository {
	return &BankDetailChangeRepository{db: db, cfg: cfg}
}

// bankDetailColumns is the canonical column list for bank_detail_change_detail.
var bankDetailColumns = []string{
	"detail_id", "request_id", "operation", "bank_account_id",
	"old_account_number_encrypted", // decoded in Go after the read (pgcrypto.go)
	"old_account_number_masked", "old_ifsc_code",
	"old_bank_name", "old_branch_name", "old_account_type", "old_purpose",
	"old_is_primary", "old_is_active",
	"new_account_number_encrypted",
	"NULL::text AS account_number", // decoded in Go from new_account_number_encrypted
	"new_account_number_masked", "new_ifsc_code",
	"new_bank_name", "new_branch_name", "new_account_type", "new_purpose",
	"new_is_primary",
	"deactivation_reason", "old_version", "new_version",
	"created_at", "updated_at", "created_by", "updated_by", "deleted_at", "version",
}

// ---------------------------------------------------------------------------
// GetByRequestID returns the bank-detail change snapshot for a service request.
// ---------------------------------------------------------------------------
func (r *BankDetailChangeRepository) GetByRequestID(ctx context.Context, requestID string) (*domain.BankDetailChangeDetail, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(bankDetailColumns...).
		From("customer_core.bank_detail_change_detail").
		Where(sq.And{
			sq.Eq{"request_id": requestID},
			sq.Eq{"deleted_at": nil},
		})

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.BankDetailChangeDetail])
	if err != nil {
		log.Error(ctx, "BankDetail.GetByRequestID [%s]: %v", requestID, err)
		return nil, err
	}
	if len(result.OldAccountNumberEncrypted) > 0 {
		result.OldAccountNumberEncrypted = []byte(decodeAccountNumber(ctx, r.db, result.OldAccountNumberEncrypted))
	}
	if len(result.NewAccountNumberEncrypted) > 0 {
		acct := decodeAccountNumber(ctx, r.db, result.NewAccountNumberEncrypted)
		result.AccountNumber = &acct
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// CreateBankDetailRequestWithDocs creates the service_request,
// bank_detail_change_detail, audit_log AND any uploaded document rows in a SINGLE
// transaction (mirrors ServiceRequestRepository.CreateAddressRequestWithDocs). If
// any insert fails the whole thing rolls back. docs may be empty. Returns the
// generated document IDs.
//
// For ADD / UPDATE the plaintext account number (detail.NewAccountNumberPlain) is
// encrypted (AES-256-GCM, BR-CUST-004) and masked here before persistence.
// ---------------------------------------------------------------------------
func (r *BankDetailChangeRepository) CreateBankDetailRequestWithDocs(
	ctx context.Context,
	sr *domain.ServiceRequest,
	detail *domain.BankDetailChangeDetail,
	audit *domain.AuditLog,
	docs []domain.DocumentUpload,
) ([]string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Encrypt + mask the plaintext account number for ADD / UPDATE using pgp_sym_encrypt.
	var newAccExpr interface{} = nil
	if detail.NewAccountNumberPlain != "" {
		masked := maskAccountNumber(detail.NewAccountNumberPlain)
		detail.NewAccountNumberMasked = &masked
		enc, err := encryptAccountNumberPGP(ctx, r.db, detail.NewAccountNumberPlain)
		if err != nil {
			return nil, fmt.Errorf("encrypt account number: %w", err)
		}
		newAccExpr = enc
	}

	var oldAccExpr interface{} = nil
	if len(detail.OldAccountNumberEncrypted) > 0 {
		oldAccExpr = detail.OldAccountNumberEncrypted
	}

	var documentIDs []string
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		// 1. INSERT service_request.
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

		// 2. INSERT bank_detail_change_detail.
		detSQL, detArgs, err := dblib.Psql.Insert("customer_core.bank_detail_change_detail").
			Columns(
				"detail_id", "request_id", "operation", "bank_account_id",
				"old_account_number_encrypted", "old_account_number_masked", "old_ifsc_code",
				"old_bank_name", "old_branch_name", "old_account_type", "old_purpose",
				"old_is_primary", "old_is_active",
				"new_account_number_encrypted", "new_account_number_masked", "new_ifsc_code",
				"new_bank_name", "new_branch_name", "new_account_type", "new_purpose", "new_is_primary",
				"deactivation_reason", "created_by",
			).
			Values(
				detail.DetailID, detail.RequestID, detail.Operation, detail.BankAccountID,
				oldAccExpr, detail.OldAccountNumberMasked, detail.OldIFSCCode,
				detail.OldBankName, detail.OldBranchName, detail.OldAccountType, detail.OldPurpose,
				detail.OldIsPrimary, detail.OldIsActive,
				newAccExpr, detail.NewAccountNumberMasked, detail.NewIFSCCode,
				detail.NewBankName, detail.NewBranchName, detail.NewAccountType, detail.NewPurpose, detail.NewIsPrimary,
				detail.DeactivationReason, detail.CreatedBy,
			).
			Suffix("RETURNING detail_id, created_at").
			ToSql()
		if err != nil {
			return fmt.Errorf("build bank_detail_change_detail insert: %w", err)
		}
		batch.Queue(detSQL, detArgs...)

		// 3. INSERT audit_log (BR-NFS-016 — every operation is audited).
		auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id").
			Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID).
			ToSql()
		if err != nil {
			return fmt.Errorf("build audit_log insert: %w", err)
		}
		batch.Queue(auditSQL, auditArgs...)

		// 4. INSERT any documents supplied at initiation.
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
			return fmt.Errorf("scan bank_detail_change_detail result: %w", err)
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

// ---------------------------------------------------------------------------
// CreateBankDetailVersion records a new bank-account version and deactivates the
// previous active version for the same account. Executed inside a batched TX.
// Used by the ADD and UPDATE operations on approval.
//
// BATCH: UPDATE old is_active=false + INSERT new version in one TX batch.
// ---------------------------------------------------------------------------
func (r *BankDetailChangeRepository) CreateBankDetailVersion(
	ctx context.Context,
	bankAccountID int64,
	newVersion *domain.BankDetailVersionHistory,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		// 1. Deactivate current active version for this account
		//    (may affect 0 rows for the very first version / ADD).
		deactivateB := dblib.Psql.Update("customer_core.bank_detail_version_history").
			Set("is_active", false).
			Set("effective_to", sq.Expr("NOW()")).
			Where(sq.And{
				sq.Eq{"bank_account_id": bankAccountID},
				sq.Eq{"is_active": true},
			})
		if err := dblib.QueueExecRow(batch, deactivateB); err != nil {
			return fmt.Errorf("queue deactivate bank version: %w", err)
		}

		// 2. INSERT new active version.
		insertB := dblib.Psql.Insert("customer_core.bank_detail_version_history").
			Columns(
				"version_id", "customer_id", "request_id", "bank_account_id", "operation",
				"account_number_encrypted", "account_number_masked", "ifsc_code",
				"bank_name", "branch_name", "account_type", "purpose", "is_primary",
				"version_number", "is_active", "effective_from", "created_by",
			).
			Values(
				newVersion.VersionID, newVersion.CustomerID, newVersion.RequestID, bankAccountID, newVersion.Operation,
				newVersion.AccountNumberEncrypted, newVersion.AccountNumberMasked, newVersion.IFSCCode,
				newVersion.BankName, newVersion.BranchName, newVersion.AccountType, newVersion.Purpose, newVersion.IsPrimary,
				newVersion.VersionNumber, true, sq.Expr("NOW()"), newVersion.CreatedBy,
			).
			Suffix("RETURNING *")
		if err := dblib.QueueReturnRow(batch, insertB, pgx.RowToStructByName[domain.BankDetailVersionHistory], newVersion); err != nil {
			return fmt.Errorf("queue insert bank version: %w", err)
		}

		br := tx.SendBatch(ctx, batch)
		if err := br.Close(); err != nil {
			return fmt.Errorf("exec create bank version batch: %w", err)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// DeactivateBankDetail makes a bank account inactive (DEACTIVATE operation).
// Sets the current active version is_active=false with effective_to=NOW().
// No successor version is inserted — the account simply becomes inactive.
// ---------------------------------------------------------------------------
func (r *BankDetailChangeRepository) DeactivateBankDetail(
	ctx context.Context,
	bankAccountID int64,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.bank_detail_version_history").
		Set("is_active", false).
		Set("effective_to", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"bank_account_id": bankAccountID},
			sq.Eq{"is_active": true},
		})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "DeactivateBankDetail [%d]: %v", bankAccountID, err)
		return fmt.Errorf("deactivate bank detail: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// GetActiveVersion returns the currently active version for a bank account.
// Used to populate old_* fields for UPDATE / DEACTIVATE requests.
// ---------------------------------------------------------------------------
func (r *BankDetailChangeRepository) GetActiveVersion(
	ctx context.Context,
	bankAccountID int64,
) (*domain.BankDetailVersionHistory, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(
		"version_id", "customer_id", "request_id", "bank_account_id", "operation",
		"account_number_encrypted",
		"NULL::text AS account_number", // decoded in Go from account_number_encrypted
		"account_number_masked", "ifsc_code",
		"bank_name", "branch_name", "account_type", "purpose", "is_primary",
		"version_number", "is_active", "effective_from", "effective_to", "created_at", "created_by",
	).
		From("customer_core.bank_detail_version_history").
		Where(sq.And{
			sq.Eq{"bank_account_id": bankAccountID},
			sq.Eq{"is_active": true},
		}).
		Limit(1)

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.BankDetailVersionHistory])
	if err != nil {
		log.Error(ctx, "BankDetail.GetActiveVersion [%d]: %v", bankAccountID, err)
		return nil, err
	}
	fillVersionAccountNumber(ctx, r.db, &result)
	return &result, nil
}

// ---------------------------------------------------------------------------
// ListVersionHistory returns all bank-account versions for a customer in
// chronological order (timeline / history display).
// ---------------------------------------------------------------------------
func (r *BankDetailChangeRepository) ListVersionHistory(
	ctx context.Context,
	customerID int64,
) ([]domain.BankDetailVersionHistory, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(
		"version_id", "customer_id", "request_id", "bank_account_id", "operation",
		"account_number_encrypted",
		"NULL::text AS account_number", // decoded in Go from account_number_encrypted
		"account_number_masked", "ifsc_code",
		"bank_name", "branch_name", "account_type", "purpose", "is_primary",
		"version_number", "is_active", "effective_from", "effective_to", "created_at", "created_by",
	).
		From("customer_core.bank_detail_version_history").
		Where(sq.Eq{"customer_id": customerID}).
		OrderBy("bank_account_id ASC", "version_number ASC")

	results, err := dblib.SelectRows(ctx, r.db, builder, pgx.RowToStructByName[domain.BankDetailVersionHistory])
	if err != nil {
		log.Error(ctx, "BankDetail.ListVersionHistory [%d]: %v", customerID, err)
		return nil, err
	}
	for i := range results {
		fillVersionAccountNumber(ctx, r.db, &results[i])
	}
	return results, nil
}

// GetPriorBankVersion returns the previous bank account version from version history.
func (r *BankDetailChangeRepository) GetPriorBankVersion(ctx context.Context, customerID int64, bankAccountID *int64) (*domain.BankDetailVersionHistory, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cond := sq.And{
		sq.Eq{"customer_id": customerID},
		sq.Eq{"is_active": false},
	}
	if bankAccountID != nil {
		cond = sq.And{
			sq.Eq{"bank_account_id": *bankAccountID},
			sq.Eq{"is_active": false},
		}
	}
	b := dblib.Psql.Select(
		"version_id", "customer_id", "request_id", "bank_account_id", "operation",
		"account_number_encrypted",
		"NULL::text AS account_number", // decoded in Go from account_number_encrypted
		"account_number_masked", "ifsc_code",
		"bank_name", "branch_name", "account_type", "purpose", "is_primary",
		"version_number", "is_active", "effective_from", "effective_to", "created_at", "created_by",
	).From("customer_core.bank_detail_version_history").
		Where(cond).
		OrderBy("effective_to DESC").
		Limit(1)

	res, err := dblib.SelectOne(ctx, r.db, b, pgx.RowToStructByName[domain.BankDetailVersionHistory])
	if err == nil {
		fillVersionAccountNumber(ctx, r.db, &res)
		return &res, nil
	}
	return nil, err
}

// GetOldBankFromLog returns the old bank details from customer_core.customer_bank_account_log (or customer_bank_details_log).
func (r *BankDetailChangeRepository) GetOldBankFromLog(ctx context.Context, customerID int64, bankAccountID *int64) (*domain.CustomerBankAccount, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	tables := []string{"customer_core.customer_bank_account_log", "customer_core.customer_bank_details_log"}
	for _, tbl := range tables {
		pred := sq.And{
			sq.Eq{"customer_id": customerID},
			sq.Eq{"action": "UPDATE_OLD"},
		}
		if bankAccountID != nil && *bankAccountID > 0 {
			pred = append(pred, sq.Eq{"bank_id": *bankAccountID})
		}

		b := dblib.Psql.Select(
			"bank_id", "customer_id", "account_number_masked",
			"ifsc_code", "bank_name", "branch_name",
		).From(tbl).
			Where(pred).
			OrderBy("log_id DESC").
			Limit(1)

		res, err := dblib.SelectOne(ctx, r.db, b, pgx.RowToStructByNameLax[domain.CustomerBankAccount])
		if err == nil {
			return &res, nil
		}

		if bankAccountID != nil && *bankAccountID > 0 {
			b2 := dblib.Psql.Select(
				"bank_id", "customer_id", "account_number_masked",
				"ifsc_code", "bank_name", "branch_name",
			).From(tbl).
				Where(sq.And{
					sq.Eq{"customer_id": customerID},
					sq.Eq{"action": "UPDATE_OLD"},
				}).
				OrderBy("log_id DESC").
				Limit(1)

			res2, err2 := dblib.SelectOne(ctx, r.db, b2, pgx.RowToStructByNameLax[domain.CustomerBankAccount])
			if err2 == nil {
				return &res2, nil
			}
		}
	}

	return nil, fmt.Errorf("no old bank log found for customer %d", customerID)
}

// fillVersionAccountNumber sets AccountNumber from the stored ciphertext (NULL
// stays nil), replacing the SQL-side pgp_sym_decrypt (see pgcrypto.go).
func fillVersionAccountNumber(ctx context.Context, db *dblib.DB, v *domain.BankDetailVersionHistory) {
	if len(v.AccountNumberEncrypted) == 0 {
		return
	}
	acct := decodeAccountNumber(ctx, db, v.AccountNumberEncrypted)
	v.AccountNumber = &acct
}
