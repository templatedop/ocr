// Package handler provides HTTP handlers for the Customer NFS service.
// Phase: Phase 3 — Supporting Endpoints
// Handler: DocumentHandler — covers DM-001..005
//
// DM-001: POST /nfs/documents/upload                    — multipart upload
// DM-002: GET  /nfs/documents/:document_id              — metadata
// DM-003: GET  /nfs/documents/:document_id/download     — file stream
// DM-004: DELETE /nfs/documents/:document_id            — delete (CREATED only)
// DM-005: POST /nfs/secure-upload/:token                — unauthenticated secure upload
package handler

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/client"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverHandler "gitlab.cept.gov.in/it-2.0-common/n-api-server/handler"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/activities"
	"customer-service/core/domain"
	"customer-service/core/port"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// DocumentHandler manages document upload, download, and lifecycle operations.
// FR-NFS-003 (Document management), FR-NFS-011 (Secure upload link).
// VR-NFS-009: max file size 5 MB.
// VR-NFS-010: allowed file types — application/pdf, image/jpeg, image/png.
type DocumentHandler struct {
	*serverHandler.Base

	srRepo  *repo.ServiceRequestRepository
	docRepo *repo.DocumentUploadRepository
	tc      client.Client
	cfg     *config.Config
}

const maxUploadSize = 200 * 1024      // 200 KB
const maxMinioUploadSize = 200 * 1024 // 200 KB

// NewDocumentHandler constructs the handler and wires dependencies via Uber FX.
func NewDocumentHandler(
	srRepo *repo.ServiceRequestRepository,
	docRepo *repo.DocumentUploadRepository,
	tc client.Client,
	cfg *config.Config,
) *DocumentHandler {
	base := serverHandler.New("Document").
		SetPrefix("/v1").
		AddPrefix("")
	return &DocumentHandler{
		Base:    base,
		srRepo:  srRepo,
		docRepo: docRepo,
		tc:      tc,
		cfg:     cfg,
	}
}

// Routes registers all document management HTTP routes.
func (h *DocumentHandler) Routes() []serverRoute.Route {
	return []serverRoute.Route{
		serverRoute.POST("/nfs/documents/upload", h.UploadDocument).Name("Upload Document").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/nfs/documents/upload", h.UploadDocument).Name("Upload Document (CP)").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/nfs/documents/upload", h.UploadDocument).Name("Upload Document (AP)").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/nfs/documents/upload", h.UploadDocument).Name("Upload Document (CG)").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.GET("/nfs/documents/:document_id", h.GetDocumentMetadata).Name("Get Document Metadata"),
		serverRoute.GET("/cp/nfs/documents/:document_id", h.GetDocumentMetadata).Name("Get Document Metadata (CP)"),
		serverRoute.GET("/ap/nfs/documents/:document_id", h.GetDocumentMetadata).Name("Get Document Metadata (AP)"),
		serverRoute.GET("/cg/nfs/documents/:document_id", h.GetDocumentMetadata).Name("Get Document Metadata (CG)"),
		serverRoute.GET("/nfs/documents/:document_id/download", h.DownloadDocument).Name("Download Document"),
		serverRoute.GET("/cp/nfs/documents/:document_id/download", h.DownloadDocument).Name("Download Document (CP)"),
		serverRoute.GET("/ap/nfs/documents/:document_id/download", h.DownloadDocument).Name("Download Document (AP)"),
		serverRoute.GET("/cg/nfs/documents/:document_id/download", h.DownloadDocument).Name("Download Document (CG)"),
		serverRoute.DELETE("/nfs/documents/:document_id", h.DeleteDocument).Name("Delete Document").UserId("user_id"),
		serverRoute.DELETE("/cp/nfs/documents/:document_id", h.DeleteDocument).Name("Delete Document (CP)").UserId("user_id"),
		serverRoute.DELETE("/ap/nfs/documents/:document_id", h.DeleteDocument).Name("Delete Document (AP)").UserId("user_id"),
		serverRoute.DELETE("/cg/nfs/documents/:document_id", h.DeleteDocument).Name("Delete Document (CG)").UserId("user_id"),
		// serverRoute.POST("/nfs/secure-upload/:token", h.SecureUploadDocument).Name("Secure Upload Document").
		// 	Public(serverRoute.TokenNotRequired),
		// serverRoute.POST("/documents/minio/upload", h.UploadToMinio).Name("Upload To Minio"),
		serverRoute.POST("/documents/upload-ecms", h.UploadToECMSandDB).Name("Upload To ECMS and DB").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/documents/upload-ecms", h.UploadToECMSandDB).Name("Upload To ECMS and DB (CP)").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/documents/upload-ecms", h.UploadToECMSandDB).Name("Upload To ECMS and DB (AP)").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/documents/upload-ecms", h.UploadToECMSandDB).Name("Upload To ECMS and DB (CG)").UserId("uploaded_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/documents/download-ecms", h.DownloadFromECMSandDB).Name("Download From ECMS and DB").UserId("user_id").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.POST("/cp/documents/download-ecms", h.DownloadFromECMSandDB).Name("Download From ECMS and DB (CP)").UserId("user_id").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.POST("/ap/documents/download-ecms", h.DownloadFromECMSandDB).Name("Download From ECMS and DB (AP)").UserId("user_id").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.POST("/cg/documents/download-ecms", h.DownloadFromECMSandDB).Name("Download From ECMS and DB (CG)").UserId("user_id").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/documents/minio/download", h.DownloadFromMinio).Name("Download From Minio"),
		serverRoute.GET("/cp/documents/minio/download", h.DownloadFromMinio).Name("Download From Minio (CP)"),
		serverRoute.GET("/ap/documents/minio/download", h.DownloadFromMinio).Name("Download From Minio (AP)"),
		serverRoute.GET("/cg/documents/minio/download", h.DownloadFromMinio).Name("Download From Minio (CG)"),

		//upload and download common documents
		serverRoute.POST("/documents/system/upload", h.UploadSystemDocument).Name("Upload System Document").UserId("created_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cp/documents/system/upload", h.UploadSystemDocument).Name("Upload System Document (CP)").UserId("created_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/ap/documents/system/upload", h.UploadSystemDocument).Name("Upload System Document (AP)").UserId("created_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.POST("/cg/documents/system/upload", h.UploadSystemDocument).Name("Upload System Document (CG)").UserId("created_by").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentUpload(h.cfg)),
		serverRoute.GET("/documents/system", h.ListSystemDocuments).Name("List System Documents"),
		serverRoute.GET("/cp/documents/system", h.ListSystemDocuments).Name("List System Documents (CP)"),
		serverRoute.GET("/ap/documents/system", h.ListSystemDocuments).Name("List System Documents (AP)"),
		serverRoute.GET("/cg/documents/system", h.ListSystemDocuments).Name("List System Documents (CG)"),
		serverRoute.GET("/documents/ecms-list", h.ListECMSDocuments).Name("List ECMS Documents"),
		serverRoute.GET("/cp/documents/ecms-list", h.ListECMSDocuments).Name("List ECMS Documents (CP)"),
		serverRoute.GET("/ap/documents/ecms-list", h.ListECMSDocuments).Name("List ECMS Documents (AP)"),
		serverRoute.GET("/cg/documents/ecms-list", h.ListECMSDocuments).Name("List ECMS Documents (CG)"),
		serverRoute.GET("/documents/:document_id/stream-ecms", h.StreamECMSDocument).Name("Stream ECMS Document").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cp/documents/:document_id/stream-ecms", h.StreamECMSDocument).Name("Stream ECMS Document (CP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/ap/documents/:document_id/stream-ecms", h.StreamECMSDocument).Name("Stream ECMS Document (AP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cg/documents/:document_id/stream-ecms", h.StreamECMSDocument).Name("Stream ECMS Document (CG)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/documents/system/:document_id/download", h.DownloadSystemDocument).Name("Download System Document").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cp/documents/system/:document_id/download", h.DownloadSystemDocument).Name("Download System Document (CP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/ap/documents/system/:document_id/download", h.DownloadSystemDocument).Name("Download System Document (AP)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.GET("/cg/documents/system/:document_id/download", h.DownloadSystemDocument).Name("Download System Document (CG)").
			DependsOn(port.ECMSToken(h.cfg), port.ECMSDocumentDownload(h.cfg)),
		serverRoute.DELETE("/documents/system/:document_id", h.DeleteSystemDocument).Name("Delete System Document").UserId("user_id"),
		serverRoute.DELETE("/cp/documents/system/:document_id", h.DeleteSystemDocument).Name("Delete System Document (CP)").UserId("user_id"),
		serverRoute.DELETE("/ap/documents/system/:document_id", h.DeleteSystemDocument).Name("Delete System Document (AP)").UserId("user_id"),
		serverRoute.DELETE("/cg/documents/system/:document_id", h.DeleteSystemDocument).Name("Delete System Document (CG)").UserId("user_id"),
	}
}

// ─── DM-001 ───────────────────────────────────────────────────────────────────

// UploadDocument handles multipart document upload for an NFS request.
// VR-NFS-009: max file size 5 MB (enforced by framework middleware).
// VR-NFS-010: allowed MIME types — application/pdf, image/jpeg, image/png.
// Stores metadata in customer_core.document_upload; file stored in DMS (STUB).
func (h *DocumentHandler) UploadDocument(
	sctx *serverRoute.Context,
	req UploadDocumentRequest,
) (*resp.DocumentUploadResponse, error) {
	// Validate that the request exists and is in an uploadable status.
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "UploadDocument: request not found: %s", req.RequestID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Request %s not found", req.RequestID)}
		}
		log.Error(sctx.Ctx, "UploadDocument: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}

	uploadableStatuses := map[string]bool{
		"CREATED": true, "PENDING_DOCUMENTS": true, "DATA_ENTRY_IN_PROGRESS": true,
	}
	if !uploadableStatuses[string(sr.Status)] {
		return nil, fmt.Errorf("documents cannot be uploaded when request is in status %s", sr.Status)
	}

	// VR-NFS-010: MIME type validation — done via injected form file header.
	// Framework receives multipart file via sctx.Request.FormFile("file").
	// STUB: file stored in DMS (INT-NFS-006).
	// TODO: stream file to DMS and receive storage reference.
	// allowedMIMEs := map[string]bool{
	// 	"application/pdf": true,
	// 	"image/jpeg":      true,
	// 	"image/png":       true,
	// }

	// STUB: simulate file receipt metadata. In production, receive via multipart form.
	// mimeType := "application/pdf" // populated from form file header
	// fileName := "document.pdf"
	// fileSize := int64(0)
	// if !allowedMIMEs[mimeType] {
	// 	return nil, fmt.Errorf("file type %q not allowed; allowed types: PDF, JPEG, PNG (VR-NFS-010)", mimeType)
	// }

	// // VR-NFS-009: 5MB hard limit.
	// maxSize := int64(5 * 1024 * 1024)
	// if fileSize > maxSize {
	// 	return nil, fmt.Errorf("file size %d exceeds 5MB limit (VR-NFS-009)", fileSize)
	// }

	// document_type is paired with file by index. As a convenience, a single
	// document_type is applied to every uploaded file; otherwise the counts must match.
	if len(req.DocumentType) != 1 && len(req.DocumentType) != len(req.File) {
		return nil, fmt.Errorf("document_type count (%d) must be 1 or match file count (%d)", len(req.DocumentType), len(req.File))
	}

	// Synchronous validation to prevent uploading the wrong form type for Merge/Unmerge requests
	for _, dt := range req.DocumentType {
		if sr.RequestType == "UNMERGE_CUSTOMER_ID" && dt == "MERGING_FORM" {
			return nil, &apierrors.AppError{Code: 422, Message: "document_type MERGING_FORM is not valid for UNMERGE_CUSTOMER_ID requests. Please upload UNMERGE_FORM and ORIGINAL_MERGE_FORM_COPY."}
		}
		if sr.RequestType == "MERGE_CUSTOMER_ID" && (dt == "UNMERGE_FORM" || dt == "ORIGINAL_MERGE_FORM_COPY") {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("document_type %s is not valid for MERGE_CUSTOMER_ID requests. Please upload MERGING_FORM.", dt)}
		}
	}

	// Missing-documents send-back (migration 053):
	//   - CP request uploaded from the customer portal (channel CP) while documents are
	//     pending: the upload also records them as received, in one call (confirmTypes);
	//   - any other upload during the missing-documents stage is refused: the post
	//     office records the documents via documents-received, and their scans are
	//     uploaded in data entry.
	var confirmTypes []string
	if _, tracked := domain.NFSDocRules[sr.RequestType]; tracked && (sr.IsAwaitingMissingDocs() || sr.IsMissingDocsDataEntry()) {
		portal := sr.Channel == workflows.ChannelCP && req.Channel == workflows.ChannelCP && sr.IsDocumentsMissing()
		switch {
		case portal:
		case sr.IsMissingDocsDataEntry():
			return nil, &apierrors.AppError{Code: 422, Message: "the missing documents were received at the post office; upload their scans through data entry"}
		default:
			return nil, missingDocsNotYetReceivedError(sctx, h.srRepo, sr)
		}
		pending, perr := h.srRepo.PendingMissingDocTypes(sctx.Ctx, sr.RequestID)
		if perr != nil {
			return nil, perr
		}
		answered := map[string]bool{}
		for _, dt := range req.DocumentType {
			if !answersPending(sr.RequestType, dt, pending) {
				return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf(
					"document_type %s was not requested; awaited document(s): %s", dt, strings.Join(pending, ", "))}
			}
			// One record per requested document: several files of one type, or two
			// proofs for ADDRESS_PROOF, record it once.
			if m := domain.NFSDocMatchType(sr.RequestType, dt); !answered[m] {
				answered[m] = true
				confirmTypes = append(confirmTypes, dt)
			}
		}
	}
	missingDocsUpload := len(confirmTypes) > 0

	var mimeType string
	var createdDocs []*domain.DocumentUpload

	for i, file := range req.File {
		docType := req.DocumentType[0]
		if len(req.DocumentType) == len(req.File) {
			docType = req.DocumentType[i]
		}

		mimeType, err = ValidateUploadDocument(sctx, file)

		doc := &domain.DocumentUpload{
			RequestID:          req.RequestID,
			DocumentType:       docType,
			FileName:           file.Filename,
			FileSizeBytes:      file.Size,
			MimeType:           mimeType,
			FileURL:            fmt.Sprintf("ecms/nfs/%s/%s", req.RequestID, file.Filename),
			VerificationStatus: "PENDING",
			UploadedBy:         req.UploadedBy,
			CreatedBy:          req.UploadedBy,
			UploadChannel:      req.Channel,
		}

		created, err := h.docRepo.Create(sctx.Ctx, doc)
		if err != nil {
			log.Error(sctx.Ctx, "UploadDocument: failed to save document metadata for %s: %v", req.RequestID, err)
			return nil, err
		}

		createdDocs = append(createdDocs, created)
	}

	if len(req.File) > 0 {
		var documentIDs []string
		for _, doc := range createdDocs {
			documentIDs = append(documentIDs, doc.DocumentID)
		}

		ecmsRef, err := h.docRepo.UploadNFSDocumentsToECMS(
			sctx.Ctx,
			sr.CustomerID,
			req.RequestID,
			documentIDs,
			req.File,
			req.UploadedBy,
		)
		if err != nil {
			log.Error(sctx.Ctx, "UploadDocument: failed to upload documents to ECMS: %v", err)
			if missingDocsUpload {
				// Never record a missing document whose scan did not reach ECMS.
				return nil, ecmsAppError(err)
			}
		} else if ecmsRef != "" {
			log.Info(sctx.Ctx, "UploadDocument: files uploaded to ECMS with ref %s", ecmsRef)
		}
	}

	// CP portal: record the uploaded missing documents in the same call. When nothing
	// is pending the workflow is signalled and the request returns to the stage that
	// sent it back. If this fails the scans stay stored; the upload can be repeated.
	var missingDocsResult *resp.DocumentsReceivedData
	if missingDocsUpload && len(createdDocs) > 0 {
		result, toDataEntry, err := receiveMissingDocs(sctx, h.srRepo, h.tc, sr, confirmTypes, req.UploadedBy, false, nil)
		if err != nil {
			log.Error(sctx.Ctx, "UploadDocument: documents stored but not recorded for %s: %v", req.RequestID, err)
			return nil, err
		}
		log.Info(sctx.Ctx, "UploadDocument: CP portal upload recorded for %s received=%v closed=%v pending=%v",
			req.RequestID, result.Received, result.Closed, result.Pending)
		missingDocsResult = &resp.NewDocumentsReceivedResponse(sr.RequestID, sr.TicketNumber,
			result.Received, result.Closed, result.Pending, result.AwaitingUpload, toDataEntry, result.ReadyForReview).Data
	}

	// Legacy re-submission (requests not on the missing-documents flow): signal
	// documents_submitted so the workflow continues.
	if len(createdDocs) > 0 && sr.Status == "PENDING_DOCUMENTS" && sr.DocumentStatus == nil {

		submitPayload := activities.DocumentsSubmittedPayload{
			RequestID:   sr.RequestID,
			SubmittedBy: req.UploadedBy,
		}

		wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
		if err != nil {
			log.Error(sctx.Ctx, "UploadDocument: failed to get workflow state for %s: %v", req.RequestID, err)
			return nil, err
		}

		err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDocumentsSubmitted, submitPayload)
		if err != nil {
			log.Error(sctx.Ctx, "UploadDocument: failed to signal workflow %s: %v", wfID, err)
			return nil, err
		}
	}

	log.Info(sctx.Ctx, "UploadDocument: saved document %s for request %s", createdDocs[0].DocumentID, req.RequestID)
	//r := resp.NewDocumentUploadResponse(created.DocumentID, req.RequestID, req.DocumentType, fileName, created.FileURL, mimeType, fileSize)
	r := resp.NewDocumentUploadResponse(createdDocs, req.RequestID)
	r.MissingDocuments = missingDocsResult
	return r, nil
}

// ─── DM-002 ───────────────────────────────────────────────────────────────────

// GetDocumentMetadata returns stored metadata for a document without the file bytes.
func (h *DocumentHandler) GetDocumentMetadata(
	sctx *serverRoute.Context,
	req GetDocumentMetadataRequest,
) (*resp.DocumentMetadataResponse, error) {
	doc, err := h.docRepo.GetByID(sctx.Ctx, req.DocumentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "GetDocumentMetadata: document not found: %s", req.DocumentID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Document %s not found", req.DocumentID)}
		}
		log.Error(sctx.Ctx, "GetDocumentMetadata: failed to fetch document %s: %v", req.DocumentID, err)
		return nil, err
	}

	r := &resp.DocumentMetadataResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: resp.DocumentMetadataData{
			DocumentID:         doc.DocumentID,
			RequestID:          doc.RequestID,
			DocumentType:       doc.DocumentType,
			FileName:           doc.FileName,
			FileSizeBytes:      doc.FileSizeBytes,
			MIMEType:           doc.MimeType,
			VerificationStatus: doc.VerificationStatus,
			UploadedBy:         doc.UploadedBy,
			UploadedAt:         resp.FormatTime(doc.UploadedAt),
		},
	}
	return r, nil
}

// ─── DM-003 ───────────────────────────────────────────────────────────────────

// DownloadDocument streams the document file bytes from DMS.
// STUB: returns download URL metadata; in production, proxies DMS stream.
func (h *DocumentHandler) DownloadDocument(
	sctx *serverRoute.Context,
	req DownloadDocumentRequest,
) (*resp.DocumentDownloadResponse, error) {
	doc, err := h.docRepo.GetByID(sctx.Ctx, req.DocumentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "DownloadDocument: document not found: %s", req.DocumentID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Document %s not found", req.DocumentID)}
		}
		log.Error(sctx.Ctx, "DownloadDocument: failed to fetch document %s: %v", req.DocumentID, err)
		return nil, err
	}

	// STUB: in production, generate a pre-signed DMS URL or proxy the file stream.
	// TODO: call DMS (INT-NFS-006) to get pre-signed download URL.
	log.Info(sctx.Ctx, "DownloadDocument [STUB]: generating download URL for document %s", req.DocumentID)

	r := &resp.DocumentDownloadResponse{
		StatusCodeAndMessage: port.FetchSuccess,
		Data: resp.DocumentDownloadData{
			DocumentID:    doc.DocumentID,
			FileName:      doc.FileName,
			MIMEType:      doc.MimeType,
			FileSizeBytes: doc.FileSizeBytes,
			DownloadURL:   fmt.Sprintf("/dms/documents/%s/download", doc.DocumentID),
		},
	}
	return r, nil
}

// ─── DM-004 ───────────────────────────────────────────────────────────────────

// DeleteDocument deletes a document only if the associated request is in CREATED status.
// FR-NFS-003: document lifecycle management.
func (h *DocumentHandler) DeleteDocument(
	sctx *serverRoute.Context,
	req DeleteDocumentRequest,
) (*resp.DocumentDeleteResponse, error) {
	doc, err := h.docRepo.GetByID(sctx.Ctx, req.DocumentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			log.Error(sctx.Ctx, "DeleteDocument: document not found: %s", req.DocumentID)
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("Document %s not found", req.DocumentID)}
		}
		log.Error(sctx.Ctx, "DeleteDocument: failed to fetch document %s: %v", req.DocumentID, err)
		return nil, err
	}

	// Check parent request status — only CREATED requests allow document deletion.
	sr, err := h.srRepo.GetByID(sctx.Ctx, doc.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "DeleteDocument: failed to fetch parent request %s: %v", doc.RequestID, err)
		return nil, err
	}
	if sr.Status != "CREATED" {
		return nil, fmt.Errorf("documents can only be deleted when request is in CREATED status (current: %s)", sr.Status)
	}

	if err := h.docRepo.Delete(sctx.Ctx, req.DocumentID); err != nil {
		log.Error(sctx.Ctx, "DeleteDocument: failed to delete document %s: %v", req.DocumentID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "DeleteDocument: deleted document %s for request %s", req.DocumentID, doc.RequestID)
	r := resp.NewDocumentDeleteResponse(req.DocumentID, true)
	return r, nil
}

func (h *DocumentHandler) UploadToMinio(
	sctx *serverRoute.Context,
	req UploadToMinioRequest,
) (*resp.MinioUploadResponse, error) {
	if len(req.File) == 0 {
		return nil, fmt.Errorf("no file uploaded")
	}
	fileHeader := req.File[0]

	if fileHeader.Size > maxMinioUploadSize {
		log.Error(sctx.Ctx, "File too large: %d bytes (max %d)", fileHeader.Size, maxMinioUploadSize)
		return nil, fmt.Errorf("file exceeds maximum allowed size of 200KB")
	}

	fileName := filepath.Base(fileHeader.Filename)
	objectPath, err := buildObjectPath(req.FolderPath, fileName)
	if err != nil {
		log.Error(sctx.Ctx, "Invalid object path: %v", err)
		return nil, err
	}

	file, err := fileHeader.Open()
	if err != nil {
		log.Error(sctx.Ctx, "Failed to open uploaded file: %v", err)
		return nil, err
	}
	defer file.Close()

	contentType := fileHeader.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	etag, err := h.docRepo.UploadFileToMinio(
		sctx.Ctx,
		objectPath,
		file,
		fileHeader.Size,
		contentType,
	)
	if err != nil {
		log.Error(sctx.Ctx, "Failed to upload to MinIO: %v", err)
		return nil, err
	}

	return &resp.MinioUploadResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: http.StatusCreated,
			Message:    "File uploaded successfully",
			Success:    true,
		},
		FolderPath: req.FolderPath,
		FileName:   fileName,
		FileSize:   fileHeader.Size,
		ETag:       etag,
	}, nil
}

func (h *DocumentHandler) DownloadFromMinio(
	sctx *serverRoute.Context,
	req DownloadFromMinioRequest,
) (*resp.MinioDownloadResponse, error) {
	objectPath, err := buildObjectPath(req.FolderPath, req.FileName)
	if err != nil {
		log.Error(sctx.Ctx, "DownloadFromMinio: invalid object path: %v", err)
		return nil, err
	}

	fileReader, contentType, err := h.docRepo.DownloadFileFromMinio(sctx.Ctx, objectPath)
	if err != nil {
		log.Error(sctx.Ctx, "DownloadFromMinio: failed to download from MinIO: %v", err)
		if strings.Contains(err.Error(), "object does not exist") || strings.Contains(err.Error(), "not found") {
			return nil, &apierrors.AppError{Code: http.StatusNotFound, Message: fmt.Sprintf("file not found: %s", req.FileName)}
		}
		return nil, err
	}
	defer fileReader.Close()

	if contentType == "" {
		contentType = mime.TypeByExtension(path.Ext(req.FileName))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
	}

	fileBytes, err := io.ReadAll(fileReader)
	if err != nil {
		log.Error(sctx.Ctx, "DownloadFromMinio: failed to read file bytes: %v", err)
		return nil, err
	}

	return &resp.MinioDownloadResponse{
		StatusCodeAndMessage: port.StatusCodeAndMessage{
			StatusCode: http.StatusOK,
			Message:    "File downloaded successfully",
			Success:    true,
		},
		FileName:    req.FileName,
		FileContent: base64.StdEncoding.EncodeToString(fileBytes),
		FileSize:    int64(len(fileBytes)),
		ContentType: contentType,
	}, nil
}

func buildObjectPath(folderPath, fileName string) (string, error) {
	if strings.ContainsAny(fileName, `/\\`) {
		return "", fmt.Errorf("invalid file name")
	}
	if strings.Contains(folderPath, "..") || strings.Contains(fileName, "..") {
		return "", fmt.Errorf("invalid path: traversal not allowed")
	}
	folder := strings.Trim(folderPath, "/")
	name := strings.Trim(fileName, "/")
	if folder == "" || name == "" {
		return "", fmt.Errorf("invalid path")
	}
	return path.Join(folder, name), nil
}

// ─── DM-005 ───────────────────────────────────────────────────────────────────

// SecureUploadDocument handles unauthenticated document upload via a secure token link.
// This endpoint has no authentication middleware — token IS the authorization.
// BR-NFS-014: secure link expires in 7 days, max 3 attempts per request.
// BR-NFS-014: on 3rd attempt, status → DOCUMENTS_EXPIRED.
// On success: signals "docs_received" to the running workflow.
// Status transition: PENDING_DOCUMENTS → PENDING_APPROVAL.
// VR-NFS-009: 5MB file size limit.
// VR-NFS-010: PDF/JPEG/PNG only.
func (h *DocumentHandler) SecureUploadDocument(
	sctx *serverRoute.Context,
	req SecureUploadDocumentRequest,
) (*resp.SecureUploadResponse, error) {
	// Validate secure upload token — look up in customer_core.secure_upload_links.
	link, err := h.srRepo.GetSecureUploadLink(sctx.Ctx, req.Token)
	if err != nil {
		if err == pgx.ErrNoRows {
			log.Error(sctx.Ctx, "SecureUploadDocument: invalid or expired token: %s", req.Token)
			return nil, &apierrors.AppError{Code: 400, Message: "Invalid or expired upload link (BR-NFS-014)"}
		}
		log.Error(sctx.Ctx, "SecureUploadDocument: token lookup failed: %v", err)
		return nil, err
	}

	// STUB: validate file type and size (same as DM-001).
	mimeType := "application/pdf"
	fileName := "secure_document.pdf"
	fileSize := int64(0)

	allowedMIMEs := map[string]bool{
		"application/pdf": true, "image/jpeg": true, "image/png": true,
	}
	if !allowedMIMEs[mimeType] {
		return nil, fmt.Errorf("file type %q not allowed (VR-NFS-010)", mimeType)
	}

	doc := &domain.DocumentUpload{
		RequestID:          link.RequestID,
		DocumentType:       req.DocumentType,
		FileName:           fileName,
		FileSizeBytes:      fileSize,
		MimeType:           mimeType,
		FileURL:            fmt.Sprintf("dms/nfs/%s/%s", link.RequestID, fileName),
		VerificationStatus: "PENDING",
		UploadedBy:         "customer-secure-link",
		CreatedBy:          "customer-secure-link",
	}

	created, err := h.docRepo.Create(sctx.Ctx, doc)
	if err != nil {
		log.Error(sctx.Ctx, "SecureUploadDocument: failed to save document for request %s: %v", link.RequestID, err)
		return nil, err
	}

	// Update status PENDING_DOCUMENTS → PENDING_APPROVAL.
	audit := &domain.AuditLog{
		RequestID: link.RequestID,
		// ActionType:    "PENDING_APPROVAL",
		ActionType:    "STATUS_CHANGE", // was "PENDING_APPROVAL"
		NewValueJSON:  fmt.Sprintf(`{"document_id":"%s","via":"secure_link"}`, created.DocumentID),
		PerformedByID: "customer",
		Notes:         strPtr("Documents uploaded via secure link"),
	}
	_, err = h.srRepo.UpdateStatus(sctx.Ctx, link.RequestID, "PENDING_APPROVAL", strPtr("customer"), nil, nil, audit)
	if err != nil {
		log.Error(sctx.Ctx, "SecureUploadDocument: failed to update status for %s: %v", link.RequestID, err)
		return nil, err
	}

	// Signal workflow: "docs_received" → WF-NFS-004 or WF-NFS-002 (manual path).
	wfID, wfRunID, wfErr := h.srRepo.GetWorkflowState(sctx.Ctx, link.RequestID)
	if wfErr == nil {
		signalPayload := map[string]string{"document_id": created.DocumentID, "request_id": link.RequestID}
		if signalErr := h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, "docs_received", signalPayload); signalErr != nil {
			// Non-fatal: log and continue. Workflow will pick up status change on next poll.
			log.Error(sctx.Ctx, "SecureUploadDocument: failed to signal workflow %s: %v", wfID, signalErr)
		} else {
			log.Info(sctx.Ctx, "SecureUploadDocument: signaled workflow %s for request %s", wfID, link.RequestID)
		}
	}

	// Mark token as used (increment attempt counter).
	if markErr := h.srRepo.MarkSecureUploadUsed(sctx.Ctx, req.Token); markErr != nil {
		log.Error(sctx.Ctx, "SecureUploadDocument: failed to mark token used: %v", markErr)
	}

	log.Info(sctx.Ctx, "SecureUploadDocument: document %s uploaded for request %s via secure link", created.DocumentID, link.RequestID)

	r := resp.NewSecureUploadResponse(created.DocumentID, "PENDING_APPROVAL", link.LinkGenerationCount)
	return r, nil
}

// ecmsUploadMeta carries the per-request metadata applied to every file pushed
// to ECMS. Each caller (the dedicated upload endpoint, the customer-create
// flow, etc.) builds one and hands it to uploadDocumentsToECMS.
type ecmsUploadMeta struct {
	RequestID    string
	DocumentType string
	DocumentName string
	UploadSource string
	UploadedBy   string
}

// uploadDocumentsToECMS uploads each file to ECMS and persists its document
// metadata via the repository. It is a plain package-level function (not a
// handler method) so any handler can reuse it without routing through another
// HTTP endpoint — e.g. UploadToECMSandDB and CreateCustomer both call it.
// uploadDocumentToECMS uploads a single document (from any io.Reader) to ECMS
// and persists its metadata. Used for both multipart files and inline
// (base64-decoded) content, so callers don't need a *multipart.FileHeader.
func uploadDocumentToECMS(
	sctx *serverRoute.Context,
	docRepo *repo.DocumentUploadRepository,
	customerID int64,
	originalFileName string,
	size int64,
	reader io.Reader,
	meta ecmsUploadMeta,
) (resp.EcmsDBUploadFileResponse, error) {
	customerDoc := domain.CustomerDocument{
		RequestID:          meta.RequestID,
		DocumentType:       meta.DocumentType,
		DocumentName:       meta.DocumentName,
		OriginalFileName:   originalFileName,
		FileSize:           size,
		FileFormat:         customerDocumentFileFormat(originalFileName),
		UploadSource:       meta.UploadSource,
		UploadedBy:         meta.UploadedBy,
		VerificationStatus: "PENDING",
		CreatedAt:          time.Now(),
	}

	documentID, docCategoryIndexID, storedFileName, objectPath, err := docRepo.UploadECMSDocument(
		sctx.Ctx,
		customerDoc,
		customerID,
		reader,
		size,
	)
	if err != nil {
		return resp.EcmsDBUploadFileResponse{}, err
	}

	return resp.EcmsDBUploadFileResponse{
		DocumentID:         documentID.String(),
		DocCategoryIndexID: docCategoryIndexID,
		FolderPath:         customerDoc.DocumentURL,
		FileName:           storedFileName,
		ObjectPath:         objectPath,
		FileSize:           size,
	}, nil
}

func uploadDocumentsToECMS(
	sctx *serverRoute.Context,
	docRepo *repo.DocumentUploadRepository,
	customerID int64,
	files []*multipart.FileHeader,
	meta ecmsUploadMeta,
) ([]resp.EcmsDBUploadFileResponse, error) {
	if len(files) == 0 {
		return nil, nil
	}

	var docs []domain.CustomerDocument
	for _, fileHeader := range files {
		customerDoc := domain.CustomerDocument{
			RequestID:          meta.RequestID,
			DocumentType:       meta.DocumentType,
			DocumentName:       meta.DocumentName,
			OriginalFileName:   fileHeader.Filename,
			FileSize:           fileHeader.Size,
			FileFormat:         customerDocumentFileFormat(fileHeader.Filename),
			UploadSource:       meta.UploadSource,
			UploadedBy:         meta.UploadedBy,
			VerificationStatus: "PENDING",
			CreatedAt:          time.Now(),
		}
		docs = append(docs, customerDoc)
	}

	docs, err := docRepo.UploadBatchECMSDocuments(sctx.Ctx, docs, customerID, files)
	if err != nil {
		log.Error(sctx.Ctx, "uploadDocumentsToECMS: failed to batch upload to ECMS: %v", err)
		return nil, err
	}

	var uploadFiles []resp.EcmsDBUploadFileResponse
	for _, doc := range docs {
		uploadFiles = append(uploadFiles, resp.EcmsDBUploadFileResponse{
			DocumentID:         doc.DocumentID.String(),
			DocCategoryIndexID: 1,
			FolderPath:         doc.DocumentURL,
			FileName:           doc.DocumentURL, // objectPath
			ObjectPath:         doc.DocumentURL,
			FileSize:           doc.FileSize,
		})
	}

	return uploadFiles, nil
}

func (h *DocumentHandler) UploadToECMSandDB(
	sctx *serverRoute.Context,
	req DocumentStoreUploadRequest,
) (*resp.EcmsDBUploadResponse, error) {
	if req.CustomerID <= 0 {
		return nil, fmt.Errorf("customer_id is required")
	}

	if len(req.Files) == 0 {
		return nil, &apierrors.AppError{Code: 400, Message: "at least one file is required"}
	}

	uploadFiles, err := uploadDocumentsToECMS(sctx, h.docRepo, req.CustomerID, req.Files, ecmsUploadMeta{
		RequestID:    req.RequestID,
		DocumentType: string(req.DocumentType),
		DocumentName: req.DocumentCategory,
		UploadSource: req.ModuleName,
		UploadedBy:   fmt.Sprintf("%v", req.UploadedBy),
	})
	if err != nil {
		return nil, err
	}

	return resp.NewEcmsDBUploadResponse(uploadFiles), nil
}

func (h *DocumentHandler) DownloadFromECMSandDB(
	sctx *serverRoute.Context,
	req DocumentStoreDownloadRequest,
) (*resp.EcmsDBDownloadResponse, error) {
	if req.CustomerID <= 0 && req.RequestID == "" && req.DocumentID == "" {
		return nil, fmt.Errorf("either customer_id, request_id, or document_id is required")
	}

	docs, filesBytes, err := h.docRepo.DownloadStoredECMSDocuments(sctx.Ctx, req.RequestID, req.DocumentID, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "DownloadFromECMSandDB: failed to download from ECMS: %v", err)
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: http.StatusNotFound, Message: "documents not found in database"}
		}
		if strings.Contains(err.Error(), "status: 404") {
			return nil, &apierrors.AppError{Code: http.StatusNotFound, Message: "document not found in ECMS"}
		}
		return nil, err
	}

	var downloadFiles []resp.EcmsDBDownloadFileResponse

	for i, doc := range docs {
		if i >= len(filesBytes) {
			break
		}

		downloadFiles = append(downloadFiles, resp.EcmsDBDownloadFileResponse{
			DocumentID:  doc.DocumentID.String(),
			FileName:    doc.OriginalFileName,
			FileContent: base64.StdEncoding.EncodeToString(filesBytes[i]),
			FileSize:    doc.FileSize,
		})
	}

	return resp.NewEcmsDBDownloadResponse(downloadFiles), nil
}

// ─── DM-NEW: ECMS List & Stream ───────────────────────────────────────────────

func (h *DocumentHandler) ListECMSDocuments(
	sctx *serverRoute.Context,
	req struct {
		RequestID  string `query:"request_id"`
		CustomerID int64  `query:"customer_id"`
	},
) (*resp.EcmsDBUploadResponse, error) { // Using EcmsDBUploadResponse because it has a list of files format we can reuse, or we can use a new response type.
	if req.RequestID == "" && req.CustomerID <= 0 {
		return nil, &apierrors.AppError{Code: 400, Message: "either request_id or customer_id query parameter is required"}
	}

	docs, err := h.docRepo.ListStoredECMSDocumentsMetadata(sctx.Ctx, req.RequestID, req.CustomerID)
	if err != nil {
		log.Error(sctx.Ctx, "ListECMSDocuments: failed to list documents: %v", err)
		return nil, err
	}

	var listFiles []resp.EcmsDBUploadFileResponse
	for _, doc := range docs {
		listFiles = append(listFiles, resp.EcmsDBUploadFileResponse{
			DocumentID:         doc.DocumentID.String(),
			DocCategoryIndexID: 1,
			FolderPath:         doc.DocumentURL,
			FileName:           doc.OriginalFileName,
			ObjectPath:         doc.DocumentURL,
			FileSize:           doc.FileSize,
		})
	}

	return resp.NewEcmsDBUploadResponse(listFiles), nil
}

func (h *DocumentHandler) StreamECMSDocument(
	sctx *serverRoute.Context,
	req struct {
		DocumentID string `path:"document_id"`
	},
) (*resp.EcmsDBDownloadResponse, error) {
	if req.DocumentID == "" {
		return nil, &apierrors.AppError{Code: 400, Message: "document_id path parameter is required"}
	}

	doc, fileBytes, err := h.docRepo.GetStoredECMSDocument(sctx.Ctx, req.DocumentID)
	if err != nil {
		log.Error(sctx.Ctx, "StreamECMSDocument: failed to fetch document: %v", err)
		return nil, &apierrors.AppError{Code: 404, Message: "document not found or download failed"}
	}

	downloadFiles := []resp.EcmsDBDownloadFileResponse{
		{
			DocumentID:  doc.DocumentID.String(),
			FileName:    doc.OriginalFileName,
			FileContent: base64.StdEncoding.EncodeToString(fileBytes),
			FileSize:    doc.FileSize,
		},
	}

	return resp.NewEcmsDBDownloadResponse(downloadFiles), nil
}

// ─── DM-SYSTEM: Global Forms ────────────────────────────────────────────────────

func (h *DocumentHandler) UploadSystemDocument(
	sctx *serverRoute.Context,
	req UploadSystemDocumentRequest,
) (*resp.SystemDocumentUploadResponse, error) {
	if req.DisplayName == "" {
		return nil, &apierrors.AppError{Code: 400, Message: "display_name is required"}
	}
	if len(req.File) == 0 {
		return nil, &apierrors.AppError{Code: 400, Message: "file is required"}
	}

	exists, err := h.docRepo.CheckSystemDocumentExists(sctx.Ctx, req.DisplayName)
	if err != nil {
		return nil, &apierrors.AppError{Code: 500, Message: fmt.Sprintf("failed to check document existence: %v", err)}
	}
	if exists {
		return nil, &apierrors.AppError{Code: 409, Message: "document with the same display name already exists"}
	}

	file, err := req.File[0].Open()
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer file.Close()

	generatedUniqueCode := uuid.New().String()

	filename := req.File[0].Filename
	if len(filename) > 50 {
		ext := filepath.Ext(filename)
		name := filename[:len(filename)-len(ext)]
		maxNameLen := 50 - len(ext)
		if maxNameLen > 0 {
			filename = name[:maxNameLen] + ext
		} else {
			if len(ext) > 50 {
				filename = ext[:50]
			} else {
				filename = ext
			}
		}
	}

	filenameExists, err := h.docRepo.CheckSystemDocumentExistsByFilename(sctx.Ctx, filename)
	if err != nil {
		return nil, &apierrors.AppError{Code: 500, Message: fmt.Sprintf("failed to check document file existence: %v", err)}
	}
	if filenameExists {
		return nil, &apierrors.AppError{Code: 409, Message: "document with the same file name already exists"}
	}

	// Upload to ECMS directly, bypassing customer_document
	ecmsReference, err := h.docRepo.UploadSystemDocumentToECMS(
		sctx.Ctx,
		generatedUniqueCode,
		file,
		req.File[0].Size,
		filename,
	)
	if err != nil {
		return nil, &apierrors.AppError{Code: 500, Message: fmt.Sprintf("failed to upload to ECMS: %v", err)}
	}

	sysDoc := domain.SystemDocument{
		DocumentID:    generatedUniqueCode,
		DisplayName:   req.DisplayName,
		ECMSReference: ecmsReference,
		FileFormat:    &filename,
	}
	if err := h.docRepo.CreateSystemDocument(sctx.Ctx, &sysDoc); err != nil {
		return nil, &apierrors.AppError{Code: 500, Message: fmt.Sprintf("failed to save to database: %v", err)}
	}

	return resp.NewSystemDocumentUploadResponse(
		fmt.Sprintf("%d", sysDoc.ID),
		sysDoc.DocumentID,
		sysDoc.DisplayName,
		ecmsReference,
	), nil
}

func (h *DocumentHandler) ListSystemDocuments(
	sctx *serverRoute.Context,
	req struct{},
) (*resp.SystemDocumentListResponse, error) {
	docs, err := h.docRepo.ListSystemDocuments(sctx.Ctx)
	if err != nil {
		return nil, err
	}

	var listFiles []resp.SystemDocumentListFile
	for _, doc := range docs {
		fileName := ""
		if doc.FileFormat != nil {
			fileName = *doc.FileFormat
		}
		listFiles = append(listFiles, resp.SystemDocumentListFile{
			DocumentID:  doc.DocumentID,
			DisplayName: doc.DisplayName,
			FileName:    fileName,
		})
	}

	return resp.NewSystemDocumentListResponse(listFiles), nil
}

func (h *DocumentHandler) DownloadSystemDocument(
	sctx *serverRoute.Context,
	req GetSystemDocumentbyID,
) (*resp.EcmsDBDownloadResponse, error) {
	fileBytes, doc, err := h.docRepo.DownloadSystemDocument(sctx.Ctx, req.DocumentID)
	if err != nil {
		log.Error(sctx.Ctx, "DownloadSystemDocument: failed to fetch document %s: %v", req.DocumentID, err)
		return nil, &apierrors.AppError{Code: 404, Message: "document not found or download failed"}
	}

	fileName := doc.DisplayName
	if doc.FileFormat != nil {
		fileName = *doc.FileFormat
	}

	downloadFiles := []resp.EcmsDBDownloadFileResponse{
		{
			DocumentID:  doc.DocumentID,
			FileName:    fileName,
			FileContent: base64.StdEncoding.EncodeToString(fileBytes),
			FileSize:    int64(len(fileBytes)),
		},
	}

	return resp.NewEcmsDBDownloadResponse(downloadFiles), nil
}

func (h *DocumentHandler) DeleteSystemDocument(
	sctx *serverRoute.Context,
	req GetSystemDocumentbyID,
) (*port.StatusCodeAndMessage, error) { // Using port.StatusCodeAndMessage
	if req.DocumentID == "" {
		return nil, &apierrors.AppError{Code: 400, Message: "document_id path parameter is required"}
	}

	err := h.docRepo.DeleteSystemDocument(sctx.Ctx, req.DocumentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, &apierrors.AppError{Code: 404, Message: "system document not found"}
		}
		return nil, &apierrors.AppError{Code: 500, Message: fmt.Sprintf("failed to delete system document: %v", err)}
	}

	return &port.StatusCodeAndMessage{
		StatusCode: 200,
		Success:    true,
		Message:    "deleted successfully",
	}, nil
}
