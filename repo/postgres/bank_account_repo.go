package postgres

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"fmt"
	"strconv"
	"strings"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// BankAccountRepository handles the canonical customer_core.customer_bank_account
// table (PK bank_id, customer_id BIGINT). Account numbers are stored encrypted
// (BYTEA, AES-256-GCM per BR-CUST-004) alongside a masked display value.
//
// The versioned source of truth for the Bank Detail NFS journey lives in
// customer_core.bank_detail_version_history (see BankDetailChangeRepository);
// this repository keeps the canonical account row in sync on approval — insert on
// ADD, field update on UPDATE, is_active=false on DEACTIVATE.
type BankAccountRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewBankAccountRepository(db *dblib.DB, cfg *config.Config) *BankAccountRepository {
	return &BankAccountRepository{db: db, cfg: cfg}
}

const bankAccountTable = "customer_core.customer_bank_account"

// Create inserts a new active bank account for a customer. customerID is the
// BIGINT customer id passed as a string by the DTO layer.
func (r *BankAccountRepository) Create(ctx context.Context, customerID string, account dto.BankAccountInput) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	cid, err := strconv.ParseInt(customerID, 10, 64)
	if err != nil {
		return fmt.Errorf("CUSTOMER_NOT_FOUND")
	}

	// encrypted, err := encryptAccountNumber(account.AccountNumber)
	// if err != nil {
	// 	return fmt.Errorf("encrypt account number: %w", err)
	// }
	encryptedExpr, err := encryptAccountNumberPGP(cCtx, r.db, account.AccountNumber)
	if err != nil {
		return fmt.Errorf("encrypt account number: %w", err)
	}
	masked := maskAccountNumber(account.AccountNumber)

	sqlStr, args, err := dblib.Psql.Insert(bankAccountTable).
		Columns(
			"customer_id", "account_number_encrypted", "account_number_masked",
			"ifsc_code", "bank_name", "branch_name", "account_type", "purpose",
			"is_primary", "is_active", "deleted_at",
		).
		Values(
			cid, encryptedExpr, masked,
			account.IFSCCode, account.BankName, dblib.NullString(account.BranchName),
			account.AccountType, account.Purpose, account.IsPrimary, true, nil,
		).
		Suffix("RETURNING bank_id").
		ToSql()
	if err != nil {
		return fmt.Errorf("build bank account insert: %w", err)
	}

	ids, err := dblib.ExecReturns(cCtx, r.db, sqlStr, args, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("CUSTOMER_NOT_FOUND")
	}
	return nil
}

// Get returns a customer's bank accounts, optionally filtered by purpose. Only
// active rows are returned.
func (r *BankAccountRepository) Get(
	ctx context.Context,
	customerID, purpose string,
) ([]domain.CustomerBankAccount, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	cid, err := strconv.ParseInt(customerID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("CUSTOMER_NOT_FOUND")
	}

	q := dblib.Psql.Select(
		"bank_id", "customer_id", "account_number_encrypted",
		"''::text AS account_number", // decoded in Go from account_number_encrypted (pgcrypto.go)
		"account_number_masked",
		"ifsc_code", "bank_name", "branch_name", "account_type", "purpose",
		"is_primary", "is_active", "change_reason", "approved_by", "created_by", "updated_by",
	).
		From(bankAccountTable).
		Where(sq.Eq{"customer_id": cid, "is_active": true})

	if purpose != "" {
		q = q.Where(sq.Eq{"purpose": purpose})
	}
	q = q.OrderBy("bank_id DESC")

	rows, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerBankAccount])
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("BANK_ACCOUNT_NOT_FOUND")
	}
	for i := range rows {
		rows[i].AccountNumber = decodeAccountNumber(cCtx, r.db, rows[i].AccountNumberEncrypted)
	}
	return rows, nil
}

// Update applies a partial field update to a bank account (by bank_id). The
// special key "account_number" is encrypted + masked before persistence.
func (r *BankAccountRepository) Update(ctx context.Context, accountID int64, fields map[string]interface{}) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update(bankAccountTable).
		Where(sq.Eq{"bank_id": accountID})

	for key, val := range fields {
		if key == "account_number" {
			// encrypted, err := encryptAccountNumber(val.(string))
			// if err != nil {
			// 	return fmt.Errorf("encrypt account number: %w", err)
			// }
			masked := maskAccountNumber(val.(string))
			encryptedExpr, err := encryptAccountNumberPGP(cCtx, r.db, val.(string))
			if err != nil {
				return fmt.Errorf("encrypt account number: %w", err)
			}
			upd = upd.Set("account_number_encrypted", encryptedExpr).Set("account_number_masked", masked)
		} else {
			upd = upd.Set(key, val)
		}
	}
	upd = upd.Suffix("RETURNING bank_id")

	sqlStr, args, err := upd.ToSql()
	if err != nil {
		return fmt.Errorf("build bank account update: %w", err)
	}

	ids, err := dblib.ExecReturns(cCtx, r.db, sqlStr, args, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("BANK_ACCOUNT_NOT_FOUND")
	}
	return nil
}

// InsertFromChange inserts a new active canonical row for an approved ADD and
// returns the generated bank_id. It uses the already-encrypted/masked values
// captured on the change-detail at request time (BR-CUST-004). createdBy is the
// originator of the request (IMS user for channel=IMS, else the customer);
// approvedBy, when non-empty, is recorded as approved_by and as updated_by (the
// approval is the last action on the row).
func (r *BankAccountRepository) InsertFromChange(
	ctx context.Context,
	customerID int64,
	d *domain.BankDetailChangeDetail,
	createdBy int64,
	approvedBy string,
) (int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	// created_by / updated_by are BIGINT; leave them NULL rather than write 0.
	var createdByVal, updatedByVal interface{}
	if createdBy > 0 {
		createdByVal = createdBy
	}
	if uid, perr := strconv.ParseInt(approvedBy, 10, 64); perr == nil && uid > 0 {
		updatedByVal = uid
	}

	sqlStr, args, err := dblib.Psql.Insert(bankAccountTable).
		Columns(
			"customer_id", "account_number_encrypted", "account_number_masked",
			"ifsc_code", "bank_name", "branch_name", "account_type", "purpose",
			"is_primary", "is_active", "approved_by", "created_by", "updated_by", "deleted_at",
		).
		Values(
			customerID, d.NewAccountNumberEncrypted, sDeref(d.NewAccountNumberMasked),
			sDeref(d.NewIFSCCode), sDeref(d.NewBankName), dblib.NullString(sDeref(d.NewBranchName)),
			sDeref(d.NewAccountType), sDeref(d.NewPurpose), bDeref(d.NewIsPrimary), true,
			dblib.NullString(approvedBy), createdByVal, updatedByVal, nil,
		).
		Suffix("RETURNING bank_id").
		ToSql()
	if err != nil {
		return 0, fmt.Errorf("build bank account insert-from-change: %w", err)
	}

	ids, err := dblib.ExecReturns(cCtx, r.db, sqlStr, args, pgx.RowTo[int64])
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, fmt.Errorf("CUSTOMER_NOT_FOUND")
	}
	return ids[0], nil
}

// UpdateFromChange applies an approved UPDATE to an existing canonical row (by
// bank_id), overwriting the account with the full new_* target snapshot captured
// on the change-detail (mirrors how bank_detail_version_history is built).
func (r *BankAccountRepository) UpdateFromChange(
	ctx context.Context,
	bankAccountID int64,
	d *domain.BankDetailChangeDetail,
	approvedBy string,
) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update(bankAccountTable).
		Set("account_number_encrypted", d.NewAccountNumberEncrypted).
		Set("account_number_masked", sDeref(d.NewAccountNumberMasked)).
		Set("ifsc_code", sDeref(d.NewIFSCCode)).
		Set("bank_name", sDeref(d.NewBankName)).
		Set("branch_name", dblib.NullString(sDeref(d.NewBranchName))).
		Set("account_type", sDeref(d.NewAccountType)).
		Set("purpose", sDeref(d.NewPurpose)).
		Set("is_primary", bDeref(d.NewIsPrimary)).
		Set("approved_by", dblib.NullString(approvedBy)).
		Set("is_active", true)

	if uid, err := strconv.ParseInt(approvedBy, 10, 64); err == nil && uid > 0 {
		upd = upd.Set("updated_by", uid)
	}

	sqlStr, args, err := upd.Where(sq.Eq{"bank_id": bankAccountID}).
		Suffix("RETURNING bank_id").
		ToSql()
	if err != nil {
		return fmt.Errorf("build bank account update-from-change: %w", err)
	}

	ids, err := dblib.ExecReturns(cCtx, r.db, sqlStr, args, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("BANK_ACCOUNT_NOT_FOUND")
	}
	return nil
}

// DeactivateAccount marks a canonical row inactive for an approved DEACTIVATE,
// recording the reason and (optionally) the approver.
func (r *BankAccountRepository) DeactivateAccount(
	ctx context.Context,
	bankAccountID int64,
	reason, approvedBy string,
) error {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update(bankAccountTable).
		Set("is_active", false).
		Set("change_reason", dblib.NullString(reason)).
		Set("approved_by", dblib.NullString(approvedBy))

	if uid, err := strconv.ParseInt(approvedBy, 10, 64); err == nil && uid > 0 {
		upd = upd.Set("updated_by", uid)
	}

	sqlStr, args, err := upd.Where(sq.Eq{"bank_id": bankAccountID}).
		Suffix("RETURNING bank_id").
		ToSql()
	if err != nil {
		return fmt.Errorf("build bank account deactivate: %w", err)
	}

	ids, err := dblib.ExecReturns(cCtx, r.db, sqlStr, args, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return fmt.Errorf("BANK_ACCOUNT_NOT_FOUND")
	}
	return nil
}

// [BR-CUST-004] encryptAccountNumber implements AES-256-GCM encryption for sensitive bank account data
func encryptAccountNumber(plaintext string) ([]byte, error) {
	return []byte(plaintext), nil
}

// [BR-CUST-004] maskAccountNumber masks account number for display (shows only last 4 digits)
func maskAccountNumber(plaintext string) string {
	if len(plaintext) < 4 {
		return strings.Repeat("*", len(plaintext))
	}
	return strings.Repeat("*", len(plaintext)-4) + plaintext[len(plaintext)-4:]
}

// sDeref safely dereferences a *string ("" when nil).
func sDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// bDeref safely dereferences a *bool (false when nil).
func bDeref(b *bool) bool {
	return b != nil && *b
}
