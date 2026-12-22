package domain

import "time"

type CustomerEmployment struct {
	ID                   int64      `db:"employemnt_id"`
	CustomerID           int64      `db:"customer_id"`
	Occupation           string     `db:"occupation"`
	PAODDOCode           *string    `db:"pao_ddo_code"`
	Organization         *string    `db:"organization"`
	Designation          *string    `db:"designation"`
	DateOfEntry          *time.Time `db:"date_of_entry"`
	SuperiorDesignation  *string    `db:"superior_designation"`
	MonthlyIncome        *float64   `db:"monthly_income"`
	Qualification        *string    `db:"qualification"`
	IsActive             bool       `db:"is_active"`
	ChangeReason         *string    `db:"change_reason"`
	ApprovedBy           *int64     `db:"approved_by"`
	CreatedAt            time.Time  `db:"created_at"`
	UpdatedAt            time.Time  `db:"updated_at"`
}
