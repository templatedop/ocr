package postgres

// Missing-documents send-back (migration 053).
//
// A QC reviewer or approver sends a manual name / address change back with a list
// of missing document types. Each type becomes one PENDING row in
// customer_core.missing_document_request and service_request.document_status is
// set to DOCUMENTS_MISSING.
//
//   - Post office (every channel): ReceiveMissingDocs records the documents the
//     customer handed over (no scan yet); when no row is PENDING, document_status
//     becomes DOCUMENTS_RECEIVED and the workflow moves the request to data entry.
//     The scans uploaded there are linked with AttachMissingDocScans; data entry
//     then sends the request to QC.
//   - CP portal: one call uploads the scans and records them (ReceiveMissingDocs
//     with RequireUpload), so the request is ready as soon as nothing is pending.
//
// AutoWithdrawMissingDocs closes the request when the deadline passes with
// documents still not received.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"

	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// ErrNotWaitingForDocuments is returned when a request is not in
// PENDING_DOCUMENTS with document_status = DOCUMENTS_MISSING.
var ErrNotWaitingForDocuments = errors.New("request is not waiting for missing documents")

// MissingDocsNotPendingError lists received document types that were not requested
// (and are not an alternative of a requested type) or were already closed.
type MissingDocsNotPendingError struct {
	DocTypes []string
}

func (e *MissingDocsNotPendingError) Error() string {
	return fmt.Sprintf("document type(s) not pending for this request: %s", strings.Join(e.DocTypes, ", "))
}

// MissingDocsNoUploadError lists received document types for which no scan was
// uploaded after the send-back.
type MissingDocsNoUploadError struct {
	DocTypes []string
}

func (e *MissingDocsNoUploadError) Error() string {
	return fmt.Sprintf("no document uploaded after the send-back for: %s", strings.Join(e.DocTypes, ", "))
}

// SetDocumentsMissingInput is the input for SetDocumentsMissing.
type SetDocumentsMissingInput struct {
	RequestID   string
	Stage       string // QC | APPROVER
	DocTypes    []string
	RequestedBy string
	Remarks     string
	Channel     string
	OfficeID    *int64
}

// ReceiveMissingDocsInput is the input for ReceiveMissingDocs.
type ReceiveMissingDocsInput struct {
	RequestID     string
	RequestType   string
	DocTypes      []string // validated document types received
	ReceivedBy    string
	ReceivedVia   string // upload channel: PostOffice | Portal
	Remarks       string
	RequireUpload bool // a scan of each type must be uploaded after the send-back
}

// ReceiveMissingDocsResult is the outcome of ReceiveMissingDocs.
type ReceiveMissingDocsResult struct {
	Received       []string // document types received in this call, as given (PASSPORT, NEWSPAPER_NOTIFICATION)
	Closed         []string // pending alternatives closed because a group member was received
	Pending        []string // requested document types still not received
	AwaitingUpload []string // received at the post office, scan not yet uploaded in data entry
	AllReceived    bool     // nothing is pending; document_status is now DOCUMENTS_RECEIVED
	ReadyForReview bool     // all received and every scan uploaded; the caller signals the workflow
}

// MissingDocScan is one scan uploaded for a missing document.
type MissingDocScan struct {
	DocType    string
	DocumentID string
}

// AttachMissingDocScansResult is the outcome of AttachMissingDocScans.
type AttachMissingDocScansResult struct {
	Attached       []string // uploaded types linked to a received row
	Pending        []string // requested document types still not received
	AwaitingUpload []string // received, scan still to be uploaded
	ReadyForReview bool     // nothing pending and every scan uploaded; the caller signals the workflow
}

// currentRoundSQL limits missing_document_request rows ($1 = request_id) to the
// latest send-back round.
const currentRoundSQL = `metadata ? 'round'
	    AND (metadata->>'round')::int = (
	        SELECT COALESCE(MAX((m.metadata->>'round')::int), 0)
	          FROM customer_core.missing_document_request m
	         WHERE m.request_id = $1 AND m.metadata ? 'round' AND m.deleted_at IS NULL)`

// awaitingUploadSQL lists the rows of the latest round received at the post office
// whose scan has not been uploaded yet.
const awaitingUploadSQL = `SELECT missing_doc_id::text, document_type::text, COALESCE(metadata->>'received_type', '')
	   FROM customer_core.missing_document_request
	  WHERE request_id = $1 AND status = 'RECEIVED' AND received_document_id IS NULL
	    AND deleted_at IS NULL AND ` + currentRoundSQL + `
	  ORDER BY created_at`

type awaitingRow struct {
	id, docType, receivedType string
}

// label is the document the office recorded as received (PASSPORT for an
// ADDRESS_PROOF row), else the requested type.
func (a awaitingRow) label() string {
	if a.receivedType != "" {
		return a.receivedType
	}
	return a.docType
}

func loadAwaitingUpload(ctx context.Context, tx pgx.Tx, requestID string, forUpdate bool) ([]awaitingRow, error) {
	sql := awaitingUploadSQL
	if forUpdate {
		sql += " FOR UPDATE"
	}
	rows, err := tx.Query(ctx, sql, requestID)
	if err != nil {
		return nil, fmt.Errorf("load rows awaiting upload: %w", err)
	}
	defer rows.Close()
	var out []awaitingRow
	for rows.Next() {
		var a awaitingRow
		if err := rows.Scan(&a.id, &a.docType, &a.receivedType); err != nil {
			return nil, fmt.Errorf("scan row awaiting upload: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func awaitingLabels(rows []awaitingRow) []string {
	out := make([]string, 0, len(rows))
	for _, a := range rows {
		out = append(out, a.label())
	}
	return out
}

func actorIDFromString(s string) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return v
}

func mustJSON(v interface{}) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// insertAuditTx writes one audit_log row inside a transaction.
func insertAuditTx(ctx context.Context, tx pgx.Tx, requestID, actionType, newValue string,
	performedBy int64, channel *string, officeID *int64, remarks *string) error {
	sql, args, err := dblib.Psql.Insert("customer_core.audit_log").
		Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id", "remarks").
		Values(newUUID(), requestID, actionType, newValue, performedBy, channel, officeID, remarks).
		ToSql()
	if err != nil {
		return fmt.Errorf("build audit_log insert: %w", err)
	}
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("insert audit_log: %w", err)
	}
	return nil
}

// insertTransitionTx writes one status_transition_history row inside a transaction.
func insertTransitionTx(ctx context.Context, tx pgx.Tx, requestID, fromStatus, toStatus string,
	reason *string, by int64) error {
	sql, args, err := dblib.Psql.Insert("customer_core.status_transition_history").
		Columns("transition_id", "request_id", "from_status", "to_status", "transition_reason", "transitioned_by").
		Values(newUUID(), requestID, fromStatus, toStatus, reason, by).
		ToSql()
	if err != nil {
		return fmt.Errorf("build status_transition_history insert: %w", err)
	}
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("insert status_transition_history: %w", err)
	}
	return nil
}

// lockRequestStatusTx locks the service_request row and returns its status and
// document_status.
func lockRequestStatusTx(ctx context.Context, tx pgx.Tx, requestID string) (status string, documentStatus *string, err error) {
	err = tx.QueryRow(ctx,
		`SELECT status::text, document_status
		   FROM customer_core.service_request
		  WHERE request_id = $1 AND deleted_at IS NULL
		  FOR UPDATE`, requestID).Scan(&status, &documentStatus)
	return status, documentStatus, err
}

// SetDocumentsMissing moves a request to PENDING_DOCUMENTS / DOCUMENTS_MISSING and
// inserts one PENDING missing_document_request row per document type, in one
// transaction. It returns the send-back round (1 for the first send-back).
//
// Only a request in DATA_ENTRY_IN_PROGRESS (documents listed missing at data
// entry), PENDING_QC or PENDING_APPROVAL is changed. A request already
// in PENDING_DOCUMENTS / DOCUMENTS_MISSING (activity retry after a commit) returns
// the current round unchanged; any other status (e.g. a customer withdrawal raced
// the send-back) returns skipped = true without changing anything.
func (r *ServiceRequestRepository) SetDocumentsMissing(ctx context.Context, in SetDocumentsMissingInput) (round int, skipped bool, err error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	actor := actorIDFromString(in.RequestedBy)

	err = r.db.WithTx(ctx, func(tx pgx.Tx) error {
		fromStatus, docStatus, err := lockRequestStatusTx(ctx, tx, in.RequestID)
		if err != nil {
			return fmt.Errorf("lock service_request: %w", err)
		}

		// Round = highest round so far (kept in metadata) + 1.
		var lastRound int
		if err := tx.QueryRow(ctx,
			`SELECT COALESCE(MAX((metadata->>'round')::int), 0)
			   FROM customer_core.missing_document_request
			  WHERE request_id = $1 AND metadata ? 'round'`, in.RequestID).Scan(&lastRound); err != nil {
			return fmt.Errorf("current send-back round: %w", err)
		}

		if fromStatus == "PENDING_DOCUMENTS" && docStatus != nil && *docStatus == domain.DocumentStatusMissing {
			round = lastRound // already applied (activity retry)
			return nil
		}
		if fromStatus != "PENDING_QC" && fromStatus != "PENDING_APPROVAL" && fromStatus != "DATA_ENTRY_IN_PROGRESS" {
			skipped = true
			return nil
		}
		round = lastRound + 1

		// Close anything left PENDING from an earlier round, including legacy
		// secure-link rows that hold a JSON array of document types.
		if _, err := tx.Exec(ctx,
			`UPDATE customer_core.missing_document_request
			    SET status = 'CANCELLED', updated_at = NOW(), updated_by = $2,
			        metadata = COALESCE(metadata, '{}'::jsonb) || '{"reason":"SUPERSEDED"}'::jsonb
			  WHERE request_id = $1 AND status = 'PENDING' AND deleted_at IS NULL`,
			in.RequestID, actor); err != nil {
			return fmt.Errorf("close earlier pending rows: %w", err)
		}

		if _, err := tx.Exec(ctx,
			`UPDATE customer_core.service_request
			    SET previous_status = status,
			        status = 'PENDING_DOCUMENTS',
			        document_status = 'DOCUMENTS_MISSING',
			        updated_by = $2,
			        updated_at = NOW()
			  WHERE request_id = $1 AND deleted_at IS NULL`,
			in.RequestID, actor); err != nil {
			return fmt.Errorf("set documents missing: %w", err)
		}

		meta := mustJSON(map[string]interface{}{"stage": in.Stage, "round": round})
		var remarks *string
		if strings.TrimSpace(in.Remarks) != "" {
			remarks = &in.Remarks
		}
		for _, docType := range in.DocTypes {
			sql, args, err := dblib.Psql.Insert("customer_core.missing_document_request").
				Columns("request_id", "document_type", "status",
					"requested_by", "message_to_customer", "created_by", "metadata").
				Values(in.RequestID, docType, domain.MissingDocStatusPending,
					actor, remarks, actor, sq.Expr("?::jsonb", meta)).
				ToSql()
			if err != nil {
				return fmt.Errorf("build missing_document_request insert: %w", err)
			}
			if _, err := tx.Exec(ctx, sql, args...); err != nil {
				return fmt.Errorf("insert missing_document_request %s: %w", docType, err)
			}
		}

		reason := fmt.Sprintf("Sent back by %s for missing documents: %s", in.Stage, strings.Join(in.DocTypes, ", "))
		if err := insertTransitionTx(ctx, tx, in.RequestID, fromStatus, "PENDING_DOCUMENTS", &reason, actor); err != nil {
			return err
		}
		var channel *string
		if in.Channel != "" {
			channel = &in.Channel
		}
		newValue := mustJSON(map[string]interface{}{
			"status":            "PENDING_DOCUMENTS",
			"document_status":   domain.DocumentStatusMissing,
			"stage":             in.Stage,
			"round":             round,
			"missing_documents": in.DocTypes,
			"remarks":           in.Remarks,
		})
		return insertAuditTx(ctx, tx, in.RequestID, "MISSING_DOC_REQUESTED", newValue, actor, channel, in.OfficeID, &reason)
	})
	if err != nil {
		log.Error(ctx, "SetDocumentsMissing [%s]: %v", in.RequestID, err)
		return 0, false, err
	}
	return round, skipped, nil
}

type pendingMissingDoc struct {
	id        string
	createdAt time.Time
}

// ReceiveMissingDocs records the document types received.
//
//   - Each received type closes its PENDING row (status RECEIVED).
//   - A type from an AnyOf group (e.g. Gazette / Newspaper) also closes the other
//     pending types of that group (status CANCELLED, reason ALTERNATIVE_RECEIVED).
//     A type received without a row of its own (a newspaper notification when only
//     the gazette was requested) closes that row as RECEIVED, with received_type
//     set to what was actually received.
//   - A specific document of a category (e.g. PASSPORT for ADDRESS_PROOF) closes
//     the category's row; the document actually received is kept in
//     metadata->>'received_type'.
//   - A scan uploaded after the send-back is linked when there is one: of that exact
//     type, or, when the category itself is received (ADDRESS_PROOF), of the
//     category or any of its accepted documents. With RequireUpload (CP portal) a
//     scan is mandatory; without it (post office) the scan follows in data entry.
//   - When nothing is left PENDING, document_status becomes DOCUMENTS_RECEIVED
//     (AllReceived) and the caller signals the workflow: straight back to the stage
//     that asked when every scan is already in (ReadyForReview — CP portal), else
//     to the data-entry stage for the scans.
//
// The service_request row is locked for the whole transaction, so a concurrent
// confirmation or the auto-withdraw timer cannot both win.
func (r *ServiceRequestRepository) ReceiveMissingDocs(ctx context.Context, in ReceiveMissingDocsInput) (*ReceiveMissingDocsResult, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	actor := actorIDFromString(in.ReceivedBy)
	result := &ReceiveMissingDocsResult{}
	// bizErr carries a business-rule error out of the transaction unchanged, so the
	// caller can map it to a 409/422 whatever WithTx does to returned errors.
	var bizErr error

	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		status, docStatus, err := lockRequestStatusTx(ctx, tx, in.RequestID)
		if err != nil {
			return fmt.Errorf("lock service_request: %w", err)
		}
		if status != "PENDING_DOCUMENTS" || docStatus == nil || *docStatus != domain.DocumentStatusMissing {
			bizErr = ErrNotWaitingForDocuments
			return bizErr
		}

		rows, err := tx.Query(ctx,
			`SELECT missing_doc_id::text, document_type::text, created_at
			   FROM customer_core.missing_document_request
			  WHERE request_id = $1 AND status = 'PENDING' AND deleted_at IS NULL
			  ORDER BY created_at
			  FOR UPDATE`, in.RequestID)
		if err != nil {
			return fmt.Errorf("load pending rows: %w", err)
		}
		pending := map[string]pendingMissingDoc{}
		var pendingOrder []string
		for rows.Next() {
			var id, docType string
			var createdAt time.Time
			if err := rows.Scan(&id, &docType, &createdAt); err != nil {
				rows.Close()
				return fmt.Errorf("scan pending row: %w", err)
			}
			if _, dup := pending[docType]; !dup {
				pendingOrder = append(pendingOrder, docType)
			}
			pending[docType] = pendingMissingDoc{id: id, createdAt: createdAt}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate pending rows: %w", err)
		}

		// Decide what each received type closes.
		type closeAction struct {
			rowType    string // pending row being closed
			received   string // document type actually received
			isReceived bool   // true: RECEIVED; false: CANCELLED as alternative
		}
		var actions []closeAction
		closing := map[string]bool{}
		var notPending []string
		// match is the requested type each received type answers: the category for
		// a specific document (PASSPORT → ADDRESS_PROOF), otherwise the type itself.
		match := make(map[string]string, len(in.DocTypes))
		for _, rec := range in.DocTypes {
			match[rec] = domain.NFSDocMatchType(in.RequestType, rec)
		}
		// Pass 1: exact matches first, so the order of received_documents does not
		// matter (e.g. [NEWSPAPER, GAZETTE] with only GAZETTE pending).
		exact := map[string]bool{}
		for _, rec := range in.DocTypes {
			m := match[rec]
			if _, ok := pending[m]; ok && !closing[m] {
				actions = append(actions, closeAction{rowType: m, received: rec, isReceived: true})
				closing[m] = true
				exact[m] = true
			}
		}
		// Pass 2: alternatives. A received type with a row of its own closes the
		// pending alternatives of its group (CANCELLED); one without a row of its own
		// takes the first pending alternative's row (RECEIVED) and closes the rest. A
		// type whose group was satisfied in this call is accepted too.
		for _, rec := range in.DocTypes {
			m := match[rec]
			matched := exact[m]
			for _, alt := range domain.NFSDocAlternatives(in.RequestType, m) {
				if _, ok := pending[alt]; ok && !closing[alt] {
					actions = append(actions, closeAction{rowType: alt, received: rec, isReceived: !matched})
					closing[alt] = true
					matched = true
				} else if closing[alt] {
					matched = true
				}
			}
			if !matched {
				notPending = append(notPending, rec)
			}
		}
		if len(notPending) > 0 {
			bizErr = &MissingDocsNotPendingError{DocTypes: notPending}
			return bizErr
		}

		// Scan check: each received type needs an upload after the send-back.
		roundStart := time.Time{}
		for _, p := range pending {
			if roundStart.IsZero() || p.createdAt.Before(roundStart) {
				roundStart = p.createdAt
			}
		}
		uploadIDs := map[string]*string{}
		uploadTypes := map[string]string{}
		var noUpload []string
		for _, rec := range in.DocTypes {
			since := roundStart
			for _, a := range actions {
				if a.received == rec {
					since = pending[a.rowType].createdAt
					break
				}
			}
			// ADDRESS_PROOF is satisfied by an upload of any accepted address proof;
			// a specific document (PASSPORT) needs an upload of that document.
			acceptedUploads := domain.NFSDocAcceptedUploads(in.RequestType, rec)
			var docID, docType string
			err := tx.QueryRow(ctx,
				`SELECT document_id::text, document_type::text
				   FROM customer_core.document_upload
				  WHERE request_id = $1
				    AND document_type::text = ANY($2)
				    AND deleted_at IS NULL
				    AND created_at >= $3
				  ORDER BY created_at DESC
				  LIMIT 1`, in.RequestID, acceptedUploads, since).Scan(&docID, &docType)
			switch {
			case err == nil:
				id := docID
				uploadIDs[rec] = &id
				uploadTypes[rec] = docType
			case errors.Is(err, pgx.ErrNoRows):
				if in.RequireUpload {
					noUpload = append(noUpload, rec)
				}
			default:
				return fmt.Errorf("check upload for %s: %w", rec, err)
			}
		}
		if len(noUpload) > 0 {
			bizErr = &MissingDocsNoUploadError{DocTypes: noUpload}
			return bizErr
		}

		var via *string
		if in.ReceivedVia != "" {
			via = &in.ReceivedVia
		}
		for _, a := range actions {
			row := pending[a.rowType]
			if a.isReceived {
				receivedType := a.received
				if t := uploadTypes[a.received]; t != "" {
					receivedType = t
				}
				receivedMeta := mustJSON(map[string]string{"received_type": receivedType})
				if _, err := tx.Exec(ctx,
					`UPDATE customer_core.missing_document_request
					    SET status = 'RECEIVED', received_at = NOW(), received_via = $2,
					        received_document_id = $3, updated_by = $4, updated_at = NOW(),
					        metadata = COALESCE(metadata, '{}'::jsonb) || $5::jsonb
					  WHERE missing_doc_id = $1`,
					row.id, via, uploadIDs[a.received], actor, receivedMeta); err != nil {
					return fmt.Errorf("mark %s received: %w", a.rowType, err)
				}
				result.Received = append(result.Received, a.received)
				continue
			}
			meta := mustJSON(map[string]string{"reason": "ALTERNATIVE_RECEIVED", "alternative": a.received})
			if _, err := tx.Exec(ctx,
				`UPDATE customer_core.missing_document_request
				    SET status = 'CANCELLED', updated_by = $2, updated_at = NOW(),
				        metadata = COALESCE(metadata, '{}'::jsonb) || $3::jsonb
				  WHERE missing_doc_id = $1`,
				row.id, actor, meta); err != nil {
				return fmt.Errorf("close alternative %s: %w", a.rowType, err)
			}
			result.Closed = append(result.Closed, a.rowType)
		}
		for _, t := range pendingOrder {
			if !closing[t] {
				result.Pending = append(result.Pending, t)
			}
		}
		result.AllReceived = len(result.Pending) == 0
		awaiting, err := loadAwaitingUpload(ctx, tx, in.RequestID, false)
		if err != nil {
			return err
		}
		result.AwaitingUpload = awaitingLabels(awaiting)
		result.ReadyForReview = result.AllReceived && len(awaiting) == 0

		// audit action_type uses an existing value (DOCUMENT_VERIFIED); the event is in new_value.
		event := "PARTIAL_DOCUMENTS_RECEIVED"
		if result.AllReceived {
			event = "DOCUMENTS_RECEIVED"
			if _, err := tx.Exec(ctx,
				`UPDATE customer_core.service_request
				    SET document_status = 'DOCUMENTS_RECEIVED', updated_by = $2, updated_at = NOW()
				  WHERE request_id = $1 AND document_status = 'DOCUMENTS_MISSING'`,
				in.RequestID, actor); err != nil {
				return fmt.Errorf("set documents received: %w", err)
			}
		}
		var remarks *string
		if strings.TrimSpace(in.Remarks) != "" {
			remarks = &in.Remarks
		}
		newValue := mustJSON(map[string]interface{}{
			"event":           event,
			"received":        result.Received,
			"closed":          result.Closed,
			"pending":         result.Pending,
			"awaiting_upload": result.AwaitingUpload,
			"received_via":    in.ReceivedVia,
		})
		return insertAuditTx(ctx, tx, in.RequestID, "DOCUMENT_VERIFIED", newValue, actor, nil, nil, remarks)
	})
	if bizErr != nil {
		return nil, bizErr
	}
	if err != nil {
		log.Error(ctx, "ReceiveMissingDocs [%s]: %v", in.RequestID, err)
		return nil, err
	}
	return result, nil
}

// AttachMissingDocScans links scans uploaded in data entry to the missing-document
// rows already recorded as received at the post office (see
// domain.ScanMatchesReceived). A scan that answers no such row is left unlinked;
// data entry checks the types before uploading. ReadyForReview is true when nothing
// is pending and every received row has its scan; data entry then sends the
// request to QC.
func (r *ServiceRequestRepository) AttachMissingDocScans(ctx context.Context, requestID, requestType string, scans []MissingDocScan, uploadedBy string) (*AttachMissingDocScansResult, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	actor := actorIDFromString(uploadedBy)
	result := &AttachMissingDocScansResult{}
	var bizErr error

	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		status, docStatus, err := lockRequestStatusTx(ctx, tx, requestID)
		if err != nil {
			return fmt.Errorf("lock service_request: %w", err)
		}
		if (status != "PENDING_DOCUMENTS" && status != "DATA_ENTRY_IN_PROGRESS") || docStatus == nil ||
			(*docStatus != domain.DocumentStatusMissing && *docStatus != domain.DocumentStatusReceived) {
			bizErr = ErrNotWaitingForDocuments
			return bizErr
		}

		awaiting, err := loadAwaitingUpload(ctx, tx, requestID, true)
		if err != nil {
			return err
		}
		used := map[string]bool{}
		for _, sc := range scans {
			for _, a := range awaiting {
				if used[a.id] || !domain.ScanMatchesReceived(requestType, sc.DocType, a.docType, a.receivedType) {
					continue
				}
				meta := mustJSON(map[string]string{"received_type": sc.DocType})
				if _, err := tx.Exec(ctx,
					`UPDATE customer_core.missing_document_request
					    SET received_document_id = $2, updated_by = $3, updated_at = NOW(),
					        metadata = COALESCE(metadata, '{}'::jsonb) || $4::jsonb
					  WHERE missing_doc_id = $1`,
					a.id, sc.DocumentID, actor, meta); err != nil {
					return fmt.Errorf("attach scan for %s: %w", a.docType, err)
				}
				used[a.id] = true
				result.Attached = append(result.Attached, sc.DocType)
				break
			}
		}
		for _, a := range awaiting {
			if !used[a.id] {
				result.AwaitingUpload = append(result.AwaitingUpload, a.label())
			}
		}

		rows, err := tx.Query(ctx,
			`SELECT document_type::text FROM customer_core.missing_document_request
			  WHERE request_id = $1 AND status = 'PENDING' AND deleted_at IS NULL
			  ORDER BY created_at`, requestID)
		if err != nil {
			return fmt.Errorf("load pending rows: %w", err)
		}
		for rows.Next() {
			var t string
			if err := rows.Scan(&t); err != nil {
				rows.Close()
				return fmt.Errorf("scan pending row: %w", err)
			}
			result.Pending = append(result.Pending, t)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate pending rows: %w", err)
		}
		result.ReadyForReview = len(result.Pending) == 0 && len(result.AwaitingUpload) == 0

		if len(result.Attached) == 0 {
			return nil
		}
		event := "SCANS_UPLOADED"
		if result.ReadyForReview {
			event = "DOCUMENTS_READY_FOR_REVIEW"
		}
		newValue := mustJSON(map[string]interface{}{
			"event":           event,
			"attached":        result.Attached,
			"pending":         result.Pending,
			"awaiting_upload": result.AwaitingUpload,
		})
		return insertAuditTx(ctx, tx, requestID, "DOCUMENT_VERIFIED", newValue, actor, nil, nil, nil)
	})
	if bizErr != nil {
		return nil, bizErr
	}
	if err != nil {
		log.Error(ctx, "AttachMissingDocScans [%s]: %v", requestID, err)
		return nil, err
	}
	return result, nil
}

// MissingDocsAwaitingUpload returns the documents of the latest send-back round
// that were received at the post office but whose scan is not uploaded yet, as
// (requested type, received type) pairs.
func (r *ServiceRequestRepository) MissingDocsAwaitingUpload(ctx context.Context, requestID string) ([][2]string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rows, err := r.db.Query(ctx, awaitingUploadSQL, requestID)
	if err != nil {
		log.Error(ctx, "MissingDocsAwaitingUpload [%s]: %v", requestID, err)
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var id, docType, receivedType string
		if err := rows.Scan(&id, &docType, &receivedType); err != nil {
			return nil, err
		}
		out = append(out, [2]string{docType, receivedType})
	}
	return out, rows.Err()
}

// Outcomes of AutoWithdrawMissingDocs.
const (
	AutoWithdrawDone             = "WITHDRAWN"          // withdrawn now
	AutoWithdrawAlreadyWithdrawn = "ALREADY_WITHDRAWN"  // an earlier attempt already withdrew it (activity retry)
	AutoWithdrawDocsReceived     = "DOCUMENTS_RECEIVED" // documents were confirmed in time; do not withdraw
	AutoWithdrawNotApplicable    = "NOT_APPLICABLE"     // request moved on some other way (e.g. customer withdrawal)
)

// AutoWithdrawMissingDocs withdraws a request whose missing documents were not
// received in time. It withdraws only a request still in PENDING_DOCUMENTS /
// DOCUMENTS_MISSING, so a last-moment confirmation wins; the outcome tells the
// workflow what it found.
func (r *ServiceRequestRepository) AutoWithdrawMissingDocs(ctx context.Context, requestID, reason string) (string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	outcome := AutoWithdrawNotApplicable
	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		status, docStatus, err := lockRequestStatusTx(ctx, tx, requestID)
		if err != nil {
			return fmt.Errorf("lock service_request: %w", err)
		}
		missing := docStatus != nil && *docStatus == domain.DocumentStatusMissing
		received := docStatus != nil && *docStatus == domain.DocumentStatusReceived
		switch {
		case status == "PENDING_DOCUMENTS" && missing:
			// withdraw below
		case status == "PENDING_DOCUMENTS" && received:
			outcome = AutoWithdrawDocsReceived
			return nil
		case status == "WITHDRAWN" && missing:
			var prevReason *string
			if err := tx.QueryRow(ctx,
				`SELECT rejection_reason FROM customer_core.service_request WHERE request_id = $1`,
				requestID).Scan(&prevReason); err != nil {
				return fmt.Errorf("read rejection_reason: %w", err)
			}
			if prevReason != nil && strings.HasPrefix(*prevReason, "Auto-withdrawn") {
				outcome = AutoWithdrawAlreadyWithdrawn
			}
			return nil
		default:
			return nil
		}
		if _, err := tx.Exec(ctx,
			`UPDATE customer_core.service_request
			    SET previous_status = status,
			        status = 'WITHDRAWN',
			        rejection_reason = $2,
			        updated_at = NOW()
			  WHERE request_id = $1`, requestID, reason); err != nil {
			return fmt.Errorf("withdraw request: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE customer_core.missing_document_request
			    SET status = 'EXPIRED', updated_at = NOW()
			  WHERE request_id = $1 AND status = 'PENDING' AND deleted_at IS NULL`, requestID); err != nil {
			return fmt.Errorf("expire pending rows: %w", err)
		}
		if err := insertTransitionTx(ctx, tx, requestID, status, "WITHDRAWN", &reason, 0); err != nil {
			return err
		}
		newValue := mustJSON(map[string]string{"status": "WITHDRAWN", "event": "AUTO_WITHDRAWN", "reason": reason})
		if err := insertAuditTx(ctx, tx, requestID, "WITHDRAWN", newValue, 0, nil, nil, &reason); err != nil {
			return err
		}
		outcome = AutoWithdrawDone
		return nil
	})
	if err != nil {
		log.Error(ctx, "AutoWithdrawMissingDocs [%s]: %v", requestID, err)
		return "", err
	}
	return outcome, nil
}

// CancelPendingMissingDocs closes every PENDING missing-document row of a request
// (used when the customer withdraws while documents are awaited).
func (r *ServiceRequestRepository) CancelPendingMissingDocs(ctx context.Context, requestID, reason string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	meta := mustJSON(map[string]string{"reason": reason})
	if _, err := r.db.Exec(ctx,
		`UPDATE customer_core.missing_document_request
		    SET status = 'CANCELLED', updated_at = NOW(),
		        metadata = COALESCE(metadata, '{}'::jsonb) || $2::jsonb
		  WHERE request_id = $1 AND status = 'PENDING' AND deleted_at IS NULL`,
		requestID, meta); err != nil {
		log.Error(ctx, "CancelPendingMissingDocs [%s]: %v", requestID, err)
		return err
	}
	return nil
}

// MarkMissingDocReminderSent increments reminder_count on the pending rows.
func (r *ServiceRequestRepository) MarkMissingDocReminderSent(ctx context.Context, requestID string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.missing_document_request").
		Set("reminder_count", sq.Expr("reminder_count + 1")).
		Set("last_reminder_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"request_id": requestID},
			sq.Eq{"status": domain.MissingDocStatusPending},
			sq.Eq{"deleted_at": nil},
		})
	if _, err := dblib.Update(ctx, r.db, b); err != nil {
		log.Error(ctx, "MarkMissingDocReminderSent [%s]: %v", requestID, err)
		return err
	}
	return nil
}

// ListMissingDocs returns every missing-document row of a request, latest round
// first.
func (r *ServiceRequestRepository) ListMissingDocs(ctx context.Context, requestID string) ([]domain.MissingDocumentItem, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select(
		"missing_doc_id::text AS missing_doc_id",
		"document_type::text AS document_type",
		"status::text AS status",
		"metadata->>'stage' AS stage",
		"COALESCE((metadata->>'round')::int, link_generation_count, 1) AS round",
		"requested_by::text AS requested_by",
		"created_at AS requested_at",
		"received_at",
		"received_via::text AS received_via",
		"received_document_id::text AS received_document_id",
		"COALESCE(reminder_count, 0) AS reminder_count",
		"last_reminder_at",
		"metadata->>'reason' AS close_reason",
		"metadata->>'received_type' AS received_type",
	).
		From("customer_core.missing_document_request").
		Where(sq.And{
			sq.Eq{"request_id": requestID},
			sq.Eq{"deleted_at": nil},
			sq.Expr("document_type::text NOT LIKE '[%'"),
		}).
		OrderBy("created_at DESC")

	items, err := dblib.SelectRows(ctx, r.db, b, pgx.RowToStructByNameLax[domain.MissingDocumentItem])
	if err != nil {
		log.Error(ctx, "ListMissingDocs [%s]: %v", requestID, err)
		return nil, err
	}
	for i := range items {
		items[i].DocumentName = domain.NFSDocLabel(items[i].DocumentType)
	}
	return items, nil
}

// PendingMissingDocTypes returns the document types still PENDING for a request.
func (r *ServiceRequestRepository) PendingMissingDocTypes(ctx context.Context, requestID string) ([]string, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rows, err := r.db.Query(ctx,
		`SELECT document_type::text
		   FROM customer_core.missing_document_request
		  WHERE request_id = $1 AND status = 'PENDING' AND deleted_at IS NULL
		  ORDER BY created_at`, requestID)
	if err != nil {
		log.Error(ctx, "PendingMissingDocTypes [%s]: %v", requestID, err)
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
