package dto

import "testing"

func TestNormalizeFinalStatus(t *testing.T) {
	for raw, want := range map[string]string{
		"SUCCESS": "SUCCESS", " success ": "SUCCESS",
		"FAIL": "FAILED", "FAILED": "FAILED", "Failure": "FAILED",
		"ABORT": "FAILED", "aborted": "FAILED",
		"PENDING": "PENDING",
		"NA":      "", "N/A": "", "": "", "null": "", "Processing": "", "SUCCESSFUL?": "",
	} {
		if got := NormalizeFinalStatus(raw); got != want {
			t.Errorf("%q: got %q, want %q", raw, got, want)
		}
	}
}
