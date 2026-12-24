// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llmloop

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/tool"
)

// maxRepeatRounds is how many rounds in a row may consist only of lookups the
// model already made before the conversation goes to its final round.
const maxRepeatRounds = 3

const repeatMessage = "You already made this exact call and its result is still in this conversation. " +
	"The code has not changed, so the answer is the same. Do not repeat it. " +
	"Look up something else, submit a finding, or call task_done."

const repeatFinalMessage = "You keep repeating lookups whose results you already have. " +
	"Submit every finding you have not reported yet and call task_done in the same reply."

// repeatGuard recognises lookups that one conversation already made. The code
// under review does not change during a run, so their answers cannot differ.
type repeatGuard struct {
	resultID map[string]string // call signature to the ID of the call that answered it
}

func newRepeatGuard() *repeatGuard { return &repeatGuard{resultID: map[string]string{}} }

// repeats reports whether call was answered before and messages still hold the
// answer. Compression may have removed it, and then the call must run again.
func (g *repeatGuard) repeats(call llm.ToolCall, messages []llm.Message) bool {
	signature, ok := lookupSignature(call)
	if !ok {
		return false
	}
	id, ok := g.resultID[signature]
	if !ok {
		return false
	}
	for _, m := range messages {
		if m.Role == "tool" && m.ToolCallID == id {
			return true
		}
	}
	return false
}

func (g *repeatGuard) remember(call llm.ToolCall, result string) {
	if signature, ok := lookupSignature(call); ok && result != "" && !strings.HasPrefix(result, "Error") {
		g.resultID[signature] = call.ID
	}
}

// lookupSignature identifies a read-only call by its name and arguments,
// whatever the order of the arguments.
func lookupSignature(call llm.ToolCall) (string, bool) {
	switch call.Function.Name {
	case tool.CodeSearch.Name(), tool.FileRead.Name(), tool.FileFind.Name(), tool.FileReadDiff.Name():
	default:
		return "", false
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return "", false
	}
	canonical, err := json.Marshal(args)
	if err != nil {
		return "", false
	}
	return fmt.Sprintf("%s %s", call.Function.Name, canonical), true
}
