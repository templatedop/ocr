// Package response — SBI e-Mandate (NPCI e-NACH) responses (migration 038).
package response

import (
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/core/port"
	"customer-service/utils/sbicrypto"
)

// ─── initiate ───────────────────────────────────────────────────────────────

// EnachInitiateResponse is the top-level response for POST
// /v1/enach/mandate/initiate. `data` carries everything the browser needs to
// auto-submit the form POST to SBI.
type EnachInitiateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      dto.EnachInitiateResult `json:"data"`
}

// NewEnachInitiateResponse constructs the initiate response.
func NewEnachInitiateResponse(data dto.EnachInitiateResult) *EnachInitiateResponse {
	return &EnachInitiateResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data:                 data,
	}
}

// ─── response relay ─────────────────────────────────────────────────────────

// EnachResponseAck is the top-level response for POST
// /v1/enach/mandate/response — the relay of SBI's return POST.
//
// Returned to our own Next.js route handler, not to SBI, so it is shaped for the
// redirect decision that route has to make: it needs the ref_no to build the
// status-page URL.
type EnachResponseAck struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      dto.EnachResponseResult `json:"data"`
}

// NewEnachResponseAck constructs the relay response.
func NewEnachResponseAck(data dto.EnachResponseResult) *EnachResponseAck {
	return &EnachResponseAck{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: 200,
			Success:    true,
			Message:    "mandate response processed",
		},
		Data: data,
	}
}

// ─── verify ─────────────────────────────────────────────────────────────────

// EnachVerifyResponse is the top-level response for POST
// /v1/enach/mandate/verify.
type EnachVerifyResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      dto.EnachDVResult `json:"data"`
}

// NewEnachVerifyResponse constructs the verify response.
func NewEnachVerifyResponse(data dto.EnachDVResult) *EnachVerifyResponse {
	return &EnachVerifyResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 data,
	}
}

// ─── reads ──────────────────────────────────────────────────────────────────

// EnachMandateListResponse is the top-level response for GET /v1/enach/mandates.
type EnachMandateListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      []dto.EnachMandateView `json:"data"`
	Count                     int                    `json:"count"`
}

// NewEnachMandateListResponse constructs the list response.
func NewEnachMandateListResponse(mandates []domain.EnachMandate, ticketByRequestID map[string]string) *EnachMandateListResponse {
	views := make([]dto.EnachMandateView, 0, len(mandates))
	for i := range mandates {
		views = append(views, NewEnachMandateView(&mandates[i], ticketByRequestID))
	}
	return &EnachMandateListResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 views,
		Count:                len(views),
	}
}

// EnachMandateDetailResponse is the top-level response for GET
// /v1/enach/mandate/{ref_no}.
type EnachMandateDetailResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      dto.EnachMandateView `json:"data"`
}

// NewEnachMandateDetailResponse constructs the detail response.
func NewEnachMandateDetailResponse(m *domain.EnachMandate, ticketByRequestID map[string]string) *EnachMandateDetailResponse {
	return &EnachMandateDetailResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 NewEnachMandateView(m, ticketByRequestID),
	}
}

// NewEnachMandateView projects a mandate row for the customer.
//
// Two rules this function exists to enforce, in one place so no endpoint can
// forget either:
//
//  1. the full debtor account number NEVER leaves the backend — only the
//     masked form (plan §9.4)
//  2. `registered` is computed from status AND verification_status, so a
//     provisional SUCCESS cannot be rendered as a live mandate (plan §6.5)
func NewEnachMandateView(m *domain.EnachMandate, ticketByRequestID map[string]string) dto.EnachMandateView {
	if m == nil {
		return dto.EnachMandateView{}
	}

	v := dto.EnachMandateView{
		RefNo:         m.RefNo,
		SBIRefNo:      enachDerefString(m.SBIRefNo),
		NPCIMndtReqID: enachDerefString(m.NPCIMndtReqID),
		PolicyNumber:  enachDerefString(m.PolicyNumber),

		AmountType:    m.AmountType,
		SeqTp:         m.SeqTp,
		Frqcy:         enachDerefString(m.Frqcy),
		FirstColltnDt: m.FirstColltnDt.Format("2006-01-02"),

		DebtorName: m.DebtorName,
		// Masked, always. The full number is deliberately unreachable from here.
		DebtorAccMasked: sbicrypto.MaskAccount(m.DebtorAccNo),
		DebtorBankIFSC:  m.DebtorBankIFSC,
		DebtorBankName:  enachDerefString(m.DebtorBankName),
		AccountType:     m.AccountType,

		OnUsOffUs: enachDerefString(m.OnUsOffUs),
		AuthMode:  enachDerefString(m.AuthMode),

		Status:             m.Status,
		StatusDesc:         enachDerefString(m.StatusDesc),
		FailureReason:      enachDerefString(m.FailureReason),
		VerificationStatus: m.VerificationStatus,
		Registered:         m.IsRegistered(),

		ServiceRequestID: enachDerefString(m.RequestID),

		CreatedAt: m.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
	}

	if label, ok := domain.EnachFrequencies[v.Frqcy]; ok {
		v.FrqcyLabel = label
	}
	if m.FnlColltnDt != nil {
		v.FnlColltnDt = m.FnlColltnDt.Format("2006-01-02")
	}
	if m.ColltnAmt != nil {
		v.ColltnAmt = domain.FormatEnachAmount(*m.ColltnAmt)
	}
	if m.MaxAmt != nil {
		v.MaxAmt = domain.FormatEnachAmount(*m.MaxAmt)
	}
	if m.ResponseReceivedAt != nil {
		v.ResponseReceivedAt = m.ResponseReceivedAt.Format("2006-01-02T15:04:05Z07:00")
	}
	if m.VerifiedAt != nil {
		v.VerifiedAt = m.VerifiedAt.Format("2006-01-02T15:04:05Z07:00")
	}
	if v.ServiceRequestID != "" && ticketByRequestID != nil {
		v.TicketNumber = ticketByRequestID[v.ServiceRequestID]
	}
	return v
}

func enachDerefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
