package domain

import (
	"encoding/json"
	"time"
)

type CustomerAdditionalInfo struct {
	ID                       int64      `db:"id"`
	CustomerID               string     `db:"customer_id"`
	MarksOfId1               *string    `db:"marks_of_id_1"`
	MarksOfId2               *string    `db:"marks_of_id_2"`
	NumChildren              *int       `db:"num_children"`
	DateLastDelivery         *time.Time `db:"date_last_delivery"`
	ExpectedMonthOfDelivery  *string    `db:"expected_month_of_delivery"`
	MothersName              *string    `db:"mothers_name"`
	ParentsPolicyNumber      *string         `db:"parents_policy_number"`
	AgeProofType             *string         `db:"age_proof_type"`
	PolicyTakenUnder         *string         `db:"policy_taken_under"`
	HUFDetails               json.RawMessage `db:"huf_details"`
	MWPADetails              json.RawMessage `db:"mwpa_details"`
	ChangeReason             *string         `db:"change_reason"`
	ApprovedBy               *string    `db:"approved_by"`
	CreatedAt                time.Time  `db:"created_at"`
	UpdatedAt                time.Time  `db:"updated_at"`
}
