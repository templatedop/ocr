package activities

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"customer-service/core/dto"
	"customer-service/repo/postgres"
	"go.temporal.io/sdk/activity"
)

// PolicyMappingActivities handles batch policy-customer mapping operations.
type PolicyMappingActivities struct {
	policyRepo      *postgres.PolicyLookupRepository
	addressRepo     *postgres.AddressRepository
	bankAccountRepo *postgres.BankAccountRepository
	employmentRepo  *postgres.EmploymentRepository
}

// NewPolicyMappingActivities creates a new PolicyMappingActivities instance.
func NewPolicyMappingActivities(
	policyRepo *postgres.PolicyLookupRepository,
	addressRepo *postgres.AddressRepository,
	bankAccountRepo *postgres.BankAccountRepository,
	employmentRepo *postgres.EmploymentRepository,
) *PolicyMappingActivities {
	return &PolicyMappingActivities{
		policyRepo:      policyRepo,
		addressRepo:     addressRepo,
		bankAccountRepo: bankAccountRepo,
		employmentRepo:  employmentRepo,
	}
}

// PolicyMappingInput represents a single policy-customer mapping.
// This is a duplicate of the repo type to avoid import cycles.
type PolicyMappingInput struct {
	PolicyNumber     string  `json:"policy_number"`
	CustomerID       int64   `json:"customer_id"`
	IsActive         bool    `json:"is_active"`
	ProductType      string  `json:"product_type"`
	ProductName      string  `json:"product_name"`
	SumAssured       float64 `json:"sum_assured"`
	Premium          float64 `json:"premium"`
	PolicyStatus     string  `json:"policy_status"`
	MaturityDate     string  `json:"maturity_date"`
	PaymentMode      string  `json:"payment_mode"`
	PaymentFrequency string  `json:"payment_frequency"`
	AgentCode        *string `json:"agent_code,omitempty"`
	ProductCategory  string  `json:"product_category"`
}

// ProcessPolicyMappingChunkInput is the input for processing a chunk of policy mappings.
// type ProcessPolicyMappingChunkInput struct {
// 	ChunkIndex      int                  `json:"chunk_index"`
// 	TotalChunks     int                  `json:"total_chunks"`
// 	PolicyMappings  []PolicyMappingInput `json:"policy_mappings"`
// 	BatchID         string               `json:"batch_id"`
// }

type PolicyIssueAddress struct {
	AddressType string      `json:"address_type"`
	Line1       string      `json:"address_line1"`
	Line2       *string     `json:"address_line2,omitempty"`
	Line3       *string     `json:"address_line3,omitempty"`
	Village     *string     `json:"village,omitempty"`
	Mandal      *string     `json:"mandal,omitempty"`
	City        string      `json:"city"`
	District    string      `json:"district"`
	State       string      `json:"state"`
	Pincode     interface{} `json:"pincode"`
	Country     string      `json:"country"`
}

type PolicyIssueBankAccount struct {
	AccountNumber          string `json:"account_number,omitempty"`
	AccountNumberEncrypted string `json:"account_number_encrypted,omitempty"`
	AccountNumberMasked    string `json:"account_number_masked,omitempty"`
	IFSCCode               string `json:"ifsc_code"`
	BankName               string `json:"bank_name"`
	BranchName             string `json:"branch_name"`
	AccountType            string `json:"account_type"`
	Purpose                string `json:"purpose"`
	IsPrimary              bool   `json:"is_primary"`
}

type PolicyIssueEmployment struct {
	Occupation          string  `json:"occupation"`
	PAODDOCode          string  `json:"pao_ddo_code"`
	Organization        string  `json:"organization"`
	Designation         string  `json:"designation"`
	SuperiorDesignation string  `json:"superior_designation"`
	AnnualIncome        float64 `json:"annual_income"`
	Qualification       string  `json:"qualification"`
}

type ProcessPolicyMappingInput struct {
	PolicyNumber     string                   `json:"policy_number"`
	CustomerID       int64                    `json:"customer_id"`
	IsActive         bool                     `json:"is_active"`
	ProductType      string                   `json:"product_type"`
	ProductName      string                   `json:"product_name"`
	SumAssured       float64                  `json:"sum_assured"`
	Premium          float64                  `json:"premium"`
	PolicyStatus     string                   `json:"policy_status"`
	MaturityDate     string                   `json:"maturity_date"`
	PaymentMode      string                   `json:"payment_mode"`
	PaymentFrequency string                   `json:"payment_frequency"`
	AgentCode        *string                  `json:"agent_code,omitempty"`
	ProductCategory  string                   `json:"product_category"`
	CreatedBy        string                   `json:"created_by"`
	UpdatedBy        string                   `json:"updated_by"`
	Addresses        []PolicyIssueAddress     `json:"addresses,omitempty"`
	BankAccounts     []PolicyIssueBankAccount `json:"bank_accounts,omitempty"`
	Employment       *PolicyIssueEmployment   `json:"employment,omitempty"`
}

type UpdatePolicyMappingInput struct {
	PolicyNumber     string  `json:"policy_number"`
	CustomerID       int64   `json:"customer_id"`
	IsActive         bool    `json:"is_active"`
	ProductType      string  `json:"product_type"`
	ProductName      string  `json:"product_name"`
	SumAssured       float64 `json:"sum_assured"`
	Premium          float64 `json:"premium"`
	PolicyStatus     string  `json:"policy_status"`
	MaturityDate     string  `json:"maturity_date"`
	OldCustomerID    int64   `json:"old_customer_id"`
	PaymentMode      string  `json:"payment_mode"`
	PaymentFrequency string  `json:"payment_frequency"`
	Signal           string  `json:"signal"`
	ProductCategory  string  `json:"product_category"`
	CreatedBy        string  `json:"created_by"`
	UpdatedBy        string  `json:"updated_by"`
}

// ProcessPolicyMappingChunkResult is the result of processing a chunk.
// type ProcessPolicyMappingChunkResult struct {
// 	ChunkIndex      int    `json:"chunk_index"`
// 	SuccessfulCount int    `json:"successful_count"`
// 	FailedCount     int    `json:"failed_count"`
// 	Error           string `json:"error,omitempty"`
// }

type ProcessPolicyMappingResult struct {
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// ProcessPolicyMappingChunk processes a single policy-customer mapping.
// This activity converts the activity input type to repository types and performs
// the upsert operation.
func (a *PolicyMappingActivities) ProcessPolicyMapping(
	ctx context.Context,
	input ProcessPolicyMappingInput,
) (*ProcessPolicyMappingResult, error) {

	repoInput := postgres.PolicyMappingInput{
		PolicyNumber:     input.PolicyNumber,
		CustomerID:       input.CustomerID,
		IsActive:         input.IsActive,
		ProductType:      input.ProductType,
		ProductName:      input.ProductName,
		SumAssured:       input.SumAssured,
		Premium:          input.Premium,
		PolicyStatus:     input.PolicyStatus,
		MaturityDate:     input.MaturityDate,
		PaymentMode:      input.PaymentMode,
		PaymentFrequency: input.PaymentFrequency,
		AgentCode:        input.AgentCode,
		ProductCategory:  input.ProductCategory,
		CreatedBy:        input.CreatedBy,
		UpdatedBy:        input.UpdatedBy,
	}
	err := a.policyRepo.UpsertPolicyCustomerMapping(ctx, repoInput)
	if err != nil {
		return &ProcessPolicyMappingResult{
			Success: false,
			Error:   fmt.Sprintf("ProcessPolicyMappingChunk: %v", err),
		}, fmt.Errorf("ProcessPolicyMappingChunk: %w", err)
	}


	logger := activity.GetLogger(ctx)

	// Upsert Addresses
	if len(input.Addresses) > 0 {
		var addressInputs []dto.AddressInput
		for _, a := range input.Addresses {
			pincodeStr := ""
			switch v := a.Pincode.(type) {
			case float64:
				pincodeStr = strconv.FormatFloat(v, 'f', 0, 64)
			case string:
				pincodeStr = v
			}

			line2 := ""
			if a.Line2 != nil {
				line2 = *a.Line2
			}
			village := ""
			if a.Village != nil {
				village = *a.Village
			}
			mandal := ""
			if a.Mandal != nil {
				mandal = *a.Mandal
			}

			addressInputs = append(addressInputs, dto.AddressInput{
				AddressType: a.AddressType,
				Line1:       a.Line1,
				Line2:       line2,
				Village:     village,
				Mandal:      mandal,
				City:        a.City,
				District:    a.District,
				State:       a.State,
				Country:     a.Country,
				PinCode:     pincodeStr,
			})
		}
		if err := a.addressRepo.UpdateByCustomerAndType(ctx, input.CustomerID, addressInputs, "Policy Issue", 0); err != nil {
			logger.Error("failed to upsert addresses for customer", "CustomerID", input.CustomerID, "Error", err)
		}
	}

	// Upsert Bank Accounts
	if len(input.BankAccounts) > 0 {
		existingBanks, _ := a.bankAccountRepo.Get(ctx, strconv.FormatInt(input.CustomerID, 10), "")

		for _, ba := range input.BankAccounts {
			accNum := ba.AccountNumber
			if accNum == "" {
				accNum = ba.AccountNumberEncrypted
			}
			if accNum == "" {
				logger.Info("Skipping bank account insertion as account_number and account_number_encrypted are empty", "CustomerID", input.CustomerID)
				continue
			}

			var matchedBankID int64
			for _, eb := range existingBanks {
				if eb.AccountNumber == accNum {
					matchedBankID = eb.BankID
					break
				}
			}

			if matchedBankID > 0 {
				// Update
				fields := map[string]interface{}{
					"ifsc_code":    ba.IFSCCode,
					"bank_name":    ba.BankName,
					"branch_name":  ba.BranchName,
					"account_type": ba.AccountType,
					"purpose":      ba.Purpose,
					"is_primary":   ba.IsPrimary,
				}
				err := a.bankAccountRepo.Update(ctx, matchedBankID, fields)
				if err != nil {
					logger.Error("failed to update bank account for customer", "CustomerID", input.CustomerID, "Error", err)
				}
			} else {
				// Create
				baInput := dto.BankAccountInput{
					AccountNumber: accNum,
					IFSCCode:      ba.IFSCCode,
					BankName:      ba.BankName,
					BranchName:    ba.BranchName,
					AccountType:   ba.AccountType,
					Purpose:       ba.Purpose,
					IsPrimary:     ba.IsPrimary,
				}
				err := a.bankAccountRepo.Create(ctx, strconv.FormatInt(input.CustomerID, 10), baInput)
				if err != nil {
					logger.Error("failed to insert bank account for customer", "CustomerID", input.CustomerID, "Error", err)
				}
			}
		}
	}

	// Upsert Employment
	if input.Employment != nil {
		emp := input.Employment
		empInput := dto.EmploymentInput{
			Occupation:          mapOccupation(emp.Occupation),
			PAODDOCode:          emp.PAODDOCode,
			Organization:        emp.Organization,
			Designation:         emp.Designation,
			SuperiorDesignation: emp.SuperiorDesignation,
			MonthlyIncome:       emp.AnnualIncome / 12,
			AnnualIncome:        emp.AnnualIncome,
			Qualification:       mapQualification(emp.Qualification),
		}

		deactivateFields := map[string]interface{}{
			"is_active": false,
		}
		err := a.employmentRepo.Update(ctx, input.CustomerID, deactivateFields)
		if err != nil && err.Error() != "CUSTOMER_NOT_FOUND" {
			logger.Error("failed to deactivate existing employment for customer", "CustomerID", input.CustomerID, "Error", err)
		}

		err = a.employmentRepo.Create(ctx, input.CustomerID, empInput, "Policy Issue", 0)
		if err != nil {
			logger.Error("failed to create employment for customer", "CustomerID", input.CustomerID, "Error", err)
		}
	}

	return &ProcessPolicyMappingResult{
		Success: true,
	}, nil
}

func (a *PolicyMappingActivities) UpdatePolicyMapping(
	ctx context.Context,
	input UpdatePolicyMappingInput,
) (*ProcessPolicyMappingResult, error) {
	repoInput := dto.PolicyOut{
		PolicyNumber:     input.PolicyNumber,
		CustomerID:       input.CustomerID,
		IsActive:         input.IsActive,
		ProductType:      input.ProductType,
		ProductName:      input.ProductName,
		SumAssured:       input.SumAssured,
		Premium:          input.Premium,
		PolicyStatus:     input.PolicyStatus,
		MaturityDate:     input.MaturityDate,
		OldCustomerID:    input.OldCustomerID,
		PaymentMode:      input.PaymentMode,
		PaymentFrequency: input.PaymentFrequency,
		ProductCategory:  input.ProductCategory,
		CreatedBy:        input.CreatedBy,
		UpdatedBy:        input.UpdatedBy,
	}

	if err := a.policyRepo.UpdatePolicyMapping(ctx, repoInput, input.Signal); err != nil {
		return &ProcessPolicyMappingResult{
			Success: false,
			Error:   fmt.Sprintf("UpdatePolicyMapping: %v", err),
		}, fmt.Errorf("UpdatePolicyMapping: %w", err)
	}

	return &ProcessPolicyMappingResult{
		Success: true,
	}, nil
}

// ValidatePolicyMappingInput validates a single policy mapping before processing.
func (a *PolicyMappingActivities) ValidatePolicyMappingInput(
	ctx context.Context,
	input PolicyMappingInput,
) error {
	// Validate policy number
	if input.PolicyNumber == "" {
		return fmt.Errorf("policy number is required")
	}

	// Validate customer ID
	if input.CustomerID <= 0 {
		return fmt.Errorf("valid customer ID is required")
	}

	// Validate policy status if provided
	if input.PolicyStatus != "" {
		validStatuses := map[string]bool{
			"ACTIVE":    true,
			"INACTIVE":  true,
			"LAPSED":    true,
			"SURRENDER": true,
		}
		if !validStatuses[input.PolicyStatus] {
			return fmt.Errorf("invalid policy status: %s", input.PolicyStatus)
		}
	}

	// Validate that customer exists (optional, can be skipped for performance)
	// err := a.policyRepo.ValidateCustomerExists(ctx, input.CustomerID)
	// if err != nil {
	// 	return fmt.Errorf("customer validation failed: %w", err)
	// }

	return nil
}

func mapOccupation(occ string) string {
	if occ == "" {
		return ""
	}
	valid := map[string]bool{
		"CENTRAL_GOVT": true, "STATE_GOVT": true, "PSU": true, "RAILWAY": true,
		"BANK": true, "TELECOM": true, "CONTRACTUAL": true, "JOINT_VENTURE": true,
		"DEFENCE": true, "PARA_MILITARY_FORCE": true, "COOPERATIVE_SOCIETY": true,
		"DEEMED_UNIVERSITY_EDUCATIONAL_INSTITUTION": true, "OTHER": true,
	}
	if valid[strings.ToUpper(occ)] {
		return strings.ToUpper(occ)
	}
	return "OTHER"
}

func mapQualification(qual string) string {
	if qual == "" {
		return ""
	}
	valid := map[string]bool{
		"POST_GRADUATE": true, "GRADUATE": true, "DIPLOMA": true,
		"SENIOR_SECONDARY_EDUCATION": true, "HIGH_SCHOOL": true, "MIDDLE_CLASS": true,
		"PRIMARY_EDUCATION": true, "ILLITERATE": true, "OTHER": true,
	}
	if valid[strings.ToUpper(qual)] {
		return strings.ToUpper(qual)
	}
	return "OTHER"
}
