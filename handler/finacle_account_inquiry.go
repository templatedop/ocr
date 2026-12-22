package handler

import (
	"errors"
	"strings"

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
// Finacle Core Banking (CBS) wrapper.
//
//	GET /v1/crm/core-banking/accounts/:account_number  -> Finacle FIXML AcctInq
//	    (fihttp, finacle.posturl)
//
// Unlike the JSON reference-data wrappers (handler/master_data_proxy.go),
// Finacle speaks FIXML over a single POST endpoint, so this handler builds a
// plain REST path for the frontend and lets apiclient.FinacleClient own all
// FIXML/XML concerns. Requires the normal customer/agent auth — this exposes
// a live bank account balance, unlike the public office/pincode lookups.
// ─────────────────────────────────────────────────────────────────────────────

const (
	finacleServiceLabel   = "core banking service"
	finacleProxyRateLimit = "10"
)

// FinacleAccountInquiryHandler serves the Finacle AcctInq wrapper.
type FinacleAccountInquiryHandler struct {
	*serverHandler.Base
	finacle *apiclient.FinacleClient
	cfg     *config.Config
}

// NewFinacleAccountInquiryHandler constructs the handler (wired via Uber FX).
func NewFinacleAccountInquiryHandler(finacle *apiclient.FinacleClient, cfg *config.Config) *FinacleAccountInquiryHandler {
	base := serverHandler.New("FinacleAccountInquiry").
		SetPrefix("/v1").
		AddPrefix("")
	return &FinacleAccountInquiryHandler{Base: base, finacle: finacle, cfg: cfg}
}

// Routes registers the wrapper route. It is served on the /crm channel only.
// It is a GET with only a path parameter, so it declares no .UserId() field.
func (h *FinacleAccountInquiryHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.GET("/crm/core-banking/accounts/:account_number", h.GetAccountInquiry).
			Name("Account Inquiry (Finacle CBS) (CRM)").
			RateLimit(finacleProxyRateLimit).
			DependsOn(port.FinacleAcctInq(h.cfg)),
	}
}

// GetAccountInquiry handles GET /v1/crm/core-banking/accounts/:account_number.
func (h *FinacleAccountInquiryHandler) GetAccountInquiry(
	sctx *serverRoute.Context,
	req AccountInquiryRequest,
) (*resp.FinacleAccountInquiryResponse, error) {
	acct := strings.TrimSpace(req.AccountNumber)
	rs, err := h.finacle.AcctInq(sctx.Ctx, acct)
	if err != nil {
		log.Error(sctx.Ctx, "GetAccountInquiry: account_number=%s: %v", maskAccountNumber(acct), err)
		return nil, finacleAppError(err)
	}
	return resp.NewFinacleAccountInquiryResponse(rs), nil
}

// maskAccountNumber keeps only the last 4 digits, matching this org's
// existing direct Finacle caller (cbs-api.js: maskAccountNumber) so account
// numbers are never written in full to logs from either place.
func maskAccountNumber(acct string) string {
	if len(acct) <= 4 {
		return "****"
	}
	return strings.Repeat("*", len(acct)-4) + acct[len(acct)-4:]
}

// ─── Error mapping ───────────────────────────────────────────────────────────

// finacleAppError maps a FinacleClient failure onto the status the portal
// acts on:
//
//	transport failure / missing credentials / endpoint  -> 503  retry
//	anything else (non-SUCCESS host transaction, bad XML, 4xx/5xx HTTP)
//	                                                     -> 502  upstream problem
//
// No 404 mapping yet: the one sample available never exercised "account not
// found", so there is nothing to tell that case apart from any other
// non-SUCCESS status (see FinacleClient.finacleStatusMessage). Narrow this
// once Finacle's actual fault/reason codes for AcctInq are known.
func finacleAppError(err error) *apierrors.AppError {
	var fe *apiclient.FinacleError
	if !errors.As(err, &fe) {
		return &apierrors.AppError{Code: 502, Message: finacleServiceLabel + " returned an unusable response"}
	}
	if fe.Unavailable {
		return &apierrors.AppError{Code: 503, Message: finacleServiceLabel + " is unavailable — please retry"}
	}
	msg := strings.TrimSpace(fe.Message)
	if msg == "" {
		msg = finacleServiceLabel + " returned an unusable response"
	}
	return &apierrors.AppError{Code: 502, Message: msg}
}
