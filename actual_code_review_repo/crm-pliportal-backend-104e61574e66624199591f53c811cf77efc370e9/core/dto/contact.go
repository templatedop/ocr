package dto

import "customer-service/core/domain"

type CustomerContactInput struct {
	Action      string        `json:"action"`
	CustomerID  int64         `json:"customer_id"`
	Contacts    []ContactInput `json:"contacts,omitempty"`
	ContactID   int64         `json:"contact_id,omitempty"`
	Reason      string        `json:"reason,omitempty"`
	ApprovedBy  int64         `json:"approved_by,omitempty"`
	ActiveOnly  bool          `json:"active_only,omitempty"`
	ContactType string        `json:"contact_type,omitempty"`
}

type ContactOutput struct {
	CustomerID int64                    `json:"customer_id"`
	Contact    *domain.CustomerContact  `json:"contact,omitempty"`
	Contacts   []domain.CustomerContact `json:"contacts,omitempty"`
	Status     string                   `json:"status"`
}

type ContactListOutput struct {
	CustomerID int64                    `json:"customer_id"`
	Contacts   []domain.CustomerContact `json:"contacts"`
	Status     string                   `json:"status"`
}

type CustomerContactOutput = ContactOutput
type CustomerContactListOutput = ContactListOutput


