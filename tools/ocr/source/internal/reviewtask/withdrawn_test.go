// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package reviewtask

import (
	"testing"

	"github.com/alibaba/open-code-review/internal/model"
)

func TestWithdrawnComments(t *testing.T) {
	comments := []model.LlmComment{
		{Content: "The loop never ends.\n\n*Self-check: this finding does not pass check 3 (reachable). Dropping it.*"},
		{Content: "The retry drops it: the message is lost when the queue is full."},
		{Content: "Dropping the index makes the query slow."},
		{Content: "On a closer look the limit is always positive.\n\nWithdrawing this finding."},
		{Content: "The error is lost. The input does not pass check 3 of the validator, and the caller sees success."},
		{Content: "**The error is logged only.**\n\nActually, this is handled correctly - it returns early. No issue here."},
		{Content: "**The branch is dead.** Let me correct that: the reject case is right. No bug. Disregard.**"},
		{Content: "The caller gets a nil error and the log says: No issue here. The write is lost."},
		{Content: "The operator is told that there is no issue here."},
	}
	got := WithdrawnComments(comments)
	if len(got) != 4 {
		t.Fatalf("withdrawn = %v, want 0, 3, 5 and 6", got)
	}
	for _, i := range []int{0, 3, 5, 6} {
		if _, ok := got[i]; !ok {
			t.Errorf("comment %d takes itself back and must be dropped", i)
		}
	}
}
