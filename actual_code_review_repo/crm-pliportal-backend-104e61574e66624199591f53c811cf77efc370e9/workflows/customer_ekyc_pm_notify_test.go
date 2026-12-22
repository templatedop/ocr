package workflows

import (
	"reflect"
	"testing"

	"customer-service/activities"
	"customer-service/core/dto"
	"customer-service/repo/postgres"
	"customer-service/utils"
)

func ekycTestInput() dto.CustomerCreateInput {
	return dto.CustomerCreateInput{
		Identity: dto.CustomerIdentityInput{Salutation: "MR", FirstName: " Ravi ", LastName: "Kumar"},
		Addresses: []dto.AddressInput{
			{AddressType: "PERMANENT", Line1: "1 Main Rd", City: "Pune", District: "Pune", State: "MH", PinCode: "411001"},
			{AddressType: "EMPLOYER", Line1: "Office", City: "Pune", District: "Pune", State: "MH", PinCode: "411002"},
			{AddressType: "COMMUNICATION", Line1: "2 Side St", City: "Pune", District: "Pune", State: "MH", PinCode: "411003"},
		},
		Contacts: []dto.ContactInput{
			{ContactType: "MOBILE", ContactValue: "9000000001"},
			{ContactType: "MOBILE", ContactValue: "9000000002", IsPrimary: true},
			{ContactType: "EMAIL", ContactValue: "ravi@example.com"},
		},
		Documents: &dto.DocumentRefsInput{PAN: "abcde1234f"},
	}
}

// unchangedState is what is stored when the eKYC request repeats current data.
func unchangedState() *postgres.EKYCComparableState {
	return &postgres.EKYCComparableState{
		Salutation: "MR", FirstName: "RAVI", LastName: "kumar",
		Addresses: map[string]postgres.EKYCAddress{
			"PERMANENT":     {Line1: "1 Main Rd", City: "Pune", District: "Pune", State: "MH", PinCode: "411001"},
			"COMMUNICATION": {Line1: "2 Side St", City: "Pune", District: "Pune", State: "MH", PinCode: "411003"},
		},
		Mobile:  "9000000002",
		Email:   "RAVI@example.com",
		PANHash: utils.HashValue("ABCDE1234F"),
	}
}

func TestBuildEKYCPMPayload_NameAndPermanentAddressOnly(t *testing.T) {
	p := activities.BuildEKYCPMPayload(ekycTestInput())
	if p["first_name"] != "Ravi" || p["last_name"] != "Kumar" || p["salutation"] != "MR" || p["middle_name"] != "" {
		t.Errorf("name fields wrong: %v", p)
	}
	addrs, ok := p["addresses"].([]map[string]interface{})
	if !ok || len(addrs) != 1 || addrs[0]["address_type"] != "PERMANENT" || addrs[0]["pincode"] != 411001 {
		t.Fatalf("addresses = %#v, want PERMANENT only", p["addresses"])
	}
	for _, k := range []string{"mobile_number", "email", "pan_number"} {
		if _, ok := p[k]; ok {
			t.Errorf("%s must not be part of an eKYC update payload", k)
		}
	}
}

func TestDiffEKYCPMPayload_NothingChanged(t *testing.T) {
	out, parts := activities.DiffEKYCPMPayload(activities.BuildEKYCPMPayload(ekycTestInput()), unchangedState())
	if len(out) != 0 || len(parts) != 0 {
		t.Errorf("expected no changes, got parts=%v payload=%v", parts, out)
	}
}

func TestDiffEKYCPMPayload_OnlyChangedParts(t *testing.T) {
	st := unchangedState()
	st.MiddleName = "S"                                // name differs -> whole name set sent
	st.Addresses["PERMANENT"] = postgres.EKYCAddress{} // permanent address differs
	st.Mobile = "9111111111"                           // contacts / PAN are not part of eKYC
	st.Email = "other@example.com"
	st.PANHash = utils.HashValue("ZZZZZ9999Z")

	out, parts := activities.DiffEKYCPMPayload(activities.BuildEKYCPMPayload(ekycTestInput()), st)
	if want := []string{"name", "address:PERMANENT"}; !reflect.DeepEqual(parts, want) {
		t.Errorf("parts = %v, want %v", parts, want)
	}
	if out["middle_name"] != "" || out["first_name"] != "Ravi" {
		t.Errorf("name set wrong: %v", out)
	}
	addrs, _ := out["addresses"].([]map[string]interface{})
	if len(addrs) != 1 || addrs[0]["address_type"] != "PERMANENT" {
		t.Errorf("addresses = %v, want PERMANENT only", out["addresses"])
	}
	for _, k := range []string{"mobile_number", "email", "pan_number"} {
		if _, ok := out[k]; ok {
			t.Errorf("%s must not be sent", k)
		}
	}
}

func TestDiffEKYCPMPayload_MissingStoredAddressCountsAsChanged(t *testing.T) {
	st := unchangedState()
	delete(st.Addresses, "PERMANENT")
	_, parts := activities.DiffEKYCPMPayload(activities.BuildEKYCPMPayload(ekycTestInput()), st)
	if !reflect.DeepEqual(parts, []string{"address:PERMANENT"}) {
		t.Errorf("parts = %v", parts)
	}
}
