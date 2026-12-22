package domain

import "time"

type CustomerPaymentInstrument struct {
	ID               int64      `db:"id"`
	CustomerID       string     `db:"customer_id"`
	BankAccountID    int64      `db:"bank_account_id"`
	InstrumentType   string     `db:"instrument_type"`
	MandateReference string     `db:"mandate_reference"`
	MaxAmount        float64    `db:"max_amount"`
	Frequency        string     `db:"frequency"`
	StartDate        time.Time  `db:"start_date"`
	EndDate          *time.Time `db:"end_date"`
	Status           string     `db:"status"`
	ChangeReason     *string    `db:"change_reason"`
	ApprovedBy       *string    `db:"approved_by"`
	CreatedAt        time.Time  `db:"created_at"`
	UpdatedAt        time.Time  `db:"updated_at"`
}
