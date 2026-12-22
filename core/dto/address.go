package dto

import "customer-service/core/domain"

type CustomerAddressInput struct {
	Action       string         `json:"action"`
	CustomerID   int64         `json:"customer_id"`
	Address      []AddressInput `json:"address,omitempty"`
	AddressID    int64          `json:"address_id,omitempty"`
	AddressType  string         `json:"address_type,omitempty"`
	PinCode      string         `json:"pincode,omitempty"`
	State        string         `json:"state,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	ChangeReason string         `json:"change_reason,omitempty"`
	ApprovedBy   int64         `json:"approved_by,omitempty"`
	ActiveOnly   bool           `json:"active_only,omitempty"`
}

type AddressOutput struct {
	AddressID  []int64                  `json:"address_id"`
	CustomerID int64                   `json:"customer_id"`
	Address    *domain.CustomerAddress  `json:"address,omitempty"`
	Addresses  []domain.CustomerAddress `json:"addresses,omitempty"`
	Status     string                   `json:"status"`
}

type AddressListOutput struct {
	CustomerID int64                   `json:"customer_id"`
	Addresses  []domain.CustomerAddress `json:"addresses"`
	Status     string                   `json:"status"`
}

type CustomerAddressOutput = AddressOutput
type CustomerAddressListOutput = AddressListOutput
