# e-NACH APIs — sample request/response and flow

Companion to `ENACH_Backend_Implementation.md`. Five routes, base path
`/v1/enach` (from the portal: `${BASE_URL}/becrmpliportal/v1/enach/...`).

Every response is the standard NFS envelope — `status_code`, `success`,
`message`, plus `data` — and every mandate projection carries
`registered`, which is `status == SUCCESS && verification_status == VERIFIED`
and nothing else.

| # | Method | Path | Awaits a workflow? |
| --- | --- | --- | --- |
| 1 | POST | `/v1/enach/mandate/initiate` | Yes — `EnachInitiateWorkflow` |
| 2 | POST | `/v1/enach/mandate/response` | Yes (fast) — `EnachResponseWorkflow`, then starts DV without awaiting |
| 3 | POST | `/v1/enach/mandate/verify` | Yes — `EnachDoubleVerificationWorkflow`, 1 attempt |
| 4 | GET | `/v1/enach/mandates` | No |
| 5 | GET | `/v1/enach/mandate/{ref_no}` | No |

---

## 0. The journey end to end

```
 Customer                Portal (Next.js)          customer-service            SBI / NPCI
    │                          │                          │                        │
    │ fills mandate form       │                          │                        │
    ├─────────────────────────►│  POST /mandate/initiate  │                        │
    │                          ├─────────────────────────►│ insert enach_mandate   │
    │                          │                          │ (INITIATED) + SR ticket│
    │                          │                          │ build pipe string      │
    │                          │                          │ AES-128-CBC + MD5      │
    │                          │◄─────────────────────────┤ {ref_no, post_url,     │
    │                          │                          │  merchant_code,encdata}│
    │  auto-submitted form POST (merchant_code + encdata)  │ status ► REDIRECTED    │
    ├─────────────────────────────────────────────────────┼───────────────────────►│
    │  authenticates on SBI's own page (netbanking / debit card), Re. 1 debit       │
    │◄─────────────────────────────────────────────────────┼────────────────────────┤
    │                          │  cross-site POST to      │                        │
    │                          │  /api/enach/return       │                        │
    │                          ├─────────────────────────►│ POST /mandate/response │
    │                          │  {merchant_code,encdata} │ decrypt ► checksum ►   │
    │                          │                          │ ref_no ► amount match  │
    │                          │◄─────────────────────────┤ RESPONSE_RECEIVED ►    │
    │  303 → status page       │                          │ SUCCESS/FAILED/PENDING │
    │◄─────────────────────────┤                          │ starts DV (not awaited)│
    │                          │                          ├───────────────────────►│
    │  status page polls       │  POST /mandate/verify    │  Double Verification   │
    │  5s,10s,20s,30s,30s…     ├─────────────────────────►│◄───────────────────────┤
    │                          │◄─────────────────────────┤ VERIFIED / MISMATCH    │
    │  "mandate is live"       │  registered:true         │                        │
```

Two things this diagram is drawn to make obvious:

- **Step 2 is a browser redirect, not a server-to-server call.** curl can drive
  steps 1, 3, 4, 5 and can *simulate* the return POST, but not the bank page.
- **The browser response is provisional.** `/mandate/response` always returns
  `registered: false`. Only Double Verification can flip it.

---

## 1. POST `/v1/enach/mandate/initiate`

Creates the attempt row, mints `ref_no`, raises the `ENACH_REG` service request,
and returns the encrypted payload the browser auto-submits to SBI.

### Flow

1. Handler rejects early: `503` if the merchant key/code is unconfigured (Phase 0),
   `422` if `consent_given` is false or `customer_id` is missing.
2. Starts `EnachInitiateWorkflow` with workflow ID
   `enach-initiate-{customer_id}-{policy_number}` — a double-clicked submit
   collapses onto the same execution instead of minting a second `ref_no`
   (each attempt is a real Re. 1 debit).
3. `BuildMandateRequestActivity`:
   - `domain.ValidateMandateInput` — cross-field rules (amount_type vs which
     amount is present, SeqTp vs Frqcy, date ordering, IFSC, mobile).
   - `FindActiveForCustomerPolicy` — an in-flight attempt is **rebuilt**, not
     replaced; you get the same `ref_no` back.
   - Inserts `enach_mandate` at `INITIATED` **before** any outbound work, so an
     abandoned bank page still leaves a reconcilable row. Corporate values are
     snapshotted onto the row.
   - Creates the SR (`ENACH_REG` → `NFS-ENA-{YYYYMMDD}-{SEQ6}`); failure here is
     non-fatal.
   - Builds the ordered pipe string, appends the MD5 `checkSum`, AES-128-CBC
     encrypts (IV = key), returns `encdata`. Status → `REDIRECTED`.
4. Portal renders a hidden form to `post_url` with `merchant_code` + `encdata`
   and submits it.

### Request

```json
POST /v1/enach/mandate/initiate
Content-Type: application/json

{
  "customer_id": 101,
  "policy_number": "PLI0001234567",
  "amount_type": "M",
  "seq_tp": "RCUR",
  "frqcy": "MNTH",
  "first_colltn_dt": "2026-09-20",
  "fnl_colltn_dt": "2028-08-21",
  "max_amt": "2500.00",
  "debtor_name": "A B Kumar",
  "debtor_acc_no": "987654321012",
  "debtor_bank_ifsc": "SBIN0005678",
  "debtor_bank_name": "State Bank of India",
  "account_type": "SAVINGS",
  "customer_email": "a.kumar@example.com",
  "customer_mobile": "9876543210",
  "consent_given": true,
  "channel": "PORTAL",
  "created_by": "101"
}
```

Fixed-premium variant: `"amount_type": "F"` with `"colltn_amt": "1250.50"` and
no `max_amt`. Amounts are **strings** on the wire — a JSON number through
float64 loses the second decimal, and this value goes into a bank mandate.

`frqcy` is one of the nine NPCI codes: `ADHO INDA DAIL WEEK MNTH QURT MIAN YEAR BIMN`.
Mandatory when `seq_tp` is `RCUR`.

### Response — 201

```json
{
  "status_code": 201,
  "success": true,
  "message": "resource created successfully",
  "data": {
    "ref_no": "PLIEN20260821000004",
    "post_url": "https://uatmerchant.onlinesbi.com/npcimandate/merchantprelogin.htm",
    "merchant_code": "PLICRM",
    "encdata": "k3Q8s0Zk5m1cQ2Yb9pFh7t0Wq3Rr8Jv2xN6Ld4Ae0Cm5Tz1Bu7Gn3Ip9Ko2Sw4Vy6Xa8Hd0Fe2Ji4Lc6Nb8Pg…",
    "service_request_id": "8f3b1c40-52a7-4d1e-9b6a-0c2e7d5a1f88",
    "ticket_number": "NFS-ENA-20260821-000004",
    "status": "REDIRECTED"
  }
}
```

The AES key never appears here and must never reach the browser.

### Errors

| Code | When | Body |
| --- | --- | --- |
| 503 | merchant key/code not configured (Phase 0) | `"Auto-debit (e-NACH) registration is not available yet. Please try again later."` |
| 422 | `consent_given` false | `"Please confirm the mandate authorisation before continuing."` |
| 422 | validation failure from the domain | the domain message, unwrapped from Temporal — e.g. `"first collection date cannot be in the past"`, `"invalid IFSC"`, `"frequency is required for a recurring mandate"`, `"max_amt is required when amount_type is M"` |

```json
{ "status_code": 422, "success": false, "message": "first collection date cannot be in the past" }
```

---

## 2. POST `/v1/enach/mandate/response`

The return-URL relay. **Not customer-authenticated** — SBI's cross-site POST
carries no `SameSite=Lax` session cookie. The transaction is identified by the
`ref_no` *inside* the decrypted, checksum-verified payload; authenticity comes
from the AES key and the MD5, which only SBI and this service hold.

### Flow

1. SBI form-POSTs `merchant_code` + `encdata` to
   `src/app/api/enach/return/route.js` as `application/x-www-form-urlencoded`.
   That route holds no key and **decrypts nothing** — it relays the two values
   as JSON to this endpoint.
2. Handler: `400` if `encdata` is empty, `503` if the key is unconfigured
   (logged loudly — the customer may already have been debited).
3. Starts `EnachResponseWorkflow` with workflow ID `enach-response-{fnv1a(encdata)}`,
   so an SBI retry of the same payload collapses onto the same execution.
4. `PersistMandateResponseActivity`:
   - decrypt → **verify checksum before any status is read** → parse SRGD Table 8
     → match `ref_no` → match amount.
   - writes the masked `enach_api_log` row either way; a checksum failure writes
     `checksum_valid = false` and **fails closed**.
   - guarded UPDATE: a row already terminal is a redelivery → `duplicate: true`,
     `start_verification: false`.
   - an unrecognised bank status maps to `PENDING`, never to SUCCESS or FAILED.
5. Handler **starts** `EnachDoubleVerificationWorkflow` (ID `enach-verify-{ref_no}`)
   and does not await it — it sleeps 30s, then retries while PENDING.
6. Route 303-redirects the customer to the status page with `ref_no`.

### Request

```json
POST /v1/enach/mandate/response
Content-Type: application/json

{
  "merchant_code": "PLICRM",
  "encdata": "Zx9Kd2Mn7Qp4Rt8Vb1Ce5Hj0Lw3Ay6Nu2Fg9Sr4Tk7Bd0Im5Pv8Xo1Ze4Cq…"
}
```

### Response — 200

```json
{
  "status_code": 200,
  "success": true,
  "message": "mandate response processed",
  "data": {
    "ref_no": "PLIEN20260821000004",
    "sbi_ref_no": "SBI2608211234567",
    "npci_mndt_req_id": "SBIN6021082612345678",
    "status": "SUCCESS",
    "status_desc": "Mandate accepted by destination bank",
    "verification_status": "NOT_VERIFIED",
    "registered": false
  }
}
```

`registered` is **always false here**, by contract. SRGD Part-II §II: the
facility is released only when the parameters match on Double Verification.

Redelivery of the same payload:

```json
{
  "status_code": 200,
  "success": true,
  "message": "mandate response processed",
  "data": {
    "ref_no": "PLIEN20260821000004",
    "sbi_ref_no": "SBI2608211234567",
    "status": "SUCCESS",
    "status_desc": "Mandate accepted by destination bank",
    "verification_status": "VERIFIED",
    "registered": false,
    "duplicate": true
  }
}
```

Customer rejected at the bank page:

```json
{
  "status_code": 200,
  "success": true,
  "message": "mandate response processed",
  "data": {
    "ref_no": "PLIEN20260821000005",
    "sbi_ref_no": "SBI2608211234599",
    "status": "REJECTED",
    "status_desc": "Mandate rejected by customer",
    "verification_status": "NOT_VERIFIED",
    "registered": false
  }
}
```

### Errors

| Code | When |
| --- | --- |
| 400 | `encdata` missing — `"encdata is required"` |
| 503 | merchant key not configured — `"Mandate response cannot be processed at the moment."` |
| 422 | decrypt failure, checksum mismatch, unknown `ref_no`, amount mismatch — `"The mandate response could not be verified. Our team has been notified."` |

A 422 here always leaves an `enach_api_log` row behind and **no** status change.
`SELECT ... FROM enach_api_log WHERE checksum_valid = FALSE` is an incident
query, not a noise query.

---

## 3. POST `/v1/enach/mandate/verify`

On-demand Double Verification — the server-to-server status enquiry the status
page polls at 5s, 10s, 20s, 30s, 30s…

### Flow

1. Load the row; `404` if unknown.
2. **Short circuit:** if the mandate is terminal *and* `verification_status !=
   NOT_VERIFIED`, answer from the row without calling the bank. Re-verifying a
   settled mandate on every poll would hammer SBI for nothing.
3. Otherwise start `EnachDoubleVerificationWorkflow` with ID
   `enach-verify-ondemand-{ref_no}-{attempts}`, `SkipInitialDelay: true`,
   `MaxAttempts: 1` — the caller is a polling loop and will ask again.
4. `DoubleVerificationActivity` posts the SRGD Table 10 request (Table 11 when
   the sweep found no browser response), verifies the checksum before reading
   status, increments `verification_attempts`, and compares **status and amount**
   against the stored browser response.
   - agree → `VERIFIED`; with `SUCCESS` that means `registered: true`.
   - disagree → `MISMATCH`, and the mandate status is left **untouched**. Never
     auto-resolved; it goes on a queue for a human.
   - bank still undecided → `PENDING`, `pending: true`.
   - attempts exhausted → `EXPIRED`, which means *unknown*, not *failed*.
5. If the workflow cannot be started or fails, the handler falls back to the
   stored row rather than failing the poll — the bank not answering is not a
   client error.

### Request

```json
POST /v1/enach/mandate/verify
Content-Type: application/json

{ "ref_no": "PLIEN20260821000004" }
```

### Response — 200, verified (the happy end state)

```json
{
  "status_code": 200,
  "success": true,
  "message": "data retrieved successfully",
  "data": {
    "ref_no": "PLIEN20260821000004",
    "sbi_ref_no": "SBI2608211234567",
    "status": "SUCCESS",
    "status_desc": "Mandate accepted by destination bank",
    "verification_status": "VERIFIED",
    "matched": true,
    "attempts": 1,
    "registered": true,
    "pending": false
  }
}
```

### Response — 200, still pending (typical OFF-US poll)

```json
{
  "status_code": 200,
  "success": true,
  "message": "data retrieved successfully",
  "data": {
    "ref_no": "PLIEN20260821000006",
    "status": "PENDING",
    "status_desc": "Awaiting destination bank confirmation",
    "verification_status": "NOT_VERIFIED",
    "matched": false,
    "attempts": 2,
    "registered": false,
    "pending": true
  }
}
```

### Response — 200, mismatch (operational alert)

```json
{
  "status_code": 200,
  "success": true,
  "message": "data retrieved successfully",
  "data": {
    "ref_no": "PLIEN20260821000007",
    "sbi_ref_no": "SBI2608211234571",
    "status": "SUCCESS",
    "status_desc": "Mandate accepted by destination bank",
    "verification_status": "MISMATCH",
    "matched": false,
    "attempts": 1,
    "registered": false,
    "pending": false
  }
}
```

`404` for an unknown `ref_no`: `"mandate not found: PLIEN99999999999999"`.

---

## 4. GET `/v1/enach/mandates`

The mandate register. One row per registration **attempt**, newest first — a
customer who failed twice and succeeded on the third try has three rows, and
the first two stay auditable with their own failure reasons.

### Flow

Pure read: filter → `ListByCustomer` → project each row through
`NewEnachMandateView` (which masks the account number and computes `registered`)
→ best-effort ticket-number lookup per `request_id` (a lookup failure yields an
empty ticket, it does not fail the read).

### Request

```
GET /v1/enach/mandates?customer_id=101&limit=20
GET /v1/enach/mandates?customer_id=101&registered_only=true
GET /v1/enach/mandates?customer_id=101&status=PENDING&policy_number=PLI0001234567
```

| Param | Required | Notes |
| --- | --- | --- |
| `customer_id` | yes | `> 0` |
| `status` | no | max 24 chars |
| `policy_number` | no | max 50 chars |
| `registered_only` | no | `true` → SUCCESS + VERIFIED only; what the register screen should show |
| `limit` | no | 1–200 |

### Response — 200

```json
{
  "status_code": 200,
  "success": true,
  "message": "data retrieved successfully",
  "count": 2,
  "data": [
    {
      "ref_no": "PLIEN20260821000004",
      "sbi_ref_no": "SBI2608211234567",
      "npci_mndt_req_id": "SBIN6021082612345678",
      "policy_number": "PLI0001234567",
      "amount_type": "M",
      "seq_tp": "RCUR",
      "frqcy": "MNTH",
      "frqcy_label": "Monthly",
      "first_colltn_dt": "2026-09-20",
      "fnl_colltn_dt": "2028-08-21",
      "max_amt": "2500.00",
      "debtor_name": "A B Kumar",
      "debtor_acc_masked": "XXXXXXXX1012",
      "debtor_bank_ifsc": "SBIN0005678",
      "debtor_bank_name": "State Bank of India",
      "account_type": "SAVINGS",
      "onus_offus": "ONUS",
      "auth_mode": "NetBanking",
      "status": "SUCCESS",
      "status_desc": "Mandate accepted by destination bank",
      "verification_status": "VERIFIED",
      "registered": true,
      "service_request_id": "8f3b1c40-52a7-4d1e-9b6a-0c2e7d5a1f88",
      "ticket_number": "NFS-ENA-20260821-000004",
      "created_at": "2026-08-21T11:42:07+05:30",
      "response_received_at": "2026-08-21T11:45:31+05:30",
      "verified_at": "2026-08-21T11:46:04+05:30"
    },
    {
      "ref_no": "PLIEN20260814000002",
      "policy_number": "PLI0001234567",
      "amount_type": "M",
      "seq_tp": "RCUR",
      "frqcy": "MNTH",
      "frqcy_label": "Monthly",
      "first_colltn_dt": "2026-09-13",
      "max_amt": "2500.00",
      "debtor_name": "A B Kumar",
      "debtor_acc_masked": "XXXXXXXX1012",
      "debtor_bank_ifsc": "SBIN0005678",
      "account_type": "SAVINGS",
      "onus_offus": "ONUS",
      "status": "FAILED",
      "status_desc": "Mandate rejected by destination bank",
      "failure_reason": "Account details do not match bank records",
      "verification_status": "VERIFIED",
      "registered": false,
      "ticket_number": "NFS-ENA-20260814-000002",
      "created_at": "2026-08-14T09:12:44+05:30",
      "response_received_at": "2026-08-14T09:15:02+05:30",
      "verified_at": "2026-08-14T09:15:41+05:30"
    }
  ]
}
```

Empty register: `"count": 0, "data": []` — a 200, not a 404.

---

## 5. GET `/v1/enach/mandate/{ref_no}`

Detail for one attempt. Same projection as the list.

### Flow

`GetByRefNoOK` → `404` if absent → mask + compute `registered` → resolve the
ticket number.

### Request

```
GET /v1/enach/mandate/PLIEN20260821000004
```

### Response — 200

```json
{
  "status_code": 200,
  "success": true,
  "message": "data retrieved successfully",
  "data": {
    "ref_no": "PLIEN20260821000004",
    "sbi_ref_no": "SBI2608211234567",
    "npci_mndt_req_id": "SBIN6021082612345678",
    "policy_number": "PLI0001234567",
    "amount_type": "M",
    "seq_tp": "RCUR",
    "frqcy": "MNTH",
    "frqcy_label": "Monthly",
    "first_colltn_dt": "2026-09-20",
    "fnl_colltn_dt": "2028-08-21",
    "max_amt": "2500.00",
    "debtor_name": "A B Kumar",
    "debtor_acc_masked": "XXXXXXXX1012",
    "debtor_bank_ifsc": "SBIN0005678",
    "debtor_bank_name": "State Bank of India",
    "account_type": "SAVINGS",
    "onus_offus": "ONUS",
    "auth_mode": "NetBanking",
    "status": "SUCCESS",
    "status_desc": "Mandate accepted by destination bank",
    "verification_status": "VERIFIED",
    "registered": true,
    "service_request_id": "8f3b1c40-52a7-4d1e-9b6a-0c2e7d5a1f88",
    "ticket_number": "NFS-ENA-20260821-000004",
    "created_at": "2026-08-21T11:42:07+05:30",
    "response_received_at": "2026-08-21T11:45:31+05:30",
    "verified_at": "2026-08-21T11:46:04+05:30"
  }
}
```

`404`: `{ "status_code": 404, "success": false, "message": "mandate not found: PLIEN99999999999999" }`

`debtor_acc_masked` is the only account field that exists in this struct — the
full number is deliberately unreachable from the read path.

---

## 6. Background: the reconciliation sweep (no HTTP surface)

`EnachReconciliationWorkflow` runs as a Temporal cron
(`enach.dv.reconcileinterval`) and picks up rows stuck at `REDIRECTED` /
`RESPONSE_RECEIVED` / `PENDING` past the agreed TAT, verifying them with the
SRGD **Table 11** (no-response) shape.

This is the only thing that recovers the customer who closed the tab, and the
response POST lost in transit. Disabling it (`dv.reconcileenabled: false`)
breaches the SRGD's "irrespective of the reception/non reception of the
responses" requirement.

---

## 7. Status reference

```
INITIATED ──► REDIRECTED ──► RESPONSE_RECEIVED ──► SUCCESS
    │              │                │           └─► FAILED
    │              │                └────────────► PENDING ──► SUCCESS / FAILED
    │              └── (no response, TAT elapsed) ─► PENDING (via reconciler)
    └── (encrypt/build failure) ───────────────────► FAILED
                                                     EXPIRED  (PENDING past max attempts)
                                                     REJECTED (customer rejected at SBI)
```

`verification_status` is orthogonal: `NOT_VERIFIED` → `VERIFIED` | `MISMATCH`.

| Combination | What the customer is told |
| --- | --- |
| `SUCCESS` + `VERIFIED` | mandate is live — the **only** such combination |
| `SUCCESS` + `NOT_VERIFIED` | "confirming with your bank" (still polling) |
| `SUCCESS` + `MISMATCH` | "confirming" — never "live"; a human must resolve it |
| `PENDING` + anything | "awaiting bank confirmation" |
| `EXPIRED` | position could not be established; needs manual confirmation with SBI — **not** "failed" |
| `FAILED` / `REJECTED` | failed, with `failure_reason` |

---

## 8. Driving it with curl

`./enach_curls.sh` covers all five routes plus the negatives that matter
(checksum failure, replay, amount mismatch, the eight validation cases) and
`./enach_curls.sh db` the verification queries including the account-number leak
check.

The end-to-end flow cannot be driven by curl alone — step 2 is a browser POST
where the customer authenticates on SBI's page. Simulating the return POST needs
an `encdata` encrypted with the merchant key *and* carrying a valid MD5
`checkSum`; a rejected payload is the correct outcome otherwise. Ask SBI for the
signed sample (plan §11.1) — it doubles as a conformance test for the parser.

Until Phase 0 lands (merchant code, key file, 18-digit NPCI corporate ID,
category code/description), `/initiate` returns `503` by design rather than
sending SBI a payload it cannot read.
