// Package handler — PMTGW payment gateway journey (migration 032).
//
// See docs/PMTGW_Backend_Implementation.md §7. Three endpoints:
//
//	POST /v1/payment/sbiepay-indent        — runs PaymentIndentWorkflow.
//	POST /v1/payment/sbiepay-status-check  — reads payment_transaction first and
//	                                          answers from it when the row already
//	                                          carries a settled final_status;
//	                                          otherwise calls the live PMTGW
//	                                          Status Check API, writes the result
//	                                          into the CRM DB the same way the
//	                                          callback does, and returns it.
//	POST /v1/payment/callback              — see payment_callback.go.
package handler

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.temporal.io/sdk/client"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/activities"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// PaymentHandler handles HTTP endpoints for the PMTGW payment gateway journey.
type PaymentHandler struct {
	*serverHandler.Base

	txnRepo *repo.PaymentTransactionRepository
	tc      client.Client
	cfg     *config.Config

	// liveCheckMu guards liveCheckAt — a best-effort, per-transaction throttle
	// on the LIVE PMTGW Status Check call made when the DB row has no settled
	// final_status. It is process-local by design: it is a brake on a runaway
	// client (a retry storm, a frontend polling far faster than the documented
	// 30–180s), not a correctness mechanism, so a per-pod approximation is
	// enough and it costs neither a migration nor a query on the hot path.
	liveCheckMu sync.Mutex
	liveCheckAt map[string]time.Time
}

// NewPaymentHandler constructs the handler and wires dependencies via Uber FX.
func NewPaymentHandler(
	txnRepo *repo.PaymentTransactionRepository,
	tc client.Client,
	cfg *config.Config,
) *PaymentHandler {
	base := serverHandler.New("Payment").
		SetPrefix("/v1").
		AddPrefix("")
	return &PaymentHandler{
		Base:        base,
		txnRepo:     txnRepo,
		tc:          tc,
		cfg:         cfg,
		liveCheckAt: make(map[string]time.Time),
	}
}

// Routes registers all payment HTTP routes.
func (h *PaymentHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/crm/payment/sbiepay-indent", h.CreateIndent).Name("Create PMTGW Indent").UserId("user_id").
			DependsOn(port.PMTGWCreateIndent(h.cfg)),
		serverRoute.POST("/payment/sbiepay-indent", h.CreateIndent).Name("Create PMTGW Indent").UserId("user_id").
			DependsOn(port.PMTGWCreateIndent(h.cfg)),
		serverRoute.POST("/cp/payment/sbiepay-indent", h.CreateIndent).Name("Create PMTGW Indent (CP)").UserId("user_id").
			DependsOn(port.PMTGWCreateIndent(h.cfg)),
		// serverRoute.POST("/ap/payment/sbiepay-indent", h.CreateIndent).Name("Create PMTGW Indent (AP)").UserId("user_id").
		// 	DependsOn(port.PMTGWCreateIndent(h.cfg)),
		serverRoute.POST("/cg/payment/sbiepay-indent", h.CreateIndent).Name("Create PMTGW Indent (CG)").UserId("user_id").
			DependsOn(port.PMTGWCreateIndent(h.cfg)),
		serverRoute.POST("/crm/payment/sbiepay-status-check", h.CheckStatus).Name("Check PMTGW Payment Status").UserId("user_id").
			DependsOn(port.PMTGWStatusCheck(h.cfg), port.CollectionsAuthorize(h.cfg), port.CollectionsStatus(h.cfg)),
		serverRoute.POST("/payment/sbiepay-status-check", h.CheckStatus).Name("Check PMTGW Payment Status").UserId("user_id").
			DependsOn(port.PMTGWStatusCheck(h.cfg), port.CollectionsAuthorize(h.cfg), port.CollectionsStatus(h.cfg)),
		serverRoute.POST("/cp/payment/sbiepay-status-check", h.CheckStatus).Name("Check PMTGW Payment Status (CP)").UserId("user_id").
			DependsOn(port.PMTGWStatusCheck(h.cfg), port.CollectionsAuthorize(h.cfg), port.CollectionsStatus(h.cfg)),
		// serverRoute.POST("/ap/payment/sbiepay-status-check", h.CheckStatus).Name("Check PMTGW Payment Status (AP)").UserId("user_id").
		// 	DependsOn(port.PMTGWStatusCheck(h.cfg), port.CollectionsAuthorize(h.cfg), port.CollectionsStatus(h.cfg)),
		serverRoute.POST("/cg/payment/sbiepay-status-check", h.CheckStatus).Name("Check PMTGW Payment Status (CG)").UserId("user_id").
			DependsOn(port.PMTGWStatusCheck(h.cfg), port.CollectionsAuthorize(h.cfg), port.CollectionsStatus(h.cfg)),
		serverRoute.POST("/payment/callback", h.Callback).Name("PMTGW Payment Callback").
			Public(serverRoute.TokenNotRequired),
		// serverRoute.POST("/cp/payment/callback", h.Callback).Name("PMTGW Payment Callback (CP)").
		// 	Public(serverRoute.TokenNotRequired),
		// serverRoute.POST("/ap/payment/callback", h.Callback).Name("PMTGW Payment Callback (AP)").
		// 	Public(serverRoute.TokenNotRequired),
		// serverRoute.POST("/cg/payment/callback", h.Callback).Name("PMTGW Payment Callback (CG)").
		// 	Public(serverRoute.TokenNotRequired),

		// Section 5 / 7 — fulfilment and refunds. Local DB writes with no
		// outbound PMTGW call, so they go straight to the repository rather
		// than through Temporal (same shape as CheckStatus's DB-backed read).
		// serverRoute.POST("/payment/service-rendered", h.SetServiceRendered).Name("Record Service Rendered Status"),
		// serverRoute.POST("/payment/refund-assessment", h.SetRefundAssessment).Name("Record Refund Assessment"),
		// serverRoute.POST("/payment/refund-stream", h.RefundStream).Name("List Refund Stream Candidates"),
		// serverRoute.POST("/payment/refund-stream-ack", h.RefundStreamAck).Name("Acknowledge Refund Stream Publish"),

		// Transaction list — CRM, customer portal, agent portal, kiosk.
		serverRoute.GET("/crm/payment/transactions", h.ListPaymentTransactions).Name("List Payment Transactions (CRM)"),
		serverRoute.GET("/payment/transactions", h.ListPaymentTransactions).Name("List Payment Transactions"),
		serverRoute.GET("/cp/payment/transactions", h.ListPaymentTransactions).Name("List Payment Transactions (CP)"),
		serverRoute.GET("/ap/payment/transactions", h.ListPaymentTransactions).Name("List Payment Transactions (AP)"),
		serverRoute.GET("/cg/payment/transactions", h.ListPaymentTransactions).Name("List Payment Transactions (CG)"),
	}
}

// ─── indent creation ────────────────────────────────────────────────────────

// CreateIndent runs PaymentIndentWorkflow, which inserts an INITIATED row,
// calls PMTGW, and updates the row to CREATED/FAILED. Matches the frontend's
// existing CREATE_INDENT_URL_SBI contract.
func (h *PaymentHandler) CreateIndent(
	sctx *serverRoute.Context,
	req PaymentIndentRequest,
) (*resp.PaymentIndentResponse, error) {
	if req.ApplicationID == 0 {
		req.ApplicationID = int64(h.cfg.GetInt("pmtgw.applicationid"))
	}

	// Refuse a payment that could not be booked BEFORE an indent exists. The
	// collection items are otherwise built only after the customer has paid, and a
	// failure there leaves a paid customer with nothing booked and a refund to
	// raise. pmtgw.authorize.skipindentvalidation=true turns this off.
	if !h.cfg.GetBool("pmtgw.authorize.skipindentvalidation") {
		if vErr := activities.ValidateAuthorizeInputs(req.ToDTO()); vErr != nil {
			log.Error(sctx.Ctx, "CreateIndent: refused txn=%s before any indent: %v", req.TransactionID, vErr)
			return nil, &apierrors.AppError{Code: 400, Message: "This payment cannot be started: " + vErr.Error()}
		}
	}

	indentAmountF, _ := strconv.ParseFloat(req.Amount, 64)

	// Extract policy_number and proposal_number from app_params.authorize_items
	// for the in-flight duplicate check.
	// - Renewal / loan payments carry policy_number.
	// - First-premium payments carry proposal_number instead.
	// We collect both into one slice and block if ANY identifier overlaps with
	// an existing active indent for the same user.
	// Falls back to user_id + amount only when authorize_items is absent.
	var indentIdentifiers []string
	if items, ok := req.AppParams["authorize_items"].([]any); ok {
		for _, it := range items {
			if item, ok := it.(map[string]any); ok {
				for _, key := range []string{"policy_number", "proposal_number"} {
					if val, ok := item[key].(string); ok && val != "" {
						indentIdentifiers = append(indentIdentifiers, val)
					}
				}
			}
		}
	}

	// Block a duplicate indent if the same user already has an active payment
	// that overlaps with this one, within the last 15 minutes.
	if active, aErr := h.txnRepo.FindActiveIndentForUser(sctx.Ctx, req.UserID, indentAmountF, indentIdentifiers, 15*time.Minute); aErr != nil {
		log.Error(sctx.Ctx, "CreateIndent: in-flight check failed txn=%s: %v", req.TransactionID, aErr)
	} else if active {
		log.Warn(sctx.Ctx, "CreateIndent: blocked duplicate indent txn=%s user=%s amount=%.2f identifiers=%v", req.TransactionID, req.UserID, indentAmountF, indentIdentifiers)
		return nil, &apierrors.AppError{Code: 409, Message: "A payment is already in progress for this policy. Please wait a few minutes before trying again."}
	}

	workflowID := fmt.Sprintf("pmtgw-indent-%s", req.TransactionID)
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.PaymentIndentWorkflow, workflows.PaymentIndentWorkflowInput{
		Request: req.ToDTO(),
	})
	if err != nil {
		log.Error(sctx.Ctx, "CreateIndent: failed to start PaymentIndentWorkflow: %v", err)
		return nil, err
	}

	var result workflows.PaymentIndentWorkflowResult
	if err := we.Get(sctx.Ctx, &result); err != nil {
		if strings.Contains(err.Error(), activities.ErrTypeDuplicateTransactionID) {
			log.Error(sctx.Ctx, "CreateIndent: duplicate transaction_id %s", req.TransactionID)
			return nil, &apierrors.AppError{Code: 409, Message: "This transaction id was already used. Please start the payment again."}
		}
		log.Error(sctx.Ctx, "CreateIndent: PaymentIndentWorkflow failed for %s: %v", req.TransactionID, err)
		return nil, &apierrors.AppError{Code: 502, Message: "Failed to create payment indent. Please try again."}
	}

	log.Info(sctx.Ctx, "CreateIndent: indent created txn=%s indent=%s status=%s qr=%t",
		result.TransactionID, result.IndentID, result.Status, result.QRString != "")

	return resp.NewPaymentIndentResponse(result.TransactionID, result.IndentID, result.Amount, result.Status, result.QRString), nil
}

// ─── status check ───────────────────────────────────────────────────────────

// defaultLiveStatusCheckInterval is the minimum gap between two LIVE PMTGW
// Status Check calls for the same transaction. The frontend polls this
// endpoint every 30–180s for up to ~5.5 minutes, so at this value every normal
// poll of an unsettled transaction reaches PMTGW; the gap only bites when a
// client retries far faster than that, which the integration doc's "must not
// be polled" instruction exists to prevent.
const defaultLiveStatusCheckInterval = 20 * time.Second

// defaultAuthorizeWait bounds how long a status check waits for the booking it started.
const defaultAuthorizeWait = 6 * time.Second

// liveStatusCheckInterval reads the throttle from config
// (pmtgw.statuscheck.mininterval), falling back to the default.
func (h *PaymentHandler) liveStatusCheckInterval() time.Duration {
	if d := h.cfg.GetDuration("pmtgw.statuscheck.mininterval"); d > 0 {
		return d
	}
	return defaultLiveStatusCheckInterval
}

// claimLiveStatusCheck reports whether a live PMTGW status check may be made
// for this transaction right now, recording the attempt when it may. Claiming
// BEFORE the call (rather than stamping after it) is deliberate: it is the
// in-flight call that must block the next one, otherwise a burst of concurrent
// polls all see "no call recorded yet" and all go out.
func (h *PaymentHandler) claimLiveStatusCheck(key string, interval time.Duration) bool {
	now := time.Now()

	h.liveCheckMu.Lock()
	defer h.liveCheckMu.Unlock()

	if last, ok := h.liveCheckAt[key]; ok && now.Sub(last) < interval {
		return false
	}

	// Entries older than a few intervals can no longer block anything and would
	// otherwise grow this map for the life of the process. Swept opportunistically
	// so the common path stays a single map lookup.
	if len(h.liveCheckAt) > 1024 {
		for k, t := range h.liveCheckAt {
			if now.Sub(t) > 10*interval {
				delete(h.liveCheckAt, k)
			}
		}
	}

	h.liveCheckAt[key] = now
	return true
}

// statusSettled reports whether the stored row already carries a definitive
// outcome. PENDING is a value but not an answer — it is what the row holds
// while the customer is still at the bank's checkout — so it is treated the
// same as no value at all and keeps the live path open. Only SUCCESS/FAILED
// (and any other terminal value PMTGW introduces) stop the outbound call.
func statusSettled(txn *domain.PaymentTransaction) bool {
	if txn.FinalStatus == nil {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(*txn.FinalStatus)) {
	case "", "PENDING":
		return false
	default:
		return true
	}
}

// CheckStatus answers from this service's own payment_transaction row whenever
// that row already holds a settled final_status (the callback normally puts it
// there). When it does not, it calls the live PMTGW Status Check API
// ({pmtgw.baseurl}/check-transaction-status/unified) via
// PaymentStatusCheckWorkflow, returns that response to the caller, and — in the
// same pass — writes the details into the CRM DB exactly as the callback does:
// CheckTransactionStatusActivity persists through the same
// PaymentTransactionRepository.UpdateFromCallback path, and a SUCCESS here also
// starts PaymentAuthorizeWorkflow. That last part is what makes a payment whose
// callback never arrives still get collected: without it the row would be
// reconciled to SUCCESS and never authorized.
//
// The live call is throttled per transaction (see claimLiveStatusCheck) so a
// client polling faster than the documented 30–180s cannot turn this into the
// routine PMTGW polling the integration doc forbids. Every failure on the live
// path degrades to the stored row rather than erroring: the caller is a polling
// loop that will come back, and a 500 mid-payment is worse than a stale PENDING.
func (h *PaymentHandler) CheckStatus(
	sctx *serverRoute.Context,
	req PaymentStatusCheckRequest,
) (*resp.PaymentStatusCheckResponse, error) {
	txn, err := h.txnRepo.GetByCompositeKey(sctx.Ctx, req.TransactionID, req.IndentID)
	if err != nil {
		log.Error(sctx.Ctx, "CheckStatus: failed to load payment_transaction %s/%s: %v", req.TransactionID, req.IndentID, err)
		return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("transaction not found: %s/%s", req.TransactionID, req.IndentID)}
	}

	// The DB has the answer — no outbound call to PMTGW. Still check that a
	// SUCCESS payment actually got authorized, and start the workflow if not.
	if statusSettled(txn) {
		started := h.ensureAuthorized(sctx, req.TransactionID, req.IndentID, statusValue(txn.FinalStatus), txn.AuthorizeSuccess)
		txn = h.refreshAfterAuthorize(sctx, txn, started)
		return resp.NewPaymentStatusCheckResponse(dbRowToStatusCheckResponse(txn)), nil
	}

	key := req.TransactionID + "/" + req.IndentID
	if !h.claimLiveStatusCheck(key, h.liveStatusCheckInterval()) {
		log.Info(sctx.Ctx, "CheckStatus: %s live status check throttled, answering from DB row", key)
		return resp.NewPaymentStatusCheckResponse(dbRowToStatusCheckResponse(txn)), nil
	}

	log.Info(sctx.Ctx, "CheckStatus: %s has no settled final_status, calling PMTGW status check", key)

	workflowID := fmt.Sprintf("pmtgw-status-check-%s-%d", req.TransactionID, time.Now().UnixNano())
	options := client.StartWorkflowOptions{ID: workflowID, TaskQueue: workflows.TaskQueue}

	we, err := h.tc.ExecuteWorkflow(sctx.Ctx, options, workflows.PaymentStatusCheckWorkflow, workflows.PaymentStatusCheckWorkflowInput{
		TransactionID: req.TransactionID,
		IndentID:      req.IndentID,
	})
	if err != nil {
		log.Error(sctx.Ctx, "CheckStatus: failed to start PaymentStatusCheckWorkflow: %v", err)
		return resp.NewPaymentStatusCheckResponse(dbRowToStatusCheckResponse(txn)), nil
	}

	var liveResult dto.StatusCheckResponse
	if err := we.Get(sctx.Ctx, &liveResult); err != nil {
		log.Error(sctx.Ctx, "CheckStatus: PaymentStatusCheckWorkflow failed for %s/%s: %v", req.TransactionID, req.IndentID, err)
		// Fall back to whatever the DB row already has rather than failing the
		// request outright — the frontend's polling loop will retry anyway.
		return resp.NewPaymentStatusCheckResponse(dbRowToStatusCheckResponse(txn)), nil
	}

	// Parity with the callback (payment_callback.go): PMTGW confirming SUCCESS
	// must also authorize the collection. knownSuccess is false here on purpose
	// — txn was read before the activity reconciled the row, so its
	// authorize_success is stale and the repository is asked afresh.
	started := h.ensureAuthorized(sctx, req.TransactionID, req.IndentID, liveResult.Status.FinalStatus, false)
	txn = h.refreshAfterAuthorize(sctx, txn, started)

	log.Info(sctx.Ctx, "CheckStatus: live PMTGW status for %s final_status=%s sub_status=%s",
		key, liveResult.Status.FinalStatus, liveResult.Status.SubStatus)
	return resp.NewPaymentStatusCheckResponse(mergeLiveStatus(txn, liveResult)), nil
}

// statusValue reads an optional final_status column as a plain string.
func statusValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ensureAuthorized is the self-healing half of the status check: a payment PMTGW
// says SUCCESS must end up with an authorized collection, and until migration
// 042 nothing could tell whether it had.
//
// The callback normally starts PaymentAuthorizeWorkflow, but a callback that
// never arrives, a worker that dies mid-authorize, or a beimscollections outage
// all leave a collected payment unauthorized with no route back — the money is
// taken and the collection is never recorded. This runs on the endpoint the
// frontend already polls, so the common cases heal themselves without a
// scheduler.
//
// knownSuccess is the caller's already-loaded authorize_success: true short-
// circuits the query, false means "I do not know" and costs one read, never
// "not authorized". On a read error it does nothing rather than starting a
// workflow blind — the next poll tries again, and the callback path is
// unaffected.
func (h *PaymentHandler) ensureAuthorized(sctx *serverRoute.Context, transactionID, indentID, finalStatus string, knownSuccess bool) bool {
	if !strings.EqualFold(strings.TrimSpace(finalStatus), "SUCCESS") {
		return false
	}
	if knownSuccess {
		return false
	}

	authorized, err := h.txnRepo.IsAuthorizeSuccessful(sctx.Ctx, transactionID, indentID)
	if err != nil {
		log.Error(sctx.Ctx, "ensureAuthorized: could not read authorize state for %s/%s: %v", transactionID, indentID, err)
		return false
	}
	if authorized {
		return false
	}

	log.Info(sctx.Ctx, "ensureAuthorized: %s/%s is SUCCESS but not authorized — starting PaymentAuthorizeWorkflow", transactionID, indentID)
	return h.startAuthorize(sctx, transactionID, indentID)
}

// startAuthorize STARTS — never awaits — PaymentAuthorizeWorkflow for a
// transaction PMTGW has confirmed SUCCESS. Shared by the inbound callback and
// the live status-check path so both use the SAME workflow ID
// (pmtgw-authorize-<transactionID>-<indentID>): a redelivered callback, or a
// status check that raced ahead of one, collapses onto the existing execution
// instead of firing a second authorize, on top of the DB-level ClaimAuthorize
// guard inside the activity itself (§9).
//
// Because the ID is fixed rather than unique per call, starting an already-open
// execution is not an error to avoid — it is the mechanism: Temporal returns the
// running execution instead of creating a second one, so repeated polls of an
// unauthorized payment re-attach to the workflow already working on it. Once
// that execution closes, a later start does create a fresh run, which is what
// makes a genuine retry possible after a failed authorize; the row-level
// ClaimAuthorize guard is what keeps that retry from double-authorizing.
//
// A failure to START is logged, never returned: neither caller should fail
// because of it, and the next status-check poll tries again.
func (h *PaymentHandler) startAuthorize(sctx *serverRoute.Context, transactionID, indentID string) bool {
	authWorkflowID := fmt.Sprintf("pmtgw-authorize-%s-%s", transactionID, indentID)
	authOptions := client.StartWorkflowOptions{ID: authWorkflowID, TaskQueue: workflows.TaskQueue}

	if _, err := h.tc.ExecuteWorkflow(sctx.Ctx, authOptions, workflows.PaymentAuthorizeWorkflow, workflows.PaymentAuthorizeWorkflowInput{
		TransactionID: transactionID,
		IndentID:      indentID,
	}); err != nil {
		log.Error(sctx.Ctx, "startAuthorize: failed to start PaymentAuthorizeWorkflow for %s/%s: %v", transactionID, indentID, err)
		return false
	}
	return true
}

// authorizeWait is how long a status check waits for the booking it just started
// to record its first outcome (pmtgw.statuscheck.authorizewait). The workflow keeps
// running after this; a slower or retrying booking shows up on the next poll.
func (h *PaymentHandler) authorizeWait() time.Duration {
	if d := h.cfg.GetDuration("pmtgw.statuscheck.authorizewait"); d > 0 {
		return d
	}
	return defaultAuthorizeWait
}

// refreshAfterAuthorize returns the row to answer from. The status check loads the
// row BEFORE it starts the booking, so without this the response of the call that
// starts it never carries `authorize`. It waits (bounded) until authorize_response
// changes or the booking succeeds, then returns the fresh row; on timeout or a read
// error it returns the row it was given.
func (h *PaymentHandler) refreshAfterAuthorize(sctx *serverRoute.Context, txn *domain.PaymentTransaction, started bool) *domain.PaymentTransaction {
	if !started || txn == nil || txn.IndentID == nil {
		return txn
	}
	before := string(txn.AuthorizeResponse)
	deadline := time.Now().Add(h.authorizeWait())
	latest := txn
	for time.Now().Before(deadline) {
		select {
		case <-sctx.Ctx.Done():
			return latest
		case <-time.After(500 * time.Millisecond):
		}
		fresh, err := h.txnRepo.GetByCompositeKey(sctx.Ctx, txn.TransactionID, *txn.IndentID)
		if err != nil {
			return latest
		}
		latest = fresh
		if fresh.AuthorizeSuccess || string(fresh.AuthorizeResponse) != before {
			return fresh
		}
	}
	return latest
}

// mergeLiveStatus answers from the live PMTGW response, filling in only the
// fields the Status Check API does not echo back from the stored row —
// indent_status above all, which the frontend renders while a payment is still
// in flight. A live value always wins; this never overwrites one.
func mergeLiveStatus(txn *domain.PaymentTransaction, live dto.StatusCheckResponse) dto.StatusCheckResponse {
	out := live
	if out.TransactionID == "" {
		out.TransactionID = txn.TransactionID
	}
	if out.IndentID == "" && txn.IndentID != nil {
		out.IndentID = *txn.IndentID
	}
	if out.Status.IndentStatus == "" {
		out.Status.IndentStatus = txn.IndentStatus
	}
	if out.Status.InterimStatus == "" && txn.InterimStatus != nil {
		out.Status.InterimStatus = *txn.InterimStatus
	}
	if out.FailureReason == "" && txn.FailureReason != nil {
		out.FailureReason = *txn.FailureReason
	}
	// The live PMTGW response knows nothing about authorization; that lives on
	// our own row.
	out.Authorize = dto.BuildAuthorizeSummary(txn.AuthorizeResponse, txn.AuthorizeSuccess)
	return out
}

// dbRowToStatusCheckResponse maps a payment_transaction row onto the same
// shape the PMTGW Status Check API returns, so the frontend's existing
// polling code (reads response.data.status.final_status) needs no change
// regardless of which path answered the request.
func dbRowToStatusCheckResponse(txn *domain.PaymentTransaction) dto.StatusCheckResponse {
	out := dto.StatusCheckResponse{TransactionID: txn.TransactionID}
	if txn.IndentID != nil {
		out.IndentID = *txn.IndentID
	}
	out.Status.IndentStatus = txn.IndentStatus
	if txn.InterimStatus != nil {
		out.Status.InterimStatus = *txn.InterimStatus
	}
	if txn.FinalStatus != nil {
		out.Status.FinalStatus = *txn.FinalStatus
	}
	if txn.SubStatus != nil {
		out.Status.SubStatus = *txn.SubStatus
	}
	if txn.StatusDescription != nil {
		out.Status.StatusDescription = *txn.StatusDescription
	}
	if txn.RRN != nil {
		out.Status.RRN = *txn.RRN
	}
	if txn.ARN != nil {
		out.Status.ARN = *txn.ARN
	}
	if txn.BankTransactionID != nil {
		out.Status.BankTransactionID = *txn.BankTransactionID
	}
	if txn.CIN != nil {
		out.Status.CIN = *txn.CIN
	}
	if txn.FailureReason != nil {
		out.FailureReason = *txn.FailureReason
	}
	out.Authorize = dto.BuildAuthorizeSummary(txn.AuthorizeResponse, txn.AuthorizeSuccess)
	return out
}

// ─── Section 5 / 7 — service rendered ───────────────────────────────────────

// SetServiceRendered records whether the service behind a collection was
// actually delivered. This is the write that ARMS an auto-refund: PMTGW picks
// up rows where final_status = SUCCESS and service_rendered_status = FALSE, so
// a wrong call here refunds a customer who was served, or fails to refund one
// who was not. The repository derives the boolean from the 3-valued state
// (PARTIAL => FALSE) so the two can never disagree.
func (h *PaymentHandler) SetServiceRendered(
	sctx *serverRoute.Context,
	req PaymentServiceRenderedRequest,
) (*resp.PaymentServiceRenderedResponse, error) {
	in := req.ToDTO()

	// A PARTIAL with no amount cannot be turned into a partial refund — the
	// repository would fall through to treating the whole collection as
	// refundable, which is not what "partially delivered" means. Reject it
	// here rather than silently over-refunding.
	if in.ServiceRenderedState == repo.ServiceRenderedStatePartial && in.ServiceRenderedAmount == nil {
		return nil, &apierrors.AppError{
			Code:    400,
			Message: "service_rendered_amount is required when service_rendered_state is PARTIAL.",
		}
	}
	if in.ServiceRenderedAmount != nil && *in.ServiceRenderedAmount < 0 {
		return nil, &apierrors.AppError{Code: 400, Message: "service_rendered_amount cannot be negative."}
	}

	update := repo.ServiceRenderedUpdate{
		State:          in.ServiceRenderedState,
		RenderedAmount: in.ServiceRenderedAmount,
	}
	if in.ReferenceNumber != "" {
		update.ReferenceNumber = &in.ReferenceNumber
	}
	if in.Remarks != "" {
		update.Remarks = &in.Remarks
	}

	if err := h.txnRepo.SetServiceRendered(sctx.Ctx, in.TransactionID, in.IndentID, update); err != nil {
		log.Error(sctx.Ctx, "SetServiceRendered: %s/%s: %v", in.TransactionID, in.IndentID, err)
		return nil, &apierrors.AppError{Code: 400, Message: "Could not record the service rendered status."}
	}

	rendered := in.ServiceRenderedState == repo.ServiceRenderedStateRendered
	log.Info(sctx.Ctx, "SetServiceRendered: txn=%s indent=%s state=%s rendered=%t",
		in.TransactionID, in.IndentID, in.ServiceRenderedState, rendered)
	return resp.NewPaymentServiceRenderedResponse(in.TransactionID, in.IndentID, in.ServiceRenderedState, rendered), nil
}

// ─── Section 7 — refund assessment ──────────────────────────────────────────

// SetRefundAssessment records this team's refund proposal. Section 7 allows
// one proposal plus exactly ONE subsequent attempt; the repository enforces
// both the SUCCESS-collection guard and the "first refund must already be
// processed" guard for the subsequent path, so a refusal here is a 409, not a
// 500 — the caller asked for something the transaction's state does not allow.
func (h *PaymentHandler) SetRefundAssessment(
	sctx *serverRoute.Context,
	req PaymentRefundAssessmentRequest,
) (*resp.PaymentRefundAssessmentResponse, error) {
	in := req.ToDTO()

	if in.IsRefundEligible && !(in.RefundAmount > 0) {
		return nil, &apierrors.AppError{Code: 400, Message: "refund_amount must be greater than 0 when is_refund_eligible is true."}
	}
	if in.IsRefundEligible && in.RefundType == "" {
		return nil, &apierrors.AppError{Code: 400, Message: "refund_type is required when is_refund_eligible is true."}
	}

	data := resp.PaymentRefundAssessmentData{
		TransactionID:    in.TransactionID,
		IndentID:         in.IndentID,
		Subsequent:       in.Subsequent,
		IsRefundEligible: in.IsRefundEligible,
		RefundType:       in.RefundType,
		RefundAmount:     in.RefundAmount,
	}

	if in.Subsequent {
		// Section 7 lists PARTIAL as the only type for the additional attempt;
		// the repository hard-codes it, so reject a contradictory request
		// rather than silently storing something else.
		if in.RefundType != "" && in.RefundType != "PARTIAL" {
			return nil, &apierrors.AppError{Code: 400, Message: "A subsequent refund can only be PARTIAL."}
		}
		if !in.IsRefundEligible {
			return nil, &apierrors.AppError{Code: 400, Message: "A subsequent refund request must set is_refund_eligible to true."}
		}
		var remarks *string
		if in.RefundRemarks != "" {
			remarks = &in.RefundRemarks
		}
		if err := h.txnRepo.SetSubsequentRefundAssessment(sctx.Ctx, in.TransactionID, in.IndentID, in.RefundAmount, remarks); err != nil {
			log.Error(sctx.Ctx, "SetRefundAssessment (subsequent): %s/%s: %v", in.TransactionID, in.IndentID, err)
			return nil, &apierrors.AppError{
				Code:    409,
				Message: "A subsequent refund is not allowed for this transaction — the first refund must be processed, and only one additional attempt is permitted.",
			}
		}
		data.RefundType = "PARTIAL"
		log.Info(sctx.Ctx, "SetRefundAssessment: subsequent refund recorded txn=%s indent=%s", in.TransactionID, in.IndentID)
		return resp.NewPaymentRefundAssessmentResponse(data), nil
	}

	var remarks *string
	if in.RefundRemarks != "" {
		remarks = &in.RefundRemarks
	}
	assessment := repo.RefundAssessment{
		IsEligible: in.IsRefundEligible,
		Type:       in.RefundType,
		Amount:     in.RefundAmount,
		Remarks:    remarks,
	}
	if err := h.txnRepo.SetRefundAssessment(sctx.Ctx, in.TransactionID, in.IndentID, assessment); err != nil {
		log.Error(sctx.Ctx, "SetRefundAssessment: %s/%s: %v", in.TransactionID, in.IndentID, err)
		return nil, &apierrors.AppError{
			Code:    409,
			Message: "Cannot record a refund assessment for this transaction — it must be a SUCCESS collection that has not already been refunded.",
		}
	}

	log.Info(sctx.Ctx, "SetRefundAssessment: txn=%s indent=%s eligible=%t type=%s",
		in.TransactionID, in.IndentID, in.IsRefundEligible, in.RefundType)
	return resp.NewPaymentRefundAssessmentResponse(data), nil
}

// ─── Section 5 / 7 — refund streaming ───────────────────────────────────────

// defaultRefundStreamLimit caps an unspecified refund-stream read. Section 7's
// transport is Kafka, not HTTP; this endpoint exists so the payload can be
// inspected and handed over until a producer exists
// (docs/PMTGW_Backend_Implementation.md §10), and an unbounded read of a table
// that grows with every payment is not something to expose.
const defaultRefundStreamLimit = 100

// maxRefundStreamLimit bounds what a caller can ask for.
const maxRefundStreamLimit = 1000

// RefundStream returns the Section 7 records due to be published to PMTGW, in
// the PG's own field names. READ-ONLY: it does NOT stamp streamed_to_pg_at.
// Marking rows streamed as a side effect of reading them would drop the batch
// if the publish then failed — a refund that silently never happens. The
// caller acknowledges separately, after its producer confirms the write.
func (h *PaymentHandler) RefundStream(
	sctx *serverRoute.Context,
	req PaymentRefundStreamRequest,
) (*resp.PaymentRefundStreamResponse, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = defaultRefundStreamLimit
	}
	if limit > maxRefundStreamLimit {
		limit = maxRefundStreamLimit
	}

	rows, err := h.txnRepo.FindRefundStreamCandidates(sctx.Ctx, limit)
	if err != nil {
		log.Error(sctx.Ctx, "RefundStream: %v", err)
		return nil, &apierrors.AppError{Code: 500, Message: "Could not load refund stream candidates."}
	}

	records := make([]dto.RefundStreamRecord, 0, len(rows))
	for i := range rows {
		records = append(records, dto.NewRefundStreamRecord(&rows[i]))
	}

	log.Info(sctx.Ctx, "RefundStream: %d candidate(s) returned (limit %d)", len(records), limit)
	return resp.NewPaymentRefundStreamResponse(records), nil
}

// RefundStreamAck stamps streamed_to_pg_at so the next RefundStream read skips
// the row. Call it only AFTER the publish is confirmed.
func (h *PaymentHandler) RefundStreamAck(
	sctx *serverRoute.Context,
	req PaymentRefundStreamAckRequest,
) (*resp.PaymentRefundStreamAckResponse, error) {
	if err := h.txnRepo.MarkStreamed(sctx.Ctx, req.TransactionID, req.IndentID); err != nil {
		log.Error(sctx.Ctx, "RefundStreamAck: %s/%s: %v", req.TransactionID, req.IndentID, err)
		return nil, &apierrors.AppError{Code: 500, Message: "Could not mark the transaction as streamed."}
	}
	log.Info(sctx.Ctx, "RefundStreamAck: txn=%s indent=%s marked streamed", req.TransactionID, req.IndentID)
	return resp.NewPaymentRefundStreamAckResponse(req.TransactionID, req.IndentID), nil
}

// ─── transaction list ────────────────────────────────────────────────────────

// ListPaymentTransactions returns a summary of payment_transaction rows for
// the given user_id and calendar month.
//
// Display-status derivation (checked in order):
//  1. final_status=SUCCESS + is_refund_processed=true          → REFUNDED
//  2. final_status=SUCCESS + is_refund_eligible=true  (not processed) → REFUND_INITIATED
//  3. final_status=SUCCESS + authorize_success=true             → SUCCESS
//  4. final_status=FAILED                                       → FAILED
//  5. anything else                                             → PENDING
//
// policy_or_proposal_number derivation (per item in app_params.authorize_items):
//   - policy_number if present and non-empty
//   - proposal_number otherwise (first-premium / new business)
//   - multiple items → values joined with ", "
func (h *PaymentHandler) ListPaymentTransactions(
	sctx *serverRoute.Context,
	req PaymentTransactionListRequest,
) (*resp.PaymentTxnListResponse, error) {
	// Default to current IST month when not provided.
	month := req.Month
	if month == "" {
		month = time.Now().In(time.FixedZone("IST", 5*60*60+30*60)).Format("2006-01")
	}

	rows, err := h.txnRepo.ListTransactionsByUserAndMonth(sctx.Ctx, req.UserID, month)
	if err != nil {
		log.Error(sctx.Ctx, "ListPaymentTransactions: user=%s month=%s: %v", req.UserID, month, err)
		return nil, &apierrors.AppError{Code: 500, Message: "Could not load payment transactions."}
	}

	items := make([]resp.PaymentTxnListItem, 0, len(rows))
	for i := range rows {
		r := &rows[i]

		// ── display status ──────────────────────────────────────────────────
		displayStatus := "PENDING"
		finalStatus := ""
		if r.FinalStatus != nil {
			finalStatus = *r.FinalStatus
		}
		switch {
		case finalStatus == "SUCCESS" && r.IsRefundProcessed != nil && *r.IsRefundProcessed:
			displayStatus = "REFUNDED"
		case finalStatus == "SUCCESS" && r.IsRefundEligible != nil && *r.IsRefundEligible:
			displayStatus = "REFUND_INITIATED"
		case finalStatus == "SUCCESS" && r.AuthorizeSuccess:
			displayStatus = "SUCCESS"
		case finalStatus == "FAILED":
			displayStatus = "FAILED"
		}

		// ── policy or proposal number ───────────────────────────────────────
		// Parse app_params.authorize_items to extract the display identifier.
		// Use policy_number if present, else proposal_number (first-premium).
		// For multi-policy payments, all identifiers are joined with ", ".
		policyOrProposal := extractPolicyOrProposalNumbers(r.AppParams)

		// ── optional fields ─────────────────────────────────────────────────
		indentID := ""
		if r.IndentID != nil {
			indentID = *r.IndentID
		}
		refundType := ""
		if r.RefundType != nil {
			refundType = *r.RefundType
		}
		var refundAmount float64
		if r.RefundAmount != nil {
			refundAmount = *r.RefundAmount
		}

		items = append(items, resp.PaymentTxnListItem{
			TransactionID:          r.TransactionID,
			IndentID:               indentID,
			Amount:                 r.IndentAmount,
			TransactionNote:        r.TransactionNote,
			DisplayStatus:          displayStatus,
			FinalStatus:            finalStatus,
			PolicyOrProposalNumber: policyOrProposal,
			RefundType:             refundType,
			RefundAmount:           refundAmount,
			CreatedAt:              r.CreatedAt.Format(time.RFC3339),
			UpdatedAt:              r.UpdatedAt.Format(time.RFC3339),
		})
	}

	log.Info(sctx.Ctx, "ListPaymentTransactions: user=%s month=%s rows=%d", req.UserID, month, len(items))
	return resp.NewPaymentTxnListResponse(month, items), nil
}

// extractPolicyOrProposalNumbers parses app_params JSONB and returns a
// comma-joined string of display identifiers from authorize_items.
//
// Logic per item: use policy_number if present and non-empty,
// otherwise fall back to proposal_number (first-premium / new business).
// Duplicate identifiers across items are de-duplicated.
func extractPolicyOrProposalNumbers(appParams []byte) string {
	if len(appParams) == 0 {
		return ""
	}
	var params struct {
		AuthorizeItems []struct {
			PolicyNumber   string `json:"policy_number"`
			ProposalNumber string `json:"proposal_number"`
		} `json:"authorize_items"`
	}
	if err := json.Unmarshal(appParams, &params); err != nil || len(params.AuthorizeItems) == 0 {
		return ""
	}

	seen := make(map[string]struct{})
	var parts []string
	for _, item := range params.AuthorizeItems {
		id := item.PolicyNumber
		if id == "" {
			id = item.ProposalNumber
		}
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		parts = append(parts, id)
	}
	return strings.Join(parts, ", ")
}
