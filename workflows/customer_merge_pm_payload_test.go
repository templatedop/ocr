package workflows

import (
	"encoding/json"
	"testing"

	"customer-service/activities"
)

func TestCidMergeApprovedPayload_IncludesMergedCustomers(t *testing.T) {
	raw := cidMergeApprovedPayload(1001, activities.ExecuteMergeResult{
		NewPolicyTaggedTo: 1001,
		MergedCustomers: []activities.MergedCustomer{
			{SecondaryCustomerID: 2002, PoliciesMoved: []string{"0000123456"}},
		},
	})
	var got struct {
		Primary int64  `json:"primary_customer_id"`
		Status  string `json:"status"`
		Merged  []struct {
			Secondary int64    `json:"secondary_customer_id"`
			Policies  []string `json:"policies_moved"`
		} `json:"merged_customers"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Primary != 1001 || got.Status != "COMPLETED" || len(got.Merged) != 1 ||
		got.Merged[0].Secondary != 2002 || len(got.Merged[0].Policies) != 1 || got.Merged[0].Policies[0] != "0000123456" {
		t.Errorf("unexpected payload: %s", raw)
	}
}

func TestCidMergeApprovedPayload_EmptyListNotNull(t *testing.T) {
	raw := cidMergeApprovedPayload(1001, activities.ExecuteMergeResult{})
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if string(got["merged_customers"]) != "[]" {
		t.Errorf("merged_customers = %s, want []", got["merged_customers"])
	}
}

func TestCidUnmergeApprovedPayload_IncludesRestoredCustomers(t *testing.T) {
	res := activities.ExecuteUnmergeResult{
		Restored: true,
		RestoredCustomers: []activities.RestoredCustomer{
			{CustomerID: 2002, PoliciesRestored: []string{"P1", "P2"}},
			{CustomerID: 3003, PoliciesRestored: []string{"P3"}},
		},
	}
	var got struct {
		Primary  int64 `json:"primary_customer_id"`
		Restored []struct {
			CustomerID int64    `json:"customer_id"`
			Policies   []string `json:"policies_restored"`
		} `json:"restored_customers"`
	}
	raw := cidUnmergeApprovedPayload(1001, res)
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Primary != 1001 || len(got.Restored) != 2 || got.Restored[0].CustomerID != 2002 || len(got.Restored[0].Policies) != 2 {
		t.Errorf("unexpected payload: %s", raw)
	}
	pols := cidUnmergeRestoredPolicies(res)
	if len(pols) != 3 || pols[0] != "P1" || pols[2] != "P3" {
		t.Errorf("cidUnmergeRestoredPolicies = %v", pols)
	}
}

func TestCidUnmergeApprovedPayload_EmptyListNotNull(t *testing.T) {
	raw := cidUnmergeApprovedPayload(1001, activities.ExecuteUnmergeResult{Restored: true})
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if string(got["restored_customers"]) != "[]" {
		t.Errorf("restored_customers = %s, want []", got["restored_customers"])
	}
	if cidUnmergeRestoredPolicies(activities.ExecuteUnmergeResult{}) != nil {
		t.Error("expected no extra policies")
	}
}
