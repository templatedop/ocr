// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

package llm

import (
	"strings"
	"testing"
	"time"
)

func TestCountTokens_RepeatedLongTextUsesCache(t *testing.T) {
	text := strings.Repeat("func review(ctx context.Context) error { return nil }\n", 20_000)
	start := time.Now()
	first := CountTokens(text)
	cold := time.Since(start)
	start = time.Now()
	second := CountTokens(text)
	warm := time.Since(start)
	if first != second || first == 0 {
		t.Fatalf("counts differ: %d and %d", first, second)
	}
	if warm > cold/2 {
		t.Errorf("second count took %v against %v for the first; want it cached", warm, cold)
	}
	if other := CountTokens(text + "x y z"); other == first {
		t.Error("a longer text must not reuse the count")
	}
}

func TestTokenCountCache_StaysBounded(t *testing.T) {
	var c tokenCountCache
	for i := range maxCachedTokenCount + 5 {
		c.put(tokenCountKey{sum: [32]byte{byte(i), byte(i >> 8)}}, i)
	}
	if len(c.counts) > maxCachedTokenCount {
		t.Errorf("cache holds %d entries, want at most %d", len(c.counts), maxCachedTokenCount)
	}
}
