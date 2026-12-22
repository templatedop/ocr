package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// Shared plumbing for the read-only reference-data wrappers
// (bemasterdata offices, bebankreconciliation CDDO bank master).
//
// These wrappers are pass-throughs: the portal frontend already parses the
// upstream `data` payload, so we forward it untouched (json.RawMessage) rather
// than re-modelling every field and silently dropping the ones we did not
// know about. What we DO own is the error contract — see UpstreamError.
// ─────────────────────────────────────────────────────────────────────────────

// maxUpstreamBodyBytes caps how much of an upstream response is read. A
// pincode can map to a few dozen offices; 2 MiB is far above any legitimate
// payload and stops a misbehaving gateway from streaming unbounded bytes
// through this service.
const maxUpstreamBodyBytes = 2 << 20

// UpstreamEnvelope is the standard {status_code, success, message, data}
// envelope returned by the IT 2.0 services. Data is kept raw.
type UpstreamEnvelope struct {
	StatusCode int
	Success    bool
	Message    string
	Data       json.RawMessage
}

// UpstreamError describes why an upstream call produced no usable payload.
// Handlers map it onto an HTTP status; Err carries the full cause (URL, raw
// body excerpt) and is for logs only — never copy it into a response.
type UpstreamError struct {
	Service string // e.g. "bemasterdata"
	Op      string // e.g. "offices/pincode-ho"

	// HTTPStatus is the upstream status that explains the failure: the HTTP
	// status for a 4xx/5xx reply, or the envelope status_code when an HTTP 200
	// carried success=false. 0 when no meaningful status exists.
	HTTPStatus int

	// Message is the upstream envelope's own message, when one was returned.
	// It is the only upstream text considered safe to show a caller.
	Message string

	// Unavailable is true for transport failures (timeout, DNS, refused or
	// reset connection, cancelled context): the upstream was never heard from,
	// so the caller's input may be perfectly valid.
	Unavailable bool

	Err error
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("%s %s: status=%d unavailable=%t message=%q: %v",
		e.Service, e.Op, e.HTTPStatus, e.Unavailable, e.Message, e.Err)
}

func (e *UpstreamError) Unwrap() error { return e.Err }

// forwardedAuthKey carries the caller's Authorization header value.
type forwardedAuthKey struct{}

// WithForwardedAuthorization returns ctx carrying the caller's Authorization
// header, which getUpstreamJSON then sends upstream. Some upstreams sit behind
// the IT 2.0 gateway and refuse anonymous calls (bebankreconciliation answers
// "You are not authorized to access this resource"); the portal used to call
// them directly with the customer's own token, so the wrappers forward that
// same token rather than inventing a service identity. An empty value leaves
// ctx unchanged.
func WithForwardedAuthorization(ctx context.Context, authorization string) context.Context {
	authorization = strings.TrimSpace(authorization)
	if authorization == "" {
		return ctx
	}
	return context.WithValue(ctx, forwardedAuthKey{}, authorization)
}

// newPooledHTTPClient returns a client whose transport keeps idle connections
// to the upstream host, so repeated lookups reuse TCP/TLS sessions.
func newPooledHTTPClient(timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 10
	return &http.Client{Timeout: timeout, Transport: transport}
}

// getUpstreamJSON performs GET rawURL and returns the decoded envelope, or an
// *UpstreamError.
func getUpstreamJSON(ctx context.Context, httpClient *http.Client, service, op, rawURL string) (*UpstreamEnvelope, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, &UpstreamError{Service: service, Op: op, Err: fmt.Errorf("build request for %s: %w", rawURL, err)}
	}
	req.Header.Set("Accept", "application/json")
	if auth, ok := ctx.Value(forwardedAuthKey{}).(string); ok && auth != "" {
		req.Header.Set("Authorization", auth)
	}
	return doUpstream(httpClient, service, op, req)
}

// doUpstream sends req and classifies the outcome: the decoded envelope on
// success, otherwise an *UpstreamError.
func doUpstream(httpClient *http.Client, service, op string, req *http.Request) (*UpstreamEnvelope, error) {
	target := req.Method + " " + req.URL.String()
	fail := func(status int, msg string, unavailable bool, err error) (*UpstreamEnvelope, error) {
		return nil, &UpstreamError{
			Service: service, Op: op, HTTPStatus: status,
			Message: msg, Unavailable: unavailable, Err: err,
		}
	}

	forwardUserID(req.Context(), req)
	resp, err := httpClient.Do(req)
	if err != nil {
		// http.Client.Do wraps every transport failure (timeout, DNS, refused,
		// cancelled) in *url.Error — none of them is a reply we could use.
		return fail(0, "", true, fmt.Errorf("%s: %w", target, err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBodyBytes+1))
	if err != nil {
		return fail(0, "", true, fmt.Errorf("read response of %s: %w", target, err))
	}
	if len(body) > maxUpstreamBodyBytes {
		return fail(0, "", false, fmt.Errorf("response of %s exceeds %d bytes", target, maxUpstreamBodyBytes))
	}

	env, decodeErr := decodeUpstreamEnvelope(body)

	if resp.StatusCode >= http.StatusBadRequest {
		msg := ""
		if decodeErr == nil {
			msg = env.Message
		}
		return fail(resp.StatusCode, msg, false,
			fmt.Errorf("%s returned HTTP %d: %s", target, resp.StatusCode, excerpt(body)))
	}
	if decodeErr != nil {
		return fail(0, "", false, fmt.Errorf("decode response of %s: %w (body: %s)", target, decodeErr, excerpt(body)))
	}
	if !env.Success {
		status := 0
		if env.StatusCode >= http.StatusBadRequest {
			status = env.StatusCode
		}
		return fail(status, env.Message, false,
			fmt.Errorf("%s returned success=false (status_code=%d): %s", target, env.StatusCode, excerpt(body)))
	}
	return env, nil
}

// decodeUpstreamEnvelope reads the standard envelope leniently:
//   - a JSON object with a "data" key is treated as the envelope;
//   - a JSON object without "data", or a bare JSON array, is the payload itself
//     (the frontend's IFSC parser already accepts `body.data || body`);
//   - a missing "success" key defaults to true unless status_code says 4xx/5xx.
func decodeUpstreamEnvelope(body []byte) (*UpstreamEnvelope, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, errors.New("empty response body")
	}
	if trimmed[0] == '[' {
		if !json.Valid(trimmed) {
			return nil, errors.New("invalid JSON array")
		}
		return &UpstreamEnvelope{Success: true, Data: json.RawMessage(trimmed)}, nil
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, fmt.Errorf("response is not a JSON object: %w", err)
	}

	env := &UpstreamEnvelope{Success: true}
	if raw, ok := fields["status_code"]; ok {
		env.StatusCode = flexibleInt(raw)
	}
	if raw, ok := fields["message"]; ok {
		_ = json.Unmarshal(raw, &env.Message)
	}

	successRaw, hasSuccess := fields["success"]
	switch {
	case hasSuccess:
		var b bool
		if err := json.Unmarshal(successRaw, &b); err == nil {
			env.Success = b
		}
	case env.StatusCode >= http.StatusBadRequest:
		env.Success = false
	}

	if raw, ok := fields["data"]; ok {
		env.Data = raw
	} else {
		env.Data = json.RawMessage(trimmed)
	}
	return env, nil
}

// flexibleInt reads a JSON number or numeric string; anything else is 0.
func flexibleInt(raw json.RawMessage) int {
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			return v
		}
	}
	return 0
}

// excerpt bounds the upstream body quoted in log-only error text.
func excerpt(body []byte) string {
	const max = 512
	s := strings.TrimSpace(string(body))
	if len(s) > max {
		return s[:max] + "…(truncated)"
	}
	return s
}
