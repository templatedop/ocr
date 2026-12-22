package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"

	apiclient "customer-service/client"
	"customer-service/core/domain"
	"customer-service/core/dto"
)

func txnFor() *domain.PaymentTransaction { return &domain.PaymentTransaction{FacilityID: "OFF9"} }

func TestBuildItems_FirstPremium(t *testing.T) {
	items, err := buildAuthorizeItems(authorizeAppParams{ProposalNumber: "P1", ProductCategory: "PLI", ProductCode: "1004", OfficeID: 7, CreatedBy: 3}, txnFor(), 500, "T1", "I1")
	if err != nil || len(items) != 1 {
		t.Fatalf("err=%v items=%v", err, items)
	}
	if items[0]["collection_type"] != "INITIAL" || items[0]["payment_method"] != "ONLINE" || items[0]["office_id"] != "7" {
		t.Fatalf("bad item %v", items[0])
	}
	if _, ok := items[0]["TransactionID"]; ok {
		t.Fatal("transaction id leaked into payload")
	}
	if items[0]["product_code"] != 1004.0 { // JSON round-trip: numbers decode as float64
		t.Fatalf("product_code must be sent as a number: %#v", items[0]["product_code"])
	}
}

func TestBuildItems_FirstPremiumRequiresProductCode(t *testing.T) {
	for _, pc := range []any{nil, "", "abc", 0.0, "0", 10.5} {
		p := authorizeAppParams{ProposalNumber: "P1", ProductCategory: "EA", ProductCode: pc}
		if _, err := buildAuthorizeItems(p, txnFor(), 500, "T1", "I1"); err == nil {
			t.Fatalf("product_code %#v must fail", pc)
		}
	}
}

func TestBuildItems_FirstPremiumRequiresProposal(t *testing.T) {
	if _, err := buildAuthorizeItems(authorizeAppParams{ProductCategory: "PLI"}, txnFor(), 500, "T1", "I1"); err == nil {
		t.Fatal("empty proposal_number must fail")
	}
	if _, err := buildAuthorizeItems(authorizeAppParams{}, txnFor(), 500, "T1", "I1"); err == nil {
		t.Fatal("empty app_params must fail")
	}
}

func TestBuildItems_RenewalServerOwnedFieldsAndTotal(t *testing.T) {
	a := renewalItem("A", 100.5)
	a["payment_method"], a["net_banking_ref"] = "CASH", "evil"
	delete(a, "office_id")
	b := renewalItem("B", 49.5)
	b["total_payable"], b["office_id"] = "49.5", "12"
	p := authorizeAppParams{AuthorizeItems: []map[string]any{a, b}}
	items, err := buildAuthorizeItems(p, txnFor(), 150, "T1", "I1")
	if err != nil {
		t.Fatal(err)
	}
	if items[0]["payment_method"] != "ONLINE" || items[0]["net_banking_ref"] != "T1-I1" || items[0]["office_id"] != "OFF9" || items[0]["channel_code"] != "CP" {
		t.Fatalf("server-owned fields not enforced: %v", items[0])
	}
	if items[1]["office_id"] != "12" {
		t.Fatalf("client office overwritten: %v", items[1])
	}
	if _, err := buildAuthorizeItems(p, txnFor(), 151, "T1", "I1"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("amount mismatch must fail, got %v", err)
	}
	if _, err := buildAuthorizeItems(authorizeAppParams{AuthorizeItems: []map[string]any{{"policy_number": "A"}}}, txnFor(), 1, "T", "I"); err == nil {
		t.Fatal("missing total_payable must fail")
	}
}

func parse(t *testing.T, body string) *apiclient.AuthorizeResult {
	t.Helper()
	r, err := apiclient.ParseAuthorizeResponse(200, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPartialThenRetrySendsOnlyFailed(t *testing.T) {
	items := []map[string]any{{"policy_number": "A"}, {"policy_number": "B"}, {"policy_number": "C"}}
	pending := pendingAuthorizeIndexes(3, dto.StoredAuthorize{})
	if len(pending) != 3 {
		t.Fatal(pending)
	}
	res := parse(t, `{"success":true,"data":{"items":[
	  {"index":0,"success":true,"data":{"receipt_number":"R1"}},
	  {"index":1,"success":false,"error":{"message":"bad policy"}},
	  {"index":2,"success":true,"data":{"receipt_number":"R3"}}]}}`)
	s1 := applyAuthorizeOutcome(dto.StoredAuthorize{}, items, pending, res, 1)
	if s1.Success || !s1.Items[0].Success || s1.Items[1].Success || s1.Items[1].Error != "bad policy" || !s1.Items[2].Success {
		t.Fatalf("%+v", s1)
	}
	pending2 := pendingAuthorizeIndexes(3, s1)
	if len(pending2) != 1 || pending2[0] != 1 {
		t.Fatalf("retry must send only item 1, got %v", pending2)
	}
	// Retry response: index 0 of the SENT array is item 1 overall.
	res2 := parse(t, `{"success":true,"items":[{"index":0,"success":true,"data":{"receipt_number":"R2"}}]}`)
	s2 := applyAuthorizeOutcome(s1, items, pending2, res2, 2)
	if !s2.Success || s2.Attempts != 2 {
		t.Fatalf("%+v", s2)
	}
	sum := dto.BuildAuthorizeSummary(mustJSON(s2), true)
	if sum.Items[0].ReceiptNumber != "R1" || sum.Items[1].ReceiptNumber != "R2" || sum.Items[2].ReceiptNumber != "R3" {
		t.Fatalf("receipts lost across retry: %+v", sum.Items)
	}
}

func TestNoBreakdownEnvelopeSuccessAndFailure(t *testing.T) {
	items := []map[string]any{{"proposal_number": "P1"}}
	res := parse(t, `{"success":true,"message":"ok","data":{"receipt_number":"R9","receipt_id":55}}`)
	s := applyAuthorizeOutcome(dto.StoredAuthorize{}, items, []int{0}, res, 1)
	if !s.Success {
		t.Fatalf("%+v", s)
	}
	sum := dto.BuildAuthorizeSummary(mustJSON(s), true)
	if sum.Items[0].ReceiptNumber != "R9" || sum.Items[0].PolicyNumber != "P1" {
		t.Fatalf("%+v", sum.Items[0])
	}
	if _, err := apiclient.ParseAuthorizeResponse(200, []byte(`{"success":false,"message":"no"}`)); err == nil {
		t.Fatal("success=false without items must error")
	}
}

func TestFailureKeepsBodyAndRecordedItems(t *testing.T) {
	prior := dto.StoredAuthorize{Attempts: 1, Items: []dto.StoredItem{{Index: 0, Success: true}, {Index: 1}}}
	e := &apiclient.AuthorizeHTTPError{StatusCode: 502, Body: []byte(`{"error":"upstream"}`), Reason: "non-success HTTP status"}
	rec := failedAuthorizeRecord(prior, 2, 2, e)
	if rec.Success || !rec.Items[0].Success || string(rec.LastResponse) != `{"error":"upstream"}` || rec.Attempts != 2 {
		t.Fatalf("%+v", rec)
	}
}

func TestMockShapeRoundTrips(t *testing.T) {
	sent := []map[string]any{{"policy_number": "A"}, {"policy_number": "B"}}
	res := mockAuthorizeResult("T1", sent)
	s := applyAuthorizeOutcome(dto.StoredAuthorize{}, sent, []int{0, 1}, res, 1)
	if !s.Success {
		t.Fatalf("%+v", s)
	}
	if dto.BuildAuthorizeSummary(mustJSON(s), true).Items[1].ReceiptNumber != "MOCK-T1-1" {
		t.Fatal("mock receipt missing")
	}
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func TestParseArrayBodyAndStatusCode(t *testing.T) {
	r := parse(t, `[{"status_code":201,"data":{"receipt_number":"RA"}}]`)
	if !r.Success || len(r.Items) != 1 || !r.Items[0].Success {
		t.Fatalf("%+v", r)
	}
	items := []map[string]any{{"proposal_number": "P1"}}
	s := applyAuthorizeOutcome(dto.StoredAuthorize{}, items, []int{0}, r, 1)
	if got := dto.BuildAuthorizeSummary(mustJSON(s), true).Items[0].ReceiptNumber; got != "RA" {
		t.Fatalf("receipt %q", got)
	}

	r = parse(t, `[{"status_code":422,"error":{"message":"bad product"}},{"success":true,"receipt_number":"RB"}]`)
	if r.Success || r.Items[0].Success || r.Items[0].Error != "bad product" || !r.Items[1].Success {
		t.Fatalf("%+v", r)
	}
	sum := dto.BuildAuthorizeSummary(mustJSON(applyAuthorizeOutcome(dto.StoredAuthorize{}, []map[string]any{{}, {}}, []int{0, 1}, r, 1)), false)
	if sum.Items[1].ReceiptNumber != "RB" {
		t.Fatalf("root-level receipt not read: %+v", sum.Items[1])
	}

	if _, err := apiclient.ParseAuthorizeResponse(200, []byte(`[]`)); err == nil {
		t.Fatal("empty array must error")
	}
	if _, err := apiclient.ParseAuthorizeResponse(200, []byte(`{"status_code":500,"message":"x"}`)); err == nil {
		t.Fatal("5xx status_code envelope must error")
	}
	r = parse(t, `{"status_code":200,"data":{"receipt_number":"RC"}}`)
	if !r.Success {
		t.Fatal("2xx status_code envelope is success")
	}
}

func TestBuildItems_ProductCodeStringBecomesInt(t *testing.T) {
	a, b, c := renewalItem("A", 10), renewalItem("B", 10), renewalItem("C", 10)
	a["product_code"], b["product_code"], c["product_code"] = " 1004 ", 5005.0, ""
	p := authorizeAppParams{AuthorizeItems: []map[string]any{a, b, c}}
	items, err := buildAuthorizeItems(p, txnFor(), 30, "T", "I")
	if err != nil {
		t.Fatal(err)
	}
	if items[0]["product_code"] != 1004 {
		t.Fatalf("numeric string not converted: %#v", items[0]["product_code"])
	}
	if items[1]["product_code"] != 5005.0 || items[2]["product_code"] != "" {
		t.Fatalf("other values must pass through untouched: %#v %#v", items[1]["product_code"], items[2]["product_code"])
	}
}

// IMS answers 400 "net_banking_ref is required when payment_method is ONLINE"
// for an ONLINE item without it; the first-premium fallback must carry the
// PMTGW indent id like the authorize_items path does.
func TestNetBankingRef(t *testing.T) {
	if r, err := netBankingRef("PMUAUOWJ7M54Q", "uoo9b6qSvAIv3W5Y9bg2"); err != nil || r != "PMUAUOWJ7M54Q-uoo9b6qSvAIv3W5Y9bg2" {
		t.Fatalf("got %q, %v", r, err)
	}
	if _, err := netBankingRef("", "I"); err == nil {
		t.Fatal("blank transaction id accepted")
	}
	if _, err := netBankingRef("T", ""); err == nil {
		t.Fatal("blank indent id accepted")
	}
	if _, err := netBankingRef("PMUAUOWJ7M54Q", strings.Repeat("x", 40)); err == nil {
		t.Fatal("reference over 50 characters accepted")
	}
}

func TestBuildItems_FirstPremiumCarriesNetBankingRef(t *testing.T) {
	items, err := buildAuthorizeItems(authorizeAppParams{ProposalNumber: "P1", ProductCategory: "EA", ProductCode: 1001}, txnFor(), 500, "T1", "IND42")
	if err != nil || len(items) != 1 {
		t.Fatalf("err=%v items=%v", err, items)
	}
	if items[0]["net_banking_ref"] != "T1-IND42" || items[0]["net_banking_bank"] != "SBI" {
		t.Fatalf("net_banking_ref/bank missing: %v", items[0])
	}
}

// A timeout gives no answer, so the attempt number must NOT advance: the retry
// then reuses the same Idempotency-Key and IMS can dedupe a booking it made.
func TestTransportFailureKeepsAttemptForSameIdempotencyKey(t *testing.T) {
	prior := dto.StoredAuthorize{Attempts: 1}
	rec := failedAuthorizeRecord(prior, 0, 2, errors.New("beimscollections authorize call failed: context deadline exceeded"))
	if rec.Attempts != 1 || rec.TransportFailures != 1 {
		t.Fatalf("attempts=%d transport=%d, want 1/1", rec.Attempts, rec.TransportFailures)
	}
	rec2 := failedAuthorizeRecord(rec, 0, 2, errors.New("again"))
	if rec2.Attempts != 1 || rec2.TransportFailures != 2 {
		t.Fatalf("attempts=%d transport=%d, want 1/2", rec2.Attempts, rec2.TransportFailures)
	}
	if got := dto.BuildAuthorizeSummary(mustJSON(rec2), false).Attempts; got != 3 {
		t.Fatalf("summary attempts=%d, want 3 (1 + 2 transport)", got)
	}
}

// beimscollections (2026-10-27) refuses a CP authorize without a positive
// issue_ho_id. It is captured by the frontend only (item issue_ho_id, else
// app_params.issue_ho_id) and never derived from office_id or facility_id.
func TestBuildItems_IssueHOID(t *testing.T) {
	facility := &domain.PaymentTransaction{FacilityID: "99999999"}

	// First-premium fallback: app_params.issue_ho_id only.
	fp := authorizeAppParams{ProposalNumber: "PLI-2026-00000090", ProductCategory: "EA", ProductCode: 1001, OfficeID: 21300001, IssueHOID: "21530030"}
	items, err := buildAuthorizeItems(fp, facility, 500, "T1", "I1")
	if err != nil || items[0]["issue_ho_id"] != 21530030 {
		t.Fatalf("first premium must use app_params.issue_ho_id: err=%v item=%v", err, items)
	}
	fp.IssueHOID = nil
	items, _ = buildAuthorizeItems(fp, facility, 500, "T1", "I1")
	if _, ok := items[0]["issue_ho_id"]; ok {
		t.Fatalf("no frontend issue_ho_id: must be left out (not office_id/facility_id), got %v", items[0]["issue_ho_id"])
	}

	// Supplied items (renewal, loan): the item's issue_ho_id, else app_params.issue_ho_id.
	renewal := renewalItem("A", 100)
	renewal["issue_ho_id"] = "21360043"
	loanPart := loanItem("LOAN_PARTIAL", 0, 50)
	loanPart["issue_ho_id"] = 41280001
	loanFull := loanItem("LOAN_FULL", 15, 10) // no issue_ho_id: app_params value
	p := authorizeAppParams{IssueHOID: 21530030, OfficeID: 21300001, AuthorizeItems: []map[string]any{renewal, loanPart, loanFull}}
	items, err = buildAuthorizeItems(p, facility, 175, "T1", "I1")
	if err != nil {
		t.Fatal(err)
	}
	if items[0]["issue_ho_id"] != 21360043 || items[1]["issue_ho_id"] != 41280001 || items[2]["issue_ho_id"] != 21530030 {
		t.Fatalf("supplied items: got %v / %v / %v", items[0]["issue_ho_id"], items[1]["issue_ho_id"], items[2]["issue_ho_id"])
	}

	// Nothing from the frontend: left out even though office_id is set.
	items, err = buildAuthorizeItems(authorizeAppParams{OfficeID: 21300001, AuthorizeItems: []map[string]any{renewalItem("B", 100)}}, facility, 100, "T1", "I1")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := items[0]["issue_ho_id"]; ok {
		t.Fatalf("issue_ho_id must not be derived from office_id, got %v", items[0]["issue_ho_id"])
	}
}

func TestAlreadyBookedBody(t *testing.T) {
	yes := `{"status_code":400,"success":false,"data":{"total":1,"items":[{"index":0,"status_code":409,"success":false,"message":"Policy coverage is already paid or reserved by transaction 264534"}]}}`
	if !alreadyBookedBody([]byte(yes)) {
		t.Fatal("item 409 must be read as already booked")
	}
	if !alreadyBookedBody([]byte(`[{"status_code":409}]`)) || !alreadyBookedBody([]byte(`{"items":[{"status_code":409}]}`)) {
		t.Fatal("array and top-level items shapes must be read")
	}
	no := `{"status_code":400,"success":false,"data":{"items":[{"index":0,"status_code":422,"message":"bad product"}]}}`
	if alreadyBookedBody([]byte(no)) || alreadyBookedBody([]byte(`not json`)) || alreadyBookedBody(nil) {
		t.Fatal("a 422 or an unreadable body is not already-booked")
	}
}

const collectionStatusSample = `{"status_code":200,"success":true,"message":"data retrieved successfully","data":{"found":true,"net_banking_ref":"PMUAUOWJ7M54Q","total_collected":2711,"items":[
 {"status":"COMPLETED","transaction_id":264534,"transaction_ref":"AL-1","policy_number":"0000000158920","collection_type":"RENEWAL","total_payable":211,"receipt_number":"R-A","receipt_id":2158,"created_at":"2026-11-07T18:37:12+05:30"},
 {"status":"COMPLETED","transaction_id":264543,"transaction_ref":"AL-2","collection_type":"INITIAL","total_payable":2500,"receipt_number":"R-B","receipt_id":2167,"created_at":"2026-11-07T22:24:43+05:30"}]}}`

func TestParseCollectionStatus(t *testing.T) {
	cs, err := apiclient.ParseCollectionStatus([]byte(collectionStatusSample))
	if err != nil || !cs.Found || len(cs.Items) != 2 || cs.Items[0].ReceiptNumber != "R-A" || cs.Items[1].TransactionID != 264543 {
		t.Fatalf("%+v %v", cs, err)
	}
	if _, err := apiclient.ParseCollectionStatus([]byte(`{"success":true,"data":{"items":[]}}`)); err == nil {
		t.Fatal("a body without data.found must be an error, not 'not found'")
	}
	nf, err := apiclient.ParseCollectionStatus([]byte(`{"success":true,"data":{"found":false,"items":[]}}`))
	if err != nil || nf.Found {
		t.Fatalf("%+v %v", nf, err)
	}
}

func TestMergeCollectionStatus(t *testing.T) {
	cs, _ := apiclient.ParseCollectionStatus([]byte(collectionStatusSample))
	items := []map[string]any{
		{"policy_number": "0000000158920", "collection_type": "RENEWAL", "total_payable": 211.0},
		{"proposal_number": "P1", "collection_type": "INITIAL", "total_payable": 2500.0},
	}
	m, over := mergeCollectionStatus(items, dto.StoredAuthorize{Attempts: 3}, cs, 2711)
	if over || !m.Success || m.Attempts != 3 || !m.Items[0].Success || !m.Items[1].Success {
		t.Fatalf("%+v over=%v", m, over)
	}
	if got := dto.BuildAuthorizeSummary(mustJSON(m), true).Items[0].ReceiptNumber; got != "R-A" {
		t.Fatalf("receipt %q", got)
	}
	// Only one of two items booked: partial, the other stays pending.
	m, _ = mergeCollectionStatus(items, dto.StoredAuthorize{}, &apiclient.CollectionStatus{Found: true, Items: cs.Items[:1]}, 2711)
	if m.Success || !m.Items[0].Success || m.Items[1].Success {
		t.Fatalf("%+v", m)
	}
	// IMS holds more than was collected: flagged, never settled.
	if _, over := mergeCollectionStatus(items, dto.StoredAuthorize{}, cs, 211); !over {
		t.Fatal("collections above the amount collected must be flagged")
	}
	// An item already booked consumes its own collection; it is not matched twice.
	same := []map[string]any{{"total_payable": 100.0}, {"total_payable": 100.0}}
	one := &apiclient.CollectionStatus{Found: true, Items: []apiclient.CollectionStatusItem{{Status: "COMPLETED", TotalPayable: 100}}}
	prior := dto.StoredAuthorize{Items: []dto.StoredItem{{Index: 0, Success: true}}}
	if m, _ := mergeCollectionStatus(same, prior, one, 200); m.Success || m.Items[1].Success {
		t.Fatalf("one IMS collection matched two items: %+v", m)
	}
}

func TestIsDefinitiveRejection(t *testing.T) {
	he := func(code int, body string) error {
		return &apiclient.AuthorizeHTTPError{StatusCode: code, Body: []byte(body), Reason: "non-success HTTP status"}
	}
	bad := `{"success":false,"data":{"items":[{"index":0,"status_code":422,"message":"bad product"}]}}`
	dup := `{"success":false,"data":{"items":[{"index":0,"status_code":409,"message":"already paid or reserved by transaction 1"}]}}`
	if !isDefinitiveRejection(he(422, bad)) || !isDefinitiveRejection(he(400, bad)) {
		t.Fatal("400/422 with no 409 is a definitive rejection")
	}
	if isDefinitiveRejection(he(400, dup)) {
		t.Fatal("a 409 body is never a plain rejection")
	}
	for _, code := range []int{401, 403, 404, 408, 429, 500, 502, 503, 504} {
		if isDefinitiveRejection(he(code, bad)) {
			t.Fatalf("%d must not be definitive", code)
		}
	}
	if isDefinitiveRejection(errors.New("context deadline exceeded")) || isDefinitiveRejection(nil) {
		t.Fatal("a transport error or nil is not a rejection")
	}
}

func TestPlanPending(t *testing.T) {
	in := PaymentReconcileInput{ArmAfterSeconds: 3600, MinCheckGapSeconds: 600, MaxChecks: 12}
	cases := []struct {
		name               string
		age, checks, since int64
		wantCheck, wantArm bool
	}{
		{"young, never checked", 700, 0, -1, true, false},
		{"checked a moment ago", 700, 2, 100, false, false},
		{"at the routine cap, not old enough", 700, 12, 700, false, false},
		{"past arm age, cap reached: one more check, arm due", 4000, 12, 700, true, true},
		{"past arm age, checked too recently", 4000, 3, 100, false, true},
		{"old, long since last check", 4000, 3, 5000, true, true},
	}
	for _, c := range cases {
		check, arm := planPending(c.age, c.checks, c.since, in)
		if check != c.wantCheck || arm != c.wantArm {
			t.Errorf("%s: got check=%v arm=%v, want check=%v arm=%v", c.name, check, arm, c.wantCheck, c.wantArm)
		}
	}
}

// The Idempotency-Key identifies ONE ITEM of one payment, so it must be
// identical on every attempt and for every caller (activity or sweep), and
// different for every other item and payment. A key that varied per attempt
// would let a retry of a call that got no answer book the item twice; a key
// shared by two items of one basket would have the second refused as a repeat.
func TestAuthorizeItemIdempotencyKeyIsStablePerItem(t *testing.T) {
	first, err := authorizeItemIdempotencyKey("T1", "I1", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	again, err := authorizeItemIdempotencyKey(" T1 ", "I1", 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first != again {
		t.Errorf("key changed between attempts: %q then %q", first, again)
	}
	if _, perr := uuid.Parse(first); perr != nil {
		t.Errorf("key %q is not a UUID: %v", first, perr)
	}
	seen := map[string]string{first: "T1/I1#0"}
	for _, other := range []struct {
		txn, indent string
		index       int
	}{{"T1", "I1", 1}, {"T1", "I1", 2}, {"T1", "I2", 0}, {"T2", "I1", 0}, {"T1I", "1", 0}} {
		got, oerr := authorizeItemIdempotencyKey(other.txn, other.indent, other.index)
		if oerr != nil {
			t.Fatalf("unexpected error for %v: %v", other, oerr)
		}
		if where, clash := seen[got]; clash {
			t.Errorf("%s/%s#%d got the same key as %s: %q", other.txn, other.indent, other.index, where, got)
		}
		seen[got] = fmt.Sprintf("%s/%s#%d", other.txn, other.indent, other.index)
	}
	if _, err := authorizeItemIdempotencyKey("T1", "", 0); err == nil {
		t.Error("a missing indent_id must be an error, not a key")
	}
	if _, err := authorizeItemIdempotencyKey("T1", "I1", -1); err == nil {
		t.Error("a negative index must be an error, not a key")
	}
}

// Every item carries its own idempotency_key, set by the server (never taken
// from the client), identical to what authorizeItemIdempotencyKey derives for
// that item's position, and different for every item in one basket.
func TestBuildItemsStampsIdempotencyKeyPerItem(t *testing.T) {
	p := authorizeAppParams{
		OfficeID: 21300001,
		AuthorizeItems: []map[string]any{
			renewalItem("A", 100),
			renewalItem("B", 50),
		},
	}
	p.AuthorizeItems[0]["idempotency_key"] = "client-supplied-value"
	items, err := buildAuthorizeItems(p, txnFor(), 150, "T1", "I1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	seen := map[string]bool{}
	for i, it := range items {
		want, werr := authorizeItemIdempotencyKey("T1", "I1", i)
		if werr != nil {
			t.Fatalf("unexpected error: %v", werr)
		}
		got, _ := it["idempotency_key"].(string)
		if got != want {
			t.Errorf("item %d: idempotency_key = %q, want %q", i, got, want)
		}
		if seen[got] {
			t.Errorf("item %d reuses the key of an earlier item: %q", i, got)
		}
		seen[got] = true
	}

	fp := authorizeAppParams{ProposalNumber: "P1", ProductCategory: "PLI", ProductCode: "1004", OfficeID: 7, CreatedBy: 3}
	first, err := buildAuthorizeItems(fp, txnFor(), 500, "T1", "I1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want, _ := authorizeItemIdempotencyKey("T1", "I1", 0)
	if got, _ := first[0]["idempotency_key"].(string); got != want {
		t.Errorf("first premium: idempotency_key = %q, want %q", got, want)
	}
}

func TestWithRequestUserID(t *testing.T) {
	key := constants.RequestUserIDContextKey
	if got, _ := withRequestUserID(context.Background(), map[string]any{"created_by": " 10036042 "}).Value(key).(string); got != "10036042" {
		t.Fatalf("got %q, want 10036042", got)
	}
	if got, _ := withRequestUserID(context.Background(), map[string]any{"created_by": float64(7)}).Value(key).(string); got != "7" {
		t.Fatalf("numeric created_by: got %q, want 7", got)
	}
	for _, it := range []map[string]any{{"policy_number": "A"}, {"created_by": ""}, {"created_by": "0"}} {
		if got := withRequestUserID(context.Background(), it).Value(key); got != nil {
			t.Fatalf("no usable created_by must leave the context unchanged, got %v for %v", got, it)
		}
	}
}

// Both item builders must yield a created_by, because the client sends it as
// x-user-id and refuses the call without it (API Security SOP 3.6).
func TestBuildItems_HeaderIDFromCreatedBy(t *testing.T) {
	key := constants.RequestUserIDContextKey
	txn := &domain.PaymentTransaction{FacilityID: "OFF9"}

	first, err := buildAuthorizeItems(authorizeAppParams{ProposalNumber: "P1", ProductCategory: "PLI", ProductCode: 1004, OfficeID: 7, CreatedBy: 3}, txn, 500, "T1", "I1")
	if err != nil || len(first) != 1 {
		t.Fatalf("first premium: err=%v items=%v", err, first)
	}
	if got, _ := withRequestUserID(context.Background(), first[0]).Value(key).(string); got != "3" {
		t.Fatalf("first premium: header id = %q, want 3", got)
	}

	listed, err := buildAuthorizeItems(authorizeAppParams{AuthorizeItems: []map[string]any{renewalItem("A", 100)}}, txn, 100, "T1", "I1")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := withRequestUserID(context.Background(), listed[0]).Value(key).(string); got != "10036042" {
		t.Fatalf("authorize_items: header id = %q, want 10036042", got)
	}
	if _, has := listed[0]["user_id"]; has {
		t.Fatal("no user_id field is added to the body")
	}
}
