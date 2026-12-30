// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package tool

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alibaba/open-code-review/internal/config/rules"
)

func TestHiddenFilesAreOutOfReachOfTheTools(t *testing.T) {
	dir := setupTestRepo(t)
	for _, name := range []string{"docs/api.json", "docs/deep/notes.md", "app/config.yaml", "app/main.go"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, dir, name, "swagger in "+name+"\n")
	}
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "files"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	filter := &rules.FileFilter{Hide: []string{"DOCS/**", "**/*.{yaml,yml}"}}
	for name, reader := range map[string]*FileReader{
		"workspace": {RepoDir: dir, Mode: ModeWorkspace, Filter: filter},
		"commit":    {RepoDir: dir, Mode: ModeCommit, Ref: "HEAD", Filter: filter},
	} {
		t.Run(name, func(t *testing.T) {
			run := func(p Provider, args map[string]any) string {
				t.Helper()
				got, err := p.Execute(t.Context(), args)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			for _, patterns := range [][]any{nil, {"docs/", "app/"}} {
				got := run(NewCodeSearch(reader), map[string]any{"search_text": "swagger", "file_patterns": patterns})
				if !strings.Contains(got, "File: app/main.go") || strings.Contains(got, "docs/") || strings.Contains(got, "config.yaml") {
					t.Errorf("search in %v = %q, want app/main.go only", patterns, got)
				}
			}
			if got := run(NewCodeSearch(reader), map[string]any{"search_text": "swagger", "file_patterns": []any{"docs/api.json"}}); !strings.HasPrefix(got, "No matches found") || !strings.Contains(got, "rule file hides") {
				t.Errorf("search in a hidden file = %q, want no matches and the reason", got)
			}
			for _, path := range []string{"docs/api.json", `docs\api.json`, "./app/../docs/deep/notes.md", "app/config.yaml"} {
				if got := run(NewFileRead(reader), map[string]any{"file_path": path}); strings.Contains(got, "swagger") || !strings.Contains(got, "rule file hides") {
					t.Errorf("file_read %s = %q", path, got)
				}
			}
			if got := run(NewFileRead(reader), map[string]any{"file_path": "app/main.go"}); !strings.Contains(got, "swagger in app/main.go") {
				t.Errorf("file_read app/main.go = %q", got)
			}
			if got := run(NewFileFind(reader), map[string]any{"query_name": "docs"}); strings.Contains(got, "docs/") {
				t.Errorf("file_find docs = %q", got)
			}
			if got := run(NewFileFind(reader), map[string]any{"query_name": "main.go"}); got != "app/main.go" {
				t.Errorf("file_find main.go = %q", got)
			}
			diffs := NewFileReadDiff(NewDiffMap(map[string]string{"docs/api.json": "+swagger", "app/main.go": "+x"}))
			diffs.Filter = filter
			if got := run(diffs, map[string]any{"path_array": []any{"docs/api.json", "app/main.go", "other.go"}}); strings.Contains(got, "swagger") || !strings.Contains(got, "rule file hides") || !strings.Contains(got, "+x") || !strings.Contains(got, "Diffs exist for: app/main.go\n") {
				t.Errorf("file_read_diff = %q", got)
			}
		})
	}
}
