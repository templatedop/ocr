# PMTGW Payment Gateway — Backend Implementation Plan

Target service: `customer-service` (this repo, gitlab `pli-customer-core`, gateway-exposed as `/becrmpliportal`).
Source doc: `PMTGW_Integration_Doc_09012025.md` (Indent Creation, Payment Checkout, Transaction Status Check, Callback, Service Rendered Status Streaming).

> **Open decision — route prefix.** The frontend's `.env` already has these
> wired up, pointing at a **different** gateway prefix than this service uses
> elsewhere:
> ```
> CREATE_INDENT_URL_SBI=$BASE_URL/becrm/crm/v1/payment/sbiepay-indent
> CHECK_PAYMENT_STATUS_SBI=$BASE_URL/becrm/crm/v1/payment/sbiepay-status-check
> NEXT_PUBLIC_SBI_EPAY_PORTAL_URL=$BASE_URL/pmtgw/unified/
> ```
> Everywhere else this service is reached at `/becrmpliportal/v1/...`. Confirm
> with whoever owns the API gateway routing whether `/becrm/crm/v1/payment/*`
> is meant to map to this service too, or whether the frontend `.env` needs
> updating to `/becrmpliportal/v1/payment/*`. The path segments below
> (`/payment/sbiepay-indent`, `/payment/sbiepay-status-check`) are chosen to
> match the frontend's existing contract either way — only the prefix is in
> question.

---

## 1. Scope

Build indent creation, checkout hand-off, callback ingestion, and status
reconciliation into `customer-service`, then trigger the existing
`beimscollections` `/v1/collections/authorize` call (currently `CASH`-only,
see `PurchasePolicyClient`/`PaymentStep.jsx` on the frontend) once a payment
is confirmed `SUCCESS`, so the `ONLINE` payment path works the same way the
`CASH` path already does.

Out of scope for this pass: Kafka streaming of `service_rendered_status`
(Section 5 of the doc) — flagged below as a follow-up once topic/broker
details are confirmed with the PG team.

---

## 2. Config (`configs/config.*.yaml`)

Add a `pmtgw` block per environment, following the existing
`client.external.*` pattern (see `email`/`sms` blocks already in
`config.yaml`):

```yaml
pmtgw:
  baseurl: "https://test.cept.gov.in/besbi/v1/payments"   # prod: app.indiapost.gov.in
  checkouturl: "https://test.cept.gov.in/pmtgw/unified"    # prod: app.indiapost.gov.in
  apikey: "Yxh5640OPLaSjhurvkdyhG"   # app-specific X-API-Key (prod key differs)
  applicationid: 26
  timeout: 15s
  callback:
    sharedsecret: "<secret PMTGW uses to sign/identify callbacks>"
```

No secrets in code — same rule as the existing `aadhaar`/`ecms`/`policymgmt`
blocks.

---

## 3. Database — migration `032_payment_transactions.sql` (done)

Two tables, `customer_core` schema, following the `030_bank_detail_nfs.sql` /
`031_bank_detail_channels.sql` conventions (VARCHAR+CHECK instead of native
enums, `update_timestamp()` trigger reuse):

- **`payment_transaction`** — one row per indent, inserted **before** calling
  PMTGW (`indent_status = 'INITIATED'`) so every attempt — including ones
  that never got a PG response — has a durable row. Updated to `CREATED` +
  `indent_id` on a successful PG response, or `FAILED` + `failure_reason` on
  a failed create call. Later updated by the callback (or, exceptionally, the
  status-check job) with `final_status`, identifiers (`rrn`/`arn`/
  `bank_transaction_id`/`cin`), `callback_ack_status`/`callback_ack_time`,
  and `service_rendered_status`. Uniquely identified by
  `(transaction_id, indent_id)` per the doc's "Key Observations".
- **`payment_gateway_api_log`** — insert-only raw request/response/error
  capture for every outbound PMTGW call and inbound callback, per the doc's
  "logs should be saved for analysis" requirement.

Failure visibility:

| Failure | Where it lands |
|---|---|
| Indent-creation call fails (timeout / non-201 / network error, no `indent_id` issued) | `payment_transaction.indent_status = 'FAILED'` + `failure_reason`, plus full error in `payment_gateway_api_log` |
| Payment fails at the PSP after checkout (decline etc.) | `payment_transaction.final_status = 'FAILED'`, `sub_status`/`status_description` from PMTGW, mirrored into `failure_reason` |
| Callback never arrives | Nothing new to save; caught by the reconciliation job (§7) which resolves into one of the two rows above |
| Row stuck in `INITIATED` past a few minutes | Same reconciliation job — partial index `idx_payment_txn_indent_status` targets these |

---

## 4. Domain, DTO, Repo

- `core/domain/payment_transaction.go` — struct mirroring the migration
  (`db:` tags), matching the style of `core/domain/payment_instrument.go`.
- `core/dto/payment_transaction.go` — `IndentCreateRequest`/`Response`,
  `StatusCheckResponse`, `CallbackPayload`, following `core/dto/customer_create.go`'s
  shape (mandatory/optional per the doc's Request Parameters tables).
- `repo/postgres/payment_transaction_repo.go` — `InsertInitiated`,
  `MarkCreated(indentID, ...)`, `MarkCreateFailed(reason)`,
  `UpdateFromCallback(...)`, `MarkServiceRendered(...)`,
  `GetByCompositeKey(transactionID, indentID)`, `FindStuckInitiated(olderThan)`
  (for the reconciliation job). Same shape as `repo/postgres/bank_detail.go`.
- `repo/postgres/payment_gateway_api_log_repo.go` — `Insert(...)` only.

Register both in `bootstrap/bootstrapper.go`'s `FxRepo` module alongside the
existing repositories.

---

## 5. Outbound client — `client/pmtgw_client.go`

Same shape as `client/sms_client.go`:

```go
type PMTGWClient struct {
    BaseURL, CheckoutURL, APIKey string
    ApplicationID                int64
    HTTPClient                   *http.Client
}

func (c *PMTGWClient) CreateIndent(ctx context.Context, req IndentCreateRequest) (*IndentCreateResponse, error)
func (c *PMTGWClient) CheckTransactionStatus(ctx context.Context, transactionID, indentID string) (*StatusCheckResponse, error)
```

- Headers: `Content-Type: application/json`, `X-API-Key: <configured>`.
- Every call logs request/response via `n-api-log` (per the doc's logging
  requirement) **and** the caller persists the same payload into
  `payment_gateway_api_log` — the client logs for live debugging, the DB
  table is the durable audit trail.
- No client-side encryption here — see §8, encryption of the indent id for
  the checkout redirect currently happens in the **frontend** Next.js server
  action (`encryptIndentId`, `Cryptr` + `NEXTAUTH_SECRET_EPAY`), not in this
  backend. This client just returns the raw `indent_id`.

---

## 6. Activities & Workflow (Temporal)

Matches the existing pattern (`activities/bank_detail_activities.go` +
`workflows/*`), chosen over a plain synchronous handler because steps 1 and 4
below need independent retry — same reasoning as any other multi-step
external-call flow already in this codebase.

- `activities/payment_activities.go`:
  - `CreateIndentActivity` — insert `INITIATED` row → call `PMTGWClient.CreateIndent`
    → update row to `CREATED`/`FAILED`.
  - `PersistCallbackActivity` — validate shared secret, upsert row from
    callback payload, log raw payload, return the ack fields.
  - `AuthorizeCollectionActivity` — POST `beimscollections/v1/collections/authorize`
    with `payment_method: "ONLINE"`, using context captured at indent-creation
    time (`proposal_number`, `product_category`, `office_id`, `created_by`,
    `collection_type: "INITIAL"` — see the frontend doc §Payment Step for
    where these come from). Checks-and-sets `authorize_status` first so a
    retried activity never double-authorizes (see §9).
  - `CheckTransactionStatusActivity` — wraps `PMTGWClient.CheckTransactionStatus`,
    used only by the reconciliation job (§7), never on a request path.

- `workflows/payment_workflow.go`:
  - `PaymentIndentWorkflow` — runs `CreateIndentActivity`, returns
    `{indent_id, transaction_id}` to the handler.
  - `PaymentCallbackWorkflow` — runs `PersistCallbackActivity`, then (only if
    `final_status == SUCCESS`) `AuthorizeCollectionActivity`. This is what
    keeps the callback HTTP handler itself thin (persist + ACK only, per the
    doc's explicit "not to include heavy App/DB logic" instruction) while
    still guaranteeing the authorize call runs, with retries, decoupled from
    the inbound webhook's response time.

Register both in `bootstrap/bootstrapper.go`'s `FxWorkflows` registry.

---

## 7. Handlers

New `handler/payment.go` / `handler/payment_callback.go`, with request
validators following the `handler/request_*_validator.go` convention and
responses via `handler/response/payment.go` (embedding
`port.StatusCodeAndMessage`, same as every other response type):

| Method | Path | Purpose |
|---|---|---|
| POST | `/v1/payment/sbiepay-indent` | Runs `PaymentIndentWorkflow`. Matches the frontend's existing `CREATE_INDENT_URL_SBI` contract. |
| POST | `/v1/payment/sbiepay-status-check` | **Not** a live PMTGW proxy — queries this service's own `payment_transaction` row (kept current by the callback). Matches the frontend's existing `CHECK_PAYMENT_STATUS_SBI` contract, but now cheap to call repeatedly since it never touches PMTGW. Only falls through to a real `CheckTransactionStatusActivity` call if the row is still `INITIATED`/no `final_status` past a configurable age (exceptional path, same threshold as §7's reconciliation job, so this endpoint can't be turned into de-facto polling of PMTGW). |
| POST | `/v1/payment/callback` | Inbound PMTGW webhook. Validates the shared secret, runs `PaymentCallbackWorkflow` synchronously up to the persist step (fast), returns `{callback_ack_status: "ACK", callback_ack_time: <ts>}` immediately, `200 OK`. The authorize step continues in the workflow after the response is sent. |

**Why the status-check endpoint matters:** the frontend's current
implementation (`src/model/sbi-epay/PG-components/PaymentOptions.js`) polls
this URL directly against PMTGW every 30–180s for up to ~5.5 minutes after
redirecting to checkout — exactly what the integration doc says not to do
("Payment Gateway Status Check API should NOT be called repeatedly/Polled").
Keeping the same URL contract but backing it with our own DB means the
frontend needs **no code change** to stop violating that rule — the fix is
entirely server-side.

---

## 8. Encryption / checkout redirect  — VERIFIED 2026-09-13

The `indent_id` is encrypted before the checkout URL is built, and this
happens in the **frontend** (`src/utils/encryptionEpay.js`, `Cryptr` +
`NEXTAUTH_SECRET_EPAY`). This backend does not need to do it.

The two things this section previously said to "confirm rather than assume"
are now confirmed, and the guess attached to them was wrong:

- **Is `NEXTAUTH_SECRET_EPAY` the secret PMTGW expects?** Yes. A URL built
  with Cryptr + that secret rendered PMTGW's real checkout page on the test
  environment. It is the PG-issued key despite the NextAuth-flavoured name.
- **Is Cryptr the algorithm/format PMTGW's checkout page expects?** Yes.
  Cryptr v6: `hex(salt[64] ‖ iv[16] ‖ authTag[16] ‖ ciphertext)`, AES-256-GCM,
  key = `pbkdf2(secret, salt, 100000, 32, sha512)`. The earlier note calling
  it "AES-256-CTR + HMAC" was also wrong on the cipher.

The real defect was never the encryption: the app was POSTing to the checkout
URL with an `encData` body, and PMTGW 500s on that. §2 of the PG document
defines checkout as a plain GET. Fixed frontend-side — see
`docs/PMTGW_Frontend_Implementation.md` §2.2b in the portal repo, which
records the A/B proof on a single unused indent.

Key custody is still worth revisiting (one PG secret store rather than two,
and the encryption step is currently outside `payment_gateway_api_log`'s
audit trail) — but that is a hygiene argument, not a correctness one.

---
## 8a. `app_params` is not sent to PMTGW  (resolved 2026-09-12)

**Finding.** PMTGW binds `app_params` as `map[string]string` AND validates
every value as numeric. Both halves were confirmed against the test
endpoint with `application_id` 26:

| Payload | Result |
| --- | --- |
| doc §1 sample (`{"beat_id":"5","batch_id":"1234"}`) | 201 |
| + top-level `pincode` | 201 — tolerated, not the problem |
| + `account_head: {}` | 201 — tolerated, not the problem |
| `app_params` with RAW NUMBER values | **400** `Binding error: Malformed request` |
| `app_params` with non-numeric strings | **422** `invalid value 'PLI' for app param key 'policy_type': must be numeric` |
| no `app_params` at all | 201 |

Reproduce with `pg_bisect_indent.sh`; full payload matrix in
`docs/PMTGW_Indent_Test_Payloads.md`.

**Why this broke us.** Our `app_params` carry `proposal_number`,
`product_category` and `policy_type` — text by nature, so no amount of
quoting satisfies the numeric rule. The frontend additionally sends
`office_id`/`created_by` as raw JSON numbers, which fail to bind at all.
Every real indent-creation call was therefore rejected with a 400, surfacing
to the caller as the handler's generic 502 "Failed to create payment indent".

**Decision: strip `app_params` from the outbound PMTGW call entirely.**
`CreateIndentActivity` now builds a `pgReq` copy with `AppParams = nil` and
passes that to both `PMTGWClient.CreateIndent` and the
`payment_gateway_api_log` write, so the audit trail records what actually
went on the wire. The unmodified `req.AppParams` is still persisted to
`payment_transaction.app_params` by `InsertInitiated`, one line earlier.

This is safe because `app_params` is Optional per §1 and the bank never
returns it — the §3 status-check `indent_details` object has no such field.
It was only ever write-only to PMTGW. `AuthorizeCollectionActivity` already
reads the full map back from our own row via `GetByCompositeKey`, never from
the callback.

**Alternative rejected:** filter `app_params` to its numeric-valued subset
rather than dropping it. That subset is only `office_id`/`created_by`, both
already held in our row, so it buys nothing and leaves a filter to keep
correct. Worse, satisfying PMTGW would mean sending them as strings, and
`authorizeAppParams` types them `int64` — stringifying in the frontend would
have broken the authorize path while appearing to fix the gateway call.

**Not changed:** top-level `pincode` stays (tolerated, 201), `account_head:
{}` stays (tolerated, 201), and the frontend is untouched — `buildIndentPayload`
must keep sending the full `app_params`, with `office_id`/`created_by` as
numbers, because that is what our own DB and `authorizeAppParams` consume.

**Open with the PG team:** which head-of-account codes are mapped to
application_id 26, before `account_head` is populated with real values
(its values must sum to `amount`).

---

## 9. Idempotency

- `payment_transaction.authorize_status` / `authorized_at` /
  `authorize_response` (new columns, not yet in migration `032` — add before
  building `AuthorizeCollectionActivity`) — the activity does
  `UPDATE ... SET authorize_status = 'IN_PROGRESS' WHERE authorize_status IS NULL`
  before calling out, so a retried activity or a redelivered callback can
  never fire `authorize` twice for the same transaction.
- Pass `transaction_id` as an idempotency key to `beimscollections` if it
  supports one, in addition to the DB-level guard above.
- Callback handler treats `(transaction_id, indent_id)` as the natural key
  (matches the migration's `UNIQUE` constraint) — a redelivered callback for
  an already-`SUCCESS` row updates nothing new and re-sends the same ACK.

---

## 10. Kafka streaming (Section 5 — follow-up, not this pass)

No Kafka producer exists in this codebase today (only a
`// TODO: publish to Kafka` comment in `activities/name_change_activities.go`).
Building `client/kafka_producer.go` to stream the rows `FindRefundStreamCandidates`
returns (SUCCESS or PENDING, fulfilment decided, not yet streamed — see
§10a-streampending; served by `idx_payment_txn_unstreamed`) needs topic name, schema,
and broker connection details from the PG team before it can be scoped.

---

## 10a. Authorize for first premium AND renewal / loan  (2026-09-29)

`AuthorizeCollectionActivity` now books every ONLINE (PMTGW) collection —
first premium, renewal and loan repayment — and stores what beimscollections
answered. The frontend no longer calls `/v1/collections/authorize` for ONLINE.
CASH / cheque / BBPS paths are unchanged and still authorize from the frontend.

### Where the items come from
| Payment | Source of the authorize items |
| --- | --- |
| First premium | Built server-side from `payment_transaction.app_params` (`proposal_number`, `product_category`, `product_code`, `policy_type`, `office_id`, `created_by`) + the collected amount. Single `INITIAL` item. `proposal_number`, `product_category` and `product_code` are REQUIRED — the activity stops (non-retryable) instead of sending a blank collection. `product_code` may arrive as a number or numeric string and is sent as an integer (fixed 2026-10-01: the fallback omitted it and IMS answered `422 ProductCode is required for INITIAL authorize`). The frontend normally sends `authorize_items` instead, so this fallback runs only when an indent carries none (older frontend, Postman). |
| Renewal / loan | `app_params.authorize_items` — an array of items in the verified beimscollections shape, built by the frontend BEFORE the indent is raised and stored with the row (like every other `app_params` key, it is never sent to PMTGW, §8a). |

For `authorize_items` the server owns the fields that tie the collection to this
payment: `payment_method = ONLINE`, `net_banking_ref = <transaction_id>-<indent_id>`, and
`channel_code` / `net_banking_bank` / `office_id` / `circle_office_id` when the
client left them blank (`CP`, `SBI`, the indent `facility_id`). A numeric-string
`product_code` is converted to an integer: beimscollections binds it as `int32`
and refuses the whole batch on a string, and the frontend's renewal item builder
still sends one.
**DECISION:** the sum of `total_payable` over the items must equal the amount
PMTGW collected (tolerance 0.01), else the activity fails without calling IMS.
The items are client-supplied, so without this check a client could book a
collection for a different amount than was paid. Alternative rejected: recomputing
the items from the compute APIs server-side — heavier, and the frontend already
holds the exact figures the customer was quoted.

### What is stored — `payment_transaction.authorize_response` (JSONB)
```
{ "success": bool,            // every item recorded
  "attempts": n,
  "items": [ { "index", "policy_number", "success", "data": {receipt_number, ...}, "error" } ],
  "last_response": { ...raw beimscollections body of the latest call... },
  "last_error": "..." }       // set when the call itself failed
```
`authorize_success` stays the outcome flag (TRUE only when every item is
recorded); `authorize_status` stays the claim marker. No migration: the columns
exist since 033/042.

### Partial success and retry
beimscollections can answer `success` for the envelope while an item failed. The
activity records each item on its own. A retry (Temporal retry, redelivered
callback, or a status-check poll) sends ONLY the items not yet recorded, so a
policy is never booked twice.

**Idempotency key (2026-11-24).** beimscollections keys idempotency PER ITEM:
every item carries its own `idempotency_key` field in the body (confirmed sample,
2026-11-24), and each outstanding item goes in its OWN request, which also carries
that value as the `Idempotency-Key` header. The value is a UUID (v5) derived from
`<transaction_id>-<indent_id>#<index>` (`authorizeItemIdempotencyKey`), where
index is the item's place in the full item list. Nothing else in the item changed. The key never carries the attempt number, so every retry of an item — from
the Temporal retry, a status-check poll or the sweep — arrives under the same key
and a booking IMS already made is recognised. One request per item also means a
409 or a per-item refusal is attributed to the one policy it concerns instead of
the whole basket. The loop stops at the first item that gives no usable answer;
items already booked are recorded and the next attempt resends only the rest.

### Status-check response
`POST /v1/payment/sbiepay-status-check` adds `data.authorize`:
`{ success, attempts, items: [{ index, policy_number, success, receipt_number,
receipt_id, transaction_ref, transaction_date, status, error }] }` — absent until
authorize has been tried. The frontend keeps polling while `final_status = SUCCESS`
and `authorize.success = false`; the receipt numbers it used to read from the
authorize response are here.

### Config
`beimscollections.mock` (default `false`). `true` skips the IMS call and answers
per item with `MOCK-<txn>-<n>` receipts through the same persistence path. The
previous hard-coded mock is gone: **set `mock: true` in imstest / local config or
the activity will call the configured `baseurl`.**

### Files
| File | Change |
| --- | --- |
| `client/collections_client.go` | `AuthorizeItems`, `ParseAuthorizeResponse`, `AuthorizeHTTPError` (raw body kept on failure). `AuthorizeCollection` kept, no longer used by the activity. |
| `activities/payment_authorize.go` (new) | item building + amount check, pending/merge logic, mock |
| `activities/payment_authorize_test.go` (new) | first premium, server-owned fields, amount mismatch, partial-then-retry, receipts across retry, failure keeps body |
| `activities/payment_activities.go` | `AuthorizeCollectionActivity` rewritten around the above; `authorizeAppParams.AuthorizeItems` |
| `core/dto/payment_transaction.go`, `core/dto/payment_authorize.go` (new) | `StoredAuthorize`, `AuthorizeSummary`, `BuildAuthorizeSummary` |
| `repo/postgres/payment_transaction_repo.go` | `MarkAuthorizeFailedWithResponse` |
| `handler/payment.go` | status check carries `authorize` |
| `configs/config.yaml` | `beimscollections.mock` |

### Open items
- Frontend (`plicustomerportal-frontend`), done 2026-09-30: sends `authorize_items` in `app_params` for first premium, renewal and loan; the ONLINE `authorizeCollection` / `authorizeInitialCollection` calls are removed; receipts are read from `data.authorize`. **Deploy backend and frontend together**: with the old frontend both sides authorize, and with the new frontend and an old backend nothing does. Recorded in the frontend's `docs/PMTGW_Frontend_Implementation.md` and `docs/PMTGW_PAY_PREMIUM_INTEGRATION.md`.
- `ParseAuthorizeResponse` accepts an array body, `data.items`, `items`, or a single object, and reads `status_code` per item — the shapes the frontend already handled. None has been checked against a live IMS response yet: run one real first-premium and one two-policy renewal in UAT and compare `authorize_response.last_response`.
- The `payment_gateway_api_log` CHECK allows only INDENT_CREATE / STATUS_CHECK / CALLBACK, so the authorize call is not audit-logged there; `authorize_response.last_response` is the audit copy. Widening the CHECK would need a migration.
- No scheduler retries a SUCCESS-but-unauthorized row nobody polls for (§9 self-heals only via callback / status check).
- Not compiled against the full module (private GitLab dependencies unavailable here): the new logic is `go vet`-clean and unit-tested in isolation; run `go build ./... && go test ./activities/...` before merging.

---

### 10a-fix. 422 "ProductCode is required for INITIAL authorize" (2026-10-01)
**Cause:** `NewAuthorizeCollectionRequest` (first-premium fallback) had no `product_code`.
**DECISION:** require a positive integer `app_params.product_code` and fail non-retryably
before calling IMS, rather than send 0 — retrying the same row can never fix it.
Files: `client/collections_client.go`, `activities/payment_activities.go` (`authorizeAppParams.ProductCode`),
`activities/payment_authorize.go`, `activities/payment_authorize_test.go`.
Frontend half: `plicustomerportal-frontend/docs/PMTGW_Frontend_Implementation.md` (indent `app_params.product_code`).
An already-failed row needs `app_params.product_code` set (or `authorize_items`), then a status check re-triggers authorize.

### 10a-netref. 400 "net_banking_ref is required when payment_method is ONLINE" (2026-10-02)
**Cause:** the first-premium fallback (no `authorize_items`) builds its item from `AuthorizeCollectionRequest`,
which has no `net_banking_ref`; only the `authorize_items` path set it. Found on the first live imstest run
(mock off): status-check showed `authorize.success=false, attempts=3` with that IMS message.
**Fix:** `buildAuthorizeItems` sets `net_banking_ref` = PMTGW indent id (since changed to `<transaction_id>-<indent_id>`, see §10a-exhaust) and `net_banking_bank` = `SBI` on the fallback item,
exactly as the `authorize_items` path does.
**DECISION:** set in `buildAuthorizeItems` rather than adding fields to `AuthorizeCollectionRequest`, so both paths get the
server-owned payment fields in one place. Alternative rejected: widening the request struct, which `AuthorizeCollection`
(single-item client) also uses and does not need.
A row that already failed this way is re-claimable: re-run the status check to trigger authorize again.
Files: `activities/payment_authorize.go`, `activities/payment_authorize_test.go` (`TestBuildItems_FirstPremiumCarriesNetBankingRef`).
Not compiled here: run `go build ./... && go test ./activities/...` before merging.

### 10a-secret. One callback shared secret for all environments (2026-10-02)
**Change:** `pmtgw.callback.sharedsecret` is the same value in every config (`config.yaml`, `dev`, `sit`, `training`,
`ims-stg`, `prod`), so one `X-Shared-Secret` header works against every environment. The callback handler still reads
the secret from the HTTP header only; a `shared_secret` in the body is ignored.
**DECISION:** requested explicitly, production included. Alternative rejected: keeping `config.prod.yaml` on a
deploy-time injected secret (it held a placeholder). Trade-off accepted: the value is committed to git and shared across
test and production, so anyone who knows it can post a SUCCESS callback to any environment; rotate it if it leaks.
**Consequence:** the secret PMTGW is configured to send must match this value for each environment it calls back to;
until PMTGW is updated, callbacks to an environment whose value changed return 401.
Files: `configs/config*.yaml` (all six).

### 10a-reason. Status-check shows WHY an authorize failed (2026-10-02)
**Problem:** a transport failure (timeout, unreachable) leaves `authorize_response` with `last_error` but no items, and the
status-check `authorize` block showed only `{"success": false, "attempts": 3}`, so the cause needed logs or SQL.
**Change:** `authorize.reason` is a short, URL-free category derived from `last_error` (`timed out calling beimscollections`,
`beimscollections unreachable from this service`, `beimscollections refused the request ...`, or a generic pointer).
**DECISION:** a category, not the raw error. The status-check endpoint is polled by the customer portal, and the raw text
carries the internal beimscollections URL; the full text stays in `authorize_response.last_error` for operators.
Files: `core/dto/payment_transaction.go` (`AuthorizeSummary.Reason`), `core/dto/payment_authorize.go`
(`authorizeFailureReason`), `core/dto/payment_authorize_reason_test.go` (new). Not compiled here: run `go build ./... && go test ./core/dto/...`.

### 10a-retry. A failed authorize is retried, never re-paid (2026-10-02)
**Rule:** once PMTGW says SUCCESS the customer has paid. A failed authorize is retried against beimscollections; the customer is
never asked to pay again. A payment that can never be authorized is a refund case (PMTGW refund), not a second payment.
**Already in place:** the row stays `final_status=SUCCESS, authorize_success=false` and re-claimable; every status-check poll runs
`ensureAuthorized`, which restarts `PaymentAuthorizeWorkflow` (fixed workflow ID + `ClaimAuthorize` stop a double booking).
**Gaps fixed here:**
1. *Retries burned in seconds.* `paymentActivityOptions` gave 3 attempts at a 1s interval, so a short outage used them all.
   `PaymentAuthorizeWorkflow` now uses `authorizeActivityOptions`: 6 attempts, 5s initial interval, x2 backoff, 2m cap, 45s per attempt.
   `AuthorizeItemsInvalid` stays non-retryable.
2. *A lost reply could double-book.* The Idempotency-Key was `<txn>-<attempt>` and every failure advanced `attempt`, so a request IMS
   booked but whose reply timed out was retried under a NEW key. First fix: a failure with no answer from IMS (timeout, unreachable) does
   not advance `attempts`; it increments `transport_failures`, so the retry reuses the same key. Since 2026-11-24 the key no longer carries
   the attempt at all — it is a UUID per ITEM (`<txn>-<indent>#<index>`, see §10a "Partial success and retry"), so no failure of any kind
   can move an item to a new key.
   The status-check `authorize.attempts` shows `attempts + transport_failures`.
**DECISION:** reuse the key on transport failures rather than checking IMS first, because IMS has no lookup-by-reference we rely on here.
**Correction (2026-11-07):** this section earlier said IMS "dedupes" a repeated key. It does not: per the beimscollections team a
repeated key is REJECTED when the first request under it was processed. So a duplicate-key answer means "already handled", never
success. See §10a-exhaust.
**Open:** nothing retries a stuck row unless the portal polls status-check; a scheduled sweep (as e-NACH has) is not built. The
portal should show "payment received, booking in progress - do not pay again" while `final_status=SUCCESS` and `authorize.success=false`.
Files: `workflows/payment_workflow.go`, `activities/payment_authorize.go` (`failedAuthorizeRecord`), `core/dto/payment_transaction.go`
(`StoredAuthorize.TransportFailures`), `core/dto/payment_authorize.go`, `activities/payment_authorize_test.go` (`TestBuildItems_CarryUserID`).
Not compiled here: run `go build ./... && go test ./activities/... ./core/dto/...`.

### 10a-apikey. Callback also accepts the secret in `X-API-Key` (2026-10-02)
**Why:** the PG Integration Document (27-07-2026) §4 says each application team shares "a secret Key (API Key) along with
URL" for the callback, without naming the header. The handler read `X-Shared-Secret`, `Shared-Secret` or `X-Callback-Secret` only,
so a gateway sending `X-API-Key` would have every callback rejected with 401.
**Change:** `X-API-Key` is added to the accepted header names in `handler/payment_callback.go`. It is compared with
`pmtgw.callback.sharedsecret`, exactly like the other names; the body is still never read for the secret.
**DECISION:** compare against the callback secret, NOT `pmtgw.apikey` (the key PMTGW issued to us for OUR outbound calls). The
document says the key is the one the application team shares for the callback, and accepting our outbound key here would
widen what authenticates a callback without PMTGW saying so.
**Open:** confirm with the PG team the exact header and value they send; if it is the outbound `pmtgw.apikey`, this check must change.
Files: `handler/payment_callback.go`.

### 10a-contract. Per-type validation of `authorize_items` (2026-10-02)
**Why:** `authorize_items` come from the browser. Until now only the amount total was checked, so an item
IMS would refuse (wrong `collection_type`, a loan built in the renewal shape) was found only AFTER the customer had
paid, and the row could never be fixed by retrying.
**Change:** `normalizeAndValidateAuthorizeItem` (`activities/payment_authorize_validate.go`) runs on every supplied
item inside `buildAuthorizeItems`, after the server-owned fields are set. A failure stops the activity before IMS.

| `collection_type` | Rules |
| --- | --- |
| all | one of `INITIAL`, `RENEWAL`, `LOAN_PARTIAL`, `LOAN_FULL`; `channel_code`, `created_by`, `office_id`, `payment_method`, `net_banking_ref` present; `total_payable` > 0 |
| `INITIAL` | `proposal_number`; numeric `product_code` > 0 (sent as an integer) |
| `RENEWAL` | `policy_number`; `base_amount` > 0; `advance_amount`, `first_year_preimium`, `renewal_amount`, `rebate_amount`, `cgst_amount`, `sgst_amount`, `late_fee` numbers >= 0 |
| `LOAN_PARTIAL` / `LOAN_FULL` | `policy_number`; `loan_principal`, `loan_interest` >= 0 and `loan_principal + loan_interest = total_payable` (tolerance 0.01); `expected_status` defaults to `ACTIVE` |

Verified loan request (`LOAN_PARTIAL`, 201 with receipt): `channel_code, collection_type, created_by, expected_status,
loan_interest, loan_principal, office_id, payment_method, net_banking_ref, net_banking_bank, policy_number, total_payable`.
**DECISION:** `agent_code`, `sp_group_id` and `product_code` on a renewal are passed through untouched. The 2026-10-02
renewal sample sent them null/absent and the 2026-09-28 live request sent them set; IMS accepted both, so
nothing is forced. Alternative rejected: nulling `agent_code` / `sp_group_id` because the sample annotates them
"m null" — unproven, and it would discard real values IMS has accepted.
The first-premium fallback (no `authorize_items`) is unchanged and not validated by this function.
Files: `activities/payment_authorize_validate.go` (new), `activities/payment_authorize_validate_test.go` (new),
`activities/payment_authorize.go` (one call), `activities/payment_authorize_test.go` (fixtures now full items).
Frontend half: `plicustomerportal-frontend/docs/PMTGW_PAY_PREMIUM_INTEGRATION.md` (2026-10-02 section).
Not run against the full module (private GitLab dependencies): the new code and tests pass with `go vet` and
`go test` in a scratch module built from the real `client`, `core/dto`, `core/domain` and `activities` files.

### 10a-issueho. 400 "issue_ho_id must be a positive integer for CP authorize" (2026-10-28)
**Cause:** beimscollections started requiring a positive `issue_ho_id` on every `channel_code: "CP"` authorize
(observed 2026-10-27, proposal `PLI-2026-00000090`, 6 attempts all refused). Nothing sent it.
**Fix:** `buildAuthorizeItems` passes on the `issue_ho_id` **the frontend captured**, as an integer, on every item —
first premium, `RENEWAL`, `LOAN_PARTIAL`, `LOAN_FULL` — taking the first positive value of:
1. the item's own `issue_ho_id`;
2. `app_params.issue_ho_id`.
Omitted when neither is positive (IMS then refuses with the same 400, recorded per item as before).
**DECISION (user, 2026-10-28):** `issue_ho_id` is captured by the frontend only — the CPC office id. This service never
derives it from `office_id`, `facility_id` or anything else. A first cut (earlier the same day, commit `69b2aed`) fell back
to the item's / `app_params` `office_id`; that was removed so a missing CPC id fails visibly instead of being booked
against whatever office id happened to be on the item (in the purchase flow that has been the issue circle).
**Deploy order:** the customer frontend that sends `issue_ho_id` must be live first; an indent raised by an older
frontend now carries no `issue_ho_id` and its authorize is refused.
A row that already failed this way is re-claimable only if its `app_params` / items carry `issue_ho_id`; otherwise the
row's `app_params` must be corrected before the status check re-triggers authorize. Never re-pay.
Files: `activities/payment_activities.go` (`authorizeAppParams.IssueHOID`), `activities/payment_authorize.go`
(`resolveIssueHOID`), `activities/payment_authorize_test.go` (`TestBuildItems_IssueHOID`, incl. loan items).
Frontend half: `plicustomerportal-frontend/docs/PMTGW_Frontend_Implementation.md` (first premium: the CPC office id) and
`docs/PMTGW_PAY_PREMIUM_INTEGRATION.md` (renewal: the compute-renewal response; loan: the repayment summary),
both "issue_ho_id" 2026-10-28.
The agent API (`pli-agent-api`) is not changed by this section.

### 10a-bypass. Gateway bypass — REMOVED (2026-10-24)
From 2026-10-14 to 2026-10-24, `CreateIndent` called `bypassGateway` when `pmtgw.bypass.enabled` was true
(SIT, IMS-STG, test, training). It recorded a synthetic SUCCESS through `PaymentPersistCallbackWorkflow`
(`bank_transaction_id = BYPASS-<txn>`) and then ran the real `/authorize`, so test environments could
book collections without anyone paying at the PMTGW checkout.
**Removed:** the `bypassGateway` code path, the `pmtgw.bypass` block in every config, and the manual
`sit_payment_bypass_curls.sh`. Every environment now completes a payment only through a real PMTGW
callback or the live status check.
**DECISION:** taken out entirely rather than left config-gated. A code path that fakes a successful
payment and books a real collection should not ship in the binary, where one config value could turn
it on in production.
**Consequence:** in SIT / IMS-STG / training a payment reaches `/v1/collections/authorize` only after a
real payment at the PMTGW checkout (or a SUCCESS from the live status check).
Files: `handler/payment.go`, `configs/config.{sit,ims-stg,test,training,prod}.yaml`, `configs/config.yaml`.

### 10a-dupetxn. A transaction_id is used once per application (2026-11-04)
**Problem:** `payment_transaction` is unique on `(transaction_id, indent_id)`, and `indent_id` is empty until PMTGW
answers, so nothing stopped a second row for the same `transaction_id`. A repeated id (a client re-posting it, or a
retried request) left the real row plus a failed or `INITIATED` row with no indent. PMTGW refuses the duplicate id, so
the extra row never got an `indent_id`, but it shares the key the Kafka stream uses (`service_tran_id`).
**Change:** `CreateIndentActivity` looks up the rows for `(application_id, transaction_id)` BEFORE inserting.
- A row with an `indent_id`, or an earlier attempt already `FAILED` -> stop with `DuplicateTransactionID`; no row is
  inserted and PMTGW is not called. The handler answers 409.
- Only an `INITIATED` row with no indent -> the same request retried after a crash; that row is reused, not duplicated.
- Otherwise the row is inserted as before.
**DECISION:** refuse before inserting rather than insert-then-mark-failed, so a duplicate leaves NO row. Alternative
rejected: a unique index on `transaction_id` alone, which would also block the legitimate crash-retry and cannot be
created while duplicates exist.
**DECISION:** the handler matches the `DuplicateTransactionID` prefix in the error text. The workflow wraps the activity
error (`fmt.Errorf("CreateIndentActivity: %w")`) and the Temporal error type does not reliably survive that.
**Not covered:** two requests arriving at the same instant can both pass the check. A unique key on
`(application_id, transaction_id)` would close that; it needs the existing duplicates cleaned up first.
**Existing rows are untouched.**
Files: `repo/postgres/payment_transaction_repo.go` (`FindByApplicationAndTransactionID`), `activities/payment_activities.go`
(`ErrTypeDuplicateTransactionID`, the pre-check in `CreateIndentActivity`), `handler/payment.go` (409 in `CreateIndent`).
Not compiled here: run `go build ./... && go test ./activities/... ./handler/...` before merging.

### 10a-statusmap. PMTGW final_status values and the nested status-check body (2026-11-11)
**Problem 1 - status values.** PMTGW does not send the values its integration document lists. In production
(`payment_gateway_api_log`, 2026-10-26 to 2026-11-11, 789 status checks) `final_status` was `SUCCESS`, `FAIL` ("Transaction Failed"),
`ABORT` ("Transaction Aborted"), `NA` (in progress: "Transaction In Progress", "Transaction Booked") or null. The status check wrote the
value as received, and the `final_status` CHECK (migration 032) allows only SUCCESS / FAILED / PENDING, so `FAIL`, `ABORT` and `NA` could
never be stored: 11 payments PMTGW had reported failed or aborted were still PENDING, and a failed payment could never become FAILED through
a status check. The callback request validator refused the same values.
**Change:** `dto.NormalizeFinalStatus` maps SUCCESS -> SUCCESS; FAIL, FAILED, FAILURE, ABORT, ABORTED -> FAILED; PENDING -> PENDING;
anything else (NA, null, unknown) -> "" = not final, nothing written. Used in `CheckTransactionStatusActivity` (after the raw answer is
logged, so `payment_gateway_api_log` keeps what PMTGW sent) and in `PaymentCallbackRequest.ToDTO`. The callback validator now also accepts
`FAIL` and `ABORT`. The status-check response to the frontend carries the normalized value.
**DECISION:** an unknown value is "not final", never guessed: a wrong SUCCESS books a collection, a wrong FAILED loses a payment. It is logged
at error level so a new PMTGW value is noticed.
**Problem 2 - body shape.** The live status-check body nests the answer under `data` in `indent_details`, `amount`, `status`, `identifiers`
and `timestamps`. Only `data.status` was read, so `rrn`, `arn`, `bank_transaction_id`, `cin` and `transaction_processed_amount` never reached
the row: they were NULL on every one of the 155 booked payments, and with them `reference_number`. A not-final 202 answer lost its whole
status group as well.
**Change:** `client.ParseStatusCheckResponse` reads the nested groups (identifiers and processed amount fill the status fields when those
are empty; ids come from `indent_details`), treats null / "NA" as no value, accepts a numeric amount, and still reads the flat shape of the
integration document. The success test body is the nested shape with illustrative values: no raw settled body was available, only the
202 one from the log. Confirm against a live SUCCESS answer.
**Not done:** `timestamps` (bank times) are still not read from the status check; existing rows are not corrected by this change (the
backfill SQL and a fresh status check per payment are separate).
Files: `core/dto/payment_status.go`, `core/dto/payment_status_test.go`, `client/pmtgw_client.go` (`ParseStatusCheckResponse`, `pmtgwText`),
`client/pmtgw_status_parse_test.go`, `activities/payment_activities.go` (`CheckTransactionStatusActivity`), `handler/request.go`
(`PaymentCallbackRequest`), `handler/request_paymentcallbackrequest_validator.go` (generated file, edited by hand to match the new tag:
regenerate it with govalid when convenient).

### 10a-pending. Authorize runs only on a row stored as SUCCESS (2026-11-06)
**Problem:** both callers of `startAuthorize` check SUCCESS, but on the status they were handed, not on the row:
the callback handler uses the payload's `final_status`, and the status-check handler passes the live PMTGW
response to `ensureAuthorized`. `ClaimAuthorize` — the DB guard — checked only `authorize_success` /
`authorize_status`, never `final_status`. So a row still reading `PENDING` could be authorized:
1. *Status check said SUCCESS but the write failed.* `CheckTransactionStatusActivity` only logged a failed
   `UpdateFromCallback` and still returned the live response, so the handler authorized against a `PENDING` row.
   The row ended `final_status=PENDING, authorize_success=TRUE` and was never streamed (the stream reads SUCCESS only).
2. *Status changed between the trigger and the claim.* A late PENDING/FAILED written over SUCCESS before the
   authorize workflow claimed the row.
**Change:**
- `ClaimAuthorize` adds `final_status = 'SUCCESS'` to its `WHERE`. A PENDING, FAILED or NULL row is never claimed,
  so `AuthorizeCollectionActivity` skips the call (logged as "not claimable"). The check is in the same atomic
  `UPDATE ... RETURNING` as the claim, so there is no read-then-act gap.
- `CheckTransactionStatusActivity` returns an error when the reconcile write fails, instead of the live response.
  The handler already falls back to the DB row on a workflow failure and does not call `ensureAuthorized`, so an
  unsaved SUCCESS is never authorized. The activity is retryable (`paymentActivityOptions`, 3 attempts), so a
  transient DB error re-runs the status check and the write.
**DECISION:** guard in `ClaimAuthorize` (the DB) rather than in each caller, because the row is the only source of
truth every path shares — a new caller (e.g. the planned reconcile sweep) is covered without remembering to check.
**DECISION:** fail the status-check activity on a write error rather than authorize and let the row catch up later:
authorizing a payment the row does not record as received is the outcome this section removes.
**Covered since by §10a-nodowngrade:** a row can no longer be moved off SUCCESS, so it cannot change status while an
authorize call is in flight.
**Find rows already affected:**
```sql
SELECT id, transaction_id, indent_id, final_status, authorize_status, authorize_success, authorized_at
FROM customer_core.payment_transaction
WHERE COALESCE(final_status, 'NULL') <> 'SUCCESS'
  AND (authorize_success = TRUE OR authorize_status IN ('IN_PROGRESS', 'DONE'));
```
Status-check each against PMTGW: SUCCESS -> set `final_status`; FAILED -> the IMS collection must be reversed.
Files: `repo/postgres/payment_transaction_repo.go` (`ClaimAuthorize`), `activities/payment_activities.go`
(`AuthorizeCollectionActivity` skip log, `CheckTransactionStatusActivity`).
Not compiled here: run `go build ./... && go test ./activities/... ./repo/... ./handler/...` before merging.

### 10a-refundguard. A row armed for refund is never authorized (2026-11-06)
**Rule (PG team):** PMTGW refunds a streamed row only if the money was actually received AND
`service_rendered_status = FALSE`. So rows can be armed for refund while still PENDING; PMTGW does the received-check.
**Problem:** `ClaimAuthorize` ignored the refund fields. A row armed for refund (`service_rendered_status = FALSE`,
`is_refund_eligible = TRUE`) that later turned SUCCESS (late callback / status check) was claimed and booked in IMS
while PMTGW refunded it — the policy is booked and the money returned. PMTGW's received-check cannot catch this,
because the money WAS received.
**Change:** `ClaimAuthorize` adds `service_rendered_status IS NOT FALSE` and `is_refund_eligible IS NOT TRUE`.
**DECISION:** block on "refund armed" (FALSE / eligible), not on "anything decided" (`IS NULL`). A row marked
RENDERED (TRUE) but not yet authorized still needs its collection booked; blocking it would leave a delivered service
with no collection behind it.
**Consequence:** arming a refund is final for that row — it is never authorized afterwards, whatever its status becomes.
Arm PENDING rows only well past indent expiry (5 min) — e.g. 1 hour — so a slow UPI confirmation is booked rather
than refunded.
Files: `repo/postgres/payment_transaction_repo.go` (`ClaimAuthorize`).

### 10a-nodowngrade. A settled final_status never moves backwards (2026-11-06)
**Problem:** `UpdateFromCallback` (used by both the callback and the status check) overwrote `final_status`
unconditionally. A late or redelivered PENDING/FAILED, or a status check answered from a lagging PMTGW, turned a
SUCCESS row back into PENDING/FAILED: the row dropped out of the stream, and a SUCCESS -> PENDING -> SUCCESS bounce
could happen around an in-flight authorize.
**Change:** `UpdateFromCallback` adds `finalStatusTransitionGuard` to its `WHERE`:

| Incoming | Applied when the row is |
|---|---|
| SUCCESS | anything (a late SUCCESS after FAILED is real money) |
| FAILED | anything except SUCCESS |
| PENDING / other | PENDING or NULL (or the same value) |

Re-applying the same status is always allowed, so a redelivered callback still refreshes identifiers and the ACK time.
A refused update changes nothing and is logged (`final_status ... not applied`); the callback is still ACKed and,
because the handler authorizes only on SUCCESS, a refused FAILED starts nothing.
**DECISION:** allow FAILED -> SUCCESS. PMTGW reporting SUCCESS means the customer paid; refusing it would hide a
collected payment. The reverse (SUCCESS -> FAILED) is refused: a genuine reversal is a refund case, handled via the
stream, not by rewriting the status.
**DECISION:** guard in the SQL `WHERE` (atomic) rather than read-then-update in Go, so two concurrent writers cannot
both pass the check.
`UpdateFromCallback` now runs through `r.db.Pool.Exec` (as `ClaimAuthorize` does) to read `RowsAffected`.
Files: `repo/postgres/payment_transaction_repo.go` (`UpdateFromCallback`, `finalStatusTransitionGuard`).
Not compiled here: run `go build ./... && go test ./activities/... ./repo/... ./handler/...` before merging. A repo
test asserting the exact `ClaimAuthorize` / `UpdateFromCallback` SQL needs the new conditions.

### 10a-streampending. The refund stream carries PENDING rows too (2026-11-06)
**Problem:** `FindRefundStreamCandidates` selected `final_status = 'SUCCESS'` only. A payment that never got a
callback or a conclusive status check stays PENDING; arming it NOT_RENDERED / refund-eligible had no effect, because it
never reached PMTGW — if the customer had in fact paid, nothing ever refunded them.
**Change:** the stream selects `final_status IN ('SUCCESS', 'PENDING')` (still `streamed_to_pg_at IS NULL` and
`service_rendered_status IS NOT NULL`). A PENDING row is streamed only once its fulfilment has been decided, so an
untouched PENDING row is not sent.
**DECISION:** stream PENDING because PMTGW refunds only when the money was actually received (PG team's rule) — the
received-check is theirs, and they hold the authoritative answer we lack for these rows.
**DECISION:** keep FAILED out — no money was received, so a FAILED row can never be a refund.
**Depends on:** §10a-refundguard (an armed row is never authorized, so a PENDING row streamed for refund that later
turns SUCCESS is not also booked) and §10a-nodowngrade. Deploy those with or before this change, never after.
**Index:** `idx_payment_txn_unstreamed` (`WHERE streamed_to_pg_at IS NULL AND service_rendered_status IS NOT NULL`) still
serves the query; the extra `final_status` filter is applied on its rows.
**Open:** nothing yet arms PENDING rows automatically — that is the planned reconcile sweep (arm once past the booking window). Until then a row is armed only by `/payment/service-rendered` or the documented SQL.
Files: `repo/postgres/payment_transaction_repo.go` (`FindRefundStreamCandidates`).

### 10a-failedfields. A payment PMTGW reports FAILED is completed as NOT_RENDERED (2026-11-07)
**Problem:** only an indent-create failure (`MarkCreateFailed`) filled the Kafka-stream fields. A payment that failed at
the bank left `service_rendered_*`, `is_refund_eligible` and the refund amounts NULL — against the rule that the stream
fields are populated automatically.
**Change:** `UpdateFromCallback` (callback and status check) now, when the incoming status is FAILED, fills with COALESCE:
`service_rendered_status = FALSE`, state `NOT_RENDERED`, amount 0, `service_rendered_at`, `is_refund_eligible = FALSE`,
`eligible_refund_amount` / `remaining_refundable_amount` / `refund_amount` = 0, and `reference_number = '0'` when no
bank reference came with the callback. COALESCE keeps anything already decided (an armed refund, a manual
`/payment/service-rendered` call). FAILED rows are still not streamed (`FindRefundStreamCandidates` takes SUCCESS and
PENDING only); the fields are for a complete row, not for a refund.
**Late SUCCESS after FAILED:** a FAILED -> SUCCESS transition is allowed (§10a-nodowngrade), but `ClaimAuthorize` refuses any
row with `service_rendered_status = FALSE` (§10a-refundguard), so the FAILED fields would have stopped that payment ever
being booked. When the incoming status is SUCCESS the same statement therefore sets every field above to NULL, but only on
a row matching `failedStreamMarker` (`final_status = 'FAILED'`, state `NOT_RENDERED`, `is_refund_eligible IS NOT TRUE`).
A row armed for refund (`is_refund_eligible = TRUE`) is left exactly as it is, so a PENDING row armed and then SUCCESS is
still never booked. In an UPDATE every expression reads the OLD row, so `final_status` in the CASE is the previous value.
**DECISION:** `is_refund_eligible = FALSE` and amounts 0 for FAILED, unlike `MarkCreateFailed`'s FULL refund — a FAILED
payment collected nothing, so there is nothing to propose.
**DECISION:** undo the fields on a late SUCCESS rather than exempt FAILED rows in `ClaimAuthorize`, so the claim guard keeps
one simple rule (`service_rendered_status IS NOT FALSE`) that every writer shares.
**Known edge:** a manual `NOT_RENDERED` set on a FAILED row (refund flag NULL) is cleared by a later SUCCESS; the customer
paid, so booking wins. `reference_number` stays `'0'` after such a SUCCESS unless the callback carries a bank reference.
**Superseded 2026-11-11 - FAILED is refund-eligible, like PENDING.** Decision reversed on request: a FAILED payment is now completed
exactly like a stuck PENDING one. `setFailedStreamFields` writes (COALESCE, nothing already decided is overwritten)
`is_refund_eligible = TRUE`, `refund_type = 'FULL'`, `refund_amount` = `eligible_refund_amount` = `indent_amount`,
`remaining_refundable_amount` = `indent_amount - previously_refunded_amount`, and `refund_remarks` = `FailedRefundRemarks`
("Payment failed at PMTGW; refund eligible (the gateway refunds only if the money was received)"); state stays `NOT_RENDERED`, rendered
amount 0. **Reason:** the gateway refunds only when it actually received the money, so a payment that truly failed costs nothing, while one
the bank debited and then reported failed is returned; with `FALSE` such a customer was never refunded. The two DECISION lines above about
`is_refund_eligible = FALSE` no longer hold.
**Late SUCCESS after FAILED still books.** Because the flag is now TRUE, the old marker (`is_refund_eligible IS NOT TRUE`) could no longer
tell the FAILED step's refund from one armed by the attempt limit, the booking window or the sweep. `failedStreamMarker` is now
`final_status = 'FAILED' AND refund_remarks = '<FailedRefundRemarks>' AND is_refund_processed IS NOT TRUE`: a SUCCESS arriving on such a
row clears the fields the FAILED step wrote (now including `refund_type` and `refund_remarks`) so the payment can be booked, inside the
booking window as always. A refund armed by any other path carries its own remarks, is not cleared, and stays final. A refund the gateway
already processed is never undone. `FailedRefundRemarks` must not be reused by another path and must not contain a single quote (it is
embedded in SQL).
**Not changed:** `FindRefundStreamCandidates` still selects SUCCESS and PENDING only; it has no live caller (the refund routes are
commented out and the PG side reads the table itself).
Files: `repo/postgres/payment_transaction_repo.go` (`FailedRefundRemarks`, `failedStreamMarker`, `setFailedStreamFields`,
`clearFailedStreamFields`).
**Backfill for existing FAILED rows:**
```sql
UPDATE customer_core.payment_transaction
SET service_rendered_status = COALESCE(service_rendered_status, FALSE),
    service_rendered_state = COALESCE(service_rendered_state, 'NOT_RENDERED'),
    service_rendered_amount = COALESCE(service_rendered_amount, 0),
    service_rendered_at = COALESCE(service_rendered_at, NOW()),
    is_refund_eligible = COALESCE(is_refund_eligible, FALSE),
    eligible_refund_amount = COALESCE(eligible_refund_amount, 0),
    remaining_refundable_amount = COALESCE(remaining_refundable_amount, 0),
    refund_amount = COALESCE(refund_amount, 0),
    reference_number = COALESCE(reference_number, bank_transaction_id, '0')
WHERE final_status = 'FAILED' AND indent_status <> 'FAILED';
```
Files: `repo/postgres/payment_transaction_repo.go` (`UpdateFromCallback`, `setFailedStreamFields`, `clearFailedStreamFields`).
SQL behaviour checked on a scratch Postgres built from the table DDL; the Go is not compiled here — run
`go build ./... && go test ./activities/... ./repo/... ./handler/...` before merging.

### 10a-exhaust. Authorize attempt limit, automatic refund, duplicate-key hold (2026-11-07)
**Attempt limit.** `pmtgw.authorize.maxattempts` (default 6) counts attempts IMS actually answered. When the limit is reached
(or a row already at the limit is picked up again) IMS is not called again; `MarkAuthorizeExhausted` arms the refund in ONE update:
`authorize_status=FAILED`, `service_rendered_status=FALSE`, state `NOT_RENDERED` (FULL refund) or `PARTIAL` when some items were booked
(refund = collected - sum of booked `total_payable`), `is_refund_eligible=TRUE`, `streamed_to_pg_at=NULL`. The activity then returns a
non-retryable error. A refund-armed row is never claimed again (`ClaimAuthorize`).
**Not refunded automatically:** transport failures (booking state unknown); a booked amount that cannot be computed; booked items that
already cover the whole payment. These are logged for manual reconciliation.
**Already paid or reserved (observed on dev, 2026-11-07).** A second authorize for a booked payment returns HTTP **400** with
`data.items[].status_code = 409` and "Policy coverage is already paid or reserved by transaction N" (N = the IMS transaction that holds
it). `alreadyBookedBody` reads the 409 from the body; optional `beimscollections.authorize.duplicate.status` also matches an HTTP status.
On that answer the attempt counter is NOT advanced and `authorize_response.needs_reconciliation` is set; `ClaimAuthorize` refuses the row
until a person checks whether transaction N belongs to this payment's `net_banking_ref` (then it IS booked: record it) or to someone else
(then arm the refund). Never refund automatically on a 409: the payment may be booked.
**Stream.** `FindRefundStreamCandidates` now requires `indent_id IS NOT NULL`.
**Definitive rejection (422/400).** `pmtgw.authorize.refundonreject` (true in the shipped configs). An HTTP 400 or 422 with no per-item 409
means IMS refused the request itself: nothing was booked and the same request can never succeed. Retries stop at once and the refund is armed
(FULL, or PARTIAL for what is not booked) with the remark "rejected by beimscollections". Not definitive, so not refunded: 401/403, 404, 408/429,
any 5xx, transport errors. The rejection text is logged at error level: a spike means our payload or IMS changed, not that customers failed;
set the switch to false to fall back to the attempt limit while it is fixed. A refund is never armed when an earlier request got no answer
(`transport_failures > 0`) and the status lookup is off, because that request may have been booked; the row is logged for manual reconciliation.
**net_banking_ref.** Every authorize item carries `net_banking_ref = <transaction_id>-<indent_id>` (e.g. `PMUAUOWJ7M54Q-uoo9b6qSvAIv3W5Y9bg2`),
built by `netBankingRef` (`activities/payment_authorize.go`). Collections stores it as varchar(50), so a longer value is refused before the call
(13 + 1 + 20 = 34 today). The status lookup uses the same value and nothing else. It used to fall back to the bare indent id for payments
authorized before this change; removed 2026-11-12, those payments are out of scope. Collections reports must now match on the pair, not the indent id alone.
**Per-item refusals (2026-11-10).** beimscollections can answer HTTP 2xx and refuse items one by one (`status_code` inside each item),
so the HTTP-status rule above never saw them and every such refusal was retried to the attempt limit. Found in UAT: a first premium sent
without `issue_ho_id` got item status 400 ("issue_ho_id must be a positive integer for CP authorize") six times before the refund was armed
(`PTEST00000031`); unknown policies got item status 404 the same way. `itemRefusals` (`activities/payment_authorize.go`) now classifies the
items still not booked after an answer: any item 409 -> the duplicate path (status lookup, else `needs_reconciliation` hold); every unbooked
item answered with a status in `pmtgw.authorize.rejectstatuses` (default and shipped value `"400,422"`) -> refund armed at once with
"rejected by beimscollections" when `refundonreject` is true (items already booked are kept, the rest is refunded); anything else (a 404, a 5xx, an item with no answer, a mix with
one of those) -> the ordinary attempt limit. **DECISION 2026-11-12:** a 404 ("Policy ... not found") is retried up to `maxattempts` (6) times and
only then refunded; it is not in the list. (It was briefly made final the same day and reverted.) Adding 404 to the config value makes it
refund after one answer. 409 can never be put in the list.
Files: `activities/payment_authorize.go` (`itemRefusals`, `itemStatusCode`, `parseRejectStatuses`), `activities/payment_activities.go`
(`rejectStatuses`, the per-item branch), `activities/payment_item_refusals_test.go`, `configs/config.*.yaml`.
**Booking window.** A payment is booked only within `pmtgw.authorize.bookingwindow` (5m in the shipped configs, default 5m when unset)
of `indent_created_at` (the row's `created_at` when the indent was never created). `AuthorizeCollectionActivity` checks it after the status
lookup and before sending anything: past the window with items still outstanding it calls `exhaustAuthorize`, so the refund is armed (FULL, or
PARTIAL for what is not booked) and nothing is sent to beimscollections, whichever path got there (callback, customer status check, retry, sweep).
A late SUCCESS is therefore refunded, never booked late. **DECISION 2026-11-12 (supersedes 15 minutes):** 5 minutes = the PMTGW indent life,
just above how long the customer's screen watches the payment (first premium: 30s + 5 x 30s, about 3 minutes, `PaymentOptionsController.js`;
renewal, loan and guest: 20s + 15 x 15s, about 4 minutes, `useSbiEpayPayment.js`). The backend now stops booking about when the screen stops
waiting, so the customer is never left on a timeout message while a booking or refund still happens behind it. **Trade-off:** a payment the bank
completes in the last minute of the indent, whose callback arrives after the 5 minutes, is refunded and the customer pays again; the old 15 minutes
booked it. If that proves common, raise `bookingwindow` (and the screen's polling with it); they are one pair. `reconcile.pendingarmafter` (20m) is
now much later than the window and can be shortened. The same manual-hold rules apply
(an earlier unanswered request with the lookup off is not refunded automatically). The frontend resume flow (`useResumedPayment`, stash kept 24h)
must treat a payment past the window as refunded, not "retry the authorise" (open frontend item).
**Collections status lookup.** `GET {beimscollections}/v1/collections/status?net_banking_ref=<transaction_id>-<indent_id>` returns `data.found`, `total_collected`
and the collections (status, transaction id/ref, policy number, collection type, `total_payable`, receipt number/id). Behind
`beimscollections.status.enabled` (default false; turn on where the endpoint exists). When on: (1) before sending, retrying or refunding a
payment an earlier request may have reached (`attempts > 0` or `transport_failures > 0`), IMS is asked what it holds; COMPLETED collections
are matched to our items by `total_payable` (and policy number / collection type when both sides have one) and recorded as booked with their
receipt data, so only the missing items are sent; (2) on a 409 the same lookup decides: our booking found -> authorize DONE, otherwise
`needs_reconciliation`; (3) collections adding up to MORE than the amount collected -> `needs_reconciliation`. A lookup that fails or has no
`data.found` leaves the state unknown: nothing is sent and nothing is refunded.
**Open:** a 5xx answer still advances the attempt (new key); it should reuse the key like a transport failure (needs the existing test
`TestFailureKeepsBodyAndRecordedItems` changed). Files: `repo/postgres/payment_transaction_repo.go`, `activities/payment_activities.go`,
`core/dto/payment_transaction.go`, `configs/config.*.yaml`. Not compiled: run `go build ./... && go test ./activities/... ./repo/... ./core/dto/...`.

### 10a-sweep. Reconciliation sweep (2026-11-10)
**Why:** callbacks have never arrived in production, so nothing moves a payment forward when the customer does not return: old PENDING
payments stay PENDING and an unbooked SUCCESS is retried only when someone polls status-check.
**What:** `PaymentReconcileWorkflow`, a Temporal CRON workflow (`pmtgw-reconcile-workflow-<task queue>`, one per service because the namespace is shared; it handles only payments of this service's `pmtgw.applicationid`), OFF unless `pmtgw.reconcile.enabled`. Each run:
1. *PENDING* payments (NULL/PENDING `final_status`, indent id present, not refund-armed, older than `pendingminage`), oldest first, up to
   `batchlimit`: a live status check, spaced by `mincheckgap`, at most `maxchecks` routine checks (a payment past `pendingarmafter` gets one per
   gap), paced `checkpace` apart. Counts come from `payment_gateway_api_log` (STATUS_CHECK, OUTBOUND), not from memory or a new column.
   SUCCESS -> `PaymentAuthorizeWorkflow` (same workflow id as the callback/status-check paths). FAILED -> stored by the check. Not SUCCESS or
   FAILED (including a check that got no answer) and older than `pendingarmafter` -> `ArmRefundUnpaid`: not rendered, FULL refund of the indent amount, placeholder '0' references,
   `streamed_to_pg_at` cleared. The gateway refunds only if it received the money. Armed is final for that indent: `ClaimAuthorize` refuses it,
   so a payment completed late is refunded, never booked.
2. *Unbooked SUCCESS* (not authorized, no armed refund, not `needs_reconciliation`, older than `successminage`, claimable): handed to
   `PaymentAuthorizeWorkflow`, which does its own lookup, attempt limit, 409 and 422 handling.
**Safety:** a payment that settled meanwhile is skipped by the SQL guard; one bad payment never stops the run. (Until 2026-11-12 a failed
status check also never armed a refund; see the DECISION below.) `pmtgw.reconcile.autorefund=false` (default) is a dry run: it checks and re-drives but only logs
"DRY RUN would arm refund". Turn it on after reading the dry-run log.
**DECISION 2026-11-12 (supersedes "armed only after a clean live answer"):** a PENDING payment is armed once it is `pendingarmafter` old, whether
or not the live check answered. Two facts make this safe: the PG team refunds a row only if the money was actually received (so arming a payment
that was never paid does nothing), and the booking window is 5 minutes (so a payment past `pendingarmafter` could never be booked anyway). The
earlier worry, that an unreachable PMTGW would "refund everyone", no longer holds for that reason. The live check still runs, so a SUCCESS or FAILED
answer is stored as such. **Timings (shipped configs, were 10m/10m/20m/10m):** `interval` 5m, `pendingminage` 5m (the window), `pendingarmafter` 10m
(window + 5m for a late callback), `mincheckgap` 5m. A payment is therefore armed 10-15 minutes after its indent, not 20-30.
**DECISION 2026-11-13 (collections check before arming):** once the indent's time has elapsed and the payment is still PENDING, `ArmUnpaidRefundActivity`
first asks beimscollections what it holds for `<transaction_id>-<indent_id>` (when `beimscollections.status.enabled`) and marks the row NOT_RENDERED with a
FULL refund only if nothing is held (`found:false`). A lookup that fails arms nothing and the next sweep tries again; a booking found for a still-PENDING row is
not refunded and is logged for manual reconciliation. With the lookup switched off the sweep arms as before. The dry run still logs "would arm" without
calling collections.
**Note:** settings are fixed when the workflow is first started; changing them needs the running `pmtgw-reconcile-workflow` terminated.

**DECISION 2026-11-13 (the callback does not book):** `Callback` stores the result and returns the ACK only; it no longer starts `PaymentAuthorizeWorkflow`
and no longer depends on beimscollections. `CheckStatus` reads `final_status` from the row and, when it is SUCCESS and not yet booked, starts the booking
(`ensureAuthorized`); the sweep re-drives unbooked SUCCESS rows. Trade-offs: a customer who closes the page right after paying is not polled, and the sweep
usually runs after the 5-minute booking window, so that payment is refunded instead of booked; the status check trusts the callback-stored `final_status`,
so the shared secret remains the only protection against a forged SUCCESS.
Files: `workflows/payment_reconcile_workflow.go`, `activities/payment_reconcile_activities.go` (`planPending`),
`repo/postgres/payment_reconcile_repo.go`, `bootstrap/payment_reconcile_bootstrap.go`, `bootstrap/bootstrapper.go`, `configs/config.*.yaml`.
Not compiled: run `go build ./... && go test ./activities/...`.

## 11. Rollout checklist

- [ ] Resolve the `/becrm/crm` vs `/becrmpliportal` route-prefix question (§0).
- [ ] Confirm the checkout-redirect encryption secret/algorithm with the PG team (§8).
- [ ] Add `authorize_status`/`authorized_at`/`authorize_response` columns (§9) — small follow-up migration.
- [ ] Dry-run migration `032` against a real Postgres (no docker/psql available in this environment to verify beyond parenthesis-balance and pattern-matching against `030`/`031`).
- [ ] Wire `FxRepo`/`FxActivities`/`FxWorkflows` registrations in `bootstrap/bootstrapper.go`.
- [ ] Load-test the `sbiepay-status-check` endpoint against the frontend's actual polling cadence to confirm it's cheap now that it's DB-backed.
- [ ] Scope Kafka streaming once PG team shares topic/broker details (§10).

## Change log — 2026-10-03

- **Indent row update by primary key.** `MarkCreated` and `MarkCreateFailed` now take the row `id` returned by `InsertInitiated` and update `WHERE id = ?`. They previously used `WHERE transaction_id = ?`; `transaction_id` is not unique, so a re-posted or retried transaction ID left several rows and one update wrote the same `indent_id` onto all of them, failing `uk_payment_txn_indent` with SQLSTATE 23505. Decision: key by `id` rather than add a unique index on `transaction_id`, so the existing "retry leaves several INITIATED rows" behaviour (see the note at the end of migration 041) is not changed.
- **DB failure after a successful indent is non-retryable.** If PMTGW issued the indent but `MarkCreated` fails, `CreateIndentActivity` returns `IndentRecordError` (non-retryable) with the indent id in the message. Retrying inserted another INITIATED row and called PMTGW again, which answered `duplicate Transaction ID` and hid the real cause. The orphaned indent must be reconciled from the log line "PMTGW indent ... issued for ... but the DB write failed".
- **Outbound timeouts.** `pmtgw.timeout` and `beimscollections.timeout` are 30s in every `configs/config*.yaml` (were 15s). Activity limits: indent 45s, authorize 60s, so Temporal does not cancel a call that the HTTP client is still waiting on.


### 10a-indentvalidate. A payment that cannot be booked is refused before the indent (2026-11-12)
**Problem.** The collection items were built only after PMTGW confirmed the money (`AuthorizeCollectionActivity`).
A missing proposal number, a missing `issue_ho_id`, totals that did not match, or a malformed item was therefore found
after the customer had paid, and the only way out was a refund.

**Change.** `CreateIndent` (`handler/payment.go`) calls `activities.ValidateAuthorizeInputs` before the workflow starts.
It runs `buildAuthorizeItems` itself, with a 20-character placeholder indent id (the real one does not exist yet), so the
two can never disagree, and adds one rule `buildAuthorizeItems` leaves to beimscollections: every CP item needs a positive
`issue_ho_id` (item, else `app_params.issue_ho_id`). A failure is HTTP 400 "This payment cannot be started: <reason>";
no row, no indent. A `transaction_id` that would push `net_banking_ref` past 50 characters is refused here too.
`pmtgw.authorize.skipindentvalidation` (default false) turns the check off.

**Mobile number (2026-11-13).** The same check requires `app_params.mobile_number` to be a valid Indian mobile number
(10 digits starting 6-9; `+91`, a leading 0, spaces and dashes are accepted). Otherwise HTTP 400 "This payment cannot be started:
a valid 10-digit mobile_number is required in app_params ...". The number is stored in plain 10-digit form (`normalizeMobile`),
so the refund stream's `mobile_number` never carries `+91` or spaces. The frontend applies the same rule before the indent
(`src/lib/mobile-number.js`); this is the backstop for any other caller. The `/ap` and `/cg` routes share the handler, so those
callers must send the number too.

**Kept as the last resort.** If items still cannot be built after payment (an older row, or the check switched off),
`AuthorizeCollectionActivity` now arms a FULL refund at once when `refundonreject` is true, with the remark
"Collection could not be booked (collection items cannot be built: ...)". No attempt or transport failure is counted:
nothing was sent.

**404.** A per-item 404 "Policy ... not found" is retried up to `maxattempts` (6) and only then refunded (DECISION 2026-11-12).
The bare-indent-id fallback of the status lookup was removed; payments from before the combined `net_banking_ref` are out of scope.

Files: `activities/payment_indent_validate.go` (+ `_test.go`), `handler/payment.go`, `activities/payment_activities.go`,
`configs/config.yaml`. Frontend half: `plicustomerportal-frontend/docs/PMTGW_Frontend_Implementation.md`
"No payment starts without an `issue_ho_id`".

### beimscollections 401 — x-user-id (2026-12-09)

**x-user-id on the authorize call (2026-12-09).** The cause of the 401 on `sbiepay-status-check` -> authorize. beimscollections
enforces the x-user-id check (API Security SOP 3: `auth.userIdCheck`) and declares **`created_by`** as the user id of
`POST /v1/collections/authorize`: the header must equal the body's `created_by` (401 when the header is missing, 403 when it differs).
Our own `userIdCheck: false` says nothing about beimscollections. `AuthorizeCollectionActivity` runs in a Temporal worker, so the
context had no `x-user-id` and the best-effort `forwardUserID` sent nothing.
**Change (follows the SOP, step 4):** before each call the activity puts that item's `created_by` on the context under
`constants.RequestUserIDContextKey` (`withRequestUserID`), and `CollectionsClient.AuthorizeItems` reads it from the context, sets it as
`x-user-id`, and **returns an error without calling** when it is missing, exactly as the SOP's `net/http` example does. Per item,
because each item is its own request and the header must equal that request's `created_by`. Every item already carries `created_by`
(`normalizeAndValidateAuthorizeItem` requires it), so nothing is added to the body.
**Decisions / history:** (1) an earlier version believed the declared field was `user_id`, added a `user_id` to every item from
`txn.UserID` and used it for the header; the beimscollections team confirmed it is `created_by`, so that was removed. (2) An earlier
version fell back to the body inside the client when the context was empty; dropped, because the SOP puts the value on the context and
refuses otherwise. (3) A bearer token for `CollectionsClient` was tried and removed: it is not part of this SOP. `GetCollectionStatus`
is a GET (never checked) and stays best-effort.
Files: `activities/payment_authorize.go` (`withRequestUserID`), `activities/payment_activities.go`, `client/collections_client.go`,
`client/userid_forward.go` (unchanged logic), tests `client/collections_userid_test.go`, `activities/payment_authorize_test.go`
(`TestWithRequestUserID`, `TestBuildItems_HeaderIDFromCreatedBy`).
Not compiled: run `go build ./... && go test ./client/... ./activities/...`.
