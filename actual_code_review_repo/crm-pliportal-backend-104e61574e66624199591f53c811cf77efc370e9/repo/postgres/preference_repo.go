package postgres

import (
	"context"
	"customer-service/core/dto"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// NOTE: The `customer_preference` table has been removed from the schema.
// All queries against it are commented out below and the methods are stubbed to
// no-op / empty results so the rest of the service keeps compiling and running.

type PreferenceRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewPreferenceRepository(db *dblib.DB, cfg *config.Config) *PreferenceRepository {
	return &PreferenceRepository{db: db, cfg: cfg}
}
func (r *PreferenceRepository) Upsert(
	ctx context.Context,
	customerID string,
	preferences []dto.PreferenceInput,
) error {
	// customer_preference table removed — stubbed to no-op.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		// Ensure customer exists
		var exists bool
		err := r.db.Pool.QueryRow(
			cCtx,
			`SELECT EXISTS(SELECT 1 FROM customer_master WHERE customer_id=$1)`,
			customerID,
		).Scan(&exists)

		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("CUSTOMER_NOT_FOUND")
		}

		batch := &pgx.Batch{}

		for _, pref := range preferences {
			sql := `
	            INSERT INTO customer_preference (customer_id, preference_key, preference_value)
	            VALUES ($1,$2,$3)
	            ON CONFLICT (customer_id, preference_key)
	            DO UPDATE SET
	                preference_value = EXCLUDED.preference_value,
	                updated_at = NOW()
	        `
			batch.Queue(sql, customerID, pref.Key, pref.Value)
		}

		results := r.db.Pool.SendBatch(cCtx, batch)
		return results.Close()
	*/
	return nil
}

func (r *PreferenceRepository) Get(
	ctx context.Context,
	customerID string,
) (map[string]string, error) {
	// customer_preference table removed — stubbed to return no preferences.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		q := dblib.Psql.Select("preference_key", "preference_value").
			From("customer_preference").
			Where(sq.Eq{"customer_id": customerID})

		type pref struct {
			Key   string `db:"preference_key"`
			Value string `db:"preference_value"`
		}

		prefs, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[pref])
		if err != nil {
			return nil, err
		}

		if len(prefs) == 0 {
			return nil, fmt.Errorf("PREFERENCE_NOT_FOUND")
		}

		result := make(map[string]string)
		for _, p := range prefs {
			result[p.Key] = p.Value
		}

		return result, nil
	*/
	return map[string]string{}, nil
}
