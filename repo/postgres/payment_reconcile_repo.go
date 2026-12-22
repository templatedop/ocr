package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
)

// Reconciliation sweep queries (see docs/PMTGW_Backend_Implementation.md
// 10a-sweep). Read-only except ArmRefundUnpaid. No schema change: status-check
// counts come from payment_gateway_api_log, not from a new column.

// ReconcilePendingRow is one payment still without a settled final_status.
type ReconcilePendingRow struct {
	TransactionID string
	IndentID      string
	// AgeSeconds is the row's age since created_at.
	AgeSeconds int64
	// Checks is how many outbound STATUS_CHECK calls were logged for it.
	Checks int64
	// SinceLastCheckSeconds is -1 when it was never checked.
	SinceLastCheckSeconds int64
}

// ReconcileUnbookedRow is one SUCCESS payment that is not authorized yet.
type ReconcileUnbookedRow struct {
	TransactionID string
	IndentID      string
}

// sweepApplicationID is this service's PMTGW application id (pmtgw.applicationid).
// The sweep looks only at payments of that application, so another service that
// shares the payment_transaction table never has its payments refunded by this
// one. Nil (not configured) means no filter.
func (r *PaymentTransactionRepository) sweepApplicationID() *int64 {
	id := int64(r.cfg.GetInt("pmtgw.applicationid"))
	if id <= 0 {
		return nil
	}
	return &id
}

// sweepNotBefore is the sweep's start date, pmtgw.reconcile.notbefore (RFC3339 or
// YYYY-MM-DD, India time). Rows created before it are never looked at, so the rows
// from before the sweep was switched on are not treated as its backlog. Unset or
// unparseable means no cutoff.
func (r *PaymentTransactionRepository) sweepNotBefore() *time.Time {
	s := strings.TrimSpace(r.cfg.GetString("pmtgw.reconcile.notbefore"))
	if s == "" {
		return nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return &t
	}
	if t, err := time.ParseInLocation("2006-01-02", s, time.FixedZone("IST", 5*3600+1800)); err == nil {
		return &t
	}
	log.Error(context.Background(), "pmtgw.reconcile.notbefore %q is not RFC3339 or YYYY-MM-DD; ignoring it", s)
	return nil
}

// FindStalePending returns payments with no settled final_status (NULL or
// PENDING), an indent id, no armed refund and older than minAge, with their
// status-check history from payment_gateway_api_log. Never-checked payments come
// first, then the least recently checked, so a batch moves on instead of
// re-examining the same rows that cannot be resolved (a stuck row once checked
// goes to the back).
func (r *PaymentTransactionRepository) FindStalePending(ctx context.Context, minAge time.Duration, limit int) ([]ReconcilePendingRow, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	const q = `
SELECT p.transaction_id, p.indent_id,
       EXTRACT(EPOCH FROM (NOW() - p.created_at))::bigint AS age_s,
       COALESCE(l.checks, 0) AS checks,
       COALESCE(EXTRACT(EPOCH FROM (NOW() - l.last_at))::bigint, -1) AS since_last_s
FROM customer_core.payment_transaction p
LEFT JOIN LATERAL (
    SELECT COUNT(*) AS checks, MAX(g.created_at) AS last_at
    FROM customer_core.payment_gateway_api_log g
    WHERE g.transaction_id = p.transaction_id
      AND g.indent_id = p.indent_id
      AND g.api_name = 'STATUS_CHECK'
      AND g.direction = 'OUTBOUND'
) l ON TRUE
WHERE (p.final_status IS NULL OR p.final_status = 'PENDING')
  AND p.indent_id IS NOT NULL
  AND p.indent_status IS DISTINCT FROM 'FAILED'
  AND p.is_refund_eligible IS NOT TRUE
  AND p.created_at < NOW() - make_interval(secs => $1)
  AND ($3::bigint IS NULL OR p.application_id = $3::bigint)
  AND ($4::timestamptz IS NULL OR p.created_at >= $4::timestamptz)
ORDER BY l.last_at ASC NULLS FIRST, p.created_at ASC
LIMIT $2`

	rows, err := r.db.Pool.Query(ctx, q, minAge.Seconds(), limit, r.sweepApplicationID(), r.sweepNotBefore())
	if err != nil {
		log.Error(ctx, "PaymentTransaction.FindStalePending: %v", err)
		return nil, fmt.Errorf("find stale pending payments: %w", err)
	}
	defer rows.Close()

	var out []ReconcilePendingRow
	for rows.Next() {
		var x ReconcilePendingRow
		if err := rows.Scan(&x.TransactionID, &x.IndentID, &x.AgeSeconds, &x.Checks, &x.SinceLastCheckSeconds); err != nil {
			return nil, fmt.Errorf("scan stale pending payment: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// FindUnbookedSuccess returns SUCCESS payments that are not authorized, have no
// armed refund and are not held for reconciliation, older than minAge, that a
// new authorize run may claim: never attempted, FAILED, or IN_PROGRESS with a
// stale claim.
func (r *PaymentTransactionRepository) FindUnbookedSuccess(ctx context.Context, minAge time.Duration, limit int) ([]ReconcileUnbookedRow, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	staleAfter := r.cfg.GetDuration("pmtgw.authorize.staleafter")
	if staleAfter <= 0 {
		staleAfter = defaultAuthorizeClaimStaleAfter
	}

	const q = `
SELECT transaction_id, indent_id
FROM customer_core.payment_transaction
WHERE final_status = 'SUCCESS'
  AND authorize_success = FALSE
  AND indent_id IS NOT NULL
  AND is_refund_eligible IS NOT TRUE
  AND COALESCE(authorize_response->>'needs_reconciliation', 'false') <> 'true'
  AND (authorize_status IS NULL
       OR authorize_status = 'FAILED'
       OR (authorize_status = 'IN_PROGRESS'
           AND authorize_claimed_at < NOW() - make_interval(secs => $1)))
  AND created_at < NOW() - make_interval(secs => $2)
  AND ($4::bigint IS NULL OR application_id = $4::bigint)
  AND ($5::timestamptz IS NULL OR created_at >= $5::timestamptz)
ORDER BY created_at ASC
LIMIT $3`

	rows, err := r.db.Pool.Query(ctx, q, staleAfter.Seconds(), minAge.Seconds(), limit, r.sweepApplicationID(), r.sweepNotBefore())
	if err != nil {
		log.Error(ctx, "PaymentTransaction.FindUnbookedSuccess: %v", err)
		return nil, fmt.Errorf("find unbooked success payments: %w", err)
	}
	defer rows.Close()

	var out []ReconcileUnbookedRow
	for rows.Next() {
		var x ReconcileUnbookedRow
		if err := rows.Scan(&x.TransactionID, &x.IndentID); err != nil {
			return nil, fmt.Errorf("scan unbooked success payment: %w", err)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// ArmRefundUnpaid ends a payment that never reached SUCCESS: not rendered, FULL
// refund of the indent amount, placeholder '0' references (as MarkCreateFailed
// does) and streamed_to_pg_at cleared so it goes out on the refund stream. The
// PG refunds only if it actually received the money. final_status stays PENDING.
//
// Armed means final for this indent: ClaimAuthorize refuses a refund-armed row,
// so a payment that is completed late is refunded, never booked.
//
// Guarded in SQL: only a row still PENDING/NULL, not already refund-armed and
// not refunded. Returns false when nothing matched (it settled in the meantime).
func (r *PaymentTransactionRepository) ArmRefundUnpaid(ctx context.Context, transactionID, indentID, reason string) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("rrn", sq.Expr("COALESCE(rrn, '0')")).
		Set("bank_transaction_id", sq.Expr("COALESCE(bank_transaction_id, '0')")).
		Set("reference_number", sq.Expr("COALESCE(reference_number, '0')")).
		Set("service_rendered_status", false).
		Set("service_rendered_state", ServiceRenderedStateNotRendered).
		Set("service_rendered_amount", 0).
		Set("service_rendered_at", sq.Expr("NOW()")).
		Set("is_refund_eligible", true).
		Set("refund_type", "FULL").
		Set("refund_amount", sq.Expr("indent_amount")).
		Set("eligible_refund_amount", sq.Expr("indent_amount")).
		Set("remaining_refundable_amount", sq.Expr("GREATEST(indent_amount - previously_refunded_amount, 0)")).
		Set("indent_created_at", sq.Expr("COALESCE(indent_created_at, created_at)")).
		Set("refund_remarks", reason).
		Set("streamed_to_pg_at", nil).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
			sq.Or{sq.Eq{"final_status": nil}, sq.Eq{"final_status": "PENDING"}},
			sq.Expr("is_refund_eligible IS NOT TRUE"),
			sq.Expr("is_refund_processed IS NOT TRUE"),
		}).
		Suffix("RETURNING id")

	query, args, err := builder.ToSql()
	if err != nil {
		return false, fmt.Errorf("build arm refund unpaid query: %w", err)
	}
	var id int64
	err = r.db.Pool.QueryRow(ctx, query, args...).Scan(&id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		log.Error(ctx, "PaymentTransaction.ArmRefundUnpaid [%s/%s]: %v", transactionID, indentID, err)
		return false, fmt.Errorf("arm refund for unpaid payment: %w", err)
	}
	return true, nil
}
