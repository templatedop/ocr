# TODO (parked): sync mobile from the policy issue signal

Status: parked on 2026-11-18, to implement later.

## Requirement
Policy issue will send the customer's mobile in the existing `policy_mapping_signal`
(singleton workflow `policy-mapping-workflow`). The mobile is either the same as the
customer's current mobile or an updated one.

## Plan
1. `workflows/policy_mapping_workflow.go`
   - Add `MobileNumber *string `json:"mobile_number,omitempty"`` to `PolicyMappingWorkflowInput`.
   - Pass it into `activities.ProcessPolicyMappingInput` in BOTH places it is built
     (initial-signals loop after continue-as-new, and the signal handler).
   - Agree the JSON field name with the policy issue team.
2. `activities/policy_mapping_activities.go`
   - Add the field to `ProcessPolicyMappingInput`.
   - Inject `*postgres.CustomerRepository` and `*postgres.MobileChangeRepository`
     into `PolicyMappingActivities` (update `NewPolicyMappingActivities` and the call in
     `bootstrap/bootstrapper.go`; both repos already exist there).
3. New step in `ProcessPolicyMapping`, after `UpsertPolicyCustomerMapping`:
   - No mobile sent -> skip.
   - Normalise to the last 10 digits (handles +91 / 91). Not 10 digits -> log, skip.
   - Current mobile via `custRepo.GetPrimaryMobileEmail`, normalised the same way.
   - Same -> no-op (no version row, no contact update, no SMS).
   - Different / no mobile yet -> `mcRepo.GetNextMobileVersionNumber` +
     `mcRepo.CreateMobileVersionHistory` (request_id NULL), then
     `custRepo.UpdateCustomerContact(ctx, &domain.MobileChangeDetail{...}, customerID, "MOBILE")`.
   - Log errors, do not return them (same as address / bank / employment steps).

## Why inside the activity
`policy-mapping-workflow` is long-running; a new activity call in the signal handler
would break replay unless wrapped in `workflow.GetVersion`. A new field on the existing
activity input is replay-safe. Retries are idempotent (second run sees "same").

## Gotchas
- Actor must be numeric: `mobile_version_history.created_by` is bigint NOT NULL and
  `UpdateCustomerContact` casts created_by / updated_by to bigint ("Policy Issue" fails).
- Unique constraint if the number belongs to another active customer -> log and skip.
- A pending NFS MOBILE_CHANGE for the same customer: whichever completes last wins.

## Open decisions
- Audit trail: create a system MOBILE_CHANGE service request (COMPLETED) and use its
  request_id on the version row?
- Policy Management: do not send `customer-nfr-completed` back; confirm with PM whether
  the customer's older policies get the new mobile.
- Alert SMS to the old number?

No Postman change needed (signal goes straight to Temporal; no handler payload change).
