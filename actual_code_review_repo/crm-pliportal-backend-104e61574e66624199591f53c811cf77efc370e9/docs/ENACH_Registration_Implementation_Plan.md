# e-NACH Mandate Registration — Implementation Plan

**Scope:** SBI e-Mandate (NPCI e-NACH) **registration only**, exposed as a new standalone
service request in the PLI Customer Portal.

**Repos**

| Layer | Repo | Path |
| --- | --- | --- |
| Frontend | `pli-customer-frontend` | `plicustomerportal-frontend` |
| Backend | `CRM-PLI` | `crm-pliportal-backend` (customer-service) |

**Source documents**

- `srgd_e_mandate_composite.md` — SBI SRGD, Site-to-Site Integration for e-Mandate Composite
- `aadhaar_based_mandate_flow.md` — ON-US / OFF-US mandate registration process flow
- `e_nach_ppt.md` — CMP / SBI FAST Plus product overview

---

## 1. Scope

### In scope

1. Customer initiates an e-NACH mandate from the portal against one of their PLI/RPLI policies.
2. Portal collects mandate data (debtor account, IFSC, frequency, amount, start/end dates).
3. Backend builds the pipe-delimited request string, computes the MD5 checksum, AES-encrypts it
   with the SBI-issued merchant key, and returns `merchant_code` + `encdata`.
4. Browser is POSTed to SBI's `npcimandate/merchantprelogin.htm`; the customer authenticates on
   **SBI's** page (Net Banking / Debit Card / Aadhaar) — we build none of that UI.
5. SBI POSTs the encrypted response back to our return URL; we decrypt, verify the checksum,
   persist status, and show the outcome (SBI ref no, NPCI `MndtReqId`/UMRN, status).
6. **Double Verification** — mandatory server-to-server confirmation for every attempt, whether
   or not a browser response was received.
7. Mandate register (list + detail) in the portal, driven by our own DB rows.

### Out of scope (explicitly not built now)

- Debit/collection execution — transaction file upload to SBI FAST Plus, CBS/NPCI presentment.
- Mandate **amend / cancel / revoke** (the existing `payment-method` screen's Revoke button must
  be hidden until a revoke contract exists — see §7.5).
- T+1 MIS ingestion (email / MIS portal / web-service) — Phase 4, optional.
- Scanned-mandate (physical) flow from the CMP deck.
- Anything on SBI's authentication pages (Aadhaar last-4 entry, OTP, ON-US/OFF-US branching,
  NPCI ONMAGS) — bank-side, zero merchant work beyond passing a correct IFSC.

---

## 2. What already exists in the codebase

### 2.1 Frontend — a mock-only e-NACH screen

`src/features/payment-method/` is a **UI shell with no live integration**:

- `PaymentMethodModel.js` wraps every call in `withMockFallback(...)` — when the API fails it
  silently returns `MOCK_ENACH_MANDATES`, so the screen "works" today against nothing.
- `payment-method-helpers.js` hardcodes `bank_ifsc: "SBIN0005678"`,
  `bank_account_number: "987654321012"` as form defaults.
- `src/services/service-requests/payment-method-service.js` calls
  `/v1/channels/enach/{mandates,register,mandate/{id}/revoke,mandate/{id}/status}` on the
  **collections** base (`beimscollections`) — endpoints that do not exist.
- `RegisterMandateModal.jsx` collects 8 free-text fields and posts them straight through — no
  IFSC validation, no NPCI field set, no redirect, no consent.

**Decision:** this screen becomes the *mandate register* (read-only list). Registration moves to
the new flow in §7. The mock fallback must be deleted — a payment mandate screen that fabricates
an ACTIVE SBI mandate when the API is down is a defect, not a fallback.

### 2.2 Backend — the PMTGW pattern to copy

`crm-pliportal-backend` already integrates SBI ePay through PMTGW, and it is the exact shape this
work should follow:

```
handler/payment.go            POST /v1/payment/sbiepay-indent | sbiepay-status-check | callback
handler/payment_callback.go   thin webhook: validate secret → persist+ACK → start async workflow
handler/request_payment.go    request DTOs      handler/response/payment.go   response DTOs
workflows/payment_workflow.go PaymentIndentWorkflow / PersistCallback / Authorize
activities/payment_activities.go   CreateIndent / PersistCallback / CheckStatus / Authorize
client/pmtgw_client.go        outbound HTTP client, config-driven
core/domain/payment_transaction.go   PaymentTransaction + PaymentGatewayAPILog
migrations/032_payment_transactions.sql   customer_core.payment_transaction (+033 authorize cols)
bootstrap/bootstrapper.go     FX providers + Temporal activity registration
configs/config.{dev,sit,ims-stg,prod}.yaml   `pmtgw:` block
docs/PMTGW_Backend_Implementation.md
```

Reusable conventions worth keeping verbatim:

- **Insert the row before the outbound call** (`INITIATED`), so every attempt has a durable row
  even when the bank never answers.
- **Insert-only API log table** capturing raw request/response for every call, both directions.
- **Composite identity** — PMTGW uses `(transaction_id, indent_id)`; e-NACH uses
  `(ref_no, sbi_ref_no)`.
- **Await the fast workflow, start the slow one** — the callback handler ACKs immediately and
  fires the follow-up workflow without waiting.

### 2.3 Other reusable pieces

- **IFSC lookup** — `getBankByIfsc(ifscCode)` in `src/services/customer/customer-bank-service.js`
  (`GET /v1/cddo-bankmaster/{ifscCode}` on `bebankreconciliation`) already resolves bank + branch
  from an 11-char IFSC. Use it for the debtor bank field and to display the bank name.
- **Customer bank details** — the customer's saved bank account can prefill debtor A/c + IFSC.
- **Service request framework** — `core/domain/service_request.go`, ticket format
  `NFS-{TYPE}-{YYYYMMDD}-{SEQ6}`, audit_log on every mutation, Temporal workflow refs on the row.
- **Frontend service pattern** — `"use server"` modules returning `{ success, data, error }`,
  axios via `getCrmPortalClient()` → `${BASE_URL}/becrmpliportal/v1`.

---

## 3. Prerequisites — bank/NPCI onboarding (BLOCKING)

None of the code below can be tested without these. Track them as Phase 0; they typically take
longer than the build.

| # | Item | Owner | Notes |
| --- | --- | --- | --- |
| 1 | Signed **FORM-SRGD** (Terms & Conditions, Integration Details, Transaction Requirements, Encryption, Double Verification, MIS, Account Details) | DoP + SBI AGM | Part-III checklist of the SRGD lists every page needing both signatures |
| 2 | **`merchant_code`** | SBI | Max 30 chars; posted in clear alongside `encdata` |
| 3 | **AES key file** `<Merchant_code>.key` | SBI | Symmetric key; must live in a secret store / mounted secret, **never** in git |
| 4 | **NPCI Corporate ID / `UtilCode`** (18-digit, or 7-digit legacy ICS) and `UtilName` | SBI ↔ NPCI | `ID`, `UtilCode` and `Creditor AccNo` all carry the same value per SRGD Table 6 |
| 5 | **`CatCode` + `CatDesc`** | SBI | Must come from the NPCI-approved category master (insurance premium category) |
| 6 | **Pooling account** with SBI for the Re. 1 mandate registration charge | DoP + SBI branch | SRGD Section VI |
| 7 | **Return URL** registered and whitelisted with SBI | Both | Per-environment; SBI POSTs the response here |
| 8 | **Vendor Site Compliance Certificate** (SRGD Annexure C/V) — SSL cert, app security review closure, VA/PT closure evidence, firewall posture, "no INB credentials captured at merchant end" | DoP security consultant | Also confirm no card data is stored (PCI-DSS question 7/8) |
| 9 | **UAT credentials + test debtor accounts** | SBI | Staging endpoints in §4.3 |
| 10 | Confirm **eMandate product is active for the utility code** | CMPOC / NPCI | Called out in the Aadhaar flow doc's pre-requisites |
| 11 | Agreed **TAT** for the final response, after which Mandate Status Enquiry / Double Verification applies | Both | Drives the reconciliation job interval in §6.4 |

---

## 4. Integration mechanics (from the SRGD)

### 4.1 Request construction

1. Build a **pipe-delimited** `name=value` string of all request parameters
   **excluding `merchant_code`**:

   ```
   ref_no=PLIEN20260817000123|amount=1|amount_type=M|ID=<18-digit>|UtilCode=<18-digit>|...
   ```

2. Compute **MD5** over that exact string and append:

   ```
   ...|checkSum=52b6a6a9fab7a74aa09804c92ed28316
   ```

3. **AES-encrypt** the whole string with the merchant key → base64 → `encdata`.
4. **POST** `merchant_code` and `encdata` (form-encoded) to the mandate URL.

### 4.2 Encryption parameters

Derived from the SRGD's .NET sample (Annexure III), which is the normative one:

| Parameter | Value |
| --- | --- |
| Algorithm | AES / Rijndael |
| Mode | CBC |
| Padding | PKCS7 (PKCS5) |
| Key size | 128 bits |
| Block size | 128 bits |
| Key | First 16 bytes of `<Merchant_code>.key` (zero-padded if shorter) |
| IV | **Same 16 bytes as the key** |
| Encoding | UTF-8 plaintext → base64 ciphertext |
| Checksum | MD5, lowercase hex, over the request string excluding `merchant_code` |

> Go implementation note: `crypto/aes` + `crypto/cipher.NewCBCEncrypter` with manual PKCS7
> pad/unpad. Validate against SBI's sample vector
> `"This message is encrypted"` → `"J8FsLHLjrVONxE7TSy5YlyvBxhozr+/q2jGXMcZJlLI="` (Annexure II)
> before wiring anything else — a wrong key/IV derivation is the single most common cause of a
> failed SBI site-to-site go-live.

### 4.3 Endpoints

| Purpose | Environment | URL |
| --- | --- | --- |
| Mandate registration (browser POST) | Staging | `https://uatmerchant.onlinesbi.com/npcimandate/merchantprelogin.htm` |
| Mandate registration (browser POST) | Production | `https://merchant.onlinesbi.com/npcimandate/merchantprelogin.htm` |
| Double Verification (server→server) | Staging | `https://uatmerchant.onlinesbi.com/thirdparties/doubleverification.htm` |
| Double Verification (server→server) | Production | `https://merchant.onlinesbi.com/thirdparties/doubleverification.htm` |
| MIS download (Phase 4) | Production | `https://merchant.onlinesbi.com/thirdparties/login.htm` |

### 4.4 Request parameters (SRGD Table 6 + Table 7)

| Param | Len | Source in our system | Notes |
| --- | --- | --- | --- |
| `merchant_code` | 30 | config `enach.merchantcode` | Posted **outside** `encdata`, excluded from checksum |
| `ref_no` | 50 | generated, unique per attempt | `PLIEN{YYYYMMDD}{SEQ}`; primary correlation key |
| `amount` | 14 | constant `1` | Mandate registration charge; **a real Re. 1 debit** |
| `amount_type` | 1 | `F` fixed / `M` maximum | `M` for variable premium, `F` for fixed |
| `ID` | 18 | config `enach.id` | Corporate/Merchant ID from NPCI |
| `UtilCode` | 18 | config `enach.utilcode` | Same value as `ID` |
| `CatCode` | 4 | config `enach.catcode` | NPCI category master |
| `CatDesc` | 50 | config `enach.catdesc` | Must match `CatCode` in the master |
| `Name` | 40 | config `enach.creditorname` | Corporate/merchant name, non-empty |
| `SeqTp` | 4 | `RCUR` (recurring premium) | `OOFF` only for one-off |
| `Frqcy` | 4 | mapped from policy premium mode | `ADHO INDA DAIL WEEK MNTH QURT MIAN YEAR BIMN`; mandatory when `SeqTp=RCUR` |
| `FrstColltnDt` | 16 | next premium due date | ISO with offset — `2026-09-01+05:30` |
| `FnlColltnDt` | 16 | policy maturity / last premium date | Blank ⇒ debits until cancelled |
| `ColltnAmt` | 13 | premium amount | 2-decimal; required if `amount_type=F` |
| `MaxAmt` | 13 | premium + headroom | 2-decimal; required if `amount_type=M` |
| `Debtor Name` | 40 | customer input (prefilled) | Account holder name as per bank |
| `Debtor AccNo` | 35 | customer input | Not the policy number — the **bank** account |
| `Debtor Bank IFSC` | 11 | customer input + IFSC lookup | Decides ON-US (SBIN…) vs OFF-US |
| `Creditor Name` | 40 | config, same as `Name` | |
| `Creditor AccNo` | 18 | config `enach.creditoraccno` | Same value as `ID`/`UtilCode` |
| `Customer email address` | 40 | customer profile | Mandatory (Table 7) |
| `Customer phone/mobile no` | 10 | customer profile | Mandatory (Table 7) |
| `Account Type` | 10 | `SAVINGS` / `CURRENT` | Mandatory (Table 7) |
| `Utility Name` | 18 | config `enach.utilname` | Optional |
| `returnurl` | — | config `enach.returnurl` | Per the SRGD's request-string example; confirm the exact param name with SBI (§11) |

> **Confirm with SBI:** the exact wire-level parameter names/casing for the NPCI block
> (`Debtor AccNo` etc. are described with spaces in the SRGD table). Get a signed sample request
> string from the integration team before coding the builder — do not guess.

### 4.5 Response parameters (SRGD Table 8)

| Param | Len | Meaning |
| --- | --- | --- |
| `sbi_ref_no` | 15 | Bank reference number (`MndtReqId` at bank level) |
| `ref_no` | 50 | Our reference, echoed back |
| `amount` | 14 | Should be `1` |
| NPCI Reference Id (`MndtReqId`) | 35 | NPCI ref, e.g. `af23ab465e884abf8a41f00e5f8e75bb` |
| `status` | 25 | Success / Failure |
| `status_desc` | 500 | Reason text |

Response handling, in order, no shortcuts:

1. Decrypt `encdata` with the merchant key.
2. Recompute MD5 over the decrypted string **omitting the `checkSum=` segment**; compare.
3. **Only if the checksum matches**, read `status`.
4. Match `ref_no` to our row, and match `amount` (must be `1`).
5. Treat the browser response as **provisional** — commit the mandate as registered only after
   Double Verification agrees (§4.6).

### 4.6 Double Verification (mandatory)

Per SRGD Part-II §II, this is not optional and not a fallback:

- Server-to-server only, **never through the browser**.
- Runs for **all** transactions — including ones where no browser response arrived.
- Encrypted the same way as the registration request.
- Request when a response *was* received: `sbi_ref_no`, `ref_no`, `amount` (Table 10).
- Request when a response was *not* received: `ref_no`, `amount` (Table 11).
- Response: same shape as Table 8/12.
- Merchant must decrypt, match checksum, and match **amount and status** against the browser
  response. "In case of parameters are matching only the facility will be released."

The Aadhaar flow doc adds the OFF-US case: if no final response arrives within the agreed TAT,
trigger the **Mandate Status Enquiry** API hosted by Merchant INB; OFF-US mandates can legitimately
sit at `Pending/Initiated` while NPCI ONMAGS completes (session valid 15 minutes).

---

## 5. End-to-end flow

```
Customer                Portal (Next.js)          customer-service              SBI / NPCI
   │                          │                          │                          │
   │ 1. Start e-NACH SR ─────►│                          │                          │
   │ 2. Fill mandate form     │                          │                          │
   │    (policy, A/c, IFSC,   │  IFSC lookup ───────────►│ bebankreconciliation     │
   │     freq, dates, amount) │                          │                          │
   │ 3. Review + consent ────►│ POST /v1/enach/mandate/initiate ─────────►          │
   │                          │                          │ INSERT enach_mandate     │
   │                          │                          │   status=INITIATED       │
   │                          │                          │ build string + MD5 + AES │
   │                          │◄── {ref_no, post_url, merchant_code, encdata}       │
   │ 4. Auto-submit form POST ──────────────────────────────────────────────────────►│
   │                          │                          │        merchantprelogin.htm
   │ 5. Authenticate on SBI page (INB / Debit Card / Aadhaar) ──────────────────────►│
   │    ON-US: SBI OTP + Re.1 debit   OFF-US: NPCI ONMAGS → destination bank OTP    │
   │◄─ 6. POST encdata to our returnurl ────────────────────────────────────────────│
   │                          │ /api/enach/return        │                          │
   │                          │ ── POST /v1/enach/mandate/response ──►               │
   │                          │                          │ decrypt, verify checksum │
   │                          │                          │ status=RESPONSE_RECEIVED │
   │                          │                          │ start DV workflow ──────►│
   │                          │◄── 303 redirect to status page                       │
   │ 7. Status page polls ───►│ POST /v1/enach/mandate/verify ───►  doubleverification.htm
   │◄─ SUCCESS + UMRN / FAILED / PENDING                  │                          │
```

---

## 6. Backend implementation (`crm-pliportal-backend`)

### 6.1 Config — new `enach:` block in `configs/config{,.dev,.sit,.ims-stg,.prod}.yaml`

```yaml
enach:
  posturl: "https://uatmerchant.onlinesbi.com/npcimandate/merchantprelogin.htm"
  dvurl: "https://uatmerchant.onlinesbi.com/thirdparties/doubleverification.htm"
  returnurl: "https://dev.cept.gov.in/pli-customer/api/enach/return"
  merchantcode: ""            # SBI-issued
  keypath: "/etc/secrets/enach/merchant.key"
  id: ""                      # 18-digit NPCI corporate ID
  utilcode: ""                # same as id
  utilname: ""
  catcode: ""
  catdesc: ""
  creditorname: "Department of Posts - Postal Life Insurance"
  creditoraccno: ""           # same as id
  amount: "1"
  timeout: 30s
  dv:
    initialdelay: 30s         # first DV attempt after the browser response
    maxattempts: 5
    reconcileinterval: 15m    # sweep for rows with no response inside TAT
```

The key file is read once at startup and held in memory; never log it, never echo `keypath` into
error messages.

### 6.2 New files

```
core/domain/enach_mandate.go        EnachMandate, EnachAPILog
core/dto/enach.go                   EnachInitiateRequest/Result, EnachResponseParams,
                                    EnachDVRequest/Response
utils/sbicrypto/aes.go              EncryptAESCBC / DecryptAESCBC (128-bit, IV = key)
utils/sbicrypto/checksum.go         MD5Hex(string)
utils/sbicrypto/pipestring.go       BuildPipeString / ParsePipeString / AppendChecksum /
                                    VerifyChecksum
client/sbi_emandate_client.go       PostDoubleVerification (server→server);
                                    BuildRegistrationForm returns {postURL, merchantCode, encdata}
repo/postgres/enach_mandate_repo.go
repo/postgres/enach_api_log_repo.go
activities/enach_activities.go      BuildMandateRequestActivity, PersistMandateResponseActivity,
                                    DoubleVerificationActivity, CreateEnachServiceRequestActivity
workflows/enach_workflow.go         EnachInitiateWorkflow, EnachResponseWorkflow,
                                    EnachDoubleVerificationWorkflow
handler/enach.go                    routes + initiate/list/get
handler/enach_response.go           the return-URL relay endpoint (thin, like payment_callback.go)
handler/request_enach.go            request DTOs
handler/response/enach.go           response DTOs
migrations/038_enach_mandate.sql
docs/ENACH_Backend_Implementation.md
enach_curls.sh                      matching payment_curls.sh
```

Plus registration in `bootstrap/bootstrapper.go`: repo providers, `NewSBIEMandateClient`,
`NewEnachHandler`, and `w.RegisterActivityWithOptions(...)` for each activity.

### 6.3 Migration `038_enach_mandate.sql` (schema `customer_core`)

**`customer_core.enach_mandate`**

| Column | Type | Notes |
| --- | --- | --- |
| `id` | BIGSERIAL PK | |
| `ref_no` | VARCHAR(50) **UNIQUE NOT NULL** | our reference, idempotency key |
| `request_id` | VARCHAR | FK → `service_request.request_id` |
| `customer_id` | BIGINT NOT NULL | |
| `policy_number` | VARCHAR | |
| `merchant_code` | VARCHAR(30) | |
| `sbi_ref_no` | VARCHAR(15) | from response |
| `npci_mndt_req_id` | VARCHAR(35) | NPCI ref / UMRN |
| `amount` | NUMERIC(14,2) | always 1.00 |
| `amount_type` | CHAR(1) CHECK IN ('F','M') | |
| `seq_tp` | VARCHAR(4) CHECK IN ('RCUR','OOFF') | |
| `frqcy` | VARCHAR(4) CHECK IN (9 NPCI values) | |
| `first_colltn_dt` / `fnl_colltn_dt` | DATE | stored as DATE, serialised with `+05:30` |
| `colltn_amt` / `max_amt` | NUMERIC(13,2) | at least one NOT NULL (CHECK) |
| `debtor_name` | VARCHAR(40) | |
| `debtor_acc_no` | VARCHAR(35) | see §9 on masking |
| `debtor_acc_last4` | VARCHAR(4) | for display |
| `debtor_bank_ifsc` | VARCHAR(11) | |
| `debtor_bank_name` | VARCHAR | from IFSC lookup |
| `account_type` | VARCHAR(10) CHECK IN ('SAVINGS','CURRENT') | |
| `customer_email` | VARCHAR(40) | |
| `customer_mobile` | VARCHAR(10) | |
| `util_code`, `cat_code`, `cat_desc`, `creditor_name`, `creditor_acc_no` | VARCHAR | snapshot of config at request time |
| `onus_offus` | VARCHAR(6) | derived: IFSC starts `SBIN` ⇒ `ONUS` |
| `auth_mode` | VARCHAR(20) | if SBI returns it: NETBANKING / DEBITCARD / AADHAAR |
| `status` | VARCHAR(24) NOT NULL | see §6.5 |
| `status_desc` | VARCHAR(500) | |
| `failure_reason` | VARCHAR(500) | mirrored for quick access |
| `verification_status` | VARCHAR(16) | `NOT_VERIFIED` / `VERIFIED` / `MISMATCH` |
| `verification_attempts` | INT DEFAULT 0 | |
| `redirected_at`, `response_received_at`, `verified_at` | TIMESTAMPTZ | |
| `created_at`, `updated_at`, `created_by`, `updated_by`, `version` | | house convention |

Indexes: `(customer_id, status)`, `(policy_number)`, `(sbi_ref_no)`,
partial index on `status IN ('REDIRECTED','RESPONSE_RECEIVED','PENDING')` for the reconciler.

**`customer_core.enach_api_log`** — insert-only, mirroring `payment_gateway_api_log`:
`id, ref_no, sbi_ref_no, api_name ('REGISTER_REQUEST'|'REGISTER_RESPONSE'|'DOUBLE_VERIFICATION'),
direction ('OUTBOUND'|'INBOUND'), http_status, request_payload JSONB, response_payload JSONB,
checksum_valid BOOLEAN, error_message, created_at`.

Store the **encrypted** payload plus a **masked** decrypted copy (account number → last 4 only).

### 6.4 Workflows

| Workflow | Awaited? | Steps |
| --- | --- | --- |
| `EnachInitiateWorkflow` | Yes (handler waits) | Create SR row → INSERT mandate `INITIATED` → build pipe string → MD5 → AES → log OUTBOUND → return `{ref_no, post_url, merchant_code, encdata}` → mark `REDIRECTED` |
| `EnachResponseWorkflow` | Yes (fast, single write) | Decrypt → verify checksum → match `ref_no` + `amount` → log INBOUND → set `RESPONSE_RECEIVED` / `FAILED` |
| `EnachDoubleVerificationWorkflow` | **No** — started, not awaited | Wait `dv.initialdelay` → POST DV (Table 10 or 11 shape) → decrypt + checksum → compare status **and** amount with the stored response → set `SUCCESS`/`FAILED`/`PENDING` + `verification_status`; retry with backoff up to `dv.maxattempts` while `PENDING` |

Plus a **reconciliation sweep** (Temporal schedule or cron, `dv.reconcileinterval`): pick up rows
stuck at `REDIRECTED` past the agreed TAT — the customer closed the tab, or the response POST was
lost — and run Double Verification with the Table 11 (no-response) request shape. This is the
mechanism that closes SRGD §II's "irrespective of the reception/non reception of the responses".

Activity options: mirror `paymentActivityOptions` (20s StartToClose, 3 attempts) for request-path
activities; longer backoff for the DV workflow since it is off the request path.

### 6.5 Status model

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
**A mandate is only shown to the customer as registered when `status = SUCCESS` AND
`verification_status = VERIFIED`.** A `MISMATCH` must raise an operational alert, not be
auto-resolved.

### 6.6 Routes (`serverHandler.New("Enach").SetPrefix("/v1")`)

| Method | Path | Purpose |
| --- | --- | --- |
| POST | `/v1/enach/mandate/initiate` | Returns `{ref_no, post_url, merchant_code, encdata, service_request_id}` |
| POST | `/v1/enach/mandate/response` | Relay of SBI's return POST; body `{merchant_code, encdata}`; returns normalised status |
| POST | `/v1/enach/mandate/verify` | On-demand Double Verification / status enquiry by `ref_no` |
| GET | `/v1/enach/mandates` | List for the session's customer (filters: `status`, `policy_number`, `limit`) |
| GET | `/v1/enach/mandate/{ref_no}` | Single mandate detail |

Full paths from the portal: `${BASE_URL}/becrmpliportal/v1/enach/...` via `getCrmPortalClient()`.

Idempotency: `ref_no` is unique; a repeated `/response` for the same `ref_no` is a no-op returning
the stored status (SBI can redeliver). `/initiate` called twice for the same in-flight SR should
return the existing `INITIATED`/`REDIRECTED` row rather than minting a second `ref_no`.

---

## 7. Frontend implementation (`plicustomerportal-frontend`)

### 7.1 New files

```
src/lib/enach-constants.js
    FREQUENCY_OPTIONS (NPCI codes + labels), SEQ_TYPES, AMOUNT_TYPES, ACCOUNT_TYPES,
    ENACH_STATUS, STATUS_BADGE_VARIANT, FIELD_LIMITS, POLL_SCHEDULE

src/services/service-requests/enach-service.js          ("use server")
    initiateEnachMandate(payload)   -> POST /enach/mandate/initiate
    submitEnachResponse(payload)    -> POST /enach/mandate/response
    verifyEnachMandate(refNo)       -> POST /enach/mandate/verify
    listEnachMandates(params)       -> GET  /enach/mandates
    getEnachMandate(refNo)          -> GET  /enach/mandate/{ref_no}

src/features/enach-registration/
    EnachRegistrationController.jsx      wires model → view
    EnachRegistrationModel.js            step state, validation, submit, redirect trigger
    EnachRegistrationView.jsx            JSX only
    enach-registration-helpers.js        payload builder, date/amount formatters, validators
    components/PolicySelectCard.jsx
    components/MandateDetailsForm.jsx    frequency, dates, amount type, collection/max amount
    components/BankDetailsForm.jsx       A/c no, IFSC (+ lookup), A/c type, holder name
    components/ReviewConsentCard.jsx     summary + Re. 1 debit consent checkbox
    components/SbiRedirectForm.jsx       hidden auto-submit form (merchant_code + encdata)
    components/MandateStatusCard.jsx     polling status view
    index.js

src/features/enach-status/                (or reuse MandateStatusCard under the same feature)

src/app/(controller)/pli-customer/service-requests/enach-registration/page.js
src/app/(controller)/pli-customer/service-requests/enach-registration/status/page.js
src/app/api/enach/return/route.js         accepts SBI's cross-site POST
```

Keep every file under the 500-line limit and follow the MVC split in `CLAUDE.md` —
view holds no logic, model holds no JSX.

### 7.2 Screen flow

1. **Step 1 — Policy & bank.** Select policy (from `my-policies`), debtor name, account number,
   account type, IFSC with live lookup showing bank + branch. Prefill from the customer's saved
   bank details where available, but **never prefill a hardcoded account number** (delete the
   `payment-method-helpers.js` defaults).
2. **Step 2 — Mandate terms.** Frequency (mapped from the policy's premium mode), first collection
   date (default: next premium due date), final collection date (default: maturity date),
   amount type, collection/max amount.
3. **Step 3 — Review & consent.** Read-only summary + an explicit checkbox:
   *"I authorise a one-time debit of ₹1 towards mandate registration charges, and authorise
   Department of Posts to debit my account as per the mandate above."*
   Submit → `initiateEnachMandate`.
4. **Step 4 — Redirect.** Render `SbiRedirectForm` with `merchant_code` + `encdata` and
   auto-submit it on mount, **top-level, same tab** (`method="post"`, no `target="_blank"` — the
   return POST must land back in the customer's primary window). Show a "Redirecting you to SBI…"
   interstitial with a manual Continue button as the no-JS fallback.
5. **Step 5 — Status.** After SBI posts back, `/api/enach/return` redirects here with `ref_no`.
   Show `PENDING` with a polling loop on `verifyEnachMandate(refNo)` — 5s, 10s, 20s, 30s, 30s…
   capped at ~3 minutes; then "we'll notify you" with the SR ticket number. Terminal states show
   the UMRN / NPCI reference and the SR ticket.

### 7.3 The return URL — the one genuinely tricky bit

SBI performs a **cross-site form POST** to our return URL. Consequences to design for:

- It must be a **route handler that accepts POST** with `application/x-www-form-urlencoded`
  (`src/app/api/enach/return/route.js`), not a page.
- `SameSite=Lax` session cookies are **not** sent on a cross-site POST. The handler therefore
  cannot rely on the customer's session; it identifies the transaction by `ref_no` from the
  decrypted payload. Do not attempt to authenticate this request as the customer.
- It must never trust the payload — it relays `{merchant_code, encdata}` to
  `POST /v1/enach/mandate/response` and lets the backend decrypt/verify. **No decryption key ever
  reaches the browser or the Next.js layer.**
- It then returns a **303 redirect** to
  `/pli-customer/service-requests/enach-registration/status?ref=<ref_no>` so the browser lands on
  a normal GET page with cookies restored.
- `src/middleware.js` already excludes `/api` from its matcher, so no middleware change is needed
  — but the **status page** lives under `(controller)/pli-customer/...`, whose Keycloak guard is
  in `src/app/(controller)/layout.js`. Verify the guard tolerates the post-redirect landing (the
  customer is still signed in; the GET carries cookies normally). If the session expired during
  the bank leg, redirect to login with the `ref` preserved as a return-to param.
- Register the exact per-environment URL with SBI (§3 item 7).

### 7.4 Validation rules (client + mirrored server-side)

| Field | Rule |
| --- | --- |
| IFSC | exactly 11 chars, `^[A-Z]{4}0[A-Z0-9]{6}$`, must resolve via `getBankByIfsc` |
| Debtor A/c | numeric-ish, ≤ 35 chars, re-enter-to-confirm field |
| Debtor name | ≤ 40 chars, letters/spaces/dots |
| Email | ≤ 40 chars, valid format, mandatory |
| Mobile | exactly 10 digits, mandatory |
| Frequency | one of the 9 NPCI codes; mandatory when `SeqTp=RCUR` |
| `FrstColltnDt` | ≥ today + N days (confirm N with SBI), ≤ `FnlColltnDt` |
| `FnlColltnDt` | ≤ policy maturity date; blank ⇒ until cancelled (warn the customer) |
| `ColltnAmt` / `MaxAmt` | > 0, 2 decimals; exactly one required per `amount_type` |
| Consent | must be checked before submit is enabled |

### 7.5 Changes to the existing `payment-method` feature

- **Delete `withMockFallback` and the `MOCK_*` constants.** Show a real error state instead.
- Repoint `payment-method-service.js` from `getCollectionsClient()` + `/v1/channels/enach/*` to
  `getCrmPortalClient()` + `/v1/enach/*`.
- Remove `RegisterMandateModal.jsx` — the "New mandate" button links to the new multi-step flow.
- **Hide the Revoke button** until a revoke contract exists (out of scope; today it calls a
  non-existent endpoint and the mock fallback makes it *look* like it succeeded).
- Extend the table with `UMRN / NPCI ref`, `Verification` and `Ticket no` columns.
- Update the page's `apiHint` string and the SSR prefetch to the new endpoints.

### 7.6 Navigation

**Finding:** the existing e-NACH screen is currently **orphaned** — nothing in the app links to
`/pli-customer/service-requests/payment-method`, and
`/pli-customer/service-requests/page.js` is just a `redirect("/pli-customer/claim")`. So the new
flow needs a real entry point, not just a route:

- Add a tile to `src/lib/home-constants.js` (the dashboard grid — same shape as the existing
  `payments` / `customer-bank-details` entries) pointing at
  `${PLI_BASE_PATH}/service-requests/enach-registration`.
- Add "Auto-Debit (e-NACH) mandates" to the `raise-service-request` hub so it sits with the other
  service requests.
- Ensure the resulting SR appears in `my-service-requests` with its ticket number.
- Confirm placement with the Figma/design owner before wiring — the service-request hub structure
  is mid-migration.

---

## 8. Service-request integration

Register a new request type (e.g. `ENACH_REG`) in the service-request domain so the mandate gets a
ticket number, audit trail and status tracking like every other NFS journey:

- Ticket: `NFS-ENACH_REG-{YYYYMMDD}-{SEQ6}` (BR-NFS-011).
- SR status mapping: `INITIATED/REDIRECTED` → *In Progress*; `SUCCESS`+`VERIFIED` → *Completed*;
  `FAILED`/`REJECTED`/`EXPIRED` → *Rejected/Failed* with `status_desc` as the reason.
- **No CPC data-entry / QC / approval stage** — the bank is the approver. Do not route this
  through the human approval workflow.
- Audit log entry on every state transition (BR-NFS-016).
- Store `workflow_id` / `workflow_run_id` on the SR row, per house convention.

---

## 9. Security & compliance (SRGD Annexure C — Vendor Site Compliance Certificate)

1. **No net-banking credentials, PIN, or card data are ever captured at our end.** The customer
   authenticates only on SBI's page. Nothing in our forms may collect INB username/password.
2. **AES key handling** — key file mounted as a secret, `0400`, read once at startup, never
   logged, never in git, never sent to the frontend. Rotate on SBI's instruction.
3. **Encryption is backend-only.** Unlike the PMTGW flow (where `indent_id` is encrypted in the
   browser via `src/utils/encryptionEpay.js`), the e-mandate payload contains the customer's bank
   account number and the shared merchant key — it must never be constructed or encrypted
   client-side.
4. **Account number at rest** — store full `debtor_acc_no` only if a downstream process needs it;
   otherwise store last 4 + a hash. Mask in all logs, API responses and MIS displays.
5. **Audit trail** — `enach_api_log` gives the "sufficient logs for all transactions" evidence the
   VSCC asks for. Insert-only, retained per DoP policy.
6. **TLS** — outbound calls to SBI over TLS with certificate verification on; no
   `InsecureSkipVerify` even in dev.
7. **Checksum-before-status** — never read `status` from a payload whose checksum failed; log and
   fail closed.
8. **Replay** — a second `/response` for a `ref_no` already terminal is logged and ignored.
9. **Rate limiting** on `/initiate` per customer (each attempt is a Re. 1 debit exposure).

---

## 10. Phased delivery

| Phase | Work | Depends on |
| --- | --- | --- |
| **0** | SRGD signing, merchant code + key, utility/category codes, pooling a/c, VSCC, return-URL whitelisting, UAT creds | Bank/NPCI — **start now, it gates everything** |
| **1** | Backend crypto utils + pipe-string builder + **unit test against SBI's sample vectors**; `sbi_emandate_client`; migration 038; domain/DTO/repo | Phase 0 items 2–3 |
| **2** | `/initiate` + `/response` routes, workflows, activities, bootstrap wiring, `enach_curls.sh` | Phase 1 |
| **3** | Frontend: constants, service module, MVC feature, 5 screens, `/api/enach/return`, middleware exemption, nav tile | Phase 2 contract (can start against a stub) |
| **4** | Double Verification workflow + reconciliation sweep + mismatch alerting | Phase 2 |
| **5** | Repoint & de-mock the `payment-method` mandate register; SR type + ticketing; my-service-requests entry | Phase 3 |
| **6** | *Optional / later:* T+1 MIS ingestion (email / MIS portal / web-service), mandate amend + revoke, debit collection file to FAST Plus | Business decision |

A useful sequencing trick: build Phase 1's crypto against the SRGD's published sample vectors
before Phase 0 completes — that work needs no bank credentials and de-risks the longest pole.

---

## 11. Open questions for SBI / CMP

1. **Exact wire parameter names** for the NPCI block (`Debtor AccNo`, `Debtor Bank IFSC`,
   `FrstColltnDt`, …) — the SRGD tables use display names with spaces. Request a signed sample
   request string and a sample `encdata` we can decrypt as a conformance test.
2. Is `returnurl` passed **inside** the encrypted request string (as the SRGD's generic example
   shows) or configured statically at SBI's end? Both, or one?
3. Confirm key derivation: is the AES key the **raw first 16 bytes** of the key file (per the
   .NET/PHP samples) and **IV = key**? Any environment where this differs?
4. Does the registration response carry the **authentication mode** used (INB / Debit Card /
   Aadhaar) and, for OFF-US, the **UMRN** — or is UMRN only available in the T+1 MIS?
5. **Agreed TAT** for the final response, and the correct request shape (Table 10 vs 11) once TAT
   has elapsed.
6. Is the **Mandate Status Enquiry API** (referenced in the Aadhaar flow doc, step 15) the same
   endpoint as Double Verification, or a separate one with its own contract?
7. Minimum gap between today and `FrstColltnDt` (NPCI presentment lead time).
8. Behaviour when `FnlColltnDt` is blank — confirm "until cancelled" and what the customer is told.
9. Permitted `CatCode`/`CatDesc` for life-insurance premium collection.
10. Is the Re. 1 registration charge debited on **every attempt** or only on success? This changes
    both the consent wording and the rate-limit design.
11. Failure taxonomy — the list of `status_desc` values, so we can map bank reasons to customer-
    friendly messages instead of surfacing raw bank text.

---

## 12. Definition of done

- [ ] Crypto utils pass the SRGD's published sample vectors (MD5 + AES round-trip).
- [ ] A UAT mandate registers end-to-end: ON-US (SBI debtor) **and** OFF-US (non-SBI debtor).
- [ ] Double Verification runs for every attempt, including one where the browser response is
      deliberately dropped (close the tab mid-flow) — reconciler picks it up.
- [ ] Checksum-mismatch and amount-mismatch paths are covered by tests and fail closed.
- [ ] No mock fallback anywhere in the e-NACH path; API failure shows an error state.
- [ ] No account number, key material, or decrypted payload appears unmasked in any log.
- [ ] SR ticket is created, visible in my-service-requests, and reaches a terminal state.
- [ ] Repeated `/response` delivery for the same `ref_no` is idempotent.
- [ ] VSCC evidence items (§9) signed off by the security consultant.
