# PMTGW Backend Implementation — new service, application_id 27 + 28

Target: a **new Go service**, separate repo and database, serving two
applications through one deployment.

Reference implementation: `crm-pliportal-backend` (customer-service),
application_id 26. Everything here is either lifted from that working
integration or is a correction to it — the corrections are marked
**LEARNED**, and each one cost a debugging session, so do not re-derive them.

Source of truth for the bank's contract: `PG_Integration_Document`
(§1 Indent Creation, §2 Checkout, §3 Status Check, §4 Callback,
§5 Service Rendered streaming, §7 Refund stream columns).

**In scope:** SBIEPAY redirect + §5/§7 refund streaming.
**Out of scope:** SBIDQR, SBIPOS. The schema and enums below still admit them
so adding one later is config, not a migration.

---

## 0. Credentials

| application_id | X-API-Key |
| --- | --- |
| 27 | `Yxh5640OPLaSjhurvkdyhF` |
| 28 | `Yxh5640OPLaSjhurvkdyhE` |

These are **secrets**. They belong in the secret store, not in
`config.yaml`, not in the repo, not in a log line. The two differ only in the
final character (`F` / `E`) — a copy-paste slip between them is invisible on
inspection and routes real money to the wrong merchant account, so never write
them adjacently in a file a human edits by hand, and assert on the last
character in a startup log (`apikey ...F` / `...E`) rather than trusting the eye.

Endpoints:

```
Test  https://test.cept.gov.in/besbi/v1/payments
Prod  https://app.indiapost.gov.in/besbi/v1/payments
Checkout (test)  https://test.cept.gov.in/pmtgw/unified
Checkout (prod)  https://app.indiapost.gov.in/pmtgw/unified
```

---

## 1. Tenancy — the part to get right first

One service, two merchant identities. `application_id` decides **whose bank
account the money lands in**, so it is an authorisation decision, not a request
parameter.

### 1.1 The rule

> `application_id` is **derived from the authenticated caller**. It is never
> read from the request body.

If the client sends `application_id`, either ignore it or reject the request
when it disagrees with the caller's binding. Do not "default" it — the
reference implementation does `if req.ApplicationID == 0 { req.ApplicationID =
cfg.GetInt("pmtgw.applicationid") }`, which is safe only because that service
has exactly one tenant. Copying that line into a two-tenant service creates a
hole: frontend 27 sends `application_id: 28` and collects into 28's account,
with 28's API key, against 28's reconciliation.

### 1.2 Shape

Resolve tenant once, at the edge, into the request context:

```go
// TenantResolver maps an authenticated caller onto the application it is
// allowed to transact as. The mapping lives in config; the caller identity
// comes from whatever your auth middleware already establishes (JWT claim,
// mTLS CN, API-consumer id from the gateway).
type Tenant struct {
    ApplicationID int64
    APIKey        string // PMTGW X-API-Key
    CallbackSecret string
    TxnPrefix     string // see §3.3
}

func (r *TenantResolver) FromContext(ctx context.Context) (*Tenant, error)
```

Every handler below takes its `application_id` from `FromContext`, and the
outbound PMTGW call takes its `X-API-Key` from the same `Tenant`. The two can
then never disagree — which is the actual failure mode worth preventing:
app 27's id sent with app 28's key is rejected by the bank, but app 28's id
with app 28's key from app 27's frontend is *accepted*, and nobody notices
until reconciliation.

**Fail closed.** An unresolvable caller is a 401. An unknown
`application_id` is a 403. Never fall back to a default tenant.

### 1.3 Config

```yaml
pmtgw:
  baseurl: https://test.cept.gov.in/besbi/v1/payments
  checkouturl: https://test.cept.gov.in/pmtgw/unified
  timeout: 30s
  staleafter: 6m          # §5.2
  applications:
    "27":
      apikey: ${PMTGW_APIKEY_27}          # secret store
      callbacksecret: ${PMTGW_CBSECRET_27}
      txnprefix: A
    "28":
      apikey: ${PMTGW_APIKEY_28}
      callbacksecret: ${PMTGW_CBSECRET_28}
      txnprefix: B
  callers:                 # caller identity -> application_id
    portal-27: 27
    portal-28: 28
```

`baseurl` and `checkouturl` are shared; only credentials are per-tenant.

**Validate at startup**, not on first payment: every configured application
has a non-empty API key and callback secret, every caller maps to a configured
application, and no two applications share an API key. A missing key
discovered at 2am during a live collection is a much worse way to learn.

---

## 2. Database

One migration, full table. The reference implementation reached this shape
across three migrations (032 → 033 → 041); you start at the end state.

Schema name below is `payments` — substitute your service's schema.

```sql
BEGIN;

CREATE TABLE IF NOT EXISTS payments.payment_transaction (
    id                            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,

    -- §1 Indent Creation request
    application_id                BIGINT       NOT NULL,
    transaction_id                VARCHAR(30)  NOT NULL,
    transaction_note              VARCHAR(255) NOT NULL,
    facility_id                   VARCHAR(50)  NOT NULL,
    user_id                       VARCHAR(50)  NOT NULL,
    gw_pincode                    VARCHAR(6),
    gw_counter_number             VARCHAR(5),
    gw_shift_number               VARCHAR(5),
    app_params                    JSONB        DEFAULT '{}',
    product_id                    VARCHAR(100) NOT NULL,
    account_head                  JSONB        DEFAULT '{}',
    gstbreakup                    VARCHAR(255),
    authtype                      VARCHAR(20)
        CHECK (authtype IS NULL OR authtype IN ('CUSTOM','PASSWORD','BIOMETRIC','OTP')),
    platform                      VARCHAR(20)  NOT NULL
        CHECK (platform IN ('INTERNAL','EXTERNAL','MOBILE','WEB','KIOSK')),
    network_address               INET,
    gateway                       VARCHAR(20)  NOT NULL
        CHECK (gateway IN ('SBIEPAY','SBIPOS','SBIDQR')),
    payment_channel               VARCHAR(20)  NOT NULL
        CHECK (payment_channel IN ('UPI','CARD','NB','NETBANKING','NEFT','ALL')),
    payment_mode                  VARCHAR(20)  NOT NULL
        CHECK (payment_mode IN ('BQR','UPI','UPIN','CC','DC','NB','NEFT','DQR','ALL')),

    -- §1 Indent Creation response
    indent_id                     VARCHAR(30),
    indent_amount                 NUMERIC(14,2) NOT NULL CHECK (indent_amount > 0),
    indent_status                 VARCHAR(20)   NOT NULL DEFAULT 'INITIATED'
        CHECK (indent_status IN ('INITIATED','CREATED','SIGNED_QR_GENERATED','FAILED')),
    indent_created_at             TIMESTAMPTZ,
    qr_string                     TEXT,              -- DQR only; unused for now
    failure_reason                VARCHAR(255),

    -- §3 Status Check / §4 Callback
    transaction_processed_amount  NUMERIC(14,2),
    currency                      VARCHAR(3) DEFAULT 'INR',
    indent_status_details         VARCHAR(20),
    interim_status                VARCHAR(20),
    final_status                  VARCHAR(20)
        CHECK (final_status IS NULL OR final_status IN ('SUCCESS','FAILED','PENDING')),
    sub_status                    VARCHAR(50),
    status_description            VARCHAR(255),
    rrn                           VARCHAR(20),       -- see LEARNED below
    arn                           VARCHAR(23),
    bank_transaction_id           VARCHAR(50),
    cin                           VARCHAR(20),
    reference_number              TEXT,
    transaction_processed_at      TIMESTAMPTZ,
    indent_updated_at             TIMESTAMPTZ,

    -- §4 Callback acknowledgement
    callback_received_at          TIMESTAMPTZ,
    callback_ack_status           VARCHAR(10)
        CHECK (callback_ack_status IS NULL OR callback_ack_status = 'ACK'),
    callback_ack_time             TIMESTAMPTZ,

    -- §5 Service rendered streaming
    service_rendered_status       BOOLEAN,
    service_rendered_at           TIMESTAMPTZ,
    streamed_to_pg_at             TIMESTAMPTZ,

    -- §7 Refund stream
    mobile_number                 VARCHAR(15),
    email_id                      VARCHAR(255),
    service_rendered_state        VARCHAR(12)
        CHECK (service_rendered_state IS NULL
               OR service_rendered_state IN ('RENDERED','NOT_RENDERED','PARTIAL')),
    service_rendered_amount       NUMERIC(18,2) CHECK (service_rendered_amount IS NULL OR service_rendered_amount >= 0),
    eligible_refund_amount        NUMERIC(18,2) CHECK (eligible_refund_amount IS NULL OR eligible_refund_amount >= 0),
    previously_refunded_amount    NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (previously_refunded_amount >= 0),
    remaining_refundable_amount   NUMERIC(18,2) CHECK (remaining_refundable_amount IS NULL OR remaining_refundable_amount >= 0),
    is_refund_eligible            BOOLEAN,
    refund_type                   VARCHAR(10) CHECK (refund_type IS NULL OR refund_type IN ('FULL','PARTIAL')),
    refund_amount                 NUMERIC(18,2) CHECK (refund_amount IS NULL OR refund_amount >= 0),
    refund_remarks                TEXT,
    is_refund_processed           BOOLEAN,          -- written back by PG
    refund_processed_at           TIMESTAMPTZ,      -- written back by PG
    is_subsequent_refund_eligible BOOLEAN,
    subsequent_refund_type        VARCHAR(10) CHECK (subsequent_refund_type IS NULL OR subsequent_refund_type = 'PARTIAL'),
    subsequent_refund_amount      NUMERIC(18,2) CHECK (subsequent_refund_amount IS NULL OR subsequent_refund_amount >= 0),
    subsequent_refund_remarks     TEXT,
    is_subsequent_refund_processed BOOLEAN,         -- written back by PG
    subsequent_refund_processed_at TIMESTAMPTZ,     -- written back by PG

    -- Idempotency for the post-SUCCESS side effect (§6)
    authorize_status              VARCHAR(20)
        CHECK (authorize_status IS NULL OR authorize_status IN ('IN_PROGRESS','DONE','FAILED')),
    authorized_at                 TIMESTAMPTZ,
    authorize_response            JSONB,

    created_at                    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at                    TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT uk_payment_txn_indent UNIQUE (transaction_id, indent_id)
);

CREATE TABLE IF NOT EXISTS payments.payment_gateway_api_log (
    id               BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    application_id   BIGINT,
    transaction_id   VARCHAR(30),
    indent_id        VARCHAR(30),
    api_name         VARCHAR(30) NOT NULL CHECK (api_name IN ('INDENT_CREATE','STATUS_CHECK','CALLBACK')),
    direction        VARCHAR(10) NOT NULL CHECK (direction IN ('OUTBOUND','INBOUND')),
    http_status      INTEGER,
    request_payload  JSONB,
    response_payload JSONB,
    error_message    TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_payment_txn_transaction_id ON payments.payment_transaction (transaction_id);
CREATE UNIQUE INDEX IF NOT EXISTS uq_payment_txn_indent_id ON payments.payment_transaction (indent_id) WHERE indent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_payment_txn_application_id ON payments.payment_transaction (application_id);
CREATE INDEX IF NOT EXISTS idx_payment_txn_final_status ON payments.payment_transaction (final_status);
CREATE INDEX IF NOT EXISTS idx_payment_txn_indent_status ON payments.payment_transaction (indent_status) WHERE indent_status IN ('INITIATED','FAILED');
CREATE INDEX IF NOT EXISTS idx_payment_txn_refund_candidates ON payments.payment_transaction (final_status, service_rendered_status)
    WHERE final_status = 'SUCCESS' AND service_rendered_status = FALSE;
CREATE INDEX IF NOT EXISTS idx_payment_txn_refund_pending ON payments.payment_transaction (final_status, is_refund_eligible)
    WHERE final_status = 'SUCCESS' AND is_refund_eligible = TRUE AND is_refund_processed IS NOT TRUE;
CREATE INDEX IF NOT EXISTS idx_payment_txn_unstreamed ON payments.payment_transaction (service_rendered_status)
    WHERE streamed_to_pg_at IS NULL AND service_rendered_status IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_payment_txn_created_at ON payments.payment_transaction (created_at);

COMMIT;
```

### Notes that are not obvious

**`rrn VARCHAR(20)`, not 12.** §3 documents RRN as max 12; §7's own streaming
DDL declares `varchar(20)`. Take the wider one — a long RRN arriving on a
callback against a `VARCHAR(12)` column fails the update and you lose the
payment's final status.

**`previously_refunded_amount NOT NULL DEFAULT 0`** — so arithmetic against it
never yields NULL. Every other refund amount is nullable, because
"not yet assessed" and "assessed as zero" are different facts.

**`service_rendered_state` alongside the boolean.** §5 gives a boolean,
§7 gives a 3-valued state including `PARTIAL`. The boolean cannot express
PARTIAL, and PARTIAL is exactly what drives a partial refund. Keep both and
write them together, always deriving the boolean:
`RENDERED → true`, `NOT_RENDERED → false`, **`PARTIAL → false`** (a partially
served customer is refund-eligible). A row where the two disagree refunds the
wrong people.

**`uk_payment_txn_indent` does not constrain pre-create rows.** `indent_id` is
NULL until the bank answers, and `UNIQUE` ignores NULLs, so a retried create
can leave several `INITIATED` rows for one `transaction_id`. The partial
unique index covers the post-create case. If your callers generate a fresh
`transaction_id` per attempt (they should — see §3.3), add
`CREATE UNIQUE INDEX CONCURRENTLY ... (transaction_id) WHERE indent_id IS NULL`
so a reuse fails loudly. Run it outside the migration transaction.

---

## 3. Indent creation (§1)

### 3.1 Order of operations

```
INSERT row (indent_status = INITIATED)   <-- BEFORE the outbound call
  -> POST {baseurl}/indent/unified with X-API-Key for this tenant
     -> 201: UPDATE indent_status = CREATED, indent_id, indent_created_at
     -> error/timeout/non-201: UPDATE indent_status = FAILED, failure_reason
```

Insert first. A call that times out mid-flight may still have created an
indent at the bank; if you only write on success, that payment exists for the
customer and not for you. An `INITIATED` row older than a few minutes is a
reconciliation candidate — that is what
`idx_payment_txn_indent_status` is for.

### 3.2 The outbound payload

```json
{
  "application_id": 27,
  "transaction_id": "A MU0SZI1URUXS",
  "transaction_note": "<shown on the bank's checkout page>",
  "facility_id": "17102077",
  "user_id": "100000001",
  "product_id": "101",
  "account_head": {},
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI",
  "pincode": "560001"
}
```

**LEARNED — `network_address` must be present.** PMTGW stores NULL when it is
omitted, and its own indent-detail lookup then fails with
`cannot scan NULL into *string` when the customer opens the checkout page —
a 500 the customer sees, minutes after your API returned 201. Send a real
client IP. Never send `""`.

**LEARNED — strip `app_params` before the outbound call.** The bank binds
`app_params` as `map[string]string` *and* validates every value as numeric.
A raw JSON number gives `400 Binding error: Malformed request`; a non-numeric
string gives `422 invalid value 'PLI' for app param key 'policy_type': must be
numeric`. You cannot satisfy this with meaningful context.

`app_params` is Optional (§1) and the bank never echoes it back — §3's
`indent_details` has no such field — so sending nothing costs nothing.
**Persist the full map on your own row first**, then send the request without
it. That is where your post-payment context lives:

```go
pgReq := req
pgReq.AppParams = nil          // after InsertInitiated has stored the full map
resp, err := client.CreateIndent(ctx, pgReq, tenant.APIKey)
```

Do not "filter to the numeric-valued subset" instead. The subset is only the
ids you already hold on your own row, so filtering adds a rule to keep correct
for no gain.

**Contact details ride in `app_params`.** `mobile_number` and `email_id` are
not PMTGW fields; the frontend puts them in `app_params`, and indent creation
lifts them onto `payment_transaction` before the strip above. This is how §7's
refund SMS reaches the customer. Capture them at payment time, not at refund
time — a refund raised weeks later must go to the number that was current for
*this* payment.

**LEARNED — sanitise `mobile_number` before the insert.** The column is
`VARCHAR(15)` and the insert happens *before* the bank call, so an
over-length value does not degrade the refund path — it fails the insert and
**the customer cannot pay at all**. Strip non-digits, accept 10–15 digits,
otherwise store NULL. Same for `email_id` against `VARCHAR(255)`.

### 3.3 transaction_id

Client-generated, max 30 chars, and it becomes your idempotency key, so give
it structure:

```
<tenant prefix><base36(epoch millis)><4 random base36>     e.g. AMU0SZI1URUXS
     1              8                      4               = 13 chars
```

The tenant prefix (`A` for 27, `B` for 28) matters because the unique
constraint and any workflow/job id keyed on `transaction_id` are **global
across tenants**, not per-application. Without it, two applications share one
id space for no reason.

`base36(Date.now())` is 8 characters from 1972 to 2059, so the width is
stable. Collisions need the same millisecond *and* the same 4 random
characters (1 in 1,679,616) — unreachable at human pace, **not** safe for bulk
generation in a loop. If you ever seed or batch, widen the random segment.

Do not encode the business reference in the id. It travels in
`transaction_note` (which the bank displays on its checkout page) and in
`app_params`. The reference implementation tried it and got it wrong —
it sliced the *first* N characters of the reference, preserving the part that
never varies and discarding the part that does, so two different proposals
produced the same base.

---

## 4. Checkout (§2)

Your service does not perform this step — the frontend does — but you own the
contract, so it is documented here too. See the frontend doc §3.

Encrypt the `indent_id` and navigate to
`{checkouturl}/<encrypted-indent-id>`.

**LEARNED — it is a GET you navigate to, not a form POST.** Posting to that
URL with the value repeated in an `encData` body field returns **500 every
time**. Proven by opening the same unused indent twice: POST → 500, then a
plain GET on that still-unused indent rendered the checkout page. `encData`
was never in the integration document; it is a leftover from an older SBI ePay
integration.

**LEARNED — the encryption is Cryptr + a PG-issued secret.** AES-256-GCM,
key = `pbkdf2(secret, salt, 100000, 32, sha512)`, wire format
`hex(salt[64] ‖ iv[16] ‖ authTag[16] ‖ ciphertext)` — 232 hex characters for a
20-character indent id. This was doubted and the doubt was wrong: a URL built
that way rendered the bank's real checkout page. Ask the PG team for **your**
secret for 27 and 28; do not assume app 26's works.

An indent is **single-use and valid 5 minutes**. Never reuse or regenerate
one; create a fresh indent per collection attempt.

---

## 5. Status check (§3) — and the rule about polling

§4's Key Observations are explicit: the PMTGW Status Check API **must not be
polled**. It is for exceptions only — callback never arrived, network failure,
manual reconciliation, dispute.

But the frontend *must* poll something while the customer sits on a waiting
screen. Resolve this by making your own status endpoint DB-backed:

### 5.1 `POST /v1/payment/status-check`

Reads **your** `payment_transaction` row, kept current by the callback.
Cheap, safe to call every 30 seconds, never touches the bank.

Response shape — keep it identical to the bank's so the frontend's polling
code is the same one it would write against PMTGW directly:

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "transaction_id": "...",
    "indent_id": "...",
    "status": {
      "indent_status": "CREATED",
      "interim_status": "NA",
      "final_status": "SUCCESS",
      "sub_status": "AUTHORIZED",
      "status_description": "...",
      "rrn": "...", "arn": "...", "bank_transaction_id": "...", "cin": "..."
    },
    "failure_reason": ""
  }
}
```

### 5.2 The one exception

If the row is still `INITIATED` / has no `final_status` and is older than
`pmtgw.staleafter` (6m), fall through to **one** live
`check-transaction-status/unified` call and reconcile. Same threshold as the
reconciliation job, so this endpoint cannot be turned into de-facto polling of
the bank by a client that just keeps calling.

Success is `status_code 200` **and** `data.status.final_status == "SUCCESS"`.
Neither alone.

---

## 6. Callback (§4)

`POST /v1/payment/callback` — PMTGW → you. Each application gives the PG team
its own URL and shared secret.

### 6.1 Keep it thin

The integration document says so explicitly: persist and acknowledge, no heavy
App/DB logic. Concretely:

1. Resolve the tenant from `application_id` in the payload, and validate the
   **shared secret for that application**. A secret valid for 27 must not
   authenticate a callback claiming 28.
2. Persist: `final_status`, `sub_status`, `status_description`,
   `transaction_processed_amount`, `rrn`/`arn`/`bank_transaction_id`/`cin`,
   and `indent_status_details`, `interim_status`, `currency`,
   `reference_number`.
3. Return immediately:

```json
{ "callback_ack_status": "ACK", "callback_ack_time": "<timestamp>" }
```

4. **Then** start the post-success side effect (§6.3) without awaiting it.

### 6.2 Two details the reference implementation got wrong at first

**Store the bank's clocks, not yours.** §3 carries `transaction_processed_at`
and `indent_updated_at`. Stamping both with `NOW()` on receipt makes
reconciliation against the PG's records worthless, because both sides then
record *your* receive-time. Parse RFC3339 and `YYYY-MM-DD HH:MM:SS`; fall back
to `NOW()` only when the field is absent or unparseable.

**Preserve on absent.** Only overwrite a field the callback actually carried.
A redelivered, sparser callback must not blank out richer values an earlier
one stored. `final_status` is always present so it always writes; the optional
strings are conditional.

A redelivered callback for an already-SUCCESS row must be a safe no-op re-ACK.
Key on `(transaction_id, indent_id)`.

### 6.3 The post-SUCCESS side effect, and its idempotency guard

Whatever your application does on a confirmed payment — record the collection,
issue the thing that was bought — must fire **exactly once** across retries and
redelivered callbacks. Claim it with a conditional update before acting:

```sql
UPDATE payments.payment_transaction
   SET authorize_status = 'IN_PROGRESS'
 WHERE transaction_id = $1 AND indent_id = $2
   AND authorize_status IS NULL
RETURNING id;
```

No row returned → someone else holds or held the claim → skip. Then
`DONE` + `authorized_at` on success, `FAILED` on failure (which does not block
a later retry). Use `RETURNING id` rather than a rows-affected count so
"matched nothing" is distinguishable from "wrote successfully".

Do **not** also perform this action from the frontend. The reference
implementation used to, and it raced the backend's own call.

---

## 7. Service rendered and refunds (§5 / §7)

This is what arms an auto-refund. PMTGW streams and refunds rows where
`final_status = 'SUCCESS'` **and** `service_rendered_status = FALSE`. A
collection whose fulfilment is never recorded is never streamed and never
refunded — silently.

### 7.1 `POST /v1/payment/service-rendered`

```json
{ "transaction_id": "...", "indent_id": "...",
  "service_rendered_state": "PARTIAL",
  "service_rendered_amount": 2500,
  "reference_number": "...", "remarks": "..." }
```

- `state` is authoritative; derive the boolean from it (§2 note).
- **`PARTIAL` without `service_rendered_amount` is a 400.** Otherwise you fall
  through to treating the whole collection as refundable, which is not what
  "partially delivered" means — you over-refund.
- Compute the refundable amounts **in SQL from the row's own figures**, against
  what was actually processed, never from a number the caller passed:

```sql
eligible_refund_amount      = GREATEST(COALESCE(transaction_processed_amount, indent_amount) - $amt, 0),
remaining_refundable_amount = GREATEST(COALESCE(transaction_processed_amount, indent_amount) - $amt - previously_refunded_amount, 0)
```

**Who calls it.** Not a browser. The customer closes the tab after paying and
the flag never lands. Call it from your own fulfilment path — the code that
knows the thing was delivered or wasn't.

### 7.2 `POST /v1/payment/refund-assessment`

Your refund proposal. §7 permits **one proposal plus exactly one subsequent
attempt**, and the subsequent one can only be `PARTIAL`.

Guards, enforced in the `WHERE` clause:

```sql
-- first proposal
WHERE transaction_id = $1 AND indent_id = $2
  AND final_status = 'SUCCESS'
  AND is_refund_processed IS NOT TRUE

-- subsequent
WHERE transaction_id = $1 AND indent_id = $2
  AND final_status = 'SUCCESS'
  AND is_refund_processed = true
  AND is_subsequent_refund_processed IS NOT TRUE
```

**LEARNED — `IS NOT TRUE`, never `<> true`.** On a fresh row
`is_refund_processed` is NULL; `NULL <> true` evaluates to NULL and the row is
filtered out, so **every first-time refund proposal silently matches zero
rows**. If your query builder offers a `NotEq` helper it will emit `<> true` —
use a raw expression instead. This one is easy to write, impossible to spot by
reading, and only shows up as "refunds never work".

A guard that matches nothing is a **409**, not a 500 — the request was
well-formed, the transaction's state does not allow it. A 500 sends callers
into a retry loop over something that will never succeed.

`is_refund_processed` / `refund_processed_at` are marked "will be updated by PG
team" in §7. Do not invent a webhook shape for them; wait for their contract.
Expose an internal method so wiring it later is a route, not a redesign.

### 7.3 Streaming

`FindRefundStreamCandidates`: `final_status = 'SUCCESS'`,
`streamed_to_pg_at IS NULL`, `service_rendered_status IS NOT NULL`.

Deliberately **not** filtered on `service_rendered_status = false`. PG decides
what to auto-refund; stream the fulfilment outcome either way so a RENDERED row
closes the loop rather than looking like one you never got to.

Map onto §7's field names — `appid`, `service_tran_id`, `trans_amount`,
`channel_type`, `pay_mode`, `trans_status`, `trans_date`,
`transaction_status_desc` — in **one** function. Scattering that translation
across producers is how the two sides drift apart. `trans_amount` is the
processed amount where known, falling back to the indent amount: a refund is
computed against what the customer was charged.

Stamp `streamed_to_pg_at` **only after the producer confirms the write**, never
as a side effect of reading. A row marked streamed that never reached the topic
is a refund that silently never happens.

Kafka topic and broker details come from the PG team. Until then, expose the
records over an endpoint so the payload is inspectable and hand-offable.

---

## 8. Endpoints

| Method | Path | Notes |
| --- | --- | --- |
| POST | `/v1/payment/indent` | tenant from context; never from the body |
| POST | `/v1/payment/status-check` | DB-backed; safe to poll |
| POST | `/v1/payment/callback` | per-tenant shared secret; persist + ACK only |
| POST | `/v1/payment/service-rendered` | arms the auto-refund |
| POST | `/v1/payment/refund-assessment` | 409 when state disallows |
| POST | `/v1/payment/refund-stream` | read-only |
| POST | `/v1/payment/refund-stream-ack` | after the publish is confirmed |

Log every outbound call and inbound callback to `payment_gateway_api_log`,
insert-only, including `application_id`. §0 of the integration document asks
for this. Never log the API key, and never log `qr_string`.

---

## 9. Gotchas worth a second read

**Struct-to-column mapping fails at runtime, not compile time.** If you scan
rows by name (pgx's `RowToStructByName` or similar), every selected column must
have a matching field *and* every field a matching column. Add a column to the
migration without adding it to the column list and the domain struct, and
**every read of the table breaks in production** while the build stays green.
Put a comment on the column list saying so, and add a test that asserts
`len(columns) == len(db-tagged fields) == count(information_schema.columns)`.

**A guard clause that silently matches nothing looks exactly like success.**
Both the `IS NOT TRUE` trap and the popup-blocker trap in the frontend doc are
this same shape. Whenever a write is conditional, return the affected row and
treat "no row" as an explicit outcome.

**The two API keys differ by one character.** See §0.

---

## 10. Rollout checklist

- [ ] API keys for 27 and 28 in the secret store; startup validation passes
- [ ] Callback URL + shared secret registered with the PG team, per application
- [ ] Encryption secret obtained for 27 and 28; a test vector round-trips
- [ ] `application_id` derived from the authenticated caller; body value ignored
- [ ] Unknown caller → 401; unknown application → 403; no default tenant
- [ ] Migration applied; column count matches the domain struct and the column list
- [ ] `network_address` populated on every indent
- [ ] `app_params` persisted locally then stripped before the outbound call
- [ ] `mobile_number` / `email_id` sanitised before the insert
- [ ] Status-check endpoint DB-backed, with the staleness fallback capped
- [ ] Callback stores the bank's timestamps and preserves absent fields
- [ ] Post-SUCCESS side effect claimed with the conditional update
- [ ] Refund guards use `IS NOT TRUE`; a blocked assessment returns 409
- [ ] `streamed_to_pg_at` stamped only after a confirmed publish
- [ ] Kafka topic/broker details requested from the PG team

---

## 11. Test plan

Adapt `payment_curls.sh` from the reference repo. Cover, per application:

1. Indent → 201, `indent_id` present, row `CREATED`, `mobile_number` persisted
2. Status check before callback → `indent_status=CREATED`, no `final_status`
3. Callback SUCCESS with the full field set → ACK; verify the **bank's**
   `transaction_processed_at` was stored, not your receive time
4. Sparse redelivered callback → richer string fields survive
5. Status check after → `final_status=SUCCESS`; side effect fired exactly once
6. Callback FAILED → `failure_reason` surfaced
7. Service rendered PARTIAL → correct `eligible_refund_amount`
8. PARTIAL without amount → 400
9. Refund assessment on a fresh SUCCESS row → **succeeds** (the `IS NOT TRUE`
   regression test)
10. Subsequent refund before the first settles → 409; after → succeeds
11. Refund stream → row present; ack → row absent on re-read
12. **Cross-tenant:** caller bound to 27 sending `application_id: 28` → the
    payment is created against **27**, or rejected. Never 28.

Write shell scripts with **LF** line endings. A CRLF bash script fails with
`here-document delimited by end-of-file` because `JSON\r` never matches the
`JSON` terminator — and it fails by swallowing the rest of the file, not by
erroring cleanly.
