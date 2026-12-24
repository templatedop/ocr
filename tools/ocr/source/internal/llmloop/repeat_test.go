// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llmloop

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/session"
)

func callReply(id, name, args string) *llm.ChatResponse {
	return &llm.ChatResponse{Choices: []llm.Choice{{
		Message: llm.ResponseMessage{Role: "assistant", ToolCalls: []llm.ToolCall{{
			ID: id, Type: "function", Function: llm.FunctionCall{Name: name, Arguments: args},
		}}},
		FinishReason: "tool_calls",
	}}}
}

func searchRunner(t *testing.T, client llm.LLMClient, searches *int) *Runner {
	def := func(name string) llm.ToolDef {
		return llm.ToolDef{Type: "function", Function: llm.FunctionDef{Name: name}}
	}
	return NewRunner(Deps{
		LLMClient: client,
		Session:   session.New(t.TempDir(), "main", "fake", session.SessionOptions{}),
	}, Task{
		ToolDefs:            []llm.ToolDef{def("code_search"), def("code_comment"), def("task_done")},
		MaxRounds:           30,
		MaxContextTokens:    100_000,
		MaxCompletionTokens: 1000,
		Grace:               GracePolicy{Tools: []llm.ToolDef{def("code_comment"), def("task_done")}},
		ExecuteTool: func(_ context.Context, _ string, call llm.ToolCall, _ *session.TaskRecord, _ string) ToolOutcome {
			switch call.Function.Name {
			case "task_done":
				return ToolOutcome{Action: Complete}
			case "code_search":
				*searches++
				return ToolOutcome{Content: fmt.Sprintf("result %d", *searches)}
			}
			return ToolOutcome{Content: "ok"}
		},
	})
}

func lastText(req llm.ChatRequest) string { return req.Messages[len(req.Messages)-1].ExtractText() }

func TestRun_RepeatedSearchIsNotRunAgain(t *testing.T) {
	searches := 0
	client := &limitClient{replies: []*llm.ChatResponse{
		callReply("a", "code_search", `{"search_text":"Query","use_perl_regexp":true}`),
		callReply("b", "code_search", `{"use_perl_regexp": true, "search_text": "Query"}`),
		callReply("c", "code_search", `{"search_text":"Query"}`),
		callReply("d", "task_done", `{}`),
	}}
	result, err := searchRunner(t, client, &searches).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || !result.Completed {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if searches != 2 {
		t.Errorf("searches run = %d, want 2: the same arguments in another order are a repeat, other arguments are not", searches)
	}
	if got := lastText(client.requests[2]); !strings.Contains(got, "already made this exact call") {
		t.Errorf("answer to the repeat = %q", got)
	}
}

func TestRun_SearchRunsAgainOnceItsResultLeftTheConversation(t *testing.T) {
	guard := newRepeatGuard()
	call := llm.ToolCall{ID: "a", Function: llm.FunctionCall{Name: "code_search", Arguments: `{"search_text":"Query"}`}}
	guard.remember(call, "result")
	if !guard.repeats(call, []llm.Message{llm.NewToolResultMessage("a", "result")}) {
		t.Error("the result is still in the conversation, so the call is a repeat")
	}
	if guard.repeats(call, []llm.Message{llm.NewTextMessage("user", "summary")}) {
		t.Error("compression removed the result, so the call must run again")
	}
}

func TestRepeatGuard_IgnoresFailuresAndFindings(t *testing.T) {
	guard := newRepeatGuard()
	history := []llm.Message{llm.NewToolResultMessage("a", "x")}
	failed := llm.ToolCall{ID: "a", Function: llm.FunctionCall{Name: "file_read", Arguments: `{"file_path":"a.go"}`}}
	guard.remember(failed, "Error: timed out")
	if guard.repeats(failed, history) {
		t.Error("a failed call may be tried again")
	}
	finding := llm.ToolCall{ID: "a", Function: llm.FunctionCall{Name: "code_comment", Arguments: `{}`}}
	guard.remember(finding, "ok")
	if guard.repeats(finding, history) {
		t.Error("only lookups are checked")
	}
}

func TestRun_OnlyRepeatsEndsWithSubmissionRound(t *testing.T) {
	searches := 0
	search := func(id string) *llm.ChatResponse { return callReply(id, "code_search", `{"search_text":"Query"}`) }
	client := &limitClient{replies: []*llm.ChatResponse{search("a"), search("b"), search("c"), search("d"), callReply("e", "task_done", `{}`)}}
	result, err := searchRunner(t, client, &searches).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Completed || result.StopReason != StopRepeating {
		t.Errorf("result = %+v, want completed in the final round with repeated_calls", result)
	}
	if searches != 1 || len(client.requests) != 5 {
		t.Errorf("searches = %d, requests = %d, want 1 and 5", searches, len(client.requests))
	}
	final := client.requests[4]
	if len(final.Tools) != 2 || !strings.Contains(lastText(final), "task_done") {
		t.Errorf("final request offers %d tools and says %q", len(final.Tools), lastText(final))
	}
}

func TestRun_NewCallResetsTheRepeatCount(t *testing.T) {
	searches := 0
	search := func(id, text string) *llm.ChatResponse {
		return callReply(id, "code_search", `{"search_text":"`+text+`"}`)
	}
	client := &limitClient{replies: []*llm.ChatResponse{
		search("a", "x"), search("b", "x"), search("c", "x"), search("d", "y"), search("e", "x"), search("f", "y"), callReply("g", "task_done", `{}`),
	}}
	result, err := searchRunner(t, client, &searches).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || !result.Completed || result.StopReason != StopNone {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
}
