package activities

import (
	"bytes"
	"context"
	"customer-service/core/workflowdto"
	repo "customer-service/repo/postgres"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"go.temporal.io/sdk/temporal"
)

const maxFileSizeBytes = 10 * 1024 * 1024 // 10 MB

// KYCActivities — groups all MinIO + CPC database activities
type KYCActivities struct {
	MinioClient *minio.Client
	Bucket      string
	CPCRepo     *repo.CPCApplicationRepository
}

// ─── UploadKYCDocuments ──────────────────────────────────────────

func (a *KYCActivities) UploadKYCDocuments(
	ctx context.Context,
	idempotencyKey string,
	idProof workflowdto.DocumentUpload,
	addressProof workflowdto.DocumentUpload,
) (workflowdto.KYCUploadResult, error) {

	idKey, idSize, err := a.uploadOne(ctx, idempotencyKey, "id_proof", idProof)
	if err != nil {
		return workflowdto.KYCUploadResult{}, fmt.Errorf("id proof upload: %w", err)
	}

	addrKey, addrSize, err := a.uploadOne(ctx, idempotencyKey, "address_proof", addressProof)
	if err != nil {
		_ = a.MinioClient.RemoveObject(ctx, a.Bucket, idKey, minio.RemoveObjectOptions{})
		return workflowdto.KYCUploadResult{}, fmt.Errorf("address proof upload: %w", err)
	}

	return workflowdto.KYCUploadResult{
		IDProofKey:       idKey,
		IDProofSize:      idSize,
		AddressProofKey:  addrKey,
		AddressProofSize: addrSize,
	}, nil
}

func (a *KYCActivities) uploadOne(
	ctx context.Context,
	idempotencyKey, category string,
	doc workflowdto.DocumentUpload,
) (string, int, error) {

	data, err := base64.StdEncoding.DecodeString(doc.FileBase64)
	if err != nil {
		return "", 0, temporal.NewNonRetryableApplicationError(
			"invalid base64 content", "InvalidFileContent", err,
		)
	}
	if len(data) == 0 {
		return "", 0, temporal.NewNonRetryableApplicationError(
			"empty file content", "InvalidFileContent", nil,
		)
	}
	if len(data) > maxFileSizeBytes {
		return "", 0, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("file too large: %d bytes (max %d)", len(data), maxFileSizeBytes),
			"InvalidFileContent", nil,
		)
	}

	objectKey := fmt.Sprintf(
		"applications/%s/%s_%s_%d.%s",
		idempotencyKey, category,
		strings.ToLower(doc.DocumentType),
		time.Now().Unix(),
		mimeToExt(doc.MimeType),
	)

	_, err = a.MinioClient.PutObject(
		ctx, a.Bucket, objectKey,
		bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{
			ContentType: doc.MimeType,
			UserMetadata: map[string]string{
				"original-filename": doc.FileName,
				"document-type":     doc.DocumentType,
				"uploaded-at":       time.Now().UTC().Format(time.RFC3339),
			},
		},
	)
	if err != nil {
		return "", 0, fmt.Errorf("minio upload: %w", err)
	}

	return objectKey, len(data), nil
}

// ─── DeleteKYCDocuments (compensation) ───────────────────────────

func (a *KYCActivities) DeleteKYCDocuments(
	ctx context.Context,
	result workflowdto.KYCUploadResult,
) error {
	var errs []string
	if result.IDProofKey != "" {
		if err := a.MinioClient.RemoveObject(
			ctx, a.Bucket, result.IDProofKey, minio.RemoveObjectOptions{},
		); err != nil {
			errs = append(errs, "id_proof: "+err.Error())
		}
	}
	if result.AddressProofKey != "" {
		if err := a.MinioClient.RemoveObject(
			ctx, a.Bucket, result.AddressProofKey, minio.RemoveObjectOptions{},
		); err != nil {
			errs = append(errs, "address_proof: "+err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("cleanup errors: %s", strings.Join(errs, "; "))
	}
	return nil
}

// ─── StageCPCApplication ─────────────────────────────────────────

func (a *KYCActivities) StageCPCApplication(
	ctx context.Context,
	in workflowdto.StageCPCApplicationInput,
) (workflowdto.StageCPCApplicationOutput, error) {
	return a.CPCRepo.Stage(ctx, in)
}

// ─── FinalizeCPCApplication ──────────────────────────────────────

func (a *KYCActivities) FinalizeCPCApplication(
	ctx context.Context,
	applicationID int64,
	status string,
	customerID int64,
	reviewedBy int64,
	notes string,
	rejectionReason string,
) error {
	return a.CPCRepo.Finalize(
		ctx, applicationID, status, customerID,
		reviewedBy, notes, rejectionReason,
	)
}

// ─── Helpers ─────────────────────────────────────────────────────

func mimeToExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "application/pdf":
		return "pdf"
	default:
		return "bin"
	}
}
