package postgres

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"fmt"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type ContactRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewContactRepository(db *dblib.DB, cfg *config.Config) *ContactRepository {
	return &ContactRepository{db: db, cfg: cfg}
}
func (r *ContactRepository) Create(
	ctx context.Context,
	customerID int64,
	contacts []dto.ContactInput,
	changeReason string,
	actorID int64,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	batch := &pgx.Batch{}

	query := `
		INSERT INTO customer_core.customer_contact (
			customer_id, contact_type, contact_value, is_primary, change_reason, created_by
		)
		VALUES (
			$1::int8,
			$2,
			$3::text,
			$4::bool,
			$5::text,
			$6::int8
		)
	`

	for _, contact := range contacts {
		batch.Queue(
			query,
			customerID,
			contact.ContactType,
			contact.ContactValue,
			contact.IsPrimary,
			dblib.NullString(changeReason),
			actorID,
		)
	}

	br := r.db.Pool.SendBatch(cCtx, batch)
	defer br.Close()

	for range contacts {
		_, err := br.Exec()
		if err != nil {
			return fmt.Errorf("CONTACT_CREATE_FAILED: %w", err)
		}
	}

	return nil
}

func (r *ContactRepository) Update(
	ctx context.Context,
	customerID int64,
	contacts []dto.ContactInput,
	changeReason string,
	actorID int64,
) error {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	tx, err := r.db.Pool.Begin(cCtx)
	if err != nil {
		return fmt.Errorf("CONTACT_UPDATE_FAILED: %w", err)
	}
	defer tx.Rollback(cCtx)

	updateQuery := `
		UPDATE customer_core.customer_contact
		SET
			contact_value = $3::text,
			is_primary = $4::bool,
			isactive = true,
			deleted_at = NULL,
			change_reason = $5::text,
			updated_by = $6::int8,
			updated_at = NOW()
		WHERE customer_id = $1::int8
		  AND contact_type::text = $2::text
		RETURNING contact_id
	`

	insertQuery := `
		INSERT INTO customer_core.customer_contact (
			customer_id, contact_type, contact_value, is_primary, change_reason, updated_by, updated_at
		)
		VALUES (
			$1::int8,
			$2,
			$3::text,
			$4::bool,
			$5::text,
			$6::int8,
			NOW()
		)
		RETURNING contact_id
	`

	desiredTypes := make([]string, 0, len(contacts))

	for _, contact := range contacts {
		desiredTypes = append(desiredTypes, contact.ContactType)

		var contactID int64
		err = tx.QueryRow(
			cCtx,
			updateQuery,
			customerID,
			contact.ContactType,
			contact.ContactValue,
			contact.IsPrimary,
			dblib.NullString(changeReason),
			actorID,
		).Scan(&contactID)
		if err == nil {
			continue
		}
		if err != pgx.ErrNoRows {
			return fmt.Errorf("CONTACT_UPSERT_FAILED: %w", err)
		}

		err = tx.QueryRow(
			cCtx,
			insertQuery,
			customerID,
			contact.ContactType,
			contact.ContactValue,
			contact.IsPrimary,
			dblib.NullString(changeReason),
			actorID,
		).Scan(&contactID)
		if err != nil {
			return fmt.Errorf("CONTACT_UPSERT_FAILED: %w", err)
		}
	}

	_, err = tx.Exec(
		cCtx,
		`UPDATE customer_core.customer_contact
		 SET isactive = false,
		     deleted_at = NOW(),
		     updated_by = $3::int8,
		     updated_at = NOW()
		 WHERE customer_id = $1::int8
		   AND NOT (contact_type::text = ANY($2::text[]))`,
		customerID,
		desiredTypes,
		actorID,
	)
	if err != nil {
		return fmt.Errorf("CONTACT_DEACTIVATE_FAILED: %w", err)
	}

	if err = tx.Commit(cCtx); err != nil {
		return fmt.Errorf("CONTACT_UPDATE_FAILED: %w", err)
	}

	return nil
}
func (r *ContactRepository) Get(ctx context.Context, customerID int64, contactType string) ([]domain.CustomerContact, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	q := dblib.Psql.Select("contact_id", "customer_id", "contact_type", "contact_value",
		"is_primary", "isactive", "created_at", "updated_at", "change_reason", "approved_by").
		From("customer_core.customer_contact").
		Where(sq.Eq{"customer_id": customerID, "isactive": true})

	if contactType != "" {
		q = q.Where(sq.Eq{"contact_type": contactType})
	}

	return dblib.SelectRows(cCtx, r.db, q, pgx.RowToStructByName[domain.CustomerContact])
}

func (r *ContactRepository) CheckContactExists(ctx context.Context, contactType, contactValue string, excludeCustomerID int64) (bool, error) {
	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var exists bool
	var query string
	var err error

	if excludeCustomerID > 0 {
		query = `SELECT EXISTS(SELECT 1 FROM customer_core.customer_contact WHERE contact_type = $1 AND contact_value = $2 AND customer_id != $3 AND isactive = true)`
		err = r.db.Pool.QueryRow(cCtx, query, contactType, contactValue, excludeCustomerID).Scan(&exists)
	} else {
		query = `SELECT EXISTS(SELECT 1 FROM customer_core.customer_contact WHERE contact_type = $1 AND contact_value = $2 AND isactive = true)`
		err = r.db.Pool.QueryRow(cCtx, query, contactType, contactValue).Scan(&exists)
	}

	if err != nil {
		return false, fmt.Errorf("CHECK_CONTACT_FAILED: %w", err)
	}
	return exists, nil
}

// ---------------------------------------------------------------------------
// GetVerificationContacts returns the customer's active primary mobile
// and primary email in a single database query.
//
// Used by:
//   - Mobile Change (2FA)
//   - Email Change (2FA)
//   - Future sensitive operations
//
// ---------------------------------------------------------------------------
func (r *ContactRepository) GetVerificationContacts(
	ctx context.Context,
	customerID int64,
) (*domain.VerificationContacts, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	query := `
		SELECT
			contact_type,
			contact_value
		FROM customer_core.customer_contact
		WHERE
			customer_id = $1
			AND isactive = true
			AND contact_type IN ('MOBILE', 'EMAIL')
	`

	rows, err := r.db.Pool.Query(cCtx, query, customerID)
	if err != nil {
		return nil, fmt.Errorf("GET_VERIFICATION_CONTACTS_FAILED: %w", err)
	}
	defer rows.Close()

	result := &domain.VerificationContacts{}

	for rows.Next() {
		var contactType string
		var contactValue string

		if err := rows.Scan(&contactType, &contactValue); err != nil {
			return nil, fmt.Errorf("GET_VERIFICATION_CONTACTS_FAILED: %w", err)
		}

		switch contactType {
		case "MOBILE":
			value := contactValue
			result.PrimaryMobile = &value

		case "EMAIL":
			value := contactValue
			result.PrimaryEmail = &value
		}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("GET_VERIFICATION_CONTACTS_FAILED: %w", err)
	}

	return result, nil
}

// ---------------------------------------------------------------------------
// HasPrimaryContact checks whether the customer has an active primary contact
// of the specified type.
//
// contactType:
//
//	MOBILE
//	EMAIL
//
// ---------------------------------------------------------------------------
func (r *ContactRepository) HasPrimaryContact(
	ctx context.Context,
	customerID int64,
	contactType string,
) (bool, error) {

	cCtx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	query := `
		SELECT EXISTS (
			SELECT 1
			FROM customer_core.customer_contact
			WHERE
				customer_id = $1
				AND contact_type = $2
				AND isactive = true
				AND is_primary = true
		)
	`

	var exists bool

	err := r.db.Pool.QueryRow(
		cCtx,
		query,
		customerID,
		contactType,
	).Scan(&exists)

	if err != nil {
		return false, fmt.Errorf("CHECK_PRIMARY_CONTACT_FAILED: %w", err)
	}

	return exists, nil
}
