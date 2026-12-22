package postgres

import (
	"context"
	"fmt"
)

// CustomerDetailsUpdateLog is one row of customer_core.customer_details_update_log
// (migration 068): the result of one PUT /v1/customer/:customer_id/details call.
// Field names only; never the Aadhaar / PAN / mobile / e-mail values.
type CustomerDetailsUpdateLog struct {
	CustomerID           int64
	UpdatedBy            *int64
	HTTPStatus           int
	Outcome              string
	Message              string
	IsDOBEditable        *bool
	EKYC                 *bool // flag on record; nil when it was not read
	EKYCSent             *bool
	SentFields           []string
	UpdatedFields        []string
	IgnoredFields        []string
	ClearedFields        []string
	SharedFields         []string
	DuplicateCustomerIDs []int64
	Warnings             []string
}

// InsertCustomerDetailsUpdateLog writes one log row. It runs outside the
// update's transaction and ignores the caller's cancellation, so a refused or
// failed call is still recorded.
func (r *CustomerRepository) InsertCustomerDetailsUpdateLog(ctx context.Context, e CustomerDetailsUpdateLog) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	strs := func(v []string) []string {
		if v == nil {
			return []string{}
		}
		return v
	}
	ids := e.DuplicateCustomerIDs
	if ids == nil {
		ids = []int64{}
	}
	var message *string
	if e.Message != "" {
		message = &e.Message
	}

	_, err := r.db.Pool.Exec(ctx, `
		INSERT INTO customer_core.customer_details_update_log (
			customer_id, updated_by, http_status, outcome, message,
			is_dob_editable, ekyc, ekyc_sent,
			sent_fields, updated_fields, ignored_fields, cleared_fields, shared_fields,
			duplicate_customer_ids, warnings
		) VALUES (
			$1::int8, $2::int8, $3::int4, $4::text, $5::text,
			$6::bool, $7::bool, $8::bool,
			$9::text[], $10::text[], $11::text[], $12::text[], $13::text[],
			$14::int8[], $15::text[]
		)`,
		e.CustomerID, e.UpdatedBy, e.HTTPStatus, e.Outcome, message,
		e.IsDOBEditable, e.EKYC, e.EKYCSent,
		strs(e.SentFields), strs(e.UpdatedFields), strs(e.IgnoredFields), strs(e.ClearedFields), strs(e.SharedFields),
		ids, strs(e.Warnings))
	if err != nil {
		return fmt.Errorf("insert customer_details_update_log for customer %d: %w", e.CustomerID, err)
	}
	return nil
}
