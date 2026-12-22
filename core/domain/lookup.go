package domain

import "time"

type CustomerIDSequence struct {
	ID           int       `db:"id"`
	ProductType  string    `db:"product_type"`
	SeriesPrefix string    `db:"series_prefix"`
	SequenceName string    `db:"sequence_name"`
	CurrentValue int64     `db:"current_value"`
	Description  *string   `db:"description"`
	CreatedAt    time.Time `db:"created_at"`
	UpdatedAt    time.Time `db:"updated_at"`
}

type PincodeStateMapping struct {
	ID        int       `db:"id"`
	PinCode   string    `db:"pincode"`
	State     string    `db:"state"`
	District  *string   `db:"district"`
	Region    *string   `db:"region"`
	IsActive  bool      `db:"is_active"`
	CreatedAt time.Time `db:"created_at"`
	UpdatedAt time.Time `db:"updated_at"`
}
