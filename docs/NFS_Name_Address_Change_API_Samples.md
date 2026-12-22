# NFS manual requests and missing documents — API samples (curl)

Companion to `nfs_manual_data_entry_flow.md`, which explains the flow, statuses and
responses. This file is the copy-paste set of curls:

- Name change and address change, from initiation to approval (sections 1–6).
- SMS templates for all six journeys (section 7).
- The missing-documents send-back for bank detail, customer ID merge / unmerge and
  Form 121 (section 8).

Base path `/v1` — locally `http://localhost:8080/v1`; from the portal
`${BASE_URL}/becrmpliportal/v1`. Bash syntax (Git Bash on Windows; Postman can import
these as raw text). Take `RID` from `data.request_id` in the initiate response.

```bash
BASE=http://localhost:8080/v1
RID=<request_id from the initiate response>
```

| Body | Endpoints |
| --- | --- |
| multipart/form-data (`-F`) | `initiate`, `data-entry` (PUT), `/nfs/documents/upload` |
| JSON | `qc-review`, `approve`, `documents-received`, `request-documents`, `withdraw` |

`office_id` must be a real 8-digit office the master-data service can resolve, or
initiation fails (422; 503 if that service is down).

---

## 1. Name change (WF-NFS-004)

```bash
# Initiate — IMS (no documents; goes to DATA_ENTRY_IN_PROGRESS)
curl -X POST "$BASE/nfs/name-change/initiate" \
  -F "customer_id=100000001" \
  -F "auth_method=MANUAL" \
  -F 'new_name={"salutation":"Shri","first_name":"Ravi","middle_name":"","last_name":"Kumar"}' \
  -F "channel=IMS" \
  -F "office_id=17102077"

# Initiate — CP (documents at creation; skips data entry, goes to PENDING_QC)
curl -X POST "$BASE/nfs/name-change/initiate" \
  -F "customer_id=100000001" \
  -F "auth_method=MANUAL" \
  -F 'new_name={"salutation":"Shri","first_name":"Ravi","middle_name":"","last_name":"Kumar"}' \
  -F "channel=CP" \
  -F "office_id=17102077" \
  -F "document_type=GAZETTE_NOTIFICATION" \
  -F "uploaded_by=100000001" \
  -F "file=@gazette.pdf"

# Data entry — IMS (goes to PENDING_QC); new_salutation / new_first_name /
# new_middle_name / new_last_name are optional edits
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=GAZETTE_NOTIFICATION" \
  -F "uploaded_by=900001" \
  -F "file=@gazette.pdf"

# QC — forward to the approver
curl -X POST "$BASE/nfs/name-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"FORWARD","reviewed_by":900001,"remarks":"Documents in order"}'

# QC — send back for missing documents (goes to PENDING_DOCUMENTS)
curl -X POST "$BASE/nfs/name-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Form and notification missing","missing_documents":["NAME_CHANGE_APPLICATION_FORM","GAZETTE_NOTIFICATION"]}'

# Approver — approve (COMPLETED)
curl -X POST "$BASE/nfs/name-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"APPROVE","approved_by":900002,"remarks":"Approved"}'

# Approver — reject (REJECTED)
curl -X POST "$BASE/nfs/name-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"REJECT","approved_by":900002,"rejection_reason":"Invalid document"}'

# Approver — send back (returns to the approver once the documents are in)
curl -X POST "$BASE/nfs/name-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002,"remarks":"Gazette copy unclear","missing_documents":["GAZETTE_NOTIFICATION"]}'
```

---

## 2. Address change (WF-NFS-002)

```bash
# Initiate — IMS
curl -X POST "$BASE/nfs/address-change/initiate" \
  -F "customer_id=100000001" \
  -F "auth_method=MANUAL" \
  -F "address_update_for=INSURED" \
  -F "address_type=COMMUNICATION" \
  -F "new_address_line1=12 MG Road" \
  -F "new_city=Pune" \
  -F "new_district=Pune" \
  -F "new_state=Maharashtra" \
  -F "new_pincode=411001" \
  -F "channel=IMS" \
  -F "office_id=17102077"

# Initiate — CP (same fields + documents; skips data entry)
curl -X POST "$BASE/nfs/address-change/initiate" \
  -F "customer_id=100000001" \
  -F "auth_method=MANUAL" \
  -F "address_update_for=INSURED" \
  -F "address_type=COMMUNICATION" \
  -F "new_address_line1=12 MG Road" \
  -F "new_city=Pune" \
  -F "new_district=Pune" \
  -F "new_state=Maharashtra" \
  -F "new_pincode=411001" \
  -F "channel=CP" \
  -F "office_id=17102077" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=100000001" \
  -F "file=@passport.pdf"

# Data entry — IMS (any SOP address proof, or the generic ADDRESS_PROOF)
curl -X PUT "$BASE/nfs/address-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=ELECTRICITY_BILL" \
  -F "uploaded_by=900001" \
  -F "file=@bill.pdf"

# QC — forward
curl -X POST "$BASE/nfs/address-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"FORWARD","reviewed_by":900001}'

# QC — send back (request ADDRESS_PROOF, never a specific proof)
curl -X POST "$BASE/nfs/address-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Address proof not legible","missing_documents":["ADDRESS_PROOF"]}'

# Approver — approve
curl -X POST "$BASE/nfs/address-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"APPROVE","approved_by":900002,"remarks":"Approved"}'

# Approver — reject
curl -X POST "$BASE/nfs/address-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"REJECT","approved_by":900002,"rejection_reason":"Invalid proof"}'

# Approver — send back
curl -X POST "$BASE/nfs/address-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002,"remarks":"Application form not signed","missing_documents":["ADDRESS_CHANGE_APPLICATION_FORM"]}'
```

Address proof `document_type` values (any one): `AADHAAR_CARD`, `VOTER_ID`,
`PASSPORT`, `DRIVING_LICENCE`, `RATION_CARD`, `GOVT_ACCOMMODATION_ALLOTMENT_LETTER`,
`ELECTRICITY_BILL`, `WATER_BILL`, `COMPETENT_AUTHORITY_CERTIFICATE`.

---

## 3. Missing documents

After a send-back the request is in `PENDING_DOCUMENTS` and the customer gets an SMS
+ email (templates in section 7). Bank detail, merge, unmerge and Form 121 work the
same way (section 8). Three stages can send a request back: QC, the approver, and
**data entry itself** (3.3) — not only by calling `request-documents`, but also by
adding `missing_documents` to the same `data-entry` call that uploads a document.

| Customer submits at | Calls | Then |
| --- | --- | --- |
| CP customer portal | Upload (records the documents in the same call) — 3.2 | Back to whoever sent it back: QC, the approver, or data entry |
| Any post office (any channel) | `documents-received`, then data entry for the scans — 3.1 | Quality check (`PENDING_QC`), also after an approver or data-entry send-back |
| Nowhere by day 7 | — | Auto-withdrawn (`WITHDRAWN`) + SMS + email |

```bash
# What is pending (also lists the accepted proofs for ADDRESS_PROOF)
curl "$BASE/nfs/requests/$RID/missing-documents"

# Request status
curl "$BASE/customer/requests/$RID"
```

### 3.1 Post office — any channel (IMS, or a CP customer who does not use the portal)

Any post office (not only the indexing office) first records what the customer handed
over; the request then moves to data entry (`DATA_ENTRY_IN_PROGRESS`), where the scans
are uploaded; the last scan sends it to quality check (`PENDING_QC`).

```bash
# Step 1: record receipt at the post office (no scan needed yet)
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["PASSPORT"],"received_by":900003,"remarks":"Passport received at counter"}'
# → nothing pending: status DATA_ENTRY_IN_PROGRESS, awaiting_upload ["PASSPORT"]

# Step 2: upload the scan in data entry (edits allowed; QC reviews next)
curl -X PUT "$BASE/nfs/address-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=900003" \
  -F "file=@passport.pdf"
# → last scan: status PENDING_QC
```

Name change with form + gazette requested, received in two visits:

```bash
# Visit 1: only the form → stays PENDING_DOCUMENTS (gazette still pending)
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["NAME_CHANGE_APPLICATION_FORM"],"received_by":900003}'

# Visit 2: a newspaper notification instead of the gazette → DATA_ENTRY_IN_PROGRESS
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["NEWSPAPER_NOTIFICATION"],"received_by":900003}'

# Data entry: one call per document type; the second sends the request to QC
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@form.pdf"
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NEWSPAPER_NOTIFICATION" \
  -F "uploaded_by=900003" \
  -F "file=@newspaper.pdf"
```

### 3.2 CP — customer portal (upload and record in one call)

The response carries a `missing_documents` block: `received`, `pending`,
`document_status`, `ready_for_review`. When nothing is pending the request goes back
to the stage that sent it back (QC or the approver).

```bash
# Address change
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=100000001" \
  -F "channel=CP" \
  -F "file=@passport.pdf"

# Name change: two documents in one call (document_type paired with file by order)
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "document_type=NEWSPAPER_NOTIFICATION" \
  -F "uploaded_by=100000001" \
  -F "channel=CP" \
  -F "file=@form.pdf" \
  -F "file=@newspaper.pdf"
```

### 3.3 Data entry — send back for missing documents

Not available for Aadhaar-authenticated requests, or while post-office scans are still
awaited (upload those first).

```bash
# upload the form now, send back for the gazette / newspaper in the same call
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@form.pdf" \
  -F "missing_documents=GAZETTE_NOTIFICATION" \
  -F "remarks=Customer has only the application form today"
# → status PENDING_DOCUMENTS; the request returns to data entry once the documents are in

# or send back with nothing uploaded (same request-documents endpoint as QC/approver)
curl -X POST "$BASE/nfs/requests/$RID/request-documents" \
  -H "Content-Type: application/json" \
  -d '{"missing_documents":["ADDRESS_PROOF"],"message_to_customer":"Please submit a self-attested address proof","requested_by":"900003"}'
```

### 3.4 Generic send-back (from PENDING_QC or PENDING_APPROVAL)

```bash
curl -X POST "$BASE/nfs/requests/$RID/request-documents" \
  -H "Content-Type: application/json" \
  -d '{"missing_documents":["ADDRESS_PROOF"],"message_to_customer":"Please submit a self-attested address proof","requested_by":"900001"}'
```

---

## 4. Withdraw

```bash
# IMS / IMSCPC — withdrawn at once
curl -X POST "$BASE/nfs/requests/$RID/withdraw" \
  -H "Content-Type: application/json" \
  -d '{"withdrawal_reason":"Customer does not have the document","requested_by":"900003","channel":"IMS"}'

# CP / AP — sends an OTP, then confirm with it
curl -X POST "$BASE/nfs/requests/$RID/withdraw" \
  -H "Content-Type: application/json" \
  -d '{"withdrawal_reason":"No longer required","requested_by":"100000001","channel":"CP"}'
curl -X POST "$BASE/nfs/requests/$RID/withdraw/confirm" \
  -H "Content-Type: application/json" \
  -d '{"otp":"123456"}'
```

---

## 5. Negative tests (expect 422)

```bash
# A specific proof in a send-back (send back ADDRESS_PROOF instead)
curl -X POST "$BASE/nfs/address-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"missing_documents":["PASSPORT"]}'

# Two proofs recorded for one item
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["PASSPORT","WATER_BILL"],"received_by":900003}'

# Data entry before the receipt is recorded at the post office
curl -X PUT "$BASE/nfs/address-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=900003" \
  -F "file=@passport.pdf"

# Data entry of a document that was not received (request in data entry after receipt)
curl -X PUT "$BASE/nfs/address-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=RENTAL_AGREEMENT" \
  -F "uploaded_by=900003" \
  -F "file=@rent.pdf"

# Uploading a document that was not requested
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=RENTAL_AGREEMENT" \
  -F "uploaded_by=100000001" \
  -F "channel=CP" \
  -F "file=@rent.pdf"

# Office upload through the generic endpoint while documents are awaited
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=900003" \
  -F "channel=IMS" \
  -F "file=@passport.pdf"

# Data-entry send-back: the uploaded document is also listed as missing
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@form.pdf" \
  -F "missing_documents=NAME_CHANGE_APPLICATION_FORM"
```

---

## 6. Testing the SLA quickly

Set these in the dev config, then initiate a new request (values are read at
initiation):

```yaml
nfs:
  missing_docs:
    reminder_days: 1   # default 3
    expiry_days: 2     # default 7 — auto-withdraw
```

---

## 7. SMS templates (DLT)

One set of templates covers all six journeys (name change, address change, bank detail,
customer ID merge, customer ID unmerge, Form 121) and the financial requests. Each `{#var#}`
holds at most 30 characters.

Set the DLT template IDs in `core/constants/sms.go`:

- `TemplateDocumentsRequired`
- `TemplateDocumentsReminder`
- `TemplateRequestClosedDocsNotReceived`

Until those IDs are set, only the email is sent.

**Documents required** — sent on send-back. Variables: name, count, request type, ticket,
place, deadline.

```text
Dear {#var#}, {#var#} document(s) are required to process your PLI/RPLI {#var#} request vide Ticket No. {#var#}. Please submit them {#var#} by {#var#}, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST
```

**Reminder** — sent on day 3, only if a document is still not received. Same variables.

```text
Dear {#var#}, reminder: {#var#} document(s) are still pending for your PLI/RPLI {#var#} request vide Ticket No. {#var#}. Please submit them {#var#} by {#var#}, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST
```

**Request closed** — sent on day 7, when the request is auto-withdrawn. Variables: name, request type, ticket,
deadline.

```text
Dear {#var#}, your PLI/RPLI {#var#} request vide Ticket No. {#var#} has been closed as the required documents were not received by {#var#}. You may submit a fresh request. For assistance, please contact your nearest post office - INDIAPOST
```

| Variable | Value | Example |
| --- | --- | --- |
| name | Customer first name ("Customer" if blank) | Lakshmi |
| count | Documents still not received | 2 |
| request type | Label from the table below (`RequestTypeSMSLabel`); "service" for other types | name change |
| ticket | Ticket number, `NFS-{code}-{YYYYMMDD}-{seq}` | NFS-NMC-20261010-000045 |
| place | Always "at your nearest post office" | at your nearest post office |
| deadline | Send-back date + 7 days, DD-MM-YYYY, IST | 17-10-2026 |

| Request type | SMS label | Ticket prefix |
| --- | --- | --- |
| `NAME_CHANGE` | name change | NFS-NMC |
| `ADDRESS_CHANGE` | address change | NFS-ANC |
| `BANK_DETAIL_CHANGE` | bank details change | NFS-BDC |
| `MERGE_CUSTOMER_ID` | customer ID merge | NFS-MCI |
| `UNMERGE_CUSTOMER_ID` | customer ID unmerge | NFS-UMC |
| `FORM_121_DECLARATION` | Form 121 declaration | NFS-UIN |
| `MOBILE_CHANGE` / `EMAIL_CHANGE` | mobile number change / email change | NFS-MCC / NFS-EMC |

The SMS and email go to the request's customer. A Form 121 declaration made by an
agent without a `customer_id` gets no notification.

Samples. Each was sent back on 10-10-2026, so the deadline is 17-10-2026.

Documents required — name change (form + gazette):

> Dear Lakshmi, 2 document(s) are required to process your PLI/RPLI name change request vide Ticket No. NFS-NMC-20261010-000045. Please submit them at your nearest post office by 17-10-2026, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST

Documents required — bank detail (cancelled cheque):

> Dear Ramesh, 1 document(s) are required to process your PLI/RPLI bank details change request vide Ticket No. NFS-BDC-20261010-000012. Please submit them at your nearest post office by 17-10-2026, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST

Documents required — customer ID unmerge (unmerge form + original merge form copy):

> Dear Anita, 2 document(s) are required to process your PLI/RPLI customer ID unmerge request vide Ticket No. NFS-UMC-20261010-000003. Please submit them at your nearest post office by 17-10-2026, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST

Documents required — Form 121:

> Dear Priya, 1 document(s) are required to process your PLI/RPLI Form 121 declaration request vide Ticket No. NFS-UIN-20261010-000021. Please submit them at your nearest post office by 17-10-2026, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST

Reminder (day 3) — customer ID merge:

> Dear Suresh, reminder: 1 document(s) are still pending for your PLI/RPLI customer ID merge request vide Ticket No. NFS-MCI-20261010-000007. Please submit them at your nearest post office by 17-10-2026, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST

Request closed (day 7) — bank detail:

> Dear Ramesh, your PLI/RPLI bank details change request vide Ticket No. NFS-BDC-20261010-000012 has been closed as the required documents were not received by 17-10-2026. You may submit a fresh request. For assistance, please contact your nearest post office - INDIAPOST

---

## 8. Bank detail, customer ID merge / unmerge, Form 121

These journeys use the same missing-documents flow as section 3:

- **At a post office:** call `documents-received`, then do data entry in that journey, then the request goes to QC.
- **CP:** the portal upload records the documents in one call, and the request goes back to whoever sent it back.
- **Data entry** can also send a request back itself (3.3) — the same `data-entry`
  call with `missing_documents` added, or `request-documents` with nothing uploaded.
  Not available for Aadhaar-authenticated requests.

Only the send-back endpoints and the document types differ. Initiation, data entry and
approval for these journeys are covered in their own docs. Merge and unmerge share one QC endpoint, `/nfs/cid/{id}/qc-review`. On the merge
and unmerge `approve` endpoints, `REDIRECT` is treated as `SEND_BACK`.

| Journey | Always required | Any one of | May also be requested |
| --- | --- | --- | --- |
| Bank detail | — | `CANCELLED_CHEQUE` / `BANK_PASSBOOK` / `BANK_STATEMENT` | `BANK_DETAIL_CHANGE_APPLICATION_FORM` |
| Customer ID merge | `MERGING_FORM` | — | `CID_MERGE_APPLICATION_FORM`, `POLICY_BOND`, `AADHAAR_CARD`, `PAN_CARD`, `IDENTITY_PROOF`, `ADDRESS_PROOF` |
| Customer ID unmerge | `ORIGINAL_MERGE_FORM_COPY` | `UNMERGE_FORM` / `UNMERGING_FORM` (the same form) | `CID_UNMERGE_APPLICATION_FORM`, `POLICY_BOND`, `AADHAAR_CARD`, `PAN_CARD`, `IDENTITY_PROOF`, `ADDRESS_PROOF` |
| Form 121 | `FORM_121_DECLARATION` | — | `PAN_CARD` |

### 8.1 Send-back (QC and approver) → `PENDING_DOCUMENTS`

```bash
# Bank detail — QC send-back (any one of cheque / passbook / statement is accepted)
curl -X POST "$BASE/nfs/bank-detail/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Cheque not legible","missing_documents":["CANCELLED_CHEQUE"]}'

# Bank detail — approver send-back
curl -X POST "$BASE/nfs/bank-detail/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002,"remarks":"Application form missing","missing_documents":["BANK_DETAIL_CHANGE_APPLICATION_FORM"]}'

# Customer ID merge — QC send-back
curl -X POST "$BASE/nfs/cid/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Merging form missing","missing_documents":["MERGING_FORM"]}'

# Customer ID unmerge — QC send-back (same endpoint as merge)
curl -X POST "$BASE/nfs/cid/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Unmerge form and original merge form copy needed","missing_documents":["UNMERGE_FORM","ORIGINAL_MERGE_FORM_COPY"]}'

# Customer ID merge — approver send-back
curl -X POST "$BASE/nfs/cid-merge/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002,"remarks":"Policy bond needed","missing_documents":["POLICY_BOND"]}'

# Customer ID unmerge — approver, REDIRECT (treated as SEND_BACK)
curl -X POST "$BASE/nfs/cid-unmerge/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"REDIRECT","approved_by":900002,"remarks":"Copy of the original merge form needed","missing_documents":["ORIGINAL_MERGE_FORM_COPY"]}'

# Form 121 — QC send-back
curl -X POST "$BASE/nfs/form-121/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Declaration not signed","missing_documents":["FORM_121_DECLARATION"]}'

# Form 121 — approver send-back
curl -X POST "$BASE/nfs/form-121/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002,"remarks":"PAN card copy needed","missing_documents":["PAN_CARD"]}'
```

### 8.2 Post office — record receipt, then the scans in data entry → `PENDING_QC`

The flow is the same as 3.1. Step 1 moves the request to `DATA_ENTRY_IN_PROGRESS` once nothing is pending. In step 2,
upload one document type per call. The call that uploads the last scan sends the request to quality check.

```bash
# Bank detail: a passbook instead of the cheque that was requested
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["BANK_PASSBOOK"],"received_by":900003,"remarks":"Passbook received at counter"}'
curl -X PUT "$BASE/nfs/bank-detail/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=BANK_PASSBOOK" \
  -F "uploaded_by=900003" \
  -F "file=@passbook.pdf"

# Customer ID merge
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["MERGING_FORM"],"received_by":900003}'
curl -X PUT "$BASE/nfs/cid-merge/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=MERGING_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@merging_form.pdf"

# Customer ID unmerge: UNMERGING_FORM answers UNMERGE_FORM (same form); two scans
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["UNMERGING_FORM","ORIGINAL_MERGE_FORM_COPY"],"received_by":900003}'
curl -X PUT "$BASE/nfs/cid-unmerge/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=UNMERGING_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@unmerging_form.pdf"
# → still DATA_ENTRY_IN_PROGRESS: ORIGINAL_MERGE_FORM_COPY scan to upload
curl -X PUT "$BASE/nfs/cid-unmerge/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=ORIGINAL_MERGE_FORM_COPY" \
  -F "uploaded_by=900003" \
  -F "file=@original_merge_form.pdf"
# → PENDING_QC

# Form 121
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["FORM_121_DECLARATION"],"received_by":900003}'
curl -X PUT "$BASE/nfs/form-121/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=FORM_121_DECLARATION" \
  -F "uploaded_by=900003" \
  -F "file=@form121.pdf"

# Bank detail: data entry itself sends it back for the application form too
curl -X PUT "$BASE/nfs/bank-detail/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=BANK_PASSBOOK" \
  -F "uploaded_by=900003" \
  -F "file=@passbook.pdf" \
  -F "missing_documents=BANK_DETAIL_CHANGE_APPLICATION_FORM"
# → status PENDING_DOCUMENTS; returns to data entry once the form is in
```

### 8.3 CP — customer portal (upload and record in one call)

When nothing is left pending, the request goes back to the stage that sent it back (`PENDING_QC` or
`PENDING_APPROVAL`).

```bash
# Customer ID merge
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=MERGING_FORM" \
  -F "uploaded_by=100000001" \
  -F "channel=CP" \
  -F "file=@merging_form.pdf"

# Bank detail: a bank statement answers the cheque that was requested
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=BANK_STATEMENT" \
  -F "uploaded_by=100000001" \
  -F "channel=CP" \
  -F "file=@statement.pdf"
```

### 8.4 Check, generic send-back, withdraw

```bash
# What is pending / request status
curl "$BASE/nfs/requests/$RID/missing-documents"
curl "$BASE/customer/requests/$RID"

# Generic send-back (from PENDING_QC or PENDING_APPROVAL), e.g. bank detail
curl -X POST "$BASE/nfs/requests/$RID/request-documents" \
  -H "Content-Type: application/json" \
  -d '{"missing_documents":["CANCELLED_CHEQUE"],"message_to_customer":"Please submit a cancelled cheque, passbook or bank statement","requested_by":"900001"}'

# Withdraw (same as section 4)
curl -X POST "$BASE/nfs/requests/$RID/withdraw" \
  -H "Content-Type: application/json" \
  -d '{"withdrawal_reason":"Customer does not have the document","requested_by":"900003","channel":"IMS"}'
```

### 8.5 Negative tests (expect 422)

```bash
# Unmerge form on a merge request
curl -X POST "$BASE/nfs/cid/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"missing_documents":["UNMERGE_FORM"]}'
# → "invalid document type(s) UNMERGE_FORM for MERGE_CUSTOMER_ID; allowed: …"

# Approver SEND_BACK without missing_documents (same for REDIRECT on merge / unmerge)
curl -X POST "$BASE/nfs/form-121/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002}'
# → "missing_documents is required when decision is SEND_BACK"

# Data entry before the receipt is recorded at the post office
curl -X PUT "$BASE/nfs/bank-detail/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=BANK_PASSBOOK" \
  -F "uploaded_by=900003" \
  -F "file=@passbook.pdf"
# → "request … is waiting for missing documents (…): record them at the post office via POST /nfs/requests/…/documents-received; …"

# Data entry of a document that was not received (request in data entry after receipt)
curl -X PUT "$BASE/nfs/form-121/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=PAN_CARD" \
  -F "uploaded_by=900003" \
  -F "file=@pan.pdf"
# → "document_type PAN_CARD was not received at the post office; scans to upload: FORM_121_DECLARATION"
```
