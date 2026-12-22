package handler

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http/httptrace"
	"sync"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
)

// ─────────────────────────────────────────────────────────────────────────────
// Per-call timing for the bemasterdata office lookups.
//
// In production these lookups have run into the client timeout ("Client.Timeout
// exceeded while awaiting headers") while the same URL answers at once when
// called directly. That error alone cannot say WHERE the time went, and the pod
// cannot always be reached to find out. So every lookup records its own phases
// and, when it fails or is slow, writes ONE log line with the breakdown:
//
//	reused=true  was_idle=true  idle=1m12s ... first_byte=-   -> sent on a kept-alive
//	                                                              connection that went
//	                                                              stale; nothing came back
//	reused=false dns=2ms connect=3ms tls=41ms write=0s first_byte=-
//	                                                           -> fresh connection, request
//	                                                              sent, the server/gateway
//	                                                              never answered
//	reused=false dns=-  connect=15s ...                        -> could not even connect
//
// Successful, fast lookups log nothing.
// ─────────────────────────────────────────────────────────────────────────────

// officeSlowThreshold is how long a lookup may take before it is logged even
// though it succeeded. 15s is the old production timeout, so every lookup the
// previous limit would have cut off still shows up in the logs.
var officeSlowThreshold = 15 * time.Second

// officeTrace collects the timestamps net/http/httptrace reports for one call.
// httptrace hooks may run on different goroutines, so access is mutex-guarded.
type officeTrace struct {
	mu    sync.Mutex
	start time.Time

	dnsStart, dnsDone   time.Time
	connStart, connDone time.Time
	tlsStart, tlsDone   time.Time
	gotConn             time.Time
	wroteRequest        time.Time
	firstByte           time.Time

	reused, wasIdle bool
	idleFor         time.Duration
	remote          string
}

// withOfficeTrace returns ctx carrying a trace recorder and the recorder itself.
func withOfficeTrace(ctx context.Context) (context.Context, *officeTrace) {
	o := &officeTrace{start: time.Now()}
	ct := &httptrace.ClientTrace{
		DNSStart:     func(httptrace.DNSStartInfo) { o.markFirst(&o.dnsStart) },
		DNSDone:      func(httptrace.DNSDoneInfo) { o.markLast(&o.dnsDone) },
		ConnectStart: func(_, _ string) { o.markFirst(&o.connStart) },
		ConnectDone:  func(_, _ string, _ error) { o.markLast(&o.connDone) },

		TLSHandshakeStart: func() { o.markFirst(&o.tlsStart) },
		TLSHandshakeDone:  func(tls.ConnectionState, error) { o.markLast(&o.tlsDone) },

		GotConn: func(info httptrace.GotConnInfo) {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.gotConn = time.Now()
			o.reused = info.Reused
			o.wasIdle = info.WasIdle
			o.idleFor = info.IdleTime
			if info.Conn != nil && info.Conn.RemoteAddr() != nil {
				o.remote = info.Conn.RemoteAddr().String()
			}
		},
		WroteRequest:         func(httptrace.WroteRequestInfo) { o.markLast(&o.wroteRequest) },
		GotFirstResponseByte: func() { o.markFirst(&o.firstByte) },
	}
	return httptrace.WithClientTrace(ctx, ct), o
}

// markFirst records the first time a phase started or an event happened.
func (o *officeTrace) markFirst(p *time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if p.IsZero() {
		*p = time.Now()
	}
}

// markLast records the latest time a phase finished (a dial may be retried
// against several addresses).
func (o *officeTrace) markLast(p *time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	*p = time.Now()
}

// span formats b-a, or "-" when either end never happened.
func span(a, b time.Time) string {
	if a.IsZero() || b.IsZero() {
		return "-"
	}
	return b.Sub(a).Round(time.Millisecond).String()
}

// summary renders the recorded phases as one key=value line. "-" means the
// phase never ran or never finished.
func (o *officeTrace) summary() string {
	o.mu.Lock()
	defer o.mu.Unlock()

	remote := o.remote
	if remote == "" {
		remote = "-"
	}
	return fmt.Sprintf(
		"reused=%t was_idle=%t idle=%s remote=%s dns=%s connect=%s tls=%s write=%s first_byte=%s total=%s",
		o.reused, o.wasIdle, o.idleFor.Round(time.Millisecond), remote,
		span(o.dnsStart, o.dnsDone),
		span(o.connStart, o.connDone),
		span(o.tlsStart, o.tlsDone),
		span(o.gotConn, o.wroteRequest),
		span(o.wroteRequest, o.firstByte),
		time.Since(o.start).Round(time.Millisecond),
	)
}

// finish logs the breakdown when the call failed or was slow. err is the result
// of client.Do; the caller still logs/returns the error itself.
func (o *officeTrace) finish(ctx context.Context, op, url string, err error) {
	if err == nil && time.Since(o.start) < officeSlowThreshold {
		return
	}
	state := "slow"
	if err != nil {
		state = "failed"
	}
	log.Warn(ctx, "%s: bemasterdata call %s url=%s %s", op, state, url, o.summary())
}
