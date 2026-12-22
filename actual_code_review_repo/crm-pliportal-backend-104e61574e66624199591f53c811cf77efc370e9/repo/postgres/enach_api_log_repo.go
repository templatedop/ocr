// Package postgres — enach_api_log repository (migration 038).
//
// Insert-only raw capture of every SBI e-Mandate call leg: the outbound
// registration payload, SBI's inbound response, and each Double Verification
// exchange. This table is the "sufficient logs for all transactions" evidence
// the SRGD's Vendor Site Compliance Certificate requires (plan §9.5), so the
// application never updates or deletes a row.
//
// Payload discipline (plan §9.4): store the ENCRYPTED envelope plus a MASKED
// decrypted copy. The unmasked plaintext carries the debtor's account number
// and must not be persisted or logged. Use sbicrypto.MaskPipeString before
// handing anything to this repository.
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

// EnachAPILogRepository handles insert-only operations for
// customer_core.enach_api_log.
type EnachAPILogRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewEnachAPILogRepository constructs the repository.
func NewEnachAPILogRepository(db *dblib.DB, cfg *config.Config) *EnachAPILogRepository {
	return &EnachAPILogRepository{db: db, cfg: cfg}
}

// Insert writes one audit record.
//
// Call sites must treat a logging failure as NON-FATAL to the primary flow —
// log it and continue. Losing an audit row is bad; abandoning a mandate
// registration the customer has already been charged Re. 1 for because the
// audit insert failed is worse.
func (r *EnachAPILogRepository) Insert(ctx context.Context, entry *domain.EnachAPILog) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	query := dblib.Psql.Insert("customer_core.enach_api_log").
		Columns(
			"ref_no", "sbi_ref_no", "api_name", "direction",
			"http_status", "request_payload", "response_payload",
			"checksum_valid", "error_message",
		).
		Values(
			entry.RefNo, entry.SBIRefNo, entry.APIName, entry.Direction,
			entry.HTTPStatus, nullableJSON(entry.RequestPayload), nullableJSON(entry.ResponsePayload),
			entry.ChecksumValid, entry.ErrorMessage,
		)

	if _, err := dblib.Insert(ctx, r.db, query); err != nil {
		log.Error(ctx, "EnachAPILog.Insert [ref=%s api=%s]: %v",
			derefStr(entry.RefNo), entry.APIName, err)
		return fmt.Errorf("insert enach_api_log: %w", err)
	}
	return nil
}

// EnachLogEntry is the convenience shape call sites assemble.
//
// Request and Response are marshalled to JSONB. Both MUST already be masked —
// this type cannot tell a masked payload from an unmasked one.
type EnachLogEntry struct {
	RefNo         string
	SBIRefNo      string
	APIName       string
	Direction     string
	HTTPStatus    *int
	Request       any
	Response      any
	ChecksumValid *bool
	Err           error
}

// Write marshals and inserts an EnachLogEntry.
func (r *EnachAPILogRepository) Write(ctx context.Context, e EnachLogEntry) error {
	entry := &domain.EnachAPILog{
		APIName:       e.APIName,
		Direction:     e.Direction,
		HTTPStatus:    e.HTTPStatus,
		ChecksumValid: e.ChecksumValid,
	}
	if e.RefNo != "" {
		entry.RefNo = &e.RefNo
	}
	if e.SBIRefNo != "" {
		entry.SBIRefNo = &e.SBIRefNo
	}
	if e.Err != nil {
		msg := e.Err.Error()
		if len(msg) > 1000 {
			msg = msg[:1000]
		}
		entry.ErrorMessage = &msg
	}
	if e.Request != nil {
		if b, err := json.Marshal(e.Request); err == nil {
			entry.RequestPayload = b
		}
	}
	if e.Response != nil {
		if b, err := json.Marshal(e.Response); err == nil {
			entry.ResponsePayload = b
		}
	}
	return r.Insert(ctx, entry)
}

// EnachBoolPtr returns a pointer to b — for the ChecksumValid tri-state, where nil
// means "this leg carried no checksum to verify" and false is a security event.
func EnachBoolPtr(b bool) *bool { return &b }
