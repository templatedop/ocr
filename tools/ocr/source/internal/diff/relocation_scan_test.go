// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package diff

import (
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/config/template"
	"github.com/alibaba/open-code-review/internal/model"
)

func TestBuildReLocationMessages_UsesFileContentWithoutDiff(t *testing.T) {
	task := &template.LlmConversation{Messages: []template.ChatMessage{{Role: "user", Content: "<{diff}>"}}}
	msgs := BuildReLocationMessages(&model.LlmComment{}, &model.Diff{NewFileContent: "func F() {}"}, task)
	if got := msgs[0].ExtractText(); !strings.Contains(got, "<func F() {}>") {
		t.Errorf("prompt = %q, want the scanned file content", got)
	}
}
