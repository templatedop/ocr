package dto

import "customer-service/core/domain"

type CustomerRoleInput struct {
	Action          string  `json:"action"`
	CustomerID      string  `json:"customer_id"`
	Role            *RoleInput `json:"role,omitempty"`
	RoleID          int64   `json:"role_id,omitempty"`
	RoleType        string  `json:"role_type,omitempty"`
	PolicyID        string  `json:"policy_id,omitempty"`
	EffectiveFrom   string  `json:"effective_from,omitempty"`
	Relationship    string  `json:"relationship,omitempty"`
	SharePercentage float64 `json:"share_percentage,omitempty"`
	ActiveOnly      bool    `json:"active_only,omitempty"`
	RoleTypeFilter  string  `json:"role_type_filter,omitempty"`
	Reason          string  `json:"reason,omitempty"`
}

type RoleInput struct {
	RoleType        string  `json:"role_type"`
	PolicyID        string  `json:"policy_id"`
	EffectiveFrom   string  `json:"effective_from,omitempty"`
	Relationship    string  `json:"relationship,omitempty"`
	SharePercentage float64 `json:"share_percentage,omitempty"`
}

type RoleOutput struct {
	RoleID     int64                   `json:"role_id"`
	CustomerID string                  `json:"customer_id"`
	Role       *domain.CustomerRole    `json:"role,omitempty"`
	Roles      []domain.CustomerRole   `json:"roles,omitempty"`
	Status     string                  `json:"status"`
}

type RoleListOutput struct {
	CustomerID string                `json:"customer_id"`
	Roles      []domain.CustomerRole `json:"roles"`
	Status     string                `json:"status"`
}

type CustomerRoleOutput = RoleOutput
type CustomerRoleListOutput = RoleListOutput


