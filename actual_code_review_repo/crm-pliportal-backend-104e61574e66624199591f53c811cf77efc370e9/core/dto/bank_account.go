package dto

import "customer-service/core/domain"

type CustomerBankAccountInput struct {
	Action        string            `json:"action"`
	CustomerID    string            `json:"customer_id"`
	BankAccount   *BankAccountInput `json:"bank_account,omitempty"`
	BankAccountID int64             `json:"bank_account_id,omitempty"`
	Reason        string            `json:"reason,omitempty"`
	ApprovedBy    string            `json:"approved_by,omitempty"`
	ActiveOnly    bool              `json:"active_only,omitempty"`
	Purpose       string            `json:"purpose,omitempty"`
}

type BankAccountOutput struct {
	CustomerID   string                       `json:"customer_id"`
	BankAccount  *domain.CustomerBankAccount  `json:"bank_account,omitempty"`
	BankAccounts []domain.CustomerBankAccount `json:"bank_accounts,omitempty"`
	Status       string                       `json:"status"`
}

type BankAccountListOutput struct {
	CustomerID   string                       `json:"customer_id"`
	BankAccounts []domain.CustomerBankAccount `json:"bank_accounts"`
	Status       string                       `json:"status"`
}

type CustomerBankAccountOutput = BankAccountOutput
type CustomerBankAccountListOutput = BankAccountListOutput


