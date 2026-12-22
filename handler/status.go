// Package handler provides HTTP handlers for the Customer NFS service.
// Phase: Phase 3 — Supporting Endpoints
// Handler: StatusHandler — covers ST-001..005
//
// ST-001: GET /nfs/requests/:request_id                   — full detail
// ST-002: GET /nfs/requests/:request_id/timeline          — audit log
// ST-003: GET /nfs/requests/:request_id/receipt           — PDF (binary)
// ST-004: GET /nfs/customers/:customer_id/requests        — paginated list
// ST-005: GET /nfs/requests/:request_id/documents         — document list
package handler

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"customer-service/core/constants"
	"customer-service/core/domain"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
)

// StatusHandler handles HTTP endpoints for request status and tracking.
// FR-NFS-006 (Status visibility), FR-NFS-008 (Audit trail), FR-NFS-009 (Receipt).
type StatusHandler struct {
	*serverHandler.Base

	srRepo      *repo.ServiceRequestRepository
	addrRepo    *repo.AddressChangeRepository
	nameRepo    *repo.NameChangeRepository
	mobRepo     *repo.MobileChangeRepository
	emailRepo   *repo.EmailChangeRepository
	docRepo     *repo.DocumentUploadRepository
	auditRepo   *repo.AuditLogRepository
	custRepo    *repo.CustomerRepository
	bankRepo    *repo.BankDetailChangeRepository
	mergeRepo   *repo.MergeRepository
	form121Repo *repo.Form121Repository
	panRepo     *repo.PANChangeRepository
	cfg         *config.Config
}

// NewStatusHandler constructs the handler and wires dependencies via Uber FX.
func NewStatusHandler(
	srRepo *repo.ServiceRequestRepository,
	addrRepo *repo.AddressChangeRepository,
	nameRepo *repo.NameChangeRepository,
	mobRepo *repo.MobileChangeRepository,
	emailRepo *repo.EmailChangeRepository,
	docRepo *repo.DocumentUploadRepository,
	auditRepo *repo.AuditLogRepository,
	custRepo *repo.CustomerRepository,
	bankRepo *repo.BankDetailChangeRepository,
	mergeRepo *repo.MergeRepository,
	form121Repo *repo.Form121Repository,
	panRepo *repo.PANChangeRepository,
	cfg *config.Config,
) *StatusHandler {
	base := serverHandler.New("Status").
		SetPrefix("/v1").
		AddPrefix("")
	return &StatusHandler{
		Base:        base,
		srRepo:      srRepo,
		addrRepo:    addrRepo,
		nameRepo:    nameRepo,
		mobRepo:     mobRepo,
		emailRepo:   emailRepo,
		docRepo:     docRepo,
		auditRepo:   auditRepo,
		custRepo:    custRepo,
		bankRepo:    bankRepo,
		mergeRepo:   mergeRepo,
		form121Repo: form121Repo,
		panRepo:     panRepo,
		cfg:         cfg,
	}
}

// Routes registers all status and tracking HTTP routes.
func (h *StatusHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.GET("/customer/:customer_id", h.GetCustomerbyID).Name("Get Customer by ID"),
		serverRoute.GET("/cp/customer/:customer_id", h.GetCustomerbyID).Name("Get Customer by ID (CP)"),
		serverRoute.GET("/ap/customer/:customer_id", h.GetCustomerbyID).Name("Get Customer by ID (AP)"),
		serverRoute.GET("/cg/customer/:customer_id", h.GetCustomerbyID).Name("Get Customer by ID (CG)"),
		serverRoute.GET("/customer/:customer_id/requests", h.ListCustomerRequests).Name("List Customer Requests"),
		serverRoute.GET("/cp/customer/:customer_id/requests", h.ListCustomerRequests).Name("List Customer Requests (CP)"),
		serverRoute.GET("/ap/customer/:customer_id/requests", h.ListCustomerRequests).Name("List Customer Requests (AP)"),
		serverRoute.GET("/cg/customer/:customer_id/requests", h.ListCustomerRequests).Name("List Customer Requests (CG)"),
		serverRoute.GET("/customer/policy/:policy_number/requests", h.ListPolicyRequests).Name("List Policy Requests"),
		serverRoute.GET("/cp/customer/policy/:policy_number/requests", h.ListPolicyRequests).Name("List Policy Requests (CP)"),
		serverRoute.GET("/ap/customer/policy/:policy_number/requests", h.ListPolicyRequests).Name("List Policy Requests (AP)"),
		serverRoute.GET("/cg/customer/policy/:policy_number/requests", h.ListPolicyRequests).Name("List Policy Requests (CG)"),
		serverRoute.GET("/office/:office_id/requests", h.ListOfficeRequests).Name("List Office Requests"),
		serverRoute.GET("/cp/office/:office_id/requests", h.ListOfficeRequests).Name("List Office Requests (CP)"),
		serverRoute.GET("/ap/office/:office_id/requests", h.ListOfficeRequests).Name("List Office Requests (AP)"),
		serverRoute.GET("/cg/office/:office_id/requests", h.ListOfficeRequests).Name("List Office Requests (CG)"),
		serverRoute.GET("/ho-office/:ho_office_id/requests", h.ListHOOfficeRequests).Name("List HO Office Requests"),
		serverRoute.GET("/cp/ho-office/:ho_office_id/requests", h.ListHOOfficeRequests).Name("List HO Office Requests (CP)"),
		serverRoute.GET("/ap/ho-office/:ho_office_id/requests", h.ListHOOfficeRequests).Name("List HO Office Requests (AP)"),
		serverRoute.GET("/cg/ho-office/:ho_office_id/requests", h.ListHOOfficeRequests).Name("List HO Office Requests (CG)"),
		serverRoute.POST("/ho-office/requests", h.FetchHOOfficeRequestsByRole).Name("List HO Office Requests By Role").UserId("user_id"),
		serverRoute.POST("/cp/ho-office/requests", h.FetchHOOfficeRequestsByRole).Name("List HO Office Requests By Role (CP)").UserId("user_id"),
		serverRoute.POST("/ap/ho-office/requests", h.FetchHOOfficeRequestsByRole).Name("List HO Office Requests By Role (AP)").UserId("user_id"),
		serverRoute.POST("/cg/ho-office/requests", h.FetchHOOfficeRequestsByRole).Name("List HO Office Requests By Role (CG)").UserId("user_id"),
		serverRoute.GET("/customer/requests/:request_id", h.GetRequestDetail).Name("Get Request Detail"),
		serverRoute.GET("/cp/customer/requests/:request_id", h.GetRequestDetail).Name("Get Request Detail (CP)"),
		serverRoute.GET("/ap/customer/requests/:request_id", h.GetRequestDetail).Name("Get Request Detail (AP)"),
		serverRoute.GET("/cg/customer/requests/:request_id", h.GetRequestDetail).Name("Get Request Detail (CG)"),
		serverRoute.GET("/customer/requests/:request_id/timeline", h.GetTimeline).Name("Get Request Timeline"),
		serverRoute.GET("/cp/customer/requests/:request_id/timeline", h.GetTimeline).Name("Get Request Timeline (CP)"),
		serverRoute.GET("/ap/customer/requests/:request_id/timeline", h.GetTimeline).Name("Get Request Timeline (AP)"),
		serverRoute.GET("/cg/customer/requests/:request_id/timeline", h.GetTimeline).Name("Get Request Timeline (CG)"),
		serverRoute.GET("/customer/requests/:request_id/receipt", h.GetReceipt).Name("Get Receipt PDF"),
		serverRoute.GET("/cp/customer/requests/:request_id/receipt", h.GetReceipt).Name("Get Receipt PDF (CP)"),
		serverRoute.GET("/ap/customer/requests/:request_id/receipt", h.GetReceipt).Name("Get Receipt PDF (AP)"),
		serverRoute.GET("/cg/customer/requests/:request_id/receipt", h.GetReceipt).Name("Get Receipt PDF (CG)"),
		serverRoute.GET("/customer/requests/:request_id/documents", h.GetRequestDocuments).Name("Get Request Documents"),
		serverRoute.GET("/cp/customer/requests/:request_id/documents", h.GetRequestDocuments).Name("Get Request Documents (CP)"),
		serverRoute.GET("/ap/customer/requests/:request_id/documents", h.GetRequestDocuments).Name("Get Request Documents (AP)"),
		serverRoute.GET("/cg/customer/requests/:request_id/documents", h.GetRequestDocuments).Name("Get Request Documents (CG)"),
		serverRoute.GET("/customer/requests/ticket/:ticket_number", h.GetRequestDetailByTicket).Name("Get Request Detail by Ticket Number"),
		serverRoute.GET("/cp/customer/requests/ticket/:ticket_number", h.GetRequestDetailByTicket).Name("Get Request Detail by Ticket Number (CP)"),
		serverRoute.GET("/ap/customer/requests/ticket/:ticket_number", h.GetRequestDetailByTicket).Name("Get Request Detail by Ticket Number (AP)"),
		serverRoute.GET("/cg/customer/requests/ticket/:ticket_number", h.GetRequestDetailByTicket).Name("Get Request Detail by Ticket Number (CG)"),
		serverRoute.GET("/customer/requests/ticket/:ticket_number/letter", h.GetLetterDataByTicket).Name("Get Letter Generation Data by Ticket Number"),
		serverRoute.GET("/cp/customer/requests/ticket/:ticket_number/letter", h.GetLetterDataByTicket).Name("Get Letter Generation Data by Ticket Number (CP)"),
		serverRoute.GET("/ap/customer/requests/ticket/:ticket_number/letter", h.GetLetterDataByTicket).Name("Get Letter Generation Data by Ticket Number (AP)"),
		serverRoute.GET("/cg/customer/requests/ticket/:ticket_number/letter", h.GetLetterDataByTicket).Name("Get Letter Generation Data by Ticket Number (CG)"),
	}
}

// ─── ST-001 ───────────────────────────────────────────────────────────────────

// GetRequestDetail returns full detail for a single NFS request.
// BATCH: 2-query batch — service_request + type-specific detail (single round-trip).
// Optional includes: documents (ST-005 inline) and audit_trail (ST-002 inline).
// FR-NFS-006: Request visibility.
func (h *StatusHandler) GetRequestDetail(
	sctx *serverRoute.Context,
	req GetRequestDetailRequest,
) (*resp.RequestDetailResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetRequestDetail: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Request %s not found", req.RequestID)}
		}
		log.Error(sctx.Ctx, "GetRequestDetail: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	r := &resp.RequestDetailResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: resp.RequestDetailData{
			RequestID:    sr.RequestID,
			TicketNumber: sr.TicketNumber,
			CustomerID:   sr.CustomerID,
			PolicyNumber: sr.PolicyNumber,
			RequestType:  string(sr.RequestType),
			Status:       string(sr.Status),
			AuthMethod:   sr.AuthMethod,
			Channel:      sr.Channel,
			CreatedAt:    resp.FormatTime(sr.CreatedAt),
			UpdatedAt:    resp.FormatTime(sr.UpdatedAt),
		},
	}
	if sr.OfficeID != nil {
		r.Data.OfficeID = sr.OfficeID
	}
	if sr.HOOfficeID != nil {
		r.Data.HOOfficeID = sr.HOOfficeID
	}

	// Fetch type-specific detail (BATCH within each repo).
	switch string(sr.RequestType) {
	case "ADDRESS_CHANGE":
		detail, addrErr := h.addrRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if addrErr == nil && detail != nil {
			r.Data.AddressDetail = &resp.AddressDetailSummary{
				AddressType:     detail.AddressType,
				NewAddressLine1: detail.NewAddressLine1,
				NewAddressLine2: detail.NewAddressLine2,
				NewVillage:      detail.NewVillage,
				NewTaluka:       detail.NewTaluka,
				NewCity:         detail.NewCity,
				NewDistrict:     detail.NewDistrict,
				NewState:        detail.NewState,
				NewPincode:      detail.NewPincode,
			}
		}
	case "NAME_CHANGE":
		detail, nameErr := h.nameRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if nameErr == nil && detail != nil {
			oldName := ""
			if detail.OldFirstName != nil {
				oldName = fmt.Sprintf("%s %s", strDeref(detail.OldSalutation), strDeref(detail.OldFirstName))
				if detail.OldLastName != nil {
					oldName += " " + strDeref(detail.OldLastName)
				}
			}
			newSalutation := ""
			if detail.NewSalutation != nil {
				newSalutation = *detail.NewSalutation
			}
			newFirstName := ""
			if detail.NewFirstName != nil {
				newFirstName = *detail.NewFirstName
			}
			newMiddleName := ""
			if detail.NewMiddleName != nil {
				newMiddleName = *detail.NewMiddleName
			}
			newLastName := ""
			if detail.NewLastName != nil {
				newLastName = *detail.NewLastName
			}

			var newNameParts []string
			if newSalutation != "" {
				newNameParts = append(newNameParts, newSalutation)
			}
			if newFirstName != "" {
				newNameParts = append(newNameParts, newFirstName)
			}
			if newMiddleName != "" {
				newNameParts = append(newNameParts, newMiddleName)
			}
			if newLastName != "" {
				newNameParts = append(newNameParts, newLastName)
			}
			newName := strings.Join(newNameParts, " ")

			r.Data.NameDetail = &resp.NameDetailSummary{
				OldName:          oldName,
				NewName:          newName,
				Salutation:       newSalutation,
				FirstName:        newFirstName,
				MiddleName:       newMiddleName,
				LastName:         newLastName,
				PoliciesAffected: detail.PoliciesAffected,
			}
		}
	case "MOBILE_CHANGE":
		detail, mobErr := h.mobRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if mobErr == nil && detail != nil {
			r.Data.MobileDetail = &resp.MobileDetailSummary{
				OldMobileNumber: strDeref(detail.OldMobileNumber),
				NewMobileNumber: detail.NewMobileNumber,
			}
		}
	case "EMAIL_CHANGE":
		detail, emailErr := h.emailRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if emailErr == nil && detail != nil {
			r.Data.EmailDetail = &resp.EmailDetailSummary{
				OldEmailID: strDeref(detail.OldEmail),
				NewEmailID: detail.NewEmail,
			}
		}
	case "BANK_DETAIL_CHANGE":
		detail, bankErr := h.bankRepo.GetByRequestID(sctx.Ctx, req.RequestID)
		if bankErr == nil && detail != nil {
			r.Data.BankDetail = &resp.BankDetailChangeSummary{
				Operation:              detail.Operation,
				OldAccountNumberMasked: detail.OldAccountNumberMasked,
				NewAccountNumberMasked: detail.NewAccountNumberMasked,
				OldIFSCCode:            detail.OldIFSCCode,
				NewIFSCCode:            detail.NewIFSCCode,
				OldBankName:            detail.OldBankName,
				NewBankName:            detail.NewBankName,
				OldBranchName:          detail.OldBranchName,
				NewBranchName:          detail.NewBranchName,
			}
		}
	case "MERGE_CUSTOMER_ID":
		detail, mergeErr := h.mergeRepo.GetMergeDetail(sctx.Ctx, req.RequestID)
		if mergeErr == nil && detail != nil {
			items, _ := h.mergeRepo.ListMergeItems(sctx.Ctx, req.RequestID)
			itemSummaries := make([]resp.MergeItemSummary, len(items))
			for i, item := range items {
				itemSummaries[i] = resp.MergeItemSummary{
					SecondaryCustomerID: item.SecondaryCustomerID,
					MatchedCriteria:     item.MatchedCriteria,
					MatchScore:          item.MatchScore,
				}
			}
			r.Data.MergeDetail = &resp.MergeDetailSummary{
				PrimaryCustomerID:          detail.PrimaryCustomerID,
				PrimaryPolicyNumber:        detail.PrimaryPolicyNumber,
				AttributeOverrideConfirmed: detail.AttributeOverrideConfirmed,
				AutoApproved:               detail.AutoApproved,
				Items:                      itemSummaries,
			}
		}
	case "UNMERGE_CUSTOMER_ID":
		detail, unmergeErr := h.mergeRepo.GetUnmergeDetail(sctx.Ctx, req.RequestID)
		if unmergeErr == nil && detail != nil {
			itemSummaries := make([]resp.UnmergeItemSummary, len(detail.MergedItems))
			for i, item := range detail.MergedItems {
				itemSummaries[i] = resp.UnmergeItemSummary{
					OriginalMergeRequestID: item.OriginalMergeRequestID,
					SecondaryCID:           item.SecondaryCID,
				}
			}
			r.Data.UnmergeDetail = &resp.UnmergeDetailSummary{
				PrimaryCustomerID:      detail.PrimaryCustomerID,
				PrimaryPolicyNumber:    detail.PrimaryPolicyNumber,
				OriginalMergeRequestID: detail.OriginalMergeRequestID,
				ReasonCode:             detail.ReasonCode,
				MergedItems:            itemSummaries,
			}
		}
	case "FORM_121", "FORM_121_DECLARATION":
		detail, formErr := h.form121Repo.GetByRequestID(sctx.Ctx, req.RequestID)
		if formErr == nil {
			r.Data.Form121Detail = resp.BuildForm121DetailSummary(detail)
		}
	case domain.PANChangeRequestType:
		if h.panRepo != nil {
			if detail, panErr := h.panRepo.GetByRequestID(sctx.Ctx, req.RequestID); panErr == nil {
				r.Data.PANDetail = resp.BuildPANChangeSummary(detail)
			}
		}
	}

	// Optional: include documents.
	includeDocuments := req.IncludeDocuments != nil && *req.IncludeDocuments
	if includeDocuments {
		docs, _, docsErr := h.docRepo.ListByRequestID(sctx.Ctx, req.RequestID, 0, 100)
		if docsErr == nil {
			docItems := make([]resp.RequestDetailDocumentItem, len(docs))
			for i, d := range docs {
				docItems[i] = resp.RequestDetailDocumentItem{
					DocumentID:         d.DocumentID,
					DocumentType:       d.DocumentType,
					FileName:           d.FileName,
					FileSizeBytes:      d.FileSizeBytes,
					VerificationStatus: d.VerificationStatus,
					UploadedAt:         resp.FormatTime(d.UploadedAt),
				}
			}
			r.Data.Documents = docItems
		}
	}

	// Optional: include audit trail.
	includeAudit := req.IncludeAudit != nil && *req.IncludeAudit
	if includeAudit {
		logs, _, auditErr := h.auditRepo.ListByRequestID(sctx.Ctx, req.RequestID, 0, 100)
		if auditErr == nil {
			trailItems := make([]resp.AuditTrailItem, len(logs))
			for i, l := range logs {
				trailItems[i] = resp.AuditTrailItem{
					ActionType:  l.ActionType,
					PerformedBy: l.PerformedByID,
					PerformedAt: resp.FormatTime(l.PerformedAt),
					OldValue:    l.OldValue,
					NewValue:    strPtr(l.NewValueJSON),
					Notes:       l.Notes,
				}
			}
			r.Data.AuditTrail = trailItems
		}
	}

	h.populateStageHistory(sctx.Ctx, sr, &r.Data)
	return r, nil
}

// GetRequestDetailByTicket fetches a service request by ticket_number and returns its full details
func (h *StatusHandler) GetRequestDetailByTicket(
	sctx *serverRoute.Context,
	req GetRequestDetailByTicketRequest,
) (*resp.RequestDetailResponse, error) {
	sr, err := h.srRepo.GetByTicketNumber(sctx.Ctx, req.TicketNumber)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetRequestDetailByTicket: request not found for ticket: %s", req.TicketNumber)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("No request found for ticket %s", req.TicketNumber)}
		}
		log.Error(sctx.Ctx, "GetRequestDetailByTicket: failed to fetch request for ticket %s: %v", req.TicketNumber, err)
		return nil, err
	}
	requestID := sr.RequestID

	r := &resp.RequestDetailResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: resp.RequestDetailData{
			RequestID:    sr.RequestID,
			TicketNumber: sr.TicketNumber,
			CustomerID:   sr.CustomerID,
			PolicyNumber: sr.PolicyNumber,
			RequestType:  string(sr.RequestType),
			Status:       string(sr.Status),
			AuthMethod:   sr.AuthMethod,
			Channel:      sr.Channel,
			CreatedAt:    resp.FormatTime(sr.CreatedAt),
			UpdatedAt:    resp.FormatTime(sr.UpdatedAt),
		},
	}
	if sr.OfficeID != nil {
		r.Data.OfficeID = sr.OfficeID
	}
	if sr.HOOfficeID != nil {
		r.Data.HOOfficeID = sr.HOOfficeID
	}

	// Fetch type-specific detail (BATCH within each repo).
	switch string(sr.RequestType) {
	case "ADDRESS_CHANGE":
		detail, addrErr := h.addrRepo.GetByRequestID(sctx.Ctx, requestID)
		if addrErr == nil && detail != nil {
			r.Data.AddressDetail = &resp.AddressDetailSummary{
				AddressType:     detail.AddressType,
				NewAddressLine1: detail.NewAddressLine1,
				NewAddressLine2: detail.NewAddressLine2,
				NewVillage:      detail.NewVillage,
				NewTaluka:       detail.NewTaluka,
				NewCity:         detail.NewCity,
				NewDistrict:     detail.NewDistrict,
				NewState:        detail.NewState,
				NewPincode:      detail.NewPincode,
			}
		}
	case "NAME_CHANGE":
		detail, nameErr := h.nameRepo.GetByRequestID(sctx.Ctx, requestID)
		if nameErr == nil && detail != nil {
			oldName := ""
			if detail.OldFirstName != nil {
				oldName = fmt.Sprintf("%s %s", strDeref(detail.OldSalutation), strDeref(detail.OldFirstName))
				if detail.OldLastName != nil {
					oldName += " " + strDeref(detail.OldLastName)
				}
			}
			newSalutation := ""
			if detail.NewSalutation != nil {
				newSalutation = *detail.NewSalutation
			}
			newFirstName := ""
			if detail.NewFirstName != nil {
				newFirstName = *detail.NewFirstName
			}
			newMiddleName := ""
			if detail.NewMiddleName != nil {
				newMiddleName = *detail.NewMiddleName
			}
			newLastName := ""
			if detail.NewLastName != nil {
				newLastName = *detail.NewLastName
			}

			var newNameParts []string
			if newSalutation != "" {
				newNameParts = append(newNameParts, newSalutation)
			}
			if newFirstName != "" {
				newNameParts = append(newNameParts, newFirstName)
			}
			if newMiddleName != "" {
				newNameParts = append(newNameParts, newMiddleName)
			}
			if newLastName != "" {
				newNameParts = append(newNameParts, newLastName)
			}
			newName := strings.Join(newNameParts, " ")

			r.Data.NameDetail = &resp.NameDetailSummary{
				OldName:          oldName,
				NewName:          newName,
				Salutation:       newSalutation,
				FirstName:        newFirstName,
				MiddleName:       newMiddleName,
				LastName:         newLastName,
				PoliciesAffected: detail.PoliciesAffected,
			}
		}
	case "MOBILE_CHANGE":
		detail, mobErr := h.mobRepo.GetByRequestID(sctx.Ctx, requestID)
		if mobErr == nil && detail != nil {
			r.Data.MobileDetail = &resp.MobileDetailSummary{
				OldMobileNumber: strDeref(detail.OldMobileNumber),
				NewMobileNumber: detail.NewMobileNumber,
			}
		}
	case "EMAIL_CHANGE":
		detail, emailErr := h.emailRepo.GetByRequestID(sctx.Ctx, requestID)
		if emailErr == nil && detail != nil {
			r.Data.EmailDetail = &resp.EmailDetailSummary{
				OldEmailID: strDeref(detail.OldEmail),
				NewEmailID: detail.NewEmail,
			}
		}
	case "BANK_DETAIL_CHANGE":
		detail, bankErr := h.bankRepo.GetByRequestID(sctx.Ctx, requestID)
		if bankErr == nil && detail != nil {
			r.Data.BankDetail = &resp.BankDetailChangeSummary{
				Operation:              detail.Operation,
				OldAccountNumberMasked: detail.OldAccountNumberMasked,
				NewAccountNumberMasked: detail.NewAccountNumberMasked,
				OldIFSCCode:            detail.OldIFSCCode,
				NewIFSCCode:            detail.NewIFSCCode,
				OldBankName:            detail.OldBankName,
				NewBankName:            detail.NewBankName,
				OldBranchName:          detail.OldBranchName,
				NewBranchName:          detail.NewBranchName,
			}
		}
	case "MERGE_CUSTOMER_ID":
		detail, mergeErr := h.mergeRepo.GetMergeDetail(sctx.Ctx, requestID)
		if mergeErr == nil && detail != nil {
			items, _ := h.mergeRepo.ListMergeItems(sctx.Ctx, requestID)
			itemSummaries := make([]resp.MergeItemSummary, len(items))
			for i, item := range items {
				itemSummaries[i] = resp.MergeItemSummary{
					SecondaryCustomerID: item.SecondaryCustomerID,
					MatchedCriteria:     item.MatchedCriteria,
					MatchScore:          item.MatchScore,
				}
			}
			r.Data.MergeDetail = &resp.MergeDetailSummary{
				PrimaryCustomerID:          detail.PrimaryCustomerID,
				PrimaryPolicyNumber:        detail.PrimaryPolicyNumber,
				AttributeOverrideConfirmed: detail.AttributeOverrideConfirmed,
				AutoApproved:               detail.AutoApproved,
				Items:                      itemSummaries,
			}
		}
	case "UNMERGE_CUSTOMER_ID":
		detail, unmergeErr := h.mergeRepo.GetUnmergeDetail(sctx.Ctx, requestID)
		if unmergeErr == nil && detail != nil {
			itemSummaries := make([]resp.UnmergeItemSummary, len(detail.MergedItems))
			for i, item := range detail.MergedItems {
				itemSummaries[i] = resp.UnmergeItemSummary{
					OriginalMergeRequestID: item.OriginalMergeRequestID,
					SecondaryCID:           item.SecondaryCID,
				}
			}
			r.Data.UnmergeDetail = &resp.UnmergeDetailSummary{
				PrimaryCustomerID:      detail.PrimaryCustomerID,
				PrimaryPolicyNumber:    detail.PrimaryPolicyNumber,
				OriginalMergeRequestID: detail.OriginalMergeRequestID,
				ReasonCode:             detail.ReasonCode,
				MergedItems:            itemSummaries,
			}
		}
	case "FORM_121", "FORM_121_DECLARATION":
		detail, formErr := h.form121Repo.GetByRequestID(sctx.Ctx, requestID)
		if formErr == nil {
			r.Data.Form121Detail = resp.BuildForm121DetailSummary(detail)
		}
	case domain.PANChangeRequestType:
		if h.panRepo != nil {
			if detail, panErr := h.panRepo.GetByRequestID(sctx.Ctx, requestID); panErr == nil {
				r.Data.PANDetail = resp.BuildPANChangeSummary(detail)
			}
		}
	}

	// Always include documents for ticket inquiry as requested
	docs, _, docsErr := h.docRepo.ListByRequestID(sctx.Ctx, requestID, 0, 100)
	if docsErr == nil {
		docItems := make([]resp.RequestDetailDocumentItem, len(docs))
		for i, d := range docs {
			docItems[i] = resp.RequestDetailDocumentItem{
				DocumentID:         d.DocumentID,
				DocumentType:       d.DocumentType,
				FileName:           d.FileName,
				FileSizeBytes:      d.FileSizeBytes,
				VerificationStatus: d.VerificationStatus,
				UploadedAt:         resp.FormatTime(d.UploadedAt),
			}
		}
		r.Data.Documents = docItems
	}

	// Optional: include audit trail.
	includeAudit := req.IncludeAudit != nil && *req.IncludeAudit
	if includeAudit {
		logs, _, auditErr := h.auditRepo.ListByRequestID(sctx.Ctx, requestID, 0, 100)
		if auditErr == nil {
			trailItems := make([]resp.AuditTrailItem, len(logs))
			for i, l := range logs {
				trailItems[i] = resp.AuditTrailItem{
					ActionType:  l.ActionType,
					PerformedBy: l.PerformedByID,
					PerformedAt: resp.FormatTime(l.PerformedAt),
					OldValue:    l.OldValue,
					NewValue:    strPtr(l.NewValueJSON),
					Notes:       l.Notes,
				}
			}
			r.Data.AuditTrail = trailItems
		}
	}

	h.populateStageHistory(sctx.Ctx, sr, &r.Data)
	return r, nil
}

func isBillingOrAssignment(reqType string) bool {
	return strings.HasPrefix(reqType, "BILLING_") ||
		reqType == "POLICY_ASSIGNMENT" ||
		strings.Contains(reqType, "ASSIGNMENT")
}

func parseActorID(val string) any {
	if val == "" {
		return nil
	}
	if id, err := strconv.ParseInt(val, 10, 64); err == nil {
		return id
	}
	return val
}

func (h *StatusHandler) populateStageHistory(ctx context.Context, sr *domain.ServiceRequest, data *resp.RequestDetailData) {
	if sr == nil || isBillingOrAssignment(string(sr.RequestType)) {
		return
	}

	subAt := resp.FormatTime(sr.CreatedAt)
	data.SubmittedAt = &subAt

	if sr.OfficeID != nil {
		data.IndexingOfficeID = sr.OfficeID
		if h.cfg != nil {
			if name, err := fetchOfficeName(ctx, h.cfg, *sr.OfficeID); err == nil && name != "" {
				data.IndexingOfficeName = &name
			}
		}
	}

	if sr.CustomerID > 0 && h.custRepo != nil {
		if cust, err := h.custRepo.FindByCustomerID(ctx, sr.CustomerID); err == nil {
			var parts []string
			if cust.FirstName != "" {
				parts = append(parts, cust.FirstName)
			}
			if cust.MiddleName != nil && *cust.MiddleName != "" {
				parts = append(parts, *cust.MiddleName)
			}
			if cust.LastName != "" {
				parts = append(parts, cust.LastName)
			}
			if len(parts) > 0 {
				fullName := strings.Join(parts, " ")
				data.PolicyHolderName = &fullName
			}
		}
	}

	allComplete := false
	if len(data.Documents) > 0 {
		allComplete = true
		for _, d := range data.Documents {
			if d.VerificationStatus != "VERIFIED" {
				allComplete = false
				break
			}
		}
	}
	data.AllDocumentsComplete = &allComplete

	var transitions []domain.StatusTransitionHistory
	if h.srRepo != nil {
		transitions, _ = h.srRepo.GetStatusHistory(ctx, sr.RequestID)
	}
	var auditLogs []domain.AuditLog
	if h.auditRepo != nil {
		auditLogs, _, _ = h.auditRepo.ListByRequestID(ctx, sr.RequestID, 0, 100)
	}

	var indexingProcessedBy any
	if sr.OfficeID != nil {
		indexingProcessedBy = *sr.OfficeID
	} else if sr.InitiatedBy > 0 {
		indexingProcessedBy = sr.InitiatedBy
	}

	// For AADHAAR and OTP authenticated requests: immediate electronic verification flow (no manual data entry / QC / approver).
	isAadhaar := strings.EqualFold(string(sr.AuthMethod), "AADHAAR")
	isOTP := strings.EqualFold(string(sr.AuthMethod), "OTP") || strings.Contains(strings.ToUpper(string(sr.AuthMethod)), "OTP")

	if isAadhaar || isOTP {
		verificationStage := "AADHAAR_VERIFICATION"
		defaultRemarks := "Verified via Aadhaar OTP"
		if isOTP {
			verificationStage = "OTP_VERIFICATION"
			defaultRemarks = "Verified via OTP"
		}

		stage1 := resp.StageHistoryItem{
			Stage:       "INDEXED",
			Status:      "PENDING",
			StartedAt:   resp.FormatTime(sr.CreatedAt),
			CompletedAt: resp.FormatTime(sr.CreatedAt),
			ProcessedBy: indexingProcessedBy,
			Remarks:     "",
		}

		stage2StartedAt := resp.FormatTime(sr.CreatedAt)
		stage2CompletedAt := ""
		stage2Status := "PENDING"
		stage2Remarks := ""
		stage2ProcessedBy := indexingProcessedBy

		if len(transitions) > 0 {
			for _, t := range transitions {
				if t.ToStatus == "COMPLETED" {
					if !t.TransitionedAt.IsZero() {
						stage2CompletedAt = resp.FormatTime(t.TransitionedAt)
					}
					if t.TransitionedBy != "" {
						stage2ProcessedBy = parseActorID(t.TransitionedBy)
					}
					if t.TransitionReason != nil && *t.TransitionReason != "" {
						stage2Remarks = *t.TransitionReason
					}
				} else if t.ToStatus == "REJECTED" {
					if !t.TransitionedAt.IsZero() {
						stage2CompletedAt = resp.FormatTime(t.TransitionedAt)
					}
					if t.TransitionedBy != "" {
						stage2ProcessedBy = parseActorID(t.TransitionedBy)
					}
					if t.TransitionReason != nil && *t.TransitionReason != "" {
						stage2Remarks = *t.TransitionReason
					}
				}
			}
		}

		if stage2Remarks == "" {
			for _, a := range auditLogs {
				if a.Notes != nil && *a.Notes != "" {
					stage2Remarks = *a.Notes
					break
				}
			}
		}

		if sr.Status == "COMPLETED" {
			stage2Status = "COMPLETED"
			if stage2CompletedAt == "" {
				if sr.CompletedAt != nil && !sr.CompletedAt.IsZero() {
					stage2CompletedAt = resp.FormatTime(*sr.CompletedAt)
				} else if !sr.UpdatedAt.IsZero() {
					stage2CompletedAt = resp.FormatTime(sr.UpdatedAt)
				} else {
					stage2CompletedAt = stage2StartedAt
				}
			}
			if stage2Remarks == "" {
				stage2Remarks = defaultRemarks
			}
		} else if sr.Status == "REJECTED" {
			stage2Status = "REJECTED"
			if stage2CompletedAt == "" {
				stage2CompletedAt = resp.FormatTime(sr.UpdatedAt)
			}
			if stage2Remarks == "" && sr.RejectionReason != nil {
				stage2Remarks = *sr.RejectionReason
			}
		} else if sr.Status == "WITHDRAWN" {
			stage2Status = "WITHDRAWN"
			if stage2CompletedAt == "" {
				stage2CompletedAt = resp.FormatTime(sr.UpdatedAt)
			}
		} else {
			stage2Status = "PENDING"
		}

		stage2 := resp.StageHistoryItem{
			Stage:       verificationStage,
			Status:      stage2Status,
			StartedAt:   stage2StartedAt,
			CompletedAt: stage2CompletedAt,
			ProcessedBy: stage2ProcessedBy,
			Remarks:     stage2Remarks,
		}

		data.StageHistory = []resp.StageHistoryItem{stage1, stage2}

		var currentStage string
		switch sr.Status {
		case "COMPLETED":
			currentStage = "COMPLETED"
		case "REJECTED":
			currentStage = "REJECTED"
		case "WITHDRAWN":
			currentStage = "WITHDRAWN"
		default:
			currentStage = verificationStage
		}
		data.CurrentStage = &currentStage
		return
	}

	var (
		dataEntryStartedAt     time.Time
		dataEntryCompletedAt   time.Time
		dataEntryProcessedBy   any
		dataEntryRemarks       string
		hasDataEntryTransition bool

		qcStartedAt            time.Time
		qcCompletedAt          time.Time
		qcProcessedBy          any
		qcRemarks              string
		hasQCTransition        bool

		approvalStartedAt      time.Time
		approvalCompletedAt    time.Time
		approvalProcessedBy    any
		approvalRemarks        string
		hasApprovalTransition  bool

		rejectionReason        string
	)

	for _, t := range transitions {
		switch t.ToStatus {
		case "DATA_ENTRY_IN_PROGRESS":
			dataEntryStartedAt = t.TransitionedAt
			if t.TransitionReason != nil && *t.TransitionReason != "" {
				dataEntryRemarks = *t.TransitionReason
			}
			if t.TransitionedBy != "" {
				dataEntryProcessedBy = parseActorID(t.TransitionedBy)
			}
		case "PENDING_QC":
			hasDataEntryTransition = true
			dataEntryCompletedAt = t.TransitionedAt
			qcStartedAt = t.TransitionedAt
			if t.TransitionedBy != "" {
				dataEntryProcessedBy = parseActorID(t.TransitionedBy)
			}
			if t.TransitionReason != nil && *t.TransitionReason != "" {
				dataEntryRemarks = *t.TransitionReason
			}
		case "PENDING_APPROVAL":
			hasQCTransition = true
			qcCompletedAt = t.TransitionedAt
			approvalStartedAt = t.TransitionedAt
			if t.TransitionReason != nil && *t.TransitionReason != "" {
				qcRemarks = *t.TransitionReason
			}
			if t.TransitionedBy != "" {
				qcProcessedBy = parseActorID(t.TransitionedBy)
			}
		case "COMPLETED":
			hasApprovalTransition = true
			approvalCompletedAt = t.TransitionedAt
			if t.TransitionReason != nil && *t.TransitionReason != "" {
				approvalRemarks = *t.TransitionReason
			}
			if t.TransitionedBy != "" {
				approvalProcessedBy = parseActorID(t.TransitionedBy)
			}
		case "REJECTED":
			if t.TransitionReason != nil && *t.TransitionReason != "" {
				rejectionReason = *t.TransitionReason
			}
			if t.TransitionedBy != "" {
				approvalProcessedBy = parseActorID(t.TransitionedBy)
			}
		}
	}

	for _, a := range auditLogs {
		if dataEntryRemarks == "" && a.Notes != nil && *a.Notes != "" {
			if strings.Contains(a.NewValueJSON, "PENDING_QC") || a.ActionType == "DOCUMENT_UPLOAD" || a.ActionType == "DATA_ENTRY" {
				dataEntryRemarks = *a.Notes
			}
		}
		if qcRemarks == "" && a.Notes != nil && *a.Notes != "" {
			if strings.Contains(a.NewValueJSON, "PENDING_APPROVAL") || a.ActionType == "QC_REVIEW" {
				qcRemarks = *a.Notes
			}
		}
		if approvalRemarks == "" && a.Notes != nil && *a.Notes != "" {
			if strings.Contains(a.NewValueJSON, "COMPLETED") || a.ActionType == "APPROVED" || a.ActionType == "APPROVE" {
				approvalRemarks = *a.Notes
			}
		}
	}

	if indexingProcessedBy == nil {
		if sr.OfficeID != nil {
			indexingProcessedBy = *sr.OfficeID
		} else if sr.InitiatedBy > 0 {
			indexingProcessedBy = sr.InitiatedBy
		}
	}

	if dataEntryProcessedBy == nil {
		dataEntryProcessedBy = indexingProcessedBy
	}
	if qcProcessedBy == nil {
		qcProcessedBy = indexingProcessedBy
	}
	if approvalProcessedBy == nil {
		if sr.ApprovedBy != nil {
			approvalProcessedBy = *sr.ApprovedBy
		} else {
			approvalProcessedBy = indexingProcessedBy
		}
	}

	if sr.RejectionReason != nil && *sr.RejectionReason != "" {
		rejectionReason = *sr.RejectionReason
	}

	// Stage 1: INDEXED
	stage1 := resp.StageHistoryItem{
		Stage:       "INDEXED",
		Status:      "PENDING",
		StartedAt:   resp.FormatTime(sr.CreatedAt),
		CompletedAt: resp.FormatTime(sr.CreatedAt),
		ProcessedBy: indexingProcessedBy,
		Remarks:     "",
	}

	// Stage 2: DATA_ENTRY
	stage2StartedAt := resp.FormatTime(sr.CreatedAt)
	if !dataEntryStartedAt.IsZero() {
		stage2StartedAt = resp.FormatTime(dataEntryStartedAt)
	}

	stage2CompletedAt := ""
	if !dataEntryCompletedAt.IsZero() {
		stage2CompletedAt = resp.FormatTime(dataEntryCompletedAt)
	}

	stage2Status := "PENDING"
	stage2Remarks := dataEntryRemarks

	isCPChannel := strings.EqualFold(sr.Channel, "CP") || strings.EqualFold(sr.Channel, "Portal")

	var stage2 resp.StageHistoryItem
	if !isCPChannel {
		if hasDataEntryTransition || !dataEntryCompletedAt.IsZero() || hasQCTransition || hasApprovalTransition ||
			sr.Status == "PENDING_QC" || sr.Status == "PENDING_APPROVAL" || sr.Status == "COMPLETED" {
			stage2Status = "COMPLETED"
			if stage2CompletedAt == "" {
				if !qcStartedAt.IsZero() {
					stage2CompletedAt = resp.FormatTime(qcStartedAt)
				} else if !qcCompletedAt.IsZero() {
					stage2CompletedAt = resp.FormatTime(qcCompletedAt)
				} else if !sr.UpdatedAt.IsZero() {
					stage2CompletedAt = resp.FormatTime(sr.UpdatedAt)
				} else {
					stage2CompletedAt = stage2StartedAt
				}
			}
		} else if sr.Status == "DATA_ENTRY_IN_PROGRESS" {
			stage2Status = "IN_PROGRESS"
		} else if sr.Status == "WITHDRAWN" && !hasQCTransition {
			stage2Status = "WITHDRAWN"
			stage2CompletedAt = resp.FormatTime(sr.UpdatedAt)
		}

		stage2 = resp.StageHistoryItem{
			Stage:       "DATA_ENTRY",
			Status:      stage2Status,
			StartedAt:   stage2StartedAt,
			CompletedAt: stage2CompletedAt,
			ProcessedBy: dataEntryProcessedBy,
			Remarks:     stage2Remarks,
		}
	}

	// Stage 3: PENDING_QC
	stage3StartedAt := ""
	if isCPChannel {
		stage3StartedAt = resp.FormatTime(sr.CreatedAt)
	} else if stage2CompletedAt != "" {
		stage3StartedAt = stage2CompletedAt
	} else if !qcStartedAt.IsZero() {
		stage3StartedAt = resp.FormatTime(qcStartedAt)
	}

	stage3CompletedAt := ""
	if hasQCTransition && !qcCompletedAt.IsZero() {
		stage3CompletedAt = resp.FormatTime(qcCompletedAt)
	}

	stage3Status := "PENDING"
	stage3Remarks := ""

	if sr.Status == "COMPLETED" || sr.Status == "PENDING_APPROVAL" || hasQCTransition || sr.ApprovedBy != nil {
		stage3Status = "ROUTED"
		if qcRemarks != "" {
			stage3Remarks = qcRemarks
		} else {
			stage3Remarks = "Verified"
		}
		if stage3CompletedAt == "" {
			if !approvalStartedAt.IsZero() {
				stage3CompletedAt = resp.FormatTime(approvalStartedAt)
			} else if !sr.UpdatedAt.IsZero() {
				stage3CompletedAt = resp.FormatTime(sr.UpdatedAt)
			} else {
				stage3CompletedAt = stage3StartedAt
			}
		}
	} else if sr.Status == "PENDING_QC" {
		stage3Status = "PENDING"
		if stage3StartedAt == "" {
			stage3StartedAt = resp.FormatTime(sr.UpdatedAt)
		}
	} else if sr.Status == "REJECTED" && !hasApprovalTransition && sr.ApprovedBy == nil {
		stage3Status = "REJECTED"
		stage3Remarks = rejectionReason
		stage3CompletedAt = resp.FormatTime(sr.UpdatedAt)
	} else if sr.Status == "PENDING_DOCUMENTS" {
		stage3Status = "SENT_BACK"
		stage3Remarks = rejectionReason
		stage3CompletedAt = resp.FormatTime(sr.UpdatedAt)
	} else if sr.Status == "WITHDRAWN" && sr.Status != "DATA_ENTRY_IN_PROGRESS" && !hasApprovalTransition {
		stage3Status = "WITHDRAWN"
		stage3CompletedAt = resp.FormatTime(sr.UpdatedAt)
	}

	stage3 := resp.StageHistoryItem{
		Stage:       "PENDING_QC",
		Status:      stage3Status,
		StartedAt:   stage3StartedAt,
		CompletedAt: stage3CompletedAt,
		ProcessedBy: qcProcessedBy,
		Remarks:     stage3Remarks,
	}

	// Stage 4: APPROVAL
	stage4StartedAt := ""
	if stage3CompletedAt != "" {
		stage4StartedAt = stage3CompletedAt
	} else if !approvalStartedAt.IsZero() {
		stage4StartedAt = resp.FormatTime(approvalStartedAt)
	}

	stage4CompletedAt := ""
	if sr.CompletedAt != nil && !sr.CompletedAt.IsZero() {
		stage4CompletedAt = resp.FormatTime(*sr.CompletedAt)
	} else if sr.ApprovalDate != nil && !sr.ApprovalDate.IsZero() {
		stage4CompletedAt = resp.FormatTime(*sr.ApprovalDate)
	} else if hasApprovalTransition && !approvalCompletedAt.IsZero() {
		stage4CompletedAt = resp.FormatTime(approvalCompletedAt)
	}

	stage4Status := "PENDING"
	stage4Remarks := ""

	if sr.Status == "COMPLETED" {
		stage4Status = "COMPLETED"
		if approvalRemarks != "" {
			stage4Remarks = approvalRemarks
		} else {
			stage4Remarks = "OK"
		}
		if stage4CompletedAt == "" {
			stage4CompletedAt = resp.FormatTime(sr.UpdatedAt)
		}
		if stage4StartedAt == "" {
			stage4StartedAt = stage4CompletedAt
		}
	} else if sr.Status == "REJECTED" {
		if stage3Status == "ROUTED" {
			stage4Status = "REJECTED"
			stage4Remarks = rejectionReason
			stage4CompletedAt = resp.FormatTime(sr.UpdatedAt)
		}
	} else if sr.Status == "WITHDRAWN" && stage3Status == "ROUTED" {
		stage4Status = "WITHDRAWN"
		stage4CompletedAt = resp.FormatTime(sr.UpdatedAt)
	}

	stage4 := resp.StageHistoryItem{
		Stage:       "APPROVAL",
		Status:      stage4Status,
		StartedAt:   stage4StartedAt,
		CompletedAt: stage4CompletedAt,
		ProcessedBy: approvalProcessedBy,
		Remarks:     stage4Remarks,
	}

	var currentStage string
	switch sr.Status {
	case "COMPLETED":
		currentStage = "COMPLETED"
	case "REJECTED":
		currentStage = "REJECTED"
	case "WITHDRAWN":
		currentStage = "WITHDRAWN"
	case "PENDING_APPROVAL":
		currentStage = "APPROVAL"
	case "PENDING_QC":
		currentStage = "PENDING_QC"
	case "DATA_ENTRY_IN_PROGRESS":
		currentStage = "DATA_ENTRY"
	case "CREATED":
		if isCPChannel {
			currentStage = "PENDING_QC"
		} else {
			currentStage = "INDEXED"
		}
	case "PENDING_DOCUMENTS":
		currentStage = "PENDING_DOCUMENTS"
	default:
		currentStage = sr.Status
	}
	data.CurrentStage = &currentStage

	if stage3Status == "ROUTED" {
		qcDec := "APPROVED_FOR_APPROVAL"
		data.QCDecision = &qcDec
		data.QCRemarks = &stage3Remarks
	} else if stage3Status == "REJECTED" {
		qcDec := "REJECTED"
		data.QCDecision = &qcDec
		data.QCRemarks = &stage3Remarks
	}

	if stage4Status == "COMPLETED" {
		appDec := "APPROVED"
		data.ApprovalDecision = &appDec
		data.ApprovalRemarks = &stage4Remarks
	} else if stage4Status == "REJECTED" {
		appDec := "REJECTED"
		data.ApprovalDecision = &appDec
		data.ApprovalRemarks = &stage4Remarks
	}

	if isCPChannel {
		data.StageHistory = []resp.StageHistoryItem{stage1, stage3, stage4}
	} else {
		data.StageHistory = []resp.StageHistoryItem{stage1, stage2, stage3, stage4}
	}
}

// buildLetterData constructs the LetterData payload using change details and version history tables for old data.
func (h *StatusHandler) buildLetterData(ctx context.Context, sr *domain.ServiceRequest) resp.LetterData {
	data := resp.LetterData{
		RequestID:    sr.RequestID,
		TicketNumber: sr.TicketNumber,
		CustomerID:   sr.CustomerID,
		PolicyNumber: sr.PolicyNumber,
		RequestType:  string(sr.RequestType),
		Status:       string(sr.Status),
		AuthMethod:   sr.AuthMethod,
		Channel:      sr.Channel,
		OfficeID:     sr.OfficeID,
		HOOfficeID:   sr.HOOfficeID,
		CreatedAt:    resp.FormatTime(sr.CreatedAt),
		UpdatedAt:    resp.FormatTime(sr.UpdatedAt),
	}

	if sr.SLADeadline != nil {
		sla := resp.FormatTime(*sr.SLADeadline)
		data.SLADeadline = &sla
	}
	if sr.ApprovalDate != nil {
		appDate := resp.FormatTime(*sr.ApprovalDate)
		data.ApprovalDate = &appDate
	}

	// Resolve customer full name if available
	if sr.CustomerID > 0 {
		if cust, custErr := h.custRepo.FindByCustomerID(ctx, sr.CustomerID); custErr == nil {
			var parts []string
			if cust.FirstName != "" {
				parts = append(parts, cust.FirstName)
			}
			if cust.MiddleName != nil && *cust.MiddleName != "" {
				parts = append(parts, *cust.MiddleName)
			}
			if cust.LastName != "" {
				parts = append(parts, cust.LastName)
			}
			if len(parts) > 0 {
				fullName := strings.Join(parts, " ")
				data.CustomerName = &fullName
			}
		}
	}

	switch string(sr.RequestType) {
	case "NAME_CHANGE":
		detail, nameErr := h.nameRepo.GetByRequestID(ctx, sr.RequestID)
		if nameErr == nil && detail != nil {
			var oldData *resp.LetterNameData

			// 1. Old name = snapshot of customer_master taken when this request was
			// raised (name_change_detail.old_*). It is tied to this request, so it
			// stays correct after approval, unlike the version history lookup.
			if detail.OldFirstName != nil && *detail.OldFirstName != "" {
				var oldParts []string
				if v := strDeref(detail.OldSalutation); v != "" {
					oldParts = append(oldParts, v)
				}
				oldParts = append(oldParts, *detail.OldFirstName)
				if v := strDeref(detail.OldMiddleName); v != "" {
					oldParts = append(oldParts, v)
				}
				if v := strDeref(detail.OldLastName); v != "" {
					oldParts = append(oldParts, v)
				}
				oldData = &resp.LetterNameData{
					Name:       strings.TrimSpace(strings.Join(oldParts, " ")),
					Salutation: detail.OldSalutation,
					FirstName:  *detail.OldFirstName,
					MiddleName: detail.OldMiddleName,
					LastName:   detail.OldLastName,
				}
			}

			// 2. Fallback only when the snapshot is missing: the prior version from
			// customer_core.name_version_history. It is not request-scoped, so it is
			// ignored when it equals the new name (the active version after approval).
			if oldData == nil && sr.CustomerID > 0 {
				if priorVer, vErr := h.nameRepo.GetPriorNameVersion(ctx, sr.CustomerID, sr.RequestID); vErr == nil && priorVer != nil {
					var parts []string
					if priorVer.Salutation != nil && *priorVer.Salutation != "" {
						parts = append(parts, *priorVer.Salutation)
					}
					if priorVer.FirstName != "" {
						parts = append(parts, priorVer.FirstName)
					}
					if priorVer.MiddleName != nil && *priorVer.MiddleName != "" {
						parts = append(parts, *priorVer.MiddleName)
					}
					var oldLastName *string
					if priorVer.LastName != "" {
						parts = append(parts, priorVer.LastName)
						oldLastName = strPtr(priorVer.LastName)
					}
					sameAsNew := strings.EqualFold(priorVer.FirstName, strDeref(detail.NewFirstName)) &&
						strings.EqualFold(strDeref(priorVer.MiddleName), strDeref(detail.NewMiddleName)) &&
						strings.EqualFold(priorVer.LastName, strDeref(detail.NewLastName))
					if !sameAsNew {
						oldData = &resp.LetterNameData{
							Name:       strings.TrimSpace(strings.Join(parts, " ")),
							Salutation: priorVer.Salutation,
							FirstName:  priorVer.FirstName,
							MiddleName: priorVer.MiddleName,
							LastName:   oldLastName,
						}
					}
				}
			}

			newSalutation := strDeref(detail.NewSalutation)
			newFirstName := strDeref(detail.NewFirstName)
			newMiddleName := strDeref(detail.NewMiddleName)
			newLastName := strDeref(detail.NewLastName)

			var newNameParts []string
			if newSalutation != "" {
				newNameParts = append(newNameParts, newSalutation)
			}
			if newFirstName != "" {
				newNameParts = append(newNameParts, newFirstName)
			}
			if newMiddleName != "" {
				newNameParts = append(newNameParts, newMiddleName)
			}
			if newLastName != "" {
				newNameParts = append(newNameParts, newLastName)
			}
			newFullName := strings.TrimSpace(strings.Join(newNameParts, " "))

			newData := &resp.LetterNameData{
				Name:       newFullName,
				Salutation: detail.NewSalutation,
				FirstName:  newFirstName,
				MiddleName: detail.NewMiddleName,
				LastName:   detail.NewLastName,
			}

			data.NameDetail = &resp.LetterNameDetail{
				OldData:          oldData,
				NewData:          newData,
				PoliciesAffected: detail.PoliciesAffected,
			}
		}

	case "ADDRESS_CHANGE":
		detail, addrErr := h.addrRepo.GetByRequestID(ctx, sr.RequestID)
		if addrErr == nil && detail != nil {
			var oldData *resp.LetterAddressData

			// 1. Fetch old address from customer_address_log
			if sr.CustomerID > 0 {
				if logAddr, lErr := h.addrRepo.GetOldAddressFromLog(ctx, sr.CustomerID, detail.AddressType); lErr == nil && logAddr != nil && logAddr.AddressLine1 != "" {
					var addr2 *string
					if logAddr.AddressLine2 != "" {
						addr2 = &logAddr.AddressLine2
					}
					var vil *string
					if logAddr.Village != "" {
						vil = &logAddr.Village
					}
					var taluka *string
					if logAddr.Mandal != "" {
						taluka = &logAddr.Mandal
					}
					oldData = &resp.LetterAddressData{
						AddressLine1: logAddr.AddressLine1,
						AddressLine2: addr2,
						Village:      vil,
						Taluka:       taluka,
						City:         logAddr.City,
						District:     logAddr.District,
						State:        logAddr.State,
						Pincode:      logAddr.Pincode,
					}
				}
			}

			// 2. Fallback to detail.Old* fields if not in log
			if oldData == nil && detail.OldAddressLine1 != nil && *detail.OldAddressLine1 != "" {
				oldCity := ""
				if detail.OldCity != nil {
					oldCity = *detail.OldCity
				}
				oldDistrict := ""
				if detail.OldDistrict != nil {
					oldDistrict = *detail.OldDistrict
				}
				oldState := ""
				if detail.OldState != nil {
					oldState = *detail.OldState
				}
				oldPincode := ""
				if detail.OldPincode != nil {
					oldPincode = *detail.OldPincode
				}
				oldData = &resp.LetterAddressData{
					AddressLine1: *detail.OldAddressLine1,
					AddressLine2: detail.OldAddressLine2,
					Village:      detail.OldVillage,
					Taluka:       detail.OldTaluka,
					City:         oldCity,
					District:     oldDistrict,
					State:        oldState,
					Pincode:      oldPincode,
				}
			}



			newData := &resp.LetterAddressData{
				AddressLine1: detail.NewAddressLine1,
				AddressLine2: detail.NewAddressLine2,
				Village:      detail.NewVillage,
				Taluka:       detail.NewTaluka,
				City:         detail.NewCity,
				District:     detail.NewDistrict,
				State:        detail.NewState,
				Pincode:      detail.NewPincode,
			}

			data.AddressDetail = &resp.LetterAddressDetail{
				AddressType: detail.AddressType,
				OldData:     oldData,
				NewData:     newData,
			}
		}

	case "BANK_DETAIL_CHANGE":
		detail, bankErr := h.bankRepo.GetByRequestID(ctx, sr.RequestID)
		if bankErr == nil && detail != nil {
			var oldData *resp.LetterBankData

			// 1. Fetch old bank details from customer_bank_account_log / customer_bank_details_log
			if sr.CustomerID > 0 {
				if logBank, lErr := h.bankRepo.GetOldBankFromLog(ctx, sr.CustomerID, detail.BankAccountID); lErr == nil && logBank != nil && logBank.AccountNumberMasked != "" {
					oldData = &resp.LetterBankData{
						AccountNumberMasked: &logBank.AccountNumberMasked,
						IFSCCode:            &logBank.IFSCCode,
						BankName:            &logBank.BankName,
						BranchName:          logBank.BranchName,
					}
				}
			}

			// 2. Fallback to detail.Old* fields
			if oldData == nil && (detail.OldAccountNumberMasked != nil || detail.OldIFSCCode != nil || detail.OldBankName != nil || detail.OldBranchName != nil) {
				oldData = &resp.LetterBankData{
					AccountNumberMasked: detail.OldAccountNumberMasked,
					IFSCCode:            detail.OldIFSCCode,
					BankName:            detail.OldBankName,
					BranchName:          detail.OldBranchName,
				}
			}



			var newData *resp.LetterBankData
			if detail.NewAccountNumberMasked != nil || detail.NewIFSCCode != nil || detail.NewBankName != nil || detail.NewBranchName != nil {
				newData = &resp.LetterBankData{
					AccountNumberMasked: detail.NewAccountNumberMasked,
					IFSCCode:            detail.NewIFSCCode,
					BankName:            detail.NewBankName,
					BranchName:          detail.NewBranchName,
				}
			}

			data.BankDetail = &resp.LetterBankDetail{
				Operation: detail.Operation,
				OldData:   oldData,
				NewData:   newData,
			}
		}

	case "MOBILE_CHANGE":
		detail, mobErr := h.mobRepo.GetByRequestID(ctx, sr.RequestID)
		if mobErr == nil && detail != nil {
			oldMob := ""
			if detail.OldMobileNumber != nil {
				oldMob = *detail.OldMobileNumber
			}
			data.MobileDetail = &resp.MobileDetailSummary{
				OldMobileNumber: oldMob,
				NewMobileNumber: detail.NewMobileNumber,
			}
		}

	case "EMAIL_CHANGE":
		detail, emailErr := h.emailRepo.GetByRequestID(ctx, sr.RequestID)
		if emailErr == nil && detail != nil {
			oldEmail := ""
			if detail.OldEmail != nil {
				oldEmail = *detail.OldEmail
			}
			data.EmailDetail = &resp.EmailDetailSummary{
				OldEmailID: oldEmail,
				NewEmailID: detail.NewEmail,
			}
		}

	case "MERGE_CUSTOMER_ID":
		detail, mergeErr := h.mergeRepo.GetMergeDetail(ctx, sr.RequestID)
		if mergeErr == nil && detail != nil {
			items, _ := h.mergeRepo.ListMergeItems(ctx, sr.RequestID)
			itemSummaries := make([]resp.MergeItemSummary, len(items))
			for i, item := range items {
				itemSummaries[i] = resp.MergeItemSummary{
					SecondaryCustomerID: item.SecondaryCustomerID,
					MatchedCriteria:     item.MatchedCriteria,
					MatchScore:          item.MatchScore,
				}
			}
			data.MergeDetail = &resp.MergeDetailSummary{
				PrimaryCustomerID:          detail.PrimaryCustomerID,
				PrimaryPolicyNumber:        detail.PrimaryPolicyNumber,
				AttributeOverrideConfirmed: detail.AttributeOverrideConfirmed,
				AutoApproved:               detail.AutoApproved,
				Items:                      itemSummaries,
			}
		}

	case "UNMERGE_CUSTOMER_ID":
		detail, unmergeErr := h.mergeRepo.GetUnmergeDetail(ctx, sr.RequestID)
		if unmergeErr == nil && detail != nil {
			itemSummaries := make([]resp.UnmergeItemSummary, len(detail.MergedItems))
			for i, item := range detail.MergedItems {
				itemSummaries[i] = resp.UnmergeItemSummary{
					OriginalMergeRequestID: item.OriginalMergeRequestID,
					SecondaryCID:           item.SecondaryCID,
				}
			}
			data.UnmergeDetail = &resp.UnmergeDetailSummary{
				PrimaryCustomerID:      detail.PrimaryCustomerID,
				PrimaryPolicyNumber:    detail.PrimaryPolicyNumber,
				OriginalMergeRequestID: detail.OriginalMergeRequestID,
				ReasonCode:             detail.ReasonCode,
				MergedItems:            itemSummaries,
			}
		}

	case "FORM_121", "FORM_121_DECLARATION":
		detail, formErr := h.form121Repo.GetByRequestID(ctx, sr.RequestID)
		if formErr == nil && detail != nil {
			data.Form121Detail = resp.BuildForm121DetailSummary(detail)
		}

	case domain.PANChangeRequestType:
		if h.panRepo != nil {
			if detail, panErr := h.panRepo.GetByRequestID(ctx, sr.RequestID); panErr == nil {
				data.PANDetail = resp.BuildPANChangeSummary(detail)
			}
		}
	}

	return data
}

// GetLetterDataByTicket fetches a service request by ticket_number and returns both old and updated details for letter generation.
func (h *StatusHandler) GetLetterDataByTicket(
	sctx *serverRoute.Context,
	req GetRequestLetterByTicketRequest,
) (*resp.LetterDataResponse, error) {
	sr, err := h.srRepo.GetByTicketNumber(sctx.Ctx, req.TicketNumber)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "GetLetterDataByTicket: request not found for ticket: %s", req.TicketNumber)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found for ticket: %s", req.TicketNumber)}
		}
		log.Error(sctx.Ctx, "GetLetterDataByTicket: failed to fetch request for ticket %s: %v", req.TicketNumber, err)
		return nil, err
	}

	if sr.Status != "COMPLETED" {
		log.Error(sctx.Ctx, "GetLetterDataByTicket: request %s (ticket: %s) is not completed (current status: %s)", sr.RequestID, req.TicketNumber, sr.Status)
		return nil, &apierrors.AppError{
			Code:    422,
			Message: fmt.Sprintf("letter generation is only available for COMPLETED requests; current status is %s", sr.Status),
		}
	}

	data := h.buildLetterData(sctx.Ctx, sr)
	return &resp.LetterDataResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 data,
	}, nil
}

// ─── ST-002 ───────────────────────────────────────────────────────────────────

// GetTimeline returns the audit log history for a request in chronological order.
// FR-NFS-008: Audit trail. BR-NFS-016: audit_log is INSERT-only.
func (h *StatusHandler) GetTimeline(
	sctx *serverRoute.Context,
	req GetTimelineRequest,
) (*resp.TimelineResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetTimeline: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Request %s not found", req.RequestID)}
		}
		log.Error(sctx.Ctx, "GetTimeline: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	logs, _, err := h.auditRepo.ListByRequestID(sctx.Ctx, req.RequestID, 0, 500)
	if err != nil {
		log.Error(sctx.Ctx, "GetTimeline: failed to fetch audit logs for %s: %v", req.RequestID, err)
		return nil, err
	}

	trailItems := make([]resp.AuditTrailItem, len(logs))
	for i, l := range logs {
		trailItems[i] = resp.AuditTrailItem{
			ActionType:  l.ActionType,
			PerformedBy: l.PerformedByID,
			PerformedAt: resp.FormatTime(l.PerformedAt),
			OldValue:    l.OldValue,
			NewValue:    strPtr(l.NewValueJSON),
			Notes:       l.Notes,
		}
	}

	r := &resp.TimelineResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: resp.TimelineData{
			RequestID:    sr.RequestID,
			TicketNumber: sr.TicketNumber,
			Timeline:     trailItems,
		},
	}
	return r, nil
}

// ─── ST-003 ───────────────────────────────────────────────────────────────────

// GetReceipt returns the PDF acknowledgment receipt for a completed request.
// STUB: in production, fetches from DMS (Document Management Service).
// Response: Content-Type: application/pdf (binary stream).
// FR-NFS-004/005 acknowledgment receipt.
func (h *StatusHandler) GetReceipt(
	sctx *serverRoute.Context,
	req GetReceiptRequest,
) (*resp.ReceiptResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetReceipt: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Request %s not found", req.RequestID)}
		}
		log.Error(sctx.Ctx, "GetReceipt: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	// STUB: in production, generate/fetch PDF from DMS and stream bytes.
	// TODO: call Receipt Service (INT-NFS-008) for the actual PDF.
	log.Info(sctx.Ctx, "GetReceipt [STUB]: request %s ticket %s", sr.RequestID, sr.TicketNumber)

	r := &resp.ReceiptResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: resp.ReceiptData{
			RequestID:    sr.RequestID,
			TicketNumber: sr.TicketNumber,
			ReceiptURL:   fmt.Sprintf("/dms/receipts/nfs-%s.pdf", sr.RequestID),
			GeneratedAt:  resp.FormatTime(sr.UpdatedAt),
		},
	}
	return r, nil
}

// ─── ST-004 ───────────────────────────────────────────────────────────────────

// ListCustomerRequests returns a paginated list of NFS requests for a customer.
// BATCH: 2-query batch — total count + paginated rows (single round-trip).
// FR-NFS-006: Customer self-service visibility.
func (h *StatusHandler) ListCustomerRequests(
	sctx *serverRoute.Context,
	req ListCustomerRequestsRequest,
) (*resp.ListCustomerRequestsResponse, error) {
	page := 1
	if req.Page != nil && *req.Page > 0 {
		page = *req.Page
	}
	pageSize := 20
	if req.PageSize != nil && *req.PageSize > 0 && *req.PageSize <= 100 {
		pageSize = *req.PageSize
	}

	params := repo.ListRequestsParams{
		CustomerID:          req.CustomerID,
		RequestType:         req.RequestType,
		Status:              req.Status,
		Page:                &page,
		PageSize:            &pageSize,
		ExcludeRequestTypes: hiddenListRequestTypes(req.RequestType),
	}

	// BATCH: ListByCustomerID — 2-query batch: count + rows.
	requests, total, err := h.srRepo.ListByCustomerID(sctx.Ctx, params)
	if err != nil {
		log.Error(sctx.Ctx, "ListCustomerRequests: failed for customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	items := make([]resp.CustomerRequestSummary, len(requests))
	var policyNumber string
	for i, sr := range requests {
		if sr.PolicyNumber != nil {
			policyNumber = *sr.PolicyNumber
		}
		items[i] = resp.CustomerRequestSummary{
			RequestID:    sr.RequestID,
			Source:       "crm-pli",
			PolicyNumber: policyNumber,
			TicketNumber: sr.TicketNumber,
			RequestType:  string(sr.RequestType),
			Status:       string(sr.Status),
			AuthMethod:   sr.AuthMethod,
			Channel:      sr.Channel,
			CreatedAt:    resp.FormatTime(sr.CreatedAt),
			UpdatedAt:    resp.FormatTime(sr.UpdatedAt),
			IsWithdrawal: isRequestWithdrawable(string(sr.Status)) && !isOTPGatedRequestType(string(sr.RequestType)),
			IsSentBack:   isRequestSentBack(string(sr.Status), sr.PreviousStatus),
		}
	}

	r := resp.NewListCustomerRequestsResponse(req.CustomerID, int(total), page, pageSize, items)
	return r, nil
}

// ListPolicyRequests returns a paginated list of NFS requests for a policy number.
func (h *StatusHandler) ListPolicyRequests(
	sctx *serverRoute.Context,
	req ListPolicyRequestsRequest,
) (*resp.ListPolicyRequestsResponse, error) {
	page := 1
	if req.Page != nil && *req.Page > 0 {
		page = *req.Page
	}
	pageSize := 20
	if req.PageSize != nil && *req.PageSize > 0 && *req.PageSize <= 100 {
		pageSize = *req.PageSize
	}

	params := repo.ListRequestsParams{
		PolicyNumber:        req.PolicyNumber,
		RequestType:         req.RequestType,
		Status:              req.Status,
		Page:                &page,
		PageSize:            &pageSize,
		ExcludeRequestTypes: hiddenListRequestTypes(req.RequestType),
	}

	requests, total, err := h.srRepo.ListByPolicyNumber(sctx.Ctx, params)
	if err != nil {
		log.Error(sctx.Ctx, "ListPolicyRequests: failed for policy %s: %v", req.PolicyNumber, err)
		return nil, err
	}

	items := make([]resp.CustomerRequestSummary, len(requests))
	var policyNumber string
	for i, sr := range requests {
		if sr.PolicyNumber != nil {
			policyNumber = *sr.PolicyNumber
		}
		items[i] = resp.CustomerRequestSummary{
			RequestID:    sr.RequestID,
			Source:       "crm-pli",
			PolicyNumber: policyNumber,
			TicketNumber: sr.TicketNumber,
			RequestType:  string(sr.RequestType),
			Status:       string(sr.Status),
			AuthMethod:   sr.AuthMethod,
			Channel:      sr.Channel,
			CreatedAt:    resp.FormatTime(sr.CreatedAt),
			UpdatedAt:    resp.FormatTime(sr.UpdatedAt),
			IsWithdrawal: isRequestWithdrawable(string(sr.Status)) && !isOTPGatedRequestType(string(sr.RequestType)),
			IsSentBack:   isRequestSentBack(string(sr.Status), sr.PreviousStatus),
		}
	}

	r := resp.NewListPolicyRequestsResponse(req.PolicyNumber, int(total), page, pageSize, items)
	return r, nil
}

// ─── List Office Requests ───────────────────────────────────────────────────

// ListOfficeRequests returns a paginated list of NFS requests for a servicing
// office, filtered by status and optionally request_type.
// BATCH: 2-query batch — total count + paginated rows (single round-trip).
func (h *StatusHandler) ListOfficeRequests(
	sctx *serverRoute.Context,
	req ListOfficeRequestsRequest,
) (*resp.ListOfficeRequestsResponse, error) {
	page := 1
	if req.Page != nil && *req.Page > 0 {
		page = *req.Page
	}
	pageSize := 20
	if req.PageSize != nil && *req.PageSize > 0 && *req.PageSize <= 100 {
		pageSize = *req.PageSize
	}

	params := repo.ListByOfficeParams{
		OfficeID:    req.OfficeID,
		Status:      req.Status,
		RequestType: req.RequestType,
		Page:        &page,
		PageSize:    &pageSize,
	}

	// BATCH: ListByOfficeAndStatus — 2-query batch: count + rows.
	requests, total, err := h.srRepo.ListByOfficeAndStatus(sctx.Ctx, params)
	if err != nil {
		log.Error(sctx.Ctx, "ListOfficeRequests: failed for office %d: %v", req.OfficeID, err)
		return nil, err
	}

	items := make([]resp.OfficeRequestSummary, len(requests))
	for i, sr := range requests {
		var policyNumber string
		if sr.PolicyNumber != nil {
			policyNumber = *sr.PolicyNumber
		}
		var slaDeadline *string
		if sr.SLADeadline != nil {
			s := resp.FormatTime(*sr.SLADeadline)
			slaDeadline = &s
		}

		var customerName string
		if cust, err := h.custRepo.FindByCustomerID(sctx.Ctx, sr.CustomerID); err == nil {
			customerName = cust.FirstName
			if cust.LastName != "" {
				customerName += " " + cust.LastName
			}

		} else {
			log.Error(sctx.Ctx, "ListOfficeRequests: failed to fetch customer %d: %v", sr.CustomerID, err)
		}

		var indexingOfficeName string
		if sr.OfficeID != nil {
			if name, err := fetchOfficeName(sctx.Ctx, h.cfg, *sr.OfficeID); err == nil {
				indexingOfficeName = name
			} else {
				log.Error(sctx.Ctx, "ListOfficeRequests: failed to fetch office %d: %v", *sr.OfficeID, err)
			}
		}

		items[i] = resp.OfficeRequestSummary{
			RequestID:          sr.RequestID,
			CustomerID:         sr.CustomerID,
			CustomerName:       customerName,
			PolicyNumber:       policyNumber,
			TicketNumber:       sr.TicketNumber,
			RequestType:        string(sr.RequestType),
			Status:             MapToDisplayStatus(string(sr.Status), sr.PreviousStatus),
			AuthMethod:         sr.AuthMethod,
			Channel:            sr.Channel,
			IndexingOfficeID:   sr.OfficeID,
			SLADeadline:        slaDeadline,
			CreatedAt:          resp.FormatTime(sr.CreatedAt),
			UpdatedAt:          resp.FormatTime(sr.UpdatedAt),
			IndexingOfficeName: indexingOfficeName,
		}
	}

	statusFilter := ""
	if req.Status != nil {
		statusFilter = *req.Status
	}

	r := resp.NewListOfficeRequestsResponse(req.OfficeID, statusFilter, int(total), page, pageSize, items)
	return r, nil
}

// ListHOOfficeRequests returns a paginated list of NFS requests for a Head Office,
// filtered by status and optionally request_type.
// BATCH: 2-query batch — total count + paginated rows (single round-trip).
func (h *StatusHandler) ListHOOfficeRequests(
	sctx *serverRoute.Context,
	req ListHOOfficeRequestsRequest,
) (*resp.ListOfficeRequestsResponse, error) {
	page := 1
	if req.Page != nil && *req.Page > 0 {
		page = *req.Page
	}
	pageSize := 20
	if req.PageSize != nil && *req.PageSize > 0 && *req.PageSize <= 100 {
		pageSize = *req.PageSize
	}

	params := repo.ListByHOOfficeParams{
		HOOfficeID:  req.HOOfficeID,
		Status:      req.Status,
		RequestType: req.RequestType,
		Page:        &page,
		PageSize:    &pageSize,
	}

	// BATCH: ListByHOOfficeAndStatus — 2-query batch: count + rows.
	requests, total, err := h.srRepo.ListByHOOfficeAndStatus(sctx.Ctx, params)
	if err != nil {
		log.Error(sctx.Ctx, "ListHOOfficeRequests: failed for ho_office %d: %v", req.HOOfficeID, err)
		return nil, err
	}

	items := make([]resp.OfficeRequestSummary, len(requests))
	for i, sr := range requests {
		var policyNumber string
		if sr.PolicyNumber != nil {
			policyNumber = *sr.PolicyNumber
		}
		var slaDeadline *string
		if sr.SLADeadline != nil {
			s := resp.FormatTime(*sr.SLADeadline)
			slaDeadline = &s
		}

		var customerName string
		if cust, err := h.custRepo.FindByCustomerID(sctx.Ctx, sr.CustomerID); err == nil {
			customerName = cust.FirstName
			if cust.LastName != "" {
				customerName += " " + cust.LastName
			}
		} else {
			log.Error(sctx.Ctx, "ListHOOfficeRequests: failed to fetch customer %d: %v", sr.CustomerID, err)
		}

		var indexingOfficeName string
		if sr.OfficeID != nil {
			if name, err := fetchOfficeName(sctx.Ctx, h.cfg, *sr.OfficeID); err == nil {
				indexingOfficeName = name
			} else {
				log.Error(sctx.Ctx, "ListHOOfficeRequests: failed to fetch office %d: %v", *sr.OfficeID, err)
			}
		}

		items[i] = resp.OfficeRequestSummary{
			RequestID:          sr.RequestID,
			CustomerID:         sr.CustomerID,
			CustomerName:       customerName,
			PolicyNumber:       policyNumber,
			TicketNumber:       sr.TicketNumber,
			RequestType:        string(sr.RequestType),
			Status:             MapToDisplayStatus(string(sr.Status), sr.PreviousStatus),
			AuthMethod:         sr.AuthMethod,
			Channel:            sr.Channel,
			IndexingOfficeID:   sr.OfficeID,
			SLADeadline:        slaDeadline,
			CreatedAt:          resp.FormatTime(sr.CreatedAt),
			UpdatedAt:          resp.FormatTime(sr.UpdatedAt),
			IndexingOfficeName: indexingOfficeName,
		}
	}

	statusFilter := ""
	if req.Status != nil {
		statusFilter = *req.Status
	}

	r := resp.NewListOfficeRequestsResponse(req.HOOfficeID, statusFilter, int(total), page, pageSize, items)
	return r, nil
}

// ListHOOfficeRequestsByRole returns a paginated list of NFS requests for a Head Office,
// filtered by role and optionally request_type.
// BATCH: 2-query batch — total count + paginated rows (single round-trip).
func (h *StatusHandler) FetchHOOfficeRequestsByRole(
	sctx *serverRoute.Context,
	req HOOfficeRoleRequest,
) (*resp.ListOfficeRequestsResponse, error) {
	page := 1
	if req.Page != nil && *req.Page > 0 {
		page = *req.Page
	}
	pageSize := 20
	if req.PageSize != nil && *req.PageSize > 0 && *req.PageSize <= 100 {
		pageSize = *req.PageSize
	}

	var statuses []string
	hasAllAccess := false
	for _, role := range req.RoleName {
		if role == "PCY-SSU-RU" || role == "PCY-PSU-C" {
			hasAllAccess = true
			break
		}
		switch role {
		case "PMG-PDE-CRU": // Data entry
			statuses = append(statuses, "DATA_ENTRY_IN_PROGRESS")
		case "PMG-PQC-CRU": // Quality Checker
			statuses = append(statuses, "PENDING_QC")
		case "PMG-PAP-CRU": // Approver
			statuses = append(statuses, "PENDING_APPROVAL")
		}
	}
	if hasAllAccess {
		statuses = nil
	}

	if req.Status != nil && *req.Status != "" && *req.Status != "All" {
		statuses = MapInputStatusToDBStatuses(*req.Status)
	}

	params := repo.ListByOfficeParams{
		OfficeID:    req.OfficeID,
		Statuses:    statuses,
		RequestType: req.RequestType,
		Page:        &page,
		PageSize:    &pageSize,
	}

	// BATCH: ListByOfficeAndStatus — 2-query batch: count + rows.
	requests, total, err := h.srRepo.ListByOfficeAndStatus(sctx.Ctx, params)
	if err != nil {
		log.Error(sctx.Ctx, "FetchHOOfficeRequestsByRole: failed for office %d: %v", req.OfficeID, err)
		return nil, err
	}

	items := make([]resp.OfficeRequestSummary, len(requests))
	for i, sr := range requests {
		var policyNumber string
		if sr.PolicyNumber != nil {
			policyNumber = *sr.PolicyNumber
		}
		var slaDeadline *string
		if sr.SLADeadline != nil {
			s := resp.FormatTime(*sr.SLADeadline)
			slaDeadline = &s
		}

		var customerName string
		if cust, err := h.custRepo.FindByCustomerID(sctx.Ctx, sr.CustomerID); err == nil {
			customerName = cust.FirstName
			if cust.LastName != "" {
				customerName += " " + cust.LastName
			}
		} else {
			log.Error(sctx.Ctx, "FetchHOOfficeRequestsByRole: failed to fetch customer %d: %v", sr.CustomerID, err)
		}

		var indexingOfficeName string
		if sr.OfficeID != nil {
			if name, err := fetchOfficeName(sctx.Ctx, h.cfg, *sr.OfficeID); err == nil {
				indexingOfficeName = name
			} else {
				log.Error(sctx.Ctx, "FetchHOOfficeRequestsByRole: failed to fetch office %d: %v", *sr.OfficeID, err)
			}
		}

		items[i] = resp.OfficeRequestSummary{
			RequestID:          sr.RequestID,
			CustomerID:         sr.CustomerID,
			CustomerName:       customerName,
			PolicyNumber:       policyNumber,
			TicketNumber:       sr.TicketNumber,
			RequestType:        string(sr.RequestType),
			Status:             MapToDisplayStatus(string(sr.Status), sr.PreviousStatus),
			AuthMethod:         sr.AuthMethod,
			Channel:            sr.Channel,
			IndexingOfficeID:   sr.OfficeID,
			SLADeadline:        slaDeadline,
			CreatedAt:          resp.FormatTime(sr.CreatedAt),
			UpdatedAt:          resp.FormatTime(sr.UpdatedAt),
			IndexingOfficeName: indexingOfficeName,
		}
	}

	statusFilter := ""
	if req.Status != nil && *req.Status != "" && *req.Status != "All" {
		statusFilter = MapToDisplayStatus(*req.Status, nil)
	} else if len(statuses) > 0 {
		seen := make(map[string]bool)
		var mapped []string
		for _, s := range statuses {
			disp := MapToDisplayStatus(s, nil)
			if !seen[disp] {
				seen[disp] = true
				mapped = append(mapped, disp)
			}
		}
		statusFilter = strings.Join(mapped, ",")
	}

	r := resp.NewListOfficeRequestsResponse(req.OfficeID, statusFilter, int(total), page, pageSize, items)
	return r, nil
}

// ─── ST-005 ───────────────────────────────────────────────────────────────────

// GetRequestDocuments returns the list of documents attached to a request.
// Includes verification status for each document (PENDING/VERIFIED/REJECTED).
func (h *StatusHandler) GetRequestDocuments(
	sctx *serverRoute.Context,
	req GetRequestDocumentsRequest,
) (*resp.RequestDocumentsResponse, error) {
	docs, _, err := h.docRepo.ListByRequestID(sctx.Ctx, req.RequestID, 0, 100)
	if err != nil {
		log.Error(sctx.Ctx, "GetRequestDocuments: failed for request %s: %v", req.RequestID, err)
		return nil, err
	}

	items := make([]resp.RequestDetailDocumentItem, len(docs))
	for i, d := range docs {
		items[i] = resp.RequestDetailDocumentItem{
			DocumentID:         d.DocumentID,
			DocumentType:       d.DocumentType,
			FileName:           d.FileName,
			FileSizeBytes:      d.FileSizeBytes,
			VerificationStatus: d.VerificationStatus,
			UploadedAt:         resp.FormatTime(d.UploadedAt),
		}
	}

	r := resp.NewRequestDocumentsResponse(req.RequestID, items)
	return r, nil
}

// ---------------------------------------------------------------------------
// GetCustomerByID  GET /customer/:customer_id
// ---------------------------------------------------------------------------

func (h *StatusHandler) GetCustomerbyID(sctx *serverRoute.Context, req GetCustomerIDUri) (*resp.CustomerDetailFetchResponse, error) {
	customer, err := h.custRepo.FindByCustomerIDWithDetails(sctx.Ctx, req.CustomerID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// The lookup only returns ACTIVE customers: a missing ID and a MERGED /
			// inactive customer both land here.
			log.Error(sctx.Ctx, "GetCustomerbyID: customer not found or not active: %d", req.CustomerID)
			return nil, &apierrors.AppError{
				Code:    404,
				Message: fmt.Sprintf("Customer %d not found or not active", req.CustomerID),
			}
		}
		log.Error(sctx.Ctx, "GetCustomerbyID: failed to fetch customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	taxYear := domain.TaxYearFor(time.Now())
	var uinData *resp.UINData
	reg, err2 := h.form121Repo.GetActiveUINByCustomer(sctx.Ctx, req.CustomerID, taxYear)
	if err2 == nil && reg != nil {
		uinData = &resp.UINData{
			UIN:            reg.UIN,
			CustomerID:     reg.CustomerID,
			PANNumber:      reg.PANNumber,
			TaxYear:        reg.TaxYear,
			TAN:            reg.TAN,
			SequenceNumber: reg.SequenceNumber,
			ValidFrom:      reg.ValidFrom.Format("2006-01-02"),
			ValidTo:        reg.ValidTo.Format("2006-01-02"),
			IssuedAt:       reg.IssuedAt.Format("2006-01-02T15:04:05Z07:00"),
			Quarter:        reg.Quarter,
			CIDMismatchFlag: reg.CIDMismatchFlag,
		}
		if reg.DeclarationReceivedDate != nil {
			s := reg.DeclarationReceivedDate.Format("2006-01-02")
			uinData.DeclarationReceivedDate = &s
		}
	} else if err2 != nil {
		log.Warn(sctx.Ctx, "GetCustomerbyID: failed to fetch UIN for customer %d/%s: %v", req.CustomerID, taxYear, err2)
	}

	r := resp.NewCustomerDetailResponse(customer, uinData)
	return r, nil
}

// otpGatedRequestTypes are request types whose only pending state is an OTP
// window (billing method / frequency change, migration 044; policy assignment,
// migration 045). They are not customer-visible work items: the request either
// completes within minutes or self-expires to FAILED, and there is no CPC
// stage to track or withdraw.
var otpGatedRequestTypes = []string{
	constants.RequestTypeBillingMethodChange,
	constants.RequestTypeBillingFrequencyChange,
	constants.RequestTypePolicyAssignment,
}

// isOTPGatedRequestType reports whether requestType is one of otpGatedRequestTypes.
func isOTPGatedRequestType(requestType string) bool {
	for _, t := range otpGatedRequestTypes {
		if t == requestType {
			return true
		}
	}
	return false
}

// hiddenListRequestTypes returns the request types excluded from the customer
// / policy request lists (decision: the OTP-gated billing changes are tracked
// on their own confirmation screen, not in "My Service Requests"). An explicit
// request_type filter naming one of them is honoured, so support tooling can
// still look them up.
func hiddenListRequestTypes(requested *string) []string {
	if requested != nil && isOTPGatedRequestType(*requested) {
		return nil
	}
	return otpGatedRequestTypes
}

func isRequestWithdrawable(status string) bool {
	switch status {
	case "CREATED", "DATA_ENTRY_IN_PROGRESS", "PENDING_DOCUMENTS", "PENDING_QC", "PENDING_APPROVAL":
		return true
	default:
		return false
	}
}

func isRequestSentBack(status string, previousStatus *string) bool {
	if previousStatus == nil {
		return false
	}
	if (status == "DATA_ENTRY_IN_PROGRESS" || status == "PENDING_DOCUMENTS") &&
		(*previousStatus == "PENDING_QC" || *previousStatus == "PENDING_APPROVAL") {
		return true
	}
	return false
}

// MapToDisplayStatus maps internal service request status to user-facing lifecycle status
// per the status table:
// - INDEXED            -> Available for DE (CREATED / DATA_ENTRY_IN_PROGRESS)
// - DE_COMPLETED       -> Available for QC (PENDING_QC)
// - QC_COMPLETED       -> Available for Approver (PENDING_APPROVAL)
// - APPROVED           -> Process completed (COMPLETED / APPROVED)
// - REVERTED_DE        -> Returned to DE from QC or Approver (DATA_ENTRY_IN_PROGRESS when sent back)
// - REVERTED_QC        -> Returned to QC from Approver (PENDING_QC when sent back)
// - REJECTED           -> Closed (REJECTED / FAILED / DOCUMENTS_EXPIRED)
// - DOCUMENTS_PENDING  -> Missing Documents (PENDING_DOCUMENTS)
// - DOCUMENTS_RECEIVED -> Missing Documents received (DOCUMENTS_RECEIVED)
// - WITHDRAWN          -> Request Withdrawn (WITHDRAWN)
func MapToDisplayStatus(status string, previousStatus *string) string {
	switch status {
	case "CREATED":
		return "INDEXED"
	case "DATA_ENTRY_IN_PROGRESS":
		if previousStatus != nil && (*previousStatus == "PENDING_QC" || *previousStatus == "PENDING_APPROVAL" || *previousStatus == "REVERTED_DE" || *previousStatus == "REVERTED_QC") {
			return "REVERTED_DE"
		}
		return "INDEXED"
	case "PENDING_QC":
		if previousStatus != nil && (*previousStatus == "PENDING_APPROVAL" || *previousStatus == "REVERTED_QC") {
			return "REVERTED_QC"
		}
		return "DE_COMPLETED"
	case "PENDING_APPROVAL":
		return "QC_COMPLETED"
	case "COMPLETED", "APPROVED":
		return "APPROVED"
	case "REJECTED", "FAILED", "DOCUMENTS_EXPIRED":
		return "REJECTED"
	case "PENDING_DOCUMENTS":
		return "DOCUMENTS_PENDING"
	case "DOCUMENTS_RECEIVED":
		return "DOCUMENTS_RECEIVED"
	case "WITHDRAWN":
		return "WITHDRAWN"
	default:
		return status
	}
}

// MapInputStatusToDBStatuses maps incoming filter statuses (which could be the display statuses
// or internal statuses) to a list of internal database statuses.
func MapInputStatusToDBStatuses(status string) []string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "INDEXED":
		return []string{"CREATED", "DATA_ENTRY_IN_PROGRESS"}
	case "DE_COMPLETED":
		return []string{"PENDING_QC"}
	case "QC_COMPLETED":
		return []string{"PENDING_APPROVAL"}
	case "APPROVED":
		return []string{"COMPLETED", "APPROVED"}
	case "REVERTED_DE":
		return []string{"DATA_ENTRY_IN_PROGRESS"}
	case "REVERTED_QC":
		return []string{"PENDING_QC"}
	case "REJECTED":
		return []string{"REJECTED", "FAILED", "DOCUMENTS_EXPIRED"}
	case "DOCUMENTS_PENDING":
		return []string{"PENDING_DOCUMENTS"}
	case "DOCUMENTS_RECEIVED":
		return []string{"DOCUMENTS_RECEIVED"}
	case "WITHDRAWN":
		return []string{"WITHDRAWN"}
	default:
		return []string{status}
	}
}

