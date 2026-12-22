package client

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// bemailgateway client for the customer-portal notifications
// (policy issued, premium receipt), with optional PDF attachments.
//
//	POST {baseurl}/email-request   (multipart/form-data)
//	  application_id, facility_id, priority, subject, message_text, to_mail,
//	  files (0..n PDF parts)
//
// Separate from MailClient (email_client.go): that one posts form fields only,
// cannot attach files, and uses the CRM application_id registered for the
// OTP / service-request mails. The portal notifications are registered with
// the gateway under their own application_id (`mailgateway.applicationid`).
// ─────────────────────────────────────────────────────────────────────────────

const (
	defaultPortalMailBaseURL = "https://dev.cept.gov.in/bemailgateway/v1"
	defaultPortalMailTimeout = 15 * time.Second
)

// PortalMailClient posts plain-text e-mails (with attachments) to bemailgateway.
type PortalMailClient struct {
	BaseURL       string
	ApplicationID string
	FacilityID    string
	Priority      string
	HTTPClient    *http.Client
}

// MailAttachment is one file part of an e-mail.
type MailAttachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

// NewPortalMailClient constructs the client from `mailgateway` configuration.
func NewPortalMailClient(baseURL, applicationID, facilityID, priority string, timeout time.Duration) *PortalMailClient {
	if timeout <= 0 {
		timeout = defaultPortalMailTimeout
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultPortalMailBaseURL
	}
	if strings.TrimSpace(priority) == "" {
		priority = "1"
	}
	return &PortalMailClient{
		BaseURL:       baseURL,
		ApplicationID: strings.TrimSpace(applicationID),
		FacilityID:    strings.TrimSpace(facilityID),
		Priority:      strings.TrimSpace(priority),
		HTTPClient:    newPooledHTTPClient(timeout),
	}
}

// SendEmail posts one e-mail. A gateway reply is decoded into the standard
// envelope; failures come back as *UpstreamError (Unavailable for transport
// failures, where the mail may or may not have been accepted).
func (c *PortalMailClient) SendEmail(ctx context.Context, toMail, subject, messageText string, files []MailAttachment) (*UpstreamEnvelope, error) {
	const service, op = "bemailgateway", "email-request"

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fields := [][2]string{
		{"application_id", c.ApplicationID},
		{"facility_id", c.FacilityID},
		{"priority", c.Priority},
		{"subject", subject},
		{"message_text", messageText},
		{"to_mail", toMail},
	}
	for _, f := range fields {
		if err := w.WriteField(f[0], f[1]); err != nil {
			return nil, &UpstreamError{Service: service, Op: op, Err: fmt.Errorf("write field %s: %w", f[0], err)}
		}
	}
	for _, file := range files {
		ct := file.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename=%q`, file.Filename))
		h.Set("Content-Type", ct)
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, &UpstreamError{Service: service, Op: op, Err: fmt.Errorf("create file part: %w", err)}
		}
		if _, err := part.Write(file.Content); err != nil {
			return nil, &UpstreamError{Service: service, Op: op, Err: fmt.Errorf("write file part: %w", err)}
		}
	}
	if err := w.Close(); err != nil {
		return nil, &UpstreamError{Service: service, Op: op, Err: fmt.Errorf("close multipart body: %w", err)}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/email-request", &buf)
	if err != nil {
		return nil, &UpstreamError{Service: service, Op: op, Err: fmt.Errorf("build request: %w", err)}
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	return doUpstream(c.HTTPClient, service, op, req)
}
