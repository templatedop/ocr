# e-NACH Mandate Registration — Backend Implementation

Implements the backend half of `ENACH_Registration_Implementation_Plan.md`
(migration 038). Registration only — debit execution, mandate amend/revoke and
T+1 MIS ingestion remain out of scope.

Companion to `PMTGW_Backend_Implementation.md`, whose conventions this follows
deliberately: insert-the-row-before-the-outbound-call, an insert-only API log,
and "await the fast workflow, start the slow one".

---

## 1. Status — what is built, what is blocked

| Phase | Scope | State |
| --- | --- | --- |
| 1 | `utils/sbicrypto` — AES-128-CBC (IV = key), MD5 checksum, pipe-string builder/parser, masking | **Done**, unit-tested |
| 2 | Migration 038, domain, DTOs, repositories | **Done** |
| 3 | SBI client, activities, workflows, handlers, routes, config, bootstrap wiring | **Done** |
| 4 | Double Verification, reconciliation sweep, `/verify`, curls, this doc | **Done** |
| 0 | Bank/NPCI onboarding — merchant code, key file, utility/category codes, pooling a/c, return-URL whitelisting, VSCC, UAT creds | **BLOCKING — not ours** |

The service boots and every other journey works without Phase 0. e-NACH reports
itself unavailable (`503`) until the merchant key and code are configured, rather
than sending a payload SBI cannot read.

### The one gate that must pass before go-live

`utils/sbicrypto/sbicrypto_test.go` contains `TestSRGDSampleVector`, which
asserts the SRGD Annexure II vector:

```
"This message is encrypted"  ->  "J8FsLHLjrVONxE7TSy5YlyvBxhozr+/q2jGXMcZJlLI="
```

The SRGD publishes the plaintext and ciphertext but **not the key**, so the test
**skips** until the SBI key file exists. Run it the day the key arrives:

```bash
ENACH_SRGD_SAMPLE_KEY_FILE=/path/to/MERCHANT.key go test ./utils/sbicrypto/... -run TestSRGDSampleVector -v
```

A failure means our key derivation (first 16 bytes, zero-padded, IV = key) does
not match SBI's. **Do not proceed to integration testing** — per the plan this is
the single most common cause of a failed SBI site-to-site go-live. The other 17
tests in that file pin the algorithm itself and pass today.

---

## 2. Files

```
utils/sbicrypto/aes.go                  AES-128-CBC encrypt/decrypt, PKCS7, IV = key
utils/sbicrypto/checksum.go             MD5Hex, EqualChecksum
utils/sbicrypto/pipestring.go           Build/Parse/AppendChecksum/VerifyChecksum/Lookup
utils/sbicrypto/mask.go                 MaskAccount, Last4, MaskPipeString
utils/sbicrypto/sbicrypto_test.go       SRGD vector gate + 17 algorithm/behaviour tests

core/domain/enach_mandate.go            EnachMandate, EnachAPILog, statuses, NPCI code sets
core/domain/enach_validate.go           ValidateMandateInput, IFSC rules, ON-US/OFF-US, wire formatting
core/domain/enach_validate_test.go      ~40 validation cases
core/dto/enach.go                       request/result/view DTOs

client/sbi_emandate_fields.go           wire field names (config-overridable) + ordered request assembly
client/sbi_emandate_client.go           BuildRegistrationForm, DecryptPayload, PostDoubleVerification
client/sbi_emandate_fields_test.go      field ORDER, Table 10/11 shapes, override handling

repo/postgres/enach_mandate_repo.go     lifecycle writes + reconciliation queries
repo/postgres/enach_api_log_repo.go     insert-only audit trail

activities/enach_activities.go          BuildMandateRequestActivity, PersistMandateResponseActivity
activities/enach_helpers.go             config snapshot, request mapping, response parsing, status mapping
activities/enach_dv_activities.go       DoubleVerificationActivity, MarkVerificationExpired, sweep query

workflows/enach_types.go                workflow inputs/results
workflows/enach_workflow.go             Initiate / Response / DoubleVerification / Reconciliation

handler/enach.go                        routes + initiate / verify / list / get
handler/enach_response.go               the return-URL relay (thin, like payment_callback.go)
handler/request_enach.go                request DTOs
handler/response/enach.go               response DTOs + the masked customer view

migrations/038_enach_mandate.sql        enach_mandate, enach_api_log, enach_ref_sequence, ENACH_REG enum
enach_curls.sh                          all five routes + negative cases + DB verification queries
```

---

## 3. Routes

| Method | Path | Awaits a workflow? | Notes |
| --- | --- | --- | --- |
| POST | `/v1/enach/mandate/initiate` | Yes | Returns `{ref_no, post_url, merchant_code, encdata, ticket_number}` |
| POST | `/v1/enach/mandate/response` | Yes (fast) | Relay of SBI's cross-site POST; starts DV without awaiting it |
| POST | `/v1/enach/mandate/verify` | Yes (1 attempt) | On-demand DV for the status page's polling loop |
| GET | `/v1/enach/mandates` | — | Mandate register; `registered_only=true` for live mandates |
| GET | `/v1/enach/mandate/{ref_no}` | — | Detail |

From the portal: `${BASE_URL}/becrmpliportal/v1/enach/...` via `getCrmPortalClient()`.

**Registration is a browser redirect, not a server-to-server call.** `/initiate`
returns ciphertext for the portal to auto-submit as a form POST to SBI. The only
server-to-server call we make is Double Verification.

---

## 4. Five invariants, and where each is enforced

These are the things that must not regress. Each has exactly one enforcement
point so it cannot be forgotten at a call site.

### 4.1 A mandate is registered only when SUCCESS **and** VERIFIED

`domain.IsMandateRegistered(status, verificationStatus)` — the only predicate
allowed to tell a customer their mandate is live, surfaced as `registered` on
every response and computed in `response.NewEnachMandateView`.

The browser response is **provisional by contract**. SRGD Part-II §II: "in case
of parameters are matching only the facility will be released". A `SUCCESS` whose
Double Verification has not yet agreed is not a registered mandate, and the
relay endpoint therefore always returns `registered: false`.

### 4.2 Never read `status` from a payload whose checksum failed

`sbicrypto.VerifyChecksum` is consulted before any status read, in both
`PersistMandateResponseActivity` and `DoubleVerificationActivity`. On failure the
code writes the audit row (`checksum_valid = false`) **and then fails closed**. A
payload with no `checkSum` segment at all is a failure, not a pass.

`SELECT ... FROM enach_api_log WHERE checksum_valid = FALSE` is an incident
query, not a noise query.

### 4.3 The full debtor account number never leaves the backend

- API responses: `dto.EnachMandateView` has `debtor_acc_masked` and no field for
  the full number.
- Audit log: `sbicrypto.MaskPipeString` is applied to every payload before it
  reaches `enach_api_log`.
- Log lines: only `ref_no` / `sbi_ref_no` are ever formatted into them.
- DB: a CHECK constraint keeps `debtor_acc_last4` consistent with
  `debtor_acc_no`, so a masked read path cannot disagree with the stored value.

`enach_curls.sh db` includes a leak-check query that must return zero rows.

### 4.4 The AES key stays in this service

Held in an **unexported** field of `SBIEMandateClient`, read once at
construction, never logged, never serialised, never returned. There is no code
path from an HTTP response to the key. Unlike the PMTGW flow — where `indent_id`
is encrypted in the browser — the e-mandate payload contains the customer's bank
account number and the shared merchant key, so all encryption is backend-only.

### 4.5 Every attempt is verified, whether or not a response arrived

Two paths, because one is not enough:

1. `MandateResponse` starts `EnachDoubleVerificationWorkflow` when a response
   arrives.
2. `EnachReconciliationWorkflow` sweeps every `enach.dv.reconcileinterval` for
   rows stuck at `REDIRECTED`/`RESPONSE_RECEIVED`/`PENDING` past the agreed TAT,
   and verifies them with the SRGD **Table 11** (no-response) request shape.

Path 2 is the only thing that recovers the customer who closed the tab and the
response POST lost in transit. Disabling it (`dv.reconcileenabled: false`)
breaches the SRGD's "irrespective of the reception/non reception of the
responses" requirement — incident use only.

---

## 5. Status model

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

Two decisions worth knowing about:

**An unknown bank status maps to `PENDING`, never to `SUCCESS` or `FAILED`.** The
failure taxonomy is still open with SBI (plan §11.11), and an unrecognised status
must not be read as a registered mandate — nor written off as a failure, since
the customer may have been debited. `enachMapBankStatus` handles this.

**`EXPIRED` says "unknown", not "failed".** When verification is exhausted the
status description states that the position could not be established and needs
manual confirmation with SBI. Telling a customer their mandate failed when the
bank may have registered it — and taken Re. 1 — is the worse error.

**`MISMATCH` is never auto-resolved.** When the browser response and Double
Verification disagree, the mandate status is left untouched: we genuinely do not
know which to believe, and guessing is what §II forbids. A partial index
(`idx_enach_mandate_mismatch`) makes the queue trivially listable.

---

## 6. Money-safety controls

Each registration attempt is a **real Re. 1 debit** against the customer, so
duplicate suppression here is a financial control, not a UX nicety.

| Control | Mechanism |
| --- | --- |
| Double-clicked submit | Temporal workflow ID `enach-initiate-{customerID}-{policy}` collapses concurrent submits onto one execution |
| Reload / retry of an in-flight attempt | `FindActiveForCustomerPolicy` reuses the existing `ref_no` and rebuilds the payload rather than minting a second reference |
| Sustained retries | `enach.ratelimit.maxattempts` per `enach.ratelimit.window`, counted from the DB |
| SBI redelivering a response | `ref_no` is UNIQUE and the update is guarded against terminal statuses; a replay returns the stored outcome and starts no second verification chain |
| Rebuild reproducing wrong terms | Corporate values are snapshotted onto the row at request time and replayed from it, never re-read from live config |

Open question 10 in the plan — whether the Re. 1 charge applies on every attempt
or only on success — changes how aggressive the rate limit should be. Confirm it
with SBI before go-live and revisit `enach.ratelimit.*`.

---

## 7. Config

The full annotated block is in `configs/enach_block.yaml`; paste it into each of
`config.yaml`, `config.dev.yaml`, `config.sit.yaml`, `config.ims-stg.yaml` and
`config.prod.yaml`, adjusting URLs per environment.

Values SBI must supply before anything can be tested: `merchantcode`, the key
file at `keypath`, `id` (18-digit NPCI corporate ID), `catcode`, `catdesc`.

Two deliberate config-driven unknowns, both from plan §11:

- **`fieldnames`** — the SRGD documents the NPCI block with display names
  containing spaces (`Debtor AccNo`), and the true wire names are unconfirmed. A
  correction from SBI is a config change, not a code change. An unknown logical
  key here is a **startup error**, so a typo cannot silently do nothing.
- **`returnurlinencdata`** — whether `returnurl` travels inside the encrypted
  string or is registered statically at SBI's end.

`id`, `utilcode` and `creditoraccno` all carry the same NPCI value per Table 6.
Set `id` only; the other two inherit it, which makes it impossible to configure
the three inconsistently.

---

## 8. Bootstrap wiring

Added to `bootstrap/bootstrapper.go`:

- `FxRepo`: `NewEnachMandateRepository`, `NewEnachAPILogRepository`
- `FxTemporal` providers: `NewSBIEMandateClient` from the `enach:` block
- Workflow registry: `EnachInitiateWorkflow`, `EnachResponseWorkflow`,
  `EnachDoubleVerificationWorkflow`, `EnachReconciliationWorkflow`
- Activity registration: `BuildMandateRequestActivity`,
  `PersistMandateResponseActivity`, `DoubleVerificationActivity`,
  `MarkVerificationExpiredActivity`, `FindReconciliationCandidatesActivity`
- `FxHandler`: `NewEnachHandler`
- Lifecycle `OnStart`: the reconciliation sweep is started as a **cron
  workflow** (`enach.dv.reconcileinterval`), using the same
  `WorkflowExecutionAlreadyStarted`-tolerant pattern as
  `startPolicyMappingWorkflow`, so repeated restarts do not stack schedules.

A missing merchant key is intentionally **not fatal at startup** — the service
logs it and boots, and e-NACH alone reports unavailable.

---

## 9. Migration 038

`SECTION 1` extends `customer_core.request_type_enum` with `ENACH_REG` and must
run **outside a transaction**, exactly like `030_bank_detail_nfs.sql`. `SECTION 2`
is transactional.

Also required in `repo/postgres/service_request.go`: the `ENACH_REG` case in
`GenerateTicketNumber`, mapping to the `ENA` type code →
`NFS-ENA-{YYYYMMDD}-{SEQ6}`. Without it, ticket generation returns
"unsupported request type" and mandates are created without tickets (non-fatal
by design, but wrong).

Tables:

- **`enach_mandate`** — one row per registration ATTEMPT, not per active
  mandate. A customer who fails twice and succeeds on the third try has three
  rows, and the first two must stay auditable with their own failure reasons.
- **`enach_api_log`** — insert-only; the VSCC's "sufficient logs for all
  transactions" evidence. Never UPDATE or DELETE.
- **`enach_ref_sequence`** — per-day counter behind
  `ref_no = PLIEN{YYYYMMDD}{SEQ6}`, incremented under a row lock so concurrent
  initiates serialise on it instead of colliding on `UNIQUE(ref_no)`.

The FK from `enach_mandate.request_id` to `service_request.request_id` is added
in a **guarded `DO` block**: that column is declared VARCHAR in the environments
this was written against but has been seen as UUID elsewhere, and an unguarded
inline `REFERENCES` would abort the whole migration on a type mismatch. If the
`NOTICE` fires, align the types and add the constraint by hand — the application
depends on the value, not the constraint.

---

## 10. Testing

```bash
go test ./utils/sbicrypto/... ./core/domain/... ./client/... -v
./enach_curls.sh                       # happy path + negatives
./enach_curls.sh db                    # verification queries incl. the leak check
```

The end-to-end flow cannot be driven by curl alone: step 2 is a browser POST
where the customer authenticates on SBI's own page. What curl covers is
initiate → simulate the return POST → verify. Simulating the return POST needs an
`encdata` encrypted with the merchant key, so ask SBI for the signed sample
(plan §11.1) — it doubles as a conformance test for our parser.

### Definition of done (plan §12) — backend items

- [x] Crypto utils pin the algorithm; SRGD vector test wired and gated on the key
- [ ] SRGD Annexure II vector passes with SBI's real key ← **needs Phase 0**
- [ ] UAT mandate registers end-to-end, ON-US **and** OFF-US ← **needs Phase 0**
- [x] Double Verification runs for every attempt, including no-response, via the reconciler
- [x] Checksum-mismatch and amount-mismatch paths fail closed and are covered
- [x] No account number, key material or decrypted plaintext appears unmasked in any log
- [x] SR ticket created and linked (`ENACH_REG` / `NFS-ENA-…`)
- [x] Repeated `/response` delivery for the same `ref_no` is idempotent
- [ ] Deliberately dropped browser response recovered by the reconciler ← **integration test, needs Phase 0**
- [ ] VSCC evidence items signed off by the security consultant

---

## 11. Follow-ups this implementation does not cover

1. **Frontend** (plan §7) — the MVC feature, the five screens, and critically
   `src/app/api/enach/return/route.js`, which must accept SBI's cross-site POST
   with `application/x-www-form-urlencoded`, relay `{merchant_code, encdata}` to
   `/v1/enach/mandate/response`, and 303-redirect to the status page. It must
   never attempt to decrypt anything.
2. **De-mocking `payment-method`** (plan §7.5) — `withMockFallback` currently
   fabricates an ACTIVE SBI mandate when the API is down. That is a defect in a
   payments screen, and it should be deleted as part of repointing the screen at
   these endpoints. The Revoke button must be hidden until a revoke contract
   exists.
3. **MISMATCH alerting** — the DB queue and the loud `log.Error` exist, but
   routing that to whatever DoP uses for operational alerts is not wired.
4. **SR status transitions** — the SR row is created, but mapping mandate
   terminal states onto SR statuses (`SUCCESS`+`VERIFIED` → Completed, etc.) is
   not yet wired to `ServiceRequestRepository.UpdateStatus`.
5. The 11 open questions in plan §11, of which items 1, 2, 7, 10 and 11 have
   config or code affordances waiting for answers.
