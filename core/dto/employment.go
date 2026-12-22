package dto

import "customer-service/core/domain"

type CustomerEmploymentInput struct {
	Action     string           `json:"action"`
	CustomerID int64            `json:"customer_id"`
	Employment *EmploymentInput `json:"employment,omitempty"`
	Reason     string           `json:"reason,omitempty"`
	ApprovedBy int64            `json:"approved_by,omitempty"`
}

type EmploymentOutput struct {
	CustomerID int64                     `json:"customer_id"`
	Employment *domain.CustomerEmployment `json:"employment,omitempty"`
	Status     string                    `json:"status"`
}

type CustomerEmploymentOutput = EmploymentOutput


