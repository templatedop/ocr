// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package scan

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alibaba/open-code-review/internal/config/template"
	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/reviewtask"
	"github.com/alibaba/open-code-review/internal/session"
	"github.com/alibaba/open-code-review/internal/tool"
)

// scriptedClient answers from a function that sees the file under review and
// how many requests that file has already made.
type scriptedClient struct {
	mu     sync.Mutex
	seen   map[string]int
	answer func(ctx context.Context, path string, n int, req llm.ChatRequest) (*llm.ChatResponse, error)
}

func (c *scriptedClient) CompletionsWithCtx(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	path := ""
	for _, line := range strings.Split(req.Messages[len(req.Messages)-1].ExtractText()+"\n"+req.Messages[0].ExtractText(), "\n") {
		if p, ok := strings.CutPrefix(line, "FILE="); ok {
			path = p
			break
		}
	}
	c.mu.Lock()
	if c.seen == nil {
		c.seen = map[string]int{}
	}
	c.seen[path]++
	n := c.seen[path]
	c.mu.Unlock()
	return c.answer(ctx, path, n, req)
}

func (c *scriptedClient) count(path string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen[path]
}

func dispatchAgent(t *testing.T, client llm.LLMClient, concurrency, batchSize int, change func(*template.ScanTemplate), paths ...string) *Agent {
	t.Helper()
	tpl := template.ScanTemplate{
		MaxTokens:           100000,
		MaxToolRequestTimes: 10,
		BatchStrategy:       string(BatchByLanguage),
		BatchSize:           batchSize,
		MainTask: template.LlmConversation{Messages: []template.ChatMessage{
			{Role: "user", Content: "FILE={{current_file_path}}\n{{file_content}}"},
		}},
	}
	if change != nil {
		change(&tpl)
	}
	collector := tool.NewCommentCollector()
	registry := tool.NewRegistry()
	registry.Register(&tool.CodeCommentProvider{Collector: collector})
	registry.Freeze()
	a := NewAgent(Args{
		Template: tpl, LLMClient: client, Model: "test", Tools: registry,
		MainToolDefs: []llm.ToolDef{
			{Type: "function", Function: llm.FunctionDef{Name: "code_comment"}},
			{Type: "function", Function: llm.FunctionDef{Name: "task_done"}},
		},
		CommentCollector:  collector,
		CommentWorkerPool: reviewtask.NewCommentWorkerPool(2),
		MaxConcurrency:    concurrency,
		SkipSummary:       true,
		Session:           session.New(t.TempDir(), "main", "test", session.SessionOptions{ReviewMode: session.ReviewModeFullScan}),
	})
	for _, p := range paths {
		a.items = append(a.items, model.ScanItem{Path: p, Content: "package x\n\nfunc F() {}\n", LineCount: 3})
	}
	return a
}

func warningTypes(a *Agent) map[string]int {
	out := map[string]int{}
	for _, w := range a.Warnings() {
		out[w.Type]++
	}
	return out
}

func TestDispatch_RetriesFailedFileAfterTheOthers(t *testing.T) {
	client := &scriptedClient{answer: func(_ context.Context, path string, n int, _ llm.ChatRequest) (*llm.ChatResponse, error) {
		if path == "bad.go" && n == 1 {
			return nil, errors.New("connection reset")
		}
		return scanTaskDoneResponse(), nil
	}}
	a := dispatchAgent(t, client, 1, 50, nil, "bad.go", "ok.go")
	if _, err := a.dispatchSubtasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := client.count("bad.go"); got != 2 {
		t.Fatalf("bad.go requests = %d, want 2", got)
	}
	if n := warningTypes(a)["scan_subtask_error"]; n != 0 {
		t.Errorf("a recovered file still reports %d error(s)", n)
	}
	cov := a.Coverage()
	if cov.Selected != 2 || cov.Completed != 2 || cov.Failed != 0 || cov.Recovered != 1 {
		t.Errorf("coverage = %+v", cov)
	}
}

func TestDispatch_RetryDoesNotDuplicateEarlierFindings(t *testing.T) {
	client := &scriptedClient{answer: func(_ context.Context, path string, n int, _ llm.ChatRequest) (*llm.ChatResponse, error) {
		if path != "bad.go" {
			return scanTaskDoneResponse(), nil
		}
		switch n {
		case 1, 3:
			return scanCodeCommentResponse("same finding"), nil
		case 2:
			return nil, errors.New("connection reset")
		}
		return scanTaskDoneResponse(), nil
	}}
	a := dispatchAgent(t, client, 1, 50, nil, "bad.go", "ok.go")
	comments, err := a.dispatchSubtasks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 {
		t.Errorf("comments = %d, want 1", len(comments))
	}
}

func TestDispatch_KeepsEarlierFindingsWhenRetryFails(t *testing.T) {
	client := &scriptedClient{answer: func(_ context.Context, path string, n int, _ llm.ChatRequest) (*llm.ChatResponse, error) {
		if path != "bad.go" {
			return scanTaskDoneResponse(), nil
		}
		if n == 1 {
			return scanCodeCommentResponse("kept finding"), nil
		}
		return nil, errors.New("connection reset")
	}}
	a := dispatchAgent(t, client, 1, 50, nil, "bad.go", "ok.go")
	comments, err := a.dispatchSubtasks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].Content != "kept finding" {
		t.Errorf("comments = %+v, want the first attempt's finding", comments)
	}
	cov := a.Coverage()
	if cov.Failed != 1 || cov.Completed != 1 || len(cov.FailedFiles) != 1 || cov.FailedFiles[0].Path != "bad.go" {
		t.Errorf("coverage = %+v", cov)
	}
}

func TestDispatch_NoRetryWhenNothingSucceeded(t *testing.T) {
	client := &scriptedClient{answer: func(context.Context, string, int, llm.ChatRequest) (*llm.ChatResponse, error) {
		return nil, errors.New("401 unauthorized")
	}}
	a := dispatchAgent(t, client, 1, 50, nil, "a.go", "b.go")
	if _, err := a.dispatchSubtasks(t.Context()); err == nil {
		t.Fatal("want an error when every file failed")
	}
	if client.count("a.go") != 1 || client.count("b.go") != 1 {
		t.Error("a broken configuration must not double the requests")
	}
}

func TestDispatch_SlowFileDoesNotHoldBackTheNextBatch(t *testing.T) {
	nextBatchRan := make(chan struct{})
	client := &scriptedClient{answer: func(ctx context.Context, path string, _ int, _ llm.ChatRequest) (*llm.ChatResponse, error) {
		switch path {
		case "a-slow.go":
			select {
			case <-nextBatchRan:
			case <-time.After(3 * time.Second):
				return nil, errors.New("the second batch never started")
			}
		case "z-next.go":
			close(nextBatchRan)
		}
		return scanTaskDoneResponse(), nil
	}}
	a := dispatchAgent(t, client, 2, 1, nil, "a-slow.go", "z-next.go")
	if _, err := a.dispatchSubtasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if w := a.Warnings(); len(w) != 0 {
		t.Errorf("warnings = %+v", w)
	}
}

func TestDispatch_DroppedFindingLeavesFileIncomplete(t *testing.T) {
	client := &scriptedClient{answer: func(_ context.Context, path string, n int, _ llm.ChatRequest) (*llm.ChatResponse, error) {
		if path == "bad.go" && n%4 != 0 {
			resp := scanCodeCommentResponse("x")
			resp.Choices[0].Message.ToolCalls[0].Function.Arguments = `{"comments":[{"content":"cut o`
			return resp, nil
		}
		return scanTaskDoneResponse(), nil
	}}
	a := dispatchAgent(t, client, 1, 50, nil, "bad.go", "ok.go")
	if _, err := a.dispatchSubtasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	if cov := a.Coverage(); cov.Failed != 1 || cov.Completed != 1 {
		t.Errorf("coverage = %+v, want bad.go failed", cov)
	}
	if got := client.count("bad.go"); got != 8 {
		t.Errorf("bad.go requests = %d, want two attempts of 4", got)
	}
}

func TestDispatch_FilterRemovesDisprovedFinding(t *testing.T) {
	var filterPrompt string
	client := &scriptedClient{answer: func(_ context.Context, _ string, _ int, req llm.ChatRequest) (*llm.ChatResponse, error) {
		if len(req.Tools) == 2 && req.Tools[0].Function.Name == "report_incorrect_comments" {
			filterPrompt = req.Messages[0].ExtractText()
			resp := scanTaskDoneResponse()
			resp.Choices[0].Message.ToolCalls[0].Function = llm.FunctionCall{
				Name: "report_incorrect_comments", Arguments: `{"analysis":["c-0 is absent"],"comment_ids":["c-0"]}`,
			}
			return resp, nil
		}
		if len(req.Messages) == 1 {
			return scanCodeCommentResponse("wrong", "right"), nil
		}
		return scanTaskDoneResponse(), nil
	}}
	a := dispatchAgent(t, client, 1, 50, func(tpl *template.ScanTemplate) {
		tpl.ReviewFilterTask = &template.LlmConversation{Messages: []template.ChatMessage{
			{Role: "user", Content: "{{path}}|{{file_content}}|{{comments}}"},
		}}
	}, "a.go")
	comments, err := a.dispatchSubtasks(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].Content != "right" {
		t.Errorf("comments = %+v, want only the finding that was not disproved", comments)
	}
	if !strings.Contains(filterPrompt, "func F() {}") || !strings.Contains(filterPrompt, `"c-1"`) {
		t.Errorf("filter prompt = %q, want file content and comments", filterPrompt)
	}
}

func TestDispatch_BudgetStopCountsUnstartedFiles(t *testing.T) {
	a := dispatchAgent(t, &fakeBudgetClient{perCallTokens: 50_000}, 1, 50, nil, "a.go", "b.go", "c.go")
	a.args.MaxTokensBudget = 60_000
	if _, err := a.dispatchSubtasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	cov := a.Coverage()
	if cov.NotRun == 0 || cov.Completed+cov.Failed+cov.NotRun != cov.Selected {
		t.Errorf("coverage = %+v, want the skipped files counted", cov)
	}
}

func TestDispatch_PanicStaysInItsFile(t *testing.T) {
	client := &scriptedClient{answer: func(_ context.Context, path string, _ int, _ llm.ChatRequest) (*llm.ChatResponse, error) {
		if path == "bad.go" {
			panic("boom")
		}
		return scanTaskDoneResponse(), nil
	}}
	a := dispatchAgent(t, client, 2, 50, nil, "bad.go", "ok.go")
	if _, err := a.dispatchSubtasks(t.Context()); err != nil {
		t.Fatal(err)
	}
	cov := a.Coverage()
	if cov.Completed != 1 || cov.Failed != 1 || !strings.Contains(cov.FailedFiles[0].Reason, "boom") {
		t.Errorf("coverage = %+v", cov)
	}
}

func TestDispatch_CancelledRunKeepsFinishedFilesForResume(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &scriptedClient{answer: func(_ context.Context, path string, _ int, _ llm.ChatRequest) (*llm.ChatResponse, error) {
		if path == "b.go" {
			cancel()
			return nil, context.Canceled
		}
		return scanTaskDoneResponse(), nil
	}}
	a := dispatchAgent(t, client, 1, 50, nil, "a.go", "b.go", "c.go")
	if _, err := a.dispatchSubtasks(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want cancelled", err)
	}
	if cov := a.Coverage(); cov.Completed != 1 || cov.Failed != 1 || cov.NotRun != 1 {
		t.Errorf("coverage = %+v", cov)
	}
	if client.count("b.go") != 1 {
		t.Error("a cancelled run must not start a second pass")
	}
}

func TestWorthRetrying(t *testing.T) {
	want := map[llmloop.MainLoopStop]bool{
		llmloop.StopEmptyRounds: true, llmloop.StopOutputLimit: true, llmloop.StopRepeating: true,
		llmloop.StopMaxRounds: false, llmloop.StopTokenBudget: false, llmloop.StopCompression: false,
	}
	for stop, retry := range want {
		if got := worthRetrying(stop); got != retry {
			t.Errorf("worthRetrying(%v) = %v, want %v", stop, got, retry)
		}
	}
}
