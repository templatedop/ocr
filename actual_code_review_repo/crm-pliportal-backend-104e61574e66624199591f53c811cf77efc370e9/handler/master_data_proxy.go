package handler

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"
	govalid "gitlab.cept.gov.in/it-2.0-common/n-api-validation"
	govaliderrors "gitlab.cept.gov.in/it-2.0-common/n-api-validation/validation/errors"

	apiclient "customer-service/client"
	"customer-service/core/port"
	resp "customer-service/handler/response"
)

// ─────────────────────────────────────────────────────────────────────────────
// Reference-data wrappers for the PLI customer portal
// (docs/MasterData_BankMaster_Wrapper_APIs.md).
//
//	GET /v1/offices/limited-details?pincode=&office-type=&skip=&limit=  -> bemasterdata
//	GET /v1/offices/pincode-ho?pincode=                                -> bemasterdata
//	GET /v1/offices2/urban-rural?office-id=                            -> bemasterdata
//	GET /v1/cddo-bankmaster/:ifsc_code                                 -> bebankreconciliation
//	GET /v1/deductor/by-office?office_id=                              -> betaxation   (customer)
//	GET /v1/advisor-emp-details/:employee_id                           -> bepis        (customer)
//
// Paths and query names mirror the upstream APIs one-to-one so the frontend
// can move each call by switching only its axios base URL; its access policy
// (src/lib/security/access-policy.js) already classifies these paths PUBLIC.
//
// The office lookups are Public() because the quote and purchase-policy
// funnels call them before any session exists. They expose reference data
// only — no customer or policy identifier goes in or comes out — and are rate
// limited. The IFSC, deductor and employee lookups are only used by logged-in
// journeys, so they stay behind the normal customer authentication.
// ─────────────────────────────────────────────────────────────────────────────

// masterDataProxyRateLimit is the per-route limit for the public lookups.
// Higher than the OTP routes ("5"/"10"): a single quote screen fires the
// pincode, office-list and urban-rural lookups back to back.
const masterDataProxyRateLimit = "20"

var (
	mdpPincodeRe    = regexp.MustCompile(`^[1-9][0-9]{5}$`)
	mdpOfficeTypeRe = regexp.MustCompile(`^[A-Za-z]{1,10}$`)
	// IFSC: 4 bank letters, a literal 0, 6 alphanumerics (RBI format).
	mdpIFSCRe = regexp.MustCompile(`^[A-Z]{4}0[A-Z0-9]{6}$`)
	// Employee IDs are numeric in practice; letters are tolerated, nothing else
	// (the value becomes a URL path segment upstream).
	mdpEmployeeIDRe = regexp.MustCompile(`^[A-Za-z0-9]{1,20}$`)
)

// ─── Request DTOs ────────────────────────────────────────────────────────────

// OfficesLimitedDetailsRequest — query of GET /v1/offices/limited-details.
type OfficesLimitedDetailsRequest struct {
	Pincode    string `form:"pincode" validate:"required,len=6,numeric"`
	OfficeType string `form:"office-type,default=all" validate:"omitempty,alpha,max=10"`
	Skip       uint64 `form:"skip,default=0" validate:"omitempty"`
	Limit      uint64 `form:"limit,default=0" validate:"omitempty"`
}

// PincodeHORequest — query of GET /v1/offices/pincode-ho.
type PincodeHORequest struct {
	Pincode string `form:"pincode" validate:"required,len=6,numeric"`
}

// OfficeUrbanRuralRequest — query of GET /v1/offices2/urban-rural.
type OfficeUrbanRuralRequest struct {
	OfficeID int64 `form:"office-id" validate:"required,gt=0"`
}

// CDDOBankMasterRequest — path of GET /v1/cddo-bankmaster/:ifsc_code.
// Case and surrounding spaces are normalised before validation and lookup.
type CDDOBankMasterRequest struct {
	IFSCCode string `uri:"ifsc_code" validate:"required"`
}

// DeductorByOfficeRequest — query of GET /v1/deductor/by-office.
type DeductorByOfficeRequest struct {
	OfficeID int64 `form:"office_id" validate:"required,gt=0"`
}

// AdvisorEmpDetailsRequest — path of GET /v1/advisor-emp-details/:employee_id.
type AdvisorEmpDetailsRequest struct {
	EmployeeID string `uri:"employee_id" validate:"required"`
}

var (
	_ govalid.Validator = (*DeductorByOfficeRequest)(nil)
	_ govalid.Validator = (*AdvisorEmpDetailsRequest)(nil)
	_ govalid.Validator = (*OfficesLimitedDetailsRequest)(nil)
	_ govalid.Validator = (*PincodeHORequest)(nil)
	_ govalid.Validator = (*OfficeUrbanRuralRequest)(nil)
	_ govalid.Validator = (*CDDOBankMasterRequest)(nil)
)

func mdpErr(typ, path, reason string, value any) govaliderrors.ValidationError {
	return govaliderrors.ValidationError{Reason: reason, Path: path, Type: typ, Value: value}
}

func validateMDPPincode(path, pincode string) *govaliderrors.ValidationError {
	switch {
	case pincode == "":
		e := mdpErr("required", path, "field Pincode is required", pincode)
		return &e
	case !mdpPincodeRe.MatchString(pincode):
		e := mdpErr("format", path, "field Pincode must be a valid 6 digit pincode", pincode)
		return &e
	}
	return nil
}

// normaliseIFSC trims and upper-cases an IFSC code, matching what the portal
// did client-side (`ifscCode.trim().toUpperCase()`).
func normaliseIFSC(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// Validate implements govalid.Validator (hand-written; same error shape as the
// generated validators).
func (t *OfficesLimitedDetailsRequest) Validate() error {
	if t == nil {
		return errors.New("input OfficesLimitedDetailsRequest is nil")
	}
	const p = "OfficesLimitedDetailsRequest."
	var errs govaliderrors.ValidationErrors
	if e := validateMDPPincode(p+"Pincode", t.Pincode); e != nil {
		errs = append(errs, *e)
	}
	if ot := strings.TrimSpace(t.OfficeType); ot != "" && !mdpOfficeTypeRe.MatchString(ot) {
		errs = append(errs, mdpErr("format", p+"OfficeType", "field OfficeType must be 1 to 10 letters (e.g. all)", t.OfficeType))
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// Validate implements govalid.Validator.
func (t *PincodeHORequest) Validate() error {
	if t == nil {
		return errors.New("input PincodeHORequest is nil")
	}
	if e := validateMDPPincode("PincodeHORequest.Pincode", t.Pincode); e != nil {
		return govaliderrors.ValidationErrors{*e}
	}
	return nil
}

// Validate implements govalid.Validator.
func (t *OfficeUrbanRuralRequest) Validate() error {
	if t == nil {
		return errors.New("input OfficeUrbanRuralRequest is nil")
	}
	if t.OfficeID <= 0 {
		return govaliderrors.ValidationErrors{
			mdpErr("gt", "OfficeUrbanRuralRequest.OfficeID", "field OfficeID (office-id) is required and must be greater than 0", t.OfficeID),
		}
	}
	return nil
}

// Validate implements govalid.Validator.
func (t *CDDOBankMasterRequest) Validate() error {
	if t == nil {
		return errors.New("input CDDOBankMasterRequest is nil")
	}
	const path = "CDDOBankMasterRequest.IFSCCode"
	code := normaliseIFSC(t.IFSCCode)
	switch {
	case code == "":
		return govaliderrors.ValidationErrors{mdpErr("required", path, "field IFSCCode is required", t.IFSCCode)}
	case !mdpIFSCRe.MatchString(code):
		return govaliderrors.ValidationErrors{
			mdpErr("format", path, "field IFSCCode must be 11 characters: 4 letters, 0, then 6 letters or digits", t.IFSCCode),
		}
	}
	return nil
}

// Validate implements govalid.Validator.
func (t *DeductorByOfficeRequest) Validate() error {
	if t == nil {
		return errors.New("input DeductorByOfficeRequest is nil")
	}
	if t.OfficeID <= 0 {
		return govaliderrors.ValidationErrors{
			mdpErr("gt", "DeductorByOfficeRequest.OfficeID", "field OfficeID (office_id) is required and must be greater than 0", t.OfficeID),
		}
	}
	return nil
}

// Validate implements govalid.Validator.
func (t *AdvisorEmpDetailsRequest) Validate() error {
	if t == nil {
		return errors.New("input AdvisorEmpDetailsRequest is nil")
	}
	if !mdpEmployeeIDRe.MatchString(strings.TrimSpace(t.EmployeeID)) {
		return govaliderrors.ValidationErrors{
			mdpErr("format", "AdvisorEmpDetailsRequest.EmployeeID", "field EmployeeID must be 1 to 20 letters or digits", t.EmployeeID),
		}
	}
	return nil
}

// ─── Handler ─────────────────────────────────────────────────────────────────

// MasterDataProxyHandler serves the reference-data wrappers.
type MasterDataProxyHandler struct {
	*serverHandler.Base

	mdm       *apiclient.MasterDataClient
	bankRecon *apiclient.BankReconClient
	taxation  *apiclient.TaxationClient
	bepis     *apiclient.BepisClient
	cfg       *config.Config
}

// NewMasterDataProxyHandler constructs the handler (wired via Uber FX).
func NewMasterDataProxyHandler(
	mdm *apiclient.MasterDataClient,
	bankRecon *apiclient.BankReconClient,
	taxation *apiclient.TaxationClient,
	bepis *apiclient.BepisClient,
	cfg *config.Config,
) *MasterDataProxyHandler {
	base := serverHandler.New("MasterDataProxy").
		SetPrefix("/v1").
		AddPrefix("")
	return &MasterDataProxyHandler{
		Base:      base,
		mdm:       mdm,
		bankRecon: bankRecon,
		taxation:  taxation,
		bepis:     bepis,
		cfg:       cfg,
	}
}

// Routes registers the wrapper routes.
func (h *MasterDataProxyHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.GET("/offices/limited-details", h.GetOfficesLimitedDetails).Name("Offices by Pincode (bemasterdata)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficesLimitedDetails(h.cfg)),
		serverRoute.GET("/cp/offices/limited-details", h.GetOfficesLimitedDetails).Name("Offices by Pincode (bemasterdata) (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficesLimitedDetails(h.cfg)),
		serverRoute.GET("/ap/offices/limited-details", h.GetOfficesLimitedDetails).Name("Offices by Pincode (bemasterdata) (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficesLimitedDetails(h.cfg)),
		serverRoute.GET("/cg/offices/limited-details", h.GetOfficesLimitedDetails).Name("Offices by Pincode (bemasterdata) (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficesLimitedDetails(h.cfg)),
		serverRoute.GET("/crm/offices/limited-details", h.GetOfficesLimitedDetails).Name("Offices by Pincode (bemasterdata) (CRM)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficesLimitedDetails(h.cfg)),
		serverRoute.GET("/offices/pincode-ho", h.GetPincodeHO).Name("Head Office by Pincode (bemasterdata)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataPincodeHO(h.cfg)),
		serverRoute.GET("/cp/offices/pincode-ho", h.GetPincodeHO).Name("Head Office by Pincode (bemasterdata) (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataPincodeHO(h.cfg)),
		serverRoute.GET("/ap/offices/pincode-ho", h.GetPincodeHO).Name("Head Office by Pincode (bemasterdata) (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataPincodeHO(h.cfg)),
		serverRoute.GET("/cg/offices/pincode-ho", h.GetPincodeHO).Name("Head Office by Pincode (bemasterdata) (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataPincodeHO(h.cfg)),
		serverRoute.GET("/offices2/urban-rural", h.GetOfficeUrbanRural).Name("Office Urban/Rural (bemasterdata)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficeUrbanRural(h.cfg)),
		serverRoute.GET("/cp/offices2/urban-rural", h.GetOfficeUrbanRural).Name("Office Urban/Rural (bemasterdata) (CP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficeUrbanRural(h.cfg)),
		serverRoute.GET("/ap/offices2/urban-rural", h.GetOfficeUrbanRural).Name("Office Urban/Rural (bemasterdata) (AP)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficeUrbanRural(h.cfg)),
		serverRoute.GET("/cg/offices2/urban-rural", h.GetOfficeUrbanRural).Name("Office Urban/Rural (bemasterdata) (CG)").
			Public(serverRoute.TokenNotRequired).
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.MasterDataOfficeUrbanRural(h.cfg)),
		// Not Public: bebankreconciliation needs the customer's token anyway,
		// and every portal caller (bank details, e-NACH, claims, free-look) is
		// a logged-in journey.
		serverRoute.GET("/cddo-bankmaster/:ifsc_code", h.GetCDDOBankMaster).Name("Bank by IFSC (bebankreconciliation)").
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.BankReconCDDOBankMaster(h.cfg)),
		serverRoute.GET("/cp/cddo-bankmaster/:ifsc_code", h.GetCDDOBankMaster).Name("Bank by IFSC (bebankreconciliation) (CP)").
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.BankReconCDDOBankMaster(h.cfg)),
		serverRoute.GET("/ap/cddo-bankmaster/:ifsc_code", h.GetCDDOBankMaster).Name("Bank by IFSC (bebankreconciliation) (AP)").
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.BankReconCDDOBankMaster(h.cfg)),
		serverRoute.GET("/cg/cddo-bankmaster/:ifsc_code", h.GetCDDOBankMaster).Name("Bank by IFSC (bebankreconciliation) (CG)").
			RateLimit(masterDataProxyRateLimit).
			DependsOn(port.BankReconCDDOBankMaster(h.cfg)),
		serverRoute.GET("/deductor/by-office", h.GetDeductorByOffice).Name("Deductor (TAN) by Office (betaxation)").
			DependsOn(port.TaxationDeductorDetails(h.cfg)),
		serverRoute.GET("/cp/deductor/by-office", h.GetDeductorByOffice).Name("Deductor (TAN) by Office (betaxation) (CP)").
			DependsOn(port.TaxationDeductorDetails(h.cfg)),
		serverRoute.GET("/ap/deductor/by-office", h.GetDeductorByOffice).Name("Deductor (TAN) by Office (betaxation) (AP)").
			DependsOn(port.TaxationDeductorDetails(h.cfg)),
		serverRoute.GET("/cg/deductor/by-office", h.GetDeductorByOffice).Name("Deductor (TAN) by Office (betaxation) (CG)").
			DependsOn(port.TaxationDeductorDetails(h.cfg)),
		serverRoute.GET("/crm/deductor/by-office", h.GetDeductorByOffice).Name("Deductor (TAN) by Office (betaxation) (CRM)").
			DependsOn(port.TaxationDeductorDetails(h.cfg)),
		serverRoute.GET("/advisor-emp-details/:employee_id", h.GetAdvisorEmpDetails).Name("Employee / Advisor Details (bepis)").
			DependsOn(port.BepisAdvisorEmpDetails(h.cfg)),
		serverRoute.GET("/cp/advisor-emp-details/:employee_id", h.GetAdvisorEmpDetails).Name("Employee / Advisor Details (bepis) (CP)").
			DependsOn(port.BepisAdvisorEmpDetails(h.cfg)),
		serverRoute.GET("/ap/advisor-emp-details/:employee_id", h.GetAdvisorEmpDetails).Name("Employee / Advisor Details (bepis) (AP)").
			DependsOn(port.BepisAdvisorEmpDetails(h.cfg)),
		serverRoute.GET("/cg/advisor-emp-details/:employee_id", h.GetAdvisorEmpDetails).Name("Employee / Advisor Details (bepis) (CG)").
			DependsOn(port.BepisAdvisorEmpDetails(h.cfg)),
	}
}

// GetOfficesLimitedDetails handles GET /v1/offices/limited-details.
func (h *MasterDataProxyHandler) GetOfficesLimitedDetails(
	sctx *serverRoute.Context,
	req OfficesLimitedDetailsRequest,
) (*resp.OfficesLimitedDetailsResponse, error) {
	officeType := strings.TrimSpace(req.OfficeType)
	if officeType == "" {
		officeType = "all"
	}
	env, err := h.mdm.GetOfficesLimitedDetails(upstreamCtx(sctx), apiclient.OfficesLimitedDetailsQuery{
		Pincode:    req.Pincode,
		OfficeType: officeType,
		Skip:       req.Skip,
		Limit:      req.Limit,
	})
	if err != nil {
		log.Error(sctx.Ctx, "GetOfficesLimitedDetails: pincode=%s office-type=%s: %v", req.Pincode, officeType, err)
		return nil, upstreamAppError("master data service", err)
	}
	return resp.NewOfficesLimitedDetailsResponse(env.Message, env.Data), nil
}

// GetPincodeHO handles GET /v1/offices/pincode-ho.
func (h *MasterDataProxyHandler) GetPincodeHO(
	sctx *serverRoute.Context,
	req PincodeHORequest,
) (*resp.PincodeHOResponse, error) {
	env, err := h.mdm.GetPincodeHO(upstreamCtx(sctx), req.Pincode)
	if err != nil {
		log.Error(sctx.Ctx, "GetPincodeHO: pincode=%s: %v", req.Pincode, err)
		return nil, upstreamAppError("master data service", err)
	}
	return resp.NewPincodeHOResponse(env.Message, env.Data), nil
}

// GetOfficeUrbanRural handles GET /v1/offices2/urban-rural.
func (h *MasterDataProxyHandler) GetOfficeUrbanRural(
	sctx *serverRoute.Context,
	req OfficeUrbanRuralRequest,
) (*resp.OfficeUrbanRuralResponse, error) {
	env, err := h.mdm.GetOfficeUrbanRural(upstreamCtx(sctx), req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "GetOfficeUrbanRural: office-id=%d: %v", req.OfficeID, err)
		return nil, upstreamAppError("master data service", err)
	}
	return resp.NewOfficeUrbanRuralResponse(env.Message, env.Data), nil
}

// GetCDDOBankMaster handles GET /v1/cddo-bankmaster/:ifsc_code.
func (h *MasterDataProxyHandler) GetCDDOBankMaster(
	sctx *serverRoute.Context,
	req CDDOBankMasterRequest,
) (*resp.CDDOBankMasterResponse, error) {
	ifsc := normaliseIFSC(req.IFSCCode)
	// Re-checked here so the lookup never runs on an unvalidated code, whether
	// or not the framework already invoked Validate().
	if !mdpIFSCRe.MatchString(ifsc) {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("invalid IFSC code %q", req.IFSCCode)}
	}
	env, err := h.bankRecon.GetCDDOBankByIFSC(upstreamCtx(sctx), ifsc)
	if err != nil {
		log.Error(sctx.Ctx, "GetCDDOBankMaster: ifsc=%s: %v", ifsc, err)
		return nil, upstreamAppError("bank master service", err)
	}
	return resp.NewCDDOBankMasterResponse(env.Message, env.Data), nil
}

// GetDeductorByOffice handles GET /v1/deductor/by-office.
func (h *MasterDataProxyHandler) GetDeductorByOffice(
	sctx *serverRoute.Context,
	req DeductorByOfficeRequest,
) (*resp.DeductorByOfficeResponse, error) {
	env, err := h.taxation.GetDeductorsByOfficeRaw(upstreamCtx(sctx), req.OfficeID)
	if err != nil {
		log.Error(sctx.Ctx, "GetDeductorByOffice: office_id=%d: %v", req.OfficeID, err)
		return nil, upstreamAppError("taxation service", err)
	}
	return resp.NewDeductorByOfficeResponse(env.Message, env.Data), nil
}

// GetAdvisorEmpDetails handles GET /v1/advisor-emp-details/:employee_id.
func (h *MasterDataProxyHandler) GetAdvisorEmpDetails(
	sctx *serverRoute.Context,
	req AdvisorEmpDetailsRequest,
) (*resp.AdvisorEmpDetailsResponse, error) {
	employeeID := strings.TrimSpace(req.EmployeeID)
	if !mdpEmployeeIDRe.MatchString(employeeID) {
		return nil, &apierrors.AppError{Code: 422, Message: "invalid employee ID"}
	}
	env, err := h.bepis.GetAdvisorEmpDetails(upstreamCtx(sctx), employeeID)
	if err != nil {
		log.Error(sctx.Ctx, "GetAdvisorEmpDetails: employee_id=%s: %v", employeeID, err)
		return nil, upstreamAppError("employee details service", err)
	}
	return resp.NewAdvisorEmpDetailsResponse(env.Message, env.Data), nil
}

// upstreamCtx is the context for an upstream lookup: the request context plus
// the caller's Authorization header, forwarded as-is (see
// apiclient.WithForwardedAuthorization). Without it bebankreconciliation
// rejects the call. Calls with no token go out anonymously, as before.
func upstreamCtx(sctx *serverRoute.Context) context.Context {
	return apiclient.WithForwardedAuthorization(sctx.Ctx, cidHeaders(sctx).Get("Authorization"))
}

// ─── Error mapping ───────────────────────────────────────────────────────────

// upstreamAppError maps a wrapper failure onto the status the portal acts on:
//
//	transport failure (timeout/DNS/refused)  -> 503  retry; the input may be fine
//	upstream 404 (HTTP or envelope)          -> 404  no record (purchase-policy
//	                                                 already treats 404 as "no offices")
//	upstream 400 / 422                       -> same  the upstream rejected the input
//	anything else (5xx, 401/403, bad JSON)   -> 502  upstream problem, not the caller's
//
// Only the upstream envelope's own message is surfaced. URLs, internal hosts
// and raw bodies stay in the log line written by the caller.
func upstreamAppError(serviceLabel string, err error) *apierrors.AppError {
	var ue *apiclient.UpstreamError
	if !errors.As(err, &ue) {
		return &apierrors.AppError{Code: 502, Message: serviceLabel + " returned an unusable response"}
	}
	switch {
	case ue.Unavailable:
		return &apierrors.AppError{Code: 503, Message: serviceLabel + " is unavailable — please retry"}
	case ue.HTTPStatus == 404:
		return &apierrors.AppError{Code: 404, Message: upstreamMessageOr(ue.Message, "no matching record found")}
	case ue.HTTPStatus == 400:
		return &apierrors.AppError{Code: 400, Message: upstreamMessageOr(ue.Message, "request rejected by "+serviceLabel)}
	case ue.HTTPStatus == 422:
		return &apierrors.AppError{Code: 422, Message: upstreamMessageOr(ue.Message, "request rejected by "+serviceLabel)}
	default:
		return &apierrors.AppError{Code: 502, Message: serviceLabel + " returned an unusable response"}
	}
}

// upstreamMessageOr returns the upstream message, bounded, or fallback.
func upstreamMessageOr(msg, fallback string) string {
	const maxRunes = 200
	msg = strings.TrimSpace(msg)
	if msg == "" {
		return fallback
	}
	if utf8.RuneCountInString(msg) > maxRunes {
		r := []rune(msg)
		msg = string(r[:maxRunes]) + "…"
	}
	return msg
}
