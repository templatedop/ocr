package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"

	apiclient "customer-service/client"
)

// ─────────────────────────────────────────────────────────────────────────────
// bemasterdata office-details outbound client.
//
// The data-entry step for the manual NFS journeys resolves the Head Office (HO)
// for the servicing office chosen by the operator. Given the 8-digit office_id
// it calls the bemasterdata office-details API and returns data.ho_id, which is
// then persisted on the service request as ho_office_id.
//
//	GET {baseURL}{path}?office-id={office_id}
// ─────────────────────────────────────────────────────────────────────────────

const (
	defaultOfficeDetailsBaseURL = "https://dev.cept.gov.in/bemasterdata/v1"
	defaultOfficeDetailsPath    = "/offices2/get-office-details"
	defaultOfficeDetailsTimeout = 15 * time.Second

	// maxOfficeDetailsBodyBytes caps how much of an upstream response we read.
	// The body is echoed into error messages on failure, so an unbounded read
	// lets a gateway error page (or a hostile upstream) push arbitrary bytes
	// through this service's logs and error paths.
	maxOfficeDetailsBodyBytes = 64 << 10 // 64 KiB
)

// officeDetailsEnvelope mirrors the subset of the office-details response the
// data-entry flow consumes. Only ho_id (the Head Office id) is required.
type officeDetailsEnvelope struct {
	StatusCode int    `json:"status_code"`
	Success    bool   `json:"success"`
	Message    string `json:"message"`
	Data       struct {
		OfficeID          int64  `json:"office_id"`
		OfficeName        string `json:"office_name"`
		ReportingOfficeID int64  `json:"reporting_office_id"`
		HOID              int64  `json:"ho_id"`
		HOName            string `json:"ho_name"`
	} `json:"data"`
}

// officeDetailsClients memoises one *http.Client per distinct timeout.
//
// A fresh http.Client per call means a fresh Transport, which means an empty
// connection pool and a full TCP + TLS handshake on every office lookup, plus
// idle connections nothing ever reuses. One client per timeout keeps
// keep-alives working across requests.
var (
	officeDetailsClientsMu sync.Mutex
	officeDetailsClients   = make(map[time.Duration]*http.Client)
)

func officeDetailsHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = defaultOfficeDetailsTimeout
	}

	officeDetailsClientsMu.Lock()
	defer officeDetailsClientsMu.Unlock()

	if c, ok := officeDetailsClients[timeout]; ok {
		return c
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 10

	c := &http.Client{Timeout: timeout, Transport: transport}
	officeDetailsClients[timeout] = c
	return c
}

// officeLookupAppError maps a fetchHOOfficeID failure onto the right HTTP
// status.
//
// A timeout, DNS failure or refused connection means bemasterdata could not be
// reached at all — the office_id the caller supplied may be perfectly valid, so
// answering 422 ("invalid servicing office") sends the operator off to re-check
// data that was never the problem. Those become 503. Only a response we
// actually received and could not use stays a 422.
//
// The underlying error is deliberately NOT copied into the response message: it
// carries internal hostnames, request paths and raw upstream response bodies.
// Every call site already logs it in full.
func officeLookupAppError(err error) *apierrors.AppError {
	if isUpstreamUnavailable(err) {
		return &apierrors.AppError{
			Code:    503,
			Message: "master data service is unavailable; the head office could not be resolved — please retry",
		}
	}
	return &apierrors.AppError{
		Code:    422,
		Message: "invalid servicing office: failed to resolve head office",
	}
}

// isUpstreamUnavailable reports whether err is a transport-level failure
// (timeout, cancellation, DNS, refused connection) rather than a usable
// response from bemasterdata.
func isUpstreamUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	// http.Client.Do wraps every transport-level failure in *url.Error; the
	// errors this file builds itself use fmt.Errorf and never match.
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

func officeDetailsHTTPClientFromConfig(cfg *config.Config) *http.Client {
	timeout := defaultOfficeDetailsTimeout
	if cfg != nil {
		if d := cfg.GetDuration("bemasterdata.timeout"); d > 0 {
			timeout = d
		}
	}
	return officeDetailsHTTPClient(timeout)
}

func resolveOfficeDetailsBaseURL(cfg *config.Config, overrideBase string) string {
	base := strings.TrimSpace(overrideBase)
	if base != "" {
		return strings.TrimRight(base, "/")
	}
	if cfg != nil {
		if configured := strings.TrimSpace(cfg.GetString("bemasterdata.baseurl")); configured != "" {
			return strings.TrimRight(configured, "/")
		}
	}
	return strings.TrimRight(defaultOfficeDetailsBaseURL, "/")
}

func resolveOfficeDetailsPath(cfg *config.Config) string {
	if cfg != nil {
		if p := strings.TrimSpace(cfg.GetString("bemasterdata.officedetailspath")); p != "" {
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			return p
		}
		if p := strings.TrimSpace(cfg.GetString("bemasterdata.path")); p != "" {
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			return p
		}
	}
	return defaultOfficeDetailsPath
}

// forwardCallerIdentity copies the caller's identity onto an outgoing
// bemasterdata request: the Authorization header and x-user-id (API Security
// SOP 3.6).
//
// bemasterdata sits behind the IT 2.0 gateway. These lookups used to send only
// Accept; in production they ran into the client timeout ("Client.Timeout
// exceeded while awaiting headers") while the same URL answered when called
// directly with a token. The sibling wrappers in client/ (pincode-ho,
// bebankreconciliation, ...) already forward the caller's identity, so this
// brings the lookups in line (see apiclient.WithForwardedAuthorization).
//
// Best-effort: with no inbound headers on ctx (Temporal activities, background
// jobs) the call goes out anonymously, exactly as before. Internal IT 2.0
// services only - never forward the caller's token to a third party.
func forwardCallerIdentity(ctx context.Context, req *http.Request) {
	apiclient.ForwardUserID(ctx, req)
	if auth := callerAuthorization(ctx); auth != "" {
		req.Header.Set("Authorization", auth)
	}
}

// callerAuthorization returns the inbound request's Authorization header as
// stored on ctx by n-api-server (see requestHeadersCtxKey), or "".
func callerAuthorization(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	switch h := ctx.Value(requestHeadersCtxKey).(type) {
	case http.Header:
		return strings.TrimSpace(h.Get("Authorization"))
	case *http.Header:
		if h != nil {
			return strings.TrimSpace(h.Get("Authorization"))
		}
	}
	return ""
}

// fetchHOOfficeID calls GET {baseURL}{path}?office-id={officeID} using configuration
// from cfg and returns data.ho_id. If ho_id is missing (e.g., for certain special offices),
// it falls back to data.reporting_office_id or data.office_id.
// A non-2xx response, an unsuccessful envelope, or a zero office ID is surfaced
// as an error so the caller can fail the data-entry step rather than persist an
// invalid HO reference.
func fetchHOOfficeID(ctx context.Context, cfg *config.Config, officeID int64) (int64, error) {
	client := officeDetailsHTTPClientFromConfig(cfg)
	baseURL := resolveOfficeDetailsBaseURL(cfg, "")
	path := resolveOfficeDetailsPath(cfg)
	return fetchHOOfficeIDWithClient(ctx, client, baseURL, path, officeID)
}

// fetchHOOfficeIDWithClient performs HO office lookup with an explicit HTTP client, baseURL, and path.
func fetchHOOfficeIDWithClient(ctx context.Context, client *http.Client, baseURL, path string, officeID int64) (int64, error) {
	if client == nil {
		client = officeDetailsHTTPClient(defaultOfficeDetailsTimeout)
	}
	if strings.TrimSpace(path) == "" {
		path = defaultOfficeDetailsPath
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	url := fmt.Sprintf("%s%s?office-id=%s",
		resolveOfficeDetailsBaseURL(nil, baseURL), path, strconv.FormatInt(officeID, 10))

	ctx, trace := withOfficeTrace(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, fmt.Errorf("fetchHOOfficeID: create request for %s: %w", url, err)
	}
	req.Header.Set("Accept", "application/json")
	forwardCallerIdentity(ctx, req)

	resp, err := client.Do(req)
	trace.finish(ctx, "fetchHOOfficeID", url, err)
	if err != nil {
		return 0, fmt.Errorf("fetchHOOfficeID: HTTP GET failed for %s: %w", url, err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxOfficeDetailsBodyBytes))
	if resp.StatusCode >= 400 {
		return 0, fmt.Errorf("fetchHOOfficeID: masterdata %s returned HTTP %d: %s", url, resp.StatusCode, string(bodyBytes))
	}

	var env officeDetailsEnvelope
	if err := json.Unmarshal(bodyBytes, &env); err != nil {
		return 0, fmt.Errorf("fetchHOOfficeID: decode response for %s: %w (raw response: %s)", url, err, string(bodyBytes))
	}
	if !env.Success {
		return 0, fmt.Errorf("fetchHOOfficeID: masterdata lookup for %s returned unsuccessful (message: %q, body: %s)", url, env.Message, string(bodyBytes))
	}
	if env.Data.HOID != 0 {
		return env.Data.HOID, nil
	}
	if env.Data.ReportingOfficeID != 0 {
		return env.Data.ReportingOfficeID, nil
	}
	if env.Data.OfficeID != 0 {
		return env.Data.OfficeID, nil
	}

	return 0, fmt.Errorf("fetchHOOfficeID: masterdata %s returned no ho_id, reporting_office_id, or valid office_id (raw response: %s)", url, string(bodyBytes))
}

// fetchOfficeName calls GET {baseURL}{path}?office-id={officeID} using configuration
// from cfg and returns data.office_name.
func fetchOfficeName(ctx context.Context, cfg *config.Config, officeID int64) (string, error) {
	client := officeDetailsHTTPClientFromConfig(cfg)
	baseURL := resolveOfficeDetailsBaseURL(cfg, "")
	path := resolveOfficeDetailsPath(cfg)
	return fetchOfficeNameWithClient(ctx, client, baseURL, path, officeID)
}

// fetchOfficeNameWithClient performs office name lookup with an explicit HTTP client, baseURL, and path.
func fetchOfficeNameWithClient(ctx context.Context, client *http.Client, baseURL, path string, officeID int64) (string, error) {
	if client == nil {
		client = officeDetailsHTTPClient(defaultOfficeDetailsTimeout)
	}
	if strings.TrimSpace(path) == "" {
		path = defaultOfficeDetailsPath
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	url := fmt.Sprintf("%s%s?office-id=%s",
		resolveOfficeDetailsBaseURL(nil, baseURL), path, strconv.FormatInt(officeID, 10))

	ctx, trace := withOfficeTrace(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("fetchOfficeName: create request for %s: %w", url, err)
	}
	req.Header.Set("Accept", "application/json")
	forwardCallerIdentity(ctx, req)

	resp, err := client.Do(req)
	trace.finish(ctx, "fetchOfficeName", url, err)
	if err != nil {
		return "", fmt.Errorf("fetchOfficeName: HTTP GET failed for %s: %w", url, err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxOfficeDetailsBodyBytes))
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("fetchOfficeName: masterdata %s returned HTTP %d: %s", url, resp.StatusCode, string(bodyBytes))
	}

	var env officeDetailsEnvelope
	if err := json.Unmarshal(bodyBytes, &env); err != nil {
		return "", fmt.Errorf("fetchOfficeName: decode response for %s: %w (raw response: %s)", url, err, string(bodyBytes))
	}
	if !env.Success {
		return "", fmt.Errorf("fetchOfficeName: masterdata lookup for %s returned unsuccessful (message: %q, body: %s)", url, env.Message, string(bodyBytes))
	}

	return env.Data.OfficeName, nil
}
