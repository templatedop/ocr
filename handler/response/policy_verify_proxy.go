package response

import (
	"encoding/json"

	"customer-service/core/port"
)

// PolicyVerifyProxyResponse — POST /v1/common/policies/verify
// (handler/policy_verify_proxy.go). The beimspolicymgmt verdict is forwarded
// as-is: data = {matched, reason, policy_number?, current_status?}.
//
// status_code / success / message carry the upstream values, so a mismatch is
// HTTP 200 with data.matched=false and data.reason set, exactly as the portal
// read it from policy management directly.
type PolicyVerifyProxyResponse struct {
	port.StatusCodeAndMessage `json:",inline"`
	Data                      json.RawMessage `json:"data" swaggertype:"object"`
}

// NewPolicyVerifyProxyResponse builds the passthrough response.
func NewPolicyVerifyProxyResponse(status int, success bool, message string, data json.RawMessage) *PolicyVerifyProxyResponse {
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	return &PolicyVerifyProxyResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{StatusCode: status, Success: success, Message: message},
		Data:                 data,
	}
}
