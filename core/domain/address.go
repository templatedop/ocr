package domain

import "time"

type CustomerAddress struct {
	ID            int64      `db:"address_id"`
	CustomerID    int64      `db:"customer_id"`
	AddressType   string     `db:"address_type"`
	Line1         string     `db:"address_line1"`
	Line2         *string    `db:"address_line2"`
	Village       *string    `db:"village"`
	Mandal        *string    `db:"mandal"`
	City          string     `db:"city"`
	District      string     `db:"district"`
	State         string     `db:"state"`
	Country       string     `db:"country"`
	PinCode       string     `db:"pincode"`
	VersionID     int        `db:"version_id"`
	IsActive      bool       `db:"isactive"`
	EffectiveFrom time.Time  `db:"effective_from"`
	EffectiveTo   *time.Time `db:"effective_to"`
	ChangeReason  *string    `db:"change_reason"`
	ApprovedBy    *int64     `db:"approved_by"`
	CreatedAt     time.Time  `db:"created_at"`
	UpdatedAt     time.Time  `db:"upadated_at"`
}
