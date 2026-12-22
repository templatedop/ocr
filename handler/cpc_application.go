package handler

import (
	"customer-service/core/port"
	"customer-service/core/workflowdto"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	temporalsdk "go.temporal.io/sdk/client"
)

// ═══════════════════════════════════════════════════════════════════
// CPCApplicationHandler — CPC operator dashboard endpoints
// ═══════════════════════════════════════════════════════════════════

type CPCApplicationHandler struct {
	*serverHandler.Base
	svc *repo.CPCApplicationRepository
	tc  temporalsdk.Client
}

func NewCPCApplicationHandler(
	svc *repo.CPCApplicationRepository,
	tc temporalsdk.Client,
) *CPCApplicationHandler {
	base := serverHandler.New("CPCApplications").
		SetPrefix("/v1").
		AddPrefix("")
	return &CPCApplicationHandler{
		Base: base,
		svc:  svc,
		tc:   tc,
	}
}

func (h *CPCApplicationHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.GET("/cpc/applications", h.ListCPCApplications).Name("List CPC Applications"),
		serverRoute.GET("/cp/cpc/applications", h.ListCPCApplications).Name("List CPC Applications (CP)"),
		serverRoute.GET("/ap/cpc/applications", h.ListCPCApplications).Name("List CPC Applications (AP)"),
		serverRoute.GET("/cg/cpc/applications", h.ListCPCApplications).Name("List CPC Applications (CG)"),
		serverRoute.GET("/cpc/applications/:id", h.GetCPCApplicationByID).Name("Get CPC Application By ID"),
		serverRoute.GET("/cp/cpc/applications/:id", h.GetCPCApplicationByID).Name("Get CPC Application By ID (CP)"),
		serverRoute.GET("/ap/cpc/applications/:id", h.GetCPCApplicationByID).Name("Get CPC Application By ID (AP)"),
		serverRoute.GET("/cg/cpc/applications/:id", h.GetCPCApplicationByID).Name("Get CPC Application By ID (CG)"),
		serverRoute.POST("/cpc/applications/:id/approve", h.ApproveCPCApplication).Name("Approve CPC Application").UserId("reviewed_by"),
		serverRoute.POST("/cp/cpc/applications/:id/approve", h.ApproveCPCApplication).Name("Approve CPC Application (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/cpc/applications/:id/approve", h.ApproveCPCApplication).Name("Approve CPC Application (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/cpc/applications/:id/approve", h.ApproveCPCApplication).Name("Approve CPC Application (CG)").UserId("reviewed_by"),
		serverRoute.POST("/cpc/applications/:id/reject", h.RejectCPCApplication).Name("Reject CPC Application").UserId("reviewed_by"),
		serverRoute.POST("/cp/cpc/applications/:id/reject", h.RejectCPCApplication).Name("Reject CPC Application (CP)").UserId("reviewed_by"),
		serverRoute.POST("/ap/cpc/applications/:id/reject", h.RejectCPCApplication).Name("Reject CPC Application (AP)").UserId("reviewed_by"),
		serverRoute.POST("/cg/cpc/applications/:id/reject", h.RejectCPCApplication).Name("Reject CPC Application (CG)").UserId("reviewed_by"),
	}
}

// ─── GET /cpc/applications ───────────────────────────────────────

func (h *CPCApplicationHandler) ListCPCApplications(
	sctx *serverRoute.Context,
	req ListCPCApplicationsParams,
) (*resp.CPCApplicationsListResponse, error) {

	status := req.Status
	if status == "" {
		status = "PENDING_REVIEW"
	}

	results, totalCount, err := h.svc.List(
		sctx.Ctx, status, req.Skip, req.Limit, req.OrderBy, req.SortType,
	)
	if err != nil {
		log.Error(sctx.Ctx, "Error fetching cpc applications: %v", err)
		return nil, err
	}

	r := &resp.CPCApplicationsListResponse{
		StatusCodeAndMessage: port.ListSuccess,
		MetaDataResponse:     port.NewMetaDataResponse(req.Skip, req.Limit, int(totalCount)),
		Data:                 resp.NewCPCApplicationSummaryListResponse(results),
	}
	return r, nil
}

// ─── GET /cpc/applications/:id ───────────────────────────────────

func (h *CPCApplicationHandler) GetCPCApplicationByID(
	sctx *serverRoute.Context,
	req CPCApplicationIDUri,
) (*resp.CPCApplicationFetchResponse, error) {

	result, err := h.svc.FindByID(sctx.Ctx, req.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "CPC application not found with ID: %d", req.ID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("CPC application %d not found", req.ID)}
		}
		log.Error(sctx.Ctx, "Error fetching cpc application: %v", err)
		return nil, err
	}

	r := &resp.CPCApplicationFetchResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 resp.NewCPCApplicationDetailResponse(result),
	}
	return r, nil
}

// ─── POST /cpc/applications/:id/approve ──────────────────────────

func (h *CPCApplicationHandler) ApproveCPCApplication(
	sctx *serverRoute.Context,
	req ApproveCPCApplicationRequest,
) (*resp.CPCApplicationActionResponse, error) {

	app, err := h.svc.FindByID(sctx.Ctx, req.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "CPC application not found with ID: %d", req.ID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("CPC application %d not found", req.ID)}
		}
		log.Error(sctx.Ctx, "Error fetching cpc application: %v", err)
		return nil, err
	}

	if app.Status != "PENDING_REVIEW" {
		log.Error(sctx.Ctx, "Cannot approve application in status: %s", app.Status)
		return nil, fmt.Errorf("application is %s, cannot approve", app.Status)
	}

	sig := workflowdto.CPCApproveSignal{
		ReviewedBy:  req.ReviewedBy,
		ReviewNotes: req.ReviewNotes,
	}

	err = h.tc.SignalWorkflow(
		sctx.Ctx, app.WorkflowID, "", workflowdto.SignalCPCApprove, sig,
	)
	if err != nil {
		log.Error(sctx.Ctx, "Error sending approval signal: %v", err)
		return nil, err
	}

	log.Info(sctx.Ctx, "Approval signal sent for application %d", req.ID)

	r := &resp.CPCApplicationActionResponse{
		StatusCodeAndMessage: port.AcceptedSuccess,
		Data: resp.ActionData{
			ApplicationID: req.ID,
			Status:        "APPROVAL_SIGNAL_SENT",
			Message:       "approval signal sent to workflow",
		},
	}
	return r, nil
}

// ─── POST /cpc/applications/:id/reject ───────────────────────────

func (h *CPCApplicationHandler) RejectCPCApplication(
	sctx *serverRoute.Context,
	req RejectCPCApplicationRequest,
) (*resp.CPCApplicationActionResponse, error) {

	app, err := h.svc.FindByID(sctx.Ctx, req.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "CPC application not found with ID: %d", req.ID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("CPC application %d not found", req.ID)}
		}
		log.Error(sctx.Ctx, "Error fetching cpc application: %v", err)
		return nil, err
	}

	if app.Status != "PENDING_REVIEW" {
		log.Error(sctx.Ctx, "Cannot reject application in status: %s", app.Status)
		return nil, fmt.Errorf("application is %s, cannot reject", app.Status)
	}

	sig := workflowdto.CPCRejectSignal{
		ReviewedBy:      req.ReviewedBy,
		RejectionReason: req.RejectionReason,
		ReviewNotes:     req.ReviewNotes,
	}

	err = h.tc.SignalWorkflow(
		sctx.Ctx, app.WorkflowID, "", workflowdto.SignalCPCReject, sig,
	)
	if err != nil {
		log.Error(sctx.Ctx, "Error sending rejection signal: %v", err)
		return nil, err
	}

	log.Info(sctx.Ctx, "Rejection signal sent for application %d", req.ID)

	r := &resp.CPCApplicationActionResponse{
		StatusCodeAndMessage: port.AcceptedSuccess,
		Data: resp.ActionData{
			ApplicationID: req.ID,
			Status:        "REJECTION_SIGNAL_SENT",
			Message:       "rejection signal sent to workflow",
		},
	}
	return r, nil
}
