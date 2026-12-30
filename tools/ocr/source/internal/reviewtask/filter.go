// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package reviewtask

import (
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/alibaba/open-code-review/internal/llm"
	"github.com/alibaba/open-code-review/internal/llmloop"
	"github.com/alibaba/open-code-review/internal/model"
	"github.com/alibaba/open-code-review/internal/stdout"
)

// FilterTools defines the two mutually exclusive tools for the review filter.
// The model MUST call exactly one: either report incorrect comments, or approve all.
// subject names the evidence the model is shown, such as "diff" or "file".
func FilterTools(subject string) []llm.ToolDef {
	return []llm.ToolDef{
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name: "report_incorrect_comments",
				Description: "Report review comments that this " + subject + " proves to be factually wrong: either the code they target is absent from the " + subject + ", " +
					"or one " + subject + " line literally contradicts their central claim. For every id listed you must be able to name that line. " +
					"Do not use this for comments you merely find unconvincing, unverifiable, or low-value, nor for comments about memory safety, " +
					"concurrency, linkage consistency, unused parameters, or behavioral changes.",
				// Field order matters and is load-bearing. Go serializes these
				// properties alphabetically, so "analysis" is emitted before
				// "comment_ids" and the model reasons before it commits. With the
				// order reversed it picks ids first and cannot retract them: replaying
				// recorded sessions showed it writing "this is a protected subject, I
				// should not remove it" in the later field while the id stayed in the
				// earlier one. Do not rename these fields into a different relative
				// order.
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"analysis": map[string]any{
							"type": "array",
							"description": "Work through every candidate comment BEFORE deciding. One entry per candidate: its id, " +
								"whether its subject hits the protected-subject veto (Step 1) or the value veto (Step 2), " +
								"the exact " + subject + " line that refutes it if any, and your final call. " +
								"Only ids you conclude here as removable may appear in comment_ids.",
							"items": map[string]any{"type": "string"},
						},
						"comment_ids": map[string]any{
							"type":        "array",
							"description": "IDs concluded removable in analysis, e.g. [\"c-0\", \"c-2\"]. Must not be empty.",
							"items":       map[string]any{"type": "string"},
						},
					},
					"required": []any{"analysis", "comment_ids"},
				},
			},
		},
		{
			Type: "function",
			Function: llm.FunctionDef{
				Name: "approve_all_comments",
				Description: "Keep every review comment. Call this whenever no comment clears the removal bar — including when comments look doubtful, " +
					"cannot be verified from the " + subject + " alone, or seem minor. This is the expected outcome for most files.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
	}
}

// withdrawal matches a sentence in which the model takes its own finding back,
// or a closing sentence that says there is nothing to report.
var withdrawal = regexp.MustCompile(`(?i)\b(this finding does not pass|dropping (it|this finding)\.|(withdrawing|retracting) this finding|let me withdraw this)` +
	`|(^|[.!?*]\s+)(this is not a finding\b|actually, this is not a real (problem|issue|bug)\b)` +
	`|(^|[.!?*]\s+)(no (issue|bug|defect)( here)?|disregard( this( finding)?)?)[.!]?[\s*]*$`)

// WithdrawnComments returns the indices of comments whose own text says that
// the finding does not hold.
func WithdrawnComments(comments []model.LlmComment) map[int]struct{} {
	withdrawn := map[int]struct{}{}
	for i, cm := range comments {
		if withdrawal.MatchString(cm.Content) {
			withdrawn[i] = struct{}{}
		}
	}
	return withdrawn
}

// FilterCommentsJSON serializes comments with path info for group-level filtering.
func FilterCommentsJSON(comments []model.LlmComment) string {
	type filterComment struct {
		ID           string `json:"id"`
		Path         string `json:"path"`
		Content      string `json:"content"`
		ExistingCode string `json:"existing_code,omitempty"`
	}
	items := make([]filterComment, len(comments))
	for i, cm := range comments {
		items[i] = filterComment{
			ID:           fmt.Sprintf("c-%d", i),
			Path:         cm.Path,
			Content:      cm.Content,
			ExistingCode: cm.ExistingCode,
		}
	}
	data, _ := json.Marshal(items)
	return string(data)
}

// ParseFilterToolCalls extracts comment indices from the filter tool call response.
// Returns nil if no matching tool call is found, allowing fallback to text-based parsing.
// Returns an empty map (non-nil) for approve_all_comments or an empty comment_ids list.
func ParseFilterToolCalls(calls []llm.ToolCall, total int) map[int]struct{} {
	var indices map[int]struct{}
	for _, call := range calls {
		switch call.Function.Name {
		case "approve_all_comments":
			if indices == nil {
				indices = make(map[int]struct{})
			}
		case "report_incorrect_comments":
			var args struct {
				CommentIDs []string `json:"comment_ids"`
			}
			if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
				fmt.Fprintf(stdout.Writer(), "[ocr] Review filter: failed to parse tool call arguments: %v\n", err)
				continue
			}
			if indices == nil {
				indices = make(map[int]struct{})
			}
			for _, id := range args.CommentIDs {
				var idx int
				if _, err := fmt.Sscanf(id, "c-%d", &idx); err == nil && idx >= 0 && idx < total {
					indices[idx] = struct{}{}
				}
			}
		}
	}
	return indices
}

// ParseFilterResponse extracts comment indices from the LLM filter response.
// Returns a set of 0-based indices. Invalid IDs or out-of-range indices are ignored.
func ParseFilterResponse(raw string, total int) map[int]struct{} {
	raw = llmloop.StripMarkdownFences(raw)
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		preview := raw
		if len(preview) > 200 {
			preview = preview[:200] + "..."
		}
		fmt.Fprintf(stdout.Writer(), "[ocr] Review filter: failed to parse LLM response: %v, raw: %s\n", err, preview)
		return nil
	}
	indices := make(map[int]struct{})
	for _, id := range ids {
		var idx int
		if _, err := fmt.Sscanf(id, "c-%d", &idx); err == nil && idx >= 0 && idx < total {
			indices[idx] = struct{}{}
		}
	}
	return indices
}
