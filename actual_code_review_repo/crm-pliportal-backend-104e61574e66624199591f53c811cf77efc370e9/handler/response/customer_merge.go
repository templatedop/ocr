// Package response defines HTTP response DTOs for the Customer ID (CID)
// Merge / Unmerge journeys (FR-CIDM-001..007).
package response

import (
	"encoding/json"
	"time"

	"customer-service/core/domain"
	"customer-service/core/port"
	repo "customer-service/repo/postgres"
)

// ─── Merge ───────────────────────────────────────────────────────────────────

// MergeItemData mirrors OpenAPI MergeItem.
type MergeItemData struct {
	ItemID              string   `json:"item_id"`
	SecondaryCustomerID int64    `json:"secondary_customer_id"`
	MatchedCriteria     string   `json:"matched_criteria,omitempty"`
	MatchScore          int      `json:"match_score,omitempty"`
	PoliciesToMove      []string `json:"policies_to_move,omitempty"`
}

// MergeRequestData mirrors OpenAPI MergeRequest.
type MergeRequestData struct {
	MergeRequestID    string          `json:"merge_request_id"`
	TicketNumber      string          `json:"ticket_number"`
	Status            string          `json:"status"`
	PrimaryCustomerID int64           `json:"primary_customer_id"`
	AutoApproved      bool            `json:"auto_approved"`
	NewPolicyTaggedTo *int64          `json:"new_policy_tagged_to,omitempty"`
	Items             []MergeItemData        `json:"items"`
	CreatedAt         string                 `json:"created_at,omitempty"`
	Message           string                 `json:"message,omitempty"`
	Documents         []DocumentMetadataData `json:"documents,omitempty"`
	MergeDetail       *MergeDetailSummary    `json:"merge_detail,omitempty"`
}

// MergeRequestResponse is the top-level envelope for merge endpoints.
type MergeRequestResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      MergeRequestData `json:"data"`
}

// NewMergeRequestResponse builds the merge response from domain objects.
func NewMergeRequestResponse(
	status port.StatusCodeAndMessage,
	requestID, ticketNumber, reqStatus string,
	detail *domain.CIDMergeDetail,
	items []domain.CIDMergeItem,
	createdAt *time.Time,
	docs []domain.DocumentUpload,
) *MergeRequestResponse {
	data := MergeRequestData{
		MergeRequestID: requestID,
		TicketNumber:   ticketNumber,
		Status:         reqStatus,
		Items:          make([]MergeItemData, 0, len(items)),
	}
	if detail != nil {
		data.PrimaryCustomerID = detail.PrimaryCustomerID
		data.AutoApproved = detail.AutoApproved
		data.NewPolicyTaggedTo = detail.NewPolicyTaggedTo

		md := &MergeDetailSummary{
			PrimaryCustomerID:          detail.PrimaryCustomerID,
			PrimaryPolicyNumber:        detail.PrimaryPolicyNumber,
			AttributeOverrideConfirmed: detail.AttributeOverrideConfirmed,
			AutoApproved:               detail.AutoApproved,
		}
		if len(items) > 0 {
			md.Items = make([]MergeItemSummary, 0, len(items))
			for _, it := range items {
				md.Items = append(md.Items, MergeItemSummary{
					SecondaryCustomerID: it.SecondaryCustomerID,
					MatchedCriteria:     it.MatchedCriteria,
					MatchScore:          it.MatchScore,
				})
			}
		}
		data.MergeDetail = md
	}
	for i := range items {
		it := items[i]
		row := MergeItemData{ItemID: it.ItemID, SecondaryCustomerID: it.SecondaryCustomerID}
		if it.MatchedCriteria != nil {
			row.MatchedCriteria = *it.MatchedCriteria
		}
		if it.MatchScore != nil {
			row.MatchScore = *it.MatchScore
		}
		if it.PoliciesToMove != nil {
			var policies []string
			if err := json.Unmarshal([]byte(*it.PoliciesToMove), &policies); err == nil {
				row.PoliciesToMove = policies
			}
		}
		data.Items = append(data.Items, row)
	}
	if createdAt != nil {
		data.CreatedAt = createdAt.Format(time.RFC3339)
	}
	if len(docs) > 0 {
		data.Documents = make([]DocumentMetadataData, 0, len(docs))
		for _, d := range docs {
			data.Documents = append(data.Documents, DocumentMetadataData{
				DocumentID:         d.DocumentID,
				RequestID:          d.RequestID,
				DocumentType:       d.DocumentType,
				FileName:           d.FileName,
				FileSizeBytes:      d.FileSizeBytes,
				MIMEType:           d.MimeType,
				VerificationStatus: d.VerificationStatus,
				UploadedBy:         d.UploadedBy,
				UploadedAt:         d.UploadedAt.Format(time.RFC3339),
			})
		}
	}
	return &MergeRequestResponse{StatusCodeAndMessage: status, Data: data}
}

// ─── Candidates ──────────────────────────────────────────────────────────────

// ScoreBreakdown mirrors OpenAPI Candidate.score_breakdown.
type ScoreBreakdown struct {
	Aadhaar     int `json:"aadhaar"`
	PAN         int `json:"pan"`
	NameTrigram int `json:"name_trigram"`
	DOB         int `json:"dob"`
}

// CandidateData mirrors OpenAPI Candidate.
type CandidateData struct {
	CustomerID      int64          `json:"customer_id"`
	Name            string         `json:"name"`
	DOB             string         `json:"dob,omitempty"`
	MatchScore      int            `json:"match_score"`
	MatchedCriteria string         `json:"matched_criteria,omitempty"`
	Band            string         `json:"band"`
	ScoreBreakdown  ScoreBreakdown `json:"score_breakdown"`
	Policies        []string       `json:"policies"`
}

// CandidateListData mirrors OpenAPI CandidateList.
type CandidateListData struct {
	PrimaryPolicyNumber []string        `json:"primary_policy_number"`
	Matches             []CandidateData `json:"matches"`
}

// CandidateListResponse is the top-level envelope for the candidates endpoint.
type CandidateListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      CandidateListData `json:"data"`
}

// NewCandidateListResponse maps repo candidates to the response DTO.
func NewCandidateListResponse(candidates []repo.MergeCandidate, primaryPolicies []string) *CandidateListResponse {
	matches := make([]CandidateData, 0, len(candidates))
	for i := range candidates {
		c := candidates[i]
		row := CandidateData{
			CustomerID:      c.CustomerID,
			Name:            c.Name,
			MatchScore:      c.MatchScore,
			Band:            c.Band,
			ScoreBreakdown:  ScoreBreakdown{Aadhaar: c.ScoreAadhaar, PAN: c.ScorePAN, NameTrigram: c.ScoreName, DOB: c.ScoreDOB},
			Policies:        c.Policies,
		}
		if c.DOB != nil {
			row.DOB = c.DOB.Format("2006-01-02")
		}
		if len(c.MatchedCriteria) > 0 {
			joined := c.MatchedCriteria[0]
			for _, m := range c.MatchedCriteria[1:] {
				joined += "," + m
			}
			row.MatchedCriteria = joined
		}
		if row.Policies == nil {
			row.Policies = []string{}
		}
		matches = append(matches, row)
	}
	if primaryPolicies == nil {
		primaryPolicies = []string{}
	}

	return &CandidateListResponse{
		StatusCodeAndMessage: port.ListSuccess,
		Data:                 CandidateListData{
			PrimaryPolicyNumber: primaryPolicies,
			Matches:             matches,
		},
	}
}

// ─── Unmerge ─────────────────────────────────────────────────────────────────

// EligibilityCheckData mirrors OpenAPI EligibilityCheck.
type EligibilityCheckData struct {
	Code           string `json:"code"`
	Pass           bool   `json:"pass"`
	Detail         string `json:"detail,omitempty"`
	Source         string `json:"source,omitempty"`
	WindowDays     *int   `json:"window_days,omitempty"`
	DaysSinceMerge *int   `json:"days_since_merge,omitempty"`
}

// EligibilityResultData mirrors OpenAPI EligibilityResult.
type EligibilityResultData struct {
	Eligible       bool                   `json:"eligible"`
	BlockingReason string                 `json:"blocking_reason,omitempty"`
	ErrorCode      string                 `json:"error_code,omitempty"`
	NextSteps      string                 `json:"next_steps,omitempty"`
	Checks         []EligibilityCheckData `json:"checks"`
}

// EligibilityResponse is the top-level envelope for the eligibility endpoint.
type EligibilityResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      EligibilityResultData `json:"data"`
}

func mapEligibility(res *repo.EligibilityResult) EligibilityResultData {
	out := EligibilityResultData{
		Eligible:       res.Eligible,
		BlockingReason: res.BlockingReason,
		ErrorCode:      res.ErrorCode,
		NextSteps:      res.NextSteps,
		Checks:         make([]EligibilityCheckData, 0, len(res.Checks)),
	}
	for i := range res.Checks {
		c := res.Checks[i]
		out.Checks = append(out.Checks, EligibilityCheckData{
			Code: c.Code, Pass: c.Pass, Detail: c.Detail, Source: c.Source,
			WindowDays: c.WindowDays, DaysSinceMerge: c.DaysSinceMerge,
		})
	}
	return out
}

// NewEligibilityResponse maps the repo eligibility result to the response DTO.
func NewEligibilityResponse(res *repo.EligibilityResult) *EligibilityResponse {
	return &EligibilityResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 mapEligibility(res),
	}
}

// UnmergeRequestData mirrors OpenAPI UnmergeRequest.
type UnmergeRequestData struct {
	UnmergeRequestID  string                 `json:"unmerge_request_id"`
	TicketNumber      string                 `json:"ticket_number"`
	Status            string                 `json:"status"`
	PrimaryCustomerID int64                  `json:"primary_customer_id"`
	ReasonCode        string                 `json:"reason_code,omitempty"`
	Eligibility       *EligibilityResultData `json:"eligibility,omitempty"`
	CreatedAt         string                 `json:"created_at,omitempty"`
	Message           string                 `json:"message,omitempty"`
	Documents         []DocumentMetadataData `json:"documents,omitempty"`
	UnmergeDetail     *UnmergeDetailSummary  `json:"unmerge_detail,omitempty"`
}

// UnmergeRequestResponse is the top-level envelope for unmerge endpoints.
type UnmergeRequestResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      UnmergeRequestData `json:"data"`
}

// NewUnmergeRequestResponse builds the unmerge response.
func NewUnmergeRequestResponse(
	status port.StatusCodeAndMessage,
	requestID, ticketNumber, reqStatus string,
	detail *domain.CIDUnmergeDetail,
	eligibility *repo.EligibilityResult,
	createdAt *time.Time,
	docs []domain.DocumentUpload,
) *UnmergeRequestResponse {
	data := UnmergeRequestData{
		UnmergeRequestID: requestID,
		TicketNumber:     ticketNumber,
		Status:           reqStatus,
	}
	if detail != nil {
		data.PrimaryCustomerID = detail.PrimaryCustomerID
		data.ReasonCode = detail.ReasonCode

		ud := &UnmergeDetailSummary{
			PrimaryCustomerID:      detail.PrimaryCustomerID,
			PrimaryPolicyNumber:    detail.PrimaryPolicyNumber,
			OriginalMergeRequestID: detail.OriginalMergeRequestID,
			ReasonCode:             detail.ReasonCode,
		}
		if len(detail.MergedItems) > 0 {
			ud.MergedItems = make([]UnmergeItemSummary, 0, len(detail.MergedItems))
			for _, item := range detail.MergedItems {
				ud.MergedItems = append(ud.MergedItems, UnmergeItemSummary{
					OriginalMergeRequestID: item.OriginalMergeRequestID,
					SecondaryCID:           item.SecondaryCID,
				})
			}
		}
		data.UnmergeDetail = ud
	}
	if eligibility != nil {
		e := mapEligibility(eligibility)
		data.Eligibility = &e
	}
	if createdAt != nil {
		data.CreatedAt = createdAt.Format(time.RFC3339)
	}
	if len(docs) > 0 {
		data.Documents = make([]DocumentMetadataData, 0, len(docs))
		for _, d := range docs {
			data.Documents = append(data.Documents, DocumentMetadataData{
				DocumentID:         d.DocumentID,
				RequestID:          d.RequestID,
				DocumentType:       d.DocumentType,
				FileName:           d.FileName,
				FileSizeBytes:      d.FileSizeBytes,
				MIMEType:           d.MimeType,
				VerificationStatus: d.VerificationStatus,
				UploadedBy:         d.UploadedBy,
				UploadedAt:         d.UploadedAt.Format(time.RFC3339),
			})
		}
	}
	return &UnmergeRequestResponse{StatusCodeAndMessage: status, Data: data}
}

// ─── Portal: my-cids ─────────────────────────────────────────────────────────

// CidRefData mirrors OpenAPI CidRef.
type CidRefData struct {
	CustomerID       int64  `json:"customer_id"`
	IsPrimary        bool   `json:"is_primary"`
	Status           string `json:"status"`
	GlobalCustomerID *int64 `json:"global_customer_id,omitempty"`
}

// MyCidsData mirrors OpenAPI MyCids.
type MyCidsData struct {
	ActiveCids []CidRefData `json:"active_cids"`
	MergedCids []CidRefData `json:"merged_cids"`
}

// MyCidsResponse is the top-level envelope for the portal my-cids endpoint.
type MyCidsResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      MyCidsData `json:"data"`
}

func mapCidRefs(refs []repo.CidRef) []CidRefData {
	out := make([]CidRefData, 0, len(refs))
	for i := range refs {
		r := refs[i]
		out = append(out, CidRefData{
			CustomerID:       r.CustomerID,
			IsPrimary:        r.IsPrimary,
			Status:           r.Status,
			GlobalCustomerID: r.GlobalCustomerID,
		})
	}
	return out
}

// NewMyCidsResponse maps the repo CID refs to the response DTO.
func NewMyCidsResponse(active, merged []repo.CidRef) *MyCidsResponse {
	return &MyCidsResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: MyCidsData{
			ActiveCids: mapCidRefs(active),
			MergedCids: mapCidRefs(merged),
		},
	}
}

// ─── Delete item (204-style ack) ─────────────────────────────────────────────

// DeleteItemResponse is the envelope for removing a merge item.
type DeleteItemResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      struct {
		RequestID string `json:"request_id"`
		ItemID    string `json:"item_id"`
	} `json:"data"`
}

// NewDeleteItemResponse builds the delete-item ack.
func NewDeleteItemResponse(requestID, itemID string) *DeleteItemResponse {
	r := &DeleteItemResponse{StatusCodeAndMessage: port.DeleteSuccess}
	r.Data.RequestID = requestID
	r.Data.ItemID = itemID
	return r
}

// ─── Merged List Summary ─────────────────────────────────────────────────────

// MergedListResponse is the envelope for the full merged list response.
type MergedListResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      *repo.MergedListSummary `json:"data"`
}

// NewMergedListResponse maps the repo summary to the response DTO.
func NewMergedListResponse(summary *repo.MergedListSummary) *MergedListResponse {
	return &MergedListResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data:                 summary,
	}
}
