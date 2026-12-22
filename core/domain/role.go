package domain

import "time"

type CustomerRole struct {
	ID              int64      `db:"id"`
	CustomerID      string     `db:"customer_id"`
	RoleType        string     `db:"role_type"`
	PolicyID        string     `db:"policy_id"`
	EffectiveFrom   time.Time  `db:"effective_from"`
	EffectiveTo     *time.Time `db:"effective_to"`
	IsActive        bool       `db:"is_active"`
	Relationship    *string    `db:"relationship"`
	SharePercentage *float64   `db:"share_percentage"`
	ChangeReason    *string    `db:"change_reason"`
	ApprovedBy      *string    `db:"approved_by"`
	CreatedAt       time.Time  `db:"created_at"`
	UpdatedAt       time.Time  `db:"updated_at"`
}
