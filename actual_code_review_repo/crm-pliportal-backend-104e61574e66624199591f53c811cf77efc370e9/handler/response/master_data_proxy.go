// Package response — wrapper responses for bemasterdata / bebankreconciliation /
// betaxation / bepis reference data (handler/master_data_proxy.go).
//
// `data` is the upstream payload forwarded verbatim, so the portal frontend
// parses these exactly as it parsed the direct upstream calls.
package response

import (
	"encoding/json"
	"strings"

	"customer-service/core/port"
)

// MasterDataPassthrough is the shared shape of every wrapper response:
// the standard status envelope plus the upstream `data` payload.
type MasterDataPassthrough struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      json.RawMessage `json:"data" swaggertype:"object"`
}

// OfficesLimitedDetailsResponse — GET /v1/offices/limited-details.
// data: array of offices serving the pincode (office_id, office_name,
// office_type_code, village_name, ...).
type OfficesLimitedDetailsResponse struct {
	MasterDataPassthrough
}

// PincodeHOResponse — GET /v1/offices/pincode-ho.
// data: array of {office_id, ho_id, ho_name, ...} for the pincode.
type PincodeHOResponse struct {
	MasterDataPassthrough
}

// OfficeUrbanRuralResponse — GET /v1/offices2/urban-rural.
// data: {urban_rural: "Urban" | "Rural", ...}.
type OfficeUrbanRuralResponse struct {
	MasterDataPassthrough
}

// CDDOBankMasterResponse — GET /v1/cddo-bankmaster/:ifsc_code.
// data: bank-master record for the IFSC (bank and branch name fields as
// returned by bebankreconciliation).
type CDDOBankMasterResponse struct {
	MasterDataPassthrough
}

// DeductorByOfficeResponse — GET /v1/deductor/by-office.
// data: deductor records for the office (deductor_tan, office_id, ddo_name, ...).
type DeductorByOfficeResponse struct {
	MasterDataPassthrough
}

// AdvisorEmpDetailsResponse — GET /v1/advisor-emp-details/:employee_id.
// data: the employee / advisor record as returned by bepis.
type AdvisorEmpDetailsResponse struct {
	MasterDataPassthrough
}

// NewDeductorByOfficeResponse builds the deductor/by-office response.
func NewDeductorByOfficeResponse(upstreamMessage string, data json.RawMessage) *DeductorByOfficeResponse {
	return &DeductorByOfficeResponse{newMasterDataPassthrough(upstreamMessage, data)}
}

// NewAdvisorEmpDetailsResponse builds the advisor-emp-details response.
func NewAdvisorEmpDetailsResponse(upstreamMessage string, data json.RawMessage) *AdvisorEmpDetailsResponse {
	return &AdvisorEmpDetailsResponse{newMasterDataPassthrough(upstreamMessage, data)}
}

func newMasterDataPassthrough(upstreamMessage string, data json.RawMessage) MasterDataPassthrough {
	status := port.FetchSuccess
	if msg := strings.TrimSpace(upstreamMessage); msg != "" {
		status.Message = msg
	}
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	return MasterDataPassthrough{StatusCodeAndMessage: status, Data: data}
}

// NewOfficesLimitedDetailsResponse builds the limited-details response.
func NewOfficesLimitedDetailsResponse(upstreamMessage string, data json.RawMessage) *OfficesLimitedDetailsResponse {
	return &OfficesLimitedDetailsResponse{newMasterDataPassthrough(upstreamMessage, data)}
}

// NewPincodeHOResponse builds the pincode-ho response.
func NewPincodeHOResponse(upstreamMessage string, data json.RawMessage) *PincodeHOResponse {
	return &PincodeHOResponse{newMasterDataPassthrough(upstreamMessage, data)}
}

// NewOfficeUrbanRuralResponse builds the urban-rural response.
func NewOfficeUrbanRuralResponse(upstreamMessage string, data json.RawMessage) *OfficeUrbanRuralResponse {
	return &OfficeUrbanRuralResponse{newMasterDataPassthrough(upstreamMessage, data)}
}

// NewCDDOBankMasterResponse builds the cddo-bankmaster response.
func NewCDDOBankMasterResponse(upstreamMessage string, data json.RawMessage) *CDDOBankMasterResponse {
	return &CDDOBankMasterResponse{newMasterDataPassthrough(upstreamMessage, data)}
}
