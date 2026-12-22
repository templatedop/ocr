package domain

import "time"

type CustomerContact struct {
	ID           int64      `db:"contact_id"`
	CustomerID   int64      `db:"customer_id"`
	ContactType  string     `db:"contact_type"`
	ContactValue string     `db:"contact_value"`
	IsPrimary    bool       `db:"is_primary"`
	IsActive     bool       `db:"isactive"`
	ChangeReason *string    `db:"change_reason"`
	ApprovedBy   *int64     `db:"approved_by"`
	CreatedAt    time.Time  `db:"created_at"`
	UpdatedAt    *time.Time `db:"updated_at"`
}

// VerificationContacts contains the customer's active primary contacts
// used for authentication (2FA) during sensitive operations.
type VerificationContacts struct {
	PrimaryMobile *string
	PrimaryEmail  *string
}
