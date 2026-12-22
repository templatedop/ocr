package activities

import (
	"context"
	"fmt"
	"time"

	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
)

// Reconciliation sweep activities (docs/PMTGW_Backend_Implementation.md
// 10a-sweep). The workflow in workflows/payment_reconcile_workflow.go drives them.

// PaymentReconcileInput carries the sweep's thresholds, in seconds.
type PaymentReconcileInput struct {
	// PendingMinAgeSeconds: a PENDING payment is looked at only after this age.
	PendingMinAgeSeconds int `json:"pending_min_age_seconds"`
	// ArmAfterSeconds: a PENDING payment older than this that is still not
	// SUCCESS after a clean status answer is marked not rendered, refund armed.
	ArmAfterSeconds int `json:"arm_after_seconds"`
	// MinCheckGapSeconds: minimum time between two status checks of one payment.
	MinCheckGapSeconds int `json:"min_check_gap_seconds"`
	// MaxChecks: routine status checks per payment before ArmAfterSeconds.
	MaxChecks int `json:"max_checks"`
	// SuccessMinAgeSeconds: an unbooked SUCCESS payment is re-driven after this age.
	SuccessMinAgeSeconds int `json:"success_min_age_seconds"`
	BatchLimit           int `json:"batch_limit"`
}

// PendingReconcileItem is a PENDING payment with the sweep's decision for it.
type PendingReconcileItem struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
	// Check: run a live status check now.
	Check bool `json:"check"`
	// ArmDue: old enough to arm the refund if the check is not SUCCESS.
	ArmDue bool  `json:"arm_due"`
	Checks int64 `json:"checks"`
}

// ReconcileKey identifies a payment.
type ReconcileKey struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
}

// PaymentReconcileCandidates is the sweep's work list.
type PaymentReconcileCandidates struct {
	Pending  []PendingReconcileItem `json:"pending"`
	Unbooked []ReconcileKey         `json:"unbooked"`
}

// planPending decides, from a PENDING payment's age and status-check history,
// whether to run a live check now and whether it is old enough to arm.
//
// A check needs the minimum gap since the last one, and is routine only while
// the payment has fewer than MaxChecks checks. A payment past ArmAfter still gets
// one check per gap regardless of the cap, so a SUCCESS or FAILED answer is stored
// as such; arming does not wait for it (the gateway refunds only if it received
// the money, and past the booking window nothing can be booked).
func planPending(ageSeconds, checks, sinceLastSeconds int64, in PaymentReconcileInput) (check, armDue bool) {
	armDue = ageSeconds >= int64(in.ArmAfterSeconds)
	gapOK := sinceLastSeconds < 0 || sinceLastSeconds >= int64(in.MinCheckGapSeconds)
	check = gapOK && (checks < int64(in.MaxChecks) || armDue)
	return check, armDue
}

// FindPaymentReconcileCandidatesActivity lists what the sweep should look at:
// stale PENDING payments (with the check/arm decision) and unbooked SUCCESS ones.
func (a *PaymentActivities) FindPaymentReconcileCandidatesActivity(ctx context.Context, in PaymentReconcileInput) (*PaymentReconcileCandidates, error) {
	limit := in.BatchLimit
	if limit <= 0 {
		limit = 50
	}

	pending, err := a.txnRepo.FindStalePending(ctx, time.Duration(in.PendingMinAgeSeconds)*time.Second, limit)
	if err != nil {
		return nil, err
	}
	unbooked, err := a.txnRepo.FindUnbookedSuccess(ctx, time.Duration(in.SuccessMinAgeSeconds)*time.Second, limit)
	if err != nil {
		return nil, err
	}

	out := &PaymentReconcileCandidates{}
	for _, p := range pending {
		check, armDue := planPending(p.AgeSeconds, p.Checks, p.SinceLastCheckSeconds, in)
		out.Pending = append(out.Pending, PendingReconcileItem{
			TransactionID: p.TransactionID, IndentID: p.IndentID, Check: check, ArmDue: armDue, Checks: p.Checks,
		})
	}
	for _, u := range unbooked {
		out.Unbooked = append(out.Unbooked, ReconcileKey{TransactionID: u.TransactionID, IndentID: u.IndentID})
	}
	log.Info(ctx, "FindPaymentReconcileCandidatesActivity: %d pending, %d unbooked success", len(out.Pending), len(out.Unbooked))
	return out, nil
}

// ArmUnpaidRefundInput identifies the payment to end.
type ArmUnpaidRefundInput struct {
	TransactionID string `json:"transaction_id"`
	IndentID      string `json:"indent_id"`
}

// ArmUnpaidRefundActivity marks a payment that never reached SUCCESS as not
// rendered with a FULL refund. Returns false when it had settled meanwhile.
//
// With beimscollections.status.enabled it first asks beimscollections what it
// holds for <transaction_id>-<indent_id> and arms only when that is nothing
// (found=false). A lookup that fails arms nothing and is returned as an error, so
// the next sweep tries again: "could not tell" must never become a refund. A
// booking found for a payment the row still calls PENDING is left alone and
// logged for reconciliation, never refunded.
func (a *PaymentActivities) ArmUnpaidRefundActivity(ctx context.Context, in ArmUnpaidRefundInput) (bool, error) {
	if a.statusLookupEnabled() {
		ref, rErr := netBankingRef(in.TransactionID, in.IndentID)
		if rErr != nil {
			return false, fmt.Errorf("arm unpaid refund for %s/%s: %w", in.TransactionID, in.IndentID, rErr)
		}
		cs, lErr := a.collect.GetCollectionStatus(ctx, ref)
		if lErr != nil {
			return false, fmt.Errorf("arm unpaid refund for %s/%s: collections lookup failed, refund not armed: %w", in.TransactionID, in.IndentID, lErr)
		}
		if cs.Found {
			log.Error(ctx, "ArmUnpaidRefundActivity: %s/%s is PENDING here but beimscollections holds a booking for %s (collected=%.2f) — refund NOT armed, needs manual reconciliation", in.TransactionID, in.IndentID, ref, cs.TotalCollected)
			return false, nil
		}
	}
	armed, err := a.txnRepo.ArmRefundUnpaid(ctx, in.TransactionID, in.IndentID,
		"Payment not completed at PMTGW; refund armed by the reconciliation sweep (the gateway refunds only if the money was received)")
	if err != nil {
		return false, fmt.Errorf("arm unpaid refund for %s/%s: %w", in.TransactionID, in.IndentID, err)
	}
	log.Info(ctx, "ArmUnpaidRefundActivity: %s/%s armed=%t", in.TransactionID, in.IndentID, armed)
	return armed, nil
}
