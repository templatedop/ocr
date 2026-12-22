package dto

import "customer-service/core/domain"

type CustomerAdditionalInfoInput struct {
	Action         string                  `json:"action"`
	CustomerID     string                  `json:"customer_id"`
	AdditionalInfo *AdditionalInfoInput    `json:"additional_info,omitempty"`
	Reason         string                  `json:"reason,omitempty"`
	ApprovedBy     string                  `json:"approved_by,omitempty"`
}

type AdditionalInfoOutput struct {
	CustomerID     string                        `json:"customer_id"`
	AdditionalInfo *domain.CustomerAdditionalInfo `json:"additional_info,omitempty"`
	Status         string                        `json:"status"`
}

type CustomerAdditionalInfoOutput = AdditionalInfoOutput
