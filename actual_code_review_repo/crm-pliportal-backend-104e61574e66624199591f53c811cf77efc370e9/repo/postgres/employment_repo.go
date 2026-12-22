package postgres

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type EmploymentRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewEmploymentRepository(db *dblib.DB, cfg *config.Config) *EmploymentRepository {
	return &EmploymentRepository{db: db, cfg: cfg}
}
func (r *EmploymentRepository) Create(
	ctx context.Context,
	customerID int64,
	emp dto.EmploymentInput,
	changeReason string,
	actorID int64,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var dateOfEntry *time.Time
	if emp.DateOfEntry != "" {
		parsed, _ := time.Parse("2006-01-02", emp.DateOfEntry)
		dateOfEntry = &parsed
	}

	query := `
        INSERT INTO customer_core.customer_employment (
            customer_id, occupation, pao_ddo_code, organization, designation,
            date_of_entry, superior_designation, monthly_income, annual_income, qualification, change_reason, created_by
        )
        SELECT
            $1::int8, $2::customer_core.pli_customer_occupation_enum, $3, $4, $5,
            $6, $7, $8, $9, $10::customer_core.pli_customer_qualification_enum, $11::text, $12::int8
        WHERE EXISTS (
            SELECT 1 FROM customer_core.customer_master WHERE customer_id = $1::int8
        )
        RETURNING employment_id
    `

	var id int64
	err := r.db.Pool.QueryRow(
		cCtx,
		query,
		customerID,
		dblib.NullString(emp.Occupation),
		dblib.NullString(emp.PAODDOCode),
		dblib.NullString(emp.Organization),
		dblib.NullString(emp.Designation),
		dateOfEntry,
		dblib.NullString(emp.SuperiorDesignation),
		dblib.NullFloat64(emp.MonthlyIncome),
		dblib.NullFloat64(emp.AnnualIncome),
		dblib.NullString(emp.Qualification),
		dblib.NullString(changeReason),
		actorID,
	).Scan(&id)

	if err != nil {
		if err == pgx.ErrNoRows {
			return fmt.Errorf("CUSTOMER_NOT_FOUND")
		}
		return err
	}

	return nil
}

func (r *EmploymentRepository) Get(
    ctx context.Context,
    customerID int64,
) (*domain.CustomerEmployment, error) {

    cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
    defer cancel()

    q := dblib.Psql.Select(
        "employment_id",
        "customer_id",
        "occupation",
        "pao_ddo_code",
        "organization",
        "designation",
        "date_of_entry",
        "superior_designation",
        "monthly_income",
        "qualification",
        "is_active",
        "created_at",
        "updated_at",
        "change_reason",
        "approved_by",
    ).
        From("customer_core.customer_employment").
        Where(sq.Eq{"customer_id": customerID, "is_active": true})

    emp, err := dblib.SelectOne(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerEmployment])
    if err != nil {
        if err == pgx.ErrNoRows {
            return nil, fmt.Errorf("EMPLOYMENT_DATA_NOT_FOUND")
        }
        return nil, err
    }

    return &emp, nil
}

func (r *EmploymentRepository) Update(
	ctx context.Context,
	customerID int64,
	fields map[string]interface{},
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := dblib.Psql.Update("customer_core.customer_employment").
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"customer_id": customerID, "is_active": true})

	for key, val := range fields {
		// An empty string cast directly to a Postgres enum type is invalid syntax
		// (SQLSTATE 22P02) — nil must be sent instead so it binds as SQL NULL.
		if s, ok := val.(string); ok && s == "" {
			val = nil
		}
		if key == "occupation" {
			upd = upd.Set(key, sq.Expr("?::customer_core.pli_customer_occupation_enum", val))
			continue
		}
		if key == "qualification" {
			upd = upd.Set(key, sq.Expr("?::customer_core.pli_customer_qualification_enum", val))
			continue
		}
		upd = upd.Set(key, val)
	}

	upd = upd.Suffix("RETURNING customer_id")

	sql, args, err := upd.ToSql()
	if err != nil {
		return err
	}

	var id int64
	err = r.db.Pool.QueryRow(cCtx, sql, args...).Scan(&id)
	if err != nil {
		if err == pgx.ErrNoRows {
			return fmt.Errorf("CUSTOMER_NOT_FOUND")
		}
		return err
	}

	return nil
}
