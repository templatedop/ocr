package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// EKYCAddress is one stored customer address, as compared by the eKYC → Policy
// Management change check.
type EKYCAddress struct {
	Line1    string
	Line2    string
	City     string
	District string
	State    string
	PinCode  string
}

// EKYCComparableState is the part of a customer that Policy Management copies
// onto its policies (name, PERMANENT / COMMUNICATION address, mobile, email,
// PAN). It is read before an eKYC update so the update can tell PM only what
// actually changed. The PAN is kept as its hash only.
type EKYCComparableState struct {
	Salutation string
	FirstName  string
	MiddleName string
	LastName   string
	Addresses  map[string]EKYCAddress // by address_type
	Mobile     string
	Email      string
	PANHash    string
}

// GetEKYCComparableState reads the customer's current name, active PERMANENT /
// COMMUNICATION addresses, MOBILE / EMAIL contact and PAN hash — the same rows
// UpdateMaster / UpdateDetails write on an eKYC update.
func (r *CustomerRepository) GetEKYCComparableState(ctx context.Context, customerID int64) (*EKYCComparableState, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	st := &EKYCComparableState{Addresses: map[string]EKYCAddress{}}

	if err := r.db.QueryRow(ctx, `
		SELECT COALESCE(salutation::text, ''), COALESCE(first_name, ''),
		       COALESCE(middle_name, ''), COALESCE(last_name, '')
		FROM customer_core.customer_master WHERE customer_id = $1`, customerID).
		Scan(&st.Salutation, &st.FirstName, &st.MiddleName, &st.LastName); err != nil {
		return nil, fmt.Errorf("GetEKYCComparableState: customer_master %d: %w", customerID, err)
	}

	rows, err := r.db.Query(ctx, `
		SELECT address_type::text, COALESCE(address_line1, ''), COALESCE(address_line2, ''),
		       COALESCE(city, ''), COALESCE(district, ''), COALESCE(state, ''), COALESCE(pincode::text, '')
		FROM customer_core.customer_address
		WHERE customer_id = $1 AND isactive = true
		  AND address_type::text IN ('PERMANENT', 'COMMUNICATION')`, customerID)
	if err != nil {
		return nil, fmt.Errorf("GetEKYCComparableState: customer_address %d: %w", customerID, err)
	}
	for rows.Next() {
		var t string
		var a EKYCAddress
		if err := rows.Scan(&t, &a.Line1, &a.Line2, &a.City, &a.District, &a.State, &a.PinCode); err != nil {
			rows.Close()
			return nil, fmt.Errorf("GetEKYCComparableState: scan address %d: %w", customerID, err)
		}
		st.Addresses[t] = a
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("GetEKYCComparableState: customer_address %d: %w", customerID, err)
	}

	for _, ct := range []string{"MOBILE", "EMAIL"} {
		var v string
		err := r.db.QueryRow(ctx, `
			SELECT COALESCE(contact_value, '')
			FROM customer_core.customer_contact
			WHERE customer_id = $1 AND contact_type::text = $2
			ORDER BY isactive DESC, is_primary DESC, updated_at DESC NULLS LAST
			LIMIT 1`, customerID, ct).Scan(&v)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, fmt.Errorf("GetEKYCComparableState: customer_contact %s %d: %w", ct, customerID, err)
		}
		if ct == "MOBILE" {
			st.Mobile = v
		} else {
			st.Email = v
		}
	}

	err = r.db.QueryRow(ctx, `
		SELECT COALESCE(pan_hash, '') FROM customer_core.customer_identity
		WHERE customer_id = $1 LIMIT 1`, customerID).Scan(&st.PANHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("GetEKYCComparableState: customer_identity %d: %w", customerID, err)
	}
	return st, nil
}
