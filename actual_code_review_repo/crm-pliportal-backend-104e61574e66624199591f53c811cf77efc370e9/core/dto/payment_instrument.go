package dto

import "customer-service/core/domain"

type CustomerPaymentInstrumentInput struct {
	Action           string  `json:"action"`
	CustomerID       string  `json:"customer_id"`
	InstrumentID     int64   `json:"instrument_id,omitempty"`
	BankAccountID    int64   `json:"bank_account_id,omitempty"`
	InstrumentType   string  `json:"instrument_type,omitempty"`
	MandateReference string  `json:"mandate_reference,omitempty"`
	MaxAmount        float64 `json:"max_amount,omitempty"`
	Frequency        string  `json:"frequency,omitempty"`
	StartDate        string  `json:"start_date,omitempty"`
	EndDate          string  `json:"end_date,omitempty"`
	Status           string  `json:"status,omitempty"`
	Reason           string  `json:"reason,omitempty"`
	ApprovedBy       string  `json:"approved_by,omitempty"`
}

type PaymentInstrumentOutput struct {
	CustomerID         string                             `json:"customer_id"`
	PaymentInstrument  *domain.CustomerPaymentInstrument  `json:"payment_instrument,omitempty"`
	PaymentInstruments []domain.CustomerPaymentInstrument `json:"payment_instruments,omitempty"`
	Status             string                             `json:"status"`
}

type PaymentInstrumentListOutput struct {
	CustomerID         string                             `json:"customer_id"`
	PaymentInstruments []domain.CustomerPaymentInstrument `json:"payment_instruments"`
	Status             string                             `json:"status"`
}

type CustomerPaymentInstrumentOutput = PaymentInstrumentOutput
type CustomerPaymentInstrumentListOutput = PaymentInstrumentListOutput
