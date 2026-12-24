// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llmloop

import (
	"context"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/session"
)

type limitClient struct {
	requests []llm.ChatRequest
	replies  []*llm.ChatResponse
}

func (c *limitClient) CompletionsWithCtx(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	c.requests = append(c.requests, req)
	reply := c.replies[0]
	if len(c.replies) > 1 {
		c.replies = c.replies[1:]
	}
	return reply, nil
}

func cutOffReply() *llm.ChatResponse {
	return &llm.ChatResponse{Choices: []llm.Choice{{
		Message:      llm.ResponseMessage{Role: "assistant", ReasoningContent: "thinking and thinking"},
		FinishReason: "length",
	}}}
}

func toolReply(name string) *llm.ChatResponse {
	return &llm.ChatResponse{Choices: []llm.Choice{{
		Message: llm.ResponseMessage{Role: "assistant", ToolCalls: []llm.ToolCall{{
			ID: "1", Type: "function", Function: llm.FunctionCall{Name: name, Arguments: "{}"},
		}}},
		FinishReason: "tool_calls",
	}}}
}

func limitRunner(t *testing.T, client llm.LLMClient, contextTokens int, called *[]string) *Runner {
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.FunctionDef{Name: "code_comment"}},
		{Type: "function", Function: llm.FunctionDef{Name: "task_done"}},
	}
	return NewRunner(Deps{
		LLMClient: client,
		Session:   session.New(t.TempDir(), "main", "fake", session.SessionOptions{}),
	}, Task{
		ToolDefs:            defs,
		MaxRounds:           10,
		MaxContextTokens:    contextTokens,
		MaxCompletionTokens: 1000,
		Grace:               GracePolicy{Tools: defs},
		ExecuteTool: func(_ context.Context, _ string, call llm.ToolCall, _ *session.TaskRecord, _ string) ToolOutcome {
			*called = append(*called, call.Function.Name)
			if call.Function.Name == "task_done" {
				return ToolOutcome{Action: Complete}
			}
			return ToolOutcome{Content: "ok"}
		},
	})
}

func TestRun_CutOffReplyAsksForShorterOneAndRaisesLimit(t *testing.T) {
	var called []string
	client := &limitClient{replies: []*llm.ChatResponse{cutOffReply(), toolReply("task_done")}}
	result, err := limitRunner(t, client, 100_000, &called).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil || !result.Completed {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	second := client.requests[1]
	if second.MaxTokens != 2000 {
		t.Errorf("second request MaxTokens = %d, want 2000", second.MaxTokens)
	}
	if last := second.Messages[len(second.Messages)-1].ExtractText(); !strings.Contains(last, "cut off") {
		t.Errorf("retry message = %q, want it to name the cut-off", last)
	}
}

func TestRun_CutOffReplyKeepsLimitWithoutRoom(t *testing.T) {
	var called []string
	client := &limitClient{replies: []*llm.ChatResponse{cutOffReply(), toolReply("task_done")}}
	if _, err := limitRunner(t, client, 1500, &called).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go"); err != nil {
		t.Fatal(err)
	}
	if got := client.requests[1].MaxTokens; got != 1000 {
		t.Errorf("second request MaxTokens = %d, want the limit unchanged at 1000", got)
	}
}

func TestRun_RepeatedCutOffEndsWithSubmissionRound(t *testing.T) {
	var called []string
	client := &limitClient{replies: []*llm.ChatResponse{cutOffReply(), cutOffReply(), cutOffReply(), toolReply("code_comment")}}
	result, err := limitRunner(t, client, 100_000, &called).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	if result.Completed || result.StopReason != StopOutputLimit {
		t.Errorf("result = %+v, want incomplete with output_limit", result)
	}
	if len(called) != 1 || called[0] != "code_comment" {
		t.Errorf("tools called = %v, want the finding submitted in the last round", called)
	}
}

func TestRun_CutOffFileIsNotCompleteOnBareTaskDone(t *testing.T) {
	var called []string
	client := &limitClient{replies: []*llm.ChatResponse{cutOffReply(), cutOffReply(), cutOffReply(), toolReply("task_done")}}
	result, err := limitRunner(t, client, 100_000, &called).Run(t.Context(), []llm.Message{llm.NewTextMessage("user", "review")}, "a.go")
	if err != nil {
		t.Fatal(err)
	}
	if result.Completed {
		t.Error("a file whose replies were all cut off must not count as reviewed")
	}
}
