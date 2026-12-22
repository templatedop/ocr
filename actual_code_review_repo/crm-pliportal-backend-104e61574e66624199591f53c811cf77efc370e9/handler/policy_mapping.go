package handler

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	"go.temporal.io/sdk/client"

	apiClient "customer-service/client"
	"customer-service/core/constants"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	"customer-service/repo/postgres"
	repo "customer-service/repo/postgres"
	"customer-service/utils"
	"customer-service/workflows"
)

// PolicyMappingHandler handles Policy Management callbacks after policy issue.
type PolicyMappingHandler struct {
	*serverHandler.Base

	policyRepo      *repo.PolicyLookupRepository
	custRepo        *repo.CustomerRepository
	srRepo          *repo.ServiceRequestRepository
	docRepo         *repo.DocumentUploadRepository
	otpRepo         *postgres.OTPRepository
	addressRepo     *repo.AddressRepository
	bankAccountRepo *repo.BankAccountRepository
	employmentRepo  *repo.EmploymentRepository
	smsClient       *apiClient.SMSClient
	mailClient      *apiClient.MailClient
	tc              client.Client
	cfg             *config.Config
}

func NewPolicyMappingHandler(
	policyRepo *repo.PolicyLookupRepository,
	custRepo *repo.CustomerRepository,
	srRepo *repo.ServiceRequestRepository,
	docRepo *repo.DocumentUploadRepository,
	otpRepo *postgres.OTPRepository,
	addressRepo *repo.AddressRepository,
	bankAccountRepo *repo.BankAccountRepository,
	employmentRepo *repo.EmploymentRepository,
	smsClient *apiClient.SMSClient,
	mailClient *apiClient.MailClient,
	tc client.Client,
	cfg *config.Config) *PolicyMappingHandler {
	base := serverHandler.New("PolicyMapping").
		SetPrefix("/v1").
		AddPrefix("")
	return &PolicyMappingHandler{
		Base:            base,
		policyRepo:      policyRepo,
		custRepo:        custRepo,
		srRepo:          srRepo,
		docRepo:         docRepo,
		otpRepo:         otpRepo,
		addressRepo:     addressRepo,
		bankAccountRepo: bankAccountRepo,
		employmentRepo:  employmentRepo,
		smsClient:       smsClient,
		mailClient:      mailClient,
		tc:              tc,
		cfg:             cfg,
	}
}

func (h *PolicyMappingHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		// serverRoute.POST("/policy/customer-mapping", h.RegisterPolicyCustomerMapping).Name("Register Policy Customer Mapping"),
		serverRoute.GET("/policy/customer-mapping/:customer_id", h.GetPolicyMappingDetails).Name("Get Policy Details by Customer_id"),
		serverRoute.GET("/cp/policy/customer-mapping/:customer_id", h.GetPolicyMappingDetails).Name("Get Policy Details by Customer_id (CP)"),
		serverRoute.GET("/ap/policy/customer-mapping/:customer_id", h.GetPolicyMappingDetails).Name("Get Policy Details by Customer_id (AP)"),
		serverRoute.GET("/cg/policy/customer-mapping/:customer_id", h.GetPolicyMappingDetails).Name("Get Policy Details by Customer_id (CG)"),
		serverRoute.GET("/policy/customer-mapping/policy/:policy_number", h.GetCustomerByPolicyNumber).Name("Get Customer by Policy Number"),
		serverRoute.GET("/cp/policy/customer-mapping/policy/:policy_number", h.GetCustomerByPolicyNumber).Name("Get Customer by Policy Number (CP)"),
		serverRoute.GET("/ap/policy/customer-mapping/policy/:policy_number", h.GetCustomerByPolicyNumber).Name("Get Customer by Policy Number (AP)"),
		serverRoute.GET("/cg/policy/customer-mapping/policy/:policy_number", h.GetCustomerByPolicyNumber).Name("Get Customer by Policy Number (CG)"),
		serverRoute.GET("/policy/customer-mapping/:customer_id/details", h.GetPolicyMappingDetailsWithCustomerInfo).Name("Get Policy Details with Customer Info by Customer_id"),
		serverRoute.GET("/cp/policy/customer-mapping/:customer_id/details", h.GetPolicyMappingDetailsWithCustomerInfo).Name("Get Policy Details with Customer Info by Customer_id (CP)"),
		serverRoute.GET("/ap/policy/customer-mapping/:customer_id/details", h.GetPolicyMappingDetailsWithCustomerInfo).Name("Get Policy Details with Customer Info by Customer_id (AP)"),
		serverRoute.GET("/cg/policy/customer-mapping/:customer_id/details", h.GetPolicyMappingDetailsWithCustomerInfo).Name("Get Policy Details with Customer Info by Customer_id (CG)"),
		serverRoute.GET("/crm/policy/customer-mapping/:customer_id/details", h.GetPolicyMappingDetailsWithCustomerInfo).Name("Get Policy Details with Customer Info by Customer_id (CRM)"),
		serverRoute.GET("/policy/customer-mapping/:customer_id/details-all", h.GetPolicyMappingDetailsWithCustomerInfoAll).Name("Get All Policy Details with Customer Info by Customer_id"),
		serverRoute.GET("/cp/policy/customer-mapping/:customer_id/details-all", h.GetPolicyMappingDetailsWithCustomerInfoAll).Name("Get All Policy Details with Customer Info by Customer_id (CP)"),
		serverRoute.GET("/policy/customer-mapping/:customer_id/details-ecms", h.GetPolicyMappingDetailsWithCustomerInfoAndECMS).Name("Get Policy Details with Customer Info and ECMS by Customer_id (Alias)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cp/policy/customer-mapping/:customer_id/details-ecms", h.GetPolicyMappingDetailsWithCustomerInfoAndECMS).Name("Get Policy Details with Customer Info and ECMS by Customer_id (Alias) (CP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/ap/policy/customer-mapping/:customer_id/details-ecms", h.GetPolicyMappingDetailsWithCustomerInfoAndECMS).Name("Get Policy Details with Customer Info and ECMS by Customer_id (Alias) (AP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cg/policy/customer-mapping/:customer_id/details-ecms", h.GetPolicyMappingDetailsWithCustomerInfoAndECMS).Name("Get Policy Details with Customer Info and ECMS by Customer_id (Alias) (CG)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/crm/policy/customer-mapping/:customer_id/details-ecms", h.GetPolicyMappingDetailsWithCustomerInfoAndECMS).Name("Get Policy Details with Customer Info and ECMS by Customer_id (CRM Alias)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		// serverRoute.POST("/policy/customer-mapping/policy", h.UpdatePolicy).Name("Get Policy Details with Customer Info by Customer_id"),
		serverRoute.GET("/customer/profile/:customer_id", h.GetCustomerProfile).Name("Get Customer Profile Summary by Customer_id").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.GET("/cp/customer/profile/:customer_id", h.GetCustomerProfile).Name("Get Customer Profile Summary by Customer_id (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.GET("/ap/customer/profile/:customer_id", h.GetCustomerProfile).Name("Get Customer Profile Summary by Customer_id (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.GET("/cg/customer/profile/:customer_id", h.GetCustomerProfile).Name("Get Customer Profile Summary by Customer_id (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.GET("/policy/customer/:customer_id/summary", h.GetMyPolicies).Name("Get My Policies").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg), port.PolicyMgmtSearch(h.cfg)),
		serverRoute.GET("/cp/policy/customer/:customer_id/summary", h.GetMyPolicies).Name("Get My Policies (CP)").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg), port.PolicyMgmtSearch(h.cfg)),
		serverRoute.GET("/ap/policy/customer/:customer_id/summary", h.GetMyPolicies).Name("Get My Policies (AP)").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg), port.PolicyMgmtSearch(h.cfg)),
		serverRoute.GET("/cg/policy/customer/:customer_id/summary", h.GetMyPolicies).Name("Get My Policies (CG)").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg), port.PolicyMgmtSearch(h.cfg)),
		serverRoute.GET("/crm/policy/customer/:customer_id/summary", h.GetMyPolicies).Name("Get My Policies (CRM)").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg), port.PolicyMgmtSearch(h.cfg)),
		serverRoute.GET("/policy/:policy_number/summary", h.GetPolicySummaryByPolicyNumber).Name("Get Policy Summary by Policy Number").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg)),
		serverRoute.GET("/cp/policy/:policy_number/summary", h.GetPolicySummaryByPolicyNumber).Name("Get Policy Summary by Policy Number (CP)").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg)),
		serverRoute.GET("/ap/policy/:policy_number/summary", h.GetPolicySummaryByPolicyNumber).Name("Get Policy Summary by Policy Number (AP)").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg)),
		serverRoute.GET("/cg/policy/:policy_number/summary", h.GetPolicySummaryByPolicyNumber).Name("Get Policy Summary by Policy Number (CG)").
			DependsOn(port.PolicyMgmtDetails(h.cfg), port.PolicyServicesCalculateBonus(h.cfg)),
		serverRoute.POST("/customer/search/mobile/request-otp", h.RequestCustomerSearchOTP).Name("Request OTP for customer ID search").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		// serverRoute.POST("/cp/customer/search/mobile/request-otp", h.RequestCustomerSearchOTP).Name("Request OTP for customer ID search (CP)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("5").
		// 	DependsOn(port.SMSGateway(h.cfg)),
		// serverRoute.POST("/ap/customer/search/mobile/request-otp", h.RequestCustomerSearchOTP).Name("Request OTP for customer ID search (AP)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("5").
		// 	DependsOn(port.SMSGateway(h.cfg)),
		// serverRoute.POST("/cg/customer/search/mobile/request-otp", h.RequestCustomerSearchOTP).Name("Request OTP for customer ID search (CG)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("5").
		// 	DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/crm/customer/search/mobile/request-otp", h.RequestCustomerSearchOTP).Name("Request OTP for customer ID search (CRM)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/customer/search/mobile/verify-otp", h.VerifyCustomerSearchOTP).Name("Request OTP for customer ID search").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		// serverRoute.POST("/cp/customer/search/mobile/verify-otp", h.VerifyCustomerSearchOTP).Name("Request OTP for customer ID search (CP)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("5"),
		// serverRoute.POST("/ap/customer/search/mobile/verify-otp", h.VerifyCustomerSearchOTP).Name("Request OTP for customer ID search (AP)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("5"),
		// serverRoute.POST("/cg/customer/search/mobile/verify-otp", h.VerifyCustomerSearchOTP).Name("Request OTP for customer ID search (CG)").
		// 	Public(serverRoute.TokenNotRequired).
		// 	RateLimit("5"),
		serverRoute.POST("/crm/customer/search/mobile/verify-otp", h.VerifyCustomerSearchOTP).Name("Request OTP for customer ID search (CRM)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5"),
		serverRoute.GET("/customer/mobile/:mobile_number", h.GetCustomerbyMobile).Name("Get Customer by Mobile"),
		serverRoute.GET("/cp/customer/mobile/:mobile_number", h.GetCustomerbyMobile).Name("Get Customer by Mobile (CP)"),
		serverRoute.GET("/ap/customer/mobile/:mobile_number", h.GetCustomerbyMobile).Name("Get Customer by Mobile (AP)"),
		serverRoute.GET("/cg/customer/mobile/:mobile_number", h.GetCustomerbyMobile).Name("Get Customer by Mobile (CG)"),
		serverRoute.GET("/customer/mobile/send-id/:mobile_number", h.SendCustomerIDByMobile).Name("Send Customer ID by Mobile").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.GET("/cp/customer/mobile/send-id/:mobile_number", h.SendCustomerIDByMobile).Name("Send Customer ID by Mobile (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.GET("/ap/customer/mobile/send-id/:mobile_number", h.SendCustomerIDByMobile).Name("Send Customer ID by Mobile (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.GET("/cg/customer/mobile/send-id/:mobile_number", h.SendCustomerIDByMobile).Name("Send Customer ID by Mobile (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.GET("/crm/customer/mobile/send-id/:mobile_number", h.SendCustomerIDByMobile).Name("Send Customer ID by Mobile (CRM)").
			Public(serverRoute.TokenNotRequired).
			RateLimit("5").
			DependsOn(port.SMSGateway(h.cfg)),
		serverRoute.POST("/customer/search", h.SearchCustomerForUI).Name("Search Customer by Criteria").UserId("user_id"), // UI shaping: customer_search_ui.go
		serverRoute.POST("/cp/customer/search", h.SearchCustomer).Name("Search Customer by Criteria (CP)").UserId("user_id"),
		serverRoute.POST("/ap/customer/search", h.SearchCustomer).Name("Search Customer by Criteria (AP)").UserId("user_id"),
		serverRoute.POST("/cg/customer/search", h.SearchCustomer).Name("Search Customer by Criteria (CG)").UserId("user_id"),
		serverRoute.POST("/crm/customer/search", h.SearchCustomer).Name("Search Customer by Criteria (CRM)").UserId("user_id"),
		serverRoute.GET("/customer/search/:request_id", h.GetCustomerByRequestID).Name("Get Customer by Request ID"),
		serverRoute.GET("/cp/customer/search/:request_id", h.GetCustomerByRequestID).Name("Get Customer by Request ID (CP)"),
		serverRoute.GET("/ap/customer/search/:request_id", h.GetCustomerByRequestID).Name("Get Customer by Request ID (AP)"),
		serverRoute.GET("/cg/customer/search/:request_id", h.GetCustomerByRequestID).Name("Get Customer by Request ID (CG)"),
	}
}

// GetMyPolicies is the "Get My Policies" aggregator.
//
// It queries the Policy Management service (POST /v1/common/policies/search)
// to fetch all policy numbers for the given customer_id, then fetches each
// policy's live details in parallel and returns a flattened list with
// server-computed premium arrears and bonus.
func (h *PolicyMappingHandler) GetMyPolicies(
	sctx *serverRoute.Context, req GetMyPoliciesRequest,
) (*resp.MyPoliciesResponse, error) {

	// 1. Check local customer repository (log info if not present in local CRM customer table).
	if _, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetMyPolicies: failed to fetch customer %d: %v", req.CustomerID, err)
			return nil, err
		}
		log.Info(sctx.Ctx, "GetMyPolicies: customer %d not found in local customer_master, proceeding with policy search", req.CustomerID)
	}

	baseURL := h.cfg.GetString("policymgmt.baseurl")
	timeout := h.cfg.GetDuration("policymgmt.timeout")
	httpClient := policyMgmtHTTPClient(timeout)

	// =========================================================================
	// PREVIOUS IMPLEMENTATION (Commented for reference):
	// Previously, policy numbers were fetched directly from the local database
	// table `customer_core.policy_customer_mapping`.
	//
	// mappings, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, req.CustomerID)
	// if err != nil {
	// 	log.Error(sctx.Ctx, "GetMyPolicies: failed to fetch mappings for %d: %v", req.CustomerID, err)
	// 	return nil, err
	// }
	// if len(mappings) == 0 {
	// 	return resp.NewMyPoliciesResponse(req.CustomerID, []resp.MyPolicyItem{}), nil
	// }
	// policyNumbers := make([]string, 0, len(mappings))
	// for _, m := range mappings {
	// 	policyNumbers = append(policyNumbers, m.PolicyNumber)
	// }
	// =========================================================================

	// 2. Fetch policies for customer from Policy Management search API
	// (POST $IMSPOLICYMGMT/common/policies/search)
	searchItems, err := SearchPoliciesByCustomerID(sctx.Ctx, httpClient, baseURL, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "GetMyPolicies: failed to search policies for customer %d: %v", req.CustomerID, err)
		// Fallback to local DB mapping if search fails
		mappings, dbErr := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, req.CustomerID)
		if dbErr != nil || len(mappings) == 0 {
			return resp.NewMyPoliciesResponse(req.CustomerID, []resp.MyPolicyItem{}), nil
		}
		for _, m := range mappings {
			searchItems = append(searchItems, PolicySearchItem{
				PolicyNumber:     m.PolicyNumber,
				CustomerID:       m.CustomerID,
				SumAssured:       m.SumAssured,
				CurrentPremium:   derefFloat(m.Premium),
				PolicyStatus:     m.PolicyStatus,
				BillingMethod:    deref(m.PaymentMode),
				BillingFrequency: deref(m.PaymentFrequency),
				MaturityDate:     m.MaturityDate,
			})
		}
	}

	if len(searchItems) == 0 {
		return resp.NewMyPoliciesResponse(req.CustomerID, []resp.MyPolicyItem{}), nil
	}

	policyNumbers := make([]string, 0, len(searchItems))
	for _, item := range searchItems {
		pn := strings.TrimSpace(item.PolicyNumber)
		if pn != "" {
			policyNumbers = append(policyNumbers, pn)
		}
	}

	// 3. Fan out to the Policy Management and Policy Services in parallel (tokens/CORS stay
	//    server-side).
	fetched := fetchPoliciesConcurrently(sctx.Ctx, httpClient, baseURL, policyNumbers)

	policyServicesBaseURL := h.cfg.GetString("policyservices.baseurl")
	policyServicesTimeout := h.cfg.GetDuration("policyservices.timeout")
	policyServicesClient := policyServicesHTTPClient(policyServicesTimeout)
	fetchedBonus := fetchPolicyServicesBonusConcurrently(sctx.Ctx, policyServicesClient, policyServicesBaseURL, policyNumbers)

	// 4. Merge live details with search data and compute arrears.
	now := time.Now()
	items := make([]resp.MyPolicyItem, 0, len(searchItems))
	for _, item := range searchItems {
		pn := strings.TrimSpace(item.PolicyNumber)
		items = append(items, buildMyPolicyItemFromSearch(item, fetched[pn], fetchedBonus[pn], now))
	}

	return resp.NewMyPoliciesResponse(req.CustomerID, items), nil
}

// buildMyPolicyItemFromSearch assembles a single flattened row from a PolicySearchItem,
// preferring live Policy Management data and falling back to search data when live details
// are unavailable.
func buildMyPolicyItemFromSearch(si PolicySearchItem, fr policyFetchResult, br policyServicesBonusFetchResult, now time.Time) resp.MyPolicyItem {
	item := resp.MyPolicyItem{
		CustomerID:       si.CustomerID,
		PolicyNumber:     si.PolicyNumber,
		SumAssured:       si.SumAssured,
		PremiumAmount:    si.CurrentPremium,
		PremiumFrequency: si.BillingFrequency,
		PolicyStatus:     si.PolicyStatus,
		PaymentMode:      si.BillingMethod,
		Source:           "search",
	}
	if si.MaturityDate != nil {
		item.MaturityDate = si.MaturityDate.Format("2006-01-02")
	}
	if si.BonusAccrued != nil {
		item.TotalBonusAccrued = *si.BonusAccrued
	}

	if br.Data != nil {
		item.TotalBonusAccrued = br.Data.TotalBonus
	}

	var (
		status     = item.PolicyStatus
		premium    = item.PremiumAmount
		paidToDate *time.Time
	)

	if fr.Details != nil {
		d := fr.Details
		item.Source = "live"
		if d.ProductType != "" {
			item.ProductType = d.ProductType
		}
		if d.SumAssured != 0 {
			item.SumAssured = d.SumAssured
		}
		if d.CurrentPremium != 0 {
			item.PremiumAmount = d.CurrentPremium
			premium = d.CurrentPremium
		}
		if d.BillingFrequency != "" {
			item.PremiumFrequency = d.BillingFrequency
		}
		if d.BillingMethod != "" {
			item.PaymentMode = d.BillingMethod
		}
		if d.CurrentStatus != "" {
			item.PolicyStatus = d.CurrentStatus
			status = d.CurrentStatus
		}
		if d.MaturityDate != nil {
			item.MaturityDate = d.MaturityDate.Format("2006-01-02")
		}
		paidToDate = d.PaidToDate
		if paidToDate != nil {
			item.PaidToDate = paidToDate.Format("2006-01-02")
		}
	} else {
		// Live fetch failed — arrears cannot be computed without a live
		// paid_to_date, so bill nothing and flag the row.
		if si.PremiumDueDate != nil {
			item.PremiumDueDate = si.PremiumDueDate.Format("2006-01-02")
		}
		item.Note = "live policy details unavailable; premium due not computed"
		return item
	}

	// Money math — server-side, from the live paid_to_date.
	// premium_due = months(this month end − paid_to_date) × premium
	months, dueAmount, dueDate := resp.ComputePremiumDue(status, paidToDate, premium, now)
	item.MonthsDue = months
	item.PremiumDueDate = dueDate
	item.RawPremiumDueAmount = dueAmount

	if months >= 2 && resp.IsBillableStatus(status) {
		item.PremiumDueAmount = fmt.Sprintf("%g + default", dueAmount)
		item.HasDefaultFee = true
	} else {
		item.PremiumDueAmount = dueAmount
	}

	if months == 0 && dueAmount == 0 {
		if paidToDate == nil {
			item.Note = "no paid_to_date on record; premium due not computed"
		} else {
			// Either not billable (VOID/lapsed) or nothing due yet.
			item.Note = "no premium arrears"
		}
	}

	return item
}

// GetPolicySummaryByPolicyNumber returns the policy summary for a single policy number,
// GetPolicySummaryByPolicyNumber returns the policy summary for a single policy number.
func (h *PolicyMappingHandler) GetPolicySummaryByPolicyNumber(
	sctx *serverRoute.Context, req GetPolicySummaryByPolicyNumberRequest,
) (*resp.SinglePolicySummaryResponse, error) {
	policyNumber := strings.TrimSpace(req.PolicyNumber)
	if policyNumber == "" {
		return nil, &apierrors.AppError{Code: 422, Message: "policy_number is required"}
	}

	// 1. Fetch policy mapping from DB
	var mapping domain.PolicyMapping

	m, err := h.policyRepo.GetPolicyCustomerMappingByPolicyNumber(sctx.Ctx, policyNumber)
	if err == nil && m != nil {
		mapping = *m
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Error(sctx.Ctx, "GetPolicySummaryByPolicyNumber: db error for %s: %v", policyNumber, err)
		return nil, err
	}

	// 2. Fan out to Policy Management service
	baseURL := h.cfg.GetString("policymgmt.baseurl")
	timeout := h.cfg.GetDuration("policymgmt.timeout")
	httpClient := policyMgmtHTTPClient(timeout)
	fetched := fetchPoliciesConcurrently(sctx.Ctx, httpClient, baseURL, []string{policyNumber})

	// If not found in DB mapping and live fetch returned nothing
	if mapping.PolicyNumber == "" && fetched[policyNumber].Details == nil {
		log.Error(sctx.Ctx, "GetPolicySummaryByPolicyNumber: policy not found: %s", policyNumber)
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("no policy number found: %s", policyNumber),
		}
	}

	if mapping.PolicyNumber == "" && fetched[policyNumber].Details != nil {
		mapping.PolicyNumber = policyNumber
		mapping.ProductType = &fetched[policyNumber].Details.ProductType
		mapping.PolicyStatus = fetched[policyNumber].Details.CurrentStatus
		mapping.SumAssured = fetched[policyNumber].Details.SumAssured
	}

	// 3. Fan out to Policy Services for bonus
	policyServicesBaseURL := h.cfg.GetString("policyservices.baseurl")
	policyServicesTimeout := h.cfg.GetDuration("policyservices.timeout")
	policyServicesClient := policyServicesHTTPClient(policyServicesTimeout)
	fetchedBonus := fetchPolicyServicesBonusConcurrently(sctx.Ctx, policyServicesClient, policyServicesBaseURL, []string{policyNumber})

	// 4. Merge live details with mapping data and compute arrears.
	now := time.Now()
	item := buildMyPolicyItem(mapping, fetched[policyNumber], fetchedBonus[policyNumber], now)

	return resp.NewSinglePolicySummaryResponse(item), nil
}

// buildMyPolicyItem assembles a single flattened row, preferring live Policy
// Management data and falling back to the cached mapping values when the live
// fetch failed (e.g. policy-number format mismatch → 404).
func buildMyPolicyItem(m domain.PolicyMapping, fr policyFetchResult, br policyServicesBonusFetchResult, now time.Time) resp.MyPolicyItem {
	// Seed with cached mapping values.
	item := resp.MyPolicyItem{
		CustomerID:       m.CustomerID,
		PolicyNumber:     m.PolicyNumber,
		ProductType:      deref(m.ProductType),
		ProductName:      deref(m.ProductName),
		ProductCategory:  deref(m.ProductCategory),
		SumAssured:       m.SumAssured,
		PremiumAmount:    derefFloat(m.Premium),
		PremiumFrequency: deref(m.PaymentFrequency),
		PolicyStatus:     m.PolicyStatus,
		PaymentMode:      deref(m.PaymentMode),
		Source:           "cached",
	}
	if m.MaturityDate != nil {
		item.MaturityDate = m.MaturityDate.Format("2006-01-02")
	}

	if br.Data != nil {
		item.TotalBonusAccrued = br.Data.TotalBonus
	}

	// Prefer live details for the authoritative fields when available.
	var (
		status     = item.PolicyStatus
		premium    = item.PremiumAmount
		paidToDate *time.Time
	)

	if fr.Details != nil {
		d := fr.Details
		item.Source = "live"
		if d.ProductType != "" {
			item.ProductType = d.ProductType
		}
		if d.SumAssured != 0 {
			item.SumAssured = d.SumAssured
		}
		if d.CurrentPremium != 0 {
			item.PremiumAmount = d.CurrentPremium
			premium = d.CurrentPremium
		}
		if d.BillingFrequency != "" {
			item.PremiumFrequency = d.BillingFrequency
		}
		if d.BillingMethod != "" {
			item.PaymentMode = d.BillingMethod
		}
		if d.CurrentStatus != "" {
			item.PolicyStatus = d.CurrentStatus
			status = d.CurrentStatus
		}
		if d.MaturityDate != nil {
			item.MaturityDate = d.MaturityDate.Format("2006-01-02")
		}
		paidToDate = d.PaidToDate
		if paidToDate != nil {
			item.PaidToDate = paidToDate.Format("2006-01-02")
		}
	} else {
		// Live fetch failed — arrears cannot be computed without a live
		// paid_to_date, so bill nothing and flag the row.
		item.Note = "live policy details unavailable; premium due not computed"
		return item
	}

	// Money math — server-side, from the live paid_to_date.
	// premium_due = months(this month end − paid_to_date) × premium
	months, dueAmount, dueDate := resp.ComputePremiumDue(status, paidToDate, premium, now)
	item.MonthsDue = months
	item.PremiumDueDate = dueDate
	item.RawPremiumDueAmount = dueAmount

	if months >= 2 && resp.IsBillableStatus(status) {
		item.PremiumDueAmount = fmt.Sprintf("%g + default", dueAmount)
		item.HasDefaultFee = true
	} else {
		item.PremiumDueAmount = dueAmount
	}

	if months == 0 && dueAmount == 0 {
		if paidToDate == nil {
			item.Note = "no paid_to_date on record; premium due not computed"
		} else {
			// Either not billable (VOID/lapsed) or nothing due yet.
			item.Note = "no premium arrears"
		}
	}

	return item
}

// deref returns the string value or "" for a nil pointer.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// derefFloat returns the float64 value or 0 for a nil pointer.
func derefFloat(f *float64) float64 {
	if f == nil {
		return 0
	}
	return *f
}

// GetCustomerProfile returns a profile summary for a customer: customer_id,
// name, email, mobile, registered_for_pli, total active policies and the
// aggregated sum assured. Email and mobile are only the contacts the customer
// registered with on the portal (is_customer_registered = TRUE).
func (h *PolicyMappingHandler) GetCustomerProfile(
	sctx *serverRoute.Context, req GetCustomerProfile,
) (*resp.CustomerProfileResponse, error) {

	start := time.Now()
	defer logSlowHandler(sctx.Ctx, "GetCustomerProfile", start)

	customer, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, req.CustomerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetCustomerProfile: customer not found: %d", req.CustomerID)
			return nil, &apierrors.AppError{
				Code:    422,
				Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID),
			}
		}
		log.Error(sctx.Ctx, "GetCustomerProfile: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	mappings, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "GetCustomerProfile: failed to fetch mappings for %d: %v", req.CustomerID, err)
		return nil, err
	}

	// Use the contacts the customer registered with on the portal when they
	// have completed Keycloak registration (is_keycloak_registered = TRUE).
	// Before registration is complete the flag is false and GetRegisteredMobileEmail
	// would return empty strings, so fall back to GetPrimaryMobileEmail instead.
	keycloakRegistered, kerr := h.custRepo.IsKeycloakRegistered(sctx.Ctx, req.CustomerID)
	if kerr != nil {
		log.Error(sctx.Ctx, "GetCustomerProfile: failed to check keycloak registration for %d: %v", req.CustomerID, kerr)
		return nil, kerr
	}

	var mobile, email string
	var cerr error
	if keycloakRegistered {
		mobile, email, cerr = h.custRepo.GetRegisteredMobileEmail(sctx.Ctx, req.CustomerID)
		if cerr != nil {
			log.Error(sctx.Ctx, "GetCustomerProfile: failed to fetch registered contacts for %d: %v", req.CustomerID, cerr)
			return nil, cerr
		}
	} else {
		mobile, email, cerr = h.custRepo.GetPrimaryMobileEmail(sctx.Ctx, req.CustomerID)
		if cerr != nil {
			log.Error(sctx.Ctx, "GetCustomerProfile: failed to fetch primary contacts for %d: %v", req.CustomerID, cerr)
			return nil, cerr
		}
	}
	customer.Mobile = mobile
	customer.Email = email

	return resp.NewCustomerProfileResponse(customer, mappings), nil
}

func (h *PolicyMappingHandler) RegisterPolicyCustomerMapping(
	sctx *serverRoute.Context,
	req RegisterPolicyCustomerMappingRequest,
) (*resp.PolicyCustomerMappingResponse, error) {

	failed := 0

	item := req.Mappings

	isActive := true
	if item.IsActive != nil {
		isActive = *item.IsActive
	}

	result := resp.PolicyCustomerMappingData{
		PolicyNumber:    item.PolicyNumber,
		CustomerID:      item.CustomerID,
		IsActive:        isActive,
		ProductType:     item.ProductType,
		ProductName:     item.ProductName,
		SumAssured:      item.SumAssured,
		Premium:         item.Premium,
		ProductCategory: item.ProductCategory,
	}

	// Validate customer exists
	if err := h.policyRepo.ValidateCustomerExists(sctx.Ctx, item.CustomerID); err != nil {
		log.Error(sctx.Ctx,
			"customer validation failed: %v", err,
		)

		result.Registered = false
		result.Error = err.Error()

		failed++

		return resp.NewPolicyCustomerMappingResponse([]resp.PolicyCustomerMappingData{result}, failed), nil
	}

	// Single DB input
	input := repo.PolicyMappingInput{
		PolicyNumber:     item.PolicyNumber,
		CustomerID:       item.CustomerID,
		IsActive:         isActive,
		ProductType:      item.ProductType,
		ProductName:      item.ProductName,
		SumAssured:       item.SumAssured,
		Premium:          item.Premium,
		PolicyStatus:     item.PolicyStatus,
		ProductCategory:  item.ProductCategory,
		MaturityDate:     resp.PtrToStr(item.MaturityDate),
		PaymentMode:      resp.PtrToStr(item.PaymentMode),
		PaymentFrequency: resp.PtrToStr(item.PaymentFrequency),
	}

	// Single upsert (NOT batch)
	if err := h.policyRepo.UpsertPolicyCustomerMapping(sctx.Ctx, input); err != nil {
		log.Error(sctx.Ctx,
			"upsert failed: %v", err,
		)

		result.Registered = false
		result.Error = err.Error()

		failed++

		return resp.NewPolicyCustomerMappingResponse([]resp.PolicyCustomerMappingData{result}, failed), nil
	}

	// Upsert Addresses
	if len(item.Addresses) > 0 {
		var addressInputs []dto.AddressInput
		for _, a := range item.Addresses {
			pincodeStr := ""
			switch v := a.Pincode.(type) {
			case float64:
				pincodeStr = strconv.FormatFloat(v, 'f', 0, 64)
			case string:
				pincodeStr = v
			}

			addressInputs = append(addressInputs, dto.AddressInput{
				AddressType: a.AddressType,
				Line1:       a.Line1,
				Line2:       a.Line2,
				Village:     a.Village,
				Mandal:      a.Mandal,
				City:        a.City,
				District:    a.District,
				State:       a.State,
				Country:     a.Country,
				PinCode:     pincodeStr,
			})
		}
		if err := h.addressRepo.UpdateByCustomerAndType(sctx.Ctx, item.CustomerID, addressInputs, "Policy Issue", 0); err != nil {
			log.Error(sctx.Ctx, "failed to upsert addresses for customer %d: %v", item.CustomerID, err)
		}
	}

	// Upsert Bank Accounts
	if len(item.BankAccounts) > 0 {
		existingBanks, _ := h.bankAccountRepo.Get(sctx.Ctx, strconv.FormatInt(item.CustomerID, 10), "")

		for _, ba := range item.BankAccounts {
			accNum := ba.AccountNumber
			if accNum == "" {
				accNum = ba.AccountNumberEncrypted
			}
			if accNum == "" {
				// If we only have masked number, we might skip insertion to canonical repo
				log.Info(sctx.Ctx, "Skipping bank account insertion for %d as account_number and account_number_encrypted are empty", item.CustomerID)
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
				err := h.bankAccountRepo.Update(sctx.Ctx, matchedBankID, fields)
				if err != nil {
					log.Error(sctx.Ctx, "failed to update bank account for customer %d: %v", item.CustomerID, err)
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
				err := h.bankAccountRepo.Create(sctx.Ctx, strconv.FormatInt(item.CustomerID, 10), baInput)
				if err != nil {
					log.Error(sctx.Ctx, "failed to insert bank account for customer %d: %v", item.CustomerID, err)
				}
			}
		}
	}

	// Upsert Employment
	if item.Employment != nil {
		emp := item.Employment
		empInput := dto.EmploymentInput{
			Occupation:          emp.Occupation,
			PAODDOCode:          emp.PAODDOCode,
			Organization:        emp.Organization,
			Designation:         emp.Designation,
			SuperiorDesignation: emp.SuperiorDesignation,
			MonthlyIncome:       emp.AnnualIncome / 12,
			AnnualIncome:        emp.AnnualIncome,
			Qualification:       emp.Qualification,
		}

		deactivateFields := map[string]interface{}{
			"is_active": false,
		}
		err := h.employmentRepo.Update(sctx.Ctx, item.CustomerID, deactivateFields)
		if err != nil && err.Error() != "CUSTOMER_NOT_FOUND" {
			log.Error(sctx.Ctx, "failed to deactivate existing employment for customer %d: %v", item.CustomerID, err)
		}

		err = h.employmentRepo.Create(sctx.Ctx, item.CustomerID, empInput, "Policy Issue", 0)
		if err != nil {
			log.Error(sctx.Ctx, "failed to create employment for customer %d: %v", item.CustomerID, err)
		}
	}

	result.Registered = true

	return resp.NewPolicyCustomerMappingResponse([]resp.PolicyCustomerMappingData{result}, failed), nil
}

func (h *PolicyMappingHandler) GetPolicyMappingDetails(sctx *serverRoute.Context, req GetPolicyCustomerMapping) (*resp.PolicyCustomerMappingDetailsResponse, error) {
	// Validate customer exists
	customer, err := h.custRepo.FindByCustomerID(sctx.Ctx, req.CustomerID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetPolicyMappingDetails: customer not found: %d", req.CustomerID)
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "GetPolicyMappingDetails: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}
	details, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, req.CustomerID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetPolicyMappingDetails: Policy Details not found for this customer: %d", req.CustomerID)
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "GetPolicyMappingDetails: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	var middleName string
	if customer.MiddleName != nil && *customer.MiddleName != "" {
		middleName = *customer.MiddleName
	}
	customerName := strings.Join(strings.Fields(customer.FirstName+" "+middleName+" "+customer.LastName), " ")

	resp := resp.NewPolicyCustomerMappingDetailsResponse(details, customerName)

	return resp, nil
}

// GetCustomerbyMobile fetches all customer details by mobile number
func (h *PolicyMappingHandler) GetCustomerbyMobile(sctx *serverRoute.Context, req GetCustomerIDByMobileUri) (*resp.PolicyCustomerMappingFullDetailsResponse, error) {

	// 1. get customer id by mobile number
	customerID, err := h.custRepo.GetCustomerIDByMobile(sctx.Ctx, req.MobileNumber)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetCustomerbyMobile: customer not found for mobile: %s", req.MobileNumber)
			return nil, &apierrors.AppError{
				Code:    404,
				Message: fmt.Sprintf("Customer not found for mobile number %s", req.MobileNumber),
			}
		}
		log.Error(sctx.Ctx, "GetCustomerbyMobile: failed to fetch customer ID by mobile %s: %v", req.MobileNumber, err)
		return nil, err
	}

	// 2. get customerdetails by FindByCustomerIDWithDetails
	customer, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, customerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetCustomerbyMobile: customer details not found: %d", customerID)
			return nil, &apierrors.AppError{
				Code:    422,
				Message: fmt.Sprintf("Customer ID %d was not found", customerID),
			}
		}
		log.Error(sctx.Ctx, "GetCustomerbyMobile: failed to fetch customer %d: %v", customerID, err)
		return nil, err
	}

	// 3. get policy details by GetPolicyCustomerMapping
	mappings, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, customerID)
	if err != nil {
		log.Error(sctx.Ctx, "GetCustomerbyMobile: failed to fetch mappings for %d: %v", customerID, err)
		return nil, err
	}

	var photoBase64 string
	var photoUploadSource string
	if h.docRepo != nil {
		photoBytes, source, err := h.docRepo.DownloadLatestCustomerPhoto(sctx.Ctx, customerID)
		if err == nil && len(photoBytes) > 0 {
			encoded := base64.StdEncoding.EncodeToString(photoBytes)
			photoBase64 = encoded
			if source != "" {
				photoUploadSource = source
			}
		} else if err != nil && err != pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetCustomerbyMobile: failed to download photo for %d: %v", customerID, err)
		}
	}

	return resp.NewPolicyCustomerMappingFullDetailsResponse(customer, mappings, photoBase64, photoUploadSource), nil
}

// SearchCustomer searches for customer and policy details by name+dob, mobile, aadhaar, pan, or email
func (h *PolicyMappingHandler) SearchCustomer(sctx *serverRoute.Context, req CustomerSearchRequest) (*resp.CustomerSearchListResponse, error) {
	log.Info(
		sctx.Ctx,
		"SearchCustomer: customer_id=%d mobile=%s email=%s pan=%s aadhaar=%s first_name=%s last_name=%s name=%s dob=%s",
		req.GetCustomerID(),
		req.GetMobile(),
		req.GetEmail(),
		req.GetPAN(),
		req.GetAadhaar(),
		req.GetFirstName(),
		req.GetLastName(),
		req.GetFullName(),
		req.GetDOB(),
	)

	criteria := repo.CustomerSearchCriteria{
		CustomerID: req.GetCustomerID(),
		Mobile:     req.GetMobile(),
		Email:      req.GetEmail(),
		PAN:        req.GetPAN(),
		Aadhaar:    req.GetAadhaar(),
		FirstName:  req.GetFirstName(),
		LastName:   req.GetLastName(),
		FullName:   req.GetFullName(),
		DOB:        req.GetDOB(),
	}

	customerIDs, err := h.custRepo.SearchCustomerIDs(sctx.Ctx, criteria)
	if err != nil {
		log.Error(sctx.Ctx, "SearchCustomer: failed to search customer IDs: %v", err)
		return nil, err
	}

	if len(customerIDs) == 0 {
		return nil, &apierrors.AppError{
			Code:    404,
			Message: "Customer not found matching the search criteria",
		}
	}

	results := make([]resp.PolicyCustomerMappingFullDetailsResult, 0, len(customerIDs))

	for _, customerID := range customerIDs {
		customer, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, customerID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			log.Error(sctx.Ctx, "SearchCustomer: failed to fetch customer %d: %v", customerID, err)
			continue
		}

		mappings, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, customerID)
		if err != nil {
			log.Error(sctx.Ctx, "SearchCustomer: failed to fetch mappings for %d: %v", customerID, err)
			mappings = nil
		}

		results = append(results, resp.BuildPolicyCustomerMappingFullDetailsResult(customer, mappings, "", ""))
	}

	if len(results) == 0 {
		return nil, &apierrors.AppError{
			Code:    404,
			Message: "Customer details not found matching the search criteria",
		}
	}

	return resp.NewCustomerSearchListResponse(results), nil
}

// SendCustomerIDByMobile sends the Customer ID to registered mobile and email and returns status message
func (h *PolicyMappingHandler) SendCustomerIDByMobile(sctx *serverRoute.Context, req GetCustomerIDByMobileUri) (*resp.CustomerSearchResponse, error) {

	// 1. get customer id by mobile number
	customerID, err := h.custRepo.GetCustomerIDByMobile(sctx.Ctx, req.MobileNumber)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "SendCustomerIDByMobile: customer not found for mobile: %s", req.MobileNumber)
			return nil, &apierrors.AppError{
				Code:    404,
				Message: fmt.Sprintf("Customer not found for mobile number %s", req.MobileNumber),
			}
		}
		log.Error(sctx.Ctx, "SendCustomerIDByMobile: failed to fetch customer ID by mobile %s: %v", req.MobileNumber, err)
		return nil, err
	}

	// 2. get customerdetails by FindByCustomerIDWithDetails
	customer, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, customerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "SendCustomerIDByMobile: customer details not found: %d", customerID)
			return nil, &apierrors.AppError{
				Code:    422,
				Message: fmt.Sprintf("Customer ID %d was not found", customerID),
			}
		}
		log.Error(sctx.Ctx, "SendCustomerIDByMobile: failed to fetch customer %d: %v", customerID, err)
		return nil, err
	}

	// 3. Send Customer ID through SMS
	customerName := customer.FirstName
	if customerName == "" {
		customerName = "Customer"
	}

	message := fmt.Sprintf(
		"Dear %s, thank you for choosing PLI/RPLI. Your Customer ID is %d. Please keep it safe for future reference and portal login - INDIAPOST",
		customerName,
		customerID,
	)

	smsErr := h.smsClient.SendSMS(
		sctx.Ctx,
		req.MobileNumber,
		message,
		constants.TemplateCustomerSearchSuccess,
	)

	// 4. Send Customer ID through Email if available
	var emailErr error

	if customer.Email != "" {

		subject := "PLI Customer ID"

		body := fmt.Sprintf(`
			<html>
				<body style="font-family: Arial, sans-serif; line-height: 1.6; color: #333;">
					<div style="max-width: 600px; margin: 0 auto; padding: 20px;">

						<h2 style="color: #2c3e50;">
							PLI Customer ID
						</h2>

						<p>Dear <strong>%s</strong>,</p>

						<p>
							Your PLI/RPLI Customer ID has been retrieved successfully.
						</p>

						<p>
							Please retain your
							<strong>Customer ID: %d</strong>
							for future reference and portal login.
						</p>

						<p>
							Thank you for choosing Postal Life Insurance.
						</p>

						<br>

						<p>
							Regards,<br>
							<strong>Postal Life Insurance</strong><br>
							Department of Posts
						</p>

						<hr>

						<p style="font-size:12px;color:#777;">
							This is a system-generated email. Please do not reply to this email.
						</p>

					</div>
				</body>
			</html>`,
			customerName,
			customerID,
		)

		emailErr = h.mailClient.SendMail(
			sctx.Ctx,
			customer.Email,
			subject,
			body,
		)

		if emailErr != nil {
			log.Error(
				sctx.Ctx,
				"SendCustomerIDByMobile: failed to send customer ID email. CustomerID: %d, Email: %s, Error: %v",
				customerID,
				customer.Email,
				emailErr,
			)
		} else {
			log.Info(
				sctx.Ctx,
				"SendCustomerIDByMobile: customer ID email sent successfully. CustomerID: %d, Email: %s",
				customerID,
				customer.Email,
			)
		}

	} else {
		log.Warn(
			sctx.Ctx,
			"No email address found. Skipping customer ID email. CustomerID: %d",
			customerID,
		)
	}
	emailAvailable := customer.Email != ""

	// 5. Return only status/message to UI
	if smsErr != nil {
		log.Error(
			sctx.Ctx,
			"SendCustomerIDByMobile: failed to send customer ID SMS. CustomerID: %d, Mobile: %s, Error: %v",
			customerID,
			req.MobileNumber,
			smsErr,
		)

		return &resp.CustomerSearchResponse{
			StatusCodeAndMessage: port.StatusCodeAndMessage{
				StatusCode: 500,
				Success:    false,
				Message:    "Failed to send Customer ID to your registered mobile number. Please try again.",
			},
		}, nil
	}

	if emailAvailable && emailErr != nil {
		return &resp.CustomerSearchResponse{
			StatusCodeAndMessage: port.StatusCodeAndMessage{
				StatusCode: 200,
				Success:    true,
				Message:    "Customer ID has been sent to your registered mobile number. Email delivery failed.",
			},
		}, nil
	}

	if emailAvailable {
		return &resp.CustomerSearchResponse{
			StatusCodeAndMessage: port.StatusCodeAndMessage{
				StatusCode: 200,
				Success:    true,
				Message:    "Customer ID has been sent to your registered mobile number and email address.",
			},
		}, nil
	}

	return &resp.CustomerSearchResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: 200,
			Success:    true,
			Message:    "Customer ID has been sent to your registered mobile number.",
		},
	}, nil
}

// GetCustomerByRequestID returns customer and policy details
// after successful OTP verification.
func (h *PolicyMappingHandler) GetCustomerByRequestID(
	sctx *serverRoute.Context,
	req GetCustomerByRequestURI,
) (*resp.PolicyCustomerMappingFullDetailsResponse, error) {

	log.Info(
		sctx.Ctx,
		"GetCustomerByRequestID: request=%s",
		req.RequestID,
	)

	//------------------------------------------------------------------
	// Step 1 : Fetch Service Request
	//------------------------------------------------------------------

	sr, err := h.srRepo.GetByID(
		sctx.Ctx,
		req.RequestID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{
				Code:    404,
				Message: "Request not found",
			}
		}

		log.Error(
			sctx.Ctx,
			"GetCustomerByRequestID: failed to fetch service request: %v",
			err,
		)

		return nil, err
	}

	//------------------------------------------------------------------
	// Step 2 : OTP Verification Completed?
	//------------------------------------------------------------------

	if sr.Status != constants.RequestStatusCompleted {

		return nil, &apierrors.AppError{
			Code:    403,
			Message: "OTP verification pending",
		}
	}

	// If sr.CustomerID <= 0 (e.g. mobile was searched but customer record does not exist in CRM)
	if sr.CustomerID <= 0 {
		return resp.NewPolicyCustomerMappingFullDetailsResponse(
			domain.CustomerWithContactAddress{},
			[]domain.PolicyMapping{},
			"",
			"",
		), nil
	}

	//------------------------------------------------------------------
	// Step 3 : Fetch Customer Details
	//------------------------------------------------------------------

	customer, err := h.custRepo.FindByCustomerIDWithDetails(
		sctx.Ctx,
		sr.CustomerID,
	)
	if err != nil {

		if errors.Is(err, pgx.ErrNoRows) {

			return nil, &apierrors.AppError{
				Code:    404,
				Message: "Customer not found",
			}
		}

		log.Error(
			sctx.Ctx,
			"GetCustomerByRequestID: failed to fetch customer: %v",
			err,
		)

		return nil, err
	}

	//------------------------------------------------------------------
	// Step 4 : Fetch Policy Mapping
	//------------------------------------------------------------------

	mappings, err := h.policyRepo.GetPolicyCustomerMapping(
		sctx.Ctx,
		sr.CustomerID,
	)
	if err != nil {

		log.Error(
			sctx.Ctx,
			"GetCustomerByRequestID: failed to fetch policy mapping: %v",
			err,
		)

		return nil, err
	}

	log.Info(
		sctx.Ctx,
		"GetCustomerByRequestID completed successfully. CustomerID=%d",
		sr.CustomerID,
	)

	return resp.NewPolicyCustomerMappingFullDetailsResponse(
		customer,
		mappings,
		"",
		"",
	), nil
}

// RequestCustomerSearchOTP handles POST /customer/search/mobile/request-otp.
// Creates a service request and sends OTP to the mobile number.
func (h *PolicyMappingHandler) RequestCustomerSearchOTP(
	sctx *serverRoute.Context,
	req RequestCustomerSearchOTPRequest,
) (*resp.RequestCustomerSearchOTPResponse, error) {

	log.Info(
		sctx.Ctx,
		"RequestCustomerSearchOTP: mobile=%s",
		req.MobileNumber,
	)

	//------------------------------------------------------------------
	// Step 1 : Get Customer ID by Mobile (Optional)
	//------------------------------------------------------------------
	var (
		customerID    int64
		customerIDPtr *int64
		customer      domain.CustomerWithContactAddress
	)

	customer.Mobile = req.MobileNumber
	customer.FirstName = "Customer"

	cid, err := h.custRepo.GetCustomerIDByMobile(
		sctx.Ctx,
		req.MobileNumber,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "no rows") {
			log.Info(
				sctx.Ctx,
				"RequestCustomerSearchOTP: customer not found in DB for mobile=%s, proceeding without customer_id",
				req.MobileNumber,
			)
		} else {
			log.Error(
				sctx.Ctx,
				"RequestCustomerSearchOTP: failed to fetch customer by mobile: %v",
				err,
			)
			return nil, err
		}
	} else {
		customerID = cid
		customerIDPtr = &cid

		//------------------------------------------------------------------
		// Step 2 : Fetch Customer Details
		//------------------------------------------------------------------
		custDetails, err := h.custRepo.FindByCustomerIDWithDetails(
			sctx.Ctx,
			customerID,
		)
		if err != nil {
			log.Warn(
				sctx.Ctx,
				"RequestCustomerSearchOTP: failed to fetch customer details for ID=%d: %v",
				customerID,
				err,
			)
			customer.CustomerID = customerID
		} else {
			customer = custDetails
		}

		//------------------------------------------------------------------
		// Step 3 : Reuse Pending Request (resend OTP instead of blocking)
		//------------------------------------------------------------------
		existingSR, err := h.srRepo.GetPendingCustomerSearch(
			sctx.Ctx,
			customerID,
		)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && !strings.Contains(err.Error(), "no rows") {
			log.Error(
				sctx.Ctx,
				"RequestCustomerSearchOTP: pending request lookup failed: %v",
				err,
			)
			return nil, err
		}

		if existingSR != nil {
			log.Info(
				sctx.Ctx,
				"RequestCustomerSearchOTP: reusing pending request %s (ticket=%s) for customer=%d, resending OTP",
				existingSR.RequestID,
				existingSR.TicketNumber,
				customerID,
			)

			otpResult, err := h.sendCustomerSearchOTP(
				sctx,
				existingSR,
				customer,
			)
			if err != nil {
				return nil, err
			}

			return &resp.RequestCustomerSearchOTPResponse{
				RequestID:      existingSR.RequestID,
				TicketNumber:   existingSR.TicketNumber,
				OTPReferenceID: otpResult.OTPReferenceID,
				CustomerID:     customerIDPtr,
				ExpiresAt:      otpResult.ExpiresAt,
			}, nil
		}
	}

	//------------------------------------------------------------------
	// Step 4 : Generate Ticket Number
	//------------------------------------------------------------------
	ticketNumber, err := h.srRepo.GenerateTicketNumber(
		sctx.Ctx,
		constants.RequestTypeCustomerSearch,
	)
	if err != nil {
		log.Error(
			sctx.Ctx,
			"RequestCustomerSearchOTP: ticket generation failed: %v",
			err,
		)
		return nil, err
	}

	customerIDStr := strconv.FormatInt(customerID, 10)

	//------------------------------------------------------------------
	// Step 5 : Create Service Request
	//------------------------------------------------------------------
	sr := domain.ServiceRequest{
		RequestID:    uuid.New().String(),
		CustomerID:   customerID,
		RequestType:  constants.RequestTypeCustomerSearch,
		TicketNumber: ticketNumber,
		AuthMethod:   "OTP",
		Status:       "CREATED",
		Channel:      "Portal",
		InitiatedBy:  customerID,
		CreatedBy:    customerIDStr,
	}

	audit := domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     sr.RequestID,
		ActionType:    "CREATED",
		NewValueJSON:  fmt.Sprintf(`{"ticket_number":"%s"}`, ticketNumber),
		PerformedByID: customerIDStr,
		Notes:         strPtr("Customer search request created"),
	}

	if err := h.srRepo.Create(
		sctx.Ctx,
		&sr,
		&audit,
	); err != nil {
		log.Error(
			sctx.Ctx,
			"RequestCustomerSearchOTP: failed to create service request: %v",
			err,
		)
		return nil, err
	}

	//------------------------------------------------------------------
	// Step 6 : Generate & Send OTP
	//------------------------------------------------------------------
	otpResult, err := h.sendCustomerSearchOTP(
		sctx,
		&sr,
		customer,
	)
	if err != nil {
		return nil, err
	}

	log.Info(
		sctx.Ctx,
		"RequestCustomerSearchOTP: OTP sent successfully RequestID=%s",
		sr.RequestID,
	)

	return &resp.RequestCustomerSearchOTPResponse{
		RequestID:      sr.RequestID,
		TicketNumber:   sr.TicketNumber,
		OTPReferenceID: otpResult.OTPReferenceID,
		CustomerID:     customerIDPtr,
		ExpiresAt:      otpResult.ExpiresAt,
	}, nil
}

// sendCustomerSearchOTP generates a fresh OTP, stores its hash,
// and sends it to the customer's registered mobile number.
func (h *PolicyMappingHandler) sendCustomerSearchOTP(
	sctx *serverRoute.Context,
	sr *domain.ServiceRequest,
	customer domain.CustomerWithContactAddress,
) (*resp.RequestCustomerSearchOTPResult, error) {

	log.Info(
		sctx.Ctx,
		"sendCustomerSearchOTP: request=%s customer=%d",
		sr.RequestID,
		customer.CustomerID,
	)

	// First name only: the DLT template's {#var#} slot is length-limited
	// (30 chars), and a full first+middle+last name can exceed it, which makes
	// the gateway/operator drop the SMS.
	customerName := customer.FirstName
	if customerName == "" {
		customerName = "Customer"
	}

	if customer.Mobile == "" {
		return nil, fmt.Errorf("registered mobile number not found")
	}

	otpHandler := &OtpHandler{
		otpRepo: h.otpRepo,
	}

	otpRecord, otp, err := otpHandler.createOTP(
		sctx,
		sr.RequestID,
		customer.CustomerID,
		constants.OTPDeliverySMS,
		constants.OTPPurposeCustomerSearch,
		&customer.Mobile,
		nil,
	)
	if err != nil {
		return nil, err
	}

	//------------------------------------------------------------------
	// Send SMS
	//------------------------------------------------------------------

	templateID := constants.TemplateBimaSewaRegistrationOTP
	if constants.TemplateCustomerSearchOTP != "" && constants.TemplateCustomerSearchOTP != constants.TemplatePlaceholder {
		templateID = constants.TemplateCustomerSearchOTP
	}

	message := fmt.Sprintf(
		"Dear %s, OTP to complete your registration on BIMA SEWA PORTAL is %s. OTP is valid for 15 minutes. Please do not share it with anyone - INDIAPOST",
		customerName,
		otp,
	)

	// The OTP is useless if it never reaches the customer, so an SMS failure
	// is returned to the caller instead of being logged and reported as sent
	// (the portal would otherwise show "OTP sent" for an SMS that never left).
	if h.smsClient == nil {
		log.Error(
			sctx.Ctx,
			"sendCustomerSearchOTP: SMS client not configured. RequestID=%s Mobile=%s",
			sr.RequestID,
			customer.Mobile,
		)
		return nil, &apierrors.AppError{
			Code:    503,
			Message: "OTP service is currently unavailable. Please try again later.",
		}
	}

	if err := h.smsClient.SendSMS(
		sctx.Ctx,
		customer.Mobile,
		message,
		templateID,
	); err != nil {
		log.Error(
			sctx.Ctx,
			"sendCustomerSearchOTP: failed to send OTP SMS. RequestID=%s OTPID=%s Mobile=%s Error: %v",
			sr.RequestID,
			otpRecord.OTPID,
			customer.Mobile,
			err,
		)
		return nil, &apierrors.AppError{
			Code:    502,
			Message: "We could not send the OTP to your mobile number. Please try again.",
		}
	}

	log.Info(
		sctx.Ctx,
		"Customer Search OTP sent successfully. RequestID=%s OTPID=%s Mobile=%s",
		sr.RequestID,
		otpRecord.OTPID,
		customer.Mobile,
	)

	return &resp.RequestCustomerSearchOTPResult{
		OTPReferenceID: otpRecord.OTPID,
		ExpiresAt:      otpRecord.ExpiresAt,
	}, nil
}

func getFullName(customer domain.CustomerWithContactAddress) string {
	name := customer.FirstName
	if name == "" {
		name = "Customer"
	}

	if customer.MiddleName != "" {
		name += " " + customer.MiddleName
	}

	if customer.LastName != "" {
		name += " " + customer.LastName
	}

	return name
}

// VerifyCustomerSearchOTP handles POST /customer/search/mobile/verify-otp.
// Verifies the submitted OTP, marks it as verified, completes the service
// request and sends the Customer ID notification SMS.
func (h *PolicyMappingHandler) VerifyCustomerSearchOTP(
	sctx *serverRoute.Context,
	req VerifyCustomerSearchOTPRequest,
) (*resp.VerifyCustomerSearchOTPResponse, error) {

	log.Info(
		sctx.Ctx,
		"VerifyCustomerSearchOTP: request=%s",
		req.RequestID,
	)

	//------------------------------------------------------------------
	// Step 1 : Fetch Service Request
	//------------------------------------------------------------------

	sr, err := h.srRepo.GetByID(
		sctx.Ctx,
		req.RequestID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "no rows") {
			return nil, &apierrors.AppError{
				Code:    404,
				Message: "Request not found",
			}
		}

		log.Error(
			sctx.Ctx,
			"GetCustomerByRequestID: failed to fetch service request: %v",
			err,
		)

		return nil, err
	}

	//------------------------------------------------------------------
	// Step 2 : Get Active OTP
	//------------------------------------------------------------------

	otpRecord, err := h.otpRepo.GetActiveOTP(
		sctx.Ctx,
		req.RequestID,
		sr.RequestType,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || strings.Contains(err.Error(), "no rows") {
			return nil, &apierrors.AppError{
				Code:    422,
				Message: "active OTP not found or already verified",
			}
		}
		return nil, err
	}

	//------------------------------------------------------------------
	// Step 3 : Validate OTP Expiry
	//------------------------------------------------------------------

	if time.Now().After(otpRecord.ExpiresAt) {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "OTP has expired",
		}
	}

	//------------------------------------------------------------------
	// Step 4 : Validate Maximum Attempts
	//------------------------------------------------------------------

	if otpRecord.Attempts >= otpRecord.MaxAttempts {

		_ = h.otpRepo.MarkUsed(
			sctx.Ctx,
			otpRecord.OTPID,
		)

		return nil, &apierrors.AppError{
			Code:    422,
			Message: "Maximum OTP attempts exceeded",
		}
	}

	//------------------------------------------------------------------
	// Step 5 : Verify OTP
	//------------------------------------------------------------------

	if !utils.CompareOTP(
		req.OTP,
		otpRecord.OTPHash,
	) {

		_ = h.otpRepo.IncrementAttempts(
			sctx.Ctx,
			otpRecord.OTPID,
		)

		// This wrong attempt reached the limit.
		if otpRecord.Attempts+1 >= otpRecord.MaxAttempts {

			_ = h.otpRepo.MarkUsed(
				sctx.Ctx,
				otpRecord.OTPID,
			)

			return nil, &apierrors.AppError{
				Code:    422,
				Message: "Maximum OTP attempts exceeded",
			}
		}

		return nil, &apierrors.AppError{
			Code:    422,
			Message: "Invalid OTP",
		}
	}

	//------------------------------------------------------------------
	// Step 6 : Mark OTP Verified
	//------------------------------------------------------------------

	if err := h.otpRepo.MarkVerified(
		sctx.Ctx,
		otpRecord.OTPID,
	); err != nil {
		return nil, err
	}

	//------------------------------------------------------------------
	// Step 7 : Complete Service Request
	//------------------------------------------------------------------

	updatedBy := strconv.FormatInt(otpRecord.CustomerID, 10)

	transition := &domain.StatusTransitionHistory{
		TransitionID:   uuid.New().String(),
		RequestID:      req.RequestID,
		FromStatus:     strPtr(constants.RequestStatusCreated),
		ToStatus:       constants.RequestStatusCompleted,
		TransitionedBy: updatedBy,
	}

	channel := "Portal"

	audit := &domain.AuditLog{
		AuditID:       uuid.New().String(),
		RequestID:     req.RequestID,
		ActionType:    "STATUS_CHANGE",
		OldValue:      strPtr(`{"status":"CREATED"}`),
		NewValueJSON:  `{"status":"COMPLETED"}`,
		PerformedByID: updatedBy,
		Channel:       &channel,
		Notes:         strPtr("Customer search OTP verified successfully"),
	}

	_, err = h.srRepo.UpdateStatus(
		sctx.Ctx,
		req.RequestID,
		"COMPLETED",
		&updatedBy,
		nil,
		transition,
		audit,
	)
	if err != nil {
		log.Error(
			sctx.Ctx,
			"VerifyCustomerSearchOTP: failed to update service request: %v",
			err,
		)
		return nil, err
	}

	//------------------------------------------------------------------
	// Step 8 : Send Customer ID Notification SMS (if customer exists)
	//------------------------------------------------------------------

	var customerIDPtr *int64
	if otpRecord.CustomerID > 0 {
		customerIDPtr = &otpRecord.CustomerID

		if err := h.SendCustomerIDNotification(
			sctx.Ctx,
			otpRecord.CustomerID,
		); err != nil {
			// SMS failure should not fail the OTP verification.
			log.Warn(
				sctx.Ctx,
				"VerifyCustomerSearchOTP: failed to send Customer ID SMS: %v",
				err,
			)
		}
	}

	log.Info(
		sctx.Ctx,
		"VerifyCustomerSearchOTP completed successfully. RequestID=%s",
		req.RequestID,
	)

	return &resp.VerifyCustomerSearchOTPResponse{
		RequestID:  req.RequestID,
		CustomerID: customerIDPtr,
		Verified:   true,
		Message:    "OTP verified successfully",
	}, nil
}

// SendCustomerIDNotification sends the Customer ID to the customer's
// registered mobile number after successful OTP verification.
func (h *PolicyMappingHandler) SendCustomerIDNotification(
	ctx context.Context,
	customerID int64,
) error {

	log.Info(
		ctx,
		"SendCustomerIDNotification: customerID=%d",
		customerID,
	)

	//------------------------------------------------------------------
	// Step 1 : Fetch Customer Details
	//------------------------------------------------------------------

	customer, err := h.custRepo.FindByCustomerIDWithDetails(
		ctx,
		customerID,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Customer %d not found or not active", customerID)}
		}
		return fmt.Errorf(
			"fetch customer details: %w",
			err,
		)
	}

	if customer.Mobile == "" {
		return fmt.Errorf(
			"registered mobile number not available",
		)
	}

	//------------------------------------------------------------------
	// Step 2 : Prepare SMS
	//------------------------------------------------------------------

	customerName := getFullName(customer)

	message := fmt.Sprintf(
		"Dear %s, thank you for choosing PLI/RPLI. Your Customer ID is %d. Please keep it safe for future reference and portal login - INDIAPOST",
		customerName,
		customer.CustomerID,
	)

	//------------------------------------------------------------------
	// Step 3 : Send SMS
	//------------------------------------------------------------------

	if err := h.smsClient.SendSMS(
		ctx,
		customer.Mobile,
		message,
		constants.TemplateCustomerSearchSuccess,
	); err != nil {
		return fmt.Errorf(
			"send customer ID SMS: %w",
			err,
		)
	}

	log.Info(
		ctx,
		"Customer ID notification sent successfully. CustomerID=%d",
		customer.CustomerID,
	)

	return nil
}

func (h *PolicyMappingHandler) GetCustomerByPolicyNumber(
	sctx *serverRoute.Context,
	req GetCustomerByPolicyNumber,
) (*resp.CustomerByPolicyResponse, error) {
	details, err := h.policyRepo.GetCustomerByPolicyNumber(sctx.Ctx, req.PolicyNumber)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetCustomerByPolicyNumber: policy not found: %s", req.PolicyNumber)
			return nil, &apierrors.AppError{
				Code:    422,
				Message: fmt.Sprintf("Policy number %s not found", req.PolicyNumber),
			}
		}
		log.Error(sctx.Ctx, "GetCustomerByPolicyNumber: failed to fetch policy %s: %v", req.PolicyNumber, err)
		return nil, err
	}

	return resp.NewCustomerByPolicyResponse(*details), nil
}

// handler/policy_mapping.go

// Existing GetPolicyMappingDetails stays exactly as you have it.

// fetchCustomerAndMappings retrieves active customer details and their active policy mappings from the local database.
func (h *PolicyMappingHandler) fetchCustomerAndMappings(
	ctx context.Context, customerID int64,
) (domain.CustomerWithContactAddress, []domain.PolicyMapping, error) {
	return h.fetchCustomerAndMappingsWithOptions(ctx, customerID, true)
}

func (h *PolicyMappingHandler) fetchCustomerAndMappingsWithOptions(
	ctx context.Context, customerID int64, activeOnly bool,
) (domain.CustomerWithContactAddress, []domain.PolicyMapping, error) {
	var (
		customer domain.CustomerWithContactAddress
		err      error
	)
	if activeOnly {
		customer, err = h.custRepo.FindByCustomerIDWithDetails(ctx, customerID)
	} else {
		customer, err = h.custRepo.FindByCustomerIDWithDetailsAnyStatus(ctx, customerID)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return customer, nil, &apierrors.AppError{
				Code:    422,
				Message: fmt.Sprintf("Customer ID %d was not found", customerID),
			}
		}
		return customer, nil, err
	}

	var mappings []domain.PolicyMapping
	if activeOnly {
		mappings, err = h.policyRepo.GetPolicyCustomerMapping(ctx, customerID)
	} else {
		mappings, err = h.policyRepo.GetAllPolicyCustomerMapping(ctx, customerID)
	}
	if err != nil {
		return customer, nil, err
	}

	return customer, mappings, nil
}

// GetPolicyMappingDetailsWithCustomerInfo fetches customer details and policy mappings
// WITHOUT calling ECMS (fast, lightweight, decoupled from ECMS availability).
func (h *PolicyMappingHandler) GetPolicyMappingDetailsWithCustomerInfo(
	sctx *serverRoute.Context, req GetPolicyCustomerMappingWithDetails,
) (*resp.PolicyCustomerMappingFullDetailsResponse, error) {

	start := time.Now()
	defer logSlowHandler(sctx.Ctx, "GetPolicyMappingDetailsWithCustomerInfo", start)

	customer, mappings, err := h.fetchCustomerAndMappings(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "GetPolicyMappingDetailsWithCustomerInfo: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	return resp.NewPolicyCustomerMappingFullDetailsResponse(customer, mappings, "", ""), nil
}

// GetPolicyMappingDetailsWithCustomerInfoAll fetches customer details (regardless of customer_status:
// ACTIVE, INACTIVE, CLOSED, etc.) and all associated policy mappings (active and inactive)
// WITHOUT calling ECMS (no photo).
func (h *PolicyMappingHandler) GetPolicyMappingDetailsWithCustomerInfoAll(
	sctx *serverRoute.Context, req GetPolicyCustomerMappingWithDetails,
) (*resp.PolicyCustomerMappingFullDetailsResponse, error) {

	start := time.Now()
	defer logSlowHandler(sctx.Ctx, "GetPolicyMappingDetailsWithCustomerInfoAll", start)

	customer, mappings, err := h.fetchCustomerAndMappingsWithOptions(sctx.Ctx, req.CustomerID, false)
	if err != nil {
		log.Error(sctx.Ctx, "GetPolicyMappingDetailsWithCustomerInfoAll: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	return resp.NewPolicyCustomerMappingFullDetailsResponse(customer, mappings, "", ""), nil
}

// GetPolicyMappingDetailsWithCustomerInfoAndECMS fetches customer details, policy mappings,
// AND additionally downloads the latest active photo from ECMS/MinIO.
func (h *PolicyMappingHandler) GetPolicyMappingDetailsWithCustomerInfoAndECMS(
	sctx *serverRoute.Context, req GetPolicyCustomerMappingWithDetails,
) (*resp.PolicyCustomerMappingFullDetailsResponse, error) {

	start := time.Now()
	defer logSlowHandler(sctx.Ctx, "GetPolicyMappingDetailsWithCustomerInfoAndECMS", start)

	customer, mappings, err := h.fetchCustomerAndMappings(sctx.Ctx, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "GetPolicyMappingDetailsWithCustomerInfoAndECMS: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	var photoBase64 string
	var photoUploadSource string
	if h.docRepo != nil {
		// The photo is optional; bound the ECMS/MinIO fetch so a slow storage
		// backend cannot stall the whole details call until the gateway drops it.
		photoCtx, cancelPhoto := context.WithTimeout(sctx.Ctx, 5*time.Second)
		photoBytes, source, err := h.docRepo.DownloadLatestCustomerPhoto(photoCtx, req.CustomerID)
		cancelPhoto()
		if err == nil && len(photoBytes) > 0 {
			encoded := base64.StdEncoding.EncodeToString(photoBytes)
			photoBase64 = encoded
			if source != "" {
				photoUploadSource = source
			}
		} else if err != nil && err != pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetPolicyMappingDetailsWithCustomerInfoAndECMS: failed to download photo for %d: %v", req.CustomerID, err)
		}
	}

	return resp.NewPolicyCustomerMappingFullDetailsResponse(customer, mappings, photoBase64, photoUploadSource), nil
}

func (h *PolicyMappingHandler) UpdatePolicy(
	sctx *serverRoute.Context,
	req PolicyCustomerMappingFullItem,
) (*resp.PolicyMappingUpdateResponse, error) {

	_, err := h.policyRepo.GetPolicyCustomerMapping(sctx.Ctx, req.CustomerID)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetPolicyMappingDetails: Policy Details not found for this customer: %d", req.CustomerID)
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("Customer ID %d was not found", req.CustomerID)}
		}
		log.Error(sctx.Ctx, "GetPolicyMappingDetails: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	input := workflows.PolicyMappingUpdateWorkflowInput{
		PolicyNumber:     req.PolicyNumber,
		CustomerID:       req.CustomerID,
		IsActive:         req.IsActive,
		ProductType:      req.ProductType,
		ProductName:      req.ProductName,
		SumAssured:       req.SumAssured,
		Premium:          req.Premium,
		PolicyStatus:     req.PolicyStatus,
		MaturityDate:     req.MaturityDate,
		OldCustomerID:    req.CustomerID,
		PaymentMode:      req.PaymentMode,
		PaymentFrequency: req.PaymentFrequency,
		Signal:           req.Signal,
	}

	if err := h.tc.SignalWorkflow(
		sctx.Ctx,
		"policy-mapping-workflow",
		"",
		"policy_mapping_update_signal",
		input,
	); err != nil {
		return nil, err
	}

	return resp.NewPolicyMappingUpdateResponse(
		input.CustomerID,
		input.PolicyNumber,
	), nil
}
