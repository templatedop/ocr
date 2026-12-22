package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"
)

type SMSClient struct {
	BaseURL       string
	ApplicationID string
	FacilityID    string
	SenderID      string
	EntityID      string
	HTTPClient    *http.Client
}

type SMSRequest struct {
	ApplicationID string `json:"application_id"`
	FacilityID    string `json:"facility_id"`
	MessageText   string `json:"message_text"`
	MobileNumbers string `json:"mobile_numbers"`
	Priority      int    `json:"priority"`
	SenderID      string `json:"sender_id"`
	EntityID      string `json:"entity_id"`
	TemplateID    string `json:"template_id"`
}

type SMSResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
}

func NewSMSClient(
	baseURL string,
	timeout time.Duration,
	applicationID string,
	facilityID string,
	senderID string,
	entityID string,
) *SMSClient {

	return &SMSClient{
		BaseURL:       baseURL,
		ApplicationID: applicationID,
		FacilityID:    facilityID,
		SenderID:      senderID,
		EntityID:      entityID,
		HTTPClient: &http.Client{
			Timeout: timeout,
		},
	}
}

func (c *SMSClient) SendSMS(
	ctx context.Context,
	mobileNumber string,
	message string,
	templateID string,
) error {

	reqBody := SMSRequest{
		ApplicationID: c.ApplicationID,
		FacilityID:    c.FacilityID,
		MessageText:   message,
		MobileNumbers: mobileNumber,
		Priority:      1,
		SenderID:      c.SenderID,
		EntityID:      c.EntityID,
		TemplateID:    templateID,
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("failed to marshal sms request: %w", err)
	}

	url := c.BaseURL

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		url,
		bytes.NewBuffer(payload),
	)
	if err != nil {
		return fmt.Errorf("failed to create sms request (url=%q): %w", url, err)
	}

	req.Header.Set("Content-Type", "application/json")

	forwardUserID(req.Context(), req)
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("sms gateway call failed (url=%s): %w", url, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK &&
		resp.StatusCode != http.StatusCreated {
		return fmt.Errorf(
			"sms gateway returned status=%d url=%s response=%s",
			resp.StatusCode,
			url,
			string(body),
		)
	}

	log.Info(
		ctx,
		"SMS sent successfully. Mobile=%s TemplateID=%s Response=%s",
		mobileNumber,
		templateID,
		string(body),
	)

	return nil
}
