package postgres

import (
	"customer-service/core/dto"
	"strings"
	"testing"
	"time"

	"customer-service/utils"
)

func TestIdentitySearchHashesIncludesStoredHashFormats(t *testing.T) {
	normalizedAadhaar := NormalizeAndHash("123456789012")
	legacyAadhaar := utils.HashValue("1234 5678-9012")
	aadhaarHashes := identitySearchHashes("1234 5678-9012")
	if !containsHash(aadhaarHashes, normalizedAadhaar) {
		t.Fatalf("normalized Aadhaar hash %q missing from %v", normalizedAadhaar, aadhaarHashes)
	}
	if !containsHash(aadhaarHashes, legacyAadhaar) {
		t.Fatalf("legacy Aadhaar hash %q missing from %v", legacyAadhaar, aadhaarHashes)
	}

	panHash := utils.HashValue("AMXPX0006K")
	panHashes := identitySearchHashes(" amxpx0006k ")
	if len(panHashes) != 1 || panHashes[0] != panHash {
		t.Fatalf("PAN hashes = %v, want [%s]", panHashes, panHash)
	}

	if !containsHash(identitySearchHashes(strings.ToUpper(normalizedAadhaar)), normalizedAadhaar) {
		t.Fatal("hash-form identity query should match the stored lowercase hash")
	}
}

func containsHash(hashes []string, want string) bool {
	for _, hash := range hashes {
		if hash == want {
			return true
		}
	}
	return false
}

func TestSameDOBAndFilterCandidatesByDOB(t *testing.T) {
	d1 := time.Date(1990, time.May, 14, 0, 0, 0, 0, time.UTC)
	d1LaterInDay := time.Date(1990, time.May, 14, 15, 30, 0, 0, time.UTC)
	d2 := time.Date(1990, time.May, 15, 0, 0, 0, 0, time.UTC)

	if !sameDOB(&d1, &d1LaterInDay) {
		t.Fatal("expected matching calendar dates to return true")
	}
	if sameDOB(&d1, &d2) {
		t.Fatal("expected different dates to return false")
	}
	if sameDOB(&d1, nil) || sameDOB(nil, &d1) || sameDOB(nil, nil) {
		t.Fatal("expected nil DOB to return false")
	}

	candidates := []MergeCandidate{
		{CustomerID: 1, DOB: &d1},
		{CustomerID: 2, DOB: &d2},
		{CustomerID: 3, DOB: nil},
	}

	got := filterCandidatesByDOB(candidates, &d1)
	if len(got) != 1 || got[0].CustomerID != 1 {
		t.Fatalf("filtered = %+v, want only CustomerID 1", got)
	}
	if len(filterCandidatesByDOB(candidates, nil)) != 0 {
		t.Fatal("expected empty result when primary DOB is nil")
	}
}

func TestPopulatePrimaryIdentityKeepsHashesLowercase(t *testing.T) {
	aadhaarHash := "2354baf3a6288b3a7ab28da76bc04a928ef4e1abf8c3fac8cfef2732dac1ba0b"
	panHash := "03e9aced66b5740b57542301a6a74dc6a2b2c520f0f84958b84d095fc0e7c841"
	upperAadhaarHash := " " + strings.ToUpper(aadhaarHash) + " "
	upperPANHash := " " + strings.ToUpper(panHash) + " "

	var in dto.DedupInput
	populatePrimaryIdentity(&in, &upperAadhaarHash, &upperPANHash)
	if in.AadhaarHash != aadhaarHash {
		t.Fatalf("AadhaarHash = %q, want lowercase %q", in.AadhaarHash, aadhaarHash)
	}
	if in.PANHash != panHash {
		t.Fatalf("PANHash = %q, want lowercase %q", in.PANHash, panHash)
	}

	rawPAN := " amxpx0006k "
	rawAadhaar := "234567890123"
	var rawIn dto.DedupInput
	populatePrimaryIdentity(&rawIn, &rawAadhaar, &rawPAN)
	if rawIn.PAN != "AMXPX0006K" {
		t.Fatalf("PAN = %q, want AMXPX0006K", rawIn.PAN)
	}
	if rawIn.PANHash != utils.HashValue("AMXPX0006K") {
		t.Fatalf("PANHash = %q, want %q", rawIn.PANHash, utils.HashValue("AMXPX0006K"))
	}
	if rawIn.AadhaarHash != NormalizeAndHash("234567890123") {
		t.Fatalf("AadhaarHash = %q, want %q", rawIn.AadhaarHash, NormalizeAndHash("234567890123"))
	}
}

func TestResolveDedupIdentitiesNormalizesHashCase(t *testing.T) {
	aadhaarHash := "2354baf3a6288b3a7ab28da76bc04a928ef4e1abf8c3fac8cfef2732dac1ba0b"
	panHash := "03e9aced66b5740b57542301a6a74dc6a2b2c520f0f84958b84d095fc0e7c841"

	gotAH, gotRawA, gotPH, gotRawP := resolveDedupIdentities(dto.DedupInput{
		AadhaarHash: strings.ToUpper(aadhaarHash),
		PANHash:     " " + strings.ToUpper(panHash) + " ",
	})
	if gotAH != aadhaarHash || gotRawA != "" {
		t.Fatalf("got (%q, %q), want (%q, \"\")", gotAH, gotRawA, aadhaarHash)
	}
	if gotPH != panHash || gotRawP != "" {
		t.Fatalf("got (%q, %q), want (%q, \"\")", gotPH, gotRawP, panHash)
	}

	_, gotRawA, gotPH, gotRawP = resolveDedupIdentities(dto.DedupInput{
		Aadhaar: "234567890123",
		PANHash: "amxpx0006k",
	})
	if gotRawA != "234567890123" || gotRawP != "AMXPX0006K" || gotPH != NormalizeAndHash("AMXPX0006K") {
		t.Fatalf("unexpected raw resolution: rawA=%q rawP=%q ph=%q", gotRawA, gotRawP, gotPH)
	}
}
