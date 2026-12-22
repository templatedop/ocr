// Package activities — PMTGW payment gateway activities.
//
// Activities served: PaymentIndentWorkflow (CreateIndentActivity) and
// PaymentCallbackWorkflow (PersistCallbackActivity ->
// AuthorizeCollectionActivity). See docs/PMTGW_Backend_Implementation.md §6.
package activities

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	apiclient "customer-service/client"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/repo/postgres"
)

// PaymentActivities bundles the Temporal activities for the PMTGW payment
// gateway journey.
type PaymentActivities struct {
	txnRepo *postgres.PaymentTransactionRepository
	logRepo *postgres.PaymentGatewayAPILogRepository
	pmtgw   *apiclient.PMTGWClient
	collect *apiclient.CollectionsClient
	cfg     *config.Config
}

// NewPaymentActivities creates the activities struct for DI injection.
func NewPaymentActivities(
	txnRepo *postgres.PaymentTransactionRepository,
	logRepo *postgres.PaymentGatewayAPILogRepository,
	pmtgw *apiclient.PMTGWClient,
	collect *apiclient.CollectionsClient,
	cfg *config.Config,
) *PaymentActivities {
	return &PaymentActivities{
		txnRepo: txnRepo,
		logRepo: logRepo,
		pmtgw:   pmtgw,
		collect: collect,
		cfg:     cfg,
	}
}

// ─── CreateIndentActivity ──────────────────────────────────────────────────

// ErrTypeDuplicateTransactionID is the application-error type, and the prefix of
// its message, that CreateIndentActivity returns when the transaction_id is
// already in use. The handler matches the prefix in the error text because the
// workflow wraps the activity error and the type does not survive that.
const ErrTypeDuplicateTransactionID = "DuplicateTransactionID"

// CreateIndentInput is the input for CreateIndentActivity.
type CreateIndentInput struct {
	Request dto.IndentCreateRequest `json:"request"`
}

// CreateIndentResult is the outcome of CreateIndentActivity.
type CreateIndentResult struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
	IndentAmount  string `json:"amount"`
	Status        string `json:"status"`
	// QRString is non-empty only for gateway = SBIDQR (Section 6.3) — DQR has
	// no checkout redirect, the caller renders this as the QR to scan.
	QRString string `json:"qr_string,omitempty"`
}

// CreateIndentActivity inserts an INITIATED row, calls PMTGWClient.CreateIndent,
// then updates the row to CREATED (+ indent_id) or FAILED (+ failure_reason).
// Insert-before-call guarantees every attempt — including ones that never get
// a PG response — has a durable row (§3).
func (a *PaymentActivities) CreateIndentActivity(ctx context.Context, in CreateIndentInput) (*CreateIndentResult, error) {
	req := in.Request

	amount, err := parseAmount(req.Amount)
	if err != nil {
		return nil, fmt.Errorf("invalid amount %q: %w", req.Amount, err)
	}

	appParams, _ := json.Marshal(req.AppParams)
	accountHead, _ := json.Marshal(req.AccountHead)

	txn := &domain.PaymentTransaction{
		ApplicationID:   req.ApplicationID,
		TransactionID:   req.TransactionID,
		TransactionNote: req.TransactionNote,
		FacilityID:      req.FacilityID,
		UserID:          req.UserID,
		AppParams:       appParams,
		ProductID:       req.ProductID,
		AccountHead:     accountHead,
		Platform:        req.Platform,
		Gateway:         req.Gateway,
		PaymentChannel:  req.PaymentChannel,
		PaymentMode:     req.PaymentMode,
		IndentAmount:    amount,
	}
	if req.GSTBreakup != "" {
		txn.GSTBreakup = &req.GSTBreakup
	}
	if req.AuthType != "" {
		txn.AuthType = &req.AuthType
	}
	if req.NetworkAddress != "" {
		txn.NetworkAddress = &req.NetworkAddress
	}
	if req.Pincode != "" {
		txn.GWPincode = &req.Pincode
	}
	// Contact details ride in app_params (they are NOT part of the PMTGW
	// request — the bank rejects non-numeric app param values, and app_params
	// is stripped before the outbound call below). Captured now so the Section
	// 7 refund stream carries the number that was current for THIS payment,
	// which is what a refund SMS must go to even if the customer changes it later.
	if v := appParamString(req.AppParams, "mobile_number"); v != "" {
		// Stored as the plain 10-digit number when it is one, so the refund stream
		// (PG's mobile_number column) never carries +91 or spaces.
		if n := normalizeMobile(v); n != "" {
			v = n
		}
		txn.MobileNumber = &v
	}
	if v := appParamString(req.AppParams, "email_id"); v != "" {
		txn.EmailID = &v
	}
	if req.GatewayParams != nil {
		if req.GatewayParams.Pincode != "" {
			txn.GWPincode = &req.GatewayParams.Pincode
		}
		if req.GatewayParams.CounterNumber != "" {
			txn.GWCounterNumber = &req.GatewayParams.CounterNumber
		}
		if req.GatewayParams.ShiftNumber != "" {
			txn.GWShiftNumber = &req.GatewayParams.ShiftNumber
		}
	}

	// A transaction_id that already has an indent (or already failed) must not
	// get a second row: two rows for one id are what confuse the Kafka stream,
	// which is keyed on it. An INITIATED row with no indent yet is this same
	// request being retried after a crash, so it is reused instead of refused.
	existing, fErr := a.txnRepo.FindByApplicationAndTransactionID(ctx, req.ApplicationID, req.TransactionID)
	if fErr != nil {
		return nil, fmt.Errorf("check existing payment_transaction for %s: %w", req.TransactionID, fErr)
	}
	var rowID int64
	for i := range existing {
		if (existing[i].IndentID != nil && *existing[i].IndentID != "") || existing[i].IndentStatus == postgres.IndentStatusFailed {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("%s: transaction_id %s was already used for application %d", ErrTypeDuplicateTransactionID, req.TransactionID, req.ApplicationID),
				ErrTypeDuplicateTransactionID, nil)
		}
		if rowID == 0 && existing[i].IndentStatus == postgres.IndentStatusInitiated {
			rowID = existing[i].ID
		}
	}
	if rowID == 0 {
		rowID, err = a.txnRepo.InsertInitiated(ctx, txn)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("insert INITIATED payment_transaction for %s: %v", req.TransactionID, err), "InsertInitiatedError", err)
		}
	}

	// app_params is NOT sent to PMTGW. The bank binds app_params as
	// map[string]string and additionally validates every value as numeric:
	// a raw JSON number gives 400 "Binding error: Malformed request", and a
	// non-numeric string gives 422 "invalid value 'PLI' for app param key
	// 'policy_type': must be numeric". Our app_params carry proposal_number,
	// product_category and policy_type, none of which can satisfy that.
	//
	// Sending nothing is safe because app_params is Optional (§1) and the bank
	// never echoes it back — the §3 status-check response's indent_details has
	// no such field. AuthorizeCollectionActivity reads the FULL map back from
	// payment_transaction.app_params, persisted by InsertInitiated above.
	//
	// Decision: strip entirely rather than filter to the numeric-valued subset.
	// That subset is only office_id/created_by, both already held in our own
	// row and typed int64 by authorizeAppParams — filtering would add a rule to
	// keep correct for no gain, and stringifying them to satisfy PMTGW would
	// break that unmarshal. See docs/PMTGW_Backend_Implementation.md §8a.
	pgReq := req
	pgReq.AppParams = nil

	resp, callErr := a.pmtgw.CreateIndent(ctx, pgReq)

	// Insert-only audit log entry regardless of outcome. Non-fatal on error —
	// this is an audit trail, not part of the transactional path. Logs pgReq,
	// not req, so the trail records what actually went on the wire.
	logErr := a.logRepo.InsertJSON(ctx, &req.TransactionID, nil, "INDENT_CREATE", "OUTBOUND", nil, pgReq, resp,
		errMsgPtr(callErr))
	if logErr != nil {
		log.Error(ctx, "CreateIndentActivity: failed to write payment_gateway_api_log for %s: %v", req.TransactionID, logErr)
	}

	if callErr != nil {
		if mErr := a.txnRepo.MarkCreateFailed(ctx, rowID, req.TransactionID, callErr.Error()); mErr != nil {
			log.Error(ctx, "CreateIndentActivity: failed to mark FAILED for %s: %v", req.TransactionID, mErr)
		}
		return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("PMTGW CreateIndent failed for %s: %v", req.TransactionID, callErr), "PMTGWCreateIndentError", callErr)
	}

	// resp.Status is already normalised by the client (CREATED, or
	// SIGNED_QR_GENERATED for DQR).
	var qr *string
	if resp.QRString != "" {
		qr = &resp.QRString
	}
	if err := a.txnRepo.MarkCreated(ctx, rowID, req.TransactionID, resp.IndentID, resp.Status, qr); err != nil {
		// PMTGW has already issued this indent. Retrying would insert another
		// INITIATED row and call PMTGW again, which answers "duplicate
		// Transaction ID" and hides the real failure. Stop here and keep the
		// indent id in the error so the orphan can be reconciled.
		log.Error(ctx, "CreateIndentActivity: PMTGW indent %s issued for %s but the DB write failed (row id %d): %v",
			resp.IndentID, req.TransactionID, rowID, err)
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("indent %s was created at PMTGW for %s but could not be recorded: %v", resp.IndentID, req.TransactionID, err),
			"IndentRecordError", err)
	}

	// qr_string is payment-sensitive (it is the instrument the customer pays
	// against) — log its presence, never its value.
	log.Info(ctx, "CreateIndentActivity: indent created txn=%s indent=%s status=%s qr=%t",
		req.TransactionID, resp.IndentID, resp.Status, resp.QRString != "")
	return &CreateIndentResult{
		TransactionID: req.TransactionID,
		IndentID:      resp.IndentID,
		IndentAmount:  req.Amount,
		Status:        resp.Status,
		QRString:      resp.QRString,
	}, nil
}

// appParamString reads a string value out of the free-form app_params bag.
// Values arrive as any (JSON), so a number written as 9876543210 comes back
// float64 and must not be formatted as "9.87654321e+09".
func appParamString(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	v, ok := params[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(t, 10)
	case json.Number:
		return t.String()
	default:
		return fmt.Sprintf("%v", t)
	}
}

// parseCallbackTime accepts the two timestamp shapes the PMTGW docs use —
// RFC3339 ("2024-01-15T10:32:15Z") and "YYYY-MM-DD HH:MM:SS" — and returns nil
// for anything else so the caller falls back to NOW() rather than storing a
// wrong time confidently.
func parseCallbackTime(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if ts, err := time.Parse(layout, s); err == nil {
			return &ts
		}
	}
	return nil
}

// ─── PersistCallbackActivity ───────────────────────────────────────────────

// PersistCallbackInput is the input for PersistCallbackActivity.
type PersistCallbackInput struct {
	Payload dto.CallbackPayload `json:"payload"`
}

// PersistCallbackResult is the outcome of PersistCallbackActivity.
type PersistCallbackResult struct {
	TransactionID     string `json:"transaction_id"`
	IndentID          string `json:"indent_id"`
	FinalStatus       string `json:"final_status"`
	CallbackAckStatus string `json:"callback_ack_status"`
	CallbackAckTime   string `json:"callback_ack_time"`
}

// PersistCallbackActivity validates + persists an inbound PMTGW callback and
// returns the ack fields. Kept deliberately thin (no App/DB logic beyond the
// upsert itself) per the integration doc's explicit instruction that the
// callback handler must not include heavy processing — the handler calls this
// activity synchronously (fast) and returns the ACK immediately; any further
// processing (AuthorizeCollectionActivity) happens afterward in the workflow.
func (a *PaymentActivities) PersistCallbackActivity(ctx context.Context, in PersistCallbackInput) (*PersistCallbackResult, error) {
	p := in.Payload

	update := postgres.CallbackUpdate{
		FinalStatus: p.FinalStatus,
	}
	if p.SubStatus != "" {
		update.SubStatus = &p.SubStatus
	}
	if p.StatusDescription != "" {
		update.StatusDescription = &p.StatusDescription
	}
	if p.TransactionProcessedAmount != "" {
		if amt, err := parseAmount(p.TransactionProcessedAmount); err == nil {
			update.TransactionProcessedAmount = &amt
		}
	}
	if p.RRN != "" {
		update.RRN = &p.RRN
	}
	if p.ARN != "" {
		update.ARN = &p.ARN
	}
	if p.BankTransactionID != "" {
		update.BankTransactionID = &p.BankTransactionID
	}
	if p.CIN != "" {
		update.CIN = &p.CIN
	}
	// Section 3 fields that used to be dropped — the columns existed but
	// nothing wrote them.
	if p.IndentStatusDetails != "" {
		update.IndentStatusDetails = &p.IndentStatusDetails
	}
	if p.InterimStatus != "" {
		update.InterimStatus = &p.InterimStatus
	}
	if p.Currency != "" {
		update.Currency = &p.Currency
	}
	if p.ReferenceNumber != "" {
		update.ReferenceNumber = &p.ReferenceNumber
	}
	update.TransactionProcessedAt = parseCallbackTime(p.TransactionProcessedAt)
	update.IndentUpdatedAt = parseCallbackTime(p.IndentUpdatedAt)
	if p.FinalStatus == "FAILED" {
		reason := p.StatusDescription
		if reason == "" {
			reason = "Payment failed at the payment service provider"
		}
		update.FailureReason = &reason
	}

	if err := a.txnRepo.UpdateFromCallback(ctx, p.TransactionID, p.IndentID, update); err != nil {
		return nil, fmt.Errorf("persist callback for %s/%s: %w", p.TransactionID, p.IndentID, err)
	}

	if logErr := a.logRepo.InsertJSON(ctx, &p.TransactionID, &p.IndentID, "CALLBACK", "INBOUND", nil, p, nil, nil); logErr != nil {
		log.Error(ctx, "PersistCallbackActivity: failed to write payment_gateway_api_log for %s: %v", p.TransactionID, logErr)
	}

	now := time.Now().Format(time.RFC3339)
	log.Info(ctx, "PersistCallbackActivity: callback persisted txn=%s indent=%s final_status=%s", p.TransactionID, p.IndentID, p.FinalStatus)
	return &PersistCallbackResult{
		TransactionID:     p.TransactionID,
		IndentID:          p.IndentID,
		FinalStatus:       p.FinalStatus,
		CallbackAckStatus: "ACK",
		CallbackAckTime:   now,
	}, nil
}

// ─── AuthorizeCollectionActivity ───────────────────────────────────────────

// AuthorizeCollectionInput is the input for AuthorizeCollectionActivity. The
// rest of the beimscollections payload (proposal_number, product_category,
// office_id, created_by) is resolved from the payment_transaction row's
// app_params — captured at indent-creation time, see the frontend doc's
// Payment Step section for where the frontend puts these values when it
// builds the indent payload.
type AuthorizeCollectionInput struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
}

// authorizeAppParams is the subset of payment_transaction.app_params
// AuthorizeCollectionActivity needs. The frontend's indent-create payload
// (§2.1 of the frontend doc) must include these keys in app_params so the
// callback-driven authorize call has the same context the CASH path's
// authorizeInitialCollection already resolves client-side.
type authorizeAppParams struct {
	ProposalNumber  string `json:"proposal_number"`
	OfficeID        int64  `json:"office_id,omitempty"`
	CreatedBy       int64  `json:"created_by,omitempty"`
	ProductCategory string `json:"product_category"`
	PolicyType      string `json:"policy_type,omitempty"`
	// ProductCode arrives as a number or a numeric string (the wizard keeps it
	// as a select value); buildAuthorizeItems converts it to the int32 IMS binds.
	ProductCode any `json:"product_code,omitempty"`

	// IssueHOID is the proposal's CPC office id, captured by the customer portal
	// and sent as app_params.issue_ho_id. beimscollections refuses a CP authorize
	// without a positive issue_ho_id (400, since 2026-10-27). This service never
	// derives it from office_id or facility_id.
	IssueHOID any `json:"issue_ho_id,omitempty"`

	// AuthorizeItems are the collection items for a renewal or loan payment,
	// built by the frontend before the indent is raised. Absent for the first
	// premium, which is built from the proposal fields above.
	AuthorizeItems []map[string]any `json:"authorize_items,omitempty"`
}

// AuthorizeCollectionResult is the outcome of AuthorizeCollectionActivity.
type AuthorizeCollectionResult struct {
	TransactionID string `json:"transaction_id"`
	Authorized    bool   `json:"authorized"`
	AlreadyDone   bool   `json:"already_done"`
}

// AuthorizeCollectionActivity POSTs beimscollections/v1/collections/authorize
// with payment_method=ONLINE once PMTGW confirms final_status = SUCCESS —
// through the callback, or through the live status check when no callback ever
// arrived.
//
// ClaimAuthorize is what makes that safe from either direction: it takes the row
// only when authorize_success is still FALSE and no live claim is held, so a
// retried activity, a redelivered callback and a status-check-triggered run all
// converge on exactly one outbound authorize (§9, migration 042).
func (a *PaymentActivities) AuthorizeCollectionActivity(ctx context.Context, in AuthorizeCollectionInput) (*AuthorizeCollectionResult, error) {
	// Recorded on the row so a claim that never resolves points at the execution
	// that stalled. Empty outside a workflow (a unit test calling the activity
	// directly), which nullableStr stores as NULL rather than "".
	var workflowID string
	if activity.IsActivity(ctx) {
		workflowID = activity.GetInfo(ctx).WorkflowExecution.ID
	}

	maxAttempts := a.authorizeMaxAttempts()

	claimed, err := a.txnRepo.ClaimAuthorize(ctx, in.TransactionID, in.IndentID, workflowID)
	if err != nil {
		return nil, fmt.Errorf("claim authorize for %s/%s: %w", in.TransactionID, in.IndentID, err)
	}
	if !claimed {
		// beimscollections already said yes for this transaction, another
		// execution holds a claim that is not yet stale, or the row's stored
		// final_status is not SUCCESS (PENDING / FAILED). All mean this
		// invocation must not call out — a collection authorized twice, or
		// authorized for money not confirmed received, is what this guard
		// exists to prevent.
		log.Info(ctx, "AuthorizeCollectionActivity: %s/%s not claimable (already authorized, claim held elsewhere, or final_status not SUCCESS) — skipping authorize", in.TransactionID, in.IndentID)
		return &AuthorizeCollectionResult{TransactionID: in.TransactionID, Authorized: false, AlreadyDone: true}, nil
	}

	txn, err := a.txnRepo.GetByCompositeKey(ctx, in.TransactionID, in.IndentID)
	if err != nil {
		return nil, fmt.Errorf("load payment_transaction for %s/%s: %w", in.TransactionID, in.IndentID, err)
	}

	var ctxParams authorizeAppParams
	if len(txn.AppParams) > 0 {
		if uErr := json.Unmarshal(txn.AppParams, &ctxParams); uErr != nil {
			log.Error(ctx, "AuthorizeCollectionActivity: failed to parse app_params for %s/%s: %v", in.TransactionID, in.IndentID, uErr)
		}
	}

	amount := txn.IndentAmount
	if txn.TransactionProcessedAmount != nil && *txn.TransactionProcessedAmount > 0 {
		amount = *txn.TransactionProcessedAmount
	}

	items, buildErr := buildAuthorizeItems(ctxParams, txn, amount, in.TransactionID, in.IndentID)
	if buildErr != nil {
		// The row itself cannot yield a valid collection (missing or
		// inconsistent items): retrying the same row cannot fix that, so the
		// failure is recorded and the activity stops instead of being retried.
		log.Error(ctx, "AuthorizeCollectionActivity: cannot build authorize items for %s/%s: %v", in.TransactionID, in.IndentID, buildErr)
		if a.refundOnReject() {
			// Nothing was sent, so the payment can never be booked from this row:
			// refund it now instead of leaving a paid customer with neither a
			// booking nor a refund. Built from the stored record with only the
			// error changed: no request went out, so no attempt or transport
			// failure is counted (a transport failure would stop the refund).
			priorStored, _ := dto.ParseStoredAuthorize(txn.AuthorizeResponse)
			priorStored.Success = false
			priorStored.LastError = buildErr.Error()
			why := buildErr.Error()
			if len(why) > 120 {
				why = why[:120]
			}
			return nil, a.exhaustAuthorize(ctx, in, nil, priorStored, amount, "collection items cannot be built: "+why)
		}
		a.recordAuthorizeFailure(ctx, in, dto.StoredAuthorize{}, 0, buildErr)
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("build authorize items for %s/%s: %v", in.TransactionID, in.IndentID, buildErr), "AuthorizeItemsInvalid", buildErr)
	}

	// Items an earlier attempt already recorded are never sent again: a retry
	// after a partial success books only what is still outstanding.
	prior, _ := dto.ParseStoredAuthorize(txn.AuthorizeResponse)
	pending := pendingAuthorizeIndexes(len(items), prior)
	attempt := prior.Attempts + 1

	// When an earlier request may have reached beimscollections, ask it what it
	// holds for this payment BEFORE sending, retrying or refunding anything. A
	// lookup that fails leaves the state unknown, so nothing is sent or refunded.
	if a.statusLookupEnabled() && (prior.Attempts > 0 || prior.TransportFailures > 0) {
		merged, found, over, lerr := a.lookupAndMerge(ctx, in, items, prior, amount)
		if lerr != nil {
			a.releaseClaim(ctx, in, prior)
			return nil, fmt.Errorf("collections status lookup for %s/%s: %w", in.TransactionID, in.IndentID, lerr)
		}
		if over {
			return nil, a.holdForReconciliation(ctx, in, prior, errors.New("collections already hold more than the amount collected"))
		}
		if found {
			prior = merged
			pending = pendingAuthorizeIndexes(len(items), prior)
		}
	}

	// Booking is allowed only inside the window that starts when the indent was
	// created. Past it nothing is sent, whatever PMTGW says now: the payment is
	// refunded, never booked late. Items already booked are kept (exhaustAuthorize
	// refunds only the rest).
	if len(pending) > 0 && bookingWindowElapsed(txn, a.bookingWindow(), time.Now()) {
		return nil, a.exhaustAuthorize(ctx, in, items, prior, amount, fmt.Sprintf("booking window of %s elapsed", a.bookingWindow()))
	}

	// Attempts already used up (a row that failed before this limit existed, or a
	// new workflow started for it): do not call beimscollections again, refund.
	if len(pending) > 0 && prior.Attempts >= maxAttempts {
		return nil, a.exhaustAuthorize(ctx, in, items, prior, amount, fmt.Sprintf("%d attempts used", maxAttempts))
	}

	if len(pending) == 0 {
		prior.Success = true
		rawDone, _ := json.Marshal(prior)
		if err := a.txnRepo.MarkAuthorizeDone(ctx, in.TransactionID, in.IndentID, string(rawDone)); err != nil {
			return nil, fmt.Errorf("mark authorize done for %s/%s: %w", in.TransactionID, in.IndentID, err)
		}
		return &AuthorizeCollectionResult{TransactionID: in.TransactionID, Authorized: true}, nil
	}
	var stored dto.StoredAuthorize
	if a.cfg.GetBool("beimscollections.mock") {
		// imstest / local runs with no reachable beimscollections. Off by default:
		// the live call is the behaviour, this is the exception.
		send := make([]map[string]any, 0, len(pending))
		for _, idx := range pending {
			send = append(send, items[idx])
		}
		log.Info(ctx, "AuthorizeCollectionActivity: beimscollections.mock=true — mocking authorize for %s/%s", in.TransactionID, in.IndentID)
		stored = applyAuthorizeOutcome(prior, items, pending, mockAuthorizeResult(in.TransactionID, send), attempt)
	} else {
		// beimscollections keys idempotency PER ITEM, so every outstanding item is
		// sent in its own request under its own key (authorizeItemIdempotencyKey),
		// unchanged across attempts: a request it has already booked is recognised
		// however often it is retried, and a 409 or a refusal is attributed to the
		// one policy it concerns instead of the whole basket. The loop stops at the
		// first item that produces no usable answer; the items already booked are
		// recorded, and the next attempt resends only what is still outstanding.
		running := prior
		answeredHere := make(map[int]bool, len(pending))
		for _, idx := range pending {
			idemKey, keyErr := authorizeItemIdempotencyKey(in.TransactionID, in.IndentID, idx)
			if keyErr != nil {
				a.releaseClaim(ctx, in, running)
				return nil, keyErr
			}
			one, callErr := a.collect.AuthorizeItems(withRequestUserID(ctx, items[idx]), []map[string]any{items[idx]}, idemKey)
			if callErr != nil {
				if a.isDuplicateKeyError(callErr) {
					// 409: the coverage for that month is already paid or reserved, or this
					// key was used before. Whether that is our own booking is decided only
					// by the net_banking_ref lookup.
					return a.resolveDuplicate(ctx, in, items, running, amount, callErr)
				}
				rec := a.recordAuthorizeFailure(ctx, in, running, attempt, callErr)
				// Only an answer from IMS counts as an attempt. A transport failure
				// leaves the booking state unknown, so it is retried (same key) and
				// never turned into a refund here.
				if a.refundOnReject() && isDefinitiveRejection(callErr) {
					// IMS refused the request itself (400/422): nothing was booked and the
					// same request can never succeed, so stop and refund now.
					log.Error(ctx, "AuthorizeCollectionActivity: %s/%s item %d rejected by beimscollections: %v", in.TransactionID, in.IndentID, idx, callErr)
					return nil, a.exhaustAuthorize(ctx, in, items, rec, amount, "rejected by beimscollections")
				}
				if rec.Attempts >= maxAttempts && rec.Attempts > prior.Attempts {
					return nil, a.exhaustAuthorize(ctx, in, items, rec, amount, fmt.Sprintf("%d attempts used", maxAttempts))
				}
				return nil, fmt.Errorf("authorize collection item %d for %s/%s: %w", idx, in.TransactionID, in.IndentID, callErr)
			}
			running = foldItemOutcome(running, items, idx, one, attempt, answeredHere)
			answeredHere[idx] = true
		}
		stored = running
	}

	rawStored, _ := json.Marshal(stored)

	if !stored.Success {
		// beimscollections can answer HTTP 2xx and refuse items one by one, so the
		// per-item status codes decide here what the HTTP status decides above.
		duplicate, definitive := itemRefusals(stored, a.rejectStatuses())
		if duplicate {
			// An item is "already paid or reserved" (409). Whether that is our own
			// booking is decided only by the net_banking_ref lookup.
			return a.resolveDuplicate(ctx, in, items, stored, amount, errors.New("beimscollections answered an item 409 (already paid or reserved)"))
		}
		if definitive && a.refundOnReject() {
			// Every outstanding item was refused for good (400/422): stop and refund
			// now. Items booked earlier are kept; only the rest is refunded.
			log.Error(ctx, "AuthorizeCollectionActivity: %s/%s items rejected by beimscollections: %s", in.TransactionID, in.IndentID, string(rawStored))
			return nil, a.exhaustAuthorize(ctx, in, items, stored, amount, "rejected by beimscollections")
		}
		if stored.Attempts >= maxAttempts {
			return nil, a.exhaustAuthorize(ctx, in, items, stored, amount, fmt.Sprintf("%d attempts used", maxAttempts))
		}
		if err := a.txnRepo.MarkAuthorizeFailedWithResponse(ctx, in.TransactionID, in.IndentID, rawStored); err != nil {
			log.Error(ctx, "AuthorizeCollectionActivity: failed to store partial authorize for %s/%s: %v", in.TransactionID, in.IndentID, err)
		}
		return nil, fmt.Errorf("authorize collection for %s/%s: not every item was recorded (see authorize_response)", in.TransactionID, in.IndentID)
	}

	if err := a.txnRepo.MarkAuthorizeDone(ctx, in.TransactionID, in.IndentID, string(rawStored)); err != nil {
		return nil, fmt.Errorf("mark authorize done for %s/%s: %w", in.TransactionID, in.IndentID, err)
	}

	log.Info(ctx, "AuthorizeCollectionActivity: authorized txn=%s indent=%s items=%d attempt=%d", in.TransactionID, in.IndentID, len(items), attempt)
	return &AuthorizeCollectionResult{TransactionID: in.TransactionID, Authorized: true}, nil
}

// recordAuthorizeFailure stores a failed authorize attempt — keeping the items
// already recorded and whatever body IMS returned — and leaves the row
// re-claimable. A failure to store is logged, never allowed to mask the
// original error.
func (a *PaymentActivities) recordAuthorizeFailure(ctx context.Context, in AuthorizeCollectionInput, prior dto.StoredAuthorize, attempt int, cause error) dto.StoredAuthorize {
	rec := failedAuthorizeRecord(prior, len(prior.Items), attempt, cause)
	raw, err := json.Marshal(rec)
	if err != nil {
		raw = nil
	}
	if mErr := a.txnRepo.MarkAuthorizeFailedWithResponse(ctx, in.TransactionID, in.IndentID, raw); mErr != nil {
		log.Error(ctx, "AuthorizeCollectionActivity: failed to mark authorize FAILED for %s/%s: %v", in.TransactionID, in.IndentID, mErr)
	}
	return rec
}

// isDuplicateKeyError reports whether beimscollections says this payment was
// already handled: an item answered 409 ("Policy coverage is already paid or
// reserved by transaction N"), or the HTTP status equals the optional
// beimscollections.authorize.duplicate.status. IMS sends the 409 inside an HTTP 400
// body, so the body is read, not the HTTP status alone.
func (a *PaymentActivities) isDuplicateKeyError(err error) bool {
	var he *apiclient.AuthorizeHTTPError
	if !errors.As(err, &he) {
		return false
	}
	if dup := a.cfg.GetInt("beimscollections.authorize.duplicate.status"); dup > 0 && he.StatusCode == dup {
		return true
	}
	return alreadyBookedBody(he.Body)
}

// statusLookupEnabled reports whether the beimscollections status endpoint may be
// used (beimscollections.status.enabled). Off in mock runs.
func (a *PaymentActivities) statusLookupEnabled() bool {
	return a.cfg.GetBool("beimscollections.status.enabled") && !a.cfg.GetBool("beimscollections.mock")
}

// lookupAndMerge asks beimscollections what it holds for this payment's
// net_banking_ref (<transaction_id>-<indent_id>) and merges the COMPLETED
// collections into the stored record. found is false when IMS holds nothing for
// the reference. Only the combined reference is searched: payments authorized
// before it was introduced (booked under the bare indent id) are out of scope
// (decided 2026-11-12).
func (a *PaymentActivities) lookupAndMerge(ctx context.Context, in AuthorizeCollectionInput, items []map[string]any, prior dto.StoredAuthorize, amount float64) (merged dto.StoredAuthorize, found, over bool, err error) {
	ref, err := netBankingRef(in.TransactionID, in.IndentID)
	if err != nil {
		return prior, false, false, err
	}
	cs, err := a.collect.GetCollectionStatus(ctx, ref)
	if err != nil {
		return prior, false, false, err
	}
	if !cs.Found {
		return prior, false, false, nil
	}
	merged, over = mergeCollectionStatus(items, prior, cs, amount)
	return merged, true, over, nil
}

// resolveDuplicate settles a 409 ("coverage already paid or reserved"). The 409
// alone never decides: the status lookup by net_banking_ref does.
//   - lookup error: nothing is decided, the activity is retried (claim released).
//   - found and fully booked under our ref: the booking is ours, recorded as done.
//   - not found: the coverage was paid some other way and our request can never be
//     booked, so the payment is refunded (PG refunds only money it received).
//   - found but not matching the amount: held for a person.
//   - lookup switched off: held for a person, as nothing can be checked.
func (a *PaymentActivities) resolveDuplicate(ctx context.Context, in AuthorizeCollectionInput, items []map[string]any, rec dto.StoredAuthorize, amount float64, cause error) (*AuthorizeCollectionResult, error) {
	if !a.statusLookupEnabled() {
		return nil, a.holdForReconciliation(ctx, in, rec, cause)
	}
	merged, found, over, lerr := a.lookupAndMerge(ctx, in, items, rec, amount)
	if lerr != nil {
		a.releaseClaim(ctx, in, rec)
		return nil, fmt.Errorf("collections status lookup for %s/%s after 409: %w", in.TransactionID, in.IndentID, lerr)
	}
	switch {
	case found && !over && merged.Success:
		raw, _ := json.Marshal(merged)
		if err := a.txnRepo.MarkAuthorizeDone(ctx, in.TransactionID, in.IndentID, string(raw)); err != nil {
			return nil, fmt.Errorf("mark authorize done for %s/%s: %w", in.TransactionID, in.IndentID, err)
		}
		log.Info(ctx, "AuthorizeCollectionActivity: %s/%s 409 — booking found under net_banking_ref, reconciled", in.TransactionID, in.IndentID)
		return &AuthorizeCollectionResult{TransactionID: in.TransactionID, Authorized: true}, nil
	case !found:
		log.Error(ctx, "AuthorizeCollectionActivity: %s/%s 409 and nothing under net_banking_ref — coverage paid elsewhere, refunding", in.TransactionID, in.IndentID)
		return nil, a.exhaustAuthorize(ctx, in, items, rec, amount, "coverage already paid or reserved by another collection")
	default:
		return nil, a.holdForReconciliation(ctx, in, rec, cause)
	}
}

// holdForReconciliation records an unsettled 409 without advancing the
// attempt counter (a new key would book the payment a second time) and flags the
// row so ClaimAuthorize refuses it until someone checks IMS. Not retried.
func (a *PaymentActivities) holdForReconciliation(ctx context.Context, in AuthorizeCollectionInput, prior dto.StoredAuthorize, cause error) error {
	rec := failedAuthorizeRecord(prior, len(prior.Items), prior.Attempts, cause)
	rec.Attempts = prior.Attempts
	rec.NeedsReconciliation = true
	raw, _ := json.Marshal(rec)
	if err := a.txnRepo.MarkAuthorizeFailedWithResponse(ctx, in.TransactionID, in.IndentID, raw); err != nil {
		// Retryable: the flag is what stops a second booking.
		return fmt.Errorf("flag %s/%s for reconciliation: %w", in.TransactionID, in.IndentID, err)
	}
	log.Error(ctx, "AuthorizeCollectionActivity: %s/%s got a 409 that the net_banking_ref lookup could not settle — flagged needs_reconciliation, check IMS before any retry or refund", in.TransactionID, in.IndentID)
	return temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("authorize for %s/%s answered 409 and could not be settled by lookup; needs reconciliation", in.TransactionID, in.IndentID), "AuthorizeNeedsReconciliation", cause)
}

// refundOnReject reports whether a definitive 400/422 rejection arms the refund at
// once (pmtgw.authorize.refundonreject). Off means such rejections follow the
// attempt limit like any other failure.
func (a *PaymentActivities) refundOnReject() bool {
	return a.cfg.GetBool("pmtgw.authorize.refundonreject")
}

// releaseClaim puts an IN_PROGRESS claim back to FAILED with the record unchanged,
// so the next Temporal retry (or status poll) can claim the row again. Without it
// a retryable error that returns before any outcome is stored leaves the claim held
// for authorize.staleafter, and the retry ends as a silent "already claimed".
func (a *PaymentActivities) releaseClaim(ctx context.Context, in AuthorizeCollectionInput, rec dto.StoredAuthorize) {
	raw, err := json.Marshal(rec)
	if err != nil {
		raw = nil
	}
	if mErr := a.txnRepo.MarkAuthorizeFailedWithResponse(ctx, in.TransactionID, in.IndentID, raw); mErr != nil {
		log.Error(ctx, "AuthorizeCollectionActivity: failed to release claim for %s/%s: %v", in.TransactionID, in.IndentID, mErr)
	}
}

// rejectStatuses are the per-item status codes treated as a final refusal
// (pmtgw.authorize.rejectstatuses, e.g. "400,422"; 409 is never one of them).
func (a *PaymentActivities) rejectStatuses() []int {
	if s := parseRejectStatuses(a.cfg.GetString("pmtgw.authorize.rejectstatuses")); len(s) > 0 {
		return s
	}
	return defaultRejectStatuses
}

// defaultAuthorizeMaxAttempts is used when pmtgw.authorize.maxattempts is unset.
const defaultAuthorizeMaxAttempts = 6

// defaultBookingWindow is used when pmtgw.authorize.bookingwindow is unset: 5
// minutes (decided 2026-11-12, was 15). It is the life of the PMTGW indent, and it
// sits just above how long the customer's screen watches the payment (about 3
// minutes for a first premium, about 4 for renewal, loan and guest payments), so
// the backend stops booking about when the screen stops waiting.
const defaultBookingWindow = 5 * time.Minute

// bookingWindow is how long after the indent was created a payment may still be
// booked (pmtgw.authorize.bookingwindow).
func (a *PaymentActivities) bookingWindow() time.Duration {
	if d := a.cfg.GetDuration("pmtgw.authorize.bookingwindow"); d > 0 {
		return d
	}
	return defaultBookingWindow
}

// bookingWindowElapsed reports whether now is past indent creation + window. A row
// with no indent time (create failed) counts from the row's own creation.
func bookingWindowElapsed(txn *domain.PaymentTransaction, window time.Duration, now time.Time) bool {
	start := txn.CreatedAt
	if txn.IndentCreatedAt != nil && !txn.IndentCreatedAt.IsZero() {
		start = *txn.IndentCreatedAt
	}
	return now.After(start.Add(window))
}

func (a *PaymentActivities) authorizeMaxAttempts() int {
	if n := a.cfg.GetInt("pmtgw.authorize.maxattempts"); n > 0 {
		return n
	}
	return defaultAuthorizeMaxAttempts
}

// bookedTotal sums total_payable of the items recorded as booked. ok is false
// when a booked item has no readable total_payable: the refund amount cannot be
// worked out then, and refunding the wrong amount is worse than leaving the row
// for a person.
func bookedTotal(items []map[string]any, stored dto.StoredAuthorize) (sum float64, ok bool) {
	for _, it := range stored.Items {
		if !it.Success {
			continue
		}
		if it.Index < 0 || it.Index >= len(items) {
			return 0, false
		}
		f, fok := toFloat(items[it.Index]["total_payable"])
		if !fok {
			return 0, false
		}
		sum += f
	}
	return sum, true
}

// exhaustAuthorize ends the retries and arms the refund: the payment was
// collected and beimscollections will not book it (refused the allowed number of
// times, or rejected the request outright). The refund is FULL, or PARTIAL for
// what is not booked. reason is stored in refund_remarks. The returned error is
// non-retryable so Temporal does not call IMS again.
//
// Never arms a refund when the booking state is unknown: an earlier request that
// got no answer (transport_failures > 0) may have been booked, and without the
// status lookup there is no way to tell.
func (a *PaymentActivities) exhaustAuthorize(ctx context.Context, in AuthorizeCollectionInput, items []map[string]any, stored dto.StoredAuthorize, collected float64, reason string) error {
	manual := func(why string) error {
		log.Error(ctx, "AuthorizeCollectionActivity: %s/%s (%s) — refund NOT armed, needs manual reconciliation: %s", in.TransactionID, in.IndentID, reason, why)
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("authorize ended for %s/%s (%s); %s, manual reconciliation required", in.TransactionID, in.IndentID, reason, why), "AuthorizeExhaustedManual", nil)
	}
	if stored.TransportFailures > 0 && !a.statusLookupEnabled() {
		return manual("an earlier request got no answer and the status lookup is off")
	}
	booked, ok := bookedTotal(items, stored)
	if !ok {
		return manual("the booked amount cannot be computed")
	}
	if booked >= collected-authorizeAmountTolerance {
		return manual("booked items already cover the whole amount")
	}
	raw, _ := json.Marshal(stored)
	remarks := fmt.Sprintf("Collection could not be booked (%s); refund armed automatically", reason)
	armed, err := a.txnRepo.MarkAuthorizeExhausted(ctx, in.TransactionID, in.IndentID, raw, booked, remarks)
	if err != nil {
		// Retryable: the refund must not be lost to a failed write. The claim is
		// released first, or the retry would find it held and end as a no-op.
		a.releaseClaim(ctx, in, stored)
		return fmt.Errorf("arm refund for %s/%s: %w", in.TransactionID, in.IndentID, err)
	}
	log.Info(ctx, "AuthorizeCollectionActivity: %s/%s (%s) — refund armed=%t booked=%.2f collected=%.2f", in.TransactionID, in.IndentID, reason, armed, booked, collected)
	return temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("authorize ended for %s/%s (%s); refund armed=%t", in.TransactionID, in.IndentID, reason, armed), "AuthorizeExhausted", nil)
}

// ─── CheckTransactionStatusActivity ────────────────────────────────────────

// CheckTransactionStatusInput is the input for CheckTransactionStatusActivity.
type CheckTransactionStatusInput struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
}

// CheckTransactionStatusActivity wraps PMTGWClient.CheckTransactionStatus and
// then writes what came back into payment_transaction through the SAME
// UpdateFromCallback path the inbound callback uses — so a status check and a
// callback leave the row in the same state, and a later status-check read hits
// the DB-backed fast path.
//
// Called by the reconciliation job and by the sbiepay-status-check handler
// whenever the stored row has no settled final_status. The handler throttles
// that per transaction, which is what keeps this off the "routinely polled"
// footing the integration doc warns against (§7).
func (a *PaymentActivities) CheckTransactionStatusActivity(ctx context.Context, in CheckTransactionStatusInput) (*dto.StatusCheckResponse, error) {
	resp, err := a.pmtgw.CheckTransactionStatus(ctx, in.TransactionID, in.IndentID)

	logErr := a.logRepo.InsertJSON(ctx, &in.TransactionID, &in.IndentID, "STATUS_CHECK", "OUTBOUND", nil, in, resp, errMsgPtr(err))
	if logErr != nil {
		log.Error(ctx, "CheckTransactionStatusActivity: failed to write payment_gateway_api_log for %s: %v", in.TransactionID, logErr)
	}
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("PMTGW status check for %s/%s: %v", in.TransactionID, in.IndentID, err), "PMTGWStatusCheckError", err)
	}

	// PMTGW sends FAIL / ABORT / NA, which the final_status CHECK refuses; the
	// raw value is already in payment_gateway_api_log (written above). From here
	// on only SUCCESS / FAILED / PENDING or "" (not final yet) is used.
	if raw := resp.Status.FinalStatus; raw != "" {
		resp.Status.FinalStatus = dto.NormalizeFinalStatus(raw)
		if resp.Status.FinalStatus == "" && !strings.EqualFold(strings.TrimSpace(raw), "NA") {
			log.Error(ctx, "CheckTransactionStatusActivity: unknown PMTGW final_status %q for %s/%s — treated as not final", raw, in.TransactionID, in.IndentID)
		}
	}

	// Reconcile the DB row from the live response so future status-check reads
	// hit the DB-backed fast path again.
	update := postgres.CallbackUpdate{FinalStatus: resp.Status.FinalStatus}
	if resp.Status.SubStatus != "" {
		update.SubStatus = &resp.Status.SubStatus
	}
	if resp.Status.StatusDescription != "" {
		update.StatusDescription = &resp.Status.StatusDescription
	}
	if resp.Status.RRN != "" {
		update.RRN = &resp.Status.RRN
	}
	if resp.Status.ARN != "" {
		update.ARN = &resp.Status.ARN
	}
	if resp.Status.BankTransactionID != "" {
		update.BankTransactionID = &resp.Status.BankTransactionID
	}
	if resp.Status.CIN != "" {
		update.CIN = &resp.Status.CIN
	}
	// Callback parity: these two ride in the Status Check response as well and
	// were previously dropped, so a transaction reconciled this way stored less
	// than one settled by a callback.
	if resp.Status.InterimStatus != "" {
		update.InterimStatus = &resp.Status.InterimStatus
	}
	if resp.Status.ProcessedAmount != "" {
		if amt, pErr := parseAmount(resp.Status.ProcessedAmount); pErr == nil {
			update.TransactionProcessedAmount = &amt
		} else {
			log.Error(ctx, "CheckTransactionStatusActivity: unparseable transaction_processed_amount %q for %s/%s: %v",
				resp.Status.ProcessedAmount, in.TransactionID, in.IndentID, pErr)
		}
	}
	if resp.Status.FinalStatus == "FAILED" {
		reason := resp.Status.StatusDescription
		if reason == "" {
			reason = "Payment failed (reconciled via status-check)"
		}
		update.FailureReason = &reason
	}
	if resp.Status.FinalStatus != "" {
		if uErr := a.txnRepo.UpdateFromCallback(ctx, in.TransactionID, in.IndentID, update); uErr != nil {
			// Fail the activity rather than return the live response: the
			// handler authorizes on a SUCCESS it is handed, and a SUCCESS that
			// never reached the row would otherwise be authorized against a row
			// still reading PENDING (§10a-pending). Retryable — the next attempt
			// re-runs the status check and the write.
			log.Error(ctx, "CheckTransactionStatusActivity: failed to reconcile %s/%s: %v", in.TransactionID, in.IndentID, uErr)
			return nil, fmt.Errorf("reconcile status check for %s/%s: %w", in.TransactionID, in.IndentID, uErr)
		}
	}

	return resp, nil
}

// ─── helpers ────────────────────────────────────────────────────────────────

func parseAmount(s string) (float64, error) {
	var f float64
	_, err := fmt.Sscanf(s, "%f", &f)
	if err != nil {
		return 0, err
	}
	if f <= 0 {
		return 0, fmt.Errorf("amount must be positive, got %q", s)
	}
	return f, nil
}

func errMsgPtr(err error) *string {
	if err == nil {
		return nil
	}
	msg := err.Error()
	return &msg
}
