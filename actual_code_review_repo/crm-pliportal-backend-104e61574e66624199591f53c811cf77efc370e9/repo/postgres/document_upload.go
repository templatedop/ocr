// Package postgres — document_upload repository.
//
// FR-NFS-002: Document upload (PDF/JPEG/PNG, max 5 MB per VR-NFS-009/010)
// FR-NFS-005: Document retrieval
// FR-NFS-009: Secure link upload for missing documents
// BR-NFS-008: Virus scan on upload before verification
// BR-NFS-014: Max 3 secure link regenerations, max 2 reminders
// BR-NFS-016: Audit every upload and verification event
// VR-NFS-009: Max file size 5 MB
// VR-NFS-010: Allowed MIME types: PDF, JPEG, PNG
//
// BATCH NOTE:
//
//	CreateBatch → multiple document INSERTs in a single pgx.Batch TX.
//	ListByRequestID → COUNT + SELECT in one pgx.Batch (one round-trip).
package postgres

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strings"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	dblib "gitlab.cept.gov.in/it-2.0-common/n-api-db"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"

	"customer-service/core/domain"
)

// DocumentUploadRepository handles DB operations for customer_core.document_upload (E-4)
// and customer_core.missing_document_request (E-5).
type DocumentUploadRepository struct {
	db  *dblib.DB
	cfg *config.Config
}

// NewDocumentUploadRepository constructs the repository.
func NewDocumentUploadRepository(db *dblib.DB, cfg *config.Config) *DocumentUploadRepository {
	return &DocumentUploadRepository{db: db, cfg: cfg}
}

func (r *DocumentUploadRepository) minioBucket() string {
	bucket := r.cfg.GetString("minio.bucket")
	if bucket == "" {
		bucket = r.cfg.GetString("minio.bucketName")
	}
	return bucket
}

func (r *DocumentUploadRepository) minioClient() (*minio.Client, error) {
	endpoint := r.cfg.GetString("minio.url")
	accessKey := r.cfg.GetString("minio.accessKey")
	secretKey := r.cfg.GetString("minio.secretKey")
	secure := r.cfg.GetBool("minio.secure")
	if endpoint == "" || accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("minio configuration is incomplete")
	}

	return minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: secure,
	})
}

func (r *DocumentUploadRepository) UploadFileToMinio(ctx context.Context, objectPath string, file io.Reader, fileSize int64, contentType string) (string, error) {
	bucket := r.minioBucket()
	if bucket == "" {
		return "", fmt.Errorf("minio bucket name not configured")
	}

	minioClient, err := r.minioClient()
	if err != nil {
		return "", err
	}

	info, err := minioClient.PutObject(
		ctx,
		bucket,
		objectPath,
		file,
		fileSize,
		minio.PutObjectOptions{ContentType: contentType},
	)
	if err != nil {
		return "", fmt.Errorf("failed to upload file: %w", err)
	}
	return info.ETag, nil
}

const defaultECMSTimeout = 10 * time.Second

func (r *DocumentUploadRepository) ecmsHTTPClient() *http.Client {
	timeout := defaultECMSTimeout
	if r.cfg != nil {
		if d := r.cfg.GetDuration("ecms.timeout"); d > 0 {
			timeout = d
		}
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			MaxIdleConnsPerHost:   10,
			ResponseHeaderTimeout: timeout,
		},
	}
}

func (r *DocumentUploadRepository) getECMSToken(ctx context.Context) (string, []*http.Cookie, error) {
	baseUrl := r.cfg.GetString("ecms.baseUrl")
	url := baseUrl + "/item/token"

	accessKey := r.cfg.GetString("ecms.accessKey")
	secretKey := r.cfg.GetString("ecms.secretKey")

	svcName := r.cfg.GetString("ecms.serviceName")
	if svcName == "" {
		svcName = "/beimscrm/"
	}

	payloadObj := map[string]string{
		"access_key":   accessKey,
		"secret_key":   secretKey,
		"service_name": svcName,
	}
	payloadBytes, _ := json.Marshal(payloadObj)
	payload := bytes.NewReader(payloadBytes)

	req, err := http.NewRequestWithContext(ctx, "POST", url, payload)
	if err != nil {
		return "", nil, err
	}
	req.Header.Add("Content-Type", "application/json")

	res, err := r.ecmsHTTPClient().Do(req)
	if err != nil {
		return "", nil, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(res.Body)
		return "", nil, fmt.Errorf("failed to get ECMS token, status: %d, response: %s", res.StatusCode, string(bodyBytes))
	}

	var tokenResp struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&tokenResp); err != nil {
		return "", nil, err
	}
	return tokenResp.Token, res.Cookies(), nil
}

func (r *DocumentUploadRepository) DownloadFileFromMinio(ctx context.Context, objectPath string) (io.ReadCloser, string, error) {
	bucket := r.minioBucket()
	if bucket == "" {
		return nil, "", fmt.Errorf("minio bucket name not configured")
	}

	minioClient, err := r.minioClient()
	if err != nil {
		return nil, "", err
	}

	object, err := minioClient.GetObject(ctx, bucket, objectPath, minio.GetObjectOptions{})
	if err != nil {
		return nil, "", fmt.Errorf("failed to get object: %w", err)
	}

	stat, err := object.Stat()
	if err != nil {
		object.Close()
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			return nil, "", fmt.Errorf("file not found: %s", objectPath)
		}
		return nil, "", err
	}

	return object, stat.ContentType, nil
}

// ---------------------------------------------------------------------------
// CreateBatch inserts multiple documents for a request in a single TX batch.
//
// BATCH: All document INSERTs queued in one pgx.Batch, one round-trip.
// FR-NFS-002, VR-NFS-009/010, BR-NFS-016
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) CreateBatch(
	ctx context.Context,
	docs []domain.DocumentUpload,
	audit *domain.AuditLog,
) ([]string, error) {
	if len(docs) == 0 {
		return nil, nil
	}
	var documentIDS []string

	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	err := r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		// Queue one INSERT per document (FR-NFS-002)
		for _, doc := range docs {
			docSQL, docArgs, err := dblib.Psql.Insert("customer_core.document_upload").
				Columns(
					"request_id", "document_type",
					"file_name", "file_url", "file_size_bytes", "mime_type",
					"uploaded_by", "upload_channel", "verification_status", "created_by",
				).
				Values(
					doc.RequestID, doc.DocumentType,
					doc.FileName, doc.FileURL, doc.FileSizeBytes, doc.MimeType,
					doc.UploadedBy, doc.UploadChannel, doc.VerificationStatus, doc.CreatedBy,
				).
				Suffix("RETURNING document_id, uploaded_at").
				ToSql()
			if err != nil {
				return fmt.Errorf("build document_upload insert: %w", err)
			}
			batch.Queue(docSQL, docArgs...)
		}

		// Final: audit_log INSERT (BR-NFS-016)
		auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id").
			Values(audit.AuditID, audit.RequestID, "DOCUMENT_UPLOAD", audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID).
			ToSql()
		if err != nil {
			return fmt.Errorf("build audit_log insert: %w", err)
		}
		batch.Queue(auditSQL, auditArgs...)

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		var documentID string

		// Scan RETURNING for each document
		for i := range docs {
			if err := br.QueryRow().Scan(&documentID, &docs[i].UploadedAt); err != nil {
				return fmt.Errorf("scan document[%d] result: %w", i, err)
			}
			docs[i].DocumentID = documentID
			documentIDS = append(documentIDS, documentID)
		}

		// Audit log exec
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec audit_log insert: %w", err)
		}

		return nil
	})
	return documentIDS, err
}

// ---------------------------------------------------------------------------
// GetByID fetches a single document upload by document_id.
// FR-NFS-005
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) GetByID(ctx context.Context, documentID string) (*domain.DocumentUpload, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select(
		"document_id", "request_id", "document_type",
		"file_name", "file_url", "file_size_bytes", "mime_type",
		"uploaded_by", "upload_channel", "uploaded_at",
		"verification_status", "verified_by", "verified_at", "rejection_reason",
		"dms_document_id", "dms_storage_path",
		"virus_scan_status", "virus_scanned_at",
		"created_at", "updated_at", "created_by", "updated_by", "version", "deleted_at",
		"metadata", "search_vector",
	).
		From("customer_core.document_upload").
		Where(sq.And{
			sq.Eq{"document_id": documentID},
			sq.Eq{"deleted_at": nil},
		})

	result, err := dblib.SelectOne(ctx, r.db, b, pgx.RowToStructByName[domain.DocumentUpload])
	if err != nil {
		log.Error(ctx, "DocumentUpload.GetByID [%s]: %v", documentID, err)
		return nil, err
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// ListByRequestID returns paginated documents for a request.
//
// BATCH: COUNT(*) + SELECT rows in one pgx.Batch (1 round-trip).
// FR-NFS-005, DM-003
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) ListByRequestID(
	ctx context.Context,
	requestID string,
	skip, limit int,
) ([]domain.DocumentUpload, int64, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	baseWhere := sq.And{sq.Eq{"request_id": requestID}, sq.Eq{"deleted_at": nil}}

	countBuilder := dblib.Psql.Select("COUNT(*)").
		From("customer_core.document_upload").
		Where(baseWhere)

	listBuilder := dblib.Psql.Select(
		"document_id", "request_id", "document_type",
		"file_name", "file_url", "file_size_bytes", "mime_type",
		"uploaded_by", "upload_channel", "uploaded_at",
		"verification_status", "verified_by", "verified_at", "rejection_reason",
		"dms_document_id", "dms_storage_path",
		"virus_scan_status", "virus_scanned_at",
		"created_at", "updated_at", "created_by", "updated_by", "version", "deleted_at",
		"metadata", "search_vector",
	).
		From("customer_core.document_upload").
		Where(baseWhere).
		OrderBy("uploaded_at DESC").
		Limit(uint64(limit)).
		Offset(uint64(skip))

	var results []domain.DocumentUpload

	// BATCH: COUNT(*) + list in one round-trip
	countSQL, countArgs, err := countBuilder.ToSql()
	if err != nil {
		return nil, 0, fmt.Errorf("build count query: %w", err)
	}
	listSQL, listArgs, err := listBuilder.ToSql()
	if err != nil {
		return nil, 0, fmt.Errorf("build list query: %w", err)
	}

	batch := &pgx.Batch{}
	batch.Queue(countSQL, countArgs...)
	batch.Queue(listSQL, listArgs...)

	br := r.db.SendBatch(ctx, batch)
	defer br.Close()

	var total int64
	if err := br.QueryRow().Scan(&total); err != nil {
		log.Error(ctx, "document ListByRequestID count: %v", err)
		return nil, 0, fmt.Errorf("count query: %w", err)
	}

	rows, err := br.Query()
	if err != nil {
		log.Error(ctx, "document ListByRequestID list: %v", err)
		return nil, 0, fmt.Errorf("list query: %w", err)
	}
	defer rows.Close()

	results, err = pgx.CollectRows(rows, pgx.RowToStructByName[domain.DocumentUpload])
	if err != nil {
		return nil, 0, fmt.Errorf("collect document rows: %w", err)
	}
	return results, total, nil
}

// ---------------------------------------------------------------------------
// UpdateVerificationStatus updates the CPC document verification result +
// inserts audit_log in a batched TX.
//
// BATCH: UPDATE document + INSERT audit_log in one TX batch.
// FR-NFS-011, BR-NFS-016
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) UpdateVerificationStatus(
	ctx context.Context,
	documentID, status, verifiedBy string,
	rejectionReason *string,
	audit *domain.AuditLog,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		updateBuilder := dblib.Psql.Update("customer_core.document_upload").
			Set("verification_status", status).
			Set("verified_by", verifiedBy).
			Set("verified_at", sq.Expr("NOW()")).
			Set("updated_by", verifiedBy).
			Where(sq.And{sq.Eq{"document_id": documentID}, sq.Eq{"deleted_at": nil}})

		if rejectionReason != nil {
			updateBuilder = updateBuilder.Set("rejection_reason", *rejectionReason)
		}
		switch status {
		case "VERIFIED":
			audit.ActionType = "DOCUMENT_VERIFIED"
		case "REJECTED":
			audit.ActionType = "REJECTED"
		}

		auditBuilder := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "old_value", "new_value", "performed_by", "channel", "office_id").
			Values(audit.AuditID, audit.RequestID, audit.ActionType, audit.OldValue, audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID)

		batch := &pgx.Batch{}
		if err := dblib.QueueExecRow(batch, updateBuilder); err != nil {
			return fmt.Errorf("queue verification update: %w", err)
		}
		if err := dblib.QueueExecRow(batch, auditBuilder); err != nil {
			return fmt.Errorf("queue audit insert: %w", err)
		}

		br := tx.SendBatch(ctx, batch)
		if err := br.Close(); err != nil {
			return fmt.Errorf("UpdateVerificationStatus batch: %w", err)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// UpdateVirusScanStatus updates the virus_scan_status column.
// Called by the virus-scan service callback. BR-NFS-008.
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) UpdateVirusScanStatus(ctx context.Context, documentID, scanStatus string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.document_upload").
		Set("virus_scan_status", scanStatus).
		Set("virus_scanned_at", sq.Expr("NOW()")).
		Where(sq.And{sq.Eq{"document_id": documentID}, sq.Eq{"deleted_at": nil}})

	if _, err := dblib.Update(ctx, r.db, b); err != nil {
		log.Error(ctx, "UpdateVirusScanStatus [%s]: %v", documentID, err)
		return fmt.Errorf("update virus scan status: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// UpdateDMSReference stores the DMS document ID and storage path after
// successful DMS upload. FR-NFS-002.
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) UpdateDMSReference(ctx context.Context, documentID, dmsDocumentID, dmsStoragePath string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.document_upload").
		Set("dms_document_id", dmsDocumentID).
		Set("dms_storage_path", dmsStoragePath).
		Where(sq.And{sq.Eq{"document_id": documentID}, sq.Eq{"deleted_at": nil}})

	if _, err := dblib.Update(ctx, r.db, b); err != nil {
		log.Error(ctx, "UpdateDMSReference [%s]: %v", documentID, err)
		return fmt.Errorf("update DMS reference: %w", err)
	}
	return nil
}

// ===========================================================================
// Missing Document Request operations (E-5)
// ===========================================================================

// ---------------------------------------------------------------------------
// CreateMissingDocRequest creates a request for a customer to upload a missing
// document via a secure link. BR-NFS-014, FR-NFS-009.
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) CreateMissingDocRequest(
	ctx context.Context,
	req *domain.MissingDocumentRequest,
	audit *domain.AuditLog,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return r.db.WithTx(ctx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		// INSERT missing_document_request (BR-NFS-014)
		insertSQL, insertArgs, err := dblib.Psql.Insert("customer_core.missing_document_request").
			Columns(
				"missing_doc_id", "request_id", "document_type",
				"secure_link_url", "secure_link_token", "link_expiry",
				"link_generation_count", "status", "requested_by", "message_to_customer", "created_by",
			).
			Values(
				req.MissingDocID, req.RequestID, req.DocumentType,
				req.SecureLinkURL, req.SecureLinkToken, req.LinkExpiry,
				req.LinkGenerationCount, req.Status, req.RequestedBy, req.MessageToCustomer, req.CreatedBy,
			).
			Suffix("RETURNING missing_doc_id, created_at").
			ToSql()
		if err != nil {
			return fmt.Errorf("build missing_doc_request insert: %w", err)
		}
		batch.Queue(insertSQL, insertArgs...)

		// audit_log (BR-NFS-016)
		auditSQL, auditArgs, err := dblib.Psql.Insert("customer_core.audit_log").
			Columns("audit_id", "request_id", "action_type", "new_value", "performed_by", "channel", "office_id").
			Values(audit.AuditID, audit.RequestID, "MISSING_DOC_REQUESTED", audit.NewValueJSON, audit.PerformedByID, audit.Channel, audit.OfficeID).
			ToSql()
		if err != nil {
			return fmt.Errorf("build audit_log insert: %w", err)
		}
		batch.Queue(auditSQL, auditArgs...)

		br := tx.SendBatch(ctx, batch)
		defer br.Close()

		if err := br.QueryRow().Scan(&req.MissingDocID, &req.CreatedAt); err != nil {
			return fmt.Errorf("scan missing_doc_request result: %w", err)
		}
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("exec audit_log insert: %w", err)
		}
		return nil
	})
}

// ---------------------------------------------------------------------------
// RegenerateSecureLink increments link_generation_count and updates the link
// token/expiry. Max 3 generations enforced at service layer (BR-NFS-014).
// Max link_generation_count = customer_core.cfg.GetInt("customer_core.maxmissingdocattempts") = 3.
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) RegenerateSecureLink(
	ctx context.Context,
	missingDocID, secureLinkURL, secureLinkToken string,
	linkExpiry interface{},
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.missing_document_request").
		Set("secure_link_url", secureLinkURL).
		Set("secure_link_token", secureLinkToken).
		Set("link_expiry", linkExpiry).
		Set("link_generation_count", sq.Expr("link_generation_count + 1")).
		Where(sq.And{
			sq.Eq{"missing_doc_id": missingDocID},
			sq.Eq{"deleted_at": nil},
			sq.LtOrEq{"link_generation_count": 2}, // max 3 = current+1
		})

	if _, err := dblib.Update(ctx, r.db, b); err != nil {
		log.Error(ctx, "RegenerateSecureLink [%s]: %v", missingDocID, err)
		return fmt.Errorf("regenerate secure link: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// GetMissingDocByToken looks up a missing doc request by secure link token.
// Used by the secure-link upload endpoint (FR-NFS-009).
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) GetMissingDocByToken(ctx context.Context, token string) (*domain.MissingDocumentRequest, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select(
		"missing_doc_id", "request_id", "document_type",
		"secure_link_url", "secure_link_token", "link_expiry",
		"link_generation_count", "status", "reminder_count",
		"requested_by", "message_to_customer", "created_at", "version",
	).
		From("customer_core.missing_document_request").
		Where(sq.And{
			sq.Eq{"secure_link_token": token},
			sq.Eq{"status": "PENDING"},
			sq.Eq{"deleted_at": nil},
		})

	result, err := dblib.SelectOne(ctx, r.db, b, pgx.RowToStructByName[domain.MissingDocumentRequest])
	if err != nil {
		log.Error(ctx, "GetMissingDocByToken: %v", err)
		return nil, err
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// MarkMissingDocReceived marks the missing doc as RECEIVED when the customer
// uploads via secure link. BR-NFS-014.
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) MarkMissingDocReceived(
	ctx context.Context,
	missingDocID, receivedDocumentID string,
	receivedVia string,
) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.missing_document_request").
		Set("status", "RECEIVED").
		Set("received_at", sq.Expr("NOW()")).
		Set("received_via", receivedVia).
		Set("received_document_id", receivedDocumentID).
		Where(sq.And{
			sq.Eq{"missing_doc_id": missingDocID},
			sq.Eq{"deleted_at": nil},
		})

	if _, err := dblib.Update(ctx, r.db, b); err != nil {
		log.Error(ctx, "MarkMissingDocReceived [%s]: %v", missingDocID, err)
		return fmt.Errorf("mark missing doc received: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Create inserts a single document upload record.
// Used by DM-001 (UploadDocument) and DM-005 (SecureUploadDocument).
// VR-NFS-009, VR-NFS-010.
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) Create(ctx context.Context, doc *domain.DocumentUpload) (*domain.DocumentUpload, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Insert("customer_core.document_upload").
		Columns(
			"request_id", "document_type", "file_name", "file_url",
			"file_size_bytes", "mime_type", "uploaded_by", "upload_channel",
			"verification_status", "created_by",
		).
		Values(
			doc.RequestID, doc.DocumentType, doc.FileName, doc.FileURL,
			doc.FileSizeBytes, doc.MimeType, doc.UploadedBy, doc.UploadChannel,
			doc.VerificationStatus, doc.CreatedBy,
		).
		Suffix("RETURNING *")

	log.Info(ctx,
		"INSERT file_size_bytes=%d request=%s filename=%s",
		doc.FileSizeBytes,
		doc.RequestID,
		doc.FileName,
	)

	result, err := dblib.InsertReturning(ctx, r.db, b, pgx.RowToStructByName[domain.DocumentUpload])
	if err != nil {
		log.Error(ctx, "DocumentUpload.Create [%s]: %v", doc.RequestID, err)
		return nil, err
	}
	return &result, nil
}

// ---------------------------------------------------------------------------
// Delete performs a soft-delete on a document upload record.
// DM-004: only callable when parent request is in CREATED status.
// ---------------------------------------------------------------------------
func (r *DocumentUploadRepository) Delete(ctx context.Context, documentID string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutLow")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.document_upload").
		Set("deleted_at", sq.Expr("NOW()")).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.And{
			sq.Eq{"document_id": documentID},
			sq.Eq{"deleted_at": nil},
		})

	if _, err := dblib.Update(ctx, r.db, b); err != nil {
		log.Error(ctx, "DocumentUpload.Delete [%s]: %v", documentID, err)
		return err
	}
	return nil
}

func (r *DocumentUploadRepository) UploadECMSDocument(
	ctx context.Context,
	doc domain.CustomerDocument,
	customerID int64,
	fileReader io.Reader,
	fileSize int64,
) (
	uuid.UUID,
	int32,
	string,
	string,
	error,
) {

	// Hardcode version/index ID to 1 since customer_document doesn't use versions
	var docCategoryIndexID int32 = 1

	storedFileName := buildStoredFileName(
		docCategoryIndexID,
		doc.OriginalFileName,
	)

	objectPath := storedFileName

	doc.DocumentURL = objectPath

	// PHOTO supersede: a customer has at most one active photo. Deactivate any
	// prior PHOTO row for this customer before inserting the new one, so
	// readers never have to guess which of several PHOTO documents is current
	// (see migration 034_customer_document_photo_supersede.sql). Scoped to
	// PHOTO only — other document types are left untouched and always insert
	// as is_active=true.
	if doc.DocumentType == "PHOTO" && customerID > 0 {
		if _, err := r.db.Exec(ctx, `
			UPDATE customer_core.customer_document
			SET is_active = FALSE, updated_at = NOW()
			WHERE customer_id = $1 AND document_type = 'PHOTO' AND is_active = TRUE
		`, customerID); err != nil {
			return uuid.Nil, 0, "", "", fmt.Errorf("failed to supersede prior customer photo: %w", err)
		}
	}

	insertQuery := `
		INSERT INTO customer_core.customer_document (
			request_id,
			document_type,
			document_name,
			original_file_name,
			document_url,
			file_size,
			file_format,
			upload_source,
			verification_status,
			uploaded_by,
			customer_id,
			is_active
		)
		VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, TRUE
		)
		RETURNING document_id
	`

	var documentID uuid.UUID

	err := r.db.QueryRow(
		ctx,
		insertQuery,
		doc.RequestID,
		doc.DocumentType,
		doc.DocumentName,
		doc.OriginalFileName,
		doc.DocumentURL,
		doc.FileSize,
		doc.FileFormat,
		doc.UploadSource,
		doc.VerificationStatus,
		doc.UploadedBy,
		customerID,
	).Scan(&documentID)

	if err != nil {
		return uuid.Nil, 0, "", "", err
	}

	fileBytes, err := io.ReadAll(fileReader)
	if err != nil {
		return uuid.Nil, 0, "", "", fmt.Errorf("failed to read file stream into memory: %w", err)
	}

	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return uuid.Nil, 0, "", "", fmt.Errorf("failed to get ECMS token: %w", err)
	}

	// Upload to ECMS
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	importMime := "application/octet-stream"
	if ext := filepath.Ext(storedFileName); ext != "" {
		if m := mime.TypeByExtension(ext); m != "" {
			importMime = m
		}
	}

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, storedFileName))
	h.Set("Content-Type", importMime)

	part, err := writer.CreatePart(h)
	if err != nil {
		return uuid.Nil, 0, "", "", err
	}
	part.Write(fileBytes)

	serviceName := r.cfg.GetString("ecms.serviceName")
	if serviceName == "" {
		serviceName = "/beimscrm/"
	}
	objectID := doc.RequestID
	if objectID == "" && customerID > 0 {
		objectID = fmt.Sprintf("%d", customerID)
	}
	metadataMap := map[string]interface{}{
		"object_id":      objectID,
		"transaction_id": documentID.String(),
		"service_name":   serviceName,
	}
	metadataBytes, _ := json.Marshal(metadataMap)
	log.Info(ctx, "UploadECMSDocument identifiers: %s", string(metadataBytes))

	hMeta := make(textproto.MIMEHeader)
	hMeta.Set("Content-Disposition", `form-data; name="metadata"`)
	hMeta.Set("Content-Type", "application/json")
	metadataPart, err := writer.CreatePart(hMeta)
	if err != nil {
		return uuid.Nil, 0, "", "", err
	}
	metadataPart.Write(metadataBytes)

	writer.Close()

	baseUrl := r.cfg.GetString("ecms.baseUrl")
	uploadUrl := baseUrl + "/item/PLI/create"
	req, err := http.NewRequestWithContext(ctx, "POST", uploadUrl, body)
	if err != nil {
		return uuid.Nil, 0, "", "", err
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Token", token)
	res, err := r.ecmsHTTPClient().Do(req)
	if err != nil {
		return uuid.Nil, 0, "", "", err
	}
	respBody, _ := io.ReadAll(res.Body)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return uuid.Nil, 0, "", "", formatECMSError(res.StatusCode, respBody)
	}

	log.Info(ctx, "ECMS Upload Response: status=%d body=%s", res.StatusCode, string(respBody))
	if ecmsReference := extractECMSReference(respBody); ecmsReference != "" {
		_, err = r.db.Exec(ctx, `
			UPDATE customer_core.customer_document
			SET ecms_reference = $1, updated_at = NOW()
			WHERE document_id = $2
		`, ecmsReference, documentID)
		if err != nil {
			log.Error(ctx, "UploadECMSDocument: failed to save ECMS reference: %v", err)
		} else {
			log.Info(ctx, "UploadECMSDocument: saved ecms_reference=%s for document_id=%s", ecmsReference, documentID)
		}
	}

	return documentID,
		docCategoryIndexID,
		storedFileName,
		objectPath,
		nil
}

func (r *DocumentUploadRepository) UploadBatchECMSDocuments(
	ctx context.Context,
	docs []domain.CustomerDocument,
	customerID int64,
	files []*multipart.FileHeader,
) ([]domain.CustomerDocument, error) {
	if len(docs) == 0 || len(files) == 0 {
		return nil, nil
	}
	if len(docs) != len(files) {
		return nil, fmt.Errorf("number of documents does not match number of files")
	}

	// The DB query timeout bounds only the insert below. It used to wrap the
	// whole function, so the ECMS token fetch + file upload also had to finish
	// within db.QueryTimeoutMed (5s on dev) and failed with "context deadline
	// exceeded" after the customer was already created. The ECMS calls are
	// bounded by ecmsHTTPClient's own timeout, same as UploadECMSDocument.
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	dbCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var documentIDs []string

	// 1. Batch Insert into customer_core.customer_document
	err := r.db.WithTx(dbCtx, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}

		for i := range docs {
			var docCategoryIndexID int32 = 1
			storedFileName := buildStoredFileName(docCategoryIndexID, docs[i].OriginalFileName)
			objectPath := storedFileName
			docs[i].DocumentURL = objectPath

			insertQuery := `
				INSERT INTO customer_core.customer_document (
					request_id, document_type, document_name, original_file_name,
					document_url, file_size, file_format, upload_source,
					verification_status, uploaded_by, customer_id
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11::bigint, 0))
				RETURNING document_id
			`
			batch.Queue(insertQuery,
				docs[i].RequestID, docs[i].DocumentType, docs[i].DocumentName,
				docs[i].OriginalFileName, docs[i].DocumentURL, docs[i].FileSize,
				docs[i].FileFormat, docs[i].UploadSource, docs[i].VerificationStatus, docs[i].UploadedBy,
				customerID,
			)
		}

		br := tx.SendBatch(dbCtx, batch)
		defer br.Close()

		for i := range docs {
			var documentID uuid.UUID
			if err := br.QueryRow().Scan(&documentID); err != nil {
				return fmt.Errorf("scan document[%d] result: %w", i, err)
			}
			docs[i].DocumentID = documentID
			documentIDs = append(documentIDs, documentID.String())
		}
		return nil
	})

	if err != nil {
		return nil, fmt.Errorf("batch insert failed: %w", err)
	}

	// 2. Upload to ECMS in one POST
	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get ECMS token: %w", err)
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	for _, file := range files {
		fileReader, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("failed to open file %s: %w", file.Filename, err)
		}
		fileBytes, err := io.ReadAll(fileReader)
		fileReader.Close()
		if err != nil {
			return nil, fmt.Errorf("failed to read file stream into memory: %w", err)
		}

		importMime := "application/octet-stream"
		if ext := filepath.Ext(file.Filename); ext != "" {
			if m := mime.TypeByExtension(ext); m != "" {
				importMime = m
			}
		}

		cleanName := strings.ReplaceAll(file.Filename, " ", "_")
		cleanName = strings.ReplaceAll(cleanName, "(", "")
		cleanName = strings.ReplaceAll(cleanName, ")", "")
		cleanName = strings.ReplaceAll(cleanName, ",", "")
		cleanName = strings.ReplaceAll(cleanName, "'", "")

		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, cleanName))
		h.Set("Content-Type", importMime)

		part, err := writer.CreatePart(h)
		if err != nil {
			return nil, err
		}
		part.Write(fileBytes)
	}

	serviceName := r.cfg.GetString("ecms.serviceName")
	if serviceName == "" {
		serviceName = "/beimscrm/"
	}

	transactionID := strings.Join(documentIDs, ",")
	objectID := docs[0].RequestID
	if objectID == "" && customerID > 0 {
		objectID = fmt.Sprintf("%d", customerID)
	}
	metadataMap := map[string]interface{}{
		"object_id":      objectID,
		"transaction_id": transactionID,
		"service_name":   serviceName,
	}
	metadataBytes, _ := json.Marshal(metadataMap)
	log.Info(ctx, "UploadBatchECMSDocuments identifiers: %s", string(metadataBytes))

	hMeta := make(textproto.MIMEHeader)
	hMeta.Set("Content-Disposition", `form-data; name="metadata"`)
	hMeta.Set("Content-Type", "application/json")
	metadataPart, err := writer.CreatePart(hMeta)
	if err != nil {
		return nil, err
	}
	metadataPart.Write(metadataBytes)

	writer.Close()

	baseUrl := r.cfg.GetString("ecms.baseUrl")
	uploadUrl := baseUrl + "/item/PLI/create"
	req, err := http.NewRequestWithContext(ctx, "POST", uploadUrl, body)
	if err != nil {
		return nil, err
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Token", token)
	res, err := r.ecmsHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	respBody, _ := io.ReadAll(res.Body)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return nil, formatECMSError(res.StatusCode, respBody)
	}

	log.Info(ctx, "ECMS Upload Response: status=%d body=%s", res.StatusCode, string(respBody))
	ecmsReference := extractECMSReference(respBody)

	// 3. Update ecms_reference for all documents
	if ecmsReference != "" {
		_, err = r.db.Exec(ctx, `
			UPDATE customer_core.customer_document
			SET ecms_reference = $1, updated_at = NOW()
			WHERE document_id = ANY($2)
		`, ecmsReference, documentIDs)
		if err != nil {
			log.Error(ctx, "UploadBatchECMSDocuments: failed to save ECMS reference: %v", err)
		} else {
			log.Info(ctx, "UploadBatchECMSDocuments: saved ecms_reference=%s for %d documents", ecmsReference, len(documentIDs))
		}
	}

	return docs, nil
}

func (r *DocumentUploadRepository) UploadNFSDocumentToECMS(
	ctx context.Context,
	customerID int64,
	requestID string,
	documentID string,
	originalFileName string,
	uploadedBy string,
	fileReader io.Reader,
) (string, error) {
	fileBytes, err := io.ReadAll(fileReader)
	if err != nil {
		return "", fmt.Errorf("failed to read file stream into memory: %w", err)
	}

	log.Info(ctx, "UploadNFSDocumentToECMS: reading file %s, size: %d bytes", originalFileName, len(fileBytes))

	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get ECMS token: %w", err)
	}

	// Upload to ECMS
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	importMime := "application/octet-stream"
	if ext := filepath.Ext(originalFileName); ext != "" {
		if m := mime.TypeByExtension(ext); m != "" {
			importMime = m
		}
	}

	cleanName := strings.ReplaceAll(originalFileName, " ", "_")
	cleanName = strings.ReplaceAll(cleanName, "(", "")
	cleanName = strings.ReplaceAll(cleanName, ")", "")
	cleanName = strings.ReplaceAll(cleanName, ",", "")
	cleanName = strings.ReplaceAll(cleanName, "'", "")

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, cleanName))
	h.Set("Content-Type", importMime)

	part, err := writer.CreatePart(h)
	if err != nil {
		return "", err
	}
	part.Write(fileBytes)

	serviceName := r.cfg.GetString("ecms.serviceName")
	if serviceName == "" {
		serviceName = "/beimscrm/"
	}

	metadataMap := map[string]interface{}{
		"object_id":      requestID,
		"transaction_id": documentID,
		"service_name":   serviceName,
	}
	metadataBytes, _ := json.Marshal(metadataMap)
	log.Info(ctx, "UploadNFSDocumentToECMS identifiers: %s", string(metadataBytes))

	hMeta := make(textproto.MIMEHeader)
	hMeta.Set("Content-Disposition", `form-data; name="metadata"`)
	hMeta.Set("Content-Type", "application/json")
	metadataPart, err := writer.CreatePart(hMeta)
	if err != nil {
		return "", err
	}
	metadataPart.Write(metadataBytes)

	writer.Close()

	baseUrl := r.cfg.GetString("ecms.baseUrl")
	uploadUrl := baseUrl + "/item/PLI/create"
	req, err := http.NewRequestWithContext(ctx, "POST", uploadUrl, body)
	if err != nil {
		return "", err
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Token", token)
	res, err := r.ecmsHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	respBody, _ := io.ReadAll(res.Body)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return "", formatECMSError(res.StatusCode, respBody)
	}

	log.Info(ctx, "ECMS Upload Response: status=%d body=%s", res.StatusCode, string(respBody))

	ecmsReference := extractECMSReference(respBody)
	if ecmsReference != "" {
		log.Info(ctx, "UploadNFSDocumentToECMS: extracted ecms_reference=%s for document_id=%s", ecmsReference, documentID)
	}

	return ecmsReference, nil
}

func (r *DocumentUploadRepository) UploadNFSDocumentsToECMS(
	ctx context.Context,
	customerID int64,
	requestID string,
	documentIDs []string,
	files []*multipart.FileHeader,
	uploadedBy string,
) (string, error) {
	if len(files) == 0 {
		return "", nil
	}

	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get ECMS token: %w", err)
	}

	// Upload to ECMS
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	for _, file := range files {
		fileReader, err := file.Open()
		if err != nil {
			return "", fmt.Errorf("failed to open file %s: %w", file.Filename, err)
		}
		fileBytes, err := io.ReadAll(fileReader)
		fileReader.Close()
		if err != nil {
			return "", fmt.Errorf("failed to read file stream into memory: %w", err)
		}

		log.Info(ctx, "UploadNFSDocumentsToECMS: reading file %s, size: %d bytes", file.Filename, len(fileBytes))

		importMime := "application/octet-stream"
		if ext := filepath.Ext(file.Filename); ext != "" {
			if m := mime.TypeByExtension(ext); m != "" {
				importMime = m
			}
		}

		cleanName := strings.ReplaceAll(file.Filename, " ", "_")
		cleanName = strings.ReplaceAll(cleanName, "(", "")
		cleanName = strings.ReplaceAll(cleanName, ")", "")
		cleanName = strings.ReplaceAll(cleanName, ",", "")
		cleanName = strings.ReplaceAll(cleanName, "'", "")

		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, cleanName))
		h.Set("Content-Type", importMime)

		part, err := writer.CreatePart(h)
		if err != nil {
			return "", err
		}
		part.Write(fileBytes)
	}

	serviceName := r.cfg.GetString("ecms.serviceName")
	if serviceName == "" {
		serviceName = "/beimscrm/"
	}

	transactionID := strings.Join(documentIDs, ",")

	metadataMap := map[string]interface{}{
		"object_id":      requestID,
		"transaction_id": transactionID,
		"service_name":   serviceName,
	}
	metadataBytes, _ := json.Marshal(metadataMap)
	log.Info(ctx, "UploadNFSDocumentsToECMS identifiers: %s", string(metadataBytes))

	hMeta := make(textproto.MIMEHeader)
	hMeta.Set("Content-Disposition", `form-data; name="metadata"`)
	hMeta.Set("Content-Type", "application/json")
	metadataPart, err := writer.CreatePart(hMeta)
	if err != nil {
		return "", err
	}
	metadataPart.Write(metadataBytes)

	writer.Close()

	baseUrl := r.cfg.GetString("ecms.baseUrl")
	uploadUrl := baseUrl + "/item/PLI/create"
	req, err := http.NewRequestWithContext(ctx, "POST", uploadUrl, body)
	if err != nil {
		return "", err
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Token", token)
	res, err := r.ecmsHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	respBody, _ := io.ReadAll(res.Body)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return "", formatECMSError(res.StatusCode, respBody)
	}

	log.Info(ctx, "ECMS Upload Response: status=%d body=%s", res.StatusCode, string(respBody))

	ecmsReference := extractECMSReference(respBody)
	if ecmsReference != "" {
		log.Info(ctx, "UploadNFSDocumentsToECMS: extracted ecms_reference=%s for document_ids=%s", ecmsReference, transactionID)
	}

	return ecmsReference, nil
}

func buildStoredFileName(
	indexID int32,
	originalFileName string,
) string {
	cleanName := strings.ReplaceAll(originalFileName, " ", "_")
	cleanName = strings.ReplaceAll(cleanName, "(", "")
	cleanName = strings.ReplaceAll(cleanName, ")", "")
	cleanName = strings.ReplaceAll(cleanName, ",", "")
	cleanName = strings.ReplaceAll(cleanName, "'", "")

	if indexID == 1 {
		return cleanName
	}

	ext := filepath.Ext(cleanName)
	fileNameWithoutExt := strings.TrimSuffix(cleanName, ext)
	return fmt.Sprintf("%s_%d%s", fileNameWithoutExt, indexID, ext)
}

func formatECMSError(statusCode int, respBody []byte) error {
	var ecmsErr struct {
		Message string `json:"message"`
		Error   string `json:"error"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(respBody, &ecmsErr); err == nil {
		if ecmsErr.Message != "" {
			msg := ecmsErr.Message
			if idx := strings.Index(msg, `"`); idx != -1 {
				lastIdx := strings.LastIndex(msg, `"`)
				if lastIdx > idx {
					msg = msg[idx+1 : lastIdx]
				}
			}
			return fmt.Errorf("ECMS error: %s", msg)
		}
		if ecmsErr.Error != "" {
			return fmt.Errorf("ECMS error: %s", ecmsErr.Error)
		}
		if ecmsErr.Detail != "" {
			return fmt.Errorf("ECMS error: %s", ecmsErr.Detail)
		}
	}
	if len(respBody) > 0 {
		return fmt.Errorf("ECMS error: %s", string(respBody))
	}
	return fmt.Errorf("ECMS upload failed with status %d", statusCode)
}

func extractECMSReference(body []byte) string {
	var payload interface{}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}

	preferredKeys := []string{
		"ecms_reference", "ecmsReference", "reference", "reference_id", "referenceId",
		"item_id", "itemId", "id", "uuid", "transaction_id", "transactionId",
	}

	var find func(interface{}) string
	find = func(value interface{}) string {
		switch typed := value.(type) {
		case map[string]interface{}:
			for _, key := range preferredKeys {
				if raw, ok := typed[key]; ok {
					if str, ok := raw.(string); ok && strings.TrimSpace(str) != "" {
						return str
					}
				}
			}
			for _, raw := range typed {
				if found := find(raw); found != "" {
					return found
				}
			}
		case []interface{}:
			for _, raw := range typed {
				if found := find(raw); found != "" {
					return found
				}
			}
		}
		return ""
	}

	return find(payload)
}

// DownloadLatestCustomerPhoto retrieves the active photo from ECMS/MinIO for the given customer ID
func (r *DocumentUploadRepository) DownloadLatestCustomerPhoto(ctx context.Context, customerID int64) ([]byte, string, error) {
	b := dblib.Psql.Select(
		"document_id", "request_id", "document_type", "document_name",
		"original_file_name", "document_url", "ecms_reference", "file_size",
		"file_format", "upload_source", "verification_status", "uploaded_by",
		"created_at", "updated_at",
	).
		From("customer_core.customer_document").
		Where(sq.Eq{"customer_id": customerID, "document_type": "PHOTO", "is_active": true}).
		OrderBy("created_at DESC").
		Limit(1)

	sql, args, err := b.ToSql()
	if err != nil {
		return nil, "", err
	}

	rows, err := r.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	docs, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[domain.CustomerDocument])
	if err != nil {
		return nil, "", err
	}
	if len(docs) == 0 {
		return nil, "", pgx.ErrNoRows
	}

	doc := docs[0]
	var fileBytes []byte

	if doc.DocumentURL != "" && strings.HasPrefix(doc.DocumentURL, "minio/") {
		reader, _, err := r.DownloadFileFromMinio(ctx, doc.DocumentURL)
		if err != nil {
			return nil, "", fmt.Errorf("failed to download photo from minio: %w", err)
		}
		defer reader.Close()
		b, err := io.ReadAll(reader)
		if err != nil {
			return nil, "", fmt.Errorf("failed to read photo from minio: %w", err)
		}
		fileBytes = b
	} else {
		// Attempt ECMS download
		token, cookies, err := r.getECMSToken(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("failed to get ECMS token: %w", err)
		}

		objectID := doc.RequestID
		if objectID == "" {
			objectID = fmt.Sprintf("%d", customerID)
		}
		
		candidates := []string{doc.DocumentID.String()}
		if doc.ECMSReference != nil && *doc.ECMSReference != "" {
			candidates = append([]string{*doc.ECMSReference}, candidates...)
		}

		var lastErr error
		for _, transactionID := range candidates {
			fb, err := r.fetchECMSBitstream(ctx, token, cookies, objectID, transactionID)
			if err == nil {
				fileBytes = fb
				lastErr = nil
				break
			}
			lastErr = err
		}

		if lastErr != nil {
			return nil, "", fmt.Errorf("failed to download photo from ECMS: %w", lastErr)
		}

		// It might be a zip from ECMS
		cleanName := strings.ReplaceAll(doc.OriginalFileName, " ", "_")
		extractedBytes := extractSingleZipFile(fileBytes, cleanName)
		if extractedBytes != nil {
			fileBytes = extractedBytes
		}
	}

	return fileBytes, doc.UploadSource, nil
}

func (r *DocumentUploadRepository) DownloadStoredECMSDocuments(ctx context.Context, requestID string, documentID string, reqCustomerID int64) ([]domain.CustomerDocument, [][]byte, error) {
	b := dblib.Psql.Select(
		"document_id", "request_id", "document_type", "document_name",
		"original_file_name", "document_url", "ecms_reference", "file_size",
		"file_format", "upload_source", "verification_status", "uploaded_by",
		"created_at", "updated_at",
	).
		From("customer_core.customer_document")

	if documentID != "" {
		b = b.Where(sq.Eq{"document_id": documentID})
	} else if requestID != "" {
		b = b.Where(sq.Eq{"request_id": requestID})
	} else if reqCustomerID > 0 {
		// Customer-create downloads only know the customer_id. customer_document
		// carries customer_id (migration 034, backfilled by 049), so match on it
		// directly.
		b = b.Where(sq.Eq{"customer_id": reqCustomerID})
	} else {
		return nil, nil, fmt.Errorf("either request_id, document_id, or customer_id is required")
	}

	sql, args, err := b.ToSql()
	if err != nil {
		return nil, nil, err
	}

	rows, err := r.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	docs, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[domain.CustomerDocument])
	if err != nil {
		return nil, nil, err
	}

	// Fallback to customer_core.document_upload for NFS requests. Only attempt it
	// when a document_id or request_id was supplied — without a filter the query
	// would return the entire table (e.g. a customer-create download that passes
	// only customer_id, which NFS document_upload has no column for).
	if len(docs) == 0 && (documentID != "" || requestID != "") {
		bNFS := dblib.Psql.Select(
			"document_id::text as document_id", "request_id::text as request_id", "document_type", "file_name", "uploaded_by", "file_url", "file_size_bytes",
		).From("customer_core.document_upload")

		if documentID != "" {
			bNFS = bNFS.Where(sq.Eq{"document_id": documentID})
		} else if requestID != "" {
			bNFS = bNFS.Where(sq.Eq{"request_id": requestID})
		}

		sqlNFS, argsNFS, err := bNFS.ToSql()
		if err == nil {
			rowsNFS, err := r.db.Query(ctx, sqlNFS, argsNFS...)
			if err == nil {
				nfsDocs, err := pgx.CollectRows(rowsNFS, func(row pgx.CollectableRow) (domain.DocumentUpload, error) {
					var d domain.DocumentUpload
					err := row.Scan(&d.DocumentID, &d.RequestID, &d.DocumentType, &d.FileName, &d.UploadedBy, &d.FileURL, &d.FileSizeBytes)
					return d, err
				})
				if err != nil {
					log.Error(ctx, "DownloadStoredECMSDocuments: failed to collect NFS fallback rows: %v", err)
				}
				if err == nil && len(nfsDocs) > 0 {
					for _, nd := range nfsDocs {
						docID, _ := uuid.Parse(nd.DocumentID)
						docs = append(docs, domain.CustomerDocument{
							DocumentID:       docID,
							RequestID:        nd.RequestID,
							OriginalFileName: nd.FileName,
							UploadedBy:       nd.UploadedBy,
							DocumentURL:      nd.FileURL,
							FileSize:         nd.FileSizeBytes,
						})
					}
				}
			}
		}
	}

	if len(docs) == 0 {
		return nil, nil, pgx.ErrNoRows
	}

	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get ECMS token: %w", err)
	}

	files := make([][]byte, len(docs))

	// Pre-compute the clean names to match extracted files
	cleanNames := make([]string, len(docs))
	for i, doc := range docs {
		cleanName := strings.ReplaceAll(doc.OriginalFileName, " ", "_")
		cleanName = strings.ReplaceAll(cleanName, "(", "")
		cleanName = strings.ReplaceAll(cleanName, ")", "")
		cleanName = strings.ReplaceAll(cleanName, ",", "")
		cleanName = strings.ReplaceAll(cleanName, "'", "")
		cleanNames[i] = cleanName
	}

	// Extract zip utility
	extractZipFiles := func(zipBytes []byte, expectedCleanName string) map[string][]byte {
		fileMap := make(map[string][]byte)
		zipReader, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
		if err == nil {
			for _, zipFile := range zipReader.File {
				f, err := zipFile.Open()
				if err == nil {
					content, err := io.ReadAll(f)
					if err == nil {
						fileMap[zipFile.Name] = content
					}
					f.Close()
				}
			}
		} else {
			// Not a valid zip file, assume it's just a raw single file (fallback).
			if expectedCleanName != "" {
				fileMap[expectedCleanName] = zipBytes
			} else if len(docs) == 1 {
				fileMap[cleanNames[0]] = zipBytes
			}
		}
		return fileMap
	}

	// First attempt: Download as batched single call if more than 1 doc
	if len(docs) > 1 {
		var docIDs []string
		for _, doc := range docs {
			docIDs = append(docIDs, doc.DocumentID.String())
		}
		transactionID := strings.Join(docIDs, ",")

		var customerID int64
		if reqCustomerID > 0 {
			customerID = reqCustomerID
		} else {
			err = r.db.QueryRow(ctx, `SELECT COALESCE(customer_id, 0) FROM customer_core.service_request WHERE request_id = $1`, docs[0].RequestID).Scan(&customerID)
			if err != nil {
				r.db.QueryRow(ctx, `SELECT customer_id FROM customer_core.customer_document WHERE request_id = $1 AND customer_id IS NOT NULL LIMIT 1`, docs[0].RequestID).Scan(&customerID)
			}
		}

		objectID := docs[0].RequestID
		if objectID == "" && customerID > 0 {
			objectID = fmt.Sprintf("%d", customerID)
		}

		log.Info(ctx, "DownloadStoredECMSDocuments: attempting bulk download with transaction_id=%s", transactionID)
		batchBytes, err := r.fetchECMSBitstream(ctx, token, cookies, objectID, transactionID)
		if err == nil {
			fileMap := extractZipFiles(batchBytes, "")
			successCount := 0
			for i := range docs {
				if content, ok := fileMap[cleanNames[i]]; ok {
					files[i] = content
					successCount++
				}
			}
			if successCount == len(docs) {
				return docs, files, nil
			}
			log.Info(ctx, "Bulk download succeeded but could only extract %d/%d files, falling back to individual download.", successCount, len(docs))
		} else {
			log.Info(ctx, "Bulk download failed (likely individually uploaded), falling back to individual download: %v", err)
		}
	}

	// Second attempt / Fallback: Download individually
	for i, doc := range docs {
		if files[i] != nil {
			continue
		}

		var customerID int64
		if reqCustomerID > 0 {
			customerID = reqCustomerID
		} else {
			err = r.db.QueryRow(ctx, `SELECT COALESCE(customer_id, 0) FROM customer_core.service_request WHERE request_id = $1`, doc.RequestID).Scan(&customerID)
			if err != nil {
				err = r.db.QueryRow(ctx, `SELECT customer_id FROM customer_core.customer_document WHERE request_id = $1 AND customer_id IS NOT NULL LIMIT 1`, doc.RequestID).Scan(&customerID)
				if err != nil {
					return nil, nil, fmt.Errorf("failed to fetch customer_id for download: %w", err)
				}
			}
		}

		objectID := doc.RequestID
		if objectID == "" {
			objectID = fmt.Sprintf("%d", customerID)
		}

		candidates := []string{doc.DocumentID.String()}
		var fileBytes []byte
		var lastErr error

		for _, transactionID := range candidates {
			fb, err := r.fetchECMSBitstream(ctx, token, cookies, objectID, transactionID)
			if err == nil {
				fileBytes = fb
				lastErr = nil
				break
			}
			lastErr = err
		}

		if lastErr != nil {
			return nil, nil, lastErr
		}

		fileMap := extractZipFiles(fileBytes, cleanNames[i])
		if content, ok := fileMap[cleanNames[i]]; ok {
			files[i] = content
		} else {
			// If not matching by name, just take the first file in the map (e.g. if single file fallback)
			for _, content := range fileMap {
				files[i] = content
				break
			}
		}
	}

	return docs, files, nil
}

func (r *DocumentUploadRepository) fetchECMSBitstream(ctx context.Context, token string, cookies []*http.Cookie, objectID string, transactionID string) ([]byte, error) {
	serviceName := r.cfg.GetString("ecms.serviceName")
	if serviceName == "" {
		serviceName = "/beimscrm/"
	}

	identifierMap := map[string]interface{}{
		"object_id":      objectID,
		"transaction_id": transactionID,
		"service_name":   serviceName,
	}
	identifierBytes, _ := json.Marshal(identifierMap)

	log.Info(ctx, "fetchECMSBitstream identifiers: %s", string(identifierBytes))

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	hIdent := make(textproto.MIMEHeader)
	hIdent.Set("Content-Disposition", `form-data; name="identifier"`)
	hIdent.Set("Content-Type", "application/json")
	identifierPart, err := writer.CreatePart(hIdent)
	if err != nil {
		return nil, err
	}
	identifierPart.Write(identifierBytes)
	writer.Close()

	baseUrl := r.cfg.GetString("ecms.baseUrl")
	downloadUrl := baseUrl + "/item/PLI/retrieve/bitstream"
	req, err := http.NewRequestWithContext(ctx, "POST", downloadUrl, body)
	if err != nil {
		return nil, err
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Token", token)

	res, err := r.ecmsHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	resBody, err := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ECMS download failed with transaction_id %s, identifiers: %s, status: %d, response: %s", transactionID, string(identifierBytes), res.StatusCode, string(resBody))
	}

	if err != nil {
		return nil, err
	}
	return resBody, nil
}

// ListStoredECMSDocumentsMetadata retrieves document metadata by requestID or customerID without fetching file contents.
func (r *DocumentUploadRepository) ListStoredECMSDocumentsMetadata(ctx context.Context, requestID string, reqCustomerID int64) ([]domain.CustomerDocument, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var rows pgx.Rows
	var err error

	if requestID != "" {
		b := dblib.Psql.Select(
			"document_id", "request_id", "document_type", "document_name",
			"original_file_name", "document_url", "ecms_reference", "file_size",
			"file_format", "upload_source", "verification_status", "uploaded_by",
			"created_at", "updated_at",
		).
			From("customer_core.customer_document").
			Where(sq.Eq{"request_id": requestID})
		query, args, qErr := b.ToSql()
		if qErr != nil {
			return nil, qErr
		}
		rows, err = r.db.Query(ctx, query, args...)
	} else if reqCustomerID > 0 {
		b := dblib.Psql.Select(
			"cd.document_id", "cd.request_id", "cd.document_type", "cd.document_name",
			"cd.original_file_name", "cd.document_url", "cd.ecms_reference", "cd.file_size",
			"cd.file_format", "cd.upload_source", "cd.verification_status", "cd.uploaded_by",
			"cd.created_at", "cd.updated_at",
		).
			From("customer_core.customer_document cd").
			Join("customer_core.service_request sr ON cd.request_id = sr.request_id").
			Where(sq.Eq{"sr.customer_id": reqCustomerID})
		query, args, qErr := b.ToSql()
		if qErr != nil {
			return nil, qErr
		}
		rows, err = r.db.Query(ctx, query, args...)
	} else {
		return nil, fmt.Errorf("either request_id or customer_id must be provided")
	}

	if err != nil {
		log.Error(ctx, "ListStoredECMSDocumentsMetadata: failed to execute query: %v", err)
		return nil, err
	}
	defer rows.Close()

	docs, err := pgx.CollectRows(rows, pgx.RowToStructByName[domain.CustomerDocument])
	if err != nil {
		log.Error(ctx, "ListStoredECMSDocumentsMetadata: failed to collect rows: %v", err)
		return nil, err
	}

	return docs, nil
}

// GetStoredECMSDocument retrieves a single document's bytes from ECMS.
func (r *DocumentUploadRepository) GetStoredECMSDocument(ctx context.Context, documentID string) (*domain.CustomerDocument, []byte, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select(
		"document_id", "request_id", "document_type", "document_name",
		"original_file_name", "document_url", "ecms_reference", "file_size",
		"file_format", "upload_source", "verification_status", "uploaded_by",
		"created_at", "updated_at",
	).
		From("customer_core.customer_document").
		Where(sq.Eq{"document_id": documentID})

	doc, err := dblib.SelectOne(ctx, r.db, b, pgx.RowToStructByName[domain.CustomerDocument])
	if err != nil {
		log.Error(ctx, "GetStoredECMSDocument: failed to fetch document metadata: %v", err)
		return nil, nil, err
	}

	if doc.ECMSReference == nil || *doc.ECMSReference == "" {
		return nil, nil, fmt.Errorf("document has no ECMS reference")
	}

	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get ECMS token: %w", err)
	}

	objectID := doc.RequestID
	transactionID := doc.DocumentID.String() // assuming the transaction_id was set to document_id during upload.

	// If ECMS Reference contains transaction IDs, they could be comma separated.
	// We'll just pass the document_id as transaction_id as done in bulk.

	fileBytes, err := r.fetchECMSBitstream(ctx, token, cookies, objectID, transactionID)
	if err != nil {
		// Fallback to ecms_reference as transaction_id if the reference was saved directly.
		fileBytes, err = r.fetchECMSBitstream(ctx, token, cookies, objectID, *doc.ECMSReference)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to fetch bitstream: %w", err)
		}
	}

	// ECMS might return a ZIP file for bitstream downloads. Let's try to extract it.
	cleanName := strings.ReplaceAll(doc.OriginalFileName, " ", "_")
	cleanName = strings.ReplaceAll(cleanName, "(", "")
	cleanName = strings.ReplaceAll(cleanName, ")", "")
	cleanName = strings.ReplaceAll(cleanName, ",", "")
	cleanName = strings.ReplaceAll(cleanName, "'", "")

	extractedBytes := extractSingleZipFile(fileBytes, cleanName)
	if extractedBytes != nil {
		return &doc, extractedBytes, nil
	}

	// If extraction failed or it wasn't a zip, just return the bytes.
	return &doc, fileBytes, nil
}

func extractSingleZipFile(zipBytes []byte, expectedCleanName string) []byte {
	reader, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil // Not a zip file
	}

	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		if expectedCleanName != "" && !strings.Contains(file.Name, expectedCleanName) {
			continue // Check name match if provided
		}

		rc, err := file.Open()
		if err != nil {
			continue
		}

		extracted, err := io.ReadAll(rc)
		rc.Close()

		if err == nil {
			return extracted
		}
	}

	// If specific name not found, just extract the first file.
	if len(reader.File) > 0 {
		for _, file := range reader.File {
			if file.FileInfo().IsDir() {
				continue
			}
			rc, err := file.Open()
			if err != nil {
				continue
			}
			extracted, err := io.ReadAll(rc)
			rc.Close()
			if err == nil {
				return extracted
			}
		}
	}

	return nil
}

// CreateSystemDocument inserts or updates a system document metadata entry
func (r *DocumentUploadRepository) CreateSystemDocument(ctx context.Context, doc *domain.SystemDocument) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Insert("customer_core.system_document").
		Columns("document_id", "display_name", "ecms_reference", "file_format").
		Values(doc.DocumentID, doc.DisplayName, doc.ECMSReference, doc.FileFormat).
		Suffix("ON CONFLICT (document_id) DO UPDATE SET display_name = EXCLUDED.display_name, ecms_reference = EXCLUDED.ecms_reference, file_format = EXCLUDED.file_format, updated_at = NOW() RETURNING id")

	query, args, qErr := b.ToSql()
	if qErr != nil {
		return qErr
	}
	err := r.db.QueryRow(ctx, query, args...).Scan(&doc.ID)
	if err != nil {
		log.Error(ctx, "CreateSystemDocument: failed to save system document: %v", err)
		return err
	}
	return nil
}

// CheckSystemDocumentExists checks if a system document with the given display name already exists
func (r *DocumentUploadRepository) CheckSystemDocumentExists(ctx context.Context, displayName string) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select("1").
		From("customer_core.system_document").
		Where(sq.Eq{"display_name": displayName, "is_deleted": false})

	query, args, err := b.ToSql()
	if err != nil {
		return false, err
	}

	var exists int
	err = r.db.QueryRow(ctx, query, args...).Scan(&exists)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		log.Error(ctx, "CheckSystemDocumentExists: query failed: %v", err)
		return false, err
	}

	return exists == 1, nil
}

// CheckSystemDocumentExistsByFilename checks if a system document with the given file format/name already exists
func (r *DocumentUploadRepository) CheckSystemDocumentExistsByFilename(ctx context.Context, filename string) (bool, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select("1").
		From("customer_core.system_document").
		Where(sq.Eq{"file_format": filename, "is_deleted": false})

	query, args, err := b.ToSql()
	if err != nil {
		return false, err
	}

	var exists int
	err = r.db.QueryRow(ctx, query, args...).Scan(&exists)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		log.Error(ctx, "CheckSystemDocumentExistsByFilename: query failed: %v", err)
		return false, err
	}

	return exists == 1, nil
}

// ListSystemDocuments returns all global system forms metadata
func (r *DocumentUploadRepository) ListSystemDocuments(ctx context.Context) ([]domain.SystemDocument, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select("id", "document_id", "display_name", "ecms_reference", "file_format", "is_deleted", "created_at", "updated_at").
		From("customer_core.system_document").
		Where(sq.Eq{"is_deleted": false}).
		OrderBy("display_name ASC")

	query, args, err := b.ToSql()
	if err != nil {
		return nil, err
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		log.Error(ctx, "ListSystemDocuments: query failed: %v", err)
		return nil, err
	}
	defer rows.Close()

	docs, err := pgx.CollectRows(rows, pgx.RowToStructByName[domain.SystemDocument])
	if err != nil {
		log.Error(ctx, "ListSystemDocuments: collect failed: %v", err)
		return nil, err
	}

	return docs, nil
}

// GetSystemDocumentByCode fetches a single system document by unique_code
func (r *DocumentUploadRepository) GetSystemDocumentByCode(ctx context.Context, document_id string) (*domain.SystemDocument, error) {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Select("id", "document_id", "display_name", "ecms_reference", "file_format", "is_deleted", "created_at", "updated_at").
		From("customer_core.system_document").
		Where(sq.Eq{"document_id": document_id, "is_deleted": false})

	doc, err := dblib.SelectOne(ctx, r.db, b, pgx.RowToStructByName[domain.SystemDocument])
	if err != nil {
		if err != pgx.ErrNoRows {
			log.Error(ctx, "GetSystemDocumentByCode: fetch failed: %v", err)
		}
		return nil, err
	}
	return &doc, nil
}

// DeleteSystemDocument soft deletes a system document by document_id
func (r *DocumentUploadRepository) DeleteSystemDocument(ctx context.Context, documentID string) error {
	timeout := r.cfg.GetDuration("db.QueryTimeoutMed")
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	b := dblib.Psql.Update("customer_core.system_document").
		Set("is_deleted", true).
		Set("updated_at", sq.Expr("NOW()")).
		Where(sq.Eq{"document_id": documentID})

	query, args, err := b.ToSql()
	if err != nil {
		return err
	}

	result, err := r.db.Exec(ctx, query, args...)
	if err != nil {
		log.Error(ctx, "DeleteSystemDocument: execute failed: %v", err)
		return err
	}

	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

// DownloadSystemDocument fetches a system document's bytes from ECMS
func (r *DocumentUploadRepository) DownloadSystemDocument(ctx context.Context, documentID string) ([]byte, *domain.SystemDocument, error) {
	doc, err := r.GetSystemDocumentByCode(ctx, documentID)
	if err != nil {
		return nil, nil, err
	}

	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get ECMS token: %w", err)
	}

	objectID := "SYSTEM_FORM_" + doc.DocumentID
	transactionID := doc.ECMSReference

	fileBytes, err := r.fetchECMSBitstream(ctx, token, cookies, objectID, transactionID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to fetch bitstream: %w", err)
	}

	cleanName := strings.ReplaceAll(doc.DisplayName, " ", "_")
	cleanName = strings.ReplaceAll(cleanName, "(", "")
	cleanName = strings.ReplaceAll(cleanName, ")", "")
	cleanName = strings.ReplaceAll(cleanName, ",", "")
	cleanName = strings.ReplaceAll(cleanName, "'", "")

	extractedBytes := extractSingleZipFile(fileBytes, cleanName)
	if extractedBytes != nil {
		return extractedBytes, doc, nil
	}

	return fileBytes, doc, nil
}

func (r *DocumentUploadRepository) UploadSystemDocumentToECMS(
	ctx context.Context,
	uniqueCode string,
	fileReader io.Reader,
	fileSize int64,
	fileName string,
) (string, error) {
	token, cookies, err := r.getECMSToken(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to get ECMS token: %w", err)
	}

	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="files"; filename="%s"`, fileName))
	importMime := mime.TypeByExtension(filepath.Ext(fileName))
	if importMime == "" {
		importMime = "application/octet-stream"
	}
	h.Set("Content-Type", importMime)

	filePart, err := writer.CreatePart(h)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(filePart, fileReader)
	if err != nil {
		return "", err
	}

	// ECMS Metadata
	serviceName := r.cfg.GetString("ecms.serviceName")
	if serviceName == "" {
		serviceName = "/beimscrm/"
	}
	metadataMap := map[string]interface{}{
		"object_id":      "SYSTEM_FORM_" + uniqueCode,
		"transaction_id": uniqueCode,
		"service_name":   serviceName,
	}
	metadataBytes, _ := json.Marshal(metadataMap)

	hMeta := make(textproto.MIMEHeader)
	hMeta.Set("Content-Disposition", `form-data; name="metadata"`)
	hMeta.Set("Content-Type", "application/json")
	metadataPart, err := writer.CreatePart(hMeta)
	if err != nil {
		return "", err
	}
	metadataPart.Write(metadataBytes)
	writer.Close()

	baseUrl := r.cfg.GetString("ecms.baseUrl")
	uploadUrl := baseUrl + "/item/PLI/create"
	req, err := http.NewRequestWithContext(ctx, "POST", uploadUrl, body)
	if err != nil {
		return "", err
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Token", token)

	res, err := r.ecmsHTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	respBody, _ := io.ReadAll(res.Body)
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusCreated {
		return "", formatECMSError(res.StatusCode, respBody)
	}

	ecmsReference := extractECMSReference(respBody)
	if ecmsReference == "" {
		// Fallback: If ECMS just returns a success message without an ID, use the uniqueCode
		if strings.Contains(string(respBody), "successfully") {
			return uniqueCode, nil
		}
		return "", fmt.Errorf("failed to extract ecms reference from response: %s", string(respBody))
	}

	return ecmsReference, nil
}
