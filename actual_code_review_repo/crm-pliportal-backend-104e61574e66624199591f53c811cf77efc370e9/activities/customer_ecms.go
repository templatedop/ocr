package activities

import (
	"bytes"
	"context"
	"customer-service/core/domain"
	"customer-service/core/dto"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
)

// UploadCustomerDocumentsECMS is a Temporal Activity that uploads KYC documents and customer photo to ECMS.
func (a *Activities) UploadCustomerDocumentsECMS(
	ctx context.Context,
	input dto.CustomerECMSUploadInput,
) (dto.CustomerECMSUploadOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Info("UploadCustomerDocumentsECMS started", "customer_id", input.CustomerID)

	var output dto.CustomerECMSUploadOutput
	if a.docRepo == nil {
		logger.Warn("UploadCustomerDocumentsECMS: docRepo is nil, skipping ECMS upload")
		return output, nil
	}

	auditUser := ""
	if input.CreatedBy != nil {
		auditUser = fmt.Sprintf("%d", *input.CreatedBy)
	}

	// 1. Upload KYC Document (if provided and not eKYC)
	if !input.IsEKYC && strings.TrimSpace(input.FileBase64) != "" {
		fileBytes, err := decodeBase64File(input.FileBase64)
		if err != nil {
			logger.Error("UploadCustomerDocumentsECMS: invalid file_base64", "error", err)
			output.DocumentError = "invalid file_base64: " + err.Error()
		} else if len(fileBytes) > 0 {
			fileName := input.FileName
			if fileName == "" {
				fileName = "document"
			}
			reqID := input.KycReqID
			if reqID == "" {
				reqID = input.IdempotencyKey
			}
			if reqID == "" {
				reqID = fmt.Sprintf("%d", input.CustomerID)
			}
			docType := input.DocumentType
			if docType == "" {
				docType = "KYC_DOCUMENT"
			}

			customerDoc := domain.CustomerDocument{
				RequestID:          reqID,
				DocumentType:       docType,
				DocumentName:       docType,
				OriginalFileName:   fileName,
				FileSize:           int64(len(fileBytes)),
				FileFormat:         docFileExt(fileName),
				UploadSource:       "CUSTOMER_CREATE",
				UploadedBy:         auditUser,
				VerificationStatus: "PENDING",
				CreatedAt:          time.Now(),
			}

			_, _, _, _, err := a.docRepo.UploadECMSDocument(
				ctx,
				customerDoc,
				input.CustomerID,
				bytes.NewReader(fileBytes),
				int64(len(fileBytes)),
			)
			if err != nil {
				logger.Error("UploadCustomerDocumentsECMS: KYC document upload failed", "error", err)
				output.DocumentError = err.Error()
				return output, fmt.Errorf("kyc document ecms upload failed: %w", err)
			}
			output.DocumentUploaded = true
			logger.Info("UploadCustomerDocumentsECMS: KYC document uploaded successfully", "customer_id", input.CustomerID)
		}
	}

	// 2. Upload Customer Photo (if provided)
	if strings.TrimSpace(input.PhotoBase64) != "" {
		photoBytes, err := decodeBase64File(input.PhotoBase64)
		if err != nil {
			photoBytes, err = decodeBase64LenientFormat(input.PhotoBase64)
		}
		if err != nil {
			logger.Warn("UploadCustomerDocumentsECMS: photo_base64 has no decodable content", "error", err)
			output.PhotoError = "invalid photo_base64"
		} else if len(photoBytes) > 0 {
			photoReqID := input.IdempotencyKey
			if photoReqID == "" {
				photoReqID = input.KycReqID
			}
			if photoReqID == "" {
				photoReqID = fmt.Sprintf("%d", input.CustomerID)
			}
			photoSource := input.PhotoUploadSource
			if photoSource == "" {
				if input.IsEKYC {
					photoSource = "AADHAAR_VERIFIED"
				} else {
					photoSource = "MANUAL_UPLOAD"
				}
			}

			customerDoc := domain.CustomerDocument{
				RequestID:          photoReqID,
				DocumentType:       "PHOTO",
				DocumentName:       "PHOTO",
				OriginalFileName:   "customer_photo.jpg",
				FileSize:           int64(len(photoBytes)),
				FileFormat:         "jpg",
				UploadSource:       photoSource,
				UploadedBy:         auditUser,
				VerificationStatus: "PENDING",
				CreatedAt:          time.Now(),
			}

			_, _, _, _, err := a.docRepo.UploadECMSDocument(
				ctx,
				customerDoc,
				input.CustomerID,
				bytes.NewReader(photoBytes),
				int64(len(photoBytes)),
			)
			if err != nil {
				logger.Error("UploadCustomerDocumentsECMS: photo upload failed", "error", err)
				output.PhotoError = err.Error()
				return output, fmt.Errorf("photo ecms upload failed: %w", err)
			}
			output.PhotoUploaded = true
			logger.Info("UploadCustomerDocumentsECMS: photo uploaded successfully", "customer_id", input.CustomerID)
		}
	}

	return output, nil
}

func docFileExt(fileName string) string {
	ext := strings.TrimPrefix(filepath.Ext(fileName), ".")
	if ext == "" {
		return "unknown"
	}
	if len(ext) > 10 {
		return ext[:10]
	}
	return ext
}

func decodeBase64File(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if i := strings.Index(s, ","); i >= 0 {
			s = s[i+1:]
		}
	}
	s = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r':
			return -1
		}
		return r
	}, s)
	if s == "" {
		return nil, errors.New("empty base64 payload")
	}
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding,
		base64.URLEncoding, base64.RawURLEncoding,
	} {
		data, err := enc.DecodeString(s)
		if err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return nil, errors.New("invalid base64 encoding")
}

func decodeBase64LenientFormat(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		if i := strings.Index(s, ","); i >= 0 {
			s = s[i+1:]
		}
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '+', r == '/':
			b.WriteRune(r)
		case r == '-':
			b.WriteRune('+')
		case r == '_':
			b.WriteRune('/')
		}
	}
	clean := b.String()
	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}
	if clean == "" {
		return nil, errors.New("empty base64 payload")
	}
	return base64.RawStdEncoding.DecodeString(clean)
}
