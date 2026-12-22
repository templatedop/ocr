// Package handler — Customer ID (CID) Portal endpoint.
// Portal self-service CID list.
package handler

import (
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
)

// PortalCIDHandler serves the customer-facing CID list.
type PortalCIDHandler struct {
	*serverHandler.Base

	mergeRepo *repo.MergeRepository
	cfg       *config.Config
}

// NewPortalCIDHandler constructs the handler and wires dependencies via Uber FX.
func NewPortalCIDHandler(
	mergeRepo *repo.MergeRepository,
	cfg *config.Config,
) *PortalCIDHandler {
	base := serverHandler.New("PortalCID").
		SetPrefix("/v1").
		AddPrefix("")
	return &PortalCIDHandler{
		Base:      base,
		mergeRepo: mergeRepo,
		cfg:       cfg,
	}
}

// Routes registers the portal CID routes.
func (h *PortalCIDHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.GET("/portal/cid/my-cids", h.MyCids).Name("Portal My CIDs"),
		serverRoute.GET("/cp/portal/cid/my-cids", h.MyCids).Name("Portal My CIDs (CP)"),
		serverRoute.GET("/ap/portal/cid/my-cids", h.MyCids).Name("Portal My CIDs (AP)"),
		serverRoute.GET("/cg/portal/cid/my-cids", h.MyCids).Name("Portal My CIDs (CG)"),
	}
}

// MyCids lists the customer's active and merged CIDs.
func (h *PortalCIDHandler) MyCids(
	sctx *serverRoute.Context,
	req MyCidsRequest,
) (*resp.MyCidsResponse, error) {
	// BR-CIDM-017 / FR-CIDM-010/012: the customer is ALWAYS resolved from the
	// authenticated session. A client-supplied customer_id is never trusted — doing
	// so would allow a portal user to enumerate another customer's CIDs. The request
	// is rejected outright when no authenticated identity is present.
	customerID, ok := cidAuthCustomerID(sctx)
	if !ok || customerID == 0 {
		return nil, &apierrors.AppError{Code: 401, Message: "ERR-CIDM-017: authenticated customer context is required"}
	}

	active, merged, err := h.mergeRepo.MyCids(sctx.Ctx, customerID)
	if err != nil {
		log.Error(sctx.Ctx, "MyCids: failed for customer %d: %v", customerID, err)
		return nil, err
	}
	return resp.NewMyCidsResponse(active, merged), nil
}
