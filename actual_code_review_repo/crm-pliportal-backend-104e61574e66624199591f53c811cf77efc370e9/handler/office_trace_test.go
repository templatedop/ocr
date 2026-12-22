package handler

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// doTraced performs one traced GET and drains the body so the connection can be
// kept alive for the next call.
func doTraced(t *testing.T, c *http.Client, url string) (*officeTrace, error) {
	t.Helper()
	ctx, tr := withOfficeTrace(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	return tr, err
}

// The signal we need from production: did the call go out on a kept-alive
// connection or a fresh one?
func TestOfficeTrace_ReportsConnectionReuse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	c := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(c.CloseIdleConnections)

	first, err := doTraced(t, c, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if s := first.summary(); !strings.Contains(s, "reused=false") {
		t.Errorf("first call should use a new connection: %s", s)
	}

	// The pool hands the connection back asynchronously, so allow a few tries.
	reused := false
	for i := 0; i < 5 && !reused; i++ {
		time.Sleep(20 * time.Millisecond)
		next, err := doTraced(t, c, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		reused = strings.Contains(next.summary(), "reused=true")
	}
	if !reused {
		t.Error("a later call should report reused=true")
	}
}

// A server that accepts the request but never answers must show up as
// "request written, no first byte" - the pattern seen in production.
func TestOfficeTrace_TimeoutShowsNoFirstByte(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	c := &http.Client{Timeout: 300 * time.Millisecond, Transport: &http.Transport{}}
	t.Cleanup(c.CloseIdleConnections)

	tr, err := doTraced(t, c, srv.URL)
	if err == nil {
		t.Fatal("expected a timeout")
	}
	s := tr.summary()
	if !strings.Contains(s, "first_byte=-") {
		t.Errorf("no response byte should be recorded: %s", s)
	}
	if strings.Contains(s, "write=-") {
		t.Errorf("the request should be recorded as written: %s", s)
	}
}
