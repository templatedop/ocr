// Package dto — mapping from a payment_transaction row onto the Section 7
// refund-streaming payload.
package dto

import (
	"time"

	"customer-service/core/domain"
)

// streamTime formats a nullable timestamp for the stream. Empty rather than a
// zero-time string when absent — "0001-01-01T00:00:00Z" reaching the PG reads
// as a real date and is worse than an omitted field.
func streamTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// NewRefundStreamRecord maps a payment_transaction row onto the Section 7
// streamed payload. The single place this mapping lives — the PG's column
// names differ from ours throughout (appid / service_tran_id / trans_amount /
// channel_type / pay_mode / trans_status), and scattering that translation
// across producers is how the two drift apart.
//
// TransAmount is the amount actually PROCESSED where known, falling back to
// the indent amount: a refund must be computed against what the customer was
// charged, never against what we asked for.
func NewRefundStreamRecord(t *domain.PaymentTransaction) RefundStreamRecord {
	rec := RefundStreamRecord{
		AppID:         t.ApplicationID,
		ServiceTranID: t.TransactionID,
		FacilityID:    t.FacilityID,
		TransAmount:   t.IndentAmount,
		Platform:      t.Platform,
		ProductID:     t.ProductID,
		Gateway:       t.Gateway,
		ChannelType:   t.PaymentChannel,
		PayMode:       t.PaymentMode,
		IndentID:      deref(t.IndentID),

		TransStatus:     deref(t.FinalStatus),
		TransStatusDesc: deref(t.StatusDescription),

		TransDate:              streamTime(t.IndentCreatedAt),
		TransactionProcessedAt: streamTime(t.TransactionProcessedAt),

		ServiceRenderedState:  deref(t.ServiceRenderedState),
		ServiceRenderedAmount: t.ServiceRenderedAmount,

		RRN:               deref(t.RRN),
		ReferenceNumber:   deref(t.ReferenceNumber),
		StatusDescription: deref(t.StatusDescription),

		CallbackAckStatus: deref(t.CallbackAckStatus),
		CallbackAckTime:   streamTime(t.CallbackAckTime),

		MobileNumber: deref(t.MobileNumber),
		EmailID:      deref(t.EmailID),

		EligibleRefundAmount:      t.EligibleRefundAmount,
		PreviouslyRefundedAmount:  t.PreviouslyRefundedAmount,
		RemainingRefundableAmount: t.RemainingRefundableAmount,

		IsRefundEligible:  t.IsRefundEligible,
		RefundType:        deref(t.RefundType),
		RefundAmount:      t.RefundAmount,
		RefundRemarks:     deref(t.RefundRemarks),
		IsRefundProcessed: t.IsRefundProcessed,
		RefundProcessedAt: streamTime(t.RefundProcessedAt),

		IsSubsequentRefundEligible:  t.IsSubsequentRefundEligible,
		SubsequentRefundType:        deref(t.SubsequentRefundType),
		SubsequentRefundAmount:      t.SubsequentRefundAmount,
		SubsequentRefundRemarks:     deref(t.SubsequentRefundRemarks),
		IsSubsequentRefundProcessed: t.IsSubsequentRefundProcessed,
		SubsequentRefundProcessedAt: streamTime(t.SubsequentRefundProcessedAt),
	}

	if t.TransactionProcessedAmount != nil {
		rec.TransAmount = *t.TransactionProcessedAmount
	}
	if t.ServiceRenderedStatus != nil {
		rec.ServiceRenderedStatus = *t.ServiceRenderedStatus
	}
	// trans_date is NOT NULL on the PG side; created_at is the only timestamp
	// guaranteed to exist on our row, so fall back to it rather than streaming
	// an empty mandatory field.
	if rec.TransDate == "" {
		rec.TransDate = t.CreatedAt.UTC().Format(time.RFC3339)
	}

	return rec
}
