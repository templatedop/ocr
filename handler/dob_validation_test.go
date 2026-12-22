package handler

import (
	"testing"
	"time"
)

func TestValidateDOBRangeAt(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		dob     string
		wantErr bool
	}{
		{"today", "2026-12-04", false},
		{"tomorrow", "2026-12-05", true},
		{"far future", "2099-01-01", true},
		{"year 0007", "0007-01-13", true},
		{"exactly 110 years", "1916-12-04", false},
		{"110 years and a day", "1916-12-03", true},
		{"normal adult", "1985-04-12", false},
	}
	for _, c := range cases {
		dob, err := time.Parse("2006-01-02", c.dob)
		if err != nil {
			t.Fatalf("%s: bad test date: %v", c.name, err)
		}
		if got := validateDOBRangeAt(dob, now) != nil; got != c.wantErr {
			t.Errorf("%s (%s): error = %v, want error = %v", c.name, c.dob, got, c.wantErr)
		}
	}
}
