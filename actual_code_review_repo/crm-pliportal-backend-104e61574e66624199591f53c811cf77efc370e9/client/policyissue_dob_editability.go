package client

import (
	"context"
	"net/url"
	"strconv"
)

// DOBEditabilityChannel is the channel sent to the DOB editability check.
const DOBEditabilityChannel = "CUSTOMER"

// GetDOBEditability asks beimspolicyissue whether the customer's date of birth
// may still be edited:
//
//	GET {baseurl}/proposals/dob-editability?customer_id={id}&channel={channel}
//
// The reply is a flat object (is_dob_editable, message, customer_id,
// proposal_number), so the whole body comes back as Data.
func (c *PolicyIssueClient) GetDOBEditability(ctx context.Context, customerID int64, channel string) (*UpstreamEnvelope, error) {
	v := url.Values{}
	v.Set("customer_id", strconv.FormatInt(customerID, 10))
	v.Set("channel", channel)
	return getUpstreamJSON(ctx, c.HTTPClient, "beimspolicyissue", "proposals/dob-editability",
		c.BaseURL+"/proposals/dob-editability?"+v.Encode())
}
