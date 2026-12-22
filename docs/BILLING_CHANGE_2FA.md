# Billing Method / Billing Frequency change — two-factor (mobile + email OTP)

Living document for the billing change NFS journey in `crm-pliportal-backend`.
Frontend half: `plicustomerportal-frontend/docs/NFS_BILLING_CHANGE.md`
(section "2FA via CRM backend").

## Decision

The customer-portal billing method and billing frequency changes used to be
posted by the browser **directly to Policy Management**
(`/v1/service-requests/billing-method|billing-frequency`). They are now
**fronted by this service**: the request is created here, gated by a
**sequential** two-factor step — OTP to the registered mobile, then OTP to the
registered email — and only after both factors pass is the *same* payload
forwarded to Policy Management by a Temporal activity.

Alternatives considered and rejected:

| Option | Why not |
| --- | --- |
| Standalone "2FA challenge" endpoints returning a signed token that the browser attaches to the Policy Management call | Needs a Policy Management change plus a shared-secret contract; if PM does not enforce the token the OTP is decorative. |
| Frontend-orchestrated (call CRM OTP endpoints, then post to PM as before) | Anyone who can call PM directly skips the OTP. Enforcement must sit on the server that performs the change. |
| `TFAModeDual` (both OTPs at once, one screen) | The HTTP layer has no `confirm_dual_change` endpoint yet; the portal's OTP dialog is single-field. Sequential is what name-change withdrawal already ships. |
| `WaitFor2FAConfirmation` helper for each factor | No attempt cap and no resend. Two purely internal OTPs guarding a billing change need both, so the address-journey loop `waitAndVerifyOTPWithResend` (3 attempts, 15-min window, `resend_otp` update) is reused instead. |

Other decisions recorded here so they are not re-litigated:

- **Request stays `CREATED` across both factors** (like the eKYC bank-detail
  journey). Moving to `IN_PROGRESS` after the mobile factor would make the
  generic `/nfs/otp/{id}/resend-otp` endpoint refuse the email-OTP resend (it
  only serves `CREATED`).
- **No QC / approver stage here.** Policy Management owns any downstream
  processing of the billing change itself; this service's request goes
  `COMPLETED` once PM accepts the payload.
- **Policy ownership is enforced (fail closed):** the policy must be an active
  row in `policy_customer_mapping` for the customer.
- **Both contacts are required at initiation** (registered mobile *and* email),
  otherwise 422 before any request row is written.
- **No new detail table.** The exact PM payload is parked on
  `service_request.metadata` (`activities.BillingChangeMetadata`), the slot the
  registration journey already uses.
- **Hidden from the customer / policy request lists.** The two types are not
  customer-visible work items (they complete in minutes or self-expire to
  `FAILED`; there is no CPC stage to track or withdraw), so
  `ListCustomerRequests` / `ListPolicyRequests` exclude them at the query
  level (`ListRequestsParams.ExcludeRequestTypes`) so pagination counts stay
  consistent. An explicit `request_type` filter naming one of them is still
  honoured for support tooling. `is_withdrawal` is also forced to `false` for
  them.
- **SMS wording:** the email uses billing-specific wording. The SMS keeps the
  DLT-approved mobile-change OTP template text until
  `constants.TemplateBillingChangeOTP` holds a registered template id — at
  that point `Send2FAOTP` switches to the billing wording automatically.

## Sequence

```
Portal                      CRM backend (this service)                 Temporal                       Policy Mgmt
  |  POST /nfs/billing-change/initiate                                     |                              |
  |  {customer_id, change_type, policy_number, requested_*, ...}           |                              |
  |------------------------------->|  validate, ownership, dup check,      |                              |
  |                                |  ticket NFS-BMC/BFC, INSERT sr+audit  |                              |
  |                                |  ExecuteWorkflow(BillingChangeWorkflow)|                             |
  |                                |-------------------------------------->| StoreWorkflowState           |
  |                                |                                       | Send2FAOTP(MOBILE)  --SMS--> customer
  |  201 {request_id, ticket, step: WAITING_MOBILE_OTP, otp_sent_to}       |                              |
  |<-------------------------------|                                       |                              |
  |  POST /nfs/billing-change/{id}/confirm {otp}                           |                              |
  |------------------------------->|  UpdateWorkflow(submit_otp)           |                              |
  |                                |-------------------------------------->| verify (in-workflow compare) |
  |                                |                                       | Send2FAOTP(EMAIL) --mail--> customer
  |  200 {step: WAITING_EMAIL_OTP, otp_sent_to: masked email}              |                              |
  |<-------------------------------|                                       |                              |
  |  POST /nfs/billing-change/{id}/confirm {otp}                           |                              |
  |------------------------------->|  UpdateWorkflow(submit_otp)           |                              |
  |                                |-------------------------------------->| verify                       |
  |                                |  wait ≤20 s for workflow to close     | ApplyBillingChange --------> POST /v1/service-requests/billing-*
  |                                |                                       |   sr → COMPLETED (+audit)   <-- 2xx
  |  200 {step: COMPLETED | APPLYING}  or 502 (PM rejected → sr FAILED)    |                              |
  |<-------------------------------|                                       |                              |
  |  POST /nfs/otp/{id}/resend-otp  (generic, either factor)               |                              |
  |------------------------------->|  UpdateWorkflow(resend_otp)  --------->| rotate OTP, Send2FAOTP       |
```

Workflow id: `nfs-billing-change-{request_id}` (`workflows.BillingWorkflowID`).
Query `get_2fa_step` → `WAITING_MOBILE_OTP | WAITING_EMAIL_OTP | APPLYING | COMPLETED | FAILED`.

## Request / response contract

### `POST /v1/nfs/billing-change/initiate`

```json
{
  "customer_id": 1384,
  "change_type": "BILLING_METHOD",          // or BILLING_FREQUENCY
  "policy_number": "PLI-2015-220277",
  "channel": "CP",
  "requested_method": "CASH",               // BILLING_METHOD: CASH | PAY_RECOVERY
  "requested_frequency": "HALF_YEARLY",     // BILLING_FREQUENCY: MONTHLY | QUARTERLY | HALF_YEARLY | YEARLY
  "organization_name": "DOP",               // optional pass-through fields ↓
  "employee_id": 10178400,
  "group_code": "756812",
  "employer_code": "EMP001",
  "indexing_office_id": 13630015,
  "cpc_office_id": 23103073,
  "pincode": "560001",
  "remarks": "..."
}
```

Response `201`:

```json
{
  "status_code": 201, "success": true, "message": "resource created successfully",
  "data": {
    "request_id": "…uuid…", "ticket_number": "NFS-BMC-20260924-000001",
    "request_type": "BILLING_METHOD_CHANGE", "change_type": "BILLING_METHOD",
    "policy_number": "PLI-2015-220277", "status": "CREATED",
    "step": "WAITING_MOBILE_OTP", "otp_sent_to": "XXXXXXX955",
    "message": "Billing change request created. OTP sent to your registered mobile number XXXXXXX955."
  }
}
```

Payload forwarded to Policy Management (built by
`InitiateBillingChangeRequest.policyMgmtPayload`, stored in `metadata`):
`policy_number`, `channel`, `requested_method` + `organization_name` /
`employee_id` / `group_code` (method) **or** `requested_frequency`
(frequency), plus `employer_code`, `indexing_office_id`, `cpc_office_id`,
`pincode`, `remarks` when supplied — i.e. exactly what the portal used to send.

### `POST /v1/nfs/billing-change/{request_id}/confirm`

Body `{"otp": "123456"}`. One endpoint for both factors; the workflow knows
which one is pending.

| Outcome | HTTP | `data.step` |
| --- | --- | --- |
| Mobile OTP correct | 200 | `WAITING_EMAIL_OTP` (+ `otp_sent_to` masked email) |
| Email OTP correct, PM accepted within 20 s | 200 | `COMPLETED` (`status: COMPLETED`) |
| Email OTP correct, PM still being called | 200 | `APPLYING` — poll `/status` |
| Email OTP correct, PM rejected (4xx / success=false) | 502 | request → `FAILED`; message carries PM's reason and the ticket |
| Wrong OTP (attempt n<3) | 400 | "Invalid OTP. Attempt n of 3 failed…" |
| Wrong OTP, 3rd attempt | 400 | "…Max 3 attempts reached. Request has been rejected." → `FAILED` |
| Window expired / workflow closed | 422 | "OTP verification is not open for this request…" |
| Request not `CREATED` | 422 | — |

### `GET /v1/nfs/billing-change/{request_id}/status`

Same `data` shape; `step` from the workflow query, derived from `status` when
the workflow is gone.

### `POST /v1/nfs/otp/{request_id}/resend-otp` (existing generic endpoint)

Now dispatches `BILLING_METHOD_CHANGE` / `BILLING_FREQUENCY_CHANGE` to
`resendWorkflowOTP`. Limits inside the workflow: max 3 resends per factor,
30 s cooldown (429 with the remaining seconds), same 15-min window.

## Failure matrix (workflow)

| Condition | Request status | Workflow result |
| --- | --- | --- |
| Mobile OTP window (15 min) elapses | `FAILED` ("mobile OTP window expired") | `ERR-NFS-2FA-FAILED` |
| 3 wrong mobile OTPs | `FAILED` | `ERR-NFS-2FA-FAILED` |
| Email OTP window elapses / 3 wrong | `FAILED` | `ERR-NFS-2FA-FAILED` |
| SMS / mail delivery fails after 3 activity retries | `FAILED` | `ERR-NFS-2FA-FAILED` |
| PM 4xx or `success=false` | `FAILED` (reason = PM message) | `ERR-NFS-BILLING-REJECTED` (non-retryable) |
| PM transport error / 5xx | retried 4× with backoff, then `FAILED` | activity error |
| PM accepted but COMPLETED write fails | activity retried (PM call is **not** repeated: the status write is what failed) | — |

**`x-user-id` on the PM call (2026-12-09).** Policy Management declares `POST /service-requests/billing-method`
(and its `/cp/` twin) and `POST /service-requests/billing-frequency` with `.UserId("created_by")` (API Security SOP 3):
`created_by` must be in the body and the `x-user-id` header must equal it (401 when the header is missing, 400 when the body
field is missing, 403 when they differ). `ApplyBillingChange` runs in a Temporal activity, where the context carries no
`x-user-id`, and the parked body had no `created_by`, so the call could not pass.
`policyMgmtPayload` now adds `created_by` (the caller's `created_by` when given, else the customer id: the same value the
request is stored under). `SubmitBillingChange` reads it from the payload it is about to send, puts it on the context under
`constants.RequestUserIDContextKey`, and `postServiceRequest`'s existing `forwardUserID` sets the header. A payload with no
`created_by` returns an error and no request is made, as the SOP's `net/http` example does.
**Decision:** derive the header in the client from the body, so the two cannot disagree and the activity and workflow
signatures do not change. **Known gap:** a request initiated before this change has a parked payload without `created_by`;
confirming it fails with "x-user-id not available" and the customer must start a new request. They are short-lived (OTP window).

## Files

| File | Change |
| --- | --- |
| `migrations/044_billing_change_request_types.sql` | New enum values `BILLING_METHOD_CHANGE`, `BILLING_FREQUENCY_CHANGE` (run outside a transaction). |
| `core/constants/sms.go` | `RequestTypeBillingMethodChange`, `RequestTypeBillingFrequencyChange`, `TemplateBillingChangeOTP` (placeholder), `TemplatePlaceholder`. |
| `repo/postgres/service_request.go` | Ticket codes `BMC` / `BFC`; `ListRequestsParams.ExcludeRequestTypes` applied in `ListByCustomerID` / `ListByPolicyNumber`. |
| `client/policymgmt_client.go` | New `PolicyMgmtClient.SubmitBillingChange` (write side; the read-side helper in `handler/policymgmt_client.go` is unchanged); sends `x-user-id` = the body's `created_by` (`payloadUserID`). |
| `client/policymgmt_userid_test.go` | Tests: `SubmitBillingChange` sends `x-user-id` for both change types and refuses without `created_by`. |
| `activities/billing_change_activities.go` | New `ApplyBillingChange`, `BillingUpdateStatus`, `BillingChangeMetadata`. |
| `activities/address_change_activities.go` | `Send2FAOTP`: billing-specific email wording; SMS wording switches once the DLT template id is set. |
| `workflows/billing_change_workflow.go` | New `BillingChangeWorkflow` + `runBillingOTPStep` (OTP generation, delivery, verify/resend loop). |
| `handler/request.go` | `InitiateBillingChangeRequest`, `ConfirmBillingChangeRequest`, `BillingChangeStatusRequest`. |
| `handler/request_initiatebillingchangerequest_validator.go`, `…confirmbillingchangerequest_validator.go`, `…billingchangestatusrequest_validator.go` | govalid validators (re-run `govalid .` from `handler/` after any DTO edit). |
| `handler/billing_change.go` | New `BillingChangeHandler` (initiate / confirm / status); `policyMgmtPayload` adds `created_by`. |
| `handler/response/billing_change.go` | `BillingChangeResponse`. |
| `handler/otp_handler.go` | `ResendOTP` dispatches the two billing types to `resendWorkflowOTP`. |
| `handler/status.go` | Billing types excluded from customer / policy lists; `is_withdrawal` forced false for them. |
| `bootstrap/bootstrapper.go` | Provides `PolicyMgmtClient`; registers `BillingChangeWorkflow`, `ApplyBillingChange`, `BillingUpdateStatus`, `BillingChangeHandler`. |

## Verification (to run on the Windows dev box — Go is not available in the tooling VM)

```powershell
go build (go list ./... | Select-String -NotMatch 'main_tests')
go vet ./handler/... ./workflows/... ./activities/... ./bootstrap/... ./repo/... ./client/...
cd handler; govalid .   # regenerates the three billing validators identically
```

Then apply `migrations/044_billing_change_request_types.sql` (transactions off)
and restart the worker so the new workflow / activities are registered.

## Open items

- Register a DLT SMS template for the billing OTP and set
  `constants.TemplateBillingChangeOTP`; until then the SMS carries the
  mobile-change template wording.
- Policy Management should restrict `/v1/service-requests/billing-*` to
  service-to-service callers once the portal no longer calls them directly —
  otherwise the 2FA gate can be bypassed by calling PM directly.
- `ApplyBillingChange` retries the PM call on transport errors; if PM is not
  idempotent on repeated identical submissions, add an idempotency key
  (ticket number) once PM exposes one.

## Route dependencies for the billing-method / billing-frequency calls (2026-12-10)

**Problem.** The RailTel gateway team reported requests failing for source `crm-pliportal-backend`, target `ims-policymgmt-backend`,
`POST /v1/service-requests/billing-method`: the call is not declared as a dependency of any route. The call is made from the
confirm step (`ConfirmBillingChange` -> `SubmitBillingChange`), but the four `.../billing-change/:request_id/confirm` routes had no
`DependsOn`, and the initiate routes list only `PolicyMgmtVerify`.
**Change.** `core/port/dependencies.go` gets `PolicyMgmtBillingMethod` (`POST {policymgmt.baseurl}/v1/service-requests/billing-method`)
and `PolicyMgmtBillingFrequency` (`.../billing-frequency`); both are declared with `DependsOn` on the four confirm routes
(`/nfs`, `/cp/nfs`, `/ap/nfs`, `/cg/nfs`). The URLs are built the same way `SubmitBillingChange` builds its endpoint.
**Decision.** Declared on the confirm routes, not the initiate routes, because that is where the call leaves this service.
Both change types are declared on every confirm route because `ConfirmBillingChange` serves both and the type is only known from the
stored request.
**Not done / open.** Whether the gateway also needs a matching entry on the ims-policymgmt-backend side (its route list) is for that
team; this change covers the source side only. Not compiled: run `go build ./... && go test ./handler/... ./core/...`.
Files: `core/port/dependencies.go`, `handler/billing_change.go`.
