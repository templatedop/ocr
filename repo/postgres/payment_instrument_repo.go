package postgres

import (
	"context"
	"customer-service/core/domain"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// NOTE: The `customer_payment_instrument` table has been removed from the schema.
// All queries against it are commented out below and the methods are stubbed to
// no-op / empty results so the rest of the service keeps compiling and running.

type PaymentInstrumentRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewPaymentInstrumentRepository(db *dblib.DB, cfg *config.Config) *PaymentInstrumentRepository {
	return &PaymentInstrumentRepository{db: db, cfg: cfg}
}
func (r *PaymentInstrumentRepository) Create(
	ctx context.Context,
	customerID string,
	bankAccountID int64,
	instrumentType, mandateRef, frequency string,
	maxAmount float64,
	startDate, endDate string,
) error {
	// customer_payment_instrument table removed — stubbed to no-op.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		query := `
	        WITH checks AS (
	            SELECT
	                EXISTS (SELECT 1 FROM customer_master WHERE customer_id = $1) AS customer_exists,
	                EXISTS (SELECT 1 FROM customer_bank_account WHERE id = $2) AS bank_exists
	        )
	        INSERT INTO customer_payment_instrument (
	            customer_id, bank_account_id, instrument_type,
	            mandate_reference, max_amount, frequency, start_date, end_date
	        )
	        SELECT
	            $1,$2,$3,$4,$5,$6,$7,$8
	        FROM checks
	        WHERE customer_exists AND bank_exists
	        RETURNING payment_id
	    `

		var id int64
		err := r.db.Pool.QueryRow(
			cCtx,
			query,
			customerID,
			bankAccountID,
			instrumentType,
			dblib.NullString(mandateRef),
			dblib.NullFloat64(maxAmount),
			dblib.NullString(frequency),
			startDate,
			endDate,
		).Scan(&id)

		if err == pgx.ErrNoRows {
			// Determine exact failure
			var customerExists, bankExists bool
			_ = r.db.Pool.QueryRow(cCtx,
				`SELECT
	                EXISTS (SELECT 1 FROM customer_master WHERE customer_id=$1),
	                EXISTS (SELECT 1 FROM customer_bank_account WHERE bank_id=$2)`,
				customerID, bankAccountID,
			).Scan(&customerExists, &bankExists)

			if !customerExists {
				return fmt.Errorf("CUSTOMER_NOT_FOUND")
			}
			if !bankExists {
				return fmt.Errorf("BANK_ACCOUNT_NOT_FOUND")
			}
			return fmt.Errorf("PAYMENT_INSTRUMENT_CREATE_FAILED")
		}

		return err
	*/
	return nil
}

func (r *PaymentInstrumentRepository) Get(ctx context.Context, customerID string) ([]domain.CustomerPaymentInstrument, error) {
	// customer_payment_instrument table removed — stubbed to return no records.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		q := dblib.Psql.Select("payment_id", "customer_id", "bank_account_id", "instrument_type",
			"mandate_reference", "max_amount", "frequency", "start_date", "end_date", "change_reason ",
			"status", "created_at", "updated_at","approved_by").
			From("customer_payment_instrument").
			Where(sq.Eq{"customer_id": customerID})

		rows, err := dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerPaymentInstrument])
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("PAYMENT_INSTRUMENT_NOT_FOUND")
		}
		return rows, nil
	*/
	return []domain.CustomerPaymentInstrument{}, nil
}

func (r *PaymentInstrumentRepository) Update(ctx context.Context, instrumentID int64, status string) error {
	// customer_payment_instrument table removed — stubbed to no-op.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		upd := dblib.Psql.Update("customer_payment_instrument").
			Set("status", status).
			Set("updated_at", sq.Expr("NOW()")).
			Where(sq.Eq{"payment_id": instrumentID})

		upd = upd.Suffix("RETURNING payment_id")

		var id int64
		sql, args, _ := upd.ToSql()

		err := r.db.Pool.QueryRow(cCtx, sql, args...).Scan(&id)
		if err == pgx.ErrNoRows {
			return fmt.Errorf("PAYMENT_INSTRUMENT_NOT_FOUND")
		}
		return err
	*/
	return nil
}
