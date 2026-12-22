package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newTestServer(t *testing.T, status int, body string, check func(r *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			check(r)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMasterDataClient_LimitedDetails_ForwardsQueryAndData(t *testing.T) {
	srv := newTestServer(t, 200,
		`{"status_code":200,"success":true,"message":"ok","data":[{"office_id":21410001,"office_type_code":"HPO","village_name":"X"}]}`,
		func(r *http.Request) {
			if r.URL.Path != "/v1/offices/limited-details" {
				t.Errorf("path = %s", r.URL.Path)
			}
			q := r.URL.Query()
			if q.Get("pincode") != "110001" || q.Get("office-type") != "all" || q.Get("skip") != "0" || q.Get("limit") != "0" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}
		})

	c := NewMasterDataClient(srv.URL+"/v1/", time.Second)
	env, err := c.GetOfficesLimitedDetails(context.Background(), OfficesLimitedDetailsQuery{Pincode: "110001", OfficeType: "all"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(env.Data, &rows); err != nil || len(rows) != 1 || rows[0]["village_name"] != "X" {
		t.Fatalf("data not forwarded intact: %s (%v)", env.Data, err)
	}
}

func TestMasterDataClient_PincodeHOAndUrbanRural(t *testing.T) {
	srv := newTestServer(t, 200, `{"success":true,"data":{"urban_rural":"Rural"}}`, func(r *http.Request) {
		switch r.URL.Path {
		case "/v1/offices/pincode-ho":
			if r.URL.Query().Get("pincode") != "560001" {
				t.Errorf("pincode query = %s", r.URL.RawQuery)
			}
		case "/v1/offices2/urban-rural":
			if r.URL.Query().Get("office-id") != "21410001" {
				t.Errorf("office-id query = %s", r.URL.RawQuery)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	c := NewMasterDataClient(srv.URL+"/v1", time.Second)
	if _, err := c.GetPincodeHO(context.Background(), "560001"); err != nil {
		t.Fatalf("pincode-ho: %v", err)
	}
	env, err := c.GetOfficeUrbanRural(context.Background(), 21410001)
	if err != nil || string(env.Data) != `{"urban_rural":"Rural"}` {
		t.Fatalf("urban-rural: %s %v", env.Data, err)
	}
}

func TestBankReconClient_PathAndUnenvelopedBody(t *testing.T) {
	srv := newTestServer(t, 200, `{"Bank":"STATE BANK OF INDIA","Branch_Name":"NEW DELHI MAIN"}`, func(r *http.Request) {
		if r.URL.Path != "/v1/cddo-bankmaster/SBIN0000691" {
			t.Errorf("path = %s", r.URL.Path)
		}
	})
	c := NewBankReconClient(srv.URL+"/v1", time.Second)
	env, err := c.GetCDDOBankByIFSC(context.Background(), "SBIN0000691")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !env.Success || string(env.Data) != `{"Bank":"STATE BANK OF INDIA","Branch_Name":"NEW DELHI MAIN"}` {
		t.Fatalf("an un-enveloped body must be forwarded as data: %s", env.Data)
	}
}

func TestGetUpstreamJSON_ErrorClassification(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantStatus  int
		wantMsg     string
		unavailable bool
	}{
		{"http 404 with envelope", 404, `{"status_code":404,"success":false,"message":"no offices for pincode"}`, 404, "no offices for pincode", false},
		{"http 200 success=false", 200, `{"status_code":404,"success":false,"message":"IFSC not found"}`, 404, "IFSC not found", false},
		{"http 200 success=false no code", 200, `{"success":false,"message":"oops"}`, 0, "oops", false},
		{"http 500 html", 500, `<html>gateway</html>`, 500, "", false},
		{"http 200 not json", 200, `not json`, 0, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t, tc.status, tc.body, nil)
			c := NewMasterDataClient(srv.URL, time.Second)
			_, err := c.GetPincodeHO(context.Background(), "110001")
			var ue *UpstreamError
			if !errors.As(err, &ue) {
				t.Fatalf("want *UpstreamError, got %v", err)
			}
			if ue.HTTPStatus != tc.wantStatus || ue.Message != tc.wantMsg || ue.Unavailable != tc.unavailable {
				t.Fatalf("got status=%d msg=%q unavailable=%t", ue.HTTPStatus, ue.Message, ue.Unavailable)
			}
		})
	}
}

func TestForwardedAuthorization(t *testing.T) {
	var got []string
	srv := newTestServer(t, 200, `{"success":true,"data":{}}`, func(r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
	})
	c := NewBankReconClient(srv.URL, time.Second)
	ctx := WithForwardedAuthorization(context.Background(), "  Bearer abc.def  ")
	if _, err := c.GetCDDOBankByIFSC(ctx, "SBIN0000691"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetCDDOBankByIFSC(WithForwardedAuthorization(context.Background(), ""), "SBIN0000691"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "Bearer abc.def" || got[1] != "" {
		t.Fatalf("Authorization headers sent = %q", got)
	}
}

func TestGetUpstreamJSON_TransportFailureIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // nothing listening any more

	c := NewBankReconClient(url, 500*time.Millisecond)
	_, err := c.GetCDDOBankByIFSC(context.Background(), "SBIN0000691")
	var ue *UpstreamError
	if !errors.As(err, &ue) || !ue.Unavailable {
		t.Fatalf("connection refused must be Unavailable, got %v", err)
	}
}

func TestTaxationAndBepisPassthrough(t *testing.T) {
	srv := newTestServer(t, 200, `{"success":true,"data":[{"deductor_tan":"DELP12345A"}]}`, func(r *http.Request) {
		switch r.URL.Path {
		case "/v1/deductor/by-office":
			if r.URL.Query().Get("office_id") != "21410001" {
				t.Errorf("query = %s", r.URL.RawQuery)
			}
		case "/v1/advisor-emp-details/10012345":
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	tax := NewTaxationClient(srv.URL+"/v1", time.Second)
	if env, err := tax.GetDeductorsByOfficeRaw(context.Background(), 21410001); err != nil || string(env.Data) != `[{"deductor_tan":"DELP12345A"}]` {
		t.Fatalf("deductor: %v", err)
	}
	if _, err := NewBepisClient(srv.URL+"/v1", time.Second).GetAdvisorEmpDetails(context.Background(), "10012345"); err != nil {
		t.Fatalf("bepis: %v", err)
	}
}

func TestPortalMailClient_Multipart(t *testing.T) {
	srv := newTestServer(t, 201, `{"success":true,"data":{"communication_id":"c-1"}}`, func(r *http.Request) {
		if r.URL.Path != "/v1/email-request" || r.Method != http.MethodPost {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("multipart: %v", err)
		}
		for k, want := range map[string]string{"application_id": "2", "facility_id": "CEPT", "priority": "1", "to_mail": "a@b.in", "subject": "S", "message_text": "M"} {
			if got := r.FormValue(k); got != want {
				t.Errorf("%s = %q, want %q", k, got, want)
			}
		}
		files := r.MultipartForm.File["files"]
		if len(files) != 1 || files[0].Filename != "r.pdf" || files[0].Header.Get("Content-Type") != "application/pdf" {
			t.Errorf("files = %+v", files)
		}
	})
	c := NewPortalMailClient(srv.URL+"/v1", "2", "CEPT", "", time.Second)
	env, err := c.SendEmail(context.Background(), "a@b.in", "S", "M",
		[]MailAttachment{{Filename: "r.pdf", ContentType: "application/pdf", Content: []byte("%PDF-1")}})
	if err != nil || string(env.Data) != `{"communication_id":"c-1"}` {
		t.Fatalf("send: %v %s", err, env.Data)
	}
}
