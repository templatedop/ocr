// Package response — Form 121 / UIN journey responses (migration 035).
package response

import (
	"time"

	"customer-service/core/domain"
	"customer-service/core/port"
)

// Form121InitiateData is the payload returned when a Form 121 declaration is
// initiated.
type Form121InitiateData struct {
	RequestID    string  `json:"request_id"`
	TicketNumber string  `json:"ticket_number"`
	RequestType  string  `json:"request_type"`
	TaxYear      string  `json:"tax_year"`
	Status       string  `json:"status"`
	SLADeadline  *string `json:"sla_deadline,omitempty"`
	Message      string  `json:"message"`
}

// Form121InitiateResponse is the top-level response for Form 121 initiation.
type Form121InitiateResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      Form121InitiateData `json:"data"`
}

// NewForm121InitiateResponse constructs the Form 121 initiation response.
func NewForm121InitiateResponse(sr *domain.ServiceRequest, taxYear string, slaDeadline *string, message string) *Form121InitiateResponse {
	if message == "" {
		message = "Form 121 declaration created. Awaiting data entry."
	}
	return &Form121InitiateResponse{
		StatusCodeAndMessage: port.CreateSuccess,
		Data: Form121InitiateData{
			RequestID:    sr.RequestID,
			TicketNumber: sr.TicketNumber,
			RequestType:  sr.RequestType,
			TaxYear:      taxYear,
			Status:       sr.Status,
			SLADeadline:  slaDeadline,
			Message:      message,
		},
	}
}

// Form121ApproveData is the payload returned on a Form 121 approval decision.
// UIN is populated only once the workflow has actually issued/reused one —
// at signal time (Decision == APPROVE) the UIN is not yet known, since
// issuance happens asynchronously in the workflow. Callers should poll
// GET /nfs/form-121/:request_id for the final outcome (COMPLETED with a UIN,
// or FAILED on a technical error).
//
// Since migration 037 a duplicate-CID conflict is NOT a possible outcome here:
// it is either rejected at initiation with a 409, or recorded on the issued
// row as uin_registry.cid_mismatch_flag. See repo/postgres ErrDuplicateCID.
type Form121ApproveData struct {
	RequestID    string `json:"request_id"`
	TicketNumber string `json:"ticket_number"`
	Decision     string `json:"decision"`
	NewStatus    string `json:"new_status"`
	ProcessedAt  string `json:"processed_at"`
	Message      string `json:"message"`
}

// Form121ApproveResponse is the top-level response for Form 121 approval.
type Form121ApproveResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      Form121ApproveData `json:"data"`
}

// NewForm121ApproveResponse constructs the Form 121 approval response.
func NewForm121ApproveResponse(requestID, ticketNumber, newStatus, decision, processedAt string) *Form121ApproveResponse {
	var msg string
	switch decision {
	case "APPROVE":
		msg = "Form 121 declaration approved. UIN issuance in progress — check request status for the UIN."
	case "REJECT":
		msg = "Form 121 declaration rejected."
	default:
		msg = "Approval decision processed."
	}
	return &Form121ApproveResponse{
		StatusCodeAndMessage: port.UpdateSuccess,
		Data: Form121ApproveData{
			RequestID:    requestID,
			TicketNumber: ticketNumber,
			Decision:     decision,
			NewStatus:    newStatus,
			ProcessedAt:  processedAt,
			Message:      msg,
		},
	}
}

// Form121DeclarationData is the full declaration detail returned by
// GET /nfs/form-121/:request_id.
// Since migration 037 this mirrors the whole notified form, not the 035
// subset: the service persists every Part A / Part B field, so the read model
// has to return them or the data is write-only. Field numbers below refer to
// Form No. 121 itself.
type Form121DeclarationData struct {
	RequestID     string `json:"request_id"`
	DeclarationID string `json:"declaration_id"`
	TicketNumber  string `json:"ticket_number"`
	Status        string `json:"status"`
	CustomerID    *int64  `json:"customer_id,omitempty"`
	AgentCode     *string `json:"agent_code,omitempty"`
	EmployeeID    *int64  `json:"employee_id,omitempty"`

	// Part A — details of the declarant.
	DeclarantName     *string         `json:"declarant_name,omitempty"`     // 1
	Address           *domain.Address `json:"address,omitempty"`            // 2 (Note 2)
	PANNumber         string          `json:"pan_number"`                   // 3
	DeclarantStatus   *string         `json:"declarant_status,omitempty"`   // 4 (Note 3)
	ResidentialStatus *string         `json:"residential_status,omitempty"` // 5 (Note 4)
	DateOfBirth       *string         `json:"date_of_birth,omitempty"`
	IsSeniorCitizen   bool            `json:"is_senior_citizen"` // 5(a), derived
	EmailID           *string         `json:"email_id,omitempty"`
	// 6
	ContactCountryCode *string `json:"contact_country_code,omitempty"` // 7
	ContactNumber      *string `json:"contact_number,omitempty"`       // 7
	TaxYear            string  `json:"tax_year"`                       // 8

	// Part A — details of income.
	NatureOfIncome          *string  `json:"nature_of_income,omitempty"`       // 9
	NatureOfIncomeLabel     string   `json:"nature_of_income_label,omitempty"` // 9, Note 5 text
	EstimatedIncomeOfDecl   *float64 `json:"estimated_income_of_decl,omitempty"`
	// 10
	PriorForm121Count       int      `json:"prior_form121_count"`       // 11(a)
	PriorForm121Amount      float64  `json:"prior_form121_amount"`      // 11(b)
	AggregateDeclaredIncome float64  `json:"aggregate_declared_income"` // 12 (generated)
	EstimatedTotalIncome    *float64 `json:"estimated_total_income,omitempty"`
	// 13
	PriorITRs []domain.Form121PriorITR `json:"prior_itrs,omitempty"` // 14

	// Declaration block (foot of Part A).
	DeclarationAccepted bool    `json:"declaration_accepted"`
	DeclarationPlace    *string `json:"declaration_place,omitempty"`
	DeclarationDate     *string `json:"declaration_date,omitempty"`

	// Part B.
	TAN                     string  `json:"tan"`                                // B.3
	UIN                     *string `json:"uin,omitempty"`                      // B.10
	DeclarationReceivedDate *string `json:"declaration_received_date,omitempty"` // B.18
	Quarter                 *string `json:"quarter,omitempty"`                  // Note 8
	VerifiedByName          *string `json:"verified_by_name,omitempty"`
	VerifiedByPAN           *string `json:"verified_by_pan,omitempty"`
	VerificationPlace       *string `json:"verification_place,omitempty"`
	VerificationDate        *string `json:"verification_date,omitempty"`

	// Journey metadata.
	DeclarantType   string  `json:"declarant_type"` // POLICY_HOLDER | AGENT | EMPLOYEE (not field 4)
	SubmittedAt     *string `json:"submitted_at,omitempty"`
	RejectionReason *string `json:"rejection_reason,omitempty"`
}

// dateStr renders a *time.Time as a bare date, or nil.
func dateStr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format("2006-01-02")
	return &s
}

// Form121DeclarationResponse is the top-level response for GetForm121.
type Form121DeclarationResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      Form121DeclarationData `json:"data"`
}

// NewForm121DeclarationResponse constructs the GetForm121 response.
func NewForm121DeclarationResponse(sr *domain.ServiceRequest, decl *domain.Form121Declaration) *Form121DeclarationResponse {
	var submittedAt *string
	if decl.SubmittedAt != nil {
		s := decl.SubmittedAt.Format("2006-01-02T15:04:05Z07:00")
		submittedAt = &s
	}
	// Address is emitted only when at least one component was captured, so a
	// pre-037 declaration doesn't render eight empty strings.
	var addr *domain.Address
	if decl.Address != (domain.Address{}) {
		a := decl.Address
		addr = &a
	}

	var natureLabel string
	if decl.NatureOfIncome != nil {
		natureLabel = domain.NatureOfIncomeLabels[*decl.NatureOfIncome]
	}

	return &Form121DeclarationResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: Form121DeclarationData{
			RequestID:     sr.RequestID,
			DeclarationID: decl.DeclarationID,
			TicketNumber:  sr.TicketNumber,
			Status:        sr.Status,
			CustomerID:    decl.CustomerID,
			AgentCode:     decl.AgentCode,
			EmployeeID:    decl.EmployeeID,

			DeclarantName:      decl.DeclarantName,
			Address:            addr,
			PANNumber:          decl.PANNumber,
			DeclarantStatus:    decl.DeclarantStatus,
			ResidentialStatus:  decl.ResidentialStatus,
			DateOfBirth:        dateStr(decl.DateOfBirth),
			IsSeniorCitizen:    decl.IsSeniorCitizen,
			EmailID:            decl.EmailID,
			ContactCountryCode: decl.ContactCountryCode,
			ContactNumber:      decl.ContactNumber,
			TaxYear:            decl.TaxYear,

			NatureOfIncome:          decl.NatureOfIncome,
			NatureOfIncomeLabel:     natureLabel,
			EstimatedIncomeOfDecl:   decl.EstimatedIncomeOfDecl,
			PriorForm121Count:       decl.PriorForm121Count,
			PriorForm121Amount:      decl.PriorForm121Amount,
			AggregateDeclaredIncome: decl.AggregateDeclaredIncome,
			EstimatedTotalIncome:    decl.EstimatedTotalIncome,
			PriorITRs:               decl.PriorITRs,

			DeclarationAccepted: decl.DeclarationAccepted,
			DeclarationPlace:    decl.DeclarationPlace,
			DeclarationDate:     dateStr(decl.DeclarationDate),

			TAN:                     decl.TAN,
			UIN:                     decl.UIN,
			DeclarationReceivedDate: dateStr(decl.DeclarationReceivedDate),
			Quarter:                 decl.Quarter,
			VerifiedByName:          decl.VerifiedByName,
			VerifiedByPAN:           decl.VerifiedByPAN,
			VerificationPlace:       decl.VerificationPlace,
			VerificationDate:        dateStr(decl.VerificationDate),

			DeclarantType:   decl.DeclarantType,
			SubmittedAt:     submittedAt,
			RejectionReason: sr.RejectionReason,
		},
	}
}

// UINData is the payload for the UIN read endpoints
// (GET /tds/uin/customer/:customer_id and GET /tds/uin/policy/:policy_number).
type UINData struct {
	UIN            string  `json:"uin"`
	CustomerID     *int64  `json:"customer_id,omitempty"`
	AgentCode      *string `json:"agent_code,omitempty"`
	EmployeeID     *int64  `json:"employee_id,omitempty"`
	PANNumber      string  `json:"pan_number"`
	TaxYear        string  `json:"tax_year"`
	TAN            string  `json:"tan"`
	DDOOfficeID    *int64  `json:"ddo_office_id,omitempty"` // 056
	SequenceNumber string  `json:"sequence_number"`
	ValidFrom      string  `json:"valid_from"`
	ValidTo        string  `json:"valid_to"`
	IssuedAt       string  `json:"issued_at"`

	// Quarter of the tax year the UIN is reported under (Note 8) and the date
	// that determined it. Added by 037 — without these the quarterly TDS
	// statement cannot be reconciled against this API.
	Quarter                 string  `json:"quarter"`
	DeclarationReceivedDate *string `json:"declaration_received_date,omitempty"`

	// True when this PAN also has an active UIN under a different customer_id
	// — a duplicate-CID signal for the CID merge journey.
	CIDMismatchFlag bool `json:"cid_mismatch_flag"`
}

// BuildUINData maps a domain.UINRegistry to UINData.
func BuildUINData(reg domain.UINRegistry) UINData {
	return UINData{
		UIN:            reg.UIN,
		CustomerID:     reg.CustomerID,
		AgentCode:      reg.AgentCode,
		EmployeeID:     reg.EmployeeID,
		PANNumber:      reg.PANNumber,
		TaxYear:        reg.TaxYear,
		TAN:            reg.TAN,
		DDOOfficeID:    reg.DDOOfficeID,
		SequenceNumber: reg.SequenceNumber,
		ValidFrom:      reg.ValidFrom.Format("2006-01-02"),
		ValidTo:        reg.ValidTo.Format("2006-01-02"),
		IssuedAt:       reg.IssuedAt.Format("2006-01-02T15:04:05Z07:00"),

		Quarter:                 reg.Quarter,
		DeclarationReceivedDate: dateStr(reg.DeclarationReceivedDate),
		CIDMismatchFlag:         reg.CIDMismatchFlag,
	}
}

// UINResponse is the top-level response for single UIN read endpoints (agent, policy).
type UINResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      UINData `json:"data"`
}

// NewUINResponse constructs a single UIN read response.
func NewUINResponse(reg *domain.UINRegistry) *UINResponse {
	return &UINResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 BuildUINData(*reg),
	}
}

// UINListResponse is the top-level response for UIN list endpoints (customer).
type UINListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      []UINData `json:"data"`
}

// NewUINListResponse constructs a UIN list response from a slice of UIN registries.
func NewUINListResponse(regs []domain.UINRegistry) *UINListResponse {
	data := make([]UINData, 0, len(regs))
	for _, reg := range regs {
		data = append(data, BuildUINData(reg))
	}
	return &UINListResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 data,
	}
}

// UINCheckData is the data returned by the UIN check by PAN and Office ID endpoint.
type UINCheckData struct {
	HasUIN      bool     `json:"has_uin"`
	PAN         string   `json:"pan"`
	OfficeID    int64    `json:"office_id"`
	DDOOfficeID int64    `json:"ddo_office_id"`
	DDOCode     *int64   `json:"ddo_code,omitempty"`
	TAN         string   `json:"tan"`
	DDOName     string   `json:"ddo_name,omitempty"`
	TaxYear     string   `json:"tax_year"`
	UINData     *UINData `json:"uin_details,omitempty"`
}

// UINCheckResponse is the top-level response for the UIN check endpoint.
type UINCheckResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      UINCheckData `json:"data"`
}

// NewUINCheckResponse constructs the response for UIN check by PAN and Office ID.
func NewUINCheckResponse(hasUIN bool, pan string, reqOfficeID int64, ddoOfficeID int64, ddoCode int64, tan string, ddoName string, taxYear string, reg *domain.UINRegistry) *UINCheckResponse {
	var uinData *UINData
	if reg != nil {
		d := BuildUINData(*reg)
		uinData = &d
	}
	var ddoCodePtr *int64
	if ddoCode > 0 {
		ddoCodePtr = &ddoCode
	}
	return &UINCheckResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: UINCheckData{
			HasUIN:      hasUIN,
			PAN:         pan,
			OfficeID:    reqOfficeID,
			DDOOfficeID: ddoOfficeID,
			DDOCode:     ddoCodePtr,
			TAN:         tan,
			DDOName:     ddoName,
			TaxYear:     taxYear,
			UINData:     uinData,
		},
	}
}
