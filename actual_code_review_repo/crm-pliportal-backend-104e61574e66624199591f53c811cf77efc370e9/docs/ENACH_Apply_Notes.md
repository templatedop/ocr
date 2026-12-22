# e-NACH backend — what was applied

Applied directly to `crm-pliportal-backend` on branch `dev_suvarna`. Nothing here
is pending; this is a record of what changed and what to check before the first
build.

Superseded the earlier hand-off version of this file — the three items it flagged
as "verify at first build" were all checked against the repo and are resolved
(§4).

---

## 1. New files (27)

```
utils/sbicrypto/       aes.go  checksum.go  pipestring.go  mask.go  sbicrypto_test.go
core/domain/           enach_mandate.go  enach_validate.go  enach_validate_test.go
core/dto/              enach.go
client/                sbi_emandate_fields.go  sbi_emandate_client.go  sbi_emandate_fields_test.go
repo/postgres/         enach_mandate_repo.go  enach_mandate_queries.go  enach_api_log_repo.go
activities/            enach_activities.go  enach_helpers.go  enach_dv_activities.go  enach_status_test.go
workflows/             enach_types.go  enach_workflow.go
handler/               enach.go  enach_response.go  request_enach.go
handler/response/      enach.go
bootstrap/             enach_bootstrap.go
migrations/            038_enach_mandate.sql
enach_curls.sh
docs/                  ENACH_Backend_Implementation.md  enach_block.snippet.yaml
```

## 2. Modified files (7)

**`bootstrap/bootstrapper.go`** — seven additive edits: the two repositories, the
four `Enach*` workflows, the `SBIEMandateClient` provider, three worker
constructor parameters, five activity registrations, the `OnStart` call to
`startEnachReconciliationWorkflow`, and the handler. The two functions that call
needs live in the new `bootstrap/enach_bootstrap.go`, keeping this file's growth
to ~59 lines — it was already at 597, over the 500-line rule in `CLAUDE.md`.

**`repo/postgres/service_request.go`** — `ENACH_REG` → `ENA` in
`GenerateTicketNumber`, giving `NFS-ENA-{YYYYMMDD}-{SEQ6}`.

**`configs/config{,.dev,.sit,.ims-stg,.prod}.yaml`** — the `enach:` block
appended to each. `config.prod.yaml` points at the **production** SBI endpoints
(`merchant.onlinesbi.com`); the other four at UAT. Pre-existing keys in all five
files were verified intact afterwards.

Both modified Go files were re-staged after editing and pass `gofmt -l -e`, so
they parse cleanly and are correctly formatted.

## 3. Cleanup

`_to_delete/.enach_deliver.zip` is the transfer archive. `device_bash` cannot
delete files on your machine, so delete that folder yourself.

---

## 4. Verified against the repo (previously open)

- **`domain.AuditLog.PerformedByID` is `string`** — `core/domain/audit_log.go:40`.
  The `strconv.FormatInt` in `createServiceRequest` is correct. `InitiatedBy`
  (`int64`), `CreatedBy` (`string`), `AuthMethod` (`string`) also match.
- **`OTP` is a valid auth method** — already used as a literal by existing
  service-request code, and added to `auth_method_enum` by migration 022. The
  SLA CHECK in migration 018 only requires `sla_deadline` for `MANUAL`, so an
  `OTP` row with no SLA is valid. `enach.authmethod` remains config-overridable.
- **No identifier collisions** — a repo-wide scan for every `enach*`/`Enach*`/
  `SBIEMandate*`/`sbicrypto` symbol returned zero pre-existing matches.

## 5. Before the first build

```bash
go build ./...
go test ./utils/sbicrypto/... ./core/domain/... ./client/... ./activities/... -v
```

45 test functions, mostly table-driven. 44 pass in my sandbox; one deliberately
skips — `TestSRGDSampleVector`, the SRGD Annexure II conformance gate, which
cannot run until SBI supplies the merchant key.

The one thing I could **not** do is compile against the real dependency
versions: this session has no route to `gitlab.cept.gov.in` or the Go module
proxy. I stubbed the external packages and type-checked every new file plus the
new bootstrap logic against those stubs (`go build` and `go vet` clean), and the
pure-logic tests genuinely execute. So `go build ./...` on your machine is the
first real compile.

## 6. Migration

```
migrations/038_enach_mandate.sql
```

`SECTION 1` runs `ALTER TYPE ... ADD VALUE` for `ENACH_REG` and **must not run
inside a transaction** — the same split `030_bank_detail_nfs.sql` documents.
`SECTION 2` is transactional.

Creates `enach_mandate` (one row per registration *attempt*), insert-only
`enach_api_log`, and `enach_ref_sequence` (the per-day counter behind
`PLIEN{YYYYMMDD}{SEQ6}`). The FK to `service_request.request_id` is added in a
guarded `DO` block that raises a `NOTICE` and skips rather than aborting if that
column's type differs between environments.

## 7. Before anything can be tested against SBI

All Phase 0, all blocking, none of it code: `merchantcode`, the key file at
`keypath`, `id` (18-digit NPCI corporate ID), `catcode`, `catdesc`.

Until they exist the service boots normally and e-NACH alone returns `503`
("not available yet") rather than sending a payload the bank cannot read.

**Do not commit a merchant key.** `keypath` expects a mounted secret, mode 0400;
the inline `key` option is for local dev only.

The day the key arrives, run the conformance gate first:

```bash
ENACH_SRGD_SAMPLE_KEY_FILE=/path/to/MERCHANT.key go test ./utils/sbicrypto/... -run TestSRGDSampleVector -v
```

A failure means our key derivation (first 16 bytes, zero-padded, IV = key) does
not match SBI's, and per the plan that is the single most common cause of a
failed site-to-site go-live. Everything else is downstream of it.

## 8. Not included

- The whole frontend (plan §7), including `src/app/api/enach/return/route.js` —
  the genuinely tricky piece, since SBI cross-site POSTs there with no session
  cookies and it must relay `{merchant_code, encdata}` without decrypting.
- De-mocking `src/features/payment-method` (plan §7.5). Worth doing on its own
  merits: `withMockFallback` currently fabricates an ACTIVE SBI mandate when the
  API is down, which in a payments screen is a defect, not a fallback.
- Routing `MISMATCH` to an operational alert — the DB queue and the `log.Error`
  exist, the paging integration does not.
- Mapping mandate terminal states onto service-request statuses.
- Mandate amend/revoke, debit collection, T+1 MIS — out of scope per plan §1.

`docs/ENACH_Backend_Implementation.md` §4 documents the five invariants worth
protecting in code review; §11 carries this list with more detail.
