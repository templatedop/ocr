// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package tool

import (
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
