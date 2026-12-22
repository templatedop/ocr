package domain

import "time"

type CustomerPreference struct {
	ID              int64     `db:"id"`
	CustomerID      string    `db:"customer_id"`
	PreferenceKey   string    `db:"preference_key"`
	PreferenceValue string    `db:"preference_value"`
	ChangeReason    *string   `db:"change_reason"`
	ApprovedBy      *string   `db:"approved_by"`
	CreatedAt       time.Time `db:"created_at"`
	UpdatedAt       time.Time `db:"updated_at"`
}
