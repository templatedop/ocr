# Policy Assignment / Re-assignment — two-factor (mobile + email OTP)

Living document for the policy assignment NFS journey in
`crm-pliportal-backend` (migration 045). Frontend half:
`plicustomerportal-frontend/docs/NFS_ASSIGNMENT_2FA.md`.

This journey is a deliberate mirror of the billing method / frequency change
(`docs/BILLING_CHANGE_2FA.md`): same two-factor sequence, same workflow
updates / query, same HTTP shape. Read that document for the rationale behind
the shared decisions; only what differs is recorded here.

## Decision

The customer-portal Assignment / Re-Assignment form used to post its payload
**directly to Policy Management** (`POST /beimspolicymgmt/api/v1/assignments`,
which in dev auto-approves the request). It is now **fronted by this
service**: the request is created here (ticket `NFS-PAS-…`, audit trail),
gated by a **sequential** two-factor step — OTP to the registered mobile, then
OTP to the registered email — and only after both factors pass is the *same*
payload forwarded to Policy Management by a Temporal activity.

Decisions specific to this journey:

- **One request type for both variants.** `POLICY_ASSIGNMENT` covers
  `assignment_type: ABSOLUTE` (PM `service_type: ASSIGNMENT`) and
  `REASSIGNMENT` (PM `service_type: REASSIGNMENT`). The variant lives in
  `metadata.assignment_type` and in the forwarded `request_meta.service_type`.
  Consequence: the one-active-request-per-type rule (VR-NFS-015) also blocks a
  re-assignment while an assignment is pending — intended, they act on the
  same policy.
- **The request body is the Policy Management contract plus an envelope.**
  Rather than flattening the nested PM payload into a new DTO (and re-mapping
  it in the activity), `InitiateAssignmentRequest` embeds `request_meta`,
  `policy_details`, `service_data`, `documents`, `assignee_*`,
  `assignment_type`, `assignor_id`, `assignee_id` as-is and adds the top-level
  `customer_id` / `channel` this service needs. `policyMgmtPayload` strips the
  envelope and **re-stamps `request_meta`** (`service_type` from
  `assignment_type`, `request_channel`, `created_by = customer_id`, `timestamp`
  when empty, default `remarks`) so a caller cannot submit on behalf of another
  customer. `office_id` / `indexing_office_id` sent as `0` (portal default when
  no office was chosen) are dropped — the dev PM accepts the request without
  them (verified 2026-09-24, see the sample below).
- **Policy Management's ticket id is recorded on the request.** PM answers
  `data.ticket_id = "assignment-<policy>"`, `request_id`, `workflow_id`,
  `status`. `ApplyAssignment` writes them back into `metadata`
  (`ServiceRequestRepository.UpdateMetadata`, new) so `confirm` / `status`
  return `policy_mgmt_reference = ticket_id`. The portal uploads the checklist
  documents against that id **after** the OTPs — exactly the id the direct
  call used — so abandoned OTP flows leave no orphan uploads.
- **Hand-written validators.** The nested DTO is outside what the flat
  `govalid` generator descends into, so
  `handler/request_assignment_validators.go` is written by hand in the
  generated shape (same `ValidationError` reasons / paths). Do not run
  `govalid .` expecting it to regenerate this file.
- **Shared workflow internals, not a shared workflow.** `runBillingOTPStep`
  was split into the journey-neutral `runInternalOTPStep` (same OTP
  generation, delivery, 3-attempt / 15-min / resend loop) which both workflows
  call. `AssignmentWorkflow` is its own Temporal workflow type
  (`nfs-assignment-{request_id}`) so histories, retries and failure types stay
  per journey. `BillingChangeWorkflow`'s event history is unchanged by the
  split (no new activities / timers), so running billing workflows are safe.
- Everything else — request stays `CREATED` across both factors, no QC /
  approver, policy ownership fail-closed, both contacts required, hidden from
  the customer / policy request lists, DLT-gated SMS wording — is as in
  `BILLING_CHANGE_2FA.md`.

## Sequence

```
Portal                      CRM backend (this service)                 Temporal                       Policy Mgmt
  |  POST /nfs/assignment/initiate                                         |                              |
  |  {customer_id, channel, request_meta, policy_details, service_data,    |                              |
  |   documents, assignee_name/type, assignment_type, assignor/assignee_id}|                              |
  |------------------------------->|  validate, ownership, dup check,      |                              |
  |                                |  ticket NFS-PAS, INSERT sr+audit      |                              |
  |                                |  ExecuteWorkflow(AssignmentWorkflow)  |                              |
  |                                |-------------------------------------->| StoreWorkflowState           |
  |                                |                                       | Send2FAOTP(MOBILE)  --SMS--> customer
  |  201 {request_id, ticket, step: WAITING_MOBILE_OTP, otp_sent_to}       |                              |
  |<-------------------------------|                                       |                              |
  |  POST /nfs/assignment/{id}/confirm {otp}                               |                              |
  |------------------------------->|  UpdateWorkflow(submit_otp)           |                              |
  |                                |-------------------------------------->| verify (in-workflow compare) |
  |                                |                                       | Send2FAOTP(EMAIL) --mail--> customer
  |  200 {step: WAITING_EMAIL_OTP, otp_sent_to: masked email}              |                              |
  |<-------------------------------|                                       |                              |
  |  POST /nfs/assignment/{id}/confirm {otp}                               |                              |
  |------------------------------->|  UpdateWorkflow(submit_otp)           |                              |
  |                                |-------------------------------------->| verify                       |
  |                                |  wait ≤20 s for workflow to close     | ApplyAssignment -----------> POST /api/v1/assignments
  |                                |                                       |   sr → COMPLETED (+audit)   <-- 200 {ticket_id, request_id, status}
  |                                |                                       |   metadata += pm ticket_id   |
  |  200 {step: COMPLETED, policy_mgmt_reference: "assignment-<policy>"}   |                              |
  |    | APPLYING (poll /status)  or 502 (PM rejected → sr FAILED)         |                              |
  |<-------------------------------|                                       |                              |
  |  upload documents with sr_id = policy_mgmt_reference (portal)          |                              |
  |  POST /nfs/otp/{id}/resend-otp  (generic, either factor)               |                              |
  |------------------------------->|  UpdateWorkflow(resend_otp)  --------->| rotate OTP, Send2FAOTP       |
```

Workflow id: `nfs-assignment-{request_id}` (`workflows.AssignmentWorkflowID`).
Query `get_2fa_step` → `WAITING_MOBILE_OTP | WAITING_EMAIL_OTP | APPLYING | COMPLETED | FAILED`.

## Request / response contract

### `POST /v1/nfs/assignment/initiate`

```json
{
  "customer_id": 1011,                      // envelope — stripped before PM
  "channel": "CP",                          // envelope — optional, default CP
  "request_meta": {
    "service_type": "ASSIGNMENT",           // overwritten from assignment_type
    "request_channel": "CP",                // overwritten from channel
    "created_by": 1011,                     // overwritten from customer_id
    "office_id": 29660407,                  // optional; 0 is dropped
    "office_name": "Delhi HO",              // optional
    "indexing_office_id": 29660407,         // optional; 0 is dropped
    "timestamp": "2026-09-24T10:00:00Z",    // optional; now() when empty
    "remarks": "CP Customer Portal Assignment submission"
  },
  "policy_details": {
    "policy_number": "120000480",           // required; must be mapped to customer_id
    "customer_id": "CUST-9991",             // optional; defaults to customer_id
    "customer_name": "Ravi Sharma",
    "product_name": "Whole Life Assurance"
  },
  "service_data": { "requested_amount": 25000, "purpose": "Self-service assignment to third party" },
  "documents": [ { "document_id": "ASSIGNMENT_REQUEST_FORM", "document_type": "ASSIGNMENT_REQUEST_FORM", "submitted": true, "status": "UPLOADED" } ],
  "missing_document_flag": false,
  "missing_documents": [],
  "assignee_name": "ABC Finance Corp",      // required, ≤100
  "assignee_type": "company",               // required: individual | company | trust | bank (case-insensitive)
  "assignment_type": "ABSOLUTE",            // required: ABSOLUTE | REASSIGNMENT
  "assignor_id": "a3b1c2d3-…",              // optional; defaults to customer_id
  "assignee_id": "7f8e9d0c-…"               // optional
}
```

Response `201`:

```json
{
  "status_code": 201, "success": true, "message": "resource created successfully",
  "data": {
    "request_id": "…uuid…", "ticket_number": "NFS-PAS-20260924-000001",
    "request_type": "POLICY_ASSIGNMENT", "assignment_type": "ABSOLUTE",
    "policy_number": "120000480", "assignee_name": "ABC Finance Corp",
    "status": "CREATED", "step": "WAITING_MOBILE_OTP", "otp_sent_to": "XXXXXXX955",
    "message": "Policy assignment request created. OTP sent to your registered mobile number XXXXXXX955."
  }
}
```

Payload forwarded to Policy Management (built by
`InitiateAssignmentRequest.policyMgmtPayload`, stored in
`metadata.policy_mgmt_payload`): the body above minus `customer_id` /
`channel`, with `request_meta` re-stamped as described. Verified accepted by
dev PM on 2026-09-24 (`200`, `data.status: APPROVED`,
`ticket_id: assignment-120000480`, `request_id: 1000048`,
`workflow_id: plw-120000480`).

### `POST /v1/nfs/assignment/{request_id}/confirm`

Body `{"otp": "123456"}`. One endpoint for both factors; the workflow knows
which one is pending.

| Outcome | HTTP | `data.step` |
| --- | --- | --- |
| Mobile OTP correct | 200 | `WAITING_EMAIL_OTP` (+ `otp_sent_to` masked email) |
| Email OTP correct, PM accepted within 20 s | 200 | `COMPLETED` (`status: COMPLETED`, `policy_mgmt_reference: assignment-<policy>`) |
| Email OTP correct, PM still being called | 200 | `APPLYING` — poll `/status` (it carries `policy_mgmt_reference` once applied) |
| Email OTP correct, PM rejected (4xx / success=false) | 502 | request → `FAILED`; message carries PM's reason and the ticket |
| Wrong OTP (attempt n<3) | 400 | "Invalid OTP. Attempt n of 3 failed…" |
| Wrong OTP, 3rd attempt | 400 | "…Max 3 attempts reached. Request has been rejected." → `FAILED` |
| Window expired / workflow closed | 422 | "OTP verification is not open for this request…" |
| Request not `CREATED` | 422 | — |

### `GET /v1/nfs/assignment/{request_id}/status`

Same `data` shape; `step` from the workflow query, derived from `status` when
the workflow is gone; `policy_mgmt_reference` from the metadata once applied.

### `POST /v1/nfs/otp/{request_id}/resend-otp` (existing generic endpoint)

Now also dispatches `POLICY_ASSIGNMENT` to `resendWorkflowOTP`. Limits inside
the workflow: max 3 resends per factor, 30 s cooldown (429 with the remaining
seconds), same 15-min window.

### Validation (422 before any row is written)

`customer_id` > 0; `policy_details.policy_number` required (≤30) and mapped to
the customer (403 otherwise); `assignment_type` ∈ {ABSOLUTE, REASSIGNMENT};
`assignee_name` required (≤100); `assignee_type` ∈ {individual, company,
trust, bank}; `service_data.requested_amount` ≥ 0; `purpose` ≤500; `remarks`
≤1000; `assignor_id` / `assignee_id` ≤50; registered mobile **and** email
present; no pending `POLICY_ASSIGNMENT` for the customer (409).

## Failure matrix (workflow)

Identical to the billing journey, with `ERR-NFS-ASSIGNMENT-REJECTED` as the
non-retryable type for a deterministic PM rejection and
`AssignmentUpdateStatus` moving the request to `FAILED`. The PM call is
retried 4× with backoff on transport / 5xx errors; a COMPLETED-write failure
retries the status write only (the PM call is not repeated).

**`x-user-id` on the PM call (2026-12-09).** Policy Management declares
`POST /assignments` with `.UserId("request_meta.created_by")` (API Security SOP 3), so the
`x-user-id` header must equal `request_meta.created_by` in the body or the call is refused
(401 when the header is missing, 403 when it differs). `ApplyAssignment` runs in a Temporal
activity, where the context carries no `x-user-id`, so nothing was sent.
`SubmitAssignment` now reads `request_meta.created_by` (the customer id, stamped by
`policyMgmtPayload`) from the payload it is about to send, puts it on the context under
`constants.RequestUserIDContextKey`, and `postServiceRequest`'s existing `forwardUserID` sets the header.
A payload with no usable `created_by` returns an error and no request is made, as the SOP's
`net/http` example does. **Decision:** derive it in the client from the body rather than carry it through the
workflow input, so header and body cannot disagree and the activity and workflow signatures do not change.
The billing-change calls use the same pattern with `created_by`; see `docs/BILLING_CHANGE_2FA.md`.

## Files

| File | Change |
| --- | --- |
| `migrations/045_policy_assignment_request_type.sql` | New enum value `POLICY_ASSIGNMENT` (run outside a transaction). |
| `core/constants/sms.go` | `RequestTypePolicyAssignment`, `TemplateAssignmentOTP` (placeholder). |
| `repo/postgres/service_request.go` | Ticket code `PAS`; new `UpdateMetadata`. |
| `client/policymgmt_client.go` | `SubmitAssignment` (POST `/api/v1/assignments`, baseurl's trailing `/v1` stripped; sends `x-user-id` = `request_meta.created_by`, `assignmentUserID`); request/response handling factored into `postServiceRequest` shared with `SubmitBillingChange`; `BillingChangeError.Journey` + `PolicyMgmtResponse` / `PolicyMgmtError` aliases. |
| `client/policymgmt_userid_test.go` | Tests: `assignmentUserID`, `SubmitAssignment` sends `x-user-id` = `request_meta.created_by`, and refuses without it. |
| `activities/assignment_activities.go` | New `ApplyAssignment`, `AssignmentUpdateStatus`, `AssignmentMetadata` (+ PM identifiers), `extractPolicyMgmtField`. |
| `activities/address_change_activities.go` | `Send2FAOTP`: assignment email wording (`isAssignmentTicket`); SMS wording switches once `TemplateAssignmentOTP` is set. |
| `workflows/billing_change_workflow.go` | `runBillingOTPStep` now delegates to the journey-neutral `runInternalOTPStep` / `internalOTPStepInput`. |
| `workflows/assignment_workflow.go` | New `AssignmentWorkflow`, `AssignmentWorkflowID`, `AssignmentStep*`. |
| `handler/request.go` | `InitiateAssignmentRequest` (+ nested `AssignmentRequestMeta`, `AssignmentPolicyDetails`, `AssignmentServiceData`, `AssignmentDocument`), `ConfirmAssignmentRequest`, `AssignmentStatusRequest`. |
| `handler/request_assignment_validators.go` | Hand-written validators for the three DTOs (govalid shape). |
| `handler/assignment.go` | New `AssignmentHandler` (initiate / confirm / status), `policyMgmtPayload`, shared `queryTwoFactorStep` / `workflowFailureReason`. |
| `handler/response/assignment.go` | `AssignmentResponse`. |
| `handler/otp_handler.go` | `ResendOTP` dispatches `POLICY_ASSIGNMENT` to `resendWorkflowOTP`. |
| `handler/status.go` | `POLICY_ASSIGNMENT` added to `otpGatedRequestTypes` (hidden from lists, not withdrawable). |
| `bootstrap/bootstrapper.go` | Registers `AssignmentWorkflow`, `ApplyAssignment`, `AssignmentUpdateStatus`, `AssignmentHandler`. |
| `assignment_curls.sh` | Manual end-to-end curls. |

## Verification (to run on the Windows dev box — Go is not available in the tooling VM)

```powershell
gofmt -l .            # the new files are gofmt-clean; only pre-existing files are listed
go build (go list ./... | Select-String -NotMatch 'main_tests')
go vet ./handler/... ./workflows/... ./activities/... ./bootstrap/... ./repo/... ./client/...
```

Then apply `migrations/045_policy_assignment_request_type.sql` (transactions
off) and restart the worker so the new workflow / activities are registered.
`bash assignment_curls.sh` walks the happy path against a local server.

## Open items

- Register a DLT SMS template for the assignment OTP and set
  `constants.TemplateAssignmentOTP`; until then the SMS carries the
  mobile-change template wording.
- Policy Management should restrict `/api/v1/assignments` to
  service-to-service callers once the portal no longer calls it directly —
  otherwise the 2FA gate can be bypassed by calling PM directly.
- The dev PM endpoint auto-approves (`data.status: APPROVED`); if the real
  endpoint moves to a pending status, nothing here changes — this service's
  request is `COMPLETED` once PM *accepts* the payload, as for billing.
- `assignee_id` is generated client-side by the portal when the form has no
  assignee lookup (see the frontend document); the backend passes it through.

## Route dependency for the assignment call (2026-12-10)

Same finding as in `BILLING_CHANGE_2FA.md` ("Route dependencies ..."): the confirm step calls Policy Management
(`SubmitAssignment` -> `POST {baseurl without /v1}/api/v1/assignments`) but the four `.../assignment/:request_id/confirm` routes declared
no dependency. `core/port/dependencies.go` gets `PolicyMgmtAssignment` (URL built exactly as `assignmentEndpoint()` builds it, note the
`/api/v1` path, unlike the billing routes) and it is declared with `DependsOn` on the `/nfs`, `/cp/nfs`, `/ap/nfs` and `/cg/nfs` confirm
routes. Files: `core/port/dependencies.go`, `handler/assignment.go`. Not compiled.
