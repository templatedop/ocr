# Retiring `customer_core.customer_kyc`

## Decision
`customer_kyc` is removed. `customer_document` already carries `customer_id`
(migration 034), so the table's only live job — mapping `customer_id` to the KYC
`req_id` so customer-create documents can be found — is redundant.

Alternative considered: merge the other way and keep `customer_kyc` as a
customer-level KYC record (the CPC design in `001_cpc_kyc.sql`). Rejected: nothing
reads the identifier columns (`aadhaar`, `pan`, …) — hashes/masked values live in
`customer_identity` — and the CPC save path was already disabled.

## How it works now
1. `POST /customer/create` (and `/customer/create-with-document`) starts
   `CustomerCreateWorkflowSplit`.
2. `CustomerRepository.CreateDetails`, for non-eKYC customers, generates a UUID
   `req_id` and returns it as `KycReqID`. It no longer writes a row.
3. The handler uploads the proof to ECMS with `request_id = KycReqID`;
   `UploadBatchECMSDocuments` / `UploadECMSDocument` store `customer_document`
   with `customer_id` set.
4. Downloads by customer use `customer_document.customer_id`; request-id
   fallbacks resolve `customer_id` from `customer_document`.

## Rollout
| Step | What | When |
|---|---|---|
| 1 | `049_customer_document_backfill_customer_id.sql` | Before deploy |
| 2 | Deploy build without `customer_kyc` reads/writes | — |
| 3 | `050_drop_customer_kyc.sql` (aborts if links remain unbackfilled) | After deploy everywhere |

## Files
| File | Change |
|---|---|
| `repo/postgres/customer_repo.go` | `CreateDetails`: dropped the insert, kept `req_id` generation |
| `repo/postgres/document_upload.go` | Download + fallback lookups use `customer_document`; batch insert writes `customer_id` |
| `repo/postgres/kyc.go` | Deleted |
| `activities/kyc_activities.go`, `bootstrap/bootstrapper.go` | Removed `KYCRepo`, `SaveKYCRecord`, provider |
| `workflows/customer_onboarding.go`, `core/workflowdto/types.go` | Removed commented step 5c, `buildKYCSaveInput`, `KYCSaveInput` |
| `migrations/049_*`, `migrations/050_*` | Backfill + index; guarded drop |

## Open items
- Confirm no external reader (Schema Forge, reports, views) uses `customer_kyc` before step 3.
- `001_cpc_kyc.sql` left untouched (applied migration); on a fresh DB it creates a table 050 drops.
- Old `customer_document` rows with no matching `customer_kyc.req_id` keep `customer_id` NULL.
