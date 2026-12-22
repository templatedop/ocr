package response

import (
	"encoding/json"
	"strings"

	"customer-service/core/port"
)

// NotificationResponse — POST /v1/sms-request and POST /v1/email-request.
// data: the gateway's own `data` for e-mails (communication_id, ...);
// null for the SMS notice, whose reply is deliberately the same whether or
// not anything was sent.
type NotificationResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      json.RawMessage `json:"data" swaggertype:"object"`
}

// NewNotificationResponse builds a 200 notification response.
func NewNotificationResponse(message string, data json.RawMessage) *NotificationResponse {
	status := port.ActionSuccess
	if msg := strings.TrimSpace(message); msg != "" {
		status.Message = msg
	}
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	return &NotificationResponse{StatusCodeAndMessage: status, Data: data}
}
