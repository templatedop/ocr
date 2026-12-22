// Package postgres — SBI e-Mandate registration repository (migration 038).
//
// Lifecycle (see docs/ENACH_Registration_Implementation_Plan.md §6.4):
//
//	NextRefNo            — allocate PLIEN{YYYYMMDD}{SEQ6} under a row lock.
//	InsertInitiated      — BEFORE building the outbound payload. status=INITIATED.
//	MarkRedirected       — encdata handed to the browser. status=REDIRECTED.
//	MarkBuildFailed      — the build/encrypt step itself failed. status=FAILED.
//	UpdateFromResponse   — SBI's browser response, already checksum-verified.
//	ApplyVerification    — Double Verification outcome + verification_status.
//	ClaimVerification    — increments verification_attempts; the DV guard.
//	GetByRefNo / GetByRefNoOK / ListByCustomer — reads.
//	FindReconciliation Candidates — rows past TAT with no final answer.
package postgres

import (
	"context"
	"fmt"
	"sort"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// enachMandateTable is the fully-qualified table name.
const enachMandateTable = "customer_core.enach_mandate"

// enachMandateColumns is the canonical column list for enach_mandate reads.
// Order is irrelevant to pgx.RowToStructByName but the list must stay complete,
// or a newly added column silently reads as its zero value.
var enachMandateColumns = []string{
	"id", "ref_no", "request_id", "customer_id", "policy_number", "merchant_code",
	"sbi_ref_no", "npci_mndt_req_id",
	"amount", "amount_type", "seq_tp", "frqcy",
	"first_colltn_dt", "fnl_colltn_dt", "colltn_amt", "max_amt",
	"debtor_name", "debtor_acc_no", "debtor_acc_last4", "debtor_bank_ifsc",
	"debtor_bank_name", "account_type",
	"customer_email", "customer_mobile",
	"util_code", "util_name", "cat_code", "cat_desc", "creditor_name", "creditor_acc_no",
	"onus_offus", "auth_mode",
	"status", "status_desc", "failure_reason",
	"verification_status", "verification_attempts",
	"redirected_at", "response_received_at", "verified_at",
	"created_at", "updated_at", "created_by", "updated_by", "version",
}

// EnachMandateRepository handles DB operations for customer_core.enach_mandate.
type EnachMandateRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewEnachMandateRepository constructs the repository.
func NewEnachMandateRepository(db *dblib.DB, cfg *config.Config) *EnachMandateRepository {
	return &EnachMandateRepository{db: db, cfg: cfg}
}

// ---------------------------------------------------------------------------
// NextRefNo allocates the next per-day reference: PLIEN{YYYYMMDD}{SEQ6}.
//
// The counter is an upsert with RETURNING inside a transaction, which takes a
// row lock for the date and makes concurrent /initiate calls serialise on it
// rather than collide on enach_mandate's UNIQUE(ref_no). Same mechanism as
// GenerateTicketNumber (BR-NFS-011).
//
// The date comes from CURRENT_DATE — the DB clock — so a skewed app server
// cannot mint a reference for the wrong day.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) NextRefNo(ctx context.Context) (string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var refNo string
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		const upsert = `
			INSERT INTO customer_core.enach_ref_sequence (sequence_date, sequence_value)
			VALUES (CURRENT_DATE, 1)
			ON CONFLICT (sequence_date)
			DO UPDATE SET sequence_value = enach_ref_sequence.sequence_value + 1
			RETURNING sequence_value, CURRENT_DATE`

		var seq int64
		var today time.Time
		if err := tx.QueryRow(ctx, upsert).Scan(&seq, &today); err != nil {
			return fmt.Errorf("allocate enach ref sequence: %w", err)
		}
		refNo = fmt.Sprintf("PLIEN%s%06d", today.Format("20060102"), seq)
		return nil
	})
	if err != nil {
		log.Error(ctx, "EnachMandate.NextRefNo: %v", err)
		return "", err
	}
	return refNo, nil
}

// ---------------------------------------------------------------------------
// InsertInitiated writes the row BEFORE the outbound payload is built, so every
// attempt has a durable row even when the customer abandons SBI's page or the
// response POST is lost. The reconciliation sweep depends on this.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) InsertInitiated(ctx context.Context, m *domain.EnachMandate) (int64, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query, args, err := dblib.Psql.Insert(enachMandateTable).
		Columns(
			"ref_no", "request_id", "customer_id", "policy_number", "merchant_code",
			"amount", "amount_type", "seq_tp", "frqcy",
			"first_colltn_dt", "fnl_colltn_dt", "colltn_amt", "max_amt",
			"debtor_name", "debtor_acc_no", "debtor_acc_last4", "debtor_bank_ifsc",
			"debtor_bank_name", "account_type",
			"customer_email", "customer_mobile",
			"util_code", "util_name", "cat_code", "cat_desc", "creditor_name", "creditor_acc_no",
			"onus_offus", "status", "verification_status", "created_by",
		).
		Values(
			m.RefNo, m.RequestID, m.CustomerID, m.PolicyNumber, m.MerchantCode,
			m.Amount, m.AmountType, m.SeqTp, m.Frqcy,
			m.FirstColltnDt, m.FnlColltnDt, m.ColltnAmt, m.MaxAmt,
			m.DebtorName, m.DebtorAccNo, m.DebtorAccLast4, m.DebtorBankIFSC,
			m.DebtorBankName, m.AccountType,
			m.CustomerEmail, m.CustomerMobile,
			m.UtilCode, m.UtilName, m.CatCode, m.CatDesc, m.CreditorName, m.CreditorAccNo,
			m.OnUsOffUs, domain.EnachStatusInitiated, domain.EnachVerificationNotVerified, m.CreatedBy,
		).
		Suffix("RETURNING id, created_at").
		ToSql()
	if err != nil {
		return 0, fmt.Errorf("build enach_mandate insert: %w", err)
	}

	var id int64
	if err := r.db.Pool.QueryRow(ctx, query, args...).Scan(&id, &m.CreatedAt); err != nil {
		// Deliberately logs ref_no only — never the account number.
		log.Error(ctx, "EnachMandate.InsertInitiated [%s]: %v", m.RefNo, err)
		return 0, fmt.Errorf("insert enach_mandate: %w", err)
	}
	m.ID = id
	m.Status = domain.EnachStatusInitiated
	m.VerificationStatus = domain.EnachVerificationNotVerified
	return id, nil
}

// ---------------------------------------------------------------------------
// MarkRedirected records that encdata was handed to the browser. From here on
// the row is the reconciler's responsibility if no response arrives.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) MarkRedirected(ctx context.Context, refNo string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update(enachMandateTable).
		Set("status", domain.EnachStatusRedirected).
		Set("redirected_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"ref_no": refNo},
			sq.Eq{"status": domain.EnachStatusInitiated},
		})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "EnachMandate.MarkRedirected [%s]: %v", refNo, err)
		return fmt.Errorf("mark enach_mandate redirected: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// MarkBuildFailed terminates a row whose payload could not be built or
// encrypted — a missing merchant key, a bad config value. There is nothing for
// the reconciler to chase because nothing was ever sent.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) MarkBuildFailed(ctx context.Context, refNo, reason string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update(enachMandateTable).
		Set("status", domain.EnachStatusFailed).
		Set("failure_reason", enachTruncateReason(reason)).
		Where(sq.Eq{"ref_no": refNo})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "EnachMandate.MarkBuildFailed [%s]: %v", refNo, err)
		return fmt.Errorf("mark enach_mandate build failed: %w", err)
	}
	return nil
}

// EnachResponseUpdate carries the checksum-verified values from SBI's browser
// response. Only non-nil fields are written.
type EnachResponseUpdate struct {
	Status        string
	SBIRefNo      *string
	NPCIMndtReqID *string
	AuthMode      *string
	StatusDesc    *string
	FailureReason *string
}

// ---------------------------------------------------------------------------
// UpdateFromResponse applies SBI's browser response.
//
// The WHERE clause excludes terminal statuses, so a redelivered response for a
// mandate already SUCCESS/FAILED/EXPIRED/REJECTED updates nothing. Returns
// applied=false in that case, which the caller reports as an idempotent no-op
// (plan §6.6, §9.8) rather than an error.
//
// This method assumes the checksum has ALREADY been verified by the caller.
// Nothing here re-reads `status` from an unverified payload.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) UpdateFromResponse(ctx context.Context, refNo string, u EnachResponseUpdate) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update(enachMandateTable).
		Set("status", u.Status).
		Set("response_received_at", sq.Expr("NOW()")).
		Set("version", sq.Expr("version + 1"))

	if u.SBIRefNo != nil {
		builder = builder.Set("sbi_ref_no", *u.SBIRefNo)
	}
	if u.NPCIMndtReqID != nil {
		builder = builder.Set("npci_mndt_req_id", *u.NPCIMndtReqID)
	}
	if u.AuthMode != nil {
		builder = builder.Set("auth_mode", *u.AuthMode)
	}
	if u.StatusDesc != nil {
		builder = builder.Set("status_desc", enachTruncateReason(*u.StatusDesc))
	}
	if u.FailureReason != nil {
		builder = builder.Set("failure_reason", enachTruncateReason(*u.FailureReason))
	}

	// RETURNING id + ErrNoRows is how this repo detects "the guarded UPDATE
	// matched nothing" (see PaymentTransactionRepository.ClaimAuthorize) —
	// preferred over inspecting a command tag.
	query, args, err := builder.
		Where(sq.And{
			sq.Eq{"ref_no": refNo},
			sq.NotEq{"status": enachTerminalStatusList()},
		}).
		Suffix("RETURNING id").
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build enach_mandate response update: %w", err)
	}

	var id int64
	err = r.db.Pool.QueryRow(ctx, query, args...).Scan(&id)
	if err == pgx.ErrNoRows {
		// Already terminal: SBI redelivered a response we have finished with.
		return false, nil
	}
	if err != nil {
		log.Error(ctx, "EnachMandate.UpdateFromResponse [%s]: %v", refNo, err)
		return false, fmt.Errorf("update enach_mandate from response: %w", err)
	}
	return true, nil
}

// ---------------------------------------------------------------------------
// ClaimVerification increments verification_attempts and returns the new count.
//
// Called before each Double Verification attempt so the attempt is counted even
// if the process dies mid-call — an uncounted retry loop against the bank is
// worse than an over-counted one.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) ClaimVerification(ctx context.Context, refNo string) (int, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	const q = `
		UPDATE customer_core.enach_mandate
		   SET verification_attempts = verification_attempts + 1
		 WHERE ref_no = $1
		RETURNING verification_attempts`

	var attempts int
	if err := r.db.Pool.QueryRow(ctx, q, refNo).Scan(&attempts); err != nil {
		log.Error(ctx, "EnachMandate.ClaimVerification [%s]: %v", refNo, err)
		return 0, fmt.Errorf("claim enach verification attempt: %w", err)
	}
	return attempts, nil
}

// EnachVerificationUpdate carries a Double Verification outcome.
type EnachVerificationUpdate struct {
	Status             string
	VerificationStatus string
	SBIRefNo           *string
	NPCIMndtReqID      *string
	StatusDesc         *string
	FailureReason      *string
}

// ---------------------------------------------------------------------------
// ApplyVerification writes the Double Verification outcome.
//
// verified_at is stamped only when the two responses actually agreed; a
// MISMATCH leaves it NULL so "when was this verified" can never be answered
// affirmatively for a row that was not.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) ApplyVerification(ctx context.Context, refNo string, u EnachVerificationUpdate) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update(enachMandateTable).
		Set("status", u.Status).
		Set("verification_status", u.VerificationStatus).
		Set("version", sq.Expr("version + 1"))

	if u.VerificationStatus == domain.EnachVerificationVerified {
		builder = builder.Set("verified_at", sq.Expr("NOW()"))
	}
	if u.SBIRefNo != nil {
		builder = builder.Set("sbi_ref_no", *u.SBIRefNo)
	}
	if u.NPCIMndtReqID != nil {
		builder = builder.Set("npci_mndt_req_id", *u.NPCIMndtReqID)
	}
	if u.StatusDesc != nil {
		builder = builder.Set("status_desc", enachTruncateReason(*u.StatusDesc))
	}
	if u.FailureReason != nil {
		builder = builder.Set("failure_reason", enachTruncateReason(*u.FailureReason))
	}

	builder = builder.Where(sq.Eq{"ref_no": refNo})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "EnachMandate.ApplyVerification [%s]: %v", refNo, err)
		return fmt.Errorf("apply enach verification: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// MarkExpired closes out a mandate that never reached a final answer within
// dv.maxattempts. Terminal, and deliberately NOT reported to the customer as a
// failure of their bank — the outcome is genuinely unknown, which the status
// description must say.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) MarkExpired(ctx context.Context, refNo, reason string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update(enachMandateTable).
		Set("status", domain.EnachStatusExpired).
		Set("status_desc", enachTruncateReason(reason)).
		Set("version", sq.Expr("version + 1")).
		Where(sq.And{
			sq.Eq{"ref_no": refNo},
			sq.NotEq{"status": enachTerminalStatusList()},
		})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "EnachMandate.MarkExpired [%s]: %v", refNo, err)
		return fmt.Errorf("mark enach_mandate expired: %w", err)
	}
	return nil
}

// ─── helpers ────────────────────────────────────────────────────────────────

// enachTerminalStatusList is the slice form of domain.EnachTerminalStatuses for
// use in a squirrel NOT IN clause. Built from the map so the two cannot drift,
// and SORTED so the generated SQL is byte-identical between calls — map
// iteration order is randomised, which would otherwise produce a different
// query string every time and defeat statement caching.
func enachTerminalStatusList() []string {
	out := make([]string, 0, len(domain.EnachTerminalStatuses))
	for s := range domain.EnachTerminalStatuses {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// enachTruncateReason clips a bank-supplied reason to the column width (500) so a
// verbose gateway message can never abort the UPDATE that records the outcome.
func enachTruncateReason(s string) string {
	const max = 500
	if len(s) <= max {
		return s
	}
	return s[:max]
}
