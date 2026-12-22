// Package postgres — payment_gateway_api_log repository (migration 032).
//
// Insert-only raw request/response capture for every outbound PMTGW call
// (indent create, status check) and inbound callback, per the integration
// doc's "Request and response logs should be saved for analysis" note.
// client.PMTGWClient logs for live debugging via n-api-log; this table is the
// durable audit trail (see docs/PMTGW_Backend_Implementation.md §5).
package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// PaymentGatewayAPILogRepository handles insert-only operations for
// customer_core.payment_gateway_api_log.
type PaymentGatewayAPILogRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewPaymentGatewayAPILogRepository constructs the repository.
func NewPaymentGatewayAPILogRepository(db *dblib.DB, cfg *config.Config) *PaymentGatewayAPILogRepository {
	return &PaymentGatewayAPILogRepository{db: db, cfg: cfg}
}

// Insert writes a single raw request/response/error record. Call sites should
// treat a logging failure as non-fatal to the primary flow (log and continue)
// since this table is an audit trail, not part of the transactional path.
func (r *PaymentGatewayAPILogRepository) Insert(ctx context.Context, entry *domain.PaymentGatewayAPILog) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := dblib.Psql.Insert("customer_core.payment_gateway_api_log").
		Columns(
			"transaction_id", "indent_id", "api_name", "direction",
			"http_status", "request_payload", "response_payload", "error_message",
		).
		Values(
			entry.TransactionID, entry.IndentID, entry.APIName, entry.Direction,
			entry.HTTPStatus, nullableJSON(entry.RequestPayload), nullableJSON(entry.ResponsePayload), entry.ErrorMessage,
		)

	if _, err := dblib.Insert(ctx, r.db, query); err != nil {
		log.Error(ctx, "PaymentGatewayAPILog.Insert [%s/%s api=%s]: %v",
			derefStr(entry.TransactionID), derefStr(entry.IndentID), entry.APIName, err)
		return fmt.Errorf("insert payment_gateway_api_log: %w", err)
	}
	return nil
}

// InsertJSON is a convenience wrapper for callers that already have the
// request/response as arbitrary Go values rather than json.RawMessage.
func (r *PaymentGatewayAPILogRepository) InsertJSON(
	ctx context.Context,
	transactionID, indentID *string,
	apiName, direction string,
	httpStatus *int,
	request, response any,
	errMsg *string,
) error {
	entry := &domain.PaymentGatewayAPILog{
		TransactionID: transactionID,
		IndentID:      indentID,
		APIName:       apiName,
		Direction:     direction,
		HTTPStatus:    httpStatus,
		ErrorMessage:  errMsg,
	}
	if request != nil {
		if b, err := json.Marshal(request); err == nil {
			entry.RequestPayload = b
		}
	}
	if response != nil {
		if b, err := json.Marshal(response); err == nil {
			entry.ResponsePayload = b
		}
	}
	return r.Insert(ctx, entry)
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
