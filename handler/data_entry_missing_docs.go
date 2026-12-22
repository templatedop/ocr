package handler

// Missing documents captured at the manual data-entry step (all NFS journeys).
//
// When the customer hands over only some of the required documents, the operator
// uploads what was handed over and lists the ones still missing (missing_documents),
// with optional free-text remarks, on the data-entry call. The documents uploaded
// are kept, and the request is sent back at the same time (PENDING_DOCUMENTS) —
// the workflow runs the same missing-documents sub-flow as a QC send-back
// (customer SMS / email, reminder, auto-withdraw). When the missing documents are
// received at a post office the request returns to DATA_ENTRY_IN_PROGRESS, where
// their scans are uploaded, and then goes to QC. With no missing_documents the
// request advances to QC as before.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	apierrors "gitlab.cept.gov.in/it-2.0-common/n-api-errors"

	"customer-service/core/domain"
	resp "customer-service/handler/response"
)

const dataEntryRemarksMaxLen = 1000

var dataEntryDocTypePattern = regexp.MustCompile(`^[A-Z0-9_]{1,100}$`)

// resolveDataEntryMissingDocs normalises the missing_documents sent on a
// data-entry call: comma-separated values are split, entries are trimmed,
// upper-cased and de-duplicated. For request types that have a document rule
// (name, address, bank, merge, unmerge) each type is checked against it. An
// empty list is valid and returns nil.
func resolveDataEntryMissingDocs(requestType string, raw []string) ([]string, error) {
	cleaned := make([]string, 0, len(raw))
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			if d := strings.ToUpper(strings.TrimSpace(part)); d != "" {
				cleaned = append(cleaned, d)
			}
		}
	}
	if len(cleaned) == 0 {
		return nil, nil
	}
	if _, ok := domain.NFSDocRules[requestType]; ok {
		docs, err := domain.ValidateNFSDocTypes(requestType, cleaned)
		if err != nil {
			return nil, &apierrors.AppError{Code: 422, Message: "missing_documents: " + err.Error()}
		}
		return docs, nil
	}
	seen := make(map[string]bool, len(cleaned))
	out := make([]string, 0, len(cleaned))
	for _, d := range cleaned {
		if !dataEntryDocTypePattern.MatchString(d) {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("missing_documents: invalid document type %q", d)}
		}
		if seen[d] {
			return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("missing_documents: document type %s is listed more than once", d)}
		}
		seen[d] = true
		out = append(out, d)
	}
	return out, nil
}

// cleanDataEntryRemarks trims the remarks, returns nil for blank, and rejects
// text longer than dataEntryRemarksMaxLen.
func cleanDataEntryRemarks(remarks *string) (*string, error) {
	if remarks == nil {
		return nil, nil
	}
	s := strings.TrimSpace(*remarks)
	if s == "" {
		return nil, nil
	}
	if len([]rune(s)) > dataEntryRemarksMaxLen {
		return nil, &apierrors.AppError{Code: 422, Message: fmt.Sprintf("remarks must be at most %d characters", dataEntryRemarksMaxLen)}
	}
	return &s, nil
}

// dataEntryAuditJSON adds missing_documents / remarks to the data-entry audit
// snapshot. With neither, base is returned unchanged.
func dataEntryAuditJSON(base string, missing []string, remarks *string) string {
	if len(missing) == 0 && remarks == nil {
		return base
	}
	m := map[string]interface{}{}
	if err := json.Unmarshal([]byte(base), &m); err != nil {
		return base
	}
	if len(missing) > 0 {
		m["missing_documents"] = missing
	}
	if remarks != nil {
		m["remarks"] = *remarks
	}
	b, err := json.Marshal(m)
	if err != nil {
		return base
	}
	return string(b)
}

// dataEntryResultStatus is the status a data-entry call leaves the request in:
// PENDING_DOCUMENTS when the operator listed missing documents and the request type
// tracks them (the workflow sends the request back for them), else PENDING_QC.
// Email / mobile change have no document rule, so they only record the list.
func dataEntryResultStatus(requestType string, missing []string) string {
	if _, tracked := domain.NFSDocRules[requestType]; tracked && len(missing) > 0 {
		return "PENDING_DOCUMENTS"
	}
	return "PENDING_QC"
}

// applyDataEntryMissingDocs echoes the operator's missing documents and remarks
// in the data-entry response and returns r. With missing documents the request is
// sent back (PENDING_DOCUMENTS) and the customer is notified.
func applyDataEntryMissingDocs(r *resp.DataEntryResponse, missing []string, remarks *string) *resp.DataEntryResponse {
	if len(missing) > 0 {
		r.Data.MissingDocuments = missing
		if r.Data.Status != "PENDING_DOCUMENTS" {
			r.Data.Message += " Documents still missing: " + strings.Join(missing, ", ") + "."
		} else {
			r.Data.Message = "Documents uploaded. Request sent back for missing documents: " + strings.Join(missing, ", ") +
				". The customer will be notified; record the documents at the post office (documents-received) and upload their scans in data entry."
		}
	}
	if remarks != nil {
		r.Data.Remarks = *remarks
	}
	return r
}
