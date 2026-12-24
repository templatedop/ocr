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
	}
	got := WithdrawnComments(comments)
	if len(got) != 2 {
		t.Fatalf("withdrawn = %v, want 0 and 3", got)
	}
	for _, i := range []int{0, 3} {
		if _, ok := got[i]; !ok {
			t.Errorf("comment %d takes itself back and must be dropped", i)
		}
	}
}
