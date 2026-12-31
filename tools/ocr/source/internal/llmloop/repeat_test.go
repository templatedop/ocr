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
	guard.remember(call, "result", "a.go")
	if !isRepeat(guard, call, []llm.Message{llm.NewToolResultMessage("a", "result")}) {
		t.Error("the result is still in the conversation, so the call is a repeat")
	}
	if isRepeat(guard, call, []llm.Message{llm.NewTextMessage("user", "summary")}) {
		t.Error("compression removed the result, so the call must run again")
	}
}

func TestRepeatGuard_IgnoresFailures(t *testing.T) {
	guard := newRepeatGuard()
	history := []llm.Message{llm.NewToolResultMessage("a", "x")}
	failed := llm.ToolCall{ID: "a", Function: llm.FunctionCall{Name: "file_read", Arguments: `{"file_path":"a.go"}`}}
	guard.remember(failed, "Error: timed out", "a.go")
	if isRepeat(guard, failed, history) {
		t.Error("a failed call may be tried again")
	}
	finding := llm.ToolCall{ID: "a", Function: llm.FunctionCall{Name: "code_comment", Arguments: `{}`}}
	guard.remember(finding, "Error: rejected", "a.go")
	if isRepeat(guard, finding, history) {
		t.Error("a rejected finding was not recorded")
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

func finalRunner(t *testing.T, client llm.LLMClient, maxRounds int) *Runner {
	searches := 0
	runner := searchRunner(t, client, &searches)
	runner.task.MaxRounds = maxRounds
	runner.task.Grace.Rounds = 3
	return runner
}

func TestRun_FinalRoundLetsTheModelFinish(t *testing.T) {
	finding := `{"comments":[{"content":"a","existing_code":"x"}]}`
	final := []*llm.ChatResponse{
		callReply("f1", "code_comment", finding),
		callReply("f2", "code_search", `{"search_text":"z"}`),
		callReply("f3", "task_done", `{}`),
	}
	search := func(id string) *llm.ChatResponse { return callReply(id, "code_search", `{"search_text":"Query"}`) }
	for _, tc := range []struct {
		stop      MainLoopStop
		maxRounds int
		main      []*llm.ChatResponse
	}{
		{StopRepeating, 30, []*llm.ChatResponse{search("a"), search("b"), search("c"), search("d")}},
		{StopMaxRounds, 1, []*llm.ChatResponse{search("a")}},
	} {
		t.Run(tc.stop.String(), func(t *testing.T) {
			client := &limitClient{replies: append(append([]*llm.ChatResponse(nil), tc.main...), final...)}
			result, err := finalRunner(t, client, tc.maxRounds).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
			if err != nil || !result.Completed || result.StopReason != tc.stop {
				t.Fatalf("result = %+v, err = %v, want completed with %v", result, err, tc.stop)
			}
			last := client.requests[len(client.requests)-1]
			if len(last.Tools) != 2 || !strings.Contains(lastText(last), "task_done") {
				t.Errorf("last request offers %d tools and says %q", len(last.Tools), lastText(last))
			}
			answered := map[string]bool{}
			for _, m := range last.Messages {
				answered[m.ToolCallID] = true
			}
			if !answered["f1"] || !answered["f2"] {
				t.Errorf("the final calls were not answered: %v", answered)
			}
		})
	}
}

func TestRun_FinalRoundRemindsAfterTextOnly(t *testing.T) {
	done := "All done."
	text := &llm.ChatResponse{Choices: []llm.Choice{{Message: llm.ResponseMessage{Role: "assistant", Content: &done}, FinishReason: "stop"}}}
	client := &limitClient{replies: []*llm.ChatResponse{
		callReply("a", "code_search", `{"search_text":"Query"}`), text, callReply("b", "task_done", `{}`),
	}}
	result, err := finalRunner(t, client, 1).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || !result.Completed {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
}

func TestRun_FinalRoundIsBounded(t *testing.T) {
	client := &limitClient{replies: []*llm.ChatResponse{callReply("a", "code_search", `{"search_text":"Query"}`)}}
	for i := range 6 {
		client.replies = append(client.replies, callReply(fmt.Sprint("f", i), "code_comment", `{"comments":[]}`))
	}
	result, err := finalRunner(t, client, 1).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || result.Completed {
		t.Fatalf("result = %+v, err = %v, want incomplete", result, err)
	}
	if len(client.requests) != 4 {
		t.Errorf("requests = %d, want 1 and 3 final ones", len(client.requests))
	}
}

func TestRun_SpentTokenBudgetGetsOneFinalRound(t *testing.T) {
	first := callReply("a", "code_search", `{"search_text":"Query"}`)
	first.Usage = &llm.UsageInfo{TotalTokens: 100, PromptTokens: 100}
	client := &limitClient{replies: []*llm.ChatResponse{
		first, callReply("b", "code_comment", `{"comments":[]}`), callReply("c", "task_done", `{}`),
	}}
	runner := finalRunner(t, client, 30)
	runner.deps.MaxTokensBudget = 10
	result, err := runner.Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || result.StopReason != StopTokenBudget || len(client.requests) != 2 {
		t.Fatalf("result = %+v, err = %v, requests = %d, want token_budget after 2", result, err, len(client.requests))
	}
}

func TestRun_ResubmittedFindingsEndTheReview(t *testing.T) {
	submit := func(id, content string) *llm.ChatResponse {
		return callReply(id, "code_comment", `{"comments":[{"content":"`+content+`","existing_code":"x := 1"}]}`)
	}
	client := &limitClient{replies: []*llm.ChatResponse{
		submit("a", "bug"), submit("b", "bug"), submit("c", "bug, reworded"), submit("d", "bug, reworded again"), callReply("e", "task_done", `{}`),
	}}
	runner := finalRunner(t, client, 30)
	recorded := 0
	execute := runner.task.ExecuteTool
	runner.task.ExecuteTool = func(ctx context.Context, key string, call llm.ToolCall, rec *session.TaskRecord, thinking string) ToolOutcome {
		if call.Function.Name == "code_comment" {
			recorded++
		}
		return execute(ctx, key, call, rec, thinking)
	}
	result, err := runner.Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || !result.Completed || result.StopReason != StopRepeating {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if recorded != 3 {
		t.Errorf("recorded = %d, want 3: only the identical finding is skipped, a reworded one may be new", recorded)
	}
	if got := lastText(client.requests[2]); !strings.Contains(got, "already recorded") {
		t.Errorf("answer to the identical finding = %q", got)
	}
	if got := lastText(client.requests[3]); !strings.Contains(got, "same code") {
		t.Errorf("answer to the reworded finding = %q", got)
	}
}

func TestRepeatGuard_FileReadInsideLinesAlreadyRead(t *testing.T) {
	read := func(id, args string) llm.ToolCall {
		return llm.ToolCall{ID: id, Function: llm.FunctionCall{Name: "file_read", Arguments: args}}
	}
	first := "File: a.go (Total lines: 300)\nIS_TRUNCATED: false\nLINE_RANGE: 100-200\n"
	second := "File: a.go (Total lines: 300)\nIS_TRUNCATED: false\nLINE_RANGE: 201-300\n"
	guard := newRepeatGuard()
	guard.remember(read("1", `{"file_path":"a.go","start_line":100,"end_line":200}`), first, "a.go")
	guard.remember(read("2", `{"file_path":"a.go","start_line":201}`), second, "a.go")
	history := []llm.Message{llm.NewToolResultMessage("1", first), llm.NewToolResultMessage("2", second)}
	for _, tc := range []struct {
		args string
		want bool
	}{
		{`{"file_path":"a.go","start_line":120,"end_line":180}`, true},
		{`{"file_path":"a.go","start_line":"120","end_line":"180"}`, true},
		{`{"file_path":"a.go","start_line":150,"end_line":250}`, true},
		{`{"file_path":"a.go","start_line":150}`, true},
		{`{"file_path":"a.go","start_line":99,"end_line":180}`, false},
		{`{"file_path":"b.go","start_line":120,"end_line":180}`, false},
		{`{"file_path":"a.go"}`, false},
		{`{"file_path":"a.go","start_line":400}`, false},
		{`{"file_path":"a.go","start_line":301,"end_line":320}`, false},
		{`{"file_path":"a.go","start_line":120,"end_line":180,"ref":"other"}`, false},
	} {
		if _, got := guard.answer(read("3", tc.args), history, "a.go"); got != tc.want {
			t.Errorf("%s: repeat = %v, want %v", tc.args, got, tc.want)
		}
	}
	if _, got := guard.answer(read("3", `{"file_path":"a.go","start_line":150,"end_line":250}`), history[:1], "a.go"); got {
		t.Error("compression removed part of the lines, so the call must run again")
	}
}

func isRepeat(guard *repeatGuard, call llm.ToolCall, messages []llm.Message) bool {
	_, repeat := guard.answer(call, messages, "a.go")
	return repeat
}

func TestRun_SameSearchOverChangingFilesEndsTheReview(t *testing.T) {
	client := &limitClient{}
	for i := range 40 {
		client.replies = append(client.replies, callReply(fmt.Sprint("s", i), "code_search",
			fmt.Sprintf(`{"search_text":"GET","file_patterns":[":(exclude)f%d.go"]}`, i)))
	}
	client.replies[12] = callReply("done", "task_done", `{}`)
	searches := 0
	runner := searchRunner(t, client, &searches)
	result, err := runner.Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || result.StopReason != StopRepeating {
		t.Fatalf("result = %+v, err = %v, want repeated_calls", result, err)
	}
	if searches != 8 {
		t.Errorf("searches = %d, want 8: five over different files, then three rounds with a warning", searches)
	}
	if got := lastText(client.requests[5]); strings.Contains(got, "searching for the same text") {
		t.Errorf("the fifth search was already refused: %q", got)
	}
	if got := lastText(client.requests[6]); !strings.HasPrefix(got, "result 6") || !strings.Contains(got, "searching for the same text") {
		t.Errorf("answer to the sixth search = %q, want its result and a warning", got)
	}
}

func TestRun_SameSearchWithChangingOptionsEndsTheReview(t *testing.T) {
	client := &limitClient{}
	for i := range 12 {
		client.replies = append(client.replies, callReply(fmt.Sprint("s", i), "code_search", fmt.Sprintf(
			`{"search_text":"swagger","file_patterns":["docs/api.json"],"side":%q,"case_sensitive":%t,"use_perl_regexp":%t}`,
			[]string{"old", "new", ""}[i/4], i%2 == 0, i%4 < 2)))
	}
	client.replies = append(client.replies, callReply("done", "task_done", `{}`))
	searches := 0
	runner := searchRunner(t, client, &searches)
	result, err := runner.Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || result.StopReason != StopRepeating {
		t.Fatalf("result = %+v, err = %v, want repeated_calls", result, err)
	}
	if searches != 8 {
		t.Errorf("searches = %d, want 8", searches)
	}
}

// Qwen alternated for 80 rounds between a search it kept repeating and one it
// changed a little each time, so three repeats in a row never came.
func TestRun_RepeatsBetweenNewCallsEndTheReview(t *testing.T) {
	client := &limitClient{}
	for i := range 40 {
		args := `{"search_text":"pmtgwRepo"}`
		if i%2 == 0 {
			args = fmt.Sprintf(`{"search_text":"func applySummary%d"}`, i)
		}
		client.replies = append(client.replies, callReply(fmt.Sprint("s", i), "code_search", args))
	}
	client.replies[18] = callReply("done", "task_done", `{}`)
	searches := 0
	runner := searchRunner(t, client, &searches)
	result, err := runner.Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || !result.Completed || result.StopReason != StopRepeating {
		t.Fatalf("result = %+v, err = %v, want completed after repeated_calls", result, err)
	}
	if got := len(client.requests); got != 19 {
		t.Errorf("requests = %d, want 19: eight repeats in the last 16 rounds, then the final round", got)
	}
}

func TestRepeatRounds_OccasionalRepeatsDoNotEndTheReview(t *testing.T) {
	var rounds repeatRounds
	for i := range 100 {
		if rounds.add(i%3 == 0) {
			t.Fatalf("stopped in round %d although two of three rounds were new", i)
		}
	}
}
