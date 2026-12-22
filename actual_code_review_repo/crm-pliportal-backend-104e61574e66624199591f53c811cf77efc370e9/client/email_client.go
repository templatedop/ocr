package client

import (
	"context"
	"fmt"
	"net/http"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"

	"github.com/go-resty/resty/v2"
)

type MailClient struct {
	BaseURL       string
	ApplicationID string
	FacilityID    string
	HTTPClient    *resty.Client
}

type MailRequest struct {
	ApplicationID string
	FacilityID    string
	Priority      string
	Subject       string
	MessageText   string
	ToMail        string
	CCMail        string
	BCCMail       string
}

func NewMailClient(
	baseURL string,
	timeout time.Duration,
	applicationID string,
	facilityID string,
) *MailClient {

	client := resty.New().
		SetBaseURL(baseURL).
		SetTimeout(timeout)

	return &MailClient{
		BaseURL:       baseURL,
		ApplicationID: applicationID,
		FacilityID:    facilityID,
		HTTPClient:    client,
	}
}

func (c *MailClient) SendMail(
	ctx context.Context,
	toMail string,
	subject string,
	message string,
) error {

	reqBody := MailRequest{
		ApplicationID: c.ApplicationID,
		FacilityID:    c.FacilityID,
		Priority:      "1",
		Subject:       subject,
		MessageText:   message,
		ToMail:        toMail,
		CCMail:        "",
		BCCMail:       "",
	}

	resp, err := c.HTTPClient.R().
		SetContext(ctx).
		SetFormData(map[string]string{
			"application_id": reqBody.ApplicationID,
			"facility_id":    reqBody.FacilityID,
			"priority":       reqBody.Priority,
			"subject":        reqBody.Subject,
			"message_text":   reqBody.MessageText,
			"to_mail":        reqBody.ToMail,
			"cc_mail":        reqBody.CCMail,
			"bcc_mail":       reqBody.BCCMail,
		}).
		Post("") // Update if your endpoint differs

	if err != nil {
		return fmt.Errorf("mail gateway call failed: %w", err)
	}

	if resp.StatusCode() != http.StatusOK &&
		resp.StatusCode() != http.StatusCreated {

		return fmt.Errorf(
			"mail gateway returned status=%d response=%s",
			resp.StatusCode(),
			resp.String(),
		)
	}

	log.Info(
		ctx,
		"Email sent successfully. To=%s Subject=%s",
		toMail,
		subject,
	)

	return nil
}
