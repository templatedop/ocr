package domain

import "time"

// CIDMergeDetail stores per-request metadata for a Customer ID merge request
// (request_type MERGE_CUSTOMER_ID). One row per service_request, mirroring the
// AddressChangeDetail / NameChangeDetail pattern.
//
// Business Rules:
//   - FR-CIDM-001: a merge request consolidates one or more secondary CIDs into a primary CID.
//   - BR-CIDM-001: primary CID must be an insured customer.
//   - BR-CIDM-015: candidate scoring (Aadhaar 40 / PAN 35 / name 15 / DOB 10).
type CIDMergeDetail struct {
	DetailID                   string    `json:"detail_id" db:"detail_id"`
	RequestID                  string    `json:"request_id" db:"request_id"`
	PrimaryCustomerID          int64     `json:"primary_customer_id" db:"primary_customer_id"`
	PrimaryPolicyNumber        *string   `json:"primary_policy_number,omitempty" db:"primary_policy_number"`
	ProductType                *string   `json:"product_type,omitempty" db:"product_type"`
	JointLifeInsured           *string   `json:"joint_life_insured,omitempty" db:"joint_life_insured"`
	AttributeOverrideConfirmed bool      `json:"attribute_override_confirmed" db:"attribute_override_confirmed"`
	AutoApproved               bool      `json:"auto_approved" db:"auto_approved"`
	NewPolicyTaggedTo          *int64    `json:"new_policy_tagged_to,omitempty" db:"new_policy_tagged_to"`
	CreatedAt                  time.Time `json:"created_at" db:"created_at"`
	CreatedBy                  *string   `json:"created_by,omitempty" db:"created_by"`
	UpdatedAt                  time.Time `json:"updated_at" db:"updated_at"`
	UpdatedBy                  *string   `json:"updated_by,omitempty" db:"updated_by"`
}

// CIDMergeItem is one secondary CID added to a draft merge request (Option A:
// dedicated cid_merge_item table). Removed/added before submission.
type CIDMergeItem struct {
	ItemID              string    `json:"item_id" db:"item_id"`
	RequestID           string    `json:"request_id" db:"request_id"`
	SecondaryCustomerID int64     `json:"secondary_customer_id" db:"secondary_customer_id"`
	MatchedCriteria     *string   `json:"matched_criteria,omitempty" db:"matched_criteria"`
	MatchScore          *int      `json:"match_score,omitempty" db:"match_score"`
	PoliciesToMove      *string   `json:"policies_to_move,omitempty" db:"policies_to_move"`
	CreatedAt           time.Time `json:"created_at" db:"created_at"`
	CreatedBy           *string   `json:"created_by,omitempty" db:"created_by"`
}

// CIDUnmergeDetail stores per-request metadata for an unmerge request
// (request_type UNMERGE_CUSTOMER_ID).
//
// Business Rules:
//   - FR-CIDM-005: only supervisory roles may index an unmerge.
//   - FR-CIDM-006: 7 system eligibility checks (BR-CIDM-020 window 180d office / 90d portal).
type UnmergeItem struct {
	OriginalMergeRequestID string `json:"original_merge_request_id"`
	SecondaryCID           int64  `json:"secondary_cid"`
}

type CIDUnmergeDetail struct {
	DetailID               string        `json:"detail_id" db:"detail_id"`
	RequestID              string        `json:"request_id" db:"request_id"`
	PrimaryCustomerID      int64         `json:"primary_customer_id" db:"primary_customer_id"`
	PrimaryPolicyNumber    *string       `json:"primary_policy_number,omitempty" db:"primary_policy_number"`
	OriginalMergeRequestID *string       `json:"original_merge_request_id,omitempty" db:"original_merge_request_id"`
	MergedItems            []UnmergeItem `json:"merged_items,omitempty" db:"merged_items"`
	ReasonCode             string        `json:"reason_code" db:"reason_code"`
	ReasonText             *string       `json:"reason_text,omitempty" db:"reason_text"`
	Eligibility            *string       `json:"eligibility,omitempty" db:"eligibility"`
	Eligible               *bool         `json:"eligible,omitempty" db:"eligible"`
	CreatedAt              time.Time     `json:"created_at" db:"created_at"`
	CreatedBy              *string   `json:"created_by,omitempty" db:"created_by"`
	UpdatedAt              time.Time `json:"updated_at" db:"updated_at"`
	UpdatedBy              *string   `json:"updated_by,omitempty" db:"updated_by"`
}

// CIDMergeHistory mirrors customer_core.customer_merge_history (the merge ledger,
// one row per secondary CID consolidated). Created on merge execution; flipped to
// restored on unmerge. See migration 028.
type CIDMergeHistory struct {
	MergeID          int64      `json:"merge_id" db:"merge_id"`
	SourceCustomerID int64      `json:"source_customer_id" db:"source_customer_id"`
	TargetCustomerID int64      `json:"target_customer_id" db:"target_customer_id"`
	MergeReason      *string    `json:"merge_reason,omitempty" db:"merge_reason"`
	MergedAt         *time.Time `json:"merged_at,omitempty" db:"merged_at"`
	MergedBy         *int64     `json:"merged_by,omitempty" db:"merged_by"`
	RequestID        *string    `json:"request_id,omitempty" db:"request_id"`
	TicketNumber     *string    `json:"ticket_number,omitempty" db:"ticket_number"`
	MatchedCriteria  *string    `json:"matched_criteria,omitempty" db:"matched_criteria"`
	MatchScore       *int       `json:"match_score,omitempty" db:"match_score"`
	PreMergeSnapshot *string    `json:"pre_merge_snapshot,omitempty" db:"pre_merge_snapshot"`
	PoliciesMoved    *string    `json:"policies_moved,omitempty" db:"policies_moved"`
	Status           *string    `json:"status,omitempty" db:"status"`
	Restored         bool       `json:"restored" db:"restored"`
	UnmergeRequestID *string    `json:"unmerge_request_id,omitempty" db:"unmerge_request_id"`
	UnmergedAt       *time.Time `json:"unmerged_at,omitempty" db:"unmerged_at"`
}
