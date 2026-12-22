package handler

import (
	"context"
	"customer-service/core/port"
	"customer-service/core/workflowdto"
	resp "customer-service/handler/response"
	"customer-service/workflows"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	temporalsdk "go.temporal.io/sdk/client"
)

// ═══════════════════════════════════════════════════════════════════
// CustomerOnboardingHandler — POST /customers + workflow status polling
// ═══════════════════════════════════════════════════════════════════

type CustomerOnboardingHandler struct {
	*serverHandler.Base
	tc        temporalsdk.Client
	taskQueue string
}

func NewCustomerOnboardingHandler(tc temporalsdk.Client) *CustomerOnboardingHandler {
	base := serverHandler.New("CustomerOnboarding").
		SetPrefix("/v1").
		AddPrefix("")
	return &CustomerOnboardingHandler{
		Base:      base,
		tc:        tc,
		taskQueue: "customer-tq",
	}
}

func (h *CustomerOnboardingHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		// serverRoute.POST("/customers", h.CreateCustomer).Name("Create Customer"),
		serverRoute.GET("/customers/workflows/:workflow_id/status", h.GetWorkflowStatus).Name("Get Workflow Status"),
		serverRoute.GET("/cp/customers/workflows/:workflow_id/status", h.GetWorkflowStatus).Name("Get Workflow Status (CP)"),
		serverRoute.GET("/ap/customers/workflows/:workflow_id/status", h.GetWorkflowStatus).Name("Get Workflow Status (AP)"),
		serverRoute.GET("/cg/customers/workflows/:workflow_id/status", h.GetWorkflowStatus).Name("Get Workflow Status (CG)"),
	}
}

// ─── POST /customers ─────────────────────────────────────────────

func (h *CustomerOnboardingHandler) CreateCustomer(
	sctx *serverRoute.Context,
	req CreateCustomerRequest,
) (*resp.CustomerOnboardingResponse, error) {

	workflowID := "customer-onboard-" + req.IdempotencyKey

	opts := temporalsdk.StartWorkflowOptions{
		ID:                    workflowID,
		TaskQueue:             h.taskQueue,
		WorkflowIDReusePolicy: 3, // REJECT_DUPLICATE
	}

	// Build workflow input from request
	wfInput := req.ToWorkflowInput()

	we, err := h.tc.ExecuteWorkflow(
		sctx.Ctx, opts, workflows.CustomerOnboardingWorkflow, wfInput,
	)
	if err != nil {
		log.Error(sctx.Ctx, "Error starting onboarding workflow: %v", err)
		return nil, err
	}

	log.Info(sctx.Ctx, "Workflow started: id=%s runID=%s", we.GetID(), we.GetRunID())

	// Wait up to 30s for initial state via Update
	updateCtx, cancel := context.WithTimeout(sctx.Ctx, 2*time.Minute)
	defer cancel()

	updateHandle, err := h.tc.UpdateWorkflow(updateCtx, temporalsdk.UpdateWorkflowOptions{
		WorkflowID:   we.GetID(),
		RunID:        we.GetRunID(),
		UpdateName:   workflowdto.UpdateAwaitStaged,
		WaitForStage: temporalsdk.WorkflowUpdateStageCompleted,
	})
	if err != nil {
		log.Error(sctx.Ctx, "Error invoking workflow update: %v", err)
		return nil, err
	}

	var state workflowdto.InitialState
	if err := updateHandle.Get(updateCtx, &state); err != nil {
		// Fall back to Query if Update times out
		if updateCtx.Err() == context.DeadlineExceeded {
			state = h.queryCurrentState(sctx.Ctx, we.GetID())
			if state.Status == "" {
				state.Status = "PROCESSING"
			}
			r := &resp.CustomerOnboardingResponse{
				StatusCodeAndMessage: port.AcceptedSuccess,
				Data: resp.OnboardingData{
					Status:     state.Status,
					WorkflowID: we.GetID(),
					Message:    "Still processing — poll GET /customers/workflows/{id}/status",
				},
			}
			return r, nil
		}
		log.Error(sctx.Ctx, "Workflow update failed: %v", err)
		return nil, err
	}

	r := buildOnboardingResponse(state, we.GetID())
	return r, nil
}

// ─── GET /customers/workflows/:workflow_id/status ────────────────

func (h *CustomerOnboardingHandler) GetWorkflowStatus(
	sctx *serverRoute.Context,
	req WorkflowStatusUri,
) (*resp.WorkflowStatusResponse, error) {

	state := h.queryCurrentState(sctx.Ctx, req.WorkflowID)
	if state.Status == "" {
		state.Status = "UNKNOWN"
	}

	r := &resp.WorkflowStatusResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: resp.OnboardingData{
			Status:            state.Status,
			WorkflowID:        req.WorkflowID,
			ApplicationID:     state.ApplicationID,
			ApplicationNumber: state.ApplicationNumber,
			DedupMatches:      mapDedupMatches(state.DedupMatches),
		},
	}
	return r, nil
}

// ─── Helpers ─────────────────────────────────────────────────────

func (h *CustomerOnboardingHandler) queryCurrentState(
	ctx context.Context,
	workflowID string,
) workflowdto.InitialState {

	queryResp, err := h.tc.QueryWorkflow(ctx, workflowID, "", workflowdto.QueryInitialState)
	if err != nil {
		log.Error(ctx, "Workflow query failed: %v", err)
		return workflowdto.InitialState{}
	}

	var state workflowdto.InitialState
	if err := queryResp.Get(&state); err != nil {
		log.Error(ctx, "Workflow query decode failed: %v", err)
	}
	return state
}

func buildOnboardingResponse(state workflowdto.InitialState, workflowID string) *resp.CustomerOnboardingResponse {
	r := &resp.CustomerOnboardingResponse{}

	switch state.Status {
	case "DUPLICATES_FOUND":
		r.StatusCodeAndMessage = port.FetchSuccess
		r.Data = resp.OnboardingData{
			Status:       state.Status,
			WorkflowID:   workflowID,
			DedupMatches: mapDedupMatches(state.DedupMatches),
			Message:      "Possible duplicates found. Pick one or resubmit with force flag.",
		}

	case "PENDING_CPC":
		r.StatusCodeAndMessage = port.AcceptedSuccess
		r.Data = resp.OnboardingData{
			Status:            state.Status,
			WorkflowID:        workflowID,
			ApplicationID:     state.ApplicationID,
			ApplicationNumber: state.ApplicationNumber,
			Message:           "Application submitted for CPC review.",
		}

	default:
		r.StatusCodeAndMessage = port.AcceptedSuccess
		r.Data = resp.OnboardingData{
			Status:     state.Status,
			WorkflowID: workflowID,
		}
	}
	return r
}

