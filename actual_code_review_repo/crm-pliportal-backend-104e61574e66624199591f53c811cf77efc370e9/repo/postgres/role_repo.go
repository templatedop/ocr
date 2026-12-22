package postgres

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// NOTE: The `customer_role` table has been removed from the schema.
// All queries against it are commented out below and the methods are stubbed to
// no-op / empty results so the rest of the service keeps compiling and running.

type RoleRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewRoleRepository(db *dblib.DB, cfg *config.Config) *RoleRepository {
	return &RoleRepository{db: db, cfg: cfg}
}

func (r *RoleRepository) Add(ctx context.Context, customerID string, role dto.RoleInput) (int64, error) {
	// customer_role table removed — stubbed to no-op.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		var effectiveFrom *time.Time
		if role.EffectiveFrom != "" {
			parsed, _ := time.Parse("2006-01-02", role.EffectiveFrom)
			effectiveFrom = &parsed
		}

		query := `
	        INSERT INTO customer_core.customer_role (
	            customer_id, role_type, policy_id, effective_from,
	            relationship, share_percentage
	        )
	        SELECT
	            $1,$2,$3,$4,$5,$6
	        WHERE EXISTS (
	            SELECT 1 FROM customer_core.customer_master WHERE customer_id = $1
	        )
	        RETURNING id
	    `

		var id int64
		err := r.db.Pool.QueryRow(
			cCtx,
			query,
			customerID,
			role.RoleType,
			dblib.NullString(role.PolicyID),
			effectiveFrom,
			dblib.NullString(role.Relationship),
			dblib.NullFloat64(role.SharePercentage),
		).Scan(&id)

		if err == pgx.ErrNoRows {
			return 0, fmt.Errorf("CUSTOMER_NOT_FOUND")
		}
		return id, err
	*/
	return 0, nil
}

func (r *RoleRepository) Get(ctx context.Context, customerID string, activeOnly bool, roleTypeFilter string) ([]domain.CustomerRole, error) {
	// customer_role table removed — stubbed to return no roles.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		q := dblib.Psql.Select("id", "customer_id", "role_type", "policy_id", "effective_from",
			"effective_to", "is_active", "relationship", "share_percentage", "created_at", "updated_at", "change_reason", "approved_by").
			From("customer_role").
			Where(sq.Eq{"customer_id": customerID})

		if activeOnly {
			q = q.Where(sq.Eq{"is_active": true})
		}

		if roleTypeFilter != "" {
			q = q.Where(sq.Eq{"role_type": roleTypeFilter})
		}

		q = q.OrderBy("created_at DESC")

		roles, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerRole])
		if err != nil {
			return nil, err
		}
		if len(roles) == 0 {
			return nil, fmt.Errorf("ROLE_NOT_FOUND")
		}
		return roles, nil
	*/
	return []domain.CustomerRole{}, nil
}

func (r *RoleRepository) Deactivate(ctx context.Context, roleID int64, reason string) error {
	// customer_role table removed — stubbed to no-op.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		upd := dblib.Psql.Update("customer_role").
			Set("is_active", false).
			Set("effective_to", sq.Expr("NOW()")).
			Set("updated_at", sq.Expr("NOW()")).
			Where(sq.Eq{"id": roleID})
		upd = upd.Suffix("RETURNING id")
		_, err := dblib.Update(cCtx, r.db, upd)

		var id int64
		sql, args, _ := upd.ToSql()

		err = r.db.Pool.QueryRow(cCtx, sql, args...).Scan(&id)
		if err == pgx.ErrNoRows {
			return fmt.Errorf("ROLE_NOT_FOUND")
		}
		return err
	*/
	return nil
}
