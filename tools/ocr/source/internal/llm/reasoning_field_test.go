// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llm

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAIClient_ReadsBothReasoningFieldNames(t *testing.T) {
	for _, field := range []string{"reasoning_content", "reasoning"} {
		t.Run(field, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"id":"1","object":"chat.completion","model":"q","choices":[{"index":0,"finish_reason":"length",`+
					`"message":{"role":"assistant","content":null,%q:"long thinking"}}]}`, field)
			}))
			defer srv.Close()
			c := NewOpenAIClient(ClientConfig{URL: srv.URL, APIKey: "x"})
			resp, err := c.CompletionsWithCtx(t.Context(), ChatRequest{Model: "q", Messages: []Message{NewTextMessage("user", "a")}})
			if err != nil {
				t.Fatal(err)
			}
			if got := resp.ReasoningContent(); got != "long thinking" {
				t.Errorf("reasoning = %q", got)
			}
		})
	}
}
