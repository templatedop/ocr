// Package bootstrap — SBI e-Mandate / e-NACH wiring (migration 038).
//
// Split out of bootstrapper.go to keep that file from growing further; it is
// already at the CLAUDE.md 500-line limit.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"time"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"customer-service/workflows"
)

// startEnachReconciliationWorkflow schedules the e-NACH reconciliation sweep as
// a Temporal CRON workflow (migration 038).
//
// This sweep is not an optimisation — it is the mechanism that satisfies SRGD
// Part-II §II's requirement to run Double Verification "irrespective of the
// reception/non reception of the responses". It is the only path that recovers
// the customer who closed the browser mid-flow and the response POST that was
// lost in transit. Both cases end with a customer who may have been debited
// Re. 1 and a mandate whose state we would otherwise never establish.
//
// Errors are logged, not returned: a scheduling failure must not stop the
// service from starting, but it is a real operational problem and must be
// visible as one. A singleton workflow ID plus tolerance of
// WorkflowExecutionAlreadyStarted means repeated restarts do not stack
// schedules — same pattern as startPolicyMappingWorkflow above.
func startEnachReconciliationWorkflow(ctx context.Context, tc client.Client, cfg *config.Config, taskQueue string) {
	if !cfg.GetBool("enach.dv.reconcileenabled") {
		log.Error(ctx, "e-NACH reconciliation sweep is DISABLED (enach.dv.reconcileenabled=false) — mandates with no bank response will NOT be verified")
		return
	}

	interval := cfg.GetDuration("enach.dv.reconcileinterval")
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	tat := cfg.GetDuration("enach.dv.tat")
	if tat <= 0 {
		tat = 10 * time.Minute
	}
	maxAttempts := cfg.GetInt("enach.dv.maxattempts")
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	batchLimit := cfg.GetInt("enach.dv.batchlimit")
	if batchLimit <= 0 {
		batchLimit = 100
	}
	retryDelay := cfg.GetDuration("enach.dv.retrydelay")
	if retryDelay <= 0 {
		retryDelay = time.Minute
	}

	options := client.StartWorkflowOptions{
		ID:        "enach-reconciliation-workflow",
		TaskQueue: taskQueue,
		// Cron granularity is one minute, so sub-minute intervals are rounded up.
		CronSchedule: cronEveryNMinutes(interval),
	}

	_, err := tc.ExecuteWorkflow(ctx, options, workflows.EnachReconciliationWorkflow, workflows.EnachReconciliationWorkflowInput{
		TATSeconds:        int(tat.Seconds()),
		MaxAttempts:       maxAttempts,
		BatchLimit:        batchLimit,
		RetryDelaySeconds: int(retryDelay.Seconds()),
	})
	if err == nil {
		log.Info(ctx, "e-NACH reconciliation sweep scheduled every %s (TAT %s, batch %d)", interval, tat, batchLimit)
		return
	}

	var alreadyStartedErr *serviceerror.WorkflowExecutionAlreadyStarted
	if errors.As(err, &alreadyStartedErr) {
		// Already scheduled by a previous start; nothing to do.
		return
	}

	log.Error(ctx, "failed to schedule the e-NACH reconciliation sweep — mandates with no bank response will go unverified until this is fixed: %v", err)
}

// cronEveryNMinutes renders a duration as a cron expression.
//
// Cron's finest granularity is one minute, so anything under a minute becomes
// every minute, and 60 minutes or more becomes an hourly step to keep the
// expression valid.
func cronEveryNMinutes(d time.Duration) string {
	minutes := int(d.Minutes())
	switch {
	case minutes < 1:
		return "* * * * *"
	case minutes < 60:
		return fmt.Sprintf("*/%d * * * *", minutes)
	default:
		hours := minutes / 60
		if hours > 23 {
			hours = 23
		}
		return fmt.Sprintf("0 */%d * * *", hours)
	}
}
