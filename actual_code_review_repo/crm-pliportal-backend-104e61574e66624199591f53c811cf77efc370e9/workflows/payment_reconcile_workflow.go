package workflows

import (
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"customer-service/activities"
)

// PaymentReconcileWorkflowInput carries the sweep settings from configuration
// (pmtgw.reconcile.*).
type PaymentReconcileWorkflowInput struct {
	Plan activities.PaymentReconcileInput `json:"plan"`
	// AutoRefund false = dry run: log what would be armed, write nothing.
	AutoRefund bool `json:"auto_refund"`
	// PaceSeconds is the wait between two live status checks.
	PaceSeconds int `json:"pace_seconds"`
}

// PaymentReconcileWorkflowResult counts what one run did.
type PaymentReconcileWorkflowResult struct {
	Checked    int `json:"checked"`
	Authorized int `json:"authorized"`
	Armed      int `json:"armed"`
	WouldArm   int `json:"would_arm"`
	Failed     int `json:"failed"`
}

var reconcileFindOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 60 * time.Second,
	RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3, InitialInterval: 2 * time.Second},
}

// One attempt per live check: PMTGW must not be hammered, and the next run
// retries a payment whose check failed.
var reconcileCheckOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 60 * time.Second,
	RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
}

// PaymentReconcileWorkflow is the sweep (docs 10a-sweep), started as a Temporal
// CRON workflow (off unless pmtgw.reconcile.enabled). It moves forward payments
// nothing else would:
//
//   - a PENDING payment is checked live (paced, capped, spaced by a minimum gap);
//     SUCCESS starts the authorize workflow, FAILED is stored by the check, and one
//     not SUCCESS or FAILED after ArmAfter is marked not rendered with a FULL
//     refund, whether or not the check answered (the gateway refunds only if it
//     received the money; the indent is never booked afterwards);
//   - a SUCCESS payment that is not booked is handed to the authorize workflow,
//     which does its own lookup, retry limit, 409 and 422 handling.
//
// One bad payment never stops the run.
func PaymentReconcileWorkflow(ctx workflow.Context, input PaymentReconcileWorkflowInput) (*PaymentReconcileWorkflowResult, error) {
	logger := workflow.GetLogger(ctx)
	out := &PaymentReconcileWorkflowResult{}

	var cands activities.PaymentReconcileCandidates
	findCtx := workflow.WithActivityOptions(ctx, reconcileFindOptions)
	if err := workflow.ExecuteActivity(findCtx, "FindPaymentReconcileCandidatesActivity", input.Plan).Get(findCtx, &cands); err != nil {
		return nil, fmt.Errorf("FindPaymentReconcileCandidatesActivity: %w", err)
	}

	checkCtx := workflow.WithActivityOptions(ctx, reconcileCheckOptions)
	armCtx := workflow.WithActivityOptions(ctx, reconcileFindOptions)
	pace := time.Duration(input.PaceSeconds) * time.Second

	// arm marks a payment that never reached SUCCESS as not rendered with a FULL
	// refund. It is decided on age alone: the gateway refunds only if it actually
	// received the money, and past the booking window nothing can be booked, so an
	// unanswered status check is no reason to wait.
	arm := func(p activities.PendingReconcileItem) {
		if !input.AutoRefund {
			out.WouldArm++
			logger.Warn("PaymentReconcileWorkflow: DRY RUN would arm refund", "transactionID", p.TransactionID, "indentID", p.IndentID)
			return
		}
		var armed bool
		if aErr := workflow.ExecuteActivity(armCtx, "ArmUnpaidRefundActivity", activities.ArmUnpaidRefundInput{
			TransactionID: p.TransactionID, IndentID: p.IndentID,
		}).Get(armCtx, &armed); aErr != nil {
			out.Failed++
			logger.Error("PaymentReconcileWorkflow: arming refund failed", "transactionID", p.TransactionID, "error", aErr)
		} else if armed {
			out.Armed++
		}
	}

	for _, p := range cands.Pending {
		// settled: the live check found SUCCESS (the authorize workflow now owns the
		// payment) or FAILED (stored by the check, already refund-eligible).
		settled := false
		if p.Check {
			var res struct {
				Status struct {
					FinalStatus string `json:"final_status"`
				} `json:"status"`
			}
			err := workflow.ExecuteActivity(checkCtx, "CheckTransactionStatusActivity", activities.CheckTransactionStatusInput{
				TransactionID: p.TransactionID, IndentID: p.IndentID,
			}).Get(checkCtx, &res)
			if err != nil {
				// No answer: the state is unknown. A payment still inside its arming
				// age waits for the next run; one past it is armed below.
				out.Failed++
				logger.Error("PaymentReconcileWorkflow: status check failed", "transactionID", p.TransactionID, "error", err)
			} else {
				out.Checked++
				switch res.Status.FinalStatus {
				case "SUCCESS":
					settled = true
					if startAuthorizeChild(ctx, p.TransactionID, p.IndentID) {
						out.Authorized++
					}
				case "FAILED":
					settled = true
				}
			}
			if pace > 0 {
				_ = workflow.Sleep(ctx, pace)
			}
		}
		if p.ArmDue && !settled {
			arm(p)
		}
	}

	for _, u := range cands.Unbooked {
		if startAuthorizeChild(ctx, u.TransactionID, u.IndentID) {
			out.Authorized++
		}
	}

	logger.Info("PaymentReconcileWorkflow completed",
		"checked", out.Checked, "authorized", out.Authorized, "armed", out.Armed, "wouldArm", out.WouldArm, "failed", out.Failed)
	return out, nil
}

// startAuthorizeChild starts PaymentAuthorizeWorkflow under the SAME workflow id
// the callback and status-check paths use, and does not wait for it: an execution
// that is already running is re-attached by Temporal (the start fails, which is
// ignored), and ClaimAuthorize inside the activity prevents a double booking.
func startAuthorizeChild(ctx workflow.Context, transactionID, indentID string) bool {
	cctx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
		WorkflowID:        fmt.Sprintf("pmtgw-authorize-%s-%s", transactionID, indentID),
		ParentClosePolicy: enumspb.PARENT_CLOSE_POLICY_ABANDON,
	})
	f := workflow.ExecuteChildWorkflow(cctx, PaymentAuthorizeWorkflow, PaymentAuthorizeWorkflowInput{
		TransactionID: transactionID, IndentID: indentID,
	})
	var exec workflow.Execution
	if err := f.GetChildWorkflowExecution().Get(ctx, &exec); err != nil {
		workflow.GetLogger(ctx).Info("PaymentReconcileWorkflow: authorize not started (already running or refused)",
			"transactionID", transactionID, "error", err)
		return false
	}
	return true
}
