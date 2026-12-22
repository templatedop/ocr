package handler

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnsureDataProcessingConsent covers the onboarding consent gate.
func TestEnsureDataProcessingConsent(t *testing.T) {
	cases := []struct {
		name     string
		consents []ConsentInput
		wantErr  bool
	}{
		{
			name:     "granted data-processing consent passes",
			consents: []ConsentInput{{ConsentType: "DATA_PROCESSING", Granted: true, NoticeVersion: "v1.0"}},
			wantErr:  false,
		},
		{
			name:     "refused data-processing consent is rejected",
			consents: []ConsentInput{{ConsentType: "DATA_PROCESSING", Granted: false, NoticeVersion: "v1.0"}},
			wantErr:  true,
		},
		{
			name:     "missing data-processing consent is rejected",
			consents: []ConsentInput{{ConsentType: "COMM_MARKETING", Granted: true, NoticeVersion: "v1.0"}},
			wantErr:  true,
		},
		{
			name:     "missing notice_version is rejected",
			consents: []ConsentInput{{ConsentType: "DATA_PROCESSING", Granted: true}},
			wantErr:  true,
		},
		{
			name:     "empty consents is rejected",
			consents: nil,
			wantErr:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ensureDataProcessingConsent(tc.consents)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestCreateCustomerIdentityRequest_ConsentDecode verifies consents on the
// direct /customer/create request decode from JSON. (The CPC onboarding
// request intentionally does not carry consent.)
func TestCreateCustomerIdentityRequest_ConsentDecode(t *testing.T) {
	payload := `{
		"consents": [
			{"consent_type": "DATA_PROCESSING", "granted": true},
			{"consent_type": "COMM_MARKETING",  "granted": false}
		]
	}`

	var req CreateCustomerIdentityRequest
	require.NoError(t, json.Unmarshal([]byte(payload), &req))
	require.Len(t, req.Consents, 2)

	assert.Equal(t, "DATA_PROCESSING", req.Consents[0].ConsentType)
	assert.True(t, req.Consents[0].Granted)

	assert.Equal(t, "COMM_MARKETING", req.Consents[1].ConsentType)
	assert.False(t, req.Consents[1].Granted)
}
