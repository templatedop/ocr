package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
// bemasterdata (MDM) client — office reference data used by the customer
// portal's quote, purchase-policy and NFS journeys.
//
//	GET {baseurl}/offices/limited-details?pincode=&office-type=&skip=&limit=
//	GET {baseurl}/offices/pincode-ho?pincode=
//	GET {baseurl}/offices2/urban-rural?office-id=
//
// baseurl is `bemasterdata.baseurl` (already ends in /v1), shared with the
// office-details lookup in handler/office_client.go.
// ─────────────────────────────────────────────────────────────────────────────

const (
	defaultMasterDataBaseURL = "https://dev.cept.gov.in/bemasterdata/v1"
	defaultMasterDataTimeout = 15 * time.Second
	masterDataServiceName    = "bemasterdata"
)

// MasterDataClient calls the bemasterdata office endpoints.
type MasterDataClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewMasterDataClient constructs the client from bemasterdata configuration.
func NewMasterDataClient(baseURL string, timeout time.Duration) *MasterDataClient {
	if timeout <= 0 {
		timeout = defaultMasterDataTimeout
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = defaultMasterDataBaseURL
	}
	return &MasterDataClient{
		BaseURL:    baseURL,
		HTTPClient: newPooledHTTPClient(timeout),
	}
}

// OfficesLimitedDetailsQuery is the query string of /offices/limited-details.
type OfficesLimitedDetailsQuery struct {
	Pincode    string
	OfficeType string // "all" unless narrowed
	Skip       uint64
	Limit      uint64 // 0 = no limit (what the portal sends)
}

// GetOfficesLimitedDetails lists the post offices serving a pincode.
func (c *MasterDataClient) GetOfficesLimitedDetails(ctx context.Context, q OfficesLimitedDetailsQuery) (*UpstreamEnvelope, error) {
	v := url.Values{}
	v.Set("skip", strconv.FormatUint(q.Skip, 10))
	v.Set("limit", strconv.FormatUint(q.Limit, 10))
	v.Set("office-type", q.OfficeType)
	v.Set("pincode", q.Pincode)
	return getUpstreamJSON(ctx, c.HTTPClient, masterDataServiceName, "offices/limited-details",
		c.BaseURL+"/offices/limited-details?"+v.Encode())
}

// GetPincodeHO resolves the serving office(s) and Head Office for a pincode.
func (c *MasterDataClient) GetPincodeHO(ctx context.Context, pincode string) (*UpstreamEnvelope, error) {
	v := url.Values{}
	v.Set("pincode", pincode)
	return getUpstreamJSON(ctx, c.HTTPClient, masterDataServiceName, "offices/pincode-ho",
		c.BaseURL+"/offices/pincode-ho?"+v.Encode())
}

// GetOfficeUrbanRural returns the urban/rural classification of an office.
func (c *MasterDataClient) GetOfficeUrbanRural(ctx context.Context, officeID int64) (*UpstreamEnvelope, error) {
	v := url.Values{}
	v.Set("office-id", strconv.FormatInt(officeID, 10))
	return getUpstreamJSON(ctx, c.HTTPClient, masterDataServiceName, "offices2/urban-rural",
		c.BaseURL+"/offices2/urban-rural?"+v.Encode())
}
