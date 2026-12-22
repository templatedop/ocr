package handler

// Missing-documents send-back endpoints (migration 053), shared by manual name
// change and manual address change. Routes are registered in NameChangeHandler.Routes:
//
//   POST /v1/nfs/requests/:request_id/request-documents   (routes the send-back via the workflow)
//   POST /v1/nfs/requests/:request_id/documents-received  (records received documents)
//   GET  /v1/nfs/requests/:request_id/missing-documents   (lists the missing-document rows)
//
// Flow: the QC reviewer or approver sends the request back with a list of document
// types → the workflow sets PENDING_DOCUMENTS / DOCUMENTS_MISSING and creates one
// PENDING row per type → the request stays in PENDING_DOCUMENTS until nothing is
// pending; the documents come in:
//   - CP request, customer portal: POST /nfs/documents/upload (channel CP) uploads
//     and records them in one call → back to the stage that sent it back;
//   - post office (any office, any channel — a CP customer who does not use the
//     portal too): documents-received records what the customer handed over → the
//     workflow moves the request to DATA_ENTRY_IN_PROGRESS → the scans are uploaded
//     in data entry → quality check (PENDING_QC).

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/client"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	serverRoute "gitlab.cept.gov.in/it-2.0-common/n-api-server/route"

	"customer-service/core/domain"
	resp "customer-service/handler/response"
	repo "customer-service/repo/postgres"
	"customer-service/workflows"
)

// validateMissingDocsForSendBack checks the missing_documents list of a send-back
// against the document types allowed for the request type. It returns the
// normalised (upper-case, de-duplicated) list or a 422 AppError.
func validateMissingDocsForSendBack(sr *domain.ServiceRequest, docTypes []string) ([]string, error) {
	if len(docTypes) == 0 {
		return nil, &apierrors.AppError{Code: 422, Message: "missing_documents is required when decision is SEND_BACK"}
	}
	if _, ok := domain.NFSDocRules[sr.RequestType]; !ok {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("missing-documents send-back is not supported for %s requests", sr.RequestType)}
	}
	docs, err := domain.ValidateNFSDocTypes(sr.RequestType, docTypes)
	if err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: err.Error()}
	}
	return docs, nil
}

// answersPending reports whether docType answers one of the pending document types:
// the type itself, an accepted alternative (a newspaper notification for a gazette)
// or an accepted address proof (PASSPORT for ADDRESS_PROOF).
func answersPending(requestType, docType string, pending []string) bool {
	answers := domain.NFSDocMatchType(requestType, docType) // PASSPORT → ADDRESS_PROOF
	for _, p := range pending {
		if p == docType || p == answers {
			return true
		}
		for _, alt := range domain.NFSDocAlternatives(requestType, p) {
			if alt == docType {
				return true
			}
		}
	}
	return false
}

// awaitingLabels names each document awaiting its scan by what was received
// (PASSPORT for an ADDRESS_PROOF row), else by the requested type.
func awaitingLabels(awaiting [][2]string) []string {
	labels := make([]string, 0, len(awaiting))
	for _, a := range awaiting {
		if a[1] != "" {
			labels = append(labels, a[1])
		} else {
			labels = append(labels, a[0])
		}
	}
	return labels
}

// checkMissingDocsScanUpload guards data entry after the missing documents were
// recorded as received at a post office (DATA_ENTRY_IN_PROGRESS): while scans are
// still awaited, the uploaded document_type must be one of them. Once every scan is
// in, data entry works as usual.
func checkMissingDocsScanUpload(sctx *serverRoute.Context, srRepo *repo.ServiceRequestRepository, sr *domain.ServiceRequest, docType string) error {
	awaiting, err := srRepo.MissingDocsAwaitingUpload(sctx.Ctx, sr.RequestID)
	if err != nil {
		return err
	}
	if len(awaiting) == 0 {
		return nil
	}
	for _, a := range awaiting {
		if domain.ScanMatchesReceived(sr.RequestType, docType, a[0], a[1]) {
			return nil
		}
	}
	return &apierrors.AppError{Code: 422, Message: fmt.Sprintf(
		"document_type %s was not received at the post office; scans to upload: %s",
		docType, strings.Join(awaitingLabels(awaiting), ", "))}
}

// missingDocsNotYetReceivedError is returned when data entry or an office upload is
// attempted while documents are still to be received at the post office.
func missingDocsNotYetReceivedError(sctx *serverRoute.Context, srRepo *repo.ServiceRequestRepository, sr *domain.ServiceRequest) error {
	if sr.DocumentStatus != nil && *sr.DocumentStatus == domain.DocumentStatusReceived {
		// All recorded as received; the workflow has not moved the request to data
		// entry yet (or its signal failed — documents-received again re-sends it).
		return &apierrors.AppError{Code: 409, Message: fmt.Sprintf(
			"the missing documents of request %s are recorded as received and the request is moving to data entry; retry shortly, or call documents-received again if it does not move",
			sr.RequestID)}
	}
	pending, _ := srRepo.PendingMissingDocTypes(sctx.Ctx, sr.RequestID)
	return &apierrors.AppError{Code: 422, Message: fmt.Sprintf(
		"request %s is waiting for missing documents (%s): record them at the post office via POST /nfs/requests/%s/documents-received; the request then moves to data entry for the scans",
		sr.RequestID, strings.Join(pending, ", "), sr.RequestID)}
}

// How missing documents arrived (missing_document_request.received_via): a CP
// customer's portal upload, or an office (data entry + documents-received) for every
// channel — including a CP customer who submits at a post office.
const (
	receivedViaPortal     = "Portal"
	receivedViaPostOffice = "PostOffice"
)

// requestMissingDocumentsViaWorkflow sends a PENDING_QC request back through the
// QC decision signal, or a PENDING_APPROVAL request through the approval decision
// signal, with the missing document types.
func (h *NameChangeHandler) requestMissingDocumentsViaWorkflow(
	sctx *serverRoute.Context,
	req RequestMissingDocumentsRequest,
	sr *domain.ServiceRequest,
) (*resp.RequestMissingDocumentsResponse, error) {
	docs, vErr := validateMissingDocsForSendBack(sr, req.MissingDocuments)
	if vErr != nil {
		return nil, vErr
	}

	wfID, wfRunID, err := h.srRepo.GetWorkflowState(sctx.Ctx, req.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "RequestMissingDocuments: failed to get workflow state for %s: %v", req.RequestID, err)
		return nil, err
	}

	switch sr.Status {
	case "PENDING_QC":
		payload := workflows.QCDecisionPayload{
			Decision:         workflows.QCDecisionSendBack,
			ReviewedBy:       req.RequestedBy,
			Remarks:          req.MessageToCustomer,
			MissingDocuments: docs,
		}
		err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalQCDecision, payload)
	case "PENDING_APPROVAL":
		payload := workflows.ApprovalDecisionPayload{
			Decision:         "SEND_BACK",
			ApprovedBy:       req.RequestedBy,
			Reason:           req.MessageToCustomer,
			MissingDocuments: docs,
		}
		err = h.tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalApprovalDecision, payload)
	default:
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf(
			"request %s is in status %s; missing documents can be requested only in PENDING_QC or PENDING_APPROVAL", req.RequestID, sr.Status)}
	}
	if err != nil {
		log.Error(sctx.Ctx, "RequestMissingDocuments: failed to signal workflow %s: %v", wfID, err)
		return nil, err
	}

	log.Info(sctx.Ctx, "RequestMissingDocuments: %s sent back from %s for %v", req.RequestID, sr.Status, docs)
	r := resp.NewRequestMissingDocumentsResponse(req.RequestID, sr.TicketNumber, "PENDING_DOCUMENTS", "", "", "", 0, docs)
	r.Data.Message = "Request sent back for missing documents. The customer will be notified by SMS and email."
	return r, nil
}

// DocumentsReceived records, at the post office (any office), the missing document
// types the customer handed over; no scan is needed yet. When nothing is pending,
// document_status becomes DOCUMENTS_RECEIVED and the workflow moves the request to
// DATA_ENTRY_IN_PROGRESS, where the scans are uploaded before quality check.
func (h *NameChangeHandler) DocumentsReceived(
	sctx *serverRoute.Context,
	req DocumentsReceivedRequest,
) (*resp.DocumentsReceivedResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "DocumentsReceived: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	if _, ok := domain.NFSDocRules[sr.RequestType]; !ok {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("missing documents are not tracked for %s requests", sr.RequestType)}
	}
	// A specific proof may be confirmed for a category (PASSPORT for ADDRESS_PROOF).
	docs, err := domain.ValidateNFSReceivedDocTypes(sr.RequestType, req.ReceivedDocuments)
	if err != nil {
		return nil, &apierrors.AppError{Code: 422, Message: err.Error()}
	}

	receivedBy := strconv.FormatInt(req.ReceivedBy, 10)

	// Recovery: everything was already received (DOCUMENTS_RECEIVED) but the request
	// is still in PENDING_DOCUMENTS, so the workflow signal failed — re-send it.
	if sr.Status == "PENDING_DOCUMENTS" && sr.DocumentStatus != nil && *sr.DocumentStatus == domain.DocumentStatusReceived {
		awaiting, err := h.srRepo.MissingDocsAwaitingUpload(sctx.Ctx, sr.RequestID)
		if err != nil {
			return nil, err
		}
		toDataEntry := len(awaiting) > 0
		if err := signalDocumentsReceived(sctx, h.srRepo, h.tc, sr, receivedBy, docs, req.Remarks, toDataEntry); err != nil {
			return nil, err
		}
		return resp.NewDocumentsReceivedResponse(sr.RequestID, sr.TicketNumber, docs, nil, nil,
			awaitingLabels(awaiting), toDataEntry, !toDataEntry), nil
	}

	result, toDataEntry, err := receiveMissingDocs(sctx, h.srRepo, h.tc, sr, docs, receivedBy, true, req.Remarks)
	if err != nil {
		return nil, err
	}
	log.Info(sctx.Ctx, "DocumentsReceived: %s received=%v closed=%v pending=%v to_data_entry=%v",
		sr.RequestID, result.Received, result.Closed, result.Pending, toDataEntry)
	return resp.NewDocumentsReceivedResponse(sr.RequestID, sr.TicketNumber, result.Received, result.Closed,
		result.Pending, result.AwaitingUpload, toDataEntry, result.ReadyForReview), nil
}

// receiveMissingDocs records docs as received for a request waiting for missing
// documents. When nothing is pending it signals the workflow: to the data-entry
// stage (toDataEntry) when the documents came in at a post office or a scan is
// still missing, else straight back to the stage that sent it back (CP portal
// upload, scans already in). atPostOffice: recorded by an office without scans;
// otherwise (CP portal) each document needs its scan.
// Business-rule failures come back as 409 / 422 AppErrors.
func receiveMissingDocs(
	sctx *serverRoute.Context,
	srRepo *repo.ServiceRequestRepository,
	tc client.Client,
	sr *domain.ServiceRequest,
	docs []string,
	receivedBy string,
	atPostOffice bool,
	remarks *string,
) (result *repo.ReceiveMissingDocsResult, toDataEntry bool, err error) {
	via := receivedViaPortal
	if atPostOffice {
		via = receivedViaPostOffice
	}
	result, err = srRepo.ReceiveMissingDocs(sctx.Ctx, repo.ReceiveMissingDocsInput{
		RequestID:     sr.RequestID,
		RequestType:   sr.RequestType,
		DocTypes:      docs,
		ReceivedBy:    receivedBy,
		ReceivedVia:   via,
		Remarks:       strDeref(remarks),
		RequireUpload: !atPostOffice,
	})
	if err != nil {
		var notPending *repo.MissingDocsNotPendingError
		var noUpload *repo.MissingDocsNoUploadError
		switch {
		case errors.Is(err, repo.ErrNotWaitingForDocuments):
			msg := fmt.Sprintf("request %s is not waiting for missing documents (status %s)", sr.RequestID, sr.Status)
			switch {
			case sr.IsMissingDocsDataEntry():
				msg = fmt.Sprintf("the missing documents of request %s are already received; upload their scans in data entry", sr.RequestID)
			case sr.Status == "WITHDRAWN" && sr.RejectionReason != nil && strings.HasPrefix(*sr.RejectionReason, "Auto-withdrawn"):
				msg = fmt.Sprintf("request %s was withdrawn automatically because the documents were not received in time; documents can't be accepted", sr.RequestID)
			}
			return nil, false, &apierrors.AppError{Code: 409, Message: msg}
		case errors.As(err, &notPending):
			pending, _ := srRepo.PendingMissingDocTypes(sctx.Ctx, sr.RequestID)
			return nil, false, &apierrors.AppError{Code: 422, Message: fmt.Sprintf(
				"%s were not requested or are already received; pending documents: %s",
				strings.Join(notPending.DocTypes, ", "), strings.Join(pending, ", "))}
		case errors.As(err, &noUpload):
			return nil, false, &apierrors.AppError{Code: 422, Message: fmt.Sprintf(
				"no scan of %s was uploaded with this request", strings.Join(noUpload.DocTypes, ", "))}
		}
		return nil, false, err
	}

	if result.AllReceived {
		toDataEntry = atPostOffice || len(result.AwaitingUpload) > 0
		if err := signalDocumentsReceived(sctx, srRepo, tc, sr, receivedBy, result.Received, remarks, toDataEntry); err != nil {
			return nil, false, err
		}
	}
	return result, toDataEntry, nil
}

// attachMissingDocScans links scans uploaded in data entry to the documents already
// recorded as received at the post office. Data entry sends the request to QC once
// nothing is awaiting its scan.
func attachMissingDocScans(
	sctx *serverRoute.Context,
	srRepo *repo.ServiceRequestRepository,
	sr *domain.ServiceRequest,
	scans []repo.MissingDocScan,
	uploadedBy string,
) (*repo.AttachMissingDocScansResult, error) {
	result, err := srRepo.AttachMissingDocScans(sctx.Ctx, sr.RequestID, sr.RequestType, scans, uploadedBy)
	if err != nil {
		if errors.Is(err, repo.ErrNotWaitingForDocuments) {
			return nil, &apierrors.AppError{Code: 409, Message: fmt.Sprintf("request %s is not in data entry for missing documents", sr.RequestID)}
		}
		return nil, err
	}
	return result, nil
}

// signalDocumentsReceived tells the workflow every missing document is in;
// toDataEntry sends the request to the data-entry stage (then QC) instead of
// straight back. If the signal fails, calling documents-received again re-sends it.
func signalDocumentsReceived(
	sctx *serverRoute.Context,
	srRepo *repo.ServiceRequestRepository,
	tc client.Client,
	sr *domain.ServiceRequest,
	receivedBy string,
	received []string,
	remarks *string,
	toDataEntry bool,
) error {
	wfID, wfRunID, err := srRepo.GetWorkflowState(sctx.Ctx, sr.RequestID)
	if err != nil {
		log.Error(sctx.Ctx, "DocumentsReceived: failed to get workflow state for %s: %v", sr.RequestID, err)
		return err
	}
	payload := workflows.DocumentsReceivedPayload{
		ReceivedBy:   receivedBy,
		Received:     received,
		Remarks:      strDeref(remarks),
		AtPostOffice: toDataEntry,
	}
	if err := tc.SignalWorkflow(sctx.Ctx, wfID, wfRunID, workflows.SignalDocumentsReceived, payload); err != nil {
		log.Error(sctx.Ctx, "DocumentsReceived: failed to signal workflow %s for %s: %v (call documents-received again to retry)", wfID, sr.RequestID, err)
		return err
	}
	return nil
}

// ListMissingDocuments returns the missing-document rows of a request (SRS
// "Request Missing Document" table: name, requested date, status, received date).
func (h *NameChangeHandler) ListMissingDocuments(
	sctx *serverRoute.Context,
	req ListMissingDocumentsRequest,
) (*resp.MissingDocumentsListResponse, error) {
	sr, err := h.srRepo.GetByID(sctx.Ctx, req.RequestID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, &apierrors.AppError{Code: 404, Message: fmt.Sprintf("request not found: %s", req.RequestID)}
		}
		log.Error(sctx.Ctx, "ListMissingDocuments: failed to fetch request %s: %v", req.RequestID, err)
		return nil, err
	}
	items, err := h.srRepo.ListMissingDocs(sctx.Ctx, sr.RequestID)
	if err != nil {
		return nil, err
	}
	// For a category row (ADDRESS_PROOF) list the documents that satisfy it, so the
	// screen can offer them when the scan is uploaded.
	for i := range items {
		items[i].AcceptedDocumentTypes = domain.NFSDocAcceptedTypes(sr.RequestType, items[i].DocumentType)
	}
	return resp.NewMissingDocumentsListResponse(sr, items), nil
}
