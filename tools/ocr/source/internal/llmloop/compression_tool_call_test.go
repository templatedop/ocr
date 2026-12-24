// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llmloop

import (
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
)

func TestBuildMessageXML_KeepsToolCalls(t *testing.T) {
	calls := []llm.ToolCall{{ID: "1", Type: "function", Function: llm.FunctionCall{
		Name: "code_comment", Arguments: `{"comments":[{"content":"rows never closed"}]}`,
	}}}
	got := buildMessageXML([]llm.Message{llm.NewToolCallMessage("", calls, llm.NativeTurn{}, "")})
	if !strings.Contains(got, "code_comment") || !strings.Contains(got, "rows never closed") {
		t.Errorf("history for the summary = %q, want the submitted finding in it", got)
	}
}
