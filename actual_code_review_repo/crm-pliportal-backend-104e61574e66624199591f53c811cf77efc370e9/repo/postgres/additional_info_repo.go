package postgres

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

// NOTE: The `customer_additional_info` table has been removed from the schema.
// All queries against it are commented out below and the methods are stubbed to
// no-op / empty results so the rest of the service keeps compiling and running.

type AdditionalInfoRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewAdditionalInfoRepository(db *dblib.DB, cfg *config.Config) *AdditionalInfoRepository {
	return &AdditionalInfoRepository{db: db, cfg: cfg}
}

func (r *AdditionalInfoRepository) Upsert(ctx context.Context, customerID string, info dto.AdditionalInfoInput) error {
	// customer_additional_info table removed — stubbed to no-op.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		var dateLastDelivery *time.Time
		if info.DateLastDelivery != "" {
			parsed, _ := time.Parse("2006-01-02", info.DateLastDelivery)
			dateLastDelivery = &parsed
		}

		var hufDetailsJSON, mwpaDetailsJSON json.RawMessage
		if len(info.HUFDetails) > 0 {
			hufDetailsJSON = info.HUFDetails
		}

		if len(info.MWPADetails) > 0 {
			mwpaDetailsJSON = info.MWPADetails
		}

		sql := `
	    INSERT INTO customer_core.customer_additional_info
	    (customer_id, marks_of_id_1, marks_of_id_2, num_children, date_last_delivery,
	     expected_month_of_delivery, mothers_name, parents_policy_number, age_proof_type,
	     policy_taken_under, huf_details, mwpa_details)
	    SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12
	    WHERE EXISTS (
	        SELECT 1 FROM customer_core.customer_master WHERE customer_id = $1
	    )
	    ON CONFLICT (customer_id)
	    DO UPDATE SET
	        marks_of_id_1 = EXCLUDED.marks_of_id_1,
	        marks_of_id_2 = EXCLUDED.marks_of_id_2,
	        num_children = EXCLUDED.num_children,
	        date_last_delivery = EXCLUDED.date_last_delivery,
	        expected_month_of_delivery = EXCLUDED.expected_month_of_delivery,
	        mothers_name = EXCLUDED.mothers_name,
	        parents_policy_number = EXCLUDED.parents_policy_number,
	        age_proof_type = EXCLUDED.age_proof_type,
	        policy_taken_under = EXCLUDED.policy_taken_under,
	        huf_details = EXCLUDED.huf_details,
	        mwpa_details = EXCLUDED.mwpa_details,
	        updated_at = NOW()
	    RETURNING customer_id
		`
		var returnedID string

		err := r.db.Pool.QueryRow(
			cCtx,
			sql,
			customerID,
			dblib.NullString(info.MarksOfId1),
			dblib.NullString(info.MarksOfId2),
			info.NumChildren,
			dateLastDelivery,
			dblib.NullString(info.ExpectedMonthOfDelivery),
			dblib.NullString(info.MothersName),
			dblib.NullString(info.ParentsPolicyNumber),
			dblib.NullString(info.AgeProofType),
			dblib.NullString(info.PolicyTakenUnder),
			hufDetailsJSON,
			mwpaDetailsJSON,
		).Scan(&returnedID)

		if err == pgx.ErrNoRows {
			return fmt.Errorf("CUSTOMER_NOT_FOUND")
		}
		return err
	*/
	return nil
}

func (r *AdditionalInfoRepository) Get(ctx context.Context, customerID string) (*domain.CustomerAdditionalInfo, error) {
	// customer_additional_info table removed — stubbed to return no record.
	/*
		cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
		defer cancel()

		q := dblib.Psql.Select("id", "customer_id", "marks_of_id_1", "marks_of_id_2",
			"num_children", "date_last_delivery", "expected_month_of_delivery", "mothers_name",
			"parents_policy_number", "age_proof_type", "policy_taken_under", "huf_details",
			"mwpa_details", "change_reason", "approved_by", "created_at", "updated_at").
			From("customer_additional_info").
			Where(sq.Eq{"customer_id": customerID})

		info, ok, err := dblib.SelectOneOK(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerAdditionalInfo])
		if err != nil {
			return nil, err
		}

		if !ok {
			return nil, fmt.Errorf("ADDITIONAL_INFO_NOT_FOUND")
		}

		return &info, nil
	*/
	return nil, nil
}
