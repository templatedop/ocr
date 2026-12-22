package bootstrap

import (
	"context"
	"errors"
	"time"

	config "gitlab.cept.gov.in/it-2.0-common/api-config"
	log "gitlab.cept.gov.in/it-2.0-common/n-api-log"
	enums "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"customer-service/activities"
	"customer-service/workflows"
)

func reconcileWorkflowID(taskQueue string) string {
	return "pmtgw-reconcile-workflow-" + taskQueue
}

func reconcileScheduleID(taskQueue string) string {
	return "pmtgw-reconcile-schedule-" + taskQueue
}

func startPaymentReconcileWorkflow(ctx context.Context, tc client.Client, cfg *config.Config, taskQueue string) {
	if !cfg.GetBool("pmtgw.reconcile.enabled") {
		log.Info(ctx, "PMTGW reconciliation sweep is off (pmtgw.reconcile.enabled=false)")
		return
	}

	dur := func(key string, def time.Duration) time.Duration {
		if d := cfg.GetDuration(key); d > 0 {
			return d
		}
		return def
	}
	num := func(key string, def int) int {
		if n := cfg.GetInt(key); n > 0 {
			return n
		}
		return def
	}

	interval := dur("pmtgw.reconcile.interval", 5*time.Minute)
	autoRefund := cfg.GetBool("pmtgw.reconcile.autorefund")

	input := workflows.PaymentReconcileWorkflowInput{
		Plan: activities.PaymentReconcileInput{
			PendingMinAgeSeconds: int(dur("pmtgw.reconcile.pendingminage", 5*time.Minute).Seconds()),
			ArmAfterSeconds:      int(dur("pmtgw.reconcile.pendingarmafter", 10*time.Minute).Seconds()),
			MinCheckGapSeconds:   int(dur("pmtgw.reconcile.mincheckgap", 5*time.Minute).Seconds()),
			MaxChecks:            num("pmtgw.reconcile.maxchecks", 6),
			SuccessMinAgeSeconds: int(dur("pmtgw.reconcile.successminage", 5*time.Minute).Seconds()),
			BatchLimit:           num("pmtgw.reconcile.batchlimit", 50),
		},
		AutoRefund:  autoRefund,
		PaceSeconds: int(dur("pmtgw.reconcile.checkpace", 2*time.Second).Seconds()),
	}

	scheduleClient := tc.ScheduleClient()
	scheduleID := reconcileScheduleID(taskQueue)

	workflowAction := &client.ScheduleWorkflowAction{
		ID:        reconcileWorkflowID(taskQueue),
		Workflow:  workflows.PaymentReconcileWorkflow,
		Args:      []any{input},
		TaskQueue: taskQueue,
	}

	scheduleSpec := client.ScheduleSpec{
		Intervals: []client.ScheduleIntervalSpec{
			{Every: interval},
		},
	}

	// 1. Try to create the Schedule
		_, err := scheduleClient.Create(ctx, client.ScheduleOptions{
		ID:      scheduleID,
		Spec:    scheduleSpec,
		Action:  workflowAction,
		Overlap: enums.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE,
	})

	// 2. If it already exists, update action, spec, and policy
	if errors.Is(err, temporal.ErrScheduleAlreadyRunning) {
		scheduleHandle := scheduleClient.GetHandle(ctx, scheduleID)
		err = scheduleHandle.Update(ctx, client.ScheduleUpdateOptions{
			DoUpdate: func(updateInput client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
				updateInput.Description.Schedule.Action = workflowAction
				updateInput.Description.Schedule.Spec = &scheduleSpec
				updateInput.Description.Schedule.Policy = &client.SchedulePolicies{
					Overlap: enums.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE,
				}

				return &client.ScheduleUpdate{
					Schedule: &updateInput.Description.Schedule,
				}, nil
			},
		})
		if err != nil {
			log.Error(ctx, "failed to update PMTGW reconciliation schedule: %v", err)
			return
		}
		log.Info(ctx, "PMTGW reconciliation schedule updated for subsequent runs without interrupting running executions")
		return
	}

	if err != nil {
		log.Error(ctx, "failed to create the PMTGW reconciliation schedule: %v", err)
		return
	}

	log.Info(ctx, "PMTGW reconciliation schedule created every %s", interval)
}
