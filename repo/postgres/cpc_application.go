package postgres

import (
	"context"
	"customer-service/core/domain"
	"customer-service/core/workflowdto"
	"encoding/json"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/jackc/pgx/v5"
	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
)

type CPCApplicationRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

func NewCPCApplicationRepository(db *dblib.DB, cfg *config.Config) *CPCApplicationRepository {
	return &CPCApplicationRepository{db: db, cfg: cfg}
}

const cpcApplicationTable = "customer_core.cpc_application"

// ═════════════════════════════════════════════════════════════════
// Stage — insert pending application row
// ═════════════════════════════════════════════════════════════════

func (r *CPCApplicationRepository) Stage(
	ctx context.Context,
	in workflowdto.StageCPCApplicationInput,
) (workflowdto.StageCPCApplicationOutput, error) {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	payloadJSON, err := json.Marshal(in.Payload)
	if err != nil {
		return workflowdto.StageCPCApplicationOutput{}, fmt.Errorf("marshal payload: %w", err)
	}

	dob, err := time.Parse("2006-01-02", in.Payload.Identity.DOB)
	if err != nil {
		return workflowdto.StageCPCApplicationOutput{}, fmt.Errorf("parse dob: %w", err)
	}

	deadline, err := time.Parse(time.RFC3339, in.DecisionDeadline)
	if err != nil {
		return workflowdto.StageCPCApplicationOutput{}, fmt.Errorf("parse deadline: %w", err)
	}

	var aadhaarMasked, panMasked *string
	if in.Payload.Documents != nil {
		if in.Payload.Documents.Aadhaar != "" {
			//v := in.Payload.Documents.AadhaarMasked
			v := maskAadhaar(in.Payload.Documents.Aadhaar)
			aadhaarMasked = &v
		}
		if in.Payload.Documents.PAN != "" {
			v := maskPAN(in.Payload.Documents.PAN)
			panMasked = &v
		}
	}

	query := sq.Insert(cpcApplicationTable).
		Columns(
			"application_number", "idempotency_key",
			"workflow_id", "workflow_run_id",
			"status", "product_type",
			"first_name", "middle_name", "last_name",
			"date_of_birth", "gender",
			"aadhaar_masked", "pan_masked",
			"payload",
			"id_proof_object_key", "id_proof_document_type",
			"id_proof_file_name", "id_proof_mime_type", "id_proof_size_bytes",
			"address_proof_object_key", "address_proof_document_type",
			"address_proof_file_name", "address_proof_mime_type", "address_proof_size_bytes",
			"decision_deadline",
		).
		Values(
			"APP-"+in.IdempotencyKey, in.IdempotencyKey,
			in.WorkflowID, in.WorkflowRunID,
			"PENDING_REVIEW", in.Payload.ProductType,
			in.Payload.Identity.FirstName,
			dblib.NullString(in.Payload.Identity.MiddleName),
			dblib.NullString(in.Payload.Identity.LastName),
			dob, in.Payload.Identity.Gender,
			aadhaarMasked, panMasked,
			payloadJSON,
			in.UploadResult.IDProofKey, in.Payload.KYC.IDProof.DocumentType,
			in.Payload.KYC.IDProof.FileName, in.Payload.KYC.IDProof.MimeType,
			in.UploadResult.IDProofSize,
			in.UploadResult.AddressProofKey, in.Payload.KYC.AddressProof.DocumentType,
			in.Payload.KYC.AddressProof.FileName, in.Payload.KYC.AddressProof.MimeType,
			in.UploadResult.AddressProofSize,
			deadline,
		).
		Suffix("RETURNING application_id, application_number").
		PlaceholderFormat(sq.Dollar)

	sql, args, err := query.ToSql()
	if err != nil {
		return workflowdto.StageCPCApplicationOutput{}, err
	}

	var out workflowdto.StageCPCApplicationOutput
	if err := r.db.Pool.QueryRow(ctx, sql, args...).Scan(
		&out.ApplicationID, &out.ApplicationNumber,
	); err != nil {
		return workflowdto.StageCPCApplicationOutput{}, fmt.Errorf("stage cpc app: %w", err)
	}
	return out, nil
}

// ═════════════════════════════════════════════════════════════════
// Finalize — mark APPROVED/REJECTED/EXPIRED
// ═════════════════════════════════════════════════════════════════

func (r *CPCApplicationRepository) Finalize(
	ctx context.Context,
	applicationID int64,
	status string,
	customerID int64,
	reviewedBy int64,
	notes string,
	rejectionReason string,
) error {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	upd := sq.Update(cpcApplicationTable).
		Set("status", status).
		Set("reviewed_at", sq.Expr("NOW()")).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"application_id": applicationID}).
		PlaceholderFormat(sq.Dollar)

	if customerID > 0 {
		upd = upd.Set("customer_id", customerID)
	}
	if reviewedBy > 0 {
		upd = upd.Set("reviewed_by", reviewedBy)
		upd = upd.Set("updated_by", reviewedBy)
	}
	if notes != "" {
		upd = upd.Set("review_notes", notes)
	}
	if rejectionReason != "" {
		upd = upd.Set("rejection_reason", rejectionReason)
	}

	sqlStr, args, err := upd.ToSql()
	if err != nil {
		return err
	}
	if _, err := r.db.Pool.Exec(ctx, sqlStr, args...); err != nil {
		return fmt.Errorf("finalize cpc app: %w", err)
	}
	return nil
}

// ═════════════════════════════════════════════════════════════════
// FindByID — full application detail
// ═════════════════════════════════════════════════════════════════

func (r *CPCApplicationRepository) FindByID(
	ctx context.Context,
	applicationID int64,
) (domain.CPCApplication, error) {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutLow"))
	defer cancel()

	query := sq.Select(
		"application_id", "application_number",
		"idempotency_key", "workflow_id", "workflow_run_id",
		"status::text AS status", "product_type",
		"first_name", "middle_name", "last_name",
		"date_of_birth", "gender",
		"aadhaar_masked", "pan_masked",
		"payload",
		"id_proof_object_key",
		"id_proof_document_type::text AS id_proof_document_type",
		"id_proof_file_name", "id_proof_mime_type", "id_proof_size_bytes",
		"address_proof_object_key",
		"address_proof_document_type::text AS address_proof_document_type",
		"address_proof_file_name", "address_proof_mime_type", "address_proof_size_bytes",
		"customer_id", "reviewed_by", "reviewed_at", "review_notes", "rejection_reason",
		"submitted_at", "decision_deadline",
		"created_at", "updated_at",
	).
		From(cpcApplicationTable).
		Where(sq.Eq{"application_id": applicationID}).
		PlaceholderFormat(sq.Dollar)

	sqlStr, args, err := query.ToSql()
	if err != nil {
		return domain.CPCApplication{}, err
	}

	var app domain.CPCApplication
	rows, err := r.db.Pool.Query(ctx, sqlStr, args...)
	if err != nil {
		return domain.CPCApplication{}, err
	}
	defer rows.Close()

	if !rows.Next() {
		return domain.CPCApplication{}, pgx.ErrNoRows
	}

	if err := rows.Scan(
		&app.ApplicationID, &app.ApplicationNumber,
		&app.IdempotencyKey, &app.WorkflowID, &app.WorkflowRunID,
		&app.Status, &app.ProductType,
		&app.FirstName, &app.MiddleName, &app.LastName,
		&app.DateOfBirth, &app.Gender,
		&app.AadhaarMasked, &app.PANMasked,
		&app.Payload,
		&app.IDProofObjectKey, &app.IDProofDocumentType,
		&app.IDProofFileName, &app.IDProofMimeType, &app.IDProofSizeBytes,
		&app.AddressProofObjectKey, &app.AddressProofDocumentType,
		&app.AddressProofFileName, &app.AddressProofMimeType, &app.AddressProofSizeBytes,
		&app.CustomerID, &app.ReviewedBy, &app.ReviewedAt, &app.ReviewNotes, &app.RejectionReason,
		&app.SubmittedAt, &app.DecisionDeadline,
		&app.CreatedAt, &app.UpdatedAt,
	); err != nil {
		return domain.CPCApplication{}, err
	}
	return app, nil
}

// ═════════════════════════════════════════════════════════════════
// List — paginated list, optionally filtered by status
// ═════════════════════════════════════════════════════════════════

func (r *CPCApplicationRepository) List(
	ctx context.Context,
	status string,
	skip, limit uint64,
	orderBy, sortType string,
) ([]domain.CPCApplication, int64, error) {

	ctx, cancel := context.WithTimeout(ctx, r.cfg.GetDuration("db.QueryTimeoutMed"))
	defer cancel()

	if orderBy == "" {
		orderBy = "submitted_at"
	}
	if sortType == "" {
		sortType = "asc"
	}
	if limit == 0 {
		limit = 10
	}

	whereClause := sq.Eq{}
	if status != "" {
		whereClause["status"] = status
	}

	// Count
	countQuery := sq.Select("COUNT(*)").
		From(cpcApplicationTable).
		Where(whereClause).
		PlaceholderFormat(sq.Dollar)

	countSQL, countArgs, err := countQuery.ToSql()
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := r.db.Pool.QueryRow(ctx, countSQL, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}

	// Data
	dataQuery := sq.Select(
		"application_id", "application_number",
		"idempotency_key", "workflow_id", "workflow_run_id",
		"status::text AS status", "product_type",
		"first_name", "middle_name", "last_name",
		"date_of_birth", "gender",
		"aadhaar_masked", "pan_masked",
		"payload",
		"id_proof_object_key",
		"id_proof_document_type::text AS id_proof_document_type",
		"id_proof_file_name", "id_proof_mime_type", "id_proof_size_bytes",
		"address_proof_object_key",
		"address_proof_document_type::text AS address_proof_document_type",
		"address_proof_file_name", "address_proof_mime_type", "address_proof_size_bytes",
		"customer_id", "reviewed_by", "reviewed_at", "review_notes", "rejection_reason",
		"submitted_at", "decision_deadline",
		"created_at", "updated_at",
	).
		From(cpcApplicationTable).
		Where(whereClause).
		OrderBy(orderBy + " " + sortType).
		Limit(limit).
		Offset(skip).
		PlaceholderFormat(sq.Dollar)

	dataSQL, dataArgs, err := dataQuery.ToSql()
	if err != nil {
		return nil, 0, err
	}

	rows, err := r.db.Pool.Query(ctx, dataSQL, dataArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var results []domain.CPCApplication
	for rows.Next() {
		var app domain.CPCApplication
		if err := rows.Scan(
			&app.ApplicationID, &app.ApplicationNumber,
			&app.IdempotencyKey, &app.WorkflowID, &app.WorkflowRunID,
			&app.Status, &app.ProductType,
			&app.FirstName, &app.MiddleName, &app.LastName,
			&app.DateOfBirth, &app.Gender,
			&app.AadhaarMasked, &app.PANMasked,
			&app.Payload,
			&app.IDProofObjectKey, &app.IDProofDocumentType,
			&app.IDProofFileName, &app.IDProofMimeType, &app.IDProofSizeBytes,
			&app.AddressProofObjectKey, &app.AddressProofDocumentType,
			&app.AddressProofFileName, &app.AddressProofMimeType, &app.AddressProofSizeBytes,
			&app.CustomerID, &app.ReviewedBy, &app.ReviewedAt, &app.ReviewNotes, &app.RejectionReason,
			&app.SubmittedAt, &app.DecisionDeadline,
			&app.CreatedAt, &app.UpdatedAt,
		); err != nil {
			return nil, 0, err
		}
		results = append(results, app)
	}

	return results, total, nil
}
