# Customer ID Merge / Unmerge — SRS Compliance Gap Analysis

**Repo:** crm-pliportal-backend · customer-service  **Date:** 30 June 2026

## 1. Purpose

This document compares the Customer ID Merge / Unmerge functionality described in the Department of Posts SRS against the current implementation in the customer-service backend. It lists the material differences (gaps), followed by the requirements already met. Evidence is cited as `file:line`.

## 2. Summary of Differences

Legend: **Missing** = not implemented · **Partial** = implemented but diverges from SRS · **Met** = implemented as specified.

| Requirement (SRS) | Status | Difference vs. code |
|---|---|---|
| Ticket prefixes PSMCI / PSUMCI | Missing | Both fall back to default `NFS-ANC-` prefix; no mapping for MERGE/UNMERGE_CUSTOMER_ID |
| Proposal-channel auto-approve | Missing | No auto-approve path for PROPOSAL; always routed to manual approval |
| Portal auto-approve: 3 of (Aadhaar/PAN, DOB, Mobile, Father) | Partial | Code uses 2 of (Aadhaar, PAN, Name, DOB) + both KYC VERIFIED; Mobile & Father not used |
| Inline mini-merge during new proposal | Partial | Real-time dedup flags duplicates but no inline merge/unmerge in proposal flow |
| Customer notification (SMS/Email/Portal) | Missing | No notification on completion; escalate activity is a stub |
| Unmerge: no financial txn post-merge | Partial | Check scaffolded but stubbed pending Accounting integration |
| Unmerge: no critical-attribute change post-merge | Partial | Check scaffolded but stubbed pending audit-log integration |
| Unmerge: no death/maturity claim post-merge | Partial | Check scaffolded but stubbed pending Claims integration |
| Search candidates by raw Aadhaar/PAN | Partial | Narrowing compares stored `*_hash`; raw value never matches unless hashed |
| Merge execution (policies move, secondary MERGED, ledger) | Met | — |
| Unmerge restore (attributes + policies from snapshot) | Met | — |
| Unmerge windows 180 office / 90 portal (configurable) | Met | — |
| Role restriction: supervisor-only office unmerge | Met | — |
| Primary insured; no HUF/MWPA; active policy; no in-flight SR | Met | — |
| Mandatory forms (MERGING_FORM / UNMERGE_FORM) | Met | — |
| Portal: max-3-CID cap, ownership, OTP, my-cids | Met | — |
| Attribute-override confirmation before merge | Met | — |

## 3. Gaps in Detail

### 3.1 Ticket prefixes are wrong — Missing

- SRS: merge tickets are `PSMCI…` and unmerge tickets are `PSUMCI…`.
- Code: `GenerateTicketNumber` (`repo/postgres/service_request.go:60-100`) has no case for `MERGE_CUSTOMER_ID` or `UNMERGE_CUSTOMER_ID`, so both use the default `ANC` code, producing e.g. `NFS-ANC-20260630-000001` (observed live).
- Fix: add switch cases `MERGE_CUSTOMER_ID → PSMCI` and `UNMERGE_CUSTOMER_ID → PSUMCI` (confirm desired numeric format).

### 3.2 Auto-approve criteria differ by channel — Partial / Missing

- SRS Service Request: always needs an approver. **Code matches** (always manual).
- SRS New Proposal: auto-approve when Aadhaar/PAN + DOB + Father Name match 100%. **Code: no auto-approve path for PROPOSAL at all** — always manual.
- SRS Customer Portal: auto when **3 of** (Aadhaar/PAN, DOB, Mobile, Father Name) + OTP. Code (`repo/postgres/customer_merge.go ~1356-1456`): requires **2 of** (Aadhaar, PAN, Name, DOB) AND both customers `KYC=VERIFIED` — uses Name and KYC instead of Mobile and Father Name, and the threshold is 2, not 3.

### 3.3 No customer notifications — Missing

- SRS: notify customer via SMS / Email / portal on merge & unmerge completion.
- Code: no notification is sent anywhere; the `Escalate` activity (`activities/customer_merge_activities.go:373-377`) is a logging-only stub.

### 3.4 No inline "mini-merge" during proposal onboarding — Partial

- SRS: during a new proposal, on duplicate detection the user can choose Create New / Merge / Unmerge inline and the new policy is tagged to the chosen primary.
- Code: real-time dedup runs and returns `DUPLICATES_FOUND` with candidates (`handler/customer_onboarding.go`), but there is no inline merge/unmerge execution wired into the proposal flow — only recommendations are returned.

### 3.5 Three unmerge eligibility checks are stubs — Partial

- SRS requires blocking unmerge when: a financial transaction occurred post-merge, a critical attribute changed post-merge, or a death/maturity claim was processed post-merge.
- Code (`repo/postgres/customer_merge.go ~871-960`): the checks `NO_FINANCIAL_TXN`, `NO_ATTR_CHANGE` and `NO_CLAIM` are scaffolded but stubbed pending Accounting / audit-log / Claims integration — they do not yet block.

### 3.6 Candidate search by raw Aadhaar/PAN does not match — Partial

- Functional gap (not explicit in SRS): the narrowing lookup compares against the stored `*_hash` columns, so passing a raw PAN/Aadhaar in the query never matches.
- Fix: hash the input server-side (`NormalizeAndHash` exists in `deduplication_repo.go`) before comparing, or accept the hash.

## 4. Requirements Already Met

- **Merge execution:** all active policies re-tagged to primary, secondary set to `MERGED` with `merged_customer_id`, `customer_merge_history` ledger + pre-merge snapshot, all in one transaction (`repo/postgres/customer_merge.go:533-720`).
- **Unmerge restore:** secondary attributes restored from snapshot, policies moved back, ledger flipped `restored=true` (`repo/postgres/customer_merge.go ~1000-1150`).
- **Unmerge windows:** 180 days office / 90 days portal, both config-overridable (`handler/customer_unmerge.go:35-93`).
- **Role restriction:** office/proposal unmerge limited to CPC Supervisor / Divisional Head / Admin; portal owner-only (`handler/customer_unmerge.go:110-124`).
- **Merge guards:** primary must be insured; no HUF/MWPA; secondary needs an active policy; no in-flight service request (`GetCustomerMergeInfo`, `ValidateMergeSecondary`).
- **Mandatory documents:** MERGING_FORM for merge; UNMERGE_FORM + ORIGINAL_MERGE_FORM_COPY for unmerge, enforced in workflow (`repo/postgres/customer_merge.go:1486-1491`).
- **Portal self-service:** max-3-CID cap, ownership check, OTP via Aadhaar workflow, and the `my-cids` endpoint (`handler/portal_cid.go`).
- **Attribute-override confirmation** required before a merge can be initiated/submitted.

## 5. Recommended Priority

1. **Ticket prefixes (PSMCI / PSUMCI)** — small, isolated, and a defect already visible in production tickets.
2. **Customer notifications** — required by SRS and currently absent end-to-end.
3. **Channel auto-approve rules** — add PROPOSAL auto-approve and align the portal criteria (3-of incl. Mobile/Father Name).
4. **Complete the three stubbed unmerge checks** once Accounting/Claims/audit integrations are available.
5. **Inline mini-merge** during proposal onboarding.
