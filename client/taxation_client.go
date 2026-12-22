package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
)

// TaxationClient calls the betaxation service endpoints.
type TaxationClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewTaxationClient constructs the client from taxation configuration.
func NewTaxationClient(baseURL string, timeout time.Duration) *TaxationClient {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://dev.cept.gov.in/betaxation/v1"
	}
	return &TaxationClient{
		BaseURL:    baseURL,
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

// DeductorOfficeItem models one deductor record returned by /deductor/by-office.
type DeductorOfficeItem struct {
	DeductorID  string `json:"deductor_id"`
	PAOCode     int64  `json:"pao_code"`
	PAOOfficeID int64  `json:"pao_office_id"`
	AIN         string `json:"ain"`
	DDOCode     int64  `json:"ddo_code"`
	DDOName     string `json:"ddo_name"`
	OfficeID    int64  `json:"office_id"`
	DeductorTAN string `json:"deductor_tan"`
	Email       string `json:"email"`
	PhoneNumber string `json:"phonenumber"`
	Status      string `json:"status"`
	ValidFrom   string `json:"valid_from"`
	ValidTo     string `json:"valid_to"`
}

// DeductorByOfficeResponse models the envelope returned by GET /deductor/by-office.
type DeductorByOfficeResponse struct {
	StatusCode           int                  `json:"status_code"`
	Success              bool                 `json:"success"`
	Message              string               `json:"message"`
	ReturnedRecordsCount int                  `json:"returned_records_count"`
	Data                 []DeductorOfficeItem `json:"data"`
}

// GetDeductorByOffice calls GET /deductor/by-office?office_id={office_id} to get
// deductor details including the TAN for the given office.
func (c *TaxationClient) GetDeductorByOffice(ctx context.Context, officeID int64) (*DeductorOfficeItem, error) {
	if c.BaseURL == "" {
		return nil, fmt.Errorf("taxation service base URL is not configured")
	}

	url := fmt.Sprintf("%s/deductor/by-office?office_id=%s", c.BaseURL, strconv.FormatInt(officeID, 10))

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create deductor request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "TaxationClient.GetDeductorByOffice: call failed for office_id=%d: %v", officeID, err)
		return nil, fmt.Errorf("taxation service call failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read deductor response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		log.Error(ctx, "TaxationClient.GetDeductorByOffice: status=%d body=%s", resp.StatusCode, string(body))
		return nil, fmt.Errorf("taxation service returned status %d: %s", resp.StatusCode, string(body))
	}

	var envelope DeductorByOfficeResponse
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode deductor response: %w", err)
	}

	if !envelope.Success || len(envelope.Data) == 0 {
		return nil, fmt.Errorf("no deductor record found for office_id %d", officeID)
	}

	// Pick the active deductor if available, else first item.
	for _, item := range envelope.Data {
		if strings.EqualFold(item.Status, "ACTIVE") && item.DeductorTAN != "" {
			return &item, nil
		}
	}

	return &envelope.Data[0], nil
}
