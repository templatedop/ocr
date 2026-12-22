// Package postgres — direct customer details update
// (PUT /v1/customer/:customer_id/details).
//
// One transaction: lock the customer_master row, then
//
//	customer_master   first/middle/last name, date_of_birth, gender; and
//	                  updated_by / updated_at on every update, whichever
//	                  fields changed (no history table is written)
//	customer_identity aadhaar_* and pan_* (same storage as CreateCustomer /
//	                  UpdateCustomer and the PAN change apply step:
//	                  *_encrypted = encryptAccountNumber(v), *_masked,
//	                  aadhaar_hash = NormalizeAndHash, pan_hash = utils.HashValue)
//	customer_contact  MOBILE / EMAIL: the active row is updated, or a new one
//	                  inserted when there is none (same as UpdateCustomerContact)
//
// Duplicate Aadhaar / PAN: before anything is written, an Aadhaar or PAN being
// saved is looked up on every other (non-MERGED) customer, matching the way the
// dedup engine does (hash, raw value in the hash column, or raw value in
// *_encrypted when the hash is NULL). On a match nothing from the request is
// written and the fields are returned so the handler can refuse the request:
//
//   - the value sent is a different number from the one this customer has:
//     this customer's own Aadhaar / PAN is cleared (committed) — ClearedFields;
//   - the value sent is the one this customer already has (an existing shared
//     value, to be resolved by CID merge): it is left as it is — SharedFields.
//
// Which fields may be sent is decided by the handler; a nil field here is left
// as stored.
package postgres

import (
	"context"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"

	"customer-service/utils"
)

// CustomerDetailsUpdate is one direct update of a customer's details. Values
// are already validated and normalised by the handler.
type CustomerDetailsUpdate struct {
	CustomerID int64
	// FirstName set replaces the whole name: MiddleName / LastName nil clear
	// those parts (same rule as UpdateCustomerName).
	FirstName   *string
	MiddleName  *string
	LastName    *string
	DateOfBirth *time.Time
	Gender      *string // MALE, FEMALE or OTHER
	Aadhaar     *string // 12 digits
	PAN         *string // upper case, AAAAA9999A
	Mobile      *string
	Email       *string
	UpdatedBy   int64
}

// GetCustomerEKYC returns the customer's stored eKYC flag (false when the
// customer has no identity row). It returns pgx.ErrNoRows when the customer
// does not exist.
func (r *CustomerRepository) GetCustomerEKYC(ctx context.Context, customerID int64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	var ekyc bool
	err := r.db.Pool.QueryRow(ctx, `
		SELECT COALESCE(ci.ekyc, false)
		FROM customer_core.customer_master cm
		LEFT JOIN customer_core.customer_identity ci ON ci.customer_id = cm.customer_id
		WHERE cm.customer_id = $1::int8
		LIMIT 1`, customerID).Scan(&ekyc)
	return ekyc, err
}

// CustomerDetailsUpsertResult reports what UpsertCustomerDetails did.
type CustomerDetailsUpsertResult struct {
	// ClearedFields ("aadhaar", "pan") were sent with a value that belongs to
	// another customer; this customer's own value was cleared.
	ClearedFields []string
	// SharedFields were sent with the value this customer already has, which
	// another customer also has; left unchanged.
	SharedFields []string
	// DuplicateCustomerIDs are the other customers holding the value(s).
	DuplicateCustomerIDs []int64
}

// Refused reports whether a duplicate stopped the update (nothing from the
// request was written).
func (r *CustomerDetailsUpsertResult) Refused() bool {
	return len(r.ClearedFields) > 0 || len(r.SharedFields) > 0
}

// UpsertCustomerDetails writes the given fields in one transaction. It returns
// pgx.ErrNoRows (wrapped) when the customer does not exist. A duplicate Aadhaar
// or PAN is not an error here: see CustomerDetailsUpsertResult.
func (r *CustomerRepository) UpsertCustomerDetails(ctx context.Context, in CustomerDetailsUpdate) (*CustomerDetailsUpsertResult, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	res := &CustomerDetailsUpsertResult{}
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		// Lock the customer so concurrent updates apply one after the other;
		// this is also the existence check.
		var id int64
		var err error
		if err = tx.QueryRow(ctx, `
			SELECT customer_id FROM customer_core.customer_master
			WHERE customer_id = $1::int8
			FOR UPDATE`, in.CustomerID).Scan(&id); err != nil {
			return fmt.Errorf("lock customer %d: %w", in.CustomerID, err)
		}

		res.ClearedFields, res.SharedFields, res.DuplicateCustomerIDs, err = duplicateIdentityFields(ctx, tx, in)
		if err != nil {
			return err
		}
		if res.Refused() {
			if len(res.ClearedFields) == 0 {
				return nil // shared values only: nothing changes
			}
			if err := clearIdentityFields(ctx, tx, in.CustomerID, res.ClearedFields); err != nil {
				return err
			}
			// Stamp who/when on the customer; no other field is written.
			return updateMasterDetails(ctx, tx, CustomerDetailsUpdate{CustomerID: in.CustomerID, UpdatedBy: in.UpdatedBy})
		}

		if err := updateMasterDetails(ctx, tx, in); err != nil {
			return err
		}
		if err := updateIdentityDetails(ctx, tx, in); err != nil {
			return err
		}
		if in.Mobile != nil {
			if err := upsertActiveContact(ctx, tx, in.CustomerID, "MOBILE", *in.Mobile, in.UpdatedBy); err != nil {
				return err
			}
		}
		if in.Email != nil {
			if err := upsertActiveContact(ctx, tx, in.CustomerID, "EMAIL", *in.Email, in.UpdatedBy); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// duplicateIdentityFields returns the fields ("aadhaar", "pan") whose value
// being saved already belongs to another customer that is not MERGED: cleared
// when this customer holds a different value, shared when this customer
// already holds the same one.
func duplicateIdentityFields(ctx context.Context, tx pgx.Tx, in CustomerDetailsUpdate) (cleared, shared []string, others []int64, err error) {
	seen := make(map[int64]bool)
	check := []struct {
		field, prefix string
		value         *string
		hash          func(string) string
	}{
		{"aadhaar", "aadhaar", in.Aadhaar, NormalizeAndHash},
		{"pan", "pan", in.PAN, utils.HashValue},
	}
	for _, c := range check {
		if c.value == nil {
			continue
		}
		otherIDs, bySelf, err := identityValueHolders(ctx, tx, c.prefix, *c.value, c.hash(*c.value), in.CustomerID)
		if err != nil {
			return nil, nil, nil, err
		}
		if len(otherIDs) == 0 {
			continue
		}
		if bySelf {
			shared = append(shared, c.field)
		} else {
			cleared = append(cleared, c.field)
		}
		for _, id := range otherIDs {
			if !seen[id] {
				seen[id] = true
				others = append(others, id)
			}
		}
	}
	return cleared, shared, others, nil
}

// rowQuerier is what identityValueHolders needs: a pgx.Tx or the pool.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PANHolders returns the other non-MERGED customers holding pan (already
// upper-cased and trimmed), and whether customerID holds it too. Customer
// creation uses it before an existing customer's PAN is written, since that
// path skips the de-duplication workflow.
func (r *CustomerRepository) PANHolders(ctx context.Context, pan string, customerID int64) (otherIDs []int64, bySelf bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()
	return identityValueHolders(ctx, r.db.Pool, "pan", pan, utils.HashValue(pan), customerID)
}

// identityValueHolders returns the other non-MERGED customers holding value in
// the <prefix>_hash / <prefix>_encrypted columns, and whether this customer
// holds it too (bySelf). prefix is a constant ("aadhaar" or "pan"), never
// caller input. The three branches are the index-served forms used by the dedup
// engine (migrations 055, 062, 065).
func identityValueHolders(ctx context.Context, tx rowQuerier, prefix, value, hash string, customerID int64) (otherIDs []int64, bySelf bool, err error) {
	q := fmt.Sprintf(`
		WITH m AS (
			SELECT ci.customer_id FROM customer_core.customer_identity ci
			WHERE ci.%[1]s_hash = $1
			UNION
			SELECT ci.customer_id FROM customer_core.customer_identity ci
			WHERE ci.%[1]s_hash = $2
			UNION
			SELECT ci.customer_id FROM customer_core.customer_identity ci
			WHERE ci.%[1]s_hash IS NULL AND ci.%[1]s_encrypted = convert_to($2::text, 'UTF8')
		)
		SELECT
			ARRAY(
				SELECT m.customer_id FROM m
				JOIN customer_core.customer_master cm ON cm.customer_id = m.customer_id
				WHERE m.customer_id <> $3::int8
				  AND cm.customer_status::text <> 'MERGED'
				ORDER BY m.customer_id
				LIMIT 20
			),
			EXISTS (SELECT 1 FROM m WHERE m.customer_id = $3::int8)`, prefix)
	if err := tx.QueryRow(ctx, q, hash, value, customerID).Scan(&otherIDs, &bySelf); err != nil {
		return nil, false, fmt.Errorf("duplicate %s check for customer %d: %w", prefix, customerID, err)
	}
	return otherIDs, bySelf, nil
}

// clearIdentityFields blanks this customer's stored Aadhaar and/or PAN.
func clearIdentityFields(ctx context.Context, tx pgx.Tx, customerID int64, fields []string) error {
	upd := dblib.Psql.Update("customer_core.customer_identity").
		Where(sq.Eq{"customer_id": customerID})
	for _, f := range fields {
		upd = upd.
			Set(f+"_hash", nil).
			Set(f+"_encrypted", nil).
			Set(f+"_masked", nil)
	}
	sqlStr, args, err := upd.ToSql()
	if err != nil {
		return fmt.Errorf("build customer_identity clear: %w", err)
	}
	if _, err := tx.Exec(ctx, sqlStr, args...); err != nil {
		return fmt.Errorf("clear %s for customer %d: %w", strings.Join(fields, ", "), customerID, err)
	}
	return nil
}

// updateMasterDetails writes the master fields sent and always stamps
// updated_by / updated_at, so the customer row records who last changed any of
// its details (identity and contact included).
func updateMasterDetails(ctx context.Context, tx pgx.Tx, in CustomerDetailsUpdate) error {
	upd := dblib.Psql.Update(customerMasterTable).
		Set("updated_at", sq.Expr("NOW()")).
		Set("updated_by", in.UpdatedBy).
		Where(sq.Eq{"customer_id": in.CustomerID})
	if in.FirstName != nil {
		upd = upd.
			Set("first_name", *in.FirstName).
			Set("middle_name", dblib.NullString(sDeref(in.MiddleName))).
			Set("last_name", dblib.NullString(sDeref(in.LastName)))
	}
	if in.DateOfBirth != nil {
		upd = upd.Set("date_of_birth", in.DateOfBirth.Format("2006-01-02"))
	}
	if in.Gender != nil {
		upd = upd.Set("gender", *in.Gender)
	}
	sqlStr, args, err := upd.ToSql()
	if err != nil {
		return fmt.Errorf("build customer_master update: %w", err)
	}
	if _, err := tx.Exec(ctx, sqlStr, args...); err != nil {
		return fmt.Errorf("update customer_master for customer %d: %w", in.CustomerID, err)
	}
	return nil
}

func updateIdentityDetails(ctx context.Context, tx pgx.Tx, in CustomerDetailsUpdate) error {
	if in.Aadhaar == nil && in.PAN == nil {
		return nil
	}
	// Same guard as UpdateCustomer / ApplyPANChange: a customer created
	// without documents has no identity row yet.
	if _, err := tx.Exec(ctx, `
		INSERT INTO customer_core.customer_identity (customer_id)
		SELECT $1::int8
		WHERE NOT EXISTS (
			SELECT 1 FROM customer_core.customer_identity WHERE customer_id = $1::int8
		)`, in.CustomerID); err != nil {
		return fmt.Errorf("ensure customer_identity for customer %d: %w", in.CustomerID, err)
	}

	upd := dblib.Psql.Update("customer_core.customer_identity").
		Where(sq.Eq{"customer_id": in.CustomerID})
	if in.Aadhaar != nil {
		enc, err := encryptAccountNumber(*in.Aadhaar)
		if err != nil {
			return fmt.Errorf("encrypt aadhaar: %w", err)
		}
		upd = upd.
			Set("aadhaar_hash", NormalizeAndHash(*in.Aadhaar)).
			Set("aadhaar_encrypted", enc).
			Set("aadhaar_masked", maskAadhaar(*in.Aadhaar))
	}
	if in.PAN != nil {
		enc, err := encryptAccountNumber(*in.PAN)
		if err != nil {
			return fmt.Errorf("encrypt pan: %w", err)
		}
		upd = upd.
			Set("pan_hash", utils.HashValue(*in.PAN)).
			Set("pan_encrypted", enc).
			Set("pan_masked", maskPAN(*in.PAN))
	}
	sqlStr, args, err := upd.ToSql()
	if err != nil {
		return fmt.Errorf("build customer_identity update: %w", err)
	}
	if _, err := tx.Exec(ctx, sqlStr, args...); err != nil {
		return fmt.Errorf("update customer_identity for customer %d: %w", in.CustomerID, err)
	}
	return nil
}

// upsertActiveContact updates the customer's active contact of contactType, or
// inserts one when there is none.
func upsertActiveContact(ctx context.Context, tx pgx.Tx, customerID int64, contactType, value string, updatedBy int64) error {
	const reason = "Customer details updated"
	tag, err := tx.Exec(ctx, `
		UPDATE customer_core.customer_contact
		SET contact_value = $3::text,
		    is_primary = true,
		    isactive = true,
		    deleted_at = NULL,
		    change_reason = $4::text,
		    updated_by = $5::int8,
		    updated_at = NOW()
		WHERE customer_id = $1::int8
		  AND contact_type::text = $2::text
		  AND isactive = true`,
		customerID, contactType, value, reason, updatedBy)
	if err != nil {
		return fmt.Errorf("update %s contact for customer %d: %w", contactType, customerID, err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO customer_core.customer_contact (
			customer_id, contact_type, contact_value, is_primary, change_reason,
			created_by, created_at, updated_by, updated_at
		) VALUES ($1::int8, $2, $3::text, true, $4::text, $5::int8, NOW(), $5::int8, NOW())`,
		customerID, contactType, value, reason, updatedBy); err != nil {
		return fmt.Errorf("insert %s contact for customer %d: %w", contactType, customerID, err)
	}
	return nil
}
