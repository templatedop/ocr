package response

import (
	"strings"

	"customer-service/core/port"
)

// BEIMSOfficeDetails is the office record returned by beimspolicyissue
// GET /v1/office?office_id=, e.g. for 24360002:
//
//	{"office_id":24360002,"office_name":"Panaji H.O","ho_id":24360002,
//	 "ho_name":"Panaji H.O","circle_office_id":24300001,
//	 "circle_name":"Maharashtra Circle","division_office_id":24530001,
//	 "division_name":"Goa Division"}
type BEIMSOfficeDetails struct {
	OfficeID         int64  `json:"office_id"`
	OfficeName       string `json:"office_name"`
	HOID             int64  `json:"ho_id"`
	HOName           string `json:"ho_name"`
	CircleOfficeID   int64  `json:"circle_office_id"`
	CircleName       string `json:"circle_name"`
	DivisionOfficeID int64  `json:"division_office_id"`
	DivisionName     string `json:"division_name"`
}

// BEIMSOfficeResponse — GET /v1/office (handler/policy_issue_office.go).
type BEIMSOfficeResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      BEIMSOfficeDetails `json:"data"`
}

// NewBEIMSOfficeResponse builds the office lookup response, keeping the
// upstream message when it sent one.
func NewBEIMSOfficeResponse(upstreamMessage string, data BEIMSOfficeDetails) *BEIMSOfficeResponse {
	status := port.FetchSuccess
	if msg := strings.TrimSpace(upstreamMessage); msg != "" {
		status.Message = msg
	}
	return &BEIMSOfficeResponse{StatusCodeAndMessage: status, Data: data}
}
