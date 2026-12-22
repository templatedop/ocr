package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"gitlab.cept.gov.in/it-2.0-common/n-api-server/util/constants"

	apiclient "customer-service/client"
	"customer-service/core/domain"
	"customer-service/core/dto"
)

// authorizeAmountTolerance is how far the sum of the items' total_payable may
// sit from the amount PMTGW collected before the authorize call is refused.
const authorizeAmountTolerance = 0.01

// maxNetBankingRefLen is the width of beimscollections' net_banking_ref column
// (varchar(50)); a longer value would be refused or truncated, and a truncated
// reference can no longer be looked up.
const maxNetBankingRefLen = 50

// netBankingRef is the reference sent to beimscollections for a payment:
// "<transaction_id>-<indent_id>". The pair, not the indent id alone, identifies
// the payment, and the status lookup must use the same value.
func netBankingRef(transactionID, indentID string) (string, error) {
	t, i := strings.TrimSpace(transactionID), strings.TrimSpace(indentID)
	if t == "" || i == "" {
		return "", fmt.Errorf("net_banking_ref needs both transaction_id and indent_id")
	}
	ref := t + "-" + i
	if len(ref) > maxNetBankingRefLen {
		return "", fmt.Errorf("net_banking_ref %q is %d characters; beimscollections allows %d", ref, len(ref), maxNetBankingRefLen)
	}
	return ref, nil
}

// authorizeKeyNamespace names the Idempotency-Key space for
// /v1/collections/authorize. Fixed forever: changing it would give every
// payment a new key and defeat the guarantee below.
var authorizeKeyNamespace = uuid.MustParse("6f9e5b2a-7c41-4d3e-9a18-5b0c2d8e47f1")

// authorizeItemIdempotencyKey is the Idempotency-Key for ONE collection item: a
// UUID (v5) derived from the payment's identity and the item's position,
// "<transaction_id>-<indent_id>#<index>". beimscollections keys idempotency per
// item, so each item is sent in its own request under its own key.
//
// index is the item's place in the full item list, which is rebuilt in the same
// order from app_params.authorize_items on every attempt, so the key is the same
// on every attempt, in every pod and from the reconciliation sweep, and
// different for every other item and payment. It must never include the attempt
// number: a retry after a call that got no answer would then arrive under a new
// key and could book the item a second time. The policy number is not used: a
// renewal and a loan repayment on the same policy are two items in one basket.
func authorizeItemIdempotencyKey(transactionID, indentID string, index int) (string, error) {
	t, i := strings.TrimSpace(transactionID), strings.TrimSpace(indentID)
	if t == "" || i == "" {
		return "", fmt.Errorf("authorize Idempotency-Key needs both transaction_id and indent_id")
	}
	if index < 0 {
		return "", fmt.Errorf("authorize Idempotency-Key needs the item's index, got %d", index)
	}
	return uuid.NewSHA1(authorizeKeyNamespace, []byte(fmt.Sprintf("%s-%s#%d", t, i, index))).String(), nil
}

// buildAuthorizeItems returns the items to send to beimscollections.
//
// Renewal and loan payments carry their own items in app_params.authorize_items
// (the frontend builds them with the verified item shape before the indent is
// raised); the first premium has none and gets the single INITIAL item built
// from the proposal fields. For supplied items the server owns every field that
// ties the collection to THIS payment — payment_method, net_banking_ref (the
// PMTGW indent id), and the office when the client left it blank — and the sum
// of total_payable must equal what PMTGW collected, so a client cannot book a
// collection for more or less than was actually paid.
func buildAuthorizeItems(p authorizeAppParams, txn *domain.PaymentTransaction, amount float64, transactionID, indentID string) ([]map[string]any, error) {
	netRef, err := netBankingRef(transactionID, indentID)
	if err != nil {
		return nil, err
	}
	if len(p.AuthorizeItems) == 0 {
		// The first premium is identified by its proposal; without these two
		// values beimscollections would be asked to book a collection against
		// nothing, and the row could never be fixed by retrying.
		if strings.TrimSpace(p.ProposalNumber) == "" || strings.TrimSpace(p.ProductCategory) == "" {
			return nil, fmt.Errorf("app_params must carry proposal_number and product_category (or authorize_items) to authorize this payment")
		}
		// beimscollections refuses an INITIAL item without product_code (422), and
		// retrying the same row cannot supply it, so it is checked here.
		pc, ok := toFloat(p.ProductCode)
		if !ok || pc <= 0 || pc != math.Trunc(pc) || pc > math.MaxInt32 {
			return nil, fmt.Errorf("app_params must carry a numeric product_code (or authorize_items) to authorize this payment")
		}
		req := apiclient.NewAuthorizeCollectionRequest(
			p.ProposalNumber, amount, p.OfficeID, p.CreatedBy,
			p.ProductCategory, int(pc), p.PolicyType, transactionID,
		)
		b, err := json.Marshal(req)
		if err != nil {
			return nil, fmt.Errorf("marshal first-premium authorize item: %w", err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("decode first-premium authorize item: %w", err)
		}
		// beimscollections refuses an ONLINE item without net_banking_ref
		// ("net_banking_ref is required when payment_method is ONLINE"). The
		// request struct does not model it, so it is set here exactly as the
		// authorize_items path does: the PMTGW indent id ties the collection to
		// this payment.
		m["net_banking_ref"] = netRef
		m["net_banking_bank"] = "SBI"
		if ho := resolveIssueHOID(p.IssueHOID); ho > 0 {
			m["issue_ho_id"] = ho
		}
		// beimscollections keys idempotency per item, by the item's own
		// idempotency_key. A first premium is always a single item, so index 0.
		key, keyErr := authorizeItemIdempotencyKey(transactionID, indentID, 0)
		if keyErr != nil {
			return nil, keyErr
		}
		m["idempotency_key"] = key
		return []map[string]any{m}, nil
	}

	items := make([]map[string]any, 0, len(p.AuthorizeItems))
	var total float64
	for i, src := range p.AuthorizeItems {
		it := make(map[string]any, len(src)+4)
		for k, v := range src {
			it[k] = v
		}
		it["payment_method"] = "ONLINE"
		it["net_banking_ref"] = netRef
		// beimscollections keys idempotency per item: every item carries its own
		// idempotency_key, the same on every attempt (authorizeItemIdempotencyKey),
		// so an item it has already booked is recognised however often it is
		// retried. Whatever the client sent under this name is replaced.
		key, keyErr := authorizeItemIdempotencyKey(transactionID, indentID, i)
		if keyErr != nil {
			return nil, keyErr
		}
		it["idempotency_key"] = key
		// beimscollections binds product_code as int32 and refuses a string for
		// the whole batch ("expected 'int32' got 'string'"). The renewal item
		// builder in the frontend still sends it as a string, so a numeric one is
		// converted here, where the collections contract is enforced.
		if s, ok := it["product_code"].(string); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
				it["product_code"] = n
			}
		}
		if blankAny(it["channel_code"]) {
			it["channel_code"] = "CP"
		}
		if blankAny(it["net_banking_bank"]) {
			it["net_banking_bank"] = "SBI"
		}
		if blankAny(it["office_id"]) {
			it["office_id"] = txn.FacilityID
		}
		if blankAny(it["circle_office_id"]) {
			it["circle_office_id"] = txn.FacilityID
		}
		// beimscollections binds issue_ho_id as a positive integer and refuses a CP
		// authorize without it. It is captured by the frontend only: the item's own
		// issue_ho_id, else app_params.issue_ho_id. Never derived from office_id or
		// facility_id. A numeric string is converted.
		if ho := resolveIssueHOID(it["issue_ho_id"], p.IssueHOID); ho > 0 {
			it["issue_ho_id"] = ho
		}
		f, ok := toFloat(it["total_payable"])
		if !ok {
			return nil, fmt.Errorf("authorize_items[%d] has no numeric total_payable", i)
		}
		total += f
		if err := normalizeAndValidateAuthorizeItem(i, it); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	if math.Abs(total-amount) > authorizeAmountTolerance {
		return nil, fmt.Errorf("authorize_items total_payable %.2f does not match the amount collected %.2f", total, amount)
	}
	return items, nil
}

// resolveIssueHOID returns the first candidate that is a positive whole number
// (number or numeric string), or 0 when none is, in which case issue_ho_id is
// left out. Candidates are only values the frontend sent as issue_ho_id.
func resolveIssueHOID(candidates ...any) int {
	for _, c := range candidates {
		if n, ok := wholeNumber(c); ok && n > 0 {
			return n
		}
	}
	return 0
}

func blankAny(v any) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s) == ""
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}

// itemLabel names an item in the stored response: the policy number for a
// renewal or loan item, the proposal number for the first premium.
func itemLabel(it map[string]any) string {
	for _, k := range []string{"policy_number", "proposal_number"} {
		if s, ok := it[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// pendingAuthorizeIndexes lists the items not yet recorded by an earlier
// attempt. A retry sends only these, so a policy already booked is never
// booked twice.
func pendingAuthorizeIndexes(n int, prior dto.StoredAuthorize) []int {
	done := make(map[int]bool, len(prior.Items))
	for _, it := range prior.Items {
		if it.Success {
			done[it.Index] = true
		}
	}
	pending := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if !done[i] {
			pending = append(pending, i)
		}
	}
	return pending
}

// applyAuthorizeOutcome folds one beimscollections response into the stored
// record. res.Items[].Index is a position in the request that was sent, which
// held only the pending items, so it is mapped back through pending to the
// item's place in the full list. Items the response did not answer for stay
// unrecorded.
func applyAuthorizeOutcome(prior dto.StoredAuthorize, items []map[string]any, pending []int, res *apiclient.AuthorizeResult, attempt int) dto.StoredAuthorize {
	stored := dto.StoredAuthorize{Attempts: attempt, Items: make([]dto.StoredItem, len(items))}
	for i := range items {
		stored.Items[i] = dto.StoredItem{Index: i, PolicyNumber: itemLabel(items[i]), Error: "not attempted"}
	}
	for _, it := range prior.Items {
		if it.Success && it.Index >= 0 && it.Index < len(stored.Items) {
			stored.Items[it.Index] = it
		}
	}

	if len(res.Items) == 0 {
		// No per-item breakdown: the envelope's success stands for every item
		// that was sent, and the whole body is the item's data.
		for _, idx := range pending {
			stored.Items[idx] = dto.StoredItem{Index: idx, PolicyNumber: itemLabel(items[idx]), Success: true, Data: res.Raw}
		}
	} else {
		answered := make(map[int]bool, len(res.Items))
		for _, oc := range res.Items {
			if oc.Index < 0 || oc.Index >= len(pending) {
				continue
			}
			idx := pending[oc.Index]
			answered[idx] = true
			stored.Items[idx] = dto.StoredItem{
				Index: idx, PolicyNumber: itemLabel(items[idx]),
				Success: oc.Success, Data: oc.Data, Error: oc.Error,
			}
		}
		for _, idx := range pending {
			if !answered[idx] {
				stored.Items[idx].Error = "no response for this item"
			}
		}
	}

	stored.Success = true
	for _, it := range stored.Items {
		if !it.Success {
			stored.Success = false
			break
		}
	}
	if json.Valid(res.Raw) {
		stored.LastResponse = res.Raw
	}
	return stored
}

// foldItemOutcome folds the answer for ONE item into the running record, leaving
// every other item as it stands. applyAuthorizeOutcome carries over only the
// items the prior record had BOOKED, which is right for one batched call but
// would wipe the reason of an item this same attempt has already been refused
// for, so those are restored here. answeredHere holds the items already answered
// in this attempt.
func foldItemOutcome(running dto.StoredAuthorize, items []map[string]any, idx int, res *apiclient.AuthorizeResult, attempt int, answeredHere map[int]bool) dto.StoredAuthorize {
	stored := applyAuthorizeOutcome(running, items, []int{idx}, res, attempt)
	for _, it := range running.Items {
		if !it.Success && it.Index != idx && answeredHere[it.Index] &&
			it.Index >= 0 && it.Index < len(stored.Items) {
			stored.Items[it.Index] = it
		}
	}
	stored.Success = true
	for _, it := range stored.Items {
		if !it.Success {
			stored.Success = false
			break
		}
	}
	return stored
}

// failedAuthorizeRecord builds the record stored when a call produced no usable
// answer — transport error, non-2xx, unreadable body. Items already recorded by
// earlier attempts are kept; the body IMS returned, if any, is kept verbatim.
func failedAuthorizeRecord(prior dto.StoredAuthorize, nItems, attempt int, callErr error) dto.StoredAuthorize {
	stored := prior
	stored.Success = false
	stored.LastError = callErr.Error()
	var he *apiclient.AuthorizeHTTPError
	if errors.As(callErr, &he) {
		stored.Attempts = attempt
	} else {
		// No answer from IMS: the request may or may not have been booked. Keep
		// the attempt number so the next try sends the SAME Idempotency-Key and
		// IMS can dedupe it, and count the failure separately.
		stored.Attempts = prior.Attempts
		stored.TransportFailures = prior.TransportFailures + 1
	}
	if len(stored.Items) < nItems {
		for i := len(stored.Items); i < nItems; i++ {
			stored.Items = append(stored.Items, dto.StoredItem{Index: i, Error: "not attempted"})
		}
	}
	if he != nil && len(he.Body) > 0 {
		if json.Valid(he.Body) {
			stored.LastResponse = json.RawMessage(he.Body)
		} else if b, err := json.Marshal(string(he.Body)); err == nil {
			stored.LastResponse = b
		}
	}
	return stored
}

// mockAuthorizeResult stands in for beimscollections when
// beimscollections.mock is true (imstest / local runs with no reachable IMS).
// It answers per item, in the same shape as the real API, so everything after
// the call — persistence, retry, the status-check block — is exercised for real.
func mockAuthorizeResult(transactionID string, sent []map[string]any) *apiclient.AuthorizeResult {
	type mockItem struct {
		Index   int            `json:"index"`
		Success bool           `json:"success"`
		Data    map[string]any `json:"data"`
	}
	mi := make([]mockItem, len(sent))
	outcomes := make([]apiclient.AuthorizeItemOutcome, len(sent))
	for i := range sent {
		d := map[string]any{"receipt_number": fmt.Sprintf("MOCK-%s-%d", transactionID, i), "status": "MOCK"}
		mi[i] = mockItem{Index: i, Success: true, Data: d}
		db, _ := json.Marshal(d)
		outcomes[i] = apiclient.AuthorizeItemOutcome{Index: i, Success: true, Data: db}
	}
	raw, _ := json.Marshal(map[string]any{
		"success": true, "message": "imstest: authorize collection mocked", "mock": true,
		"success_count": len(sent), "failure_count": 0, "items": mi,
	})
	return &apiclient.AuthorizeResult{StatusCode: 200, Raw: raw, Success: true, Message: "mocked", Items: outcomes}
}

// alreadyBookedBody reports whether a beimscollections error body carries a
// per-item 409. IMS answers a payment whose policy coverage is already paid or
// reserved with HTTP 400 and, per item, status_code 409 ("Policy coverage is
// already paid or reserved by transaction N"). That means an earlier request
// was processed, so it is never a plain failure to retry and never grounds for a
// refund: the payment may already be booked. Reads the three shapes
// ParseAuthorizeResponse accepts.
func alreadyBookedBody(body []byte) bool {
	type item struct {
		StatusCode int `json:"status_code"`
	}
	var arr []item
	if json.Unmarshal(body, &arr) == nil {
		for _, it := range arr {
			if it.StatusCode == 409 {
				return true
			}
		}
		return false
	}
	var env struct {
		Items []item `json:"items"`
		Data  struct {
			Items []item `json:"items"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &env) != nil {
		return false
	}
	for _, it := range append(env.Items, env.Data.Items...) {
		if it.StatusCode == 409 {
			return true
		}
	}
	return false
}

// mergeCollectionStatus folds the collections IMS already holds for this payment
// into the stored record. Items already recorded as booked keep their place and
// consume their matching IMS collection first, so one IMS collection is never
// matched to two of our items. Each remaining item takes the first unused
// COMPLETED collection with the same total_payable (and the same policy_number /
// collection_type when both sides carry one). over is true when the COMPLETED
// collections add up to more than the amount collected: that is never settled
// automatically.
func mergeCollectionStatus(items []map[string]any, prior dto.StoredAuthorize, cs *apiclient.CollectionStatus, amount float64) (merged dto.StoredAuthorize, over bool) {
	merged = prior
	merged.Items = make([]dto.StoredItem, len(items))
	for i := range items {
		merged.Items[i] = dto.StoredItem{Index: i, PolicyNumber: itemLabel(items[i]), Error: "not attempted"}
	}
	for _, it := range prior.Items {
		if it.Index >= 0 && it.Index < len(merged.Items) && (it.Success || it.Error != "") {
			merged.Items[it.Index] = it
		}
	}

	var completed []apiclient.CollectionStatusItem
	var sum float64
	for _, ci := range cs.Items {
		if strings.EqualFold(strings.TrimSpace(ci.Status), "COMPLETED") {
			completed = append(completed, ci)
			sum += ci.TotalPayable
		}
	}
	over = sum > amount+authorizeAmountTolerance

	used := make([]bool, len(completed))
	take := func(i int) int {
		want, ok := toFloat(items[i]["total_payable"])
		if !ok {
			return -1
		}
		policy, _ := items[i]["policy_number"].(string)
		ctype, _ := items[i]["collection_type"].(string)
		for k, ci := range completed {
			if used[k] || math.Abs(ci.TotalPayable-want) > authorizeAmountTolerance {
				continue
			}
			if policy != "" && ci.PolicyNumber != "" && policy != ci.PolicyNumber {
				continue
			}
			if ctype != "" && ci.CollectionType != "" && !strings.EqualFold(ctype, ci.CollectionType) {
				continue
			}
			used[k] = true
			return k
		}
		return -1
	}
	for i := range items {
		if merged.Items[i].Success {
			take(i)
		}
	}
	for i := range items {
		if merged.Items[i].Success {
			continue
		}
		if k := take(i); k >= 0 {
			merged.Items[i] = dto.StoredItem{Index: i, PolicyNumber: itemLabel(items[i]), Success: true, Data: completed[k].Raw}
		}
	}
	merged.Success = true
	for _, it := range merged.Items {
		if !it.Success {
			merged.Success = false
			break
		}
	}
	return merged, over
}

// defaultRejectStatuses are the per-item status codes that mean "this item can
// never be booked as sent" when pmtgw.authorize.rejectstatuses is unset. 404
// ("Policy ... not found") is deliberately not here: decided 2026-11-12, a 404 is
// retried up to pmtgw.authorize.maxattempts (6) times and only then refunded,
// because the policy may become visible shortly after.
var defaultRejectStatuses = []int{400, 422}

// parseRejectStatuses reads "400,422" into its codes, ignoring blanks and
// anything that is not a 4xx number. An empty result means "use the default".
func parseRejectStatuses(csv string) []int {
	var out []int
	for _, p := range strings.Split(csv, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 400 || n > 499 || n == 409 {
			continue
		}
		out = append(out, n)
	}
	return out
}

// itemStatusCode reads status_code from what beimscollections returned for one
// item. 0 when the item has no answer or no status_code.
func itemStatusCode(data json.RawMessage) int {
	if len(data) == 0 {
		return 0
	}
	var v struct {
		StatusCode int `json:"status_code"`
	}
	if json.Unmarshal(data, &v) != nil {
		return 0
	}
	return v.StatusCode
}

// itemRefusals classifies the items still not booked after an answer that
// carried a per-item breakdown (beimscollections can answer HTTP 2xx and refuse
// items individually, so the HTTP status alone says nothing).
//
//	duplicate  - at least one unbooked item was answered 409 ("already paid or
//	             reserved"): the booking may be ours, so it must be looked up or
//	             held, never retried with a new key and never refunded blindly.
//	definitive - every unbooked item was answered with a status in final and none
//	             with 409: the same request can never succeed, so retrying only
//	             delays the refund.
//
// An unbooked item with no status (not attempted, no response) or with any other
// status makes the answer neither: it follows the ordinary attempt limit.
func itemRefusals(stored dto.StoredAuthorize, final []int) (duplicate, definitive bool) {
	isFinal := func(code int) bool {
		for _, f := range final {
			if f == code {
				return true
			}
		}
		return false
	}
	unbooked, finals := 0, 0
	for _, it := range stored.Items {
		if it.Success {
			continue
		}
		unbooked++
		switch code := itemStatusCode(it.Data); {
		case code == 409:
			duplicate = true
		case isFinal(code):
			finals++
		}
	}
	return duplicate, !duplicate && unbooked > 0 && finals == unbooked
}

// isDefinitiveRejection reports whether beimscollections refused the request
// itself: HTTP 400 or 422 with no per-item 409. Such an answer means nothing was
// booked by THIS request and the same request can never succeed, so retrying
// only delays the outcome. 401/403 (credentials), 404 (route), 408/429 and every
// 5xx or transport error are NOT definitive: the cause may be transient or the
// booking state unknown.
func isDefinitiveRejection(err error) bool {
	var he *apiclient.AuthorizeHTTPError
	if !errors.As(err, &he) {
		return false
	}
	if he.StatusCode != 400 && he.StatusCode != 422 {
		return false
	}
	return !alreadyBookedBody(he.Body)
}

// withRequestUserID puts the item's created_by on the context under
// constants.RequestUserIDContextKey, where the collections client reads it and
// sends it as x-user-id. beimscollections declares created_by as the user id of
// POST /v1/collections/authorize, and API Security SOP 3.6 requires the header
// to equal it. A Temporal activity has no inbound request, so nothing else puts
// it there. Without a created_by the context is returned unchanged and the
// client refuses the call.
func withRequestUserID(ctx context.Context, item map[string]any) context.Context {
	var uid string
	switch v := item["created_by"].(type) {
	case string:
		uid = strings.TrimSpace(v)
	case float64, int, int64:
		uid = fmt.Sprint(v)
	}
	if uid == "" || uid == "0" {
		return ctx
	}
	return context.WithValue(ctx, constants.RequestUserIDContextKey, uid)
}
