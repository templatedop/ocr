// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package tool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodeSearch_RegexMissFallsBackToLiteralText(t *testing.T) {
	dir := setupTestRepo(t)
	writeTestFile(t, dir, "h.go", "package h\n\nfunc (h *Handler) Pay(ctx context.Context) error { return nil }\n")
	provider := NewCodeSearch(&FileReader{RepoDir: dir, Mode: ModeWorkspace})
	for _, query := range []string{`func (h \*Handler) Pay`, `func (h \*Handler) Pay\(ctx`} {
		got, err := provider.Execute(t.Context(), map[string]any{"search_text": query, "use_perl_regexp": true})
		if err != nil || !strings.Contains(got, "File: h.go") || !strings.Contains(got, "literal text") {
			t.Errorf("%s: got %q, %v; want the literal match and a note", query, got, err)
		}
	}
}

func TestCodeSearch_MissSaysExternalCodeIsNotHere(t *testing.T) {
	provider := NewCodeSearch(&FileReader{RepoDir: setupTestRepo(t), Mode: ModeWorkspace})
	for _, regex := range []bool{true, false} {
		got, err := provider.Execute(t.Context(), map[string]any{"search_text": "func InsertReturning", "use_perl_regexp": regex})
		if err != nil || !strings.HasPrefix(got, "No matches found\n") || !strings.Contains(got, "external module") {
			t.Errorf("regex=%v: got %q, %v", regex, got, err)
		}
	}
}

func TestCodeSearch_BareParenthesesAreTakenLiterally(t *testing.T) {
	dir := setupTestRepo(t)
	writeTestFile(t, dir, "h.go", "package h\n\nfunc (h *Handler) Pay(ctx context.Context) error { return nil }\n")
	provider := NewCodeSearch(&FileReader{RepoDir: dir, Mode: ModeWorkspace})
	for _, query := range []string{
		`func (h \*Handler) Pay(ctx`,
		`Handler) Pay`,
		`func (h \*Handler) Refund|Pay(ctx`,
		`func (h \*Handler) Refund|func (h \*Handler) Pay`,
	} {
		got, err := provider.Execute(t.Context(), map[string]any{"search_text": query, "use_perl_regexp": true})
		if err != nil || !strings.HasPrefix(got, "Note: ") || !strings.Contains(got, "File: h.go") {
			t.Errorf("%s: got %q, %v; want the match and a note", query, got, err)
		}
	}
	if got, err := provider.Execute(t.Context(), map[string]any{"search_text": `func (h \*Handler) Refund(ctx`, "use_perl_regexp": true}); err != nil || !strings.HasPrefix(got, "No matches found") {
		t.Errorf("got %q, %v; want no matches", got, err)
	}
	if got, err := provider.Execute(t.Context(), map[string]any{"search_text": `Pay[`, "use_perl_regexp": true}); err == nil {
		t.Errorf("got %q, want the regex error", got)
	}
}

func TestCodeSearch_MissingFolderIsNoMatch(t *testing.T) {
	dir := setupTestRepo(t)
	if err := os.Mkdir(filepath.Join(dir, "workflow"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dir, "workflow/a.go", "package workflow\n")
	provider := NewCodeSearch(&FileReader{RepoDir: dir, Mode: ModeWorkspace})
	got, err := provider.Execute(t.Context(), map[string]any{"search_text": "TaskQueue", "file_patterns": []any{"workflow/missing/"}})
	if err != nil || !strings.HasPrefix(got, "No matches found") || !strings.Contains(got, "could not open directory 'workflow/missing/'") {
		t.Errorf("got %q, %v; want no matches and the missing folder", got, err)
	}
}
