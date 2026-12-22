// Package client — SBI e-Mandate (NPCI e-NACH) outbound client.
//
// See docs/ENACH_Registration_Implementation_Plan.md §4 and §6.2. Two jobs:
//
//  1. BuildRegistrationForm — assemble the pipe string, append the MD5
//     checksum, AES-encrypt it, and hand back {postURL, merchantCode, encdata}
//     for the browser to POST to SBI. NO HTTP call is made here: registration
//     is a browser redirect, not a server-to-server request.
//
//  2. PostDoubleVerification — a genuine server-to-server call, encrypted the
//     same way. Per SRGD Part-II §II this must NEVER travel through the
//     browser.
//
// Key handling (plan §9.2): the merchant key is read once at construction and
// held in memory. It is never logged, never returned, never serialised, and
// never sent to the frontend. The struct's String/format behaviour is
// deliberately not customised — nothing in this package formats the client
// itself, and the key field is unexported so %+v on the struct cannot reach it
// from outside the package.
package client

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"

	"customer-service/utils/sbicrypto"
)

// SBIEMandateClient talks to SBI's e-Mandate endpoints.
type SBIEMandateClient struct {
	PostURL      string // merchantprelogin.htm — browser POST target
	DVURL        string // doubleverification.htm — server-to-server
	ReturnURL    string
	MerchantCode string

	// IncludeReturnURL controls whether returnurl is carried INSIDE the
	// encrypted request string or configured statically at SBI's end.
	// Plan §11 open question 2 — unresolved, hence configurable.
	IncludeReturnURL bool

	// EnachFieldNames maps logical field keys to wire names (see
	// sbi_emandate_fields.go).
	EnachFieldNames map[string]string

	HTTPClient *http.Client

	// key is the 16-byte AES key/IV. Unexported so it cannot be read,
	// marshalled or printed from outside this package.
	key []byte
}

// SBIEMandateConfig is the constructor input, mirroring the `enach:` config
// block.
type SBIEMandateConfig struct {
	PostURL           string
	DVURL             string
	ReturnURL         string
	MerchantCode      string
	KeyPath           string
	KeyInline         string
	IncludeReturnURL  bool
	FieldNameOverride string
	Timeout           time.Duration
}

// NewSBIEMandateClient constructs the client, loading the merchant key.
//
// Deliberately NON-FATAL when the key is absent: the SBI-issued key file is
// Phase 0 item 3 and will not exist in dev or in early SIT, and the service
// must still boot with every other journey working. A mandate initiate attempted
// without a key fails at the request with a clear message (see requireKey), not
// at process start.
func NewSBIEMandateClient(cfg SBIEMandateConfig) (*SBIEMandateClient, error) {
	names, err := EnachFieldNames(cfg.FieldNameOverride)
	if err != nil {
		// A malformed override IS fatal: it means a deployment intended to
		// correct the wire contract and got it wrong, and booting with the
		// wrong field names would send bad requests to a live bank.
		return nil, err
	}

	c := &SBIEMandateClient{
		PostURL:          strings.TrimSpace(cfg.PostURL),
		DVURL:            strings.TrimSpace(cfg.DVURL),
		ReturnURL:        strings.TrimSpace(cfg.ReturnURL),
		MerchantCode:     strings.TrimSpace(cfg.MerchantCode),
		IncludeReturnURL: cfg.IncludeReturnURL,
		EnachFieldNames:  names,
		HTTPClient:       &http.Client{Timeout: cfg.Timeout},
	}

	key, err := enachLoadMerchantKey(cfg.KeyPath, cfg.KeyInline)
	if err != nil {
		// Log the failure WITHOUT the path's contents and without echoing the
		// inline value; the path itself is safe to name so ops can fix it.
		log.Error(context.Background(),
			"SBIEMandateClient: merchant key unavailable (e-NACH registration will be rejected until this is fixed): %v", err)
		return c, nil
	}
	c.key = key
	return c, nil
}

// enachLoadMerchantKey prefers the mounted key file and falls back to an inline
// config value (dev/UAT only — plan §9.2 requires a mounted secret in prod).
func enachLoadMerchantKey(path, inline string) ([]byte, error) {
	if p := strings.TrimSpace(path); p != "" {
		raw, err := os.ReadFile(p) // #nosec G304 — path is operator-supplied config, not user input.
		if err != nil {
			return nil, fmt.Errorf("read merchant key file %q: %w", p, err)
		}
		// Trim trailing newline: a key file saved by an editor gains one, and
		// it would shift the derived key by a byte.
		raw = []byte(strings.TrimRight(string(raw), "\r\n"))
		if len(raw) == 0 {
			return nil, fmt.Errorf("merchant key file %q is empty", p)
		}
		return sbicrypto.DeriveKey(raw)
	}
	if s := strings.TrimSpace(inline); s != "" {
		return sbicrypto.DeriveKey([]byte(s))
	}
	return nil, fmt.Errorf("neither enach.keypath nor enach.key is configured")
}

// HasKey reports whether usable key material was loaded. Handlers check this to
// fail fast with a configuration message instead of building a payload the bank
// cannot read.
func (c *SBIEMandateClient) HasKey() bool { return len(c.key) > 0 }

// requireKey returns the operator-facing error used when the key is missing.
func (c *SBIEMandateClient) requireKey() error {
	if !c.HasKey() {
		return fmt.Errorf("SBI merchant key is not configured (enach.keypath / enach.key) — e-NACH registration is unavailable")
	}
	return nil
}

// EnachRegistrationForm is what the browser needs to hand the customer to SBI.
//
// PlainRequestMasked is the request string with account numbers masked, for the
// audit log only. Its checksum will not verify, which is intentional — a masked
// copy must never be mistaken for something re-sendable.
type EnachRegistrationForm struct {
	PostURL            string `json:"post_url"`
	MerchantCode       string `json:"merchant_code"`
	EncData            string `json:"encdata"`
	PlainRequestMasked string `json:"-"`
}

// BuildRegistrationForm builds the encrypted registration payload.
//
// Steps, in the SRGD's order (§4.1):
//  1. pipe-delimited name=value string, EXCLUDING merchant_code
//  2. MD5 over that exact string, appended as |checkSum=<md5>
//  3. AES-128-CBC encrypt (IV = key), base64
//
// No HTTP call happens here.
func (c *SBIEMandateClient) BuildRegistrationForm(p EnachMandateRequestParams) (*EnachRegistrationForm, error) {
	if err := c.requireKey(); err != nil {
		return nil, err
	}
	if c.MerchantCode == "" {
		return nil, fmt.Errorf("enach.merchantcode is not configured")
	}
	if c.PostURL == "" {
		return nil, fmt.Errorf("enach.posturl is not configured")
	}

	p.IncludeReturnURL = c.IncludeReturnURL
	if p.ReturnURL == "" {
		p.ReturnURL = c.ReturnURL
	}

	fields := BuildEnachMandateFields(p, c.EnachFieldNames)
	base := sbicrypto.BuildPipeString(fields)
	plain := sbicrypto.AppendChecksum(base)

	encdata, err := sbicrypto.EncryptAESCBC(plain, c.key)
	if err != nil {
		// Never wrap the plaintext into the error — it carries the account number.
		return nil, fmt.Errorf("encrypt e-mandate registration request for %s: %w", p.RefNo, err)
	}

	return &EnachRegistrationForm{
		PostURL:            c.PostURL,
		MerchantCode:       c.MerchantCode,
		EncData:            encdata,
		PlainRequestMasked: sbicrypto.MaskPipeString(plain),
	}, nil
}

// EnachDecryptedPayload is a decrypted, parsed SBI payload.
//
// ChecksumValid MUST be consulted before Values is trusted: per plan §4.5 and
// §9.7, `status` is never read from a payload whose MD5 did not match.
// PlainMasked is the masked plaintext, safe to persist.
type EnachDecryptedPayload struct {
	Values        map[string]string
	ChecksumValid bool
	PlainMasked   string
}

// DecryptPayload decrypts and parses an `encdata` value from SBI, verifying the
// checksum.
//
// A decrypt failure returns an error. A checksum failure does NOT: it returns a
// payload with ChecksumValid=false so the caller can persist the audit record
// (the checksum_valid=false row is itself the security signal) before failing
// closed.
func (c *SBIEMandateClient) DecryptPayload(encdata string) (*EnachDecryptedPayload, error) {
	if err := c.requireKey(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(encdata) == "" {
		return nil, fmt.Errorf("empty encdata")
	}

	plain, err := sbicrypto.DecryptAESCBC(encdata, c.key)
	if err != nil {
		return nil, fmt.Errorf("decrypt e-mandate payload: %w", err)
	}

	valid := sbicrypto.VerifyChecksum(plain)
	_, values := sbicrypto.ParsePipeString(plain)

	return &EnachDecryptedPayload{
		Values:        values,
		ChecksumValid: valid,
		PlainMasked:   sbicrypto.MaskPipeString(plain),
	}, nil
}

// EnachDVExchange is the full record of one Double Verification call, including the
// HTTP status, so the audit log can distinguish "the bank said no" from "the
// bank never answered".
type EnachDVExchange struct {
	HTTPStatus    int
	RequestMasked string
	RawResponse   string
	Payload       *EnachDecryptedPayload
}

// PostDoubleVerification performs the server-to-server Double Verification call.
//
// Mandatory for every attempt per SRGD Part-II §II — including attempts where
// no browser response ever arrived, which is what the reconciliation sweep
// feeds in. Never routed through the browser.
//
// The request is form-encoded {merchant_code, encdata}, matching the
// registration POST. SBI's reply is either a form-encoded body carrying encdata
// or a bare encdata string; both are handled.
func (c *SBIEMandateClient) PostDoubleVerification(ctx context.Context, refNo, sbiRefNo, amount string) (*EnachDVExchange, error) {
	if err := c.requireKey(); err != nil {
		return nil, err
	}
	if c.DVURL == "" {
		return nil, fmt.Errorf("enach.dvurl is not configured")
	}

	fields := BuildEnachDVFields(refNo, sbiRefNo, amount, c.EnachFieldNames)
	plain := sbicrypto.AppendChecksum(sbicrypto.BuildPipeString(fields))

	encdata, err := sbicrypto.EncryptAESCBC(plain, c.key)
	if err != nil {
		return nil, fmt.Errorf("encrypt double verification request for %s: %w", refNo, err)
	}

	form := url.Values{}
	form.Set("merchant_code", c.MerchantCode)
	form.Set("encdata", encdata)

	exchange := &EnachDVExchange{RequestMasked: sbicrypto.MaskPipeString(plain)}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.DVURL, strings.NewReader(form.Encode()))
	if err != nil {
		return exchange, fmt.Errorf("build double verification request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		// Log ref numbers only — never encdata, never the plaintext.
		log.Error(ctx, "SBIEMandateClient.PostDoubleVerification: call failed ref=%s sbi_ref=%s: %v", refNo, sbiRefNo, err)
		return exchange, fmt.Errorf("double verification call failed for %s: %w", refNo, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	exchange.HTTPStatus = resp.StatusCode
	exchange.RawResponse = string(body)

	log.Info(ctx, "SBIEMandateClient.PostDoubleVerification ref=%s sbi_ref=%s http_status=%d body_len=%d",
		refNo, sbiRefNo, resp.StatusCode, len(body))

	if resp.StatusCode != http.StatusOK {
		return exchange, fmt.Errorf("double verification returned http status=%d for %s", resp.StatusCode, refNo)
	}

	responseEnc := enachExtractEncData(string(body))
	if responseEnc == "" {
		return exchange, fmt.Errorf("double verification response for %s carried no encdata", refNo)
	}

	payload, err := c.DecryptPayload(responseEnc)
	if err != nil {
		return exchange, fmt.Errorf("decrypt double verification response for %s: %w", refNo, err)
	}
	exchange.Payload = payload
	return exchange, nil
}

// enachExtractEncData pulls the encdata value out of an SBI reply body.
//
// Handles three observed shapes: a form-encoded body (encdata=...&x=y), a JSON-
// ish body containing "encdata":"...", and a bare base64 string. Being liberal
// here is safe — whatever comes out still has to decrypt and pass the checksum.
func enachExtractEncData(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}

	if strings.Contains(body, "encdata") {
		// Form-encoded.
		if values, err := url.ParseQuery(body); err == nil {
			if v := strings.TrimSpace(values.Get("encdata")); v != "" {
				return v
			}
		}
		// JSON-ish: "encdata":"<value>"
		if idx := strings.Index(body, `"encdata"`); idx >= 0 {
			rest := body[idx+len(`"encdata"`):]
			if c := strings.Index(rest, ":"); c >= 0 {
				rest = rest[c+1:]
				if q := strings.Index(rest, `"`); q >= 0 {
					rest = rest[q+1:]
					if end := strings.Index(rest, `"`); end > 0 {
						return strings.TrimSpace(rest[:end])
					}
				}
			}
		}
		return ""
	}

	// A bare payload: accept it only if it looks like base64, so an HTML error
	// page is not mistaken for ciphertext.
	if enachLooksLikeBase64(body) {
		return body
	}
	return ""
}

func enachLooksLikeBase64(s string) bool {
	if len(s) < 16 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '+', r == '/', r == '=', r == '\n', r == '\r':
		default:
			return false
		}
	}
	return true
}
