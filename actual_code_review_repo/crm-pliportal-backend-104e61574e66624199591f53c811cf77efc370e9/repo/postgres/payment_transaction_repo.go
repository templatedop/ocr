// Package postgres — PMTGW payment_transaction repository (migration 032).
//
// Lifecycle (see docs/PMTGW_Backend_Implementation.md §3):
//
//	InsertInitiated   — before calling PMTGW. indent_status = INITIATED.
//	MarkCreated        — PG accepted, indent_id issued. indent_status = CREATED.
//	MarkCreateFailed    — the create call itself failed. indent_status = FAILED.
//	UpdateFromCallback — primary path: callback lands final_status + identifiers.
//	MarkServiceRendered — Section 5 streaming flag (not wired in this pass).
//	ClaimAuthorize / MarkAuthorizeDone / MarkAuthorizeFailed — idempotency guard
//	  for AuthorizeCollectionActivity (§9, migration 033).
//	IsAuthorizeSuccessful — did beimscollections authorize actually succeed for
//	  this transaction (migration 042's authorize_success). The status-check
//	  handler asks this before (re)starting PaymentAuthorizeWorkflow.
//	FindStuckInitiated  — reconciliation candidates (rows past a configurable age
//	  still INITIATED / no final_status).
package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// paymentTxnColumns is the canonical column list for payment_transaction reads.
//
// MUST stay in lockstep with domain.PaymentTransaction's `db` tags: every read
// below scans via pgx.RowToStructByName, which errors when a selected column
// has no matching field OR a field has no matching column. Adding a column to
// migration 041 without adding it here (or vice versa) breaks every read of
// this table at runtime, not at compile time.
var paymentTxnColumns = []string{
	"id", "application_id", "transaction_id", "transaction_note", "facility_id", "user_id",
	"gw_pincode", "gw_counter_number", "gw_shift_number", "app_params",
	"product_id", "account_head", "gstbreakup", "authtype", "platform", "network_address::text AS network_address",
	"gateway", "payment_channel", "payment_mode",
	"indent_id", "indent_amount", "indent_status", "indent_created_at", "failure_reason",
	"qr_string",
	"transaction_processed_amount", "currency", "indent_status_details", "interim_status",
	"final_status", "sub_status", "status_description",
	"rrn", "arn", "bank_transaction_id", "cin",
	"transaction_processed_at", "indent_updated_at",
	"callback_received_at", "callback_ack_status", "callback_ack_time",
	"service_rendered_status", "service_rendered_at", "streamed_to_pg_at",
	// Section 7 refund streaming (migration 041).
	"mobile_number", "email_id", "reference_number",
	"service_rendered_state", "service_rendered_amount",
	"eligible_refund_amount", "previously_refunded_amount", "remaining_refundable_amount",
	"is_refund_eligible", "refund_type", "refund_amount", "refund_remarks",
	"is_refund_processed", "refund_processed_at",
	"is_subsequent_refund_eligible", "subsequent_refund_type", "subsequent_refund_amount",
	"subsequent_refund_remarks", "is_subsequent_refund_processed", "subsequent_refund_processed_at",
	"authorize_status", "authorized_at", "authorize_response",
	// Migration 042 — authorize outcome + claim bookkeeping.
	"authorize_success", "authorize_workflow_id", "authorize_claimed_at",
	"created_at", "updated_at",
}

// Indent status values. PMTGW returns human-readable strings ("Created",
// "Signed QR Generated"); these are the normalised forms the
// chk_payment_txn_indent_status CHECK accepts (migrations 032, 041).
const (
	IndentStatusInitiated = "INITIATED"
	IndentStatusCreated   = "CREATED"
	// IndentStatusSignedQRGenerated is the DQR terminal create state: a signed
	// UPI QR was issued and is awaiting a scan. Distinct from CREATED, which
	// implies a checkout redirect the customer has yet to complete.
	IndentStatusSignedQRGenerated = "SIGNED_QR_GENERATED"
	IndentStatusFailed            = "FAILED"
)

// Service rendered states (Section 7).
const (
	ServiceRenderedStateRendered    = "RENDERED"
	ServiceRenderedStateNotRendered = "NOT_RENDERED"
	ServiceRenderedStatePartial     = "PARTIAL"
)

// PaymentTransactionRepository handles DB operations for
// customer_core.payment_transaction.
type PaymentTransactionRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewPaymentTransactionRepository constructs the repository.
func NewPaymentTransactionRepository(db *dblib.DB, cfg *config.Config) *PaymentTransactionRepository {
	return &PaymentTransactionRepository{db: db, cfg: cfg}
}

// ---------------------------------------------------------------------------
// InsertInitiated writes the row BEFORE calling PMTGW (indent_status =
// INITIATED) so every attempt — including ones that never get a PG response —
// has a durable row, not just a payment_gateway_api_log entry.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) InsertInitiated(ctx context.Context, txn *domain.PaymentTransaction) (int64, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query, args, err := dblib.Psql.Insert("customer_core.payment_transaction").
		Columns(
			"application_id", "transaction_id", "transaction_note", "facility_id", "user_id",
			"gw_pincode", "gw_counter_number", "gw_shift_number", "app_params",
			"product_id", "account_head", "gstbreakup", "authtype", "platform", "network_address",
			"gateway", "payment_channel", "payment_mode",
			"indent_amount", "indent_status",
			// Captured at indent creation so the Section 7 refund stream can
			// carry them later without a join back to the customer record —
			// the customer may have changed their number by refund time, and
			// the PG needs the one that was current for THIS transaction.
			"mobile_number", "email_id",
		).
		Values(
			txn.ApplicationID, txn.TransactionID, txn.TransactionNote, txn.FacilityID, txn.UserID,
			txn.GWPincode, txn.GWCounterNumber, txn.GWShiftNumber, nullableJSON(txn.AppParams),
			txn.ProductID, nullableJSON(txn.AccountHead), txn.GSTBreakup, txn.AuthType, txn.Platform, txn.NetworkAddress,
			txn.Gateway, txn.PaymentChannel, txn.PaymentMode,
			txn.IndentAmount, IndentStatusInitiated,
			txn.MobileNumber, txn.EmailID,
		).
		Suffix("RETURNING id, created_at").
		ToSql()
	if err != nil {
		return 0, fmt.Errorf("build payment_transaction insert: %w", err)
	}

	var id int64
	if err := r.db.Pool.QueryRow(ctx, query, args...).Scan(&id, &txn.CreatedAt); err != nil {
		log.Error(ctx, "PaymentTransaction.InsertInitiated [%s]: %v", txn.TransactionID, err)
		return 0, fmt.Errorf("insert payment_transaction: %w", err)
	}
	txn.ID = id
	txn.IndentStatus = IndentStatusInitiated
	return id, nil
}

// ---------------------------------------------------------------------------
// MarkCreated updates the row to CREATED + indent_id on a successful PG response.
// It targets the row by its primary key (rowID, from InsertInitiated), never by
// transaction_id: transaction_id is not unique, so a retried or re-posted
// transaction leaves several rows and a transaction_id match would write the
// same indent_id onto all of them and violate uk_payment_txn_indent.
// ---------------------------------------------------------------------------
// indentStatus is the NORMALISED status (IndentStatusCreated, or
// IndentStatusSignedQRGenerated for a DQR indent); qrString is non-nil only
// for DQR, where the create response carries the signed UPI QR instead of
// sending the customer to a checkout page (Section 6.3).
func (r *PaymentTransactionRepository) MarkCreated(ctx context.Context, rowID int64, transactionID, indentID, indentStatus string, qrString *string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if indentStatus != IndentStatusCreated && indentStatus != IndentStatusSignedQRGenerated {
		// Anything unrecognised still means "PG accepted and issued an
		// indent_id" — fall back to CREATED rather than failing the write on
		// the CHECK constraint and losing an indent the customer can pay against.
		log.Error(ctx, "PaymentTransaction.MarkCreated [%s]: unexpected indent status %q, storing CREATED", transactionID, indentStatus)
		indentStatus = IndentStatusCreated
	}

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("indent_id", indentID).
		Set("indent_status", indentStatus).
		Set("indent_created_at", sq.Expr("NOW()")).
		Where(sq.Eq{"id": rowID})

	if qrString != nil && *qrString != "" {
		builder = builder.Set("qr_string", *qrString)
	}

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.MarkCreated [%s]: %v", transactionID, err)
		return fmt.Errorf("mark payment_transaction created: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// MarkCreateFailed updates the row to FAILED + failure_reason when the indent
// create call itself fails (timeout / non-201 / network error, no indent_id
// ever issued).
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) MarkCreateFailed(ctx context.Context, rowID int64, transactionID, reason string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("indent_status", IndentStatusFailed).
		Set("failure_reason", reason).
		// A failed indent is completed so the Kafka stream fields are all set:
		// placeholder '0' references, not rendered, full refund of the indent
		// amount. final_status is left at its PENDING default. indent_created_at
		// takes the row's created_at because a timestamp cannot be 0.
		Set("rrn", "0").
		Set("bank_transaction_id", "0").
		Set("reference_number", "0").
		Set("service_rendered_status", false).
		Set("service_rendered_state", ServiceRenderedStateNotRendered).
		Set("service_rendered_amount", 0).
		Set("service_rendered_at", sq.Expr("NOW()")).
		Set("is_refund_eligible", true).
		Set("refund_type", "FULL").
		Set("refund_amount", sq.Expr("indent_amount")).
		Set("eligible_refund_amount", sq.Expr("indent_amount")).
		Set("remaining_refundable_amount", sq.Expr("GREATEST(indent_amount - previously_refunded_amount, 0)")).
		Set("indent_created_at", sq.Expr("created_at")).
		Where(sq.Eq{"id": rowID})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.MarkCreateFailed [%s]: %v", transactionID, err)
		return fmt.Errorf("mark payment_transaction create failed: %w", err)
	}
	return nil
}

// CallbackUpdate carries the fields UpdateFromCallback writes — built by the
// caller (PersistCallbackActivity) from dto.CallbackPayload.
type CallbackUpdate struct {
	FinalStatus                string
	SubStatus                  *string
	StatusDescription          *string
	TransactionProcessedAmount *float64
	RRN                        *string
	ARN                        *string
	BankTransactionID          *string
	CIN                        *string
	FailureReason              *string // mirrored when FinalStatus == FAILED.

	// Section 3 fields that the callback carries but that were previously
	// dropped on the floor — the columns existed since 032 and were always
	// read back by paymentTxnColumns, but nothing ever wrote them.
	IndentStatusDetails *string
	InterimStatus       *string
	Currency            *string
	ReferenceNumber     *string

	// The BANK's clocks, not ours. When the callback supplies them we store
	// them verbatim; reconciliation against the PG's own records is worthless
	// if both sides record our receive-time instead of the bank's event time.
	// Nil falls back to NOW(), which is the old behaviour.
	TransactionProcessedAt *time.Time
	IndentUpdatedAt        *time.Time
}

// ---------------------------------------------------------------------------
// UpdateFromCallback is the PRIMARY path for status updates (the status-check
// endpoint reads this row rather than polling PMTGW). Also sets
// callback_received_at / callback_ack_status / callback_ack_time so a
// redelivered callback for an already-SUCCESS row is a safe no-op re-ACK
// (natural key = transaction_id + indent_id, matching the migration's UNIQUE
// constraint).
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) UpdateFromCallback(ctx context.Context, transactionID, indentID string, u CallbackUpdate) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("final_status", u.FinalStatus).
		Set("sub_status", u.SubStatus).
		Set("status_description", u.StatusDescription).
		Set("transaction_processed_amount", u.TransactionProcessedAmount).
		Set("rrn", u.RRN).
		Set("arn", u.ARN).
		Set("bank_transaction_id", u.BankTransactionID).
		Set("cin", u.CIN).
		Set("failure_reason", u.FailureReason).
		Set("callback_received_at", sq.Expr("NOW()")).
		Set("callback_ack_status", "ACK").
		Set("callback_ack_time", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
			finalStatusTransitionGuard(u.FinalStatus),
		})

	// Stream fields follow the outcome (§10a-failedfields): a FAILED payment
	// is completed as NOT_RENDERED / refund-eligible FULL (like a stuck PENDING
	// one), and a SUCCESS that arrives after a FAILED clears exactly what that
	// step filled in.
	incomingStatus := strings.ToUpper(strings.TrimSpace(u.FinalStatus))
	switch incomingStatus {
	case "FAILED":
		builder = setFailedStreamFields(builder)
	case "SUCCESS":
		builder = clearFailedStreamFields(builder)
	}

	// COALESCE-style: only overwrite when the callback actually carried a
	// value, so a sparse redelivered callback cannot blank out fields an
	// earlier, fuller one already stored.
	if u.IndentStatusDetails != nil {
		builder = builder.Set("indent_status_details", *u.IndentStatusDetails)
	}
	if u.InterimStatus != nil {
		builder = builder.Set("interim_status", *u.InterimStatus)
	}
	if u.Currency != nil {
		builder = builder.Set("currency", *u.Currency)
	}
	// reference_number is the bank_transaction_id, from either the callback or
	// the status check (both arrive here). A payload reference_number is used
	// only when no bank_transaction_id came with it. Never blanked: written only
	// when a value is present.
	if u.BankTransactionID != nil && *u.BankTransactionID != "" {
		builder = builder.Set("reference_number", *u.BankTransactionID)
	} else if u.ReferenceNumber != nil {
		builder = builder.Set("reference_number", *u.ReferenceNumber)
	} else if incomingStatus == "FAILED" {
		// No bank reference exists for a payment that failed; the stream still
		// needs one, so the same '0' placeholder MarkCreateFailed uses.
		builder = builder.Set("reference_number", sq.Expr("COALESCE(reference_number, '0')"))
	}
	if u.TransactionProcessedAt != nil {
		builder = builder.Set("transaction_processed_at", *u.TransactionProcessedAt)
	} else {
		builder = builder.Set("transaction_processed_at", sq.Expr("NOW()"))
	}
	if u.IndentUpdatedAt != nil {
		builder = builder.Set("indent_updated_at", *u.IndentUpdatedAt)
	} else {
		builder = builder.Set("indent_updated_at", sq.Expr("NOW()"))
	}

	query, args, err := builder.ToSql()
	if err != nil {
		return fmt.Errorf("build update from callback query: %w", err)
	}
	tag, err := r.db.Pool.Exec(ctx, query, args...)
	if err != nil {
		log.Error(ctx, "PaymentTransaction.UpdateFromCallback [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("update payment_transaction from callback: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Not an error: either no such row, or the guard refused a backwards
		// move (e.g. a late PENDING/FAILED over SUCCESS). The stored row is
		// left exactly as it was, and the callback is still ACKed upstream.
		log.Info(ctx, "PaymentTransaction.UpdateFromCallback [%s/%s]: final_status %q not applied (row missing or status already settled)", transactionID, indentID, u.FinalStatus)
	}
	return nil
}

// FailedRefundRemarks is the refund_remarks written by the FAILED step. It is
// also how that step's work is recognised later (failedStreamMarker), so it must
// not contain a single quote and must not be reused by any other refund path.
const FailedRefundRemarks = "Payment failed at PMTGW; refund eligible (the gateway refunds only if the money was received)"

// failedStreamMarker identifies a row whose stream fields were filled by the
// FAILED step, as opposed to a refund armed by the attempt limit, the booking
// window, the sweep or an explicit decision: those carry their own remarks. A
// refund the gateway has already processed is never undone.
const failedStreamMarker = "final_status = 'FAILED' AND refund_remarks = '" + FailedRefundRemarks + "' AND is_refund_processed IS NOT TRUE"

// setFailedStreamFields completes the Kafka-stream fields for a payment PMTGW
// reported FAILED, the same way a stuck PENDING payment is completed: not
// rendered, and refund-eligible for the FULL indent amount. The gateway refunds
// only if it actually received the money, so a payment that truly failed costs
// nothing, and one the bank debited anyway is returned. COALESCE keeps anything
// already decided (a refund armed earlier, a manual service-rendered call);
// nothing is overwritten.
func setFailedStreamFields(b sq.UpdateBuilder) sq.UpdateBuilder {
	return b.
		Set("service_rendered_status", sq.Expr("COALESCE(service_rendered_status, FALSE)")).
		Set("service_rendered_state", sq.Expr("COALESCE(service_rendered_state, 'NOT_RENDERED')")).
		Set("service_rendered_amount", sq.Expr("COALESCE(service_rendered_amount, 0)")).
		Set("service_rendered_at", sq.Expr("COALESCE(service_rendered_at, NOW())")).
		Set("is_refund_eligible", sq.Expr("COALESCE(is_refund_eligible, TRUE)")).
		Set("refund_type", sq.Expr("COALESCE(refund_type, 'FULL')")).
		Set("refund_amount", sq.Expr("COALESCE(refund_amount, indent_amount)")).
		Set("eligible_refund_amount", sq.Expr("COALESCE(eligible_refund_amount, indent_amount)")).
		Set("remaining_refundable_amount", sq.Expr("COALESCE(remaining_refundable_amount, GREATEST(indent_amount - COALESCE(previously_refunded_amount, 0), 0))")).
		Set("refund_remarks", sq.Expr("COALESCE(refund_remarks, '"+FailedRefundRemarks+"')"))
}

// clearFailedStreamFields undoes setFailedStreamFields when a SUCCESS arrives
// for a row that was FAILED (a late SUCCESS is real money and is allowed). The
// FAILED step marked the row service_rendered_status = FALSE, and ClaimAuthorize
// refuses such rows (§10a-refundguard), so without this the payment could never
// be booked. Only rows matching failedStreamMarker are touched: a refund armed by
// any other path (its own refund_remarks) is left exactly as it is, and stays
// final. In an UPDATE every expression reads the OLD row, so final_status and
// refund_remarks here are still the previous values.
func clearFailedStreamFields(b sq.UpdateBuilder) sq.UpdateBuilder {
	nullIfFailed := func(col string) sq.Sqlizer {
		return sq.Expr("CASE WHEN " + failedStreamMarker + " THEN NULL ELSE " + col + " END")
	}
	return b.
		Set("service_rendered_status", nullIfFailed("service_rendered_status")).
		Set("service_rendered_state", nullIfFailed("service_rendered_state")).
		Set("service_rendered_amount", nullIfFailed("service_rendered_amount")).
		Set("service_rendered_at", nullIfFailed("service_rendered_at")).
		Set("is_refund_eligible", nullIfFailed("is_refund_eligible")).
		Set("refund_type", nullIfFailed("refund_type")).
		Set("eligible_refund_amount", nullIfFailed("eligible_refund_amount")).
		Set("remaining_refundable_amount", nullIfFailed("remaining_refundable_amount")).
		Set("refund_amount", nullIfFailed("refund_amount")).
		Set("refund_remarks", nullIfFailed("refund_remarks"))
}

// finalStatusTransitionGuard is the WHERE condition that stops a settled
// final_status moving backwards (§10a-nodowngrade):
//
//	SUCCESS  may overwrite anything (a late SUCCESS after FAILED is real money).
//	FAILED   may overwrite anything except SUCCESS.
//	PENDING  (or anything else) only applies to a row still PENDING / NULL.
//
// Re-applying the same status is always allowed, so a redelivered callback
// still refreshes its identifiers and ACK time.
func finalStatusTransitionGuard(incoming string) sq.Sqlizer {
	switch strings.ToUpper(strings.TrimSpace(incoming)) {
	case "SUCCESS":
		return sq.Expr("TRUE")
	case "FAILED":
		return sq.Expr("final_status IS DISTINCT FROM 'SUCCESS'")
	default:
		return sq.Or{
			sq.Eq{"final_status": nil},
			sq.Eq{"final_status": "PENDING"},
			sq.Eq{"final_status": incoming},
		}
	}
}

// ---------------------------------------------------------------------------
// GetByCompositeKey returns the row uniquely identified by (transaction_id,
// indent_id) — the status-check endpoint's DB-backed read (§7).
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) GetByCompositeKey(ctx context.Context, transactionID, indentID string) (*domain.PaymentTransaction, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(paymentTxnColumns...).
		From("customer_core.payment_transaction").
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		})

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.PaymentTransaction])
	if err != nil {
		log.Error(ctx, "PaymentTransaction.GetByCompositeKey [%s/%s]: %v", transactionID, indentID, err)
		return nil, err
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// GetByTransactionID looks up the row by transaction_id alone — used right
// after indent creation, before indent_id may be known to the caller, and by
// the status-check endpoint when the frontend only has transaction_id yet.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) GetByTransactionID(ctx context.Context, transactionID string) (*domain.PaymentTransaction, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(paymentTxnColumns...).
		From("customer_core.payment_transaction").
		Where(sq.Eq{"transaction_id": transactionID}).
		OrderBy("id DESC").
		Limit(1)

	result, err := dblib.SelectOne(ctx, r.db, builder, pgx.RowToStructByName[domain.PaymentTransaction])
	if err != nil {
		log.Error(ctx, "PaymentTransaction.GetByTransactionID [%s]: %v", transactionID, err)
		return nil, err
	}
	return &result, nil
}

// IndentRowRef is the minimal view of a payment_transaction row that the
// duplicate-transaction check needs.
type IndentRowRef struct {
	ID           int64   `db:"id"`
	IndentID     *string `db:"indent_id"`
	IndentStatus string  `db:"indent_status"`
}

// ---------------------------------------------------------------------------
// FindByApplicationAndTransactionID returns every row recorded for the pair
// (application_id, transaction_id), newest first. CreateIndentActivity uses it
// to refuse a transaction_id that is already in use BEFORE inserting a row, so
// a repeated id leaves no second row (and no failed row) behind.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) FindByApplicationAndTransactionID(ctx context.Context, applicationID int64, transactionID string) ([]IndentRowRef, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Only the three columns the duplicate check reads: the full row carries
	// large jsonb fields (app_params, authorize_response) it does not need.
	builder := dblib.Psql.Select("id", "indent_id", "indent_status").
		From("customer_core.payment_transaction").
		Where(sq.And{
			sq.Eq{"application_id": applicationID},
			sq.Eq{"transaction_id": transactionID},
		}).
		OrderBy("id DESC")

	rows, err := dblib.SelectRows(ctx, r.db, builder, pgx.RowToStructByName[IndentRowRef])
	if err != nil {
		log.Error(ctx, "PaymentTransaction.FindByApplicationAndTransactionID [%d/%s]: %v", applicationID, transactionID, err)
		return nil, err
	}
	return rows, nil
}

// ---------------------------------------------------------------------------
// MarkServiceRendered sets the Section 5 streaming flag once the application
// confirms fulfillment. Kept for callers that only have the boolean; prefer
// SetServiceRendered, which also records the Section 7 state.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) MarkServiceRendered(ctx context.Context, transactionID, indentID string, rendered bool) error {
	state := ServiceRenderedStateRendered
	if !rendered {
		state = ServiceRenderedStateNotRendered
	}
	return r.SetServiceRendered(ctx, transactionID, indentID, ServiceRenderedUpdate{State: state})
}

// ServiceRenderedUpdate carries the Section 5 + Section 7 fulfilment fields.
// State is authoritative; the boolean service_rendered_status is derived from
// it so the two can never disagree — PG's auto-refund query keys off the
// boolean, this service's own reporting keys off the state, and a row where
// they contradict each other refunds the wrong customers.
type ServiceRenderedUpdate struct {
	State           string   // RENDERED | NOT_RENDERED | PARTIAL
	RenderedAmount  *float64 // how much of the collection was actually delivered
	ReferenceNumber *string
	Remarks         *string
}

// ---------------------------------------------------------------------------
// SetServiceRendered records fulfilment (Section 5 flag + Section 7 detail)
// and recomputes the refund proposal from it. Rows where final_status =
// SUCCESS and service_rendered_status = FALSE are what PG picks up for auto
// refunds, so this is the write that arms a refund — call it once the
// application knows whether the service was actually delivered.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) SetServiceRendered(ctx context.Context, transactionID, indentID string, u ServiceRenderedUpdate) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	switch u.State {
	case ServiceRenderedStateRendered, ServiceRenderedStateNotRendered, ServiceRenderedStatePartial:
	default:
		return fmt.Errorf("invalid service_rendered_state %q", u.State)
	}

	// PARTIAL is refund-eligible, so it maps to FALSE — the boolean answers
	// "was the customer made whole?", not "did anything happen?".
	rendered := u.State == ServiceRenderedStateRendered

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("service_rendered_status", rendered).
		Set("service_rendered_state", u.State).
		Set("service_rendered_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		})

	if u.RenderedAmount != nil {
		builder = builder.Set("service_rendered_amount", *u.RenderedAmount)
		// eligible = collected - delivered, floored at 0. Computed in SQL from
		// the row's own amounts rather than from a value the caller passes, so
		// it cannot drift from what was actually collected.
		builder = builder.
			Set("eligible_refund_amount", sq.Expr(
				"GREATEST(COALESCE(transaction_processed_amount, indent_amount) - ?::numeric, 0)", *u.RenderedAmount)).
			Set("remaining_refundable_amount", sq.Expr(
				"GREATEST(COALESCE(transaction_processed_amount, indent_amount) - ?::numeric - previously_refunded_amount, 0)", *u.RenderedAmount))
	} else if !rendered {
		// Nothing delivered and no partial amount given: the whole collection
		// is refundable.
		builder = builder.
			Set("eligible_refund_amount", sq.Expr("COALESCE(transaction_processed_amount, indent_amount)")).
			Set("remaining_refundable_amount", sq.Expr(
				"GREATEST(COALESCE(transaction_processed_amount, indent_amount) - previously_refunded_amount, 0)"))
	}

	if u.ReferenceNumber != nil {
		builder = builder.Set("reference_number", *u.ReferenceNumber)
	}
	if u.Remarks != nil {
		builder = builder.Set("refund_remarks", *u.Remarks)
	}

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.SetServiceRendered [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("set payment_transaction service rendered: %w", err)
	}
	return nil
}

// RefundAssessment is this team's refund proposal for a transaction — the
// Section 7 columns the application owns. The is_*_processed /
// *_processed_at columns are deliberately absent: those are written back by
// the PG team, never by us.
type RefundAssessment struct {
	IsEligible bool
	Type       string // FULL | PARTIAL
	Amount     float64
	Remarks    *string
}

// ---------------------------------------------------------------------------
// SetRefundAssessment records the FIRST refund proposal (Section 7).
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) SetRefundAssessment(ctx context.Context, transactionID, indentID string, a RefundAssessment) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if a.IsEligible && a.Type != "FULL" && a.Type != "PARTIAL" {
		return fmt.Errorf("invalid refund_type %q (want FULL or PARTIAL)", a.Type)
	}
	if a.IsEligible && !(a.Amount > 0) {
		return fmt.Errorf("refund_amount must be > 0 when is_refund_eligible is true")
	}

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("is_refund_eligible", a.IsEligible).
		Set("refund_remarks", a.Remarks).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
			// Never propose a refund against money that was never collected.
			sq.Eq{"final_status": "SUCCESS"},
			// One proposal per transaction: once PG has processed it, the
			// subsequent-refund columns are the only remaining route.
			//
			// IS NOT TRUE, not sq.NotEq — squirrel renders NotEq as
			// "is_refund_processed <> true", and for a fresh row that column is
			// NULL, so the comparison yields NULL and the row is filtered OUT.
			// Every first-time refund proposal would silently match zero rows.
			sq.Expr("is_refund_processed IS NOT TRUE"),
		})

	if a.IsEligible {
		builder = builder.Set("refund_type", a.Type).Set("refund_amount", a.Amount)
	} else {
		builder = builder.Set("refund_type", nil).Set("refund_amount", nil)
	}

	// RETURNING id rather than a rows-affected count: the guards above are the
	// point of this method, and "matched nothing" must be distinguishable from
	// "wrote successfully". Same pattern as ClaimAuthorize.
	query, args, err := builder.Suffix("RETURNING id").ToSql()
	if err != nil {
		return fmt.Errorf("build refund assessment query: %w", err)
	}

	var id int64
	err = r.db.Pool.QueryRow(ctx, query, args...).Scan(&id)
	if err == pgx.ErrNoRows {
		return fmt.Errorf("no refundable payment_transaction for %s/%s (not SUCCESS, or already refunded)", transactionID, indentID)
	}
	if err != nil {
		log.Error(ctx, "PaymentTransaction.SetRefundAssessment [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("set payment_transaction refund assessment: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// SetSubsequentRefundAssessment records the ONE additional refund attempt
// Section 7 permits. Guarded on the first refund having actually been
// processed, so this cannot be used to slip a second proposal past the PG
// before the first one settles.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) SetSubsequentRefundAssessment(ctx context.Context, transactionID, indentID string, amount float64, remarks *string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if !(amount > 0) {
		return fmt.Errorf("subsequent_refund_amount must be > 0")
	}

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("is_subsequent_refund_eligible", true).
		// Section 7 lists PARTIAL as the only type for the subsequent attempt.
		Set("subsequent_refund_type", "PARTIAL").
		Set("subsequent_refund_amount", amount).
		Set("subsequent_refund_remarks", remarks).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
			sq.Eq{"final_status": "SUCCESS"},
			sq.Eq{"is_refund_processed": true},
			// IS NOT TRUE for the same NULL-comparison reason as above.
			sq.Expr("is_subsequent_refund_processed IS NOT TRUE"),
		})

	query, args, err := builder.Suffix("RETURNING id").ToSql()
	if err != nil {
		return fmt.Errorf("build subsequent refund assessment query: %w", err)
	}

	var id int64
	err = r.db.Pool.QueryRow(ctx, query, args...).Scan(&id)
	if err == pgx.ErrNoRows {
		return fmt.Errorf("no eligible payment_transaction for a subsequent refund on %s/%s (first refund not processed, or a subsequent refund already was)", transactionID, indentID)
	}
	if err != nil {
		log.Error(ctx, "PaymentTransaction.SetSubsequentRefundAssessment [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("set payment_transaction subsequent refund assessment: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// FindRefundStreamCandidates returns rows due to be streamed to the Payment
// Gateway (Section 5/7): a SUCCESS or PENDING payment whose fulfilment has been
// decided and which has not been streamed since. PENDING is included because
// PMTGW itself checks whether the money was received before refunding
// (§10a-streampending); a PENDING row armed NOT_RENDERED is never authorized
// afterwards (§10a-refundguard), so streaming it cannot refund a booked policy.
// FAILED is not streamed: no money was received. Backed by
// idx_payment_txn_unstreamed (migration 041).
//
// Deliberately does NOT filter on service_rendered_status = FALSE. PG decides
// what to auto-refund; we stream the fulfilment outcome either way, so a
// RENDERED row still reaches them and closes the loop rather than looking
// like a row we never got round to.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) FindRefundStreamCandidates(ctx context.Context, limit int) ([]domain.PaymentTransaction, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Select(paymentTxnColumns...).
		From("customer_core.payment_transaction").
		Where(sq.And{
			sq.Eq{"final_status": []string{"SUCCESS", "PENDING"}},
			// A row with no indent id (create failed before PMTGW answered) cannot
			// be matched by the PG, so it is not streamed.
			sq.NotEq{"indent_id": nil},
			sq.Eq{"streamed_to_pg_at": nil},
			sq.NotEq{"service_rendered_status": nil},
		}).
		OrderBy("service_rendered_at ASC").
		Limit(uint64(limit))

	results, err := dblib.SelectRows(ctx, r.db, builder, pgx.RowToStructByName[domain.PaymentTransaction])
	if err != nil {
		log.Error(ctx, "PaymentTransaction.FindRefundStreamCandidates: %v", err)
		return nil, err
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// MarkStreamed stamps streamed_to_pg_at after a row has been published to the
// PG's Kafka topic, so the next FindRefundStreamCandidates pass skips it.
// Call it AFTER the producer confirms the write, never before — a row marked
// streamed that never reached the topic is a refund that silently never happens.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) MarkStreamed(ctx context.Context, transactionID, indentID string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("streamed_to_pg_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.MarkStreamed [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("mark payment_transaction streamed: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// MarkRefundProcessed records the PG team's write-back for the first refund.
// Only for the path where the PG reports back over an API rather than writing
// our table directly.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) MarkRefundProcessed(ctx context.Context, transactionID, indentID string, processed bool, refundedAmount *float64) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("is_refund_processed", processed).
		Set("refund_processed_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		})

	if processed && refundedAmount != nil {
		// Roll the settled refund into the running total so a later
		// subsequent-refund proposal is computed against what is actually left.
		builder = builder.
			Set("previously_refunded_amount", sq.Expr("previously_refunded_amount + ?::numeric", *refundedAmount)).
			Set("remaining_refundable_amount", sq.Expr(
				"GREATEST(COALESCE(eligible_refund_amount, 0) - previously_refunded_amount - ?::numeric, 0)", *refundedAmount))
	}

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.MarkRefundProcessed [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("mark payment_transaction refund processed: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// ClaimAuthorize atomically claims the row for AuthorizeCollectionActivity and
// records which workflow execution took it. Returns claimed=false when the row
// is not available, so the caller skips a duplicate authorize call (§9).
//
// A row is available only when its stored final_status is SUCCESS — a PENDING
// or FAILED row is never claimed — and authorize_success is still FALSE — that flag, not
// authorize_status, is what makes a second authorize call unthinkable — and one
// of: never attempted (NULL), previously refused (FAILED), or claimed longer
// than pmtgw.authorize.staleafter ago and never resolved, which means the
// activity holding it died. Before migration 042 only the NULL case qualified,
// so a worker that crashed between claiming and finishing locked the row
// permanently and its payment was never authorized — nothing in the system
// could notice, let alone recover.
//
// The staleness window must stay comfortably longer than an authorize call plus
// its Temporal retries, or a slow-but-alive activity gets its row taken from
// underneath it and two authorize calls go out.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) ClaimAuthorize(ctx context.Context, transactionID, indentID, workflowID string) (claimed bool, err error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	staleAfter := r.cfg.GetDuration("pmtgw.authorize.staleafter")
	if staleAfter <= 0 {
		staleAfter = defaultAuthorizeClaimStaleAfter
	}

	query, args, err := dblib.Psql.Update("customer_core.payment_transaction").
		Set("authorize_status", "IN_PROGRESS").
		Set("authorize_claimed_at", sq.Expr("NOW()")).
		Set("authorize_workflow_id", nullableStr(workflowID)).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
			// Only a payment the DB records as SUCCESS may be authorized. The
			// callers check the status they were handed (callback payload, live
			// status-check response), not the row — a PENDING or FAILED row is
			// never claimed, whatever a caller believed (§10a-pending).
			sq.Eq{"final_status": "SUCCESS"},
			// A row already armed for refund is never authorized: booking the
			// collection AND streaming a refund for it is the one wrong outcome
			// the PG's own "was the money received?" check cannot catch. A row
			// someone marked RENDERED (TRUE) but not yet authorized is still
			// claimable — its collection still has to be booked (§10a-refundguard).
			sq.Expr("service_rendered_status IS NOT FALSE"),
			sq.Expr("is_refund_eligible IS NOT TRUE"),
			// The outcome flag is the real guard: once beimscollections has
			// said yes, nothing may claim this row again, whatever
			// authorize_status happens to read.
			sq.Eq{"authorize_success": false},
			// A duplicate Idempotency-Key answer means IMS already processed an
			// earlier request for this payment; only a person may decide next.
			sq.Expr("COALESCE(authorize_response->>'needs_reconciliation', 'false') <> 'true'"),
			sq.Or{
				// Never attempted.
				sq.Eq{"authorize_status": nil},
				// Attempted and refused. Retrying is the point — the previous
				// attempt left no collection authorized.
				sq.Eq{"authorize_status": "FAILED"},
				// Claimed, then abandoned: the activity that set IN_PROGRESS
				// never reached DONE or FAILED, so it died mid-flight. Without
				// this arm such a row stays locked forever and the payment is
				// never authorized.
				//
				// authorize_claimed_at is NULL for a row claimed before
				// migration 042; the comparison below is then NULL (false) and
				// the row is skipped, which is why 042 backfills that column.
				sq.And{
					sq.Eq{"authorize_status": "IN_PROGRESS"},
					sq.Expr("authorize_claimed_at < NOW() - make_interval(secs => ?)", staleAfter.Seconds()),
				},
			},
		}).
		Suffix("RETURNING id").
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build claim authorize query: %w", err)
	}

	var id int64
	err = r.db.Pool.QueryRow(ctx, query, args...).Scan(&id)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	if err != nil {
		log.Error(ctx, "PaymentTransaction.ClaimAuthorize [%s/%s]: %v", transactionID, indentID, err)
		return false, fmt.Errorf("claim authorize: %w", err)
	}
	return true, nil
}

// MarkAuthorizeDone records a successful beimscollections authorize call. This
// is the ONLY writer of authorize_success = TRUE: the flag means "the authorize
// API returned success", never "someone tried".
func (r *PaymentTransactionRepository) MarkAuthorizeDone(ctx context.Context, transactionID, indentID, rawResponse string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("authorize_status", "DONE").
		Set("authorize_success", true).
		Set("authorized_at", sq.Expr("NOW()")).
		Set("authorize_response", nullableJSON(json.RawMessage(rawResponse))).
		// Authorize returned success for EVERY item, so the service behind this
		// payment has been fully delivered. Recorded in the same statement so the
		// Kafka stream fields can never lag behind authorize_success. COALESCE
		// keeps any value already recorded (e.g. by the service-rendered or
		// refund-assessment endpoints); nothing is overwritten.
		Set("service_rendered_status", sq.Expr("COALESCE(service_rendered_status, TRUE)")).
		Set("service_rendered_state", sq.Expr("COALESCE(service_rendered_state, 'RENDERED')")).
		Set("service_rendered_at", sq.Expr("COALESCE(service_rendered_at, NOW())")).
		Set("service_rendered_amount", sq.Expr("COALESCE(service_rendered_amount, transaction_processed_amount, indent_amount)")).
		Set("is_refund_eligible", sq.Expr("COALESCE(is_refund_eligible, FALSE)")).
		Set("eligible_refund_amount", sq.Expr("COALESCE(eligible_refund_amount, 0)")).
		Set("remaining_refundable_amount", sq.Expr("COALESCE(remaining_refundable_amount, 0)")).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.MarkAuthorizeDone [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("mark authorize done: %w", err)
	}
	return nil
}

// MarkAuthorizeFailed records a failed beimscollections authorize call. It
// leaves authorize_success FALSE, and since migration 042 that is what makes
// the row re-claimable: ClaimAuthorize takes FAILED rows directly, with no
// manual reset, so a redelivered callback or a status check that sees an
// unauthorized SUCCESS payment can try again.
func (r *PaymentTransactionRepository) MarkAuthorizeFailed(ctx context.Context, transactionID, indentID, reason string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("authorize_status", "FAILED").
		Set("authorize_response", nullableJSON(json.RawMessage(fmt.Sprintf(`{"error":%q}`, reason)))).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.MarkAuthorizeFailed [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("mark authorize failed: %w", err)
	}
	return nil
}

// MarkAuthorizeFailedWithResponse records an authorize attempt that did not
// record every item — a partial success, or a refusal whose body is worth
// keeping — storing the given JSON as authorize_response. Like
// MarkAuthorizeFailed it leaves authorize_success FALSE and the row
// re-claimable, but it keeps what beimscollections said (and which items
// already went through) instead of an error string, so a retry sends only the
// items still outstanding.
func (r *PaymentTransactionRepository) MarkAuthorizeFailedWithResponse(ctx context.Context, transactionID, indentID string, response json.RawMessage) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("authorize_status", "FAILED").
		Set("authorize_response", nullableJSON(response)).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		})

	if _, err := dblib.Update(ctx, r.db, builder); err != nil {
		log.Error(ctx, "PaymentTransaction.MarkAuthorizeFailedWithResponse [%s/%s]: %v", transactionID, indentID, err)
		return fmt.Errorf("mark authorize failed with response: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// MarkAuthorizeExhausted ends the authorize retries for a payment that was
// collected but could not be booked, and arms the refund in the SAME statement:
// authorize_status FAILED, service not rendered (or PARTIAL when some items
// were booked), is_refund_eligible TRUE with FULL or PARTIAL type and amount,
// and streamed_to_pg_at cleared so the row goes out on the refund stream.
//
// bookedAmount is the sum of total_payable of the items already booked. 0 means
// nothing was booked: FULL refund. Otherwise PARTIAL for collected - booked.
//
// Once is_refund_eligible is TRUE, ClaimAuthorize refuses the row, so it can
// never be booked after being refunded. Returns false when nothing matched
// (already authorized, already refund-armed or processed, or not SUCCESS).
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) MarkAuthorizeExhausted(ctx context.Context, transactionID, indentID string, response json.RawMessage, bookedAmount float64, remarks string) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if bookedAmount < 0 {
		return false, fmt.Errorf("bookedAmount must not be negative")
	}
	state, refundType := ServiceRenderedStateNotRendered, "FULL"
	if bookedAmount > 0 {
		state, refundType = ServiceRenderedStatePartial, "PARTIAL"
	}
	const collected = "COALESCE(transaction_processed_amount, indent_amount)"

	builder := dblib.Psql.Update("customer_core.payment_transaction").
		Set("authorize_status", "FAILED").
		Set("authorize_response", nullableJSON(response)).
		Set("service_rendered_status", false).
		Set("service_rendered_state", state).
		Set("service_rendered_amount", bookedAmount).
		Set("service_rendered_at", sq.Expr("NOW()")).
		Set("eligible_refund_amount", sq.Expr("GREATEST("+collected+" - ?::numeric, 0)", bookedAmount)).
		Set("remaining_refundable_amount", sq.Expr("GREATEST("+collected+" - ?::numeric - previously_refunded_amount, 0)", bookedAmount)).
		Set("is_refund_eligible", true).
		Set("refund_type", refundType).
		Set("refund_amount", sq.Expr("GREATEST("+collected+" - ?::numeric, 0)", bookedAmount)).
		Set("refund_remarks", remarks).
		Set("streamed_to_pg_at", nil).
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
			sq.Eq{"final_status": "SUCCESS"},
			sq.Eq{"authorize_success": false},
			sq.Expr("is_refund_eligible IS NOT TRUE"),
			sq.Expr("is_refund_processed IS NOT TRUE"),
		}).
		Suffix("RETURNING id")

	query, args, err := builder.ToSql()
	if err != nil {
		return false, fmt.Errorf("build mark authorize exhausted query: %w", err)
	}
	var id int64
	err = r.db.Pool.QueryRow(ctx, query, args...).Scan(&id)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	if err != nil {
		log.Error(ctx, "PaymentTransaction.MarkAuthorizeExhausted [%s/%s]: %v", transactionID, indentID, err)
		return false, fmt.Errorf("mark authorize exhausted: %w", err)
	}
	return true, nil
}

// ---------------------------------------------------------------------------
// FindStuckInitiated returns rows still INITIATED/FAILED-to-create or with no
// final_status past olderThan — reconciliation candidates per §7/the
// idx_payment_txn_indent_status partial index. Used only by the reconciliation
// job / the exceptional status-check fallback, never on the hot request path.
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) FindStuckInitiated(ctx context.Context, olderThan time.Duration, limit int) ([]domain.PaymentTransaction, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cutoff := time.Now().Add(-olderThan)

	builder := dblib.Psql.Select(paymentTxnColumns...).
		From("customer_core.payment_transaction").
		Where(sq.And{
			sq.Eq{"indent_status": "INITIATED"},
			// final_status defaults to PENDING (migration 058); NULL covers rows from before it.
			sq.Or{sq.Eq{"final_status": nil}, sq.Eq{"final_status": "PENDING"}},
			sq.Lt{"created_at": cutoff},
		}).
		OrderBy("created_at ASC").
		Limit(uint64(limit))

	results, err := dblib.SelectRows(ctx, r.db, builder, pgx.RowToStructByName[domain.PaymentTransaction])
	if err != nil {
		log.Error(ctx, "PaymentTransaction.FindStuckInitiated: %v", err)
		return nil, err
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// IsAuthorizeSuccessful answers the one question authorize_status cannot: did
// beimscollections /v1/collections/authorize actually return success for this
// transaction?
//
// authorize_status is a claim marker — it reads IN_PROGRESS from the moment an
// activity decides to call out, before any call is made, and it can sit at
// IN_PROGRESS forever if that activity dies. Only authorize_success (migration
// 042, written solely by MarkAuthorizeDone) is an outcome. Callers deciding
// whether a collected payment still needs authorizing must read this, never the
// status column.
//
// A missing row is not an error here: it means there is nothing authorized, so
// it returns false. Every other failure is returned, because a caller that
// cannot tell should not conclude "already done".
// ---------------------------------------------------------------------------
func (r *PaymentTransactionRepository) IsAuthorizeSuccessful(ctx context.Context, transactionID, indentID string) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query, args, err := dblib.Psql.Select("authorize_success").
		From("customer_core.payment_transaction").
		Where(sq.And{
			sq.Eq{"transaction_id": transactionID},
			sq.Eq{"indent_id": indentID},
		}).
		ToSql()
	if err != nil {
		return false, fmt.Errorf("build authorize success query: %w", err)
	}

	var success bool
	err = r.db.Pool.QueryRow(ctx, query, args...).Scan(&success)
	if err == pgx.ErrNoRows {
		return false, nil
	}
	if err != nil {
		log.Error(ctx, "PaymentTransaction.IsAuthorizeSuccessful [%s/%s]: %v", transactionID, indentID, err)
		return false, fmt.Errorf("read authorize success: %w", err)
	}
	return success, nil
}

// defaultAuthorizeClaimStaleAfter is how long an IN_PROGRESS authorize claim is
// honoured before another attempt may take it over. Used when
// pmtgw.authorize.staleafter is unset. Generous on purpose: re-claiming a claim
// whose activity is merely slow means two authorize calls for one payment, and
// a collection authorized twice is a worse failure than one authorized late.
const defaultAuthorizeClaimStaleAfter = 10 * time.Minute

// nullableStr passes an empty string through as SQL NULL, so an unknown
// workflow ID is stored as "no workflow" rather than "".
func nullableStr(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// nullableJSON passes an empty/nil json.RawMessage through as SQL NULL rather
// than an empty byte slice, and lets pgx's native jsonb mapping handle
// non-empty payloads directly (no extra encode step needed — RawMessage is
// already valid JSON bytes).
func nullableJSON(v json.RawMessage) any {
	if len(v) == 0 {
		return nil
	}
	return v
}

// FindActiveIndentForUser returns true if the same user has an active payment
// indent created within the last [window] duration that overlaps with the
// given payment.
//
// Overlap is determined as follows:
//   - If identifiers is non-empty: any value (policy_number or proposal_number)
//     in the new request already appears in an existing active indent's
//     app_params.authorize_items.  Handles multi-policy payments and
//     first-premium (proposal) payments uniformly — even a single shared
//     identifier triggers the block.
//   - If identifiers is empty (authorize_items absent): falls back to matching
//     on user_id + indent_amount.
//
// "Active" means: not FAILED, not refund-eligible, not yet successfully
// authorized.  Used at indent-creation time to block duplicate attempts.
func (r *PaymentTransactionRepository) FindActiveIndentForUser(
	ctx context.Context,
	userID string,
	indentAmount float64,
	identifiers []string,
	window time.Duration,
) (bool, error) {
	var (
		q    string
		args []any
	)

	if len(identifiers) > 0 {
		// Match if ANY identifier (policy_number or proposal_number) in the new
		// request appears in an existing active indent's authorize_items array.
		q = `
			SELECT EXISTS (
				SELECT 1
				FROM customer_core.payment_transaction pt
				WHERE pt.user_id        = $1
				  AND pt.created_at    >= NOW() - make_interval(secs => $2)
				  AND pt.indent_status  IS DISTINCT FROM 'FAILED'
				  AND pt.is_refund_eligible IS NOT TRUE
				  AND pt.authorize_success  IS NOT TRUE
				  AND EXISTS (
					  SELECT 1
					  FROM jsonb_array_elements(pt.app_params->'authorize_items') AS item
					  WHERE item->>'policy_number'  = ANY($3::text[])
					     OR item->>'proposal_number' = ANY($3::text[])
				  )
			)`
		args = []any{userID, window.Seconds(), identifiers}
	} else {
		// Fallback for first-premium payments that have no policy number yet.
		q = `
			SELECT EXISTS (
				SELECT 1
				FROM customer_core.payment_transaction
				WHERE user_id          = $1
				  AND indent_amount    = $2
				  AND created_at      >= NOW() - make_interval(secs => $3)
				  AND indent_status   IS DISTINCT FROM 'FAILED'
				  AND is_refund_eligible IS NOT TRUE
				  AND authorize_success IS NOT TRUE
			)`
		args = []any{userID, indentAmount, window.Seconds()}
	}

	var exists bool
	err := r.db.QueryRow(ctx, q, args...).Scan(&exists)
	return exists, err
}

// ---------------------------------------------------------------------------
// ListTransactionsByUserAndMonth returns a summary list of payment_transaction
// rows for a given user_id in the requested calendar month (e.g. "2026-12").
// Rows are ordered newest first.  The caller derives the display status from
// the combination of final_status / authorize_success / is_refund_eligible /
// is_refund_processed — all four are included in the result set.
// ---------------------------------------------------------------------------

// TxnListRow is a lightweight projection used by the transaction list API.
// Only the fields needed to build the response are fetched — avoids pulling
// the full 60-column row for every list call.
type TxnListRow struct {
	TransactionID    string          `db:"transaction_id"`
	IndentID         *string         `db:"indent_id"`
	IndentAmount     float64         `db:"indent_amount"`
	TransactionNote  string          `db:"transaction_note"`
	AppParams        json.RawMessage `db:"app_params"`
	FinalStatus      *string         `db:"final_status"`
	AuthorizeSuccess bool            `db:"authorize_success"`
	IsRefundEligible  *bool          `db:"is_refund_eligible"`
	IsRefundProcessed *bool          `db:"is_refund_processed"`
	RefundType        *string        `db:"refund_type"`
	RefundAmount      *float64       `db:"refund_amount"`
	CreatedAt         time.Time      `db:"created_at"`
	UpdatedAt         time.Time      `db:"updated_at"`
}

// ListTransactionsByUserAndMonth fetches TxnListRow records for user_id
// whose created_at falls within the given month.  month must be "YYYY-MM".
// Returns an empty slice (never nil) when no rows match.
func (r *PaymentTransactionRepository) ListTransactionsByUserAndMonth(
	ctx context.Context,
	userID string,
	month string, // "YYYY-MM"
) ([]TxnListRow, error) {
	const q = `
		SELECT
			transaction_id,
			indent_id,
			indent_amount,
			transaction_note,
			app_params,
			final_status,
			authorize_success,
			is_refund_eligible,
			is_refund_processed,
			refund_type,
			refund_amount,
			created_at,
			updated_at
		FROM customer_core.payment_transaction
		WHERE user_id   = $1
		  AND to_char(created_at AT TIME ZONE 'Asia/Kolkata', 'YYYY-MM') = $2
		ORDER BY created_at DESC`

	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rows, err := r.db.Query(ctx, q, userID, month)
	if err != nil {
		return nil, fmt.Errorf("ListTransactionsByUserAndMonth: %w", err)
	}
	result, err := pgx.CollectRows(rows, pgx.RowToStructByName[TxnListRow])
	if err != nil {
		return nil, fmt.Errorf("ListTransactionsByUserAndMonth scan: %w", err)
	}
	if result == nil {
		result = []TxnListRow{}
	}
	return result, nil
}
