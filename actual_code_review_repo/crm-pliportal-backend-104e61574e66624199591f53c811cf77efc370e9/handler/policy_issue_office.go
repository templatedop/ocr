package handler

import (
	"encoding/json"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	apiclient "customer-service/client"
	"customer-service/core/port"
	resp "customer-service/handler/response"
)

// ─────────────────────────────────────────────────────────────────────────────
// Office lookup wrapper.
//
//	GET /v1/office?office_id=  ->  beimspolicyissue GET /v1/office?office_id=
//
// The path and query name mirror the upstream API so the frontend can move the
// call by switching only its base URL. The upstream record is decoded into
// resp.BEIMSOfficeDetails and returned under `data`; failures are mapped by
// upstreamAppError (503 unreachable/timeout, 404 unknown office, 400/422
// rejected input, 502 anything else).
// ─────────────────────────────────────────────────────────────────────────────

const policyIssueServiceLabel = "policy issue service"

// PolicyIssueOfficeHandler serves the beimspolicyissue office wrapper.
type PolicyIssueOfficeHandler struct {
	*serverHandler.Base
	policyIssue *apiclient.PolicyIssueClient
	cfg         *config.Config
}

// NewPolicyIssueOfficeHandler constructs the handler (wired via Uber FX).
func NewPolicyIssueOfficeHandler(policyIssue *apiclient.PolicyIssueClient, cfg *config.Config) *PolicyIssueOfficeHandler {
	base := serverHandler.New("PolicyIssueOffice").
		SetPrefix("/v1").
		AddPrefix("")
	return &PolicyIssueOfficeHandler{Base: base, policyIssue: policyIssue, cfg: cfg}
}

// Routes registers the wrapper route (base, /cp, /ap and /cg).
func (h *PolicyIssueOfficeHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.GET("/office", h.GetOffice).Name("Office Details (beimspolicyissue)").
			DependsOn(port.PolicyIssueOffice(h.cfg)),
		serverRoute.GET("/cp/office", h.GetOffice).Name("Office Details (beimspolicyissue) (CP)").
			DependsOn(port.PolicyIssueOffice(h.cfg)),
		serverRoute.GET("/ap/office", h.GetOffice).Name("Office Details (beimspolicyissue) (AP)").
			DependsOn(port.PolicyIssueOffice(h.cfg)),
		serverRoute.GET("/cg/office", h.GetOffice).Name("Office Details (beimspolicyissue) (CG)").
			DependsOn(port.PolicyIssueOffice(h.cfg)),
	}
}

// GetOffice handles GET /v1/office.
func (h *PolicyIssueOfficeHandler) GetOffice(
	sctx *serverRoute.Context,
	req GetBEIMSOfficeRequest,
) (*resp.BEIMSOfficeResponse, error) {
	env, err := h.policyIssue.GetOffice(upstreamCtx(sctx), req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "GetOffice: office_id=%d: %v", req.OfficeID, err)
		return nil, upstreamAppError(policyIssueServiceLabel, err)
	}

	var office resp.BEIMSOfficeDetails
	if err := json.Unmarshal(env.Data, &office); err != nil {
		log.Error(sctx.Ctx, "GetOffice: office_id=%d: decode office: %v", req.OfficeID, err)
		return nil, &apierrors.AppError{Code: 502, Message: policyIssueServiceLabel + " returned an unusable response"}
	}
	if office.OfficeID == 0 {
		log.Warn(sctx.Ctx, "GetOffice: office_id=%d: upstream returned no office_id", req.OfficeID)
		return nil, &apierrors.AppError{Code: 404, Message: "office not found"}
	}
	return resp.NewBEIMSOfficeResponse(env.Message, office), nil
}
