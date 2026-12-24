// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package tool

import (
	"testing"

	"github.com/alibaba/open-code-review/internal/model"
)

func TestCommentCollector_ReplaceForPathsLeavesOthersAndLaterComments(t *testing.T) {
	c := NewCommentCollector()
	for _, cm := range []model.LlmComment{{Path: "a", Content: "1"}, {Path: "other", Content: "2"}, {Path: "b", Content: "3"}} {
		c.Add(cm)
	}
	paths := map[string]bool{"a": true, "b": true}
	snapshot := c.CommentsForPaths(paths)
	if len(snapshot) != 2 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	c.Add(model.LlmComment{Path: "a", Content: "late"})
	c.ReplaceForPaths(paths, len(snapshot), []model.LlmComment{{Path: "a", Content: "merged"}})

	var got string
	for _, cm := range c.Comments() {
		got += cm.Path + ":" + cm.Content + " "
	}
	if want := "a:merged other:2 a:late "; got != want {
		t.Errorf("comments = %q, want %q", got, want)
	}
}

func TestCommentCollector_ReplaceForPathsAppendsWhenNoneMatch(t *testing.T) {
	c := NewCommentCollector()
	c.Add(model.LlmComment{Path: "other", Content: "1"})
	c.ReplaceForPaths(map[string]bool{"a": true}, 0, []model.LlmComment{{Path: "a", Content: "2"}})
	if got := c.Comments(); len(got) != 2 || got[1].Content != "2" {
		t.Errorf("comments = %+v", got)
	}
}
