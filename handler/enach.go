// Package handler — SBI e-Mandate (NPCI e-NACH) registration (migration 038).
//
// Five endpoints (plan §6.6):
//
//	POST /v1/enach/mandate/initiate  — build the encrypted payload for the browser
//	POST /v1/enach/mandate/response  — see enach_response.go
//	POST /v1/enach/mandate/verify    — on-demand Double Verification
//	GET  /v1/enach/mandates          — mandate register (list)
//	GET  /v1/enach/mandate/{ref_no}  — mandate detail
//
// Registration is a BROWSER REDIRECT, not a server-to-server call: /initiate
// returns {merchant_code, encdata} and the portal auto-submits a form to SBI.
// The AES key never leaves this service (plan §9.3).
package handler

import (
	"fmt"
	"strings"

	"go.temporal.io/sdk/client"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	apiclient "customer-service/client"
	"customer-service/core/domain"
	"customer-service/core/dto"

	//"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// EnachHandler handles the e-NACH mandate registration endpoints.
type EnachHandler struct {
	*serverHandler.Base

	mandateRepo *repo.EnachMandateRepository
	srRepo      *repo.ServiceRequestRepository
	sbi         *apiclient.SBIEMandateClient
	tc          client.Client
	cfg         *config.Config
}

// NewEnachHandler constructs the handler and wires dependencies via Uber FX.
func NewEnachHandler(
	mandateRepo *repo.EnachMandateRepository,
	srRepo *repo.ServiceRequestRepository,
	sbi *apiclient.SBIEMandateClient,
	tc client.Client,
	cfg *config.Config,
) *EnachHandler {
	base := serverHandler.New("Enach").
		SetPrefix("/v1").
		AddPrefix("")
	return &EnachHandler{
		Base:        base,
		mandateRepo: mandateRepo,
		srRepo:      srRepo,
		sbi:         sbi,
		tc:          tc,
		cfg:         cfg,
	}
}

// Routes registers all e-NACH HTTP routes.
func (h *EnachHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		// serverRoute.POST("/enach/mandate/initiate", h.InitiateMandate).Name("Initiate e-NACH Mandate"),
		// serverRoute.POST("/enach/mandate/response", h.MandateResponse).Name("e-NACH Mandate Response Relay").
		// 	Public(serverRoute.TokenNotRequired),
		// serverRoute.POST("/enach/mandate/verify", h.VerifyMandate).Name("Verify e-NACH Mandate (Double Verification)").
		// 	DependsOn(port.SBIEMandateDV(h.cfg)),
		// serverRoute.GET("/enach/mandates", h.ListMandates).Name("List e-NACH Mandates"),
		// serverRoute.GET("/cp/enach/mandates", h.ListMandates).Name("List e-NACH Mandates (CP)"),
		// serverRoute.GET("/ap/enach/mandates", h.ListMandates).Name("List e-NACH Mandates (AP)"),
		// serverRoute.GET("/cg/enach/mandates", h.ListMandates).Name("List e-NACH Mandates (CG)"),
		// serverRoute.GET("/enach/mandate/:ref_no", h.GetMandate).Name("Get e-NACH Mandate"),
		// serverRoute.GET("/cp/enach/mandate/:ref_no", h.GetMandate).Name("Get e-NACH Mandate (CP)"),
		// serverRoute.GET("/ap/enach/mandate/:ref_no", h.GetMandate).Name("Get e-NACH Mandate (AP)"),
		// serverRoute.GET("/cg/enach/mandate/:ref_no", h.GetMandate).Name("Get e-NACH Mandate (CG)"),
	}
}

// ─── initiate ───────────────────────────────────────────────────────────────

// InitiateMandate runs EnachInitiateWorkflow and returns the encrypted payload
// the browser posts to SBI.
//
// The workflow is AWAITED: the customer is sitting in front of a form and the
// response is the redirect payload itself.
func (h *EnachHandler) InitiateMandate(
	sctx *serverRoute.Context,
	req EnachInitiateRequest,
) (*resp.EnachInitiateResponse, error) {
	// Fail fast and clearly when the environment has not been onboarded, rather
	// than producing a payload SBI cannot read. The merchant key and code are
	// Phase 0 deliverables (plan §3 items 2-3).
	if !h.sbi.HasKey() || h.sbi.MerchantCode == "" {
		log.Error(sctx.Ctx, "InitiateMandate: e-NACH is not configured (key present=%t, merchant_code set=%t)",
			h.sbi.HasKey(), h.sbi.MerchantCode != "")
		return nil, &apierrors.AppError{
			Code:    503,
			Message: "Auto-debit (e-NACH) registration is not available yet. Please try again later.",
		}
	}

	// Consent gates a real Re. 1 debit plus a recurring mandate — refuse at the
	// edge as well as in the activity.
	if !req.ConsentGiven {
		return nil, &apierrors.AppError{
			Code:    422,
			Message: "Please confirm the mandate authorisation before continuing.",
		}
	}
	if req.CustomerID <= 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "customer_id is required"}
	}

	// One workflow per customer+policy in flight. A double-clicked submit
	// collapses onto the same execution rather than minting a second ref_no —
	// and therefore a second Re. 1 charge.
	workflowID := fmt.Sprintf("enach-initiate-%d-%s", req.CustomerID, enachOrDefault(req.PolicyNumber, "nopolicy"))
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.EnachInitiateWorkflow, workflows.EnachInitiateWorkflowInput{
		Request: req.EnachInitiateRequest,
	})
	if err != nil {
		log.Error(sctx.Ctx, "InitiateMandate: failed to start EnachInitiateWorkflow for customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	var result workflows.EnachInitiateWorkflowResult
	if err := we.Get(sctx.Ctx, &result); err != nil {
		log.Error(sctx.Ctx, "InitiateMandate: EnachInitiateWorkflow failed for customer %d: %v", req.CustomerID, err)
		// The workflow's error text is validation-grade and customer-safe (it
		// comes from domain.ValidateMandateInput), so surface it rather than a
		// generic 502 — "first collection date cannot be in the past" is
		// actionable, "something went wrong" is not.
		return nil, &apierrors.AppError{Code: 422, Message: enachCleanWorkflowError(err)}
	}

	log.Info(sctx.Ctx, "InitiateMandate: payload issued ref=%s customer=%d ticket=%s",
		result.RefNo, req.CustomerID, result.TicketNumber)

	return resp.NewEnachInitiateResponse(dto.EnachInitiateResult{
		RefNo:            result.RefNo,
		PostURL:          result.PostURL,
		MerchantCode:     result.MerchantCode,
		EncData:          result.EncData,
		ServiceRequestID: result.ServiceRequestID,
		TicketNumber:     result.TicketNumber,
		Status:           result.Status,
	}), nil
}

// ─── on-demand verification ─────────────────────────────────────────────────

// VerifyMandate runs Double Verification on demand and returns the current
// position.
//
// Used by the status page's polling loop. It AWAITS a verification workflow with
// the initial delay skipped, because a customer watching a spinner must not wait
// out a delay whose purpose is to give the bank settling time — the background
// EnachDoubleVerificationWorkflow started by the response relay already covers
// that case.
//
// Once a mandate is terminal AND verified, this returns the stored position
// without calling the bank at all: re-verifying a settled mandate on every poll
// would hammer SBI for no new information.
func (h *EnachHandler) VerifyMandate(
	sctx *serverRoute.Context,
	req EnachVerifyRequest,
) (*resp.EnachVerifyResponse, error) {
	mandate, found, err := h.mandateRepo.GetByRefNoOK(sctx.Ctx, req.RefNo)
	if err != nil {
		log.Error(sctx.Ctx, "VerifyMandate: failed to load %s: %v", req.RefNo, err)
		return nil, err
	}
	if !found {
		return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("mandate not found: %s", req.RefNo)}
	}

	// Settled and verified — answer from the row.
	if domain.IsEnachTerminal(mandate.Status) && mandate.VerificationStatus != domain.EnachVerificationNotVerified {
		return resp.NewEnachVerifyResponse(dto.EnachDVResult{
			RefNo:              mandate.RefNo,
			SBIRefNo:           enachDeref(mandate.SBIRefNo),
			Status:             mandate.Status,
			StatusDesc:         enachDeref(mandate.StatusDesc),
			VerificationStatus: mandate.VerificationStatus,
			Matched:            mandate.VerificationStatus == domain.EnachVerificationVerified,
			Attempts:           mandate.VerificationAttempts,
			Registered:         mandate.IsRegistered(),
		}), nil
	}

	// A distinct workflow ID per on-demand check, so it cannot collide with the
	// background verification chain for the same ref_no.
	workflowID := fmt.Sprintf("enach-verify-ondemand-%s-%d", req.RefNo, mandate.VerificationAttempts)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.EnachDoubleVerificationWorkflow, workflows.EnachDoubleVerificationWorkflowInput{
		RefNo:            req.RefNo,
		SkipInitialDelay: true,
		// A single attempt: the caller is a polling loop and will ask again.
		MaxAttempts: 1,
	})
	if err != nil {
		log.Error(sctx.Ctx, "VerifyMandate: failed to start verification for %s: %v", req.RefNo, err)
		// Fall back to the stored position rather than failing the poll.
		return resp.NewEnachVerifyResponse(enachStoredDVResult(mandate)), nil
	}

	var result workflows.EnachDoubleVerificationWorkflowResult
	if err := we.Get(sctx.Ctx, &result); err != nil {
		log.Error(sctx.Ctx, "VerifyMandate: verification workflow failed for %s: %v", req.RefNo, err)
		// The bank not answering is not a client error — return what we have and
		// let the polling loop retry.
		return resp.NewEnachVerifyResponse(enachStoredDVResult(mandate)), nil
	}

	return resp.NewEnachVerifyResponse(dto.EnachDVResult{
		RefNo:              result.RefNo,
		SBIRefNo:           result.SBIRefNo,
		Status:             result.Status,
		StatusDesc:         result.StatusDesc,
		VerificationStatus: result.VerificationStatus,
		Matched:            result.VerificationStatus == domain.EnachVerificationVerified,
		Attempts:           result.Attempts,
		Registered:         result.Registered,
		Pending:            !result.Expired && result.Status == domain.EnachStatusPending,
	}), nil
}

// ─── reads ──────────────────────────────────────────────────────────────────

// ListMandates returns the customer's mandate register.
func (h *EnachHandler) ListMandates(
	sctx *serverRoute.Context,
	req EnachListRequest,
) (*resp.EnachMandateListResponse, error) {
	filter := repo.EnachListFilter{
		CustomerID:   req.CustomerID,
		Status:       req.Status,
		PolicyNumber: req.PolicyNumber,
	}
	if req.RegisteredOnly != nil {
		filter.RegisteredOnly = *req.RegisteredOnly
	}
	if req.Limit != nil {
		filter.Limit = *req.Limit
	}

	mandates, err := h.mandateRepo.ListByCustomer(sctx.Ctx, filter)
	if err != nil {
		log.Error(sctx.Ctx, "ListMandates: failed for customer %d: %v", req.CustomerID, err)
		return nil, err
	}

	return resp.NewEnachMandateListResponse(mandates, h.ticketsFor(sctx, mandates)), nil
}

// GetMandate returns one mandate by our reference.
func (h *EnachHandler) GetMandate(
	sctx *serverRoute.Context,
	req EnachGetRequest,
) (*resp.EnachMandateDetailResponse, error) {
	mandate, found, err := h.mandateRepo.GetByRefNoOK(sctx.Ctx, req.RefNo)
	if err != nil {
		log.Error(sctx.Ctx, "GetMandate: failed to load %s: %v", req.RefNo, err)
		return nil, err
	}
	if !found {
		return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("mandate not found: %s", req.RefNo)}
	}

	tickets := h.ticketsFor(sctx, []domain.EnachMandate{*mandate})
	return resp.NewEnachMandateDetailResponse(mandate, tickets), nil
}

// ticketsFor resolves service-request ticket numbers for a set of mandates.
//
// Best-effort by design: a mandate is meaningful without its ticket number, so a
// lookup failure logs and yields a view with an empty ticket rather than
// failing the whole read.
func (h *EnachHandler) ticketsFor(sctx *serverRoute.Context, mandates []domain.EnachMandate) map[string]string {
	if h.srRepo == nil || len(mandates) == 0 {
		return nil
	}
	out := make(map[string]string, len(mandates))
	for i := range mandates {
		requestID := enachDeref(mandates[i].RequestID)
		if requestID == "" || out[requestID] != "" {
			continue
		}
		sr, err := h.srRepo.GetByID(sctx.Ctx, requestID)
		if err != nil {
			log.Error(sctx.Ctx, "ticketsFor: could not load service request %s: %v", requestID, err)
			continue
		}
		if sr != nil {
			out[requestID] = sr.TicketNumber
		}
	}
	return out
}

// ─── helpers ────────────────────────────────────────────────────────────────

// enachStoredDVResult projects the persisted row when a live verification could
// not be performed.
func enachStoredDVResult(m *domain.EnachMandate) dto.EnachDVResult {
	return dto.EnachDVResult{
		RefNo:              m.RefNo,
		SBIRefNo:           enachDeref(m.SBIRefNo),
		Status:             m.Status,
		StatusDesc:         enachDeref(m.StatusDesc),
		VerificationStatus: m.VerificationStatus,
		Matched:            m.VerificationStatus == domain.EnachVerificationVerified,
		Attempts:           m.VerificationAttempts,
		Registered:         m.IsRegistered(),
		Pending:            !domain.IsEnachTerminal(m.Status),
	}
}

// enachDeref returns the pointed-to string, or "" for nil.
func enachDeref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// enachOrDefault substitutes a fallback for an empty value.
func enachOrDefault(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

// enachInternalErrorMarkers are substrings that identify Temporal's own error
// wrapping rather than one of our validation messages.
var enachInternalErrorMarkers = []string{"workflow", "Workflow", "activity", "Activity", "temporal"}

// enachCleanWorkflowError unwraps Temporal's layered error text into something a
// customer can act on.
//
// Temporal wraps an activity failure as "workflow execution error (type: X):
// activity error (type: Y): <our message>". The trailing segment is our own
// validation message — "first collection date cannot be in the past" is
// actionable, whereas the wrapper prefixes are internal machinery that must
// never reach a customer. If no clean segment can be isolated, a generic
// message is returned rather than leaking internals.
func enachCleanWorkflowError(err error) string {
	const fallback = "We could not start the mandate registration. Please check the details and try again."
	if err == nil {
		return fallback
	}
	msg := strings.TrimSpace(err.Error())
	if msg == "" {
		return fallback
	}

	// Walk colon-delimited segments from the right, taking the first that reads
	// like a message of ours rather than Temporal's wrapping.
	remainder := msg
	for {
		idx := strings.LastIndex(remainder, ":")
		if idx < 0 {
			break
		}
		candidate := strings.Trim(strings.TrimSpace(remainder[idx+1:]), ".")
		if len(candidate) > 12 && !enachContainsInternalMarker(candidate) {
			return candidate
		}
		remainder = remainder[:idx]
	}

	if enachContainsInternalMarker(msg) {
		return fallback
	}
	return msg
}

func enachContainsInternalMarker(s string) bool {
	for _, marker := range enachInternalErrorMarkers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}
