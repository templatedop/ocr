package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/api-log"
)

// AgentClient calls the agent validation and verification service endpoints.
type AgentClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewAgentClient constructs the client from the agent/validations config block.
func NewAgentClient(baseURL string, timeout time.Duration) *AgentClient {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &AgentClient{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

// VerifyAgentPANRequest is the payload for PAN-agent mapping verification.
type VerifyAgentPANRequest struct {
	AgentCode string `json:"agent_code"`
	PANNumber string `json:"pan_number"`
}

// VerifyAgentPANResponse is the response from verify-agent-mapping API.
type VerifyAgentPANResponse struct {
	StatusCode int    `json:"status_code"`
	Success    bool   `json:"success"`
	IsMapped   bool   `json:"is_mapped"`
	Message    string `json:"message"`
}

// VerifyAgentPAN calls POST v1/validations/pan/verify-agent-mapping to verify
// whether the given PAN number belongs to the specified agent_code.
func (c *AgentClient) VerifyAgentPAN(
	ctx context.Context,
	agentCode string,
	panNumber string,
) (*VerifyAgentPANResponse, error) {
	if c.BaseURL == "" {
		return nil, fmt.Errorf("agent validation service base URL is not configured")
	}

	reqBody := VerifyAgentPANRequest{
		AgentCode: agentCode,
		PANNumber: panNumber,
	}

	rawBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal verify agent pan request: %w", err)
	}

	endpoint := c.BaseURL
	if strings.HasSuffix(endpoint, "/v1") {
		endpoint += "/validations/pan/verify-agent-mapping"
	} else {
		endpoint += "/v1/validations/pan/verify-agent-mapping"
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request for verify agent pan: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	log.Info(ctx, "Calling verify agent mapping at %s for agent_code=%s", endpoint, agentCode)

	forwardUserID(httpReq.Context(), httpReq)
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		log.Error(ctx, "verify agent mapping HTTP request failed: %v", err)
		return nil, fmt.Errorf("verify agent mapping service unavailable: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("failed to read response body: %w", err)
	}

	var result VerifyAgentPANResponse
	if err := json.Unmarshal(bodyBytes, &result); err != nil {
		log.Error(ctx, "failed to unmarshal verify agent mapping response (%s): %v", string(bodyBytes), err)
		return nil, fmt.Errorf("invalid response from verify agent mapping service (status %d): %s", resp.StatusCode, string(bodyBytes))
	}

	return &result, nil
}
