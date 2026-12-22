// Package postgres — enach_mandate READ and RECONCILIATION queries
// (migration 038).
//
// Split from enach_mandate_repo.go, which holds the lifecycle writes, to stay
// inside the CLAUDE.md 500-line limit. Same receiver type.
package postgres

import (
	"context"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// ─── reads ──────────────────────────────────────────────────────────────────

// GetByRefNo loads a mandate by our reference. Returns pgx.ErrNoRows when absent.
func (r *EnachMandateRepository) GetByRefNo(ctx context.Context, refNo string) (*domain.EnachMandate, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(enachMandateColumns...).
		From(enachMandateTable).
		Where(sq.Eq{"ref_no": refNo})

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.EnachMandate])
	if err != nil {
		log.Error(ctx, "EnachMandate.GetByRefNo [%s]: %v", refNo, err)
		return nil, err
	}
	return &result, nil
}

// GetByRefNoOK loads a mandate, distinguishing "absent" from "failed" without
// forcing the caller to compare against pgx.ErrNoRows.
func (r *EnachMandateRepository) GetByRefNoOK(ctx context.Context, refNo string) (*domain.EnachMandate, bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(enachMandateColumns...).
		From(enachMandateTable).
		Where(sq.Eq{"ref_no": refNo})

	result, ok, err := dblib.SelectOneOK(ctx, r.db, builder, pgx.RowToStructByName[domain.EnachMandate])
	if err != nil {
		log.Error(ctx, "EnachMandate.GetByRefNoOK [%s]: %v", refNo, err)
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	return &result, true, nil
}

// EnachListFilter narrows ListByCustomer.
type EnachListFilter struct {
	CustomerID   int64
	Status       *string
	PolicyNumber *string
	// RegisteredOnly restricts the result to mandates that are actually live
	// (SUCCESS + VERIFIED) — the filter the mandate register screen uses.
	RegisteredOnly bool
	Limit          int
}

// ListByCustomer returns a customer's mandate attempts, newest first.
func (r *EnachMandateRepository) ListByCustomer(ctx context.Context, filter EnachListFilter) ([]domain.EnachMandate, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conditions := sq.And{sq.Eq{"customer_id": filter.CustomerID}}
	if filter.Status != nil && *filter.Status != "" {
		conditions = append(conditions, sq.Eq{"status": *filter.Status})
	}
	if filter.PolicyNumber != nil && *filter.PolicyNumber != "" {
		conditions = append(conditions, sq.Eq{"policy_number": *filter.PolicyNumber})
	}
	if filter.RegisteredOnly {
		conditions = append(conditions,
			sq.Eq{"status": domain.EnachStatusSuccess},
			sq.Eq{"verification_status": domain.EnachVerificationVerified},
		)
	}

	limit := filter.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	builder := dblib.Psql.Select(enachMandateColumns...).
		From(enachMandateTable).
		Where(conditions).
		OrderBy("created_at DESC").
		Limit(uint64(limit))

	results, err := dblib.SelectRows(ctx, r.db, builder, pgx.RowToStructByName[domain.EnachMandate])
	if err != nil {
		log.Error(ctx, "EnachMandate.ListByCustomer [%d]: %v", filter.CustomerID, err)
		return nil, err
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// FindReconciliationCandidates returns mandates with no final answer whose
// agreed TAT has elapsed — the customer closed the tab, or the response POST
// never arrived.
//
// This is the mechanism that satisfies SRGD §II's requirement to run Double
// Verification "irrespective of the reception/non reception of the responses".
// Rows are ordered oldest-first so a backlog drains in the order it accrued,
// and capped so one sweep cannot flood the bank.
//
// olderThan is measured from redirected_at where set, falling back to
// created_at for rows that failed before redirect was recorded.
// ---------------------------------------------------------------------------
func (r *EnachMandateRepository) FindReconciliationCandidates(ctx context.Context, olderThan time.Duration, maxAttempts, limit int) ([]domain.EnachMandate, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if limit <= 0 || limit > 500 {
		limit = 100
	}
	cutoff := time.Now().Add(-olderThan)

	builder := dblib.Psql.Select(enachMandateColumns...).
		From(enachMandateTable).
		Where(sq.And{
			// Matches the partial index idx_enach_mandate_reconcile.
			sq.Eq{"status": []string{
				domain.EnachStatusRedirected,
				domain.EnachStatusResponseReceived,
				domain.EnachStatusPending,
			}},
			sq.Expr("COALESCE(redirected_at, created_at) < ?", cutoff),
			sq.Lt{"verification_attempts": maxAttempts},
		}).
		OrderBy("COALESCE(redirected_at, created_at) ASC").
		Limit(uint64(limit))

	results, err := dblib.SelectRows(ctx, r.db, builder, pgx.RowToStructByName[domain.EnachMandate])
	if err != nil {
		log.Error(ctx, "EnachMandate.FindReconciliationCandidates: %v", err)
		return nil, err
	}
	return results, nil
}

// FindActiveForCustomerPolicy returns an in-flight attempt for the same
// customer+policy, if any.
//
// Used by /initiate to return the existing row rather than minting a second
// ref_no (plan §6.6) — every extra attempt is another Re. 1 debit exposure.
func (r *EnachMandateRepository) FindActiveForCustomerPolicy(ctx context.Context, customerID int64, policyNumber string) (*domain.EnachMandate, bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conditions := sq.And{
		sq.Eq{"customer_id": customerID},
		sq.Eq{"status": []string{domain.EnachStatusInitiated, domain.EnachStatusRedirected}},
	}
	if policyNumber == "" {
		conditions = append(conditions, sq.Eq{"policy_number": nil})
	} else {
		conditions = append(conditions, sq.Eq{"policy_number": policyNumber})
	}

	builder := dblib.Psql.Select(enachMandateColumns...).
		From(enachMandateTable).
		Where(conditions).
		OrderBy("created_at DESC").
		Limit(1)

	result, ok, err := dblib.SelectOneOK(ctx, r.db, builder, pgx.RowToStructByName[domain.EnachMandate])
	if err != nil {
		log.Error(ctx, "EnachMandate.FindActiveForCustomerPolicy [%d/%s]: %v", customerID, policyNumber, err)
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	return &result, true, nil
}

// CountRecentAttempts counts a customer's attempts inside a window, backing the
// rate limit on /initiate (plan §9.9). Each attempt is a real Re. 1 debit
// exposure, so this is a money control, not just abuse prevention.
func (r *EnachMandateRepository) CountRecentAttempts(ctx context.Context, customerID int64, window time.Duration) (int, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	const q = `
		SELECT COUNT(*)
		  FROM customer_core.enach_mandate
		 WHERE customer_id = $1
		   AND created_at > $2`

	var count int
	if err := r.db.Pool.QueryRow(ctx, q, customerID, time.Now().Add(-window)).Scan(&count); err != nil {
		log.Error(ctx, "EnachMandate.CountRecentAttempts [%d]: %v", customerID, err)
		return 0, fmt.Errorf("count recent enach attempts: %w", err)
	}
	return count, nil
}
