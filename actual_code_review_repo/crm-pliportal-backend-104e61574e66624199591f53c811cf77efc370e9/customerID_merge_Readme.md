# Customer ID (CID) Merge / Unmerge — Developer Guide

This document describes the **Customer ID Merge & Unmerge** capability of the
`customer-service` (CRM PLI Portal backend) and, in particular, the changes added
during the recent hardening / gap-closure rounds. It is intended to get a new
developer productive quickly: what the feature does, where the code lives, the HTTP
surface, the workflow orchestration, the business rules enforced, and the items that
are still pending (TODOs).

> Feature reference: **FR-CIDM-001 … FR-CIDM-015**, **BR-CIDM-001 … BR-CIDM-020**.
> Engine: Go + Temporal + PostgreSQL on the `n-api-template` framework.

---

## 1. What the feature does

A single real-world customer can accidentally end up with **multiple Customer IDs
(CIDs)**. The CID Merge journey consolidates secondary CIDs into one surviving
("primary") CID and re-tags all policies to it. The CID Unmerge journey reverses an
earlier merge within an eligibility window, restoring the previously merged CIDs and
their attributes.

Both journeys support three channels and two authentication methods:

| API Channel       | Engine Channel | Auth Method | Flow                                  |
|-------------------|----------------|-------------|---------------------------------------|
| `PORTAL`          | `Portal`       | `AADHAAR`   | Self-service, OTP, may auto-approve   |
| `PROPOSAL`        | `AgentPortal`  | `MANUAL`    | Maker-checker (CPC approval)          |
| `SERVICE_REQUEST` | `PostOffice`   | `MANUAL`    | Maker-checker (CPC approval), office  |

---

## 2. Where the code lives

| Concern                         | File |
|---------------------------------|------|
| Merge HTTP handlers + routes    | `handler/customer_merge.go` |
| Unmerge HTTP handlers + routes  | `handler/customer_unmerge.go` |
| Portal self-service (my-cids)   | `handler/portal_cid.go` |
| Auth helpers (header parsing)   | `handler/cid_auth.go` |
| Request DTOs (+ `validate` tags)| `handler/request.go` |
| Generated validators            | `handler/request_*_validator.go` (govalid — do **not** hand-edit) |
| Responses                       | `handler/response/` (e.g. `qc_review.go`, merge response) |
| Repository (DB access)          | `repo/postgres/customer_merge.go` |
| Activity implementations        | `activities/customer_merge_activities.go` |
| Activity I/O types              | `activities/merge_types.go`, `activities/types.go` |
| Merge workflows                 | `workflows/customer_merge_workflow.go` |
| Unmerge workflows               | `workflows/customer_unmerge_workflow.go` |
| Activity / workflow registration| `bootstrap/bootstrapper.go` |

---

## 3. HTTP API surface

All routes are under the `/v1` prefix.

### CID Merge
| Method | Path | Handler | Purpose |
|--------|------|---------|---------|
| POST   | `/v1/nfs/cid-merge/initiate` | `InitiateCidMerge` | Create a `MERGE_CUSTOMER_ID` request and start the workflow |
| GET    | `/v1/nfs/cid-merge/candidates` | `SearchMergeCandidates` | Score candidates or search by CID, PAN, Aadhaar, policy, or name |
| POST   | `/v1/nfs/cid-merge/:request_id/items` | `AddMergeItem` | Add a secondary CID to the request |
| DELETE | `/v1/nfs/cid-merge/:request_id/items/:item_id` | `RemoveMergeItem` | Remove a secondary CID |
| POST   | `/v1/nfs/cid-merge/:request_id/verify-otp` | `VerifyMergeOTP` | Aadhaar OTP verification (portal) |
| POST   | `/v1/nfs/cid-merge/:request_id/submit` | `SubmitMerge` | Submit for data-entry / documents |
| **POST** | **`/v1/nfs/cid/:request_id/qc-review`** | **`QCReviewCid`** | **NEW — intermediate QC decision (merge & unmerge)** |
| POST   | `/v1/nfs/cid-merge/:request_id/approve` | `ApproveMerge` | Approver decision (maker-checker) |

To find a secondary CID that has no Aadhaar/PAN, call the candidates endpoint with
`by=CID` and the numeric CID as `query`, for example:
`GET /v1/nfs/cid-merge/candidates?primary_customer_id=12345&by=CID&query=45360259`.

### CID Unmerge
| Method | Path | Handler | Purpose |
|--------|------|---------|---------|
| POST   | `/v1/nfs/cid-unmerge/initiate` | `InitiateCidUnmerge` | Create an `UNMERGE_CUSTOMER_ID` request |
| POST   | `/v1/nfs/cid-unmerge/:request_id/eligibility` | `EvaluateEligibility` | Run the 7 eligibility checks |
| POST   | `/v1/nfs/cid-unmerge/:request_id/verify-otp` | `VerifyUnmergeOTP` | Aadhaar OTP verification (portal) |
| POST   | `/v1/nfs/cid-unmerge/:request_id/submit` | `SubmitUnmerge` | Submit for data-entry / documents |
| POST   | `/v1/nfs/cid-unmerge/:request_id/approve` | `ApproveUnmerge` | Approver decision (maker-checker) |

> The QC review endpoint is intentionally `/v1/nfs/cid/...` (not `cid-merge` or
> `cid-unmerge`) because it serves **both** `MERGE_CUSTOMER_ID` and
> `UNMERGE_CUSTOMER_ID` requests — they share the same workflow state and signal.

### Portal self-service
| Method | Path | Handler | Purpose |
|--------|------|---------|---------|
| GET    | `/v1/portal/cid/my-cids` | `MyCids` | List the authenticated customer's own CIDs |

---

## 4. Recently added / changed (gap-closure rounds)

The following six items were added or hardened. Each lists the rule it satisfies and
the exact code touched.

### Fix #1 — Close enumeration risk in `my-cids` (security)
**File:** `handler/portal_cid.go` · **Rule:** BR-CIDM-017

`MyCids` now resolves the customer **only** from the authenticated session via
`cidAuthCustomerID(sctx)`. The previous fallback that trusted a `customer_id` query
parameter was **removed entirely** (it allowed enumerating other customers' CIDs).
Missing/zero auth → `401 ERR-CIDM-017`.

### Fix #2 — Single source of truth for candidate scoring
**File:** `repo/postgres/customer_merge.go` · **Rule:** BR-CIDM-015

`SearchMergeCandidates` scores candidate discovery through `searchCandidatesViaRunCheck`, which
delegates to `DeduplicationRepository.RunCheck` (the one place the
Aadhaar-40 / PAN-35 / name-15 / DOB-10 weighting lives). A targeted query
(`?query=&by=`) is now a **pure ID lookup** via `resolveCandidateIDsByQuery`
(no scoring weights) that simply *filters* the already-scored result set. A
targeted `by=CID` query bypasses broad dedup scoring and loads that customer
directly, so a secondary CID without Aadhaar or PAN can still be searched and
added. Candidate profiles and active policies are loaded in one batch rather than
per candidate. Raw PAN/Aadhaar searches are hashed before matching stored identity
hashes. The duplicated inline scoring SQL was deleted.

### Fix #3 — Unmerge financial / claim / attribute checks fail closed
**File:** `repo/postgres/customer_merge.go` · **Rule:** BR-CIDM-010

The `NO_FINANCIAL_TXN`, `NO_ATTR_CHANGE` and `NO_CLAIM` checks no longer hardcode a
pass. A new helper `countAuditActions(ctx, primary, since, actionTypes)` propagates
query errors, and each check **fails closed** — if verification cannot be completed,
the unmerge is **blocked** and manual clearance is required. Action-type sets:

```go
financialActionTypes  = {PREMIUM_PAID, FINANCIAL_TXN, PAYMENT, SURRENDER, LOAN, REFUND}
claimActionTypes      = {CLAIM_REGISTERED, CLAIM_INTIMATION, MATURITY_CLAIM, DEATH_CLAIM}
attrChangeActionTypes = {IDENTITY_UPDATE, ATTRIBUTE_CHANGE}
```

> ⚠️ **PLACEHOLDER:** These checks currently consult the local `audit_log` trail.
> They must be wired to the authoritative **Accounting** and **Claims** services.
> See the `TODO(BR-CIDM-010)` markers in `customer_merge.go` and
> [§7 Pending integrations](#7-pending-integrations--todos).

### Fix #4 — Full reversible-attribute restoration on unmerge
**File:** `repo/postgres/customer_merge.go` · **Rule:** BR-CIDM-013 / BR-CIDM-014

`ExecuteMerge` now captures a full pre-merge snapshot:
`salutation, first_name, middle_name, last_name, date_of_birth, gender, nationality,
marital_status, father_name, husband_name, customer_status`.

`ExecuteUnmerge` restores **all** of these via `COALESCE` (enum columns cast back to
their enum types), sets `customer_status = ACTIVE` and `merged_customer_id = NULL`.
**`date_of_birth` is intentionally never overwritten** (immutable). The audit entry
records `restored_fields`, `dob_preserved: true`, and the `restored_snapshot`.

### Fix #5 — CID QC review endpoint
**Files:** `handler/request.go`, `handler/customer_merge.go` · **Rule:** FR-CIDM-002/003/007/013

New endpoint `POST /v1/nfs/cid/:request_id/qc-review` (handler `QCReviewCid`) lets a
QC reviewer push a manual CID request out of `PENDING_QC`. It:

1. Validates the request is `MERGE_CUSTOMER_ID` or `UNMERGE_CUSTOMER_ID`.
2. Requires status `PENDING_QC` (else `422`).
3. Looks up the running workflow (`GetWorkflowState`) and signals
   `workflows.SignalQCDecision` (`qc_decision`).

`FORWARD` → `PENDING_APPROVAL`; `SEND_BACK` → `PENDING_DOCUMENTS`
(`missing_documents` is required when sending back).

New DTO `QCReviewCidRequest`:

```go
type QCReviewCidRequest struct {
    RequestID        string   `uri:"request_id" validate:"required,uuid"`
    Decision         string   `json:"decision" validate:"required,oneof=FORWARD SEND_BACK"`
    ReviewedBy       int64    `json:"reviewed_by" validate:"required,gt=0"`
    Remarks          *string  `json:"remarks,omitempty" validate:"omitempty,max=1000"`
    MissingDocuments []string `json:"missing_documents,omitempty" validate:"omitempty,dive,min=1,max=100"`
}
```

> After editing DTOs in `request.go`, regenerate validators from `handler/`:
> `govalid .`

### Fix #6 — Mandatory document gate
**Files:** `repo/postgres/customer_merge.go`, `activities/customer_merge_activities.go`,
`activities/merge_types.go`, `bootstrap/bootstrapper.go`,
`workflows/customer_merge_workflow.go`, `workflows/customer_unmerge_workflow.go`
· **Rule:** FR-CIDM-002/013, BR-CIDM-002/012

Manual CID workflows can no longer advance from `PENDING_DOCUMENTS` to `PENDING_QC`
until the statutory forms are uploaded:

| Request type          | Mandatory documents                          |
|-----------------------|----------------------------------------------|
| `MERGE_CUSTOMER_ID`   | `MERGING_FORM`                               |
| `UNMERGE_CUSTOMER_ID` | `UNMERGE_FORM` + `ORIGINAL_MERGE_FORM_COPY`  |

Added pieces:

- **Repo:** `MandatoryCIDDocumentTypes(requestType)` and
  `MissingMandatoryDocuments(ctx, requestID, requestType)` — the latter reads
  `customer_core.document_upload` (distinct `document_type`, excluding soft-deleted)
  and returns any required types not yet present.
- **Activity:** `MergeActivities.ValidateDocuments` registered as
  **`CIDValidateDocuments`** (returns `{Valid, MissingDocuments}`).
- **Workflow:** `cidRunDocsAndQCStage` now takes a `requestType` argument and calls
  the new `cidAwaitValidDocuments` helper after every `documents_submitted` signal
  (initial submission *and* every QC send-back resubmission). If mandatory docs are
  missing, the request is **held** in `PENDING_DOCUMENTS` (recording the missing set)
  and waits for a fresh submission; SLA expiry → `DOCUMENTS_EXPIRED`.

---

## 5. Workflow orchestration (manual journeys)

```
IN_PROGRESS
   │  CIDUpdateStatus → PENDING_DOCUMENTS
   ▼
PENDING_DOCUMENTS ──(documents_submitted)──► CIDValidateDocuments
   ▲                                            │
   │  missing docs → hold + wait                │ valid
   │                                            ▼
   └──────────────(SEND_BACK)──────────── PENDING_QC ──(qc_decision)──► FORWARD
                                                                          │
                                                                          ▼
                                                                 PENDING_APPROVAL
                                                                  (approval_decision)
                                                                    │APPROVE   │REJECT
                                                                    ▼          ▼
                                                  ExecuteMerge/Unmerge      REJECTED
                                                  + GenerateAckReceipt
                                                          ▼
                                                      COMPLETED
```

**Key signals / constants** (`workflows`):
`SignalDocumentsSubmitted = "documents_submitted"`,
`SignalQCDecision = "qc_decision"`,
`SignalApprovalDecision = "approval_decision"`,
`QCDecisionForward = "FORWARD"`, `QCDecisionSendBack = "SEND_BACK"`.
Task queue: `customer-tq` (`workflows.TaskQueue`).

---

## 6. Unmerge eligibility — the 7 checks

`MergeRepository.EvaluateUnmergeEligibility(ctx, requestID, windowDays)` runs:

| # | Code | Source | Notes |
|---|------|--------|-------|
| 1 | `MERGE_APPROVED`   | `customer_merge_history`, `service_request` | original merge reached COMPLETED |
| 2 | `WITHIN_WINDOW`    | `customer_merge_history` | days-since-merge ≤ window (180 office / 90 portal) |
| 3 | `NO_NEW_POLICY`    | `policy_customer_mapping` | no new policy after merge |
| 4 | `NO_FINANCIAL_TXN` | **`accounting/audit_log` (placeholder)** | fails closed; **TODO** Accounting service |
| 5 | `NO_ATTR_CHANGE`   | `audit_log` | fails closed |
| 6 | `NOT_REMERGED`     | `customer_merge_history` | secondary not part of another active merge |
| 7 | `NO_CLAIM`         | **`claims/audit_log` (placeholder)** | fails closed; **TODO** Claims service |

Any failing check sets `Eligible = false` with a `BlockingReason` + `ErrorCode`.
`windowDays` is 180 for office channel, 90 for portal (BR-CIDM-020).

---

## 7. Pending integrations / TODOs

- **`TODO(BR-CIDM-010)` — Accounting service:** `NO_FINANCIAL_TXN` currently reads
  the local `audit_log` as a **placeholder**. It must call the authoritative
  Accounting service of record. The check already **fails closed**, so swapping in
  the real client does not change the safety contract.
- **`TODO(BR-CIDM-010)` — Claims service:** `NO_CLAIM` likewise reads `audit_log` as
  a placeholder and must call the authoritative Claims service.

> Both TODOs are documented inline in `repo/postgres/customer_merge.go` at the
> `financialActionTypes`/`claimActionTypes` var block and at the `NO_FINANCIAL_TXN`
> and `NO_CLAIM` checks.

---

## 8. Conventions & local build

This service follows the `n-api-template`, `dblib` and `govalid` conventions:

- **No interfaces for DI** — concrete structs are wired via Uber FX.
- **No explicit `BEGIN`/`COMMIT`** — use `pgx.Batch` for 2+ writes, or
  `db.WithTx(...)` for interleaved read-then-write.
- **Validators are generated** — edit `validate` tags in `handler/request.go`, then
  regenerate; never hand-edit `request_*_validator.go`.

Local commands (Windows PowerShell; Git must be on PATH for the build):

```powershell
# from the service root
$env:Path = "C:\Program Files\Git\cmd;$env:Path"

# build everything except the pre-existing broken main_tests package
go build (go list ./... | Select-String -NotMatch 'main_tests')

# vet the touched packages
go vet ./handler/... ./workflows/... ./activities/... ./bootstrap/... ./repo/...

# regenerate validators after any DTO change (run from handler/)
cd handler; $env:Path = "C:\Program Files\Git\cmd;$env:USERPROFILE\go\bin;$env:Path"; govalid .
```

> Note: `customer-service/main_tests` is a pre-existing broken package and is
> excluded from builds; it is unrelated to the CID feature.
