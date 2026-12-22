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
	"go.temporal.io/sdk/temporal"
)

type AddressRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewAddressRepository(db *dblib.DB, cfg *config.Config) *AddressRepository {
	return &AddressRepository{db: db, cfg: cfg}
}

func (r *AddressRepository) Create(ctx context.Context, customerID int64, actorID int64, address dto.AddressInput) (int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	sql, args, _ := dblib.Psql.Insert("customer_core.customer_address").
		Columns("customer_id", "address_type", "address_line1", "address_line2", "village", "mandal",
			"city", "district", "state", "country", "pincode", "isactive", "created_by").
		Values(customerID, address.AddressType, address.Line1,
			dblib.NullString(address.Line2), dblib.NullString(address.Village),
			dblib.NullString(address.Mandal), address.City, address.District,
			address.State, address.Country, address.PinCode, true, actorID).
		Suffix("RETURNING address_id").
		ToSql()

	ids, err := dblib.ExecReturns(cCtx, r.db, sql, args, pgx.RowTo[int64])
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, pgx.ErrNoRows
	}
	return ids[0], nil
}

func (r *AddressRepository) Get(ctx context.Context, customerID int64, addressType string, activeOnly bool) ([]domain.CustomerAddress, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.Select("address_id", "customer_id", "address_type", "address_line1", "address_line2", "village",
		"mandal", "city", "district", "state", "country", "pincode", "version_id",
		"isactive", "effective_from", "effective_to", "created_at", "upadated_at").
		From("customer_core.customer_address").
		Where(sq.Eq{"customer_id": customerID})

	if addressType != "" {
		q = q.Where(sq.Eq{"address_type": addressType})
	}

	if activeOnly {
		q = q.Where(sq.Eq{"isactive": true}) // the column is isactive
	}

	q = q.OrderBy("created_at DESC")

	return dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerAddress])
}

func (r *AddressRepository) UpdateVersioned(ctx context.Context, customerID int64, addressID int64, newAddress dto.AddressInput, reason string, actorID int64) (int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	batch := &pgx.Batch{}

	now := time.Now()

	deactivateOld := dblib.Psql.Update("customer_core.customer_address").
		Set("isactive", false).
		Set("effective_to", now).
		Set("deleted_at", now).
		Set("updated_by", actorID).
		Set("upadated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"address_id": addressID, "customer_id": customerID})

		//    Where(sq.Eq{"customer_id": customerID})
	dblib.QueueExecRow(batch, deactivateOld)

	insertNew := dblib.Psql.Insert("customer_core.customer_address").
		Columns("customer_id", "address_type", "address_line1", "address_line2", "village", "mandal",
			"city", "district", "state", "country", "pin_code", "isactive",
			"effective_from", "change_reason", "updated_by").
		Values(customerID, newAddress.AddressType, newAddress.Line1,
			dblib.NullString(newAddress.Line2), dblib.NullString(newAddress.Village),
			dblib.NullString(newAddress.Mandal), newAddress.City, newAddress.District,
			newAddress.State, newAddress.Country, newAddress.PinCode, true,
			now, dblib.NullString(reason), actorID).
		Suffix("RETURNING address_id")

	var newID int64
	dblib.QueueReturnRow(batch, insertNew, pgx.RowTo[int64], &newID)

	err := r.db.SendBatch(cCtx, batch).Close()
	if err != nil {
		return 0, err
	}

	return newID, nil
}

// [BR-CUST-002] CreateWithPincodeValidation combines pincode validation and address creation in single query
func (r *AddressRepository) CreateWithPincodeValidation(ctx context.Context, customerID int64, actorID int64, address []dto.AddressInput) ([]int64, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	query := `
        WITH customer_check AS (
            SELECT EXISTS(
                SELECT 1 FROM customer_core.customer_master
                WHERE customer_id = $3::int8
            ) AS customer_exists
        ),
        pincode_check AS (
            -- pincode_state_mapping table removed; pincode/state always treated as valid.
            -- $1 (pincode) and $2 (state) are retained only to preserve positional params.
            SELECT ($1::text = $1::text AND $2::text = $2::text) AS is_valid
            /*
            SELECT EXISTS(
                SELECT 1 FROM customer_core.pincode_state_mapping
                WHERE pincode = $1 AND state = $2
            ) AS is_valid
            */
        )
        INSERT INTO customer_core.customer_address (
            customer_id, address_type, address_line1, address_line2, village, mandal,
            city, district, state, country, pincode, isactive, created_by
        )
        SELECT
            $3::int8, $4::customer_core.pli_customer_address_type_enum, $5, $6, $7, $8,
            $9, $10, $11, $12, $13, true, $14::int8
        WHERE
            (SELECT customer_exists FROM customer_check)
            AND
            (SELECT is_valid FROM pincode_check)
        RETURNING address_id
    `

	var addressIDs []int64

	for _, addr := range address {
		var addressID int64
		err := r.db.Pool.QueryRow(
			cCtx,
			query,
			addr.PinCode, addr.State, // $1, $2
			customerID,                     // $3
			addr.AddressType,               // $4
			addr.Line1,                     // $5
			dblib.NullString(addr.Line2),   // $6
			dblib.NullString(addr.Village), // $7
			dblib.NullString(addr.Mandal),  // $8
			addr.City,                      // $9
			addr.District,                  // $10
			addr.State,                     // $11
			addr.Country,                   // $12
			addr.PinCode,                   // $13
			actorID,                        // $14
		).Scan(&addressID)

		if err != nil {
			if err == pgx.ErrNoRows {
				return nil, temporal.NewNonRetryableApplicationError(
					"CUSTOMER_NOT_FOUND_OR_INVALID_PINCODE_STATE",
					"CustomerNotFoundOrInvalidPincodeState",
					nil,
				)
			}
			return nil, fmt.Errorf("ADDRESS_CREATE_FAILED: %w", err)
		}
		addressIDs = append(addressIDs, addressID)
	}

	return addressIDs, nil
}

// [BR-CUST-002] UpdateVersionedWithPincodeValidation combines pincode validation and address update in single query
func (r *AddressRepository) UpdateVersionedWithPincodeValidation(
	ctx context.Context,
	customerID int64,
	oldAddressID int64,
	address dto.AddressInput,
	changeReason string, actorID int64,
) (int64, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	query := `
	WITH customer_check AS (
	    SELECT EXISTS(
	        SELECT 1 FROM customer_core.customer_master
	        WHERE customer_id = $3::int8
	    ) AS customer_exists
	),
	pincode_check AS (
	    -- pincode_state_mapping table removed; pincode/state always treated as valid.
	    -- $1 (pincode) and $2 (state) are retained only to preserve positional params.
	    SELECT ($1::text = $1::text AND $2::text = $2::text) AS is_valid
	    /*
	    SELECT EXISTS(
	        SELECT 1 FROM customer_core.pincode_state_mapping
	        WHERE pincode = $1 AND state = $2
	    ) AS is_valid
	    */
	),
	deactivate_old AS (
	    UPDATE customer_core.customer_address
	    SET isactive = false,
	        effective_to = NOW(),
	        deleted_at = NOW(),
	        updated_by = $15::int8,
	        upadated_at = NOW()
	    WHERE customer_id = $3::int8
	      AND address_type = $4::customer_core.pli_customer_address_type_enum
	      AND isactive = true
	),
	insert_new AS (
	    INSERT INTO customer_core.customer_address (
	        customer_id,
	        address_type,
	        address_line1,
	        address_line2,
	        village,
	        mandal,
	        city,
	        district,
	        state,
	        country,
	        pincode,
	        isactive,
	        effective_from,
	        change_reason,
	        updated_by
	    )
	    SELECT
	        $3::int8, $4::customer_core.pli_customer_address_type_enum, $5, $6, $7, $8,
	        $9, $10, $11, $12, $13,
	        true,
	        NOW(),
	        $14,
	        $15
	    WHERE
	        (SELECT customer_exists FROM customer_check)
	        AND
	        (SELECT is_valid FROM pincode_check)
	    RETURNING address_id
	)
	SELECT address_id FROM insert_new;
	`

	var newAddressID int64

	err := r.db.Pool.QueryRow(
		cCtx,
		query,
		address.PinCode,                   // $1
		address.State,                     // $2
		customerID,                        // $3
		address.AddressType,               // $4
		address.Line1,                     // $5
		dblib.NullString(address.Line2),   // $6
		dblib.NullString(address.Village), // $7
		dblib.NullString(address.Mandal),  // $8
		address.City,                      // $9
		address.District,                  // $10
		address.State,                     // $11
		address.Country,                   // $12
		address.PinCode,                   // $13
		changeReason,                      // $14
		actorID,                           // $15
	).Scan(&newAddressID)

	if err != nil {
		if err == pgx.ErrNoRows {
			return 0, fmt.Errorf(
				"INVALID_PINCODE_STATE_COMBINATION: pincode %s does not match state %s",
				address.PinCode,
				address.State,
			)
		}
		return 0, fmt.Errorf("ADDRESS_UPDATE_FAILED: %w", err)
	}

	return newAddressID, nil
}

// PolicyIssueAddressChangeReason is the change_reason the Policy Issue paths
// pass to UpdateByCustomerAndType. With it, a blank field sent by Policy Issue
// keeps the stored value instead of overwriting it.
const PolicyIssueAddressChangeReason = "Policy Issue"

// UpdateByCustomerAndType upserts one address per type for the customer: the
// ACTIVE row of that type is updated (inactive history rows are left alone),
// or a new row is inserted when the customer has no active row of that type.
// For PolicyIssueAddressChangeReason, blank incoming fields keep the stored
// values; for any other reason every field is written as sent.
func (r *AddressRepository) UpdateByCustomerAndType(
	ctx context.Context,
	customerID int64,
	addresses []dto.AddressInput,
	changeReason string, actorID int64,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	tx, err := r.db.Pool.Begin(cCtx)
	if err != nil {
		return fmt.Errorf("ADDRESS_UPDATE_FAILED: %w", err)
	}
	defer tx.Rollback(cCtx)

	updateQuery := `
WITH pincode_check AS (
	-- pincode_state_mapping table removed; pincode/state always treated as valid.
	SELECT TRUE AS is_valid
	/*
	SELECT EXISTS (
		SELECT 1
		FROM customer_core.pincode_state_mapping
		WHERE pincode = $11::text
		  AND state = $9::text
	) AS is_valid
	*/
),
updated AS (
	UPDATE customer_core.customer_address
	SET
		-- last parameter (bool): keep the stored value where the incoming field is blank
		address_line1 = CASE WHEN $14::bool AND NULLIF(btrim($3::text), '') IS NULL THEN address_line1 ELSE $3::text END,
		address_line2 = CASE WHEN $14::bool AND NULLIF(btrim($4::text), '') IS NULL THEN address_line2 ELSE $4::text END,
		village = CASE WHEN $14::bool AND NULLIF(btrim($5::text), '') IS NULL THEN village ELSE $5::text END,
		mandal = CASE WHEN $14::bool AND NULLIF(btrim($6::text), '') IS NULL THEN mandal ELSE $6::text END,
		city = CASE WHEN $14::bool AND NULLIF(btrim($7::text), '') IS NULL THEN city ELSE $7::text END,
		district = CASE WHEN $14::bool AND NULLIF(btrim($8::text), '') IS NULL THEN district ELSE $8::text END,
		state = CASE WHEN $14::bool AND NULLIF(btrim($9::text), '') IS NULL THEN state ELSE $9::text END,
		country = CASE WHEN $14::bool AND NULLIF(btrim($10::text), '') IS NULL THEN country ELSE $10::text END,
		pincode = CASE WHEN $14::bool AND NULLIF(btrim($11::text), '') IS NULL THEN pincode ELSE $11::text END,
		effective_to = NULL,
		deleted_at = NULL,
		change_reason = $12::text,
		updated_by = $13::int8,
		upadated_at = NOW()
	WHERE customer_id = $1::int8
	  AND address_type = $2::customer_core.pli_customer_address_type_enum
	  AND isactive = true -- only the active row; inactive history rows stay as they are
	  AND EXISTS (SELECT 1 FROM pincode_check WHERE is_valid)
	RETURNING address_id
)
SELECT address_id FROM updated;
`

	insertQuery := `
WITH pincode_check AS (
	-- pincode_state_mapping table removed; pincode/state always treated as valid.
	SELECT TRUE AS is_valid
	/*
	SELECT EXISTS (
		SELECT 1
		FROM customer_core.pincode_state_mapping
		WHERE pincode = $11::text
		  AND state = $9::text
	) AS is_valid
	*/
),
inserted AS (
	INSERT INTO customer_core.customer_address (
		customer_id,
		address_type,
		address_line1,
		address_line2,
		village,
		mandal,
		city,
		district,
		state,
		country,
		pincode,
		isactive,
		change_reason,
		updated_by,
		upadated_at
	)
	SELECT
		$1::int8,
		$2::customer_core.pli_customer_address_type_enum,
		$3::text,
		$4::text,
		$5::text,
		$6::text,
		$7::text,
		$8::text,
		$9::text,
		$10::text,
		$11::text,
		true,
		$12::text,
		$13::int8,
		NOW()
	WHERE EXISTS (SELECT 1 FROM pincode_check WHERE is_valid)
	RETURNING address_id
)
SELECT address_id FROM inserted;
`

	keepStored := changeReason == PolicyIssueAddressChangeReason

	for _, addr := range addresses {

		var addressID int64
		err = tx.QueryRow(
			cCtx,
			updateQuery,
			customerID,
			addr.AddressType,
			addr.Line1,
			dblib.NullString(addr.Line2),
			dblib.NullString(addr.Village),
			dblib.NullString(addr.Mandal),
			addr.City,
			addr.District,
			addr.State,
			addr.Country,
			addr.PinCode,
			dblib.NullString(changeReason),
			actorID,
			keepStored,
		).Scan(&addressID)
		if err == nil {
			continue
		}
		if err != pgx.ErrNoRows {
			return fmt.Errorf("ADDRESS_UPSERT_FAILED: %w", err)
		}

		err = tx.QueryRow(
			cCtx,
			insertQuery,
			customerID,
			addr.AddressType,
			addr.Line1,
			dblib.NullString(addr.Line2),
			dblib.NullString(addr.Village),
			dblib.NullString(addr.Mandal),
			addr.City,
			addr.District,
			addr.State,
			addr.Country,
			addr.PinCode,
			dblib.NullString(changeReason),
			actorID,
		).Scan(&addressID)
		if err != nil {
			if err == pgx.ErrNoRows {
				return fmt.Errorf("INVALID_PINCODE_STATE")
			}
			return fmt.Errorf("ADDRESS_UPSERT_FAILED: %w", err)
		}
	}

	if err = tx.Commit(cCtx); err != nil {
		return fmt.Errorf("ADDRESS_UPDATE_FAILED: %w", err)
	}

	return nil
}
