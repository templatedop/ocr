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
		{Content: "**The wallet changes too early.** This is correct behavior.\n\nNo issue here after all. Let me withdraw this."},
		{Content: "Actually, this is NOT a real problem because:\n1. The update is idempotent\n\n**Revised Assessment:** This is not a finding. The state is read again."},
		{Content: "The handler assumes this is not a real problem and ignores the error."},
	}
	got := WithdrawnComments(comments)
	if len(got) != 6 {
		t.Fatalf("withdrawn = %v, want 0, 3, 5, 6, 9 and 10", got)
	}
	for _, i := range []int{0, 3, 5, 6, 9, 10} {
		if _, ok := got[i]; !ok {
			t.Errorf("comment %d takes itself back and must be dropped", i)
		}
	}
}
