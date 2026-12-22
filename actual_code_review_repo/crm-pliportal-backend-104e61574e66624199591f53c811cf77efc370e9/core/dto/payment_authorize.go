package dto

import (
	"encoding/json"
	"strings"
)

// ParseStoredAuthorize reads payment_transaction.authorize_response. A NULL or
// unreadable value (a row written before this format, or by the mock) yields
// an empty StoredAuthorize and ok=false — callers treat that as "nothing
// recorded yet", which is the safe direction for a retry.
func ParseStoredAuthorize(raw json.RawMessage) (StoredAuthorize, bool) {
	var s StoredAuthorize
	if len(raw) == 0 {
		return s, false
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return StoredAuthorize{}, false
	}
	return s, len(s.Items) > 0 || s.Attempts > 0
}

// BuildAuthorizeSummary turns the stored authorize_response into the block
// returned on the status-check API. authorizeSuccess is the row's
// authorize_success flag — the outcome, and the only thing that says the whole
// collection is recorded. Returns nil when nothing has been attempted, so the
// field is absent rather than an empty object.
func BuildAuthorizeSummary(raw json.RawMessage, authorizeSuccess bool) *AuthorizeSummary {
	stored, ok := ParseStoredAuthorize(raw)
	if !ok && !authorizeSuccess {
		return nil
	}
	out := &AuthorizeSummary{Success: authorizeSuccess, Attempts: stored.Attempts + stored.TransportFailures}
	if !authorizeSuccess {
		out.Reason = authorizeFailureReason(stored.LastError)
	}
	for _, it := range stored.Items {
		s := AuthorizeItemSummary{
			Index:        it.Index,
			PolicyNumber: it.PolicyNumber,
			Success:      it.Success,
			Error:        it.Error,
		}
		fillReceipt(&s, it.Data)
		out.Items = append(out.Items, s)
	}
	return out
}

// fillReceipt reads the receipt fields from an item's data, at its root or one
// level down under "data" — beimscollections wraps a single-item response.
func fillReceipt(s *AuthorizeItemSummary, data json.RawMessage) {
	if len(data) == 0 {
		return
	}
	type fields struct {
		ReceiptNumber   string          `json:"receipt_number"`
		ReceiptID       json.RawMessage `json:"receipt_id"`
		TransactionRef  string          `json:"transaction_ref"`
		TransactionDate string          `json:"transaction_date"`
		Status          string          `json:"status"`
		Data            *struct {
			ReceiptNumber   string          `json:"receipt_number"`
			ReceiptID       json.RawMessage `json:"receipt_id"`
			TransactionRef  string          `json:"transaction_ref"`
			TransactionDate string          `json:"transaction_date"`
			Status          string          `json:"status"`
		} `json:"data"`
	}
	var f fields
	if json.Unmarshal(data, &f) != nil {
		return
	}
	s.ReceiptNumber, s.TransactionRef, s.TransactionDate, s.Status =
		f.ReceiptNumber, f.TransactionRef, f.TransactionDate, f.Status
	rid := f.ReceiptID
	if f.Data != nil {
		if s.ReceiptNumber == "" {
			s.ReceiptNumber = f.Data.ReceiptNumber
		}
		if s.TransactionRef == "" {
			s.TransactionRef = f.Data.TransactionRef
		}
		if s.TransactionDate == "" {
			s.TransactionDate = f.Data.TransactionDate
		}
		if s.Status == "" {
			s.Status = f.Data.Status
		}
		if len(rid) == 0 {
			rid = f.Data.ReceiptID
		}
	}
	if len(rid) > 0 {
		var v any
		if json.Unmarshal(rid, &v) == nil {
			s.ReceiptID = v
		}
	}
}

// authorizeFailureReason turns the stored last_error into a short reason that is
// safe to show a client: it names the kind of failure, never a URL or host.
func authorizeFailureReason(lastError string) string {
	e := strings.ToLower(lastError)
	switch {
	case e == "":
		return ""
	case strings.Contains(e, "client.timeout") || strings.Contains(e, "deadline exceeded") || strings.Contains(e, "timeout"):
		return "timed out calling beimscollections"
	case strings.Contains(e, "connection refused") || strings.Contains(e, "no such host") || strings.Contains(e, "unreachable") || strings.Contains(e, "connection reset") || strings.Contains(e, "eof"):
		return "beimscollections unreachable from this service"
	case strings.Contains(e, "status="):
		return "beimscollections refused the request (see items or authorize_response)"
	default:
		return "authorize failed (see authorize_response.last_error)"
	}
}
