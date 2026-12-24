// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package template

import (
	"strings"
	"testing"
)

func TestApplyRulesOnly(t *testing.T) {
	review, err := LoadDefault()
	if err != nil {
		t.Fatal(err)
	}
	scan, err := LoadScanDefault()
	if err != nil {
		t.Fatal(err)
	}
	review.ApplyRulesOnly()
	scan.ApplyRulesOnly()
	for name, conv := range map[string]*LlmConversation{
		"review main": &review.MainTask, "review plan": review.PlanTask,
		"scan main": &scan.MainTask, "scan plan": scan.PlanTask,
	} {
		if got := conv.Messages[0]; got.Role != "system" || !strings.Contains(got.Content, "Rules only") {
			t.Errorf("%s: system prompt lacks the restriction", name)
		}
	}
	if strings.Contains(scan.ReviewFilterTask.Messages[0].Content, "Rules only") {
		t.Error("the filter prompt must stay unchanged")
	}
}

func TestScanTemplateFilterPromptHasItsPlaceholders(t *testing.T) {
	scan, err := LoadScanDefault()
	if err != nil {
		t.Fatal(err)
	}
	var text string
	for _, m := range scan.ReviewFilterTask.Messages {
		text += m.Content
	}
	for _, want := range []string{"{{path}}", "{{file_content}}", "{{comments}}", "report_incorrect_comments", "approve_all_comments"} {
		if !strings.Contains(text, want) {
			t.Errorf("filter prompt lacks %s", want)
		}
	}
}
