package postgres

import (
	"context"
	"fmt"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type LookupRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewLookupRepository(db *dblib.DB, cfg *config.Config) *LookupRepository {
	return &LookupRepository{db: db, cfg: cfg}
}

func (r *LookupRepository) ClaimNextCustomerNumber(ctx context.Context, productType string) (string, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var prefix string
	var sequenceName string

	if productType == "PLI" {
		prefix = "1"
		sequenceName = "customer_number_pli_seq"
	} else if productType == "RPLI" {
		prefix = "5"
		sequenceName = "customer_number_rpli_seq"
	} else {
		return "", fmt.Errorf("INVALID_PRODUCT_TYPE: %s", productType)
	}

	sql := `UPDATE customer_id_sequence SET current_value = current_value + 1 
			WHERE sequence_name = $1 RETURNING current_value`

	var nextValue int64
	err := r.db.Pool.QueryRow(cCtx, sql, sequenceName).Scan(&nextValue)
	if err != nil {
		return "", err
	}

	customerNumber := fmt.Sprintf("%s-%08d", prefix, nextValue)
	return customerNumber, nil
}

func (r *LookupRepository) ValidatePincode(ctx context.Context, pincode, state string) (bool, error) {
	// pincode_state_mapping table removed — pincode/state cross-validation is
	// bypassed and always treated as valid.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		q := dblib.Psql.Select("COUNT(*)").
			From("customer_core.pincode_state_mapping").
			Where(sq.Eq{"pincode": pincode, "state": state})

		var count int
		sql, args, err := q.ToSql()
		if err != nil {
			return false, err
		}

		err = r.db.Pool.QueryRow(cCtx, sql, args...).Scan(&count)
		if err != nil {
			return false, err
		}

		return count > 0, nil
	*/
	return true, nil
}
