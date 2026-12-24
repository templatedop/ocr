// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/scan"
)

type coverageProvider struct {
	mockResultProvider
	coverage scan.Coverage
}

func (p *coverageProvider) Coverage() scan.Coverage { return p.coverage }

func partCovered() *coverageProvider {
	return &coverageProvider{
		mockResultProvider: mockResultProvider{filesReviewed: 11},
		coverage: scan.Coverage{Selected: 11, Completed: 1, Failed: 10,
			FailedFiles: []scan.FailedFile{{Path: "a.go", Reason: "timeout"}}},
	}
}

func TestEmitRunResult_JSONCoverage(t *testing.T) {
	var out bytes.Buffer
	if err := emitRunResult(t.Context(), partCovered(), nil, time.Now(), "json", "human", nil, nil, &out, nil); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Coverage *scan.Coverage `json:"coverage"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Coverage == nil || got.Coverage.Completed != 1 || got.Coverage.Failed != 10 || len(got.Coverage.FailedFiles) != 1 {
		t.Errorf("coverage = %+v", got.Coverage)
	}
}

func TestEmitRunResult_TextCoverage(t *testing.T) {
	var out bytes.Buffer
	if err := emitRunResult(t.Context(), partCovered(), nil, time.Now(), "text", "human", nil, nil, &out, nil); err != nil {
		t.Fatal(err)
	}
	if want := "Coverage: 1 of 11 selected files reviewed, 10 failed, 0 not started."; !strings.Contains(out.String(), want) {
		t.Errorf("output = %q, want %q", out.String(), want)
	}
}

func TestIncompleteScanError(t *testing.T) {
	if err := incompleteScanError(scan.Coverage{Selected: 2, Completed: 2}, true); err != nil {
		t.Errorf("complete scan: %v", err)
	}
	short := scan.Coverage{Selected: 2, Completed: 1, NotRun: 1}
	if err := incompleteScanError(short, false); err != nil {
		t.Errorf("flag off: %v", err)
	}
	if err := incompleteScanError(short, true); err == nil {
		t.Error("flag on: want an error for an incomplete scan")
	}
}

func TestScanFlags_NewOptions(t *testing.T) {
	opts, err := parseScanFlags([]string{"--no-filter", "--rules-only", "--skip-generated", "--fail-on-incomplete"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.noFilter || !opts.rulesOnly || !opts.skipGenerated || !opts.failOnIncomplete {
		t.Errorf("options = %+v", opts)
	}
}
