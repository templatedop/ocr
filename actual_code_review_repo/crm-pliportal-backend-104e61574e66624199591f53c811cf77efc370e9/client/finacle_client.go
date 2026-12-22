// Package client — Finacle Core Banking (CBS) FIXML gateway client.
//
// Unlike the JSON reference-data wrappers in this package, Finacle (fihttp)
// is a single HTTP endpoint that accepts different FIXML service requests in
// the POST body, selected by Header/RequestHeader/MessageKey/ServiceRequestId
// (e.g. "AcctInq"). There is no REST routing on the wire: every Finacle
// service this client ever wraps POSTs FIXML to the same configured URL.
//
// AcctInq (account inquiry) is the first service wrapped. Add further
// FinacleClient methods the same way: build the FIXML request struct, call
// doFIXML, decode the typed response body.
//
// Wire format confirmed against this org's own existing direct caller
// (services/claims-submission/cbs-api.js, Next.js server action used by the
// claims bank-details flow): Content-Type "application/xml; charset=UTF-8",
// Accept "application/xml, text/xml, */*", RequestUUID "Req_<epoch millis>",
// MessageDateTime an ISO-8601 timestamp truncated to milliseconds with no
// offset (new Date().toISOString().slice(0, 23)) — same as
// fixmlMessageDateLayout below. A reply is a success when
// HostTransaction/Status is "SUCCESS" or "SUCCESSFUL" (that caller treats
// both as success); on failure it looks for ErrorCode/ErrorDesc anywhere in
// the body (first inside HostTransaction, then at the document root) — see
// finacleTagValue.
package client

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"
)

const (
	fixmlXMLNS             = "http://www.finacle.com/fixml"
	fixmlXMLNSXsi          = "http://www.w3.org/2001/XMLSchema-instance"
	fixmlAcctInqSchemaLoc  = "http://www.finacle.com/fixml AcctInq.xsd"
	fixmlMessageDateLayout = "2006-01-02T15:04:05.000" // e.g. 2026-07-19T12:12:52.090 (no offset)

	defaultFinacleTimeout        = 20 * time.Second
	defaultFinacleContentType    = "application/xml; charset=UTF-8"
	defaultFinacleAccept         = "application/xml, text/xml, */*"
	defaultFinacleServiceVersion = "10.2"
	defaultFinacleChannelID      = "COR"

	finacleServiceName = "finacle"

	// maxFinacleBodyBytes bounds how much of a fihttp reply is read. An AcctInq
	// reply is a few KB; this is far above any legitimate payload and stops a
	// misbehaving gateway from streaming unbounded bytes through this service.
	maxFinacleBodyBytes = 2 << 20
)

// FinacleConfig is the constructor input, mirroring the `finacle:` config
// block.
type FinacleConfig struct {
	PostURL        string // fihttp endpoint, e.g. https://host:port/finbranch/fihttp
	ChannelID      string // MessageKey/ChannelId, e.g. "COR". Defaults to "COR".
	ServiceVersion string // MessageKey/ServiceRequestVersion. Defaults to "10.2".
	BankID         string // RequestMessageInfo/BankId, e.g. "DOP". Optional — Finacle filled it in on the response without it being sent on the request in the sample seen.
	UserID         string // Security/Token/PasswordToken/UserId.
	Password       string // Security/Token/PasswordToken/Password. Dev/UAT inline value.
	PasswordPath   string // File holding the password, for non-dev environments (preferred over Password when set — same precedent as enach.keypath for the SBI merchant key).
	ContentType    string // POST Content-Type. Defaults to "application/xml; charset=UTF-8".
	Timeout        time.Duration
}

// FinacleClient calls the Finacle Core Banking fihttp gateway.
type FinacleClient struct {
	PostURL        string
	ChannelID      string
	ServiceVersion string
	BankID         string
	ContentType    string
	HTTPClient     *http.Client

	// userID and password are unexported so a %+v / log of the client cannot
	// reach them (same precedent as SBIEMandateClient.key). HasCredentials
	// reports whether a call can be attempted at all.
	userID   string
	password string
}

// NewFinacleClient constructs the client. Deliberately NON-FATAL when
// credentials are absent — matching NewSBIEMandateClient: dev/early-SIT must
// still boot with every other journey working, and AcctInq alone reports
// itself unavailable (503) until an operator supplies UserId/Password.
func NewFinacleClient(cfg FinacleConfig) (*FinacleClient, error) {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultFinacleTimeout
	}
	contentType := strings.TrimSpace(cfg.ContentType)
	if contentType == "" {
		contentType = defaultFinacleContentType
	}
	channelID := strings.TrimSpace(cfg.ChannelID)
	if channelID == "" {
		channelID = defaultFinacleChannelID
	}
	serviceVersion := strings.TrimSpace(cfg.ServiceVersion)
	if serviceVersion == "" {
		serviceVersion = defaultFinacleServiceVersion
	}

	c := &FinacleClient{
		PostURL:        strings.TrimSpace(cfg.PostURL),
		ChannelID:      channelID,
		ServiceVersion: serviceVersion,
		BankID:         strings.TrimSpace(cfg.BankID),
		ContentType:    contentType,
		HTTPClient:     newPooledHTTPClient(timeout),
		userID:         strings.TrimSpace(cfg.UserID),
	}

	password, err := finaclePassword(cfg.PasswordPath, cfg.Password)
	if err != nil {
		// Deliberately non-fatal — same precedent as NewSBIEMandateClient's
		// merchant key: dev/early-SIT must still boot with every other journey
		// working. Account inquiry alone reports itself unavailable (503)
		// until an operator supplies finacle.userid/finacle.password(path).
		log.Error(context.Background(),
			"NewFinacleClient: password unavailable (account inquiry will be rejected until this is fixed): %v", err)
		return c, nil
	}
	c.password = password
	return c, nil
}

// finaclePassword prefers a mounted secret file and falls back to an inline
// config value (dev/UAT only — same precedent as enachLoadMerchantKey).
func finaclePassword(path, inline string) (string, error) {
	if p := strings.TrimSpace(path); p != "" {
		raw, err := os.ReadFile(p) // #nosec G304 — path is operator-supplied config, not user input.
		if err != nil {
			return "", fmt.Errorf("read finacle password file %q: %w", p, err)
		}
		// Trim trailing newline: a secret file saved by an editor gains one.
		pw := strings.TrimRight(string(raw), "\r\n")
		if pw == "" {
			return "", fmt.Errorf("finacle password file %q is empty", p)
		}
		return pw, nil
	}
	if s := strings.TrimSpace(inline); s != "" {
		return s, nil
	}
	return "", fmt.Errorf("neither finacle.passwordpath nor finacle.password is configured")
}

// HasCredentials reports whether a UserId/Password pair was loaded. Handlers
// check this to fail fast with a configuration message instead of sending
// Finacle a request it will reject.
func (c *FinacleClient) HasCredentials() bool {
	return c != nil && c.userID != "" && c.password != ""
}

// ─── AcctInq ─────────────────────────────────────────────────────────────────

// AcctInq performs the Finacle FIXML AcctInq (account inquiry) service for
// acctID and returns the decoded AcctInqRs, or a *FinacleError.
func (c *FinacleClient) AcctInq(ctx context.Context, acctID string) (*FinacleAcctInqRs, error) {
	if !c.HasCredentials() {
		return nil, &FinacleError{Service: finacleServiceName, Op: "AcctInq", Message: "credentials not configured", Unavailable: true,
			Err: fmt.Errorf("finacle.userid/finacle.password(path) not set")}
	}
	if strings.TrimSpace(c.PostURL) == "" {
		return nil, &FinacleError{Service: finacleServiceName, Op: "AcctInq", Message: "endpoint not configured", Unavailable: true,
			Err: fmt.Errorf("finacle.posturl not set")}
	}

	reqBody := c.newAcctInqRequest(acctID)
	payload, err := xml.Marshal(reqBody)
	if err != nil {
		return nil, &FinacleError{Service: finacleServiceName, Op: "AcctInq", Err: fmt.Errorf("marshal request: %w", err)}
	}
	payload = append([]byte(xml.Header), payload...)

	var fixmlResp finacleAcctInqFIXMLResponse
	body, err := c.doFIXML(ctx, "AcctInq", payload, &fixmlResp)
	if err != nil {
		return nil, err
	}

	host := fixmlResp.Header.ResponseHeader.HostTransaction
	if !finacleStatusIsSuccess(host.Status) {
		msg, detail := finacleStatusMessage(body, host)
		return nil, &FinacleError{
			Service: finacleServiceName, Op: "AcctInq",
			Message: msg,
			Err:     fmt.Errorf("AcctInq: %s (host transaction status=%q id=%q)", detail, host.Status, host.Id),
		}
	}
	return &fixmlResp.Body.AcctInqResponse.AcctInqRs, nil
}

func (c *FinacleClient) newAcctInqRequest(acctID string) finacleAcctInqFIXMLRequest {
	now := time.Now()
	req := finacleAcctInqFIXMLRequest{
		XMLNS:          fixmlXMLNS,
		XMLNSXsi:       fixmlXMLNSXsi,
		SchemaLocation: fixmlAcctInqSchemaLoc,
	}
	mk := &req.Header.RequestHeader.MessageKey
	mk.RequestUUID = fmt.Sprintf("Req_%d", now.UnixMilli())
	mk.ServiceRequestID = "AcctInq"
	mk.ServiceRequestVersion = c.ServiceVersion
	mk.ChannelID = c.ChannelID

	info := &req.Header.RequestHeader.RequestMessageInfo
	info.BankID = c.BankID
	info.MessageDateTime = now.Format(fixmlMessageDateLayout)

	pt := &req.Header.RequestHeader.Security.Token.PasswordToken
	pt.UserID = c.userID
	pt.Password = c.password

	req.Body.AcctInqRequest.AcctInqRq.AcctID.AcctID = strings.TrimSpace(acctID)
	return req
}

// doFIXML POSTs payload to the configured Finacle endpoint, decodes the XML
// reply into out and returns the raw body too (callers use it for fallback
// error-detail extraction — see finacleStatusMessage).
func (c *FinacleClient) doFIXML(ctx context.Context, op string, payload []byte, out any) ([]byte, error) {
	fail := func(status int, msg string, unavailable bool, err error) ([]byte, error) {
		return nil, &FinacleError{Service: finacleServiceName, Op: op, HTTPStatus: status, Message: msg, Unavailable: unavailable, Err: err}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.PostURL, bytes.NewReader(payload))
	if err != nil {
		return fail(0, "", false, fmt.Errorf("build request: %w", err))
	}
	req.Header.Set("Content-Type", c.ContentType)
	req.Header.Set("Accept", defaultFinacleAccept)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		// http.Client.Do wraps every transport failure (timeout, DNS, refused,
		// cancelled) in *url.Error — none of them is a reply we could use.
		return fail(0, "", true, fmt.Errorf("%s %s: %w", req.Method, c.PostURL, err))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFinacleBodyBytes+1))
	if err != nil {
		return fail(0, "", true, fmt.Errorf("read response: %w", err))
	}
	if len(body) > maxFinacleBodyBytes {
		return fail(0, "", false, fmt.Errorf("response exceeds %d bytes", maxFinacleBodyBytes))
	}
	if resp.StatusCode >= http.StatusBadRequest {
		return fail(resp.StatusCode, "", false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, excerpt(body)))
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return fail(0, "", true, fmt.Errorf("empty response body"))
	}
	if err := xml.Unmarshal(body, out); err != nil {
		return fail(0, "", false, fmt.Errorf("decode FIXML response: %w (body: %s)", err, excerpt(body)))
	}
	return body, nil
}

// finacleStatusIsSuccess reports whether a HostTransaction/Status value
// counts as success. This org's own existing direct Finacle caller
// (cbs-api.js) accepts both "SUCCESS" and "SUCCESSFUL"; match it so this
// wrapper and that caller never disagree about the same reply.
func finacleStatusIsSuccess(status string) bool {
	s := strings.ToUpper(strings.TrimSpace(status))
	return s == "SUCCESS" || s == "SUCCESSFUL"
}

// finacleTagRe finds <tag>...</tag> or <ns:tag ...>...</ns:tag> anywhere in
// an XML byte slice, mirroring cbs-api.js's getTagValue (a plain string
// search, not a scoped XML lookup — kept identical on purpose: this wrapper
// and that caller must read the exact same failure text out of the same
// reply). cache keyed by tag name since AcctInq only ever looks up a
// handful of names.
var finacleTagRe = map[string]*regexp.Regexp{}

func finacleTagValue(xmlBody []byte, tag string) string {
	re, ok := finacleTagRe[tag]
	if !ok {
		re = regexp.MustCompile(`(?is)<(?:\w+:)?` + regexp.QuoteMeta(tag) + `\b[^>]*>(.*?)</(?:\w+:)?` + regexp.QuoteMeta(tag) + `>`)
		finacleTagRe[tag] = re
	}
	m := re.FindSubmatch(xmlBody)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(string(m[1]))
}

// finacleStatusMessage turns a non-SUCCESS/SUCCESSFUL reply into the text
// shown to the caller and a longer detail for the log-only error. It looks
// for ErrorCode/ErrorDesc the same way cbs-api.js does: first inside
// HostTransaction, then anywhere in the body (Error as a last resort for
// the description). The sample this wrapper was built from never exercised
// a failure case, so this is a direct port of that known-working caller's
// behaviour rather than a guess.
func finacleStatusMessage(body []byte, host finacleTransactionStatus) (message, detail string) {
	hostBlock := []byte(finacleTagValue(body, "HostTransaction"))
	errorCode := finacleTagValue(hostBlock, "ErrorCode")
	if errorCode == "" {
		errorCode = finacleTagValue(body, "ErrorCode")
	}
	errorDesc := finacleTagValue(hostBlock, "ErrorDesc")
	if errorDesc == "" {
		errorDesc = finacleTagValue(body, "ErrorDesc")
	}
	if errorDesc == "" {
		errorDesc = finacleTagValue(body, "Error")
	}

	status := strings.TrimSpace(host.Status)
	switch {
	case errorDesc != "":
		code := errorCode
		if code == "" {
			code = "N/A"
		}
		msg := fmt.Sprintf("CBS inquiry failed [%s]: %s", code, errorDesc)
		return msg, msg
	case status != "":
		msg := "CBS inquiry response indicates transaction status: " + status
		return msg, msg
	default:
		return "CBS inquiry response indicates transaction status: FAILED", "no HostTransaction/Status in reply"
	}
}

// FinacleError describes why an AcctInq call produced no usable payload. The
// shape mirrors UpstreamError (client/upstream_envelope.go) for the same
// reasons: Err carries the full cause (URL, raw body excerpt) for logs only —
// never copy it into a response.
type FinacleError struct {
	Service string // "finacle"
	Op      string // "AcctInq"

	// HTTPStatus is the transport-level HTTP status when that is what failed
	// (4xx/5xx). 0 when the HTTP call succeeded but the FIXML reply itself
	// was not a SUCCESS, or when the failure is a transport error.
	HTTPStatus int

	// Message is safe to show a caller (see finacleStatusMessage / the
	// configuration-error paths in AcctInq).
	Message string

	// Unavailable is true for transport failures and configuration gaps
	// (missing credentials/endpoint): nothing about the caller's input was
	// rejected, so a 503 ("retry") is the right mapping, not a 4xx.
	Unavailable bool

	Err error
}

func (e *FinacleError) Error() string {
	return fmt.Sprintf("%s %s: status=%d unavailable=%t message=%q: %v",
		e.Service, e.Op, e.HTTPStatus, e.Unavailable, e.Message, e.Err)
}

func (e *FinacleError) Unwrap() error { return e.Err }
