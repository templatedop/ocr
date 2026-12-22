# Manual NFS Flow — Name Change (WF-NFS-004) & Address Change (WF-NFS-002)

Functional flow for the **manual** Name Change and Address Change journeys: initiation
(indexing) → operator data entry → QC review → approver → `COMPLETED` / `REJECTED`.
Documents are uploaded at the data-entry step; the `CP` channel uploads them at
initiation instead and skips data entry. QC and the approver can send a request back
for **missing documents** (section 5); once every document is confirmed, the request
returns to whoever sent it back.

Base URL prefix used below: `/v1` (e.g. `http://localhost:8080/v1`). All curls in one
place, from initiation to approval: `NFS_Name_Address_Change_API_Samples.md`.

---

## 1. Status lifecycle

```
CREATED
   │  (workflow starts, StoreWorkflowState)
   ▼
DATA_ENTRY_IN_PROGRESS            (skipped for the CP channel → straight to PENDING_QC)
   │  PUT .../data-entry  → data_entry_submitted
   ▼
PENDING_QC
   │  POST .../qc-review
   ├── FORWARD   → PENDING_APPROVAL
   └── SEND_BACK → PENDING_DOCUMENTS (missing documents, below)
   ▼
PENDING_APPROVAL
   │  POST .../approve
   ├── APPROVE   → COMPLETED
   ├── REJECT    → REJECTED
   └── SEND_BACK → PENDING_DOCUMENTS (missing documents, below)

PENDING_DOCUMENTS / DOCUMENTS_MISSING
   ├── CP: customer portal upload (one call)  → back to PENDING_QC / PENDING_APPROVAL
   ├── any post office: documents-received    → DATA_ENTRY_IN_PROGRESS
   │                                               → scans uploaded in data entry → PENDING_QC
   ├── day 3 → reminder SMS + email
   └── day 7, documents still not received → WITHDRAWN (auto-withdrawn) + SMS + email
```

Withdrawal (`POST /nfs/requests/{id}/withdraw`) is allowed while the request is in
`CREATED`, `DATA_ENTRY_IN_PROGRESS`, `PENDING_DOCUMENTS`, `PENDING_QC`, or
`PENDING_APPROVAL`.

| Stage | Actor | Endpoint | Resulting status |
|-------|-------|----------|------------------|
| Initiation / Indexing | Customer | `POST .../initiate` | `CREATED` → `DATA_ENTRY_IN_PROGRESS` (CP: → `PENDING_QC`) |
| Data Entry | Operator | `PUT .../data-entry` | `PENDING_QC` |
| QC | QC reviewer | `POST .../qc-review` | `PENDING_APPROVAL` or `PENDING_DOCUMENTS` |
| Approval | Approver | `POST .../approve` | `COMPLETED`, `REJECTED` or `PENDING_DOCUMENTS` |
| Missing documents (CP) | Customer, on the portal | `POST /nfs/documents/upload` (uploads and records in one call) | back to `PENDING_QC` / `PENDING_APPROVAL` once nothing is pending |
| Missing documents (post office) | Any post office | `POST /nfs/requests/{id}/documents-received` | `DATA_ENTRY_IN_PROGRESS` once nothing is pending |
| Data entry after a send-back | Operator | `PUT .../data-entry` (the scans) | `PENDING_QC` with the last scan |

**Temporal signals:** `data_entry_submitted` (data-entry → QC), `qc_decision`
(FORWARD / SEND_BACK), `approval_decision` (APPROVE / REJECT / SEND_BACK),
`documents_received` (nothing pending; `at_post_office` → data entry first),
`withdrawal_requested`.

**Decision SLA:** QC and approver decisions are escalated after 15 days and auto-closed
after a further 7-day grace (name change → `DOCUMENTS_EXPIRED`, address change →
`REJECTED`).

---

## 2. Field conventions

- **Multipart/form-data** (`-F`): `initiate`, `data-entry`.
- **JSON**: `qc-review`, `approve`, `withdraw`, `documents-received`, `request-documents`.
- `data-entry` is a **PUT**; the rest are POST.
- Channel is case-sensitive: `IMSCPC | IMS | CP | AP | DAK_SEWA | WEBSITE | AA`.
  `CP` uploads the documents at initiation (`file`, `document_type`, `uploaded_by`
  required) and skips data entry; every other channel uploads them at data entry.
- Integers: `customer_id`, `office_id`, `reviewed_by`, `approved_by`.
- Strings: `uploaded_by`, `requested_by`, `submitted_by`.
- `office_id` is an **8-digit** office code, required for MANUAL, and must be valid in
  the bemasterdata office-details service — `ho_office_id` is fetched from it at
  initiation (section 7).
- One active request per customer per request type at a time.

Document types:

| Journey | Allowed `document_type` |
|---------|-------------------------|
| Name Change | `GAZETTE_NOTIFICATION`, `NEWSPAPER_NOTIFICATION`, `NAME_CHANGE_APPLICATION_FORM` |
| Address Change | `ADDRESS_PROOF` or one of the address proofs below, `RENTAL_AGREEMENT`, `ADDRESS_CHANGE_APPLICATION_FORM` |

Address proof (Address Change SOP, item 2 — self-attested copy of **any one** of):

| SOP item | `document_type` |
|----------|-----------------|
| 2.1 Aadhaar Card / Voter Id | `AADHAAR_CARD`, `VOTER_ID` |
| 2.2 Passport | `PASSPORT` |
| 2.3 Driving Licence | `DRIVING_LICENCE` |
| 2.4 Ration Card | `RATION_CARD` |
| 2.5 Allotment letter of Govt. Accommodation | `GOVT_ACCOMMODATION_ALLOTMENT_LETTER` |
| 2.6 Electricity Bill / Water Bill | `ELECTRICITY_BILL`, `WATER_BILL` |
| 2.7 Certificate issued by Competent Authority | `COMPETENT_AUTHORITY_CERTIFICATE` |

The generic `ADDRESS_PROOF` is still accepted on upload so existing screens keep working;
send the specific type so the record shows which proof was given. The rules live in
`core/domain/nfs_document_type.go` (`NFSDocRules`).

---

## 3. Name Change (WF-NFS-004)

### 3.1 Initiate (indexing) — `POST /nfs/name-change/initiate`

Multipart. Creates the request in `CREATED`; the workflow moves it to
`DATA_ENTRY_IN_PROGRESS`. **No documents** are sent here, except on the `CP` channel
(second example).

```
customer_id   = 100000001            (int, required)
auth_method   = MANUAL               (required)
new_name      = {"salutation":"Mr","first_name":"Ravi","middle_name":"","last_name":"Kumar"}
channel       = IMS                  (required; IMSCPC IMS CP AP DAK_SEWA WEBSITE AA)
office_id     = 17102077             (8-digit, required for MANUAL)
```

```bash
curl -X POST "$BASE/nfs/name-change/initiate" \
  -F "customer_id=100000001" \
  -F "auth_method=MANUAL" \
  -F 'new_name={"salutation":"Mr","first_name":"Ravi","middle_name":"","last_name":"Kumar"}' \
  -F "channel=IMS" \
  -F "office_id=17102077"

# CP channel: documents at initiation; data entry is skipped (request goes to PENDING_QC)
curl -X POST "$BASE/nfs/name-change/initiate" \
  -F "customer_id=100000001" \
  -F "auth_method=MANUAL" \
  -F 'new_name={"salutation":"Mr","first_name":"Ravi","middle_name":"","last_name":"Kumar"}' \
  -F "channel=CP" \
  -F "office_id=17102077" \
  -F "document_type=GAZETTE_NOTIFICATION" \
  -F "uploaded_by=100000001" \
  -F "file=@gazette.pdf"
```

Response (`data.request_id`, `data.status = CREATED`):

```json
{
  "status_code": 201,
  "success": true,
  "data": {
    "request_id": "9f1c…",
    "ticket_number": "NFS-NMC-20260717-000123",
    "request_type": "NAME_CHANGE",
    "status": "CREATED",
    "auth_method": "MANUAL"
  }
}
```

### 3.2 Data Entry — `PUT /nfs/name-change/{request_id}/data-entry`

Multipart. Operator selects the servicing office and uploads the document(s). The
handler uploads the documents to ECMS, persists `office_id` + `ho_office_id` (resolved
at initiation), applies optional name edits, then signals `data_entry_submitted` →
`PENDING_QC`. After missing documents are recorded at a post office, the request is
back in `DATA_ENTRY_IN_PROGRESS` and this endpoint uploads their scans (section 5.4).

```
office_id       = 17102077                 (int, required)
document_type   = GAZETTE_NOTIFICATION     (required)
uploaded_by     = 900001                   (string, required)
file            = @proof.pdf               (>=1 file, required; PDF/JPG/JPEG/PNG, <=5 MB)

# optional operator edits to the captured name:
new_salutation  = Mr
new_first_name  = Ravindra
new_middle_name =
new_last_name   = Kumar
```

```bash
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=GAZETTE_NOTIFICATION" \
  -F "uploaded_by=900001" \
  -F "file=@proof.pdf"
```

Response:

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "9f1c…",
    "status": "PENDING_QC",
    "office_id": 17102077,
    "ho_office_id": 17360015,
    "documents_received": 1,
    "message": "Data entry completed. Documents submitted and request forwarded for QC review."
  }
}
```

### 3.3 QC Review — `POST /nfs/name-change/{request_id}/qc-review`

JSON. `FORWARD` → `PENDING_APPROVAL`; `SEND_BACK` → `PENDING_DOCUMENTS` with
`document_status = DOCUMENTS_MISSING` (section 5). `missing_documents` is required on
`SEND_BACK` and lists the document types the customer must submit.

```bash
# forward
curl -X POST "$BASE/nfs/name-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"FORWARD","reviewed_by":900001}'

# send back
curl -X POST "$BASE/nfs/name-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Doc illegible","missing_documents":["GAZETTE_NOTIFICATION"]}'
```

Response (FORWARD):

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "9f1c…",
    "decision": "FORWARD",
    "new_status": "PENDING_APPROVAL",
    "message": "Quality check passed. Request forwarded to the approver."
  }
}
```

Response (SEND_BACK) — `new_status = PENDING_DOCUMENTS`, message
"Request sent back for additional documents or data-entry corrections."

### 3.4 Approve — `POST /nfs/name-change/{request_id}/approve`

JSON. `APPROVE` → `COMPLETED`; `REJECT` → `REJECTED` (`rejection_reason` required);
`SEND_BACK` → `PENDING_DOCUMENTS` (`missing_documents` required, section 5). After a
send-back the request returns to the approver, not to QC.

```bash
# approve
curl -X POST "$BASE/nfs/name-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"APPROVE","approved_by":900002,"remarks":"Approved"}'

# reject
curl -X POST "$BASE/nfs/name-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"REJECT","approved_by":900002,"rejection_reason":"Invalid document"}'

# send back for missing documents
curl -X POST "$BASE/nfs/name-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002,"remarks":"Gazette copy unclear","missing_documents":["GAZETTE_NOTIFICATION"]}'
```

Response (APPROVE):

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "9f1c…",
    "decision": "APPROVE",
    "new_status": "COMPLETED",
    "policies_affected": 0,
    "message": "Name change approved. Customer profile and all associated policies will be updated."
  }
}
```

Response (REJECT) — `new_status = REJECTED`, message "Name change rejected."

Response (SEND_BACK) — `new_status = PENDING_DOCUMENTS`, message "Request sent back for
additional documents."

---

## 4. Address Change (WF-NFS-002)

Identical sequence with the `/nfs/address-change` prefix and address fields.

### 4.1 Initiate (indexing) — `POST /nfs/address-change/initiate`

```
customer_id       = 100000001          (int, required)
auth_method       = MANUAL             (required)
address_update_for= INSURED            (required)
address_type      = COMMUNICATION      (COMMUNICATION | PERMANENT | OFFICIAL)
new_address_line1 = 12 MG Road
new_city          = Pune
new_district      = Pune
new_state         = Maharashtra
new_pincode       = 411001             (6-digit)
channel           = IMS
office_id         = 17102077           (8-digit, required for MANUAL)
```

```bash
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
```

Returns `data.request_id`, `status = CREATED`. On the `CP` channel add `file`,
`document_type` (e.g. `PASSPORT`) and `uploaded_by`, as in 3.1.

Response — `data.request_id`, `data.status = "CREATED"`, `data.ticket_number`,
`data.request_type = "ADDRESS_CHANGE"`, `data.auth_method = "MANUAL"`.

### 4.2 Data Entry — `PUT /nfs/address-change/{request_id}/data-entry`

```
office_id       = 17102077          (int, required)
document_type   = PASSPORT          (required; ADDRESS_PROOF or any proof in section 2)
uploaded_by     = 900001            (string, required)
file            = @proof.pdf        (>=1 file, required)

# optional operator edits to the captured address:
new_address_line1 = 9 FC Road
new_address_line2 =
new_village       =
new_taluka        =
new_city          = Pune
new_district      = Pune
new_state         = Maharashtra
new_pincode       = 411004
```

```bash
curl -X PUT "$BASE/nfs/address-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=900001" \
  -F "file=@proof.pdf"
```

Response:

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "3ab7…",
    "status": "PENDING_QC",
    "office_id": 17102077,
    "ho_office_id": 17360015,
    "documents_received": 1,
    "message": "Data entry completed. Documents submitted and request forwarded for QC review."
  }
}
```

### 4.3 QC Review — `POST /nfs/address-change/{request_id}/qc-review`

```bash
# forward
curl -X POST "$BASE/nfs/address-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"FORWARD","reviewed_by":900001}'

# send back
curl -X POST "$BASE/nfs/address-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"remarks":"Proof illegible","missing_documents":["ADDRESS_PROOF"]}'
```

Response (FORWARD):

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "3ab7…",
    "decision": "FORWARD",
    "new_status": "PENDING_APPROVAL",
    "message": "Quality check passed. Request forwarded to the approver."
  }
}
```

Response (SEND_BACK) — `new_status = PENDING_DOCUMENTS`.

### 4.4 Approve — `POST /nfs/address-change/{request_id}/approve`

```bash
# approve
curl -X POST "$BASE/nfs/address-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"APPROVE","approved_by":900002,"remarks":"Approved"}'

# reject
curl -X POST "$BASE/nfs/address-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"REJECT","approved_by":900002,"rejection_reason":"Invalid proof"}'

# send back for missing documents
curl -X POST "$BASE/nfs/address-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","approved_by":900002,"remarks":"Application form not signed","missing_documents":["ADDRESS_CHANGE_APPLICATION_FORM"]}'
```

Response (APPROVE):

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "3ab7…",
    "ticket_number": "NFS-ANC-20260717-000045",
    "status": "COMPLETED",
    "decision": "APPROVE",
    "processed_at": "2026-07-17T09:15:00Z"
  }
}
```

Response (REJECT) — `status = REJECTED`, `decision = REJECT`.

Response (SEND_BACK) — `status = PENDING_DOCUMENTS`, `decision = SEND_BACK`.

---

## 5. Missing documents (send-back)

QC (`qc-review`) or the approver (`approve`) sends the request back with
`decision = SEND_BACK` and the `missing_documents` list. The request waits in
`PENDING_DOCUMENTS` until nothing is pending. What happens next depends on where the
documents come in:

Data entry itself can also send the request back (5.4): the operator keeps whatever
document was uploaded in that call and asks for the rest, or calls `request-documents`
with none uploaded at all. It is not available for Aadhaar-authenticated requests.

| Where | Steps | Then |
|-------|-------|------|
| CP request — customer portal | `POST /nfs/documents/upload` (`channel=CP`) uploads and records the documents in one call (5.5) | Back to the stage that sent it back: QC → `PENDING_QC`, approver → `PENDING_APPROVAL`, data entry → `DATA_ENTRY_IN_PROGRESS` |
| Any post office — any channel, including a CP customer who does not use the portal | 1. `POST .../documents-received` records what the customer handed over (5.3) → 2. the request moves to `DATA_ENTRY_IN_PROGRESS` → 3. the scans are uploaded in data entry (5.4) | Quality check (`PENDING_QC`) — also after an approver or data-entry send-back |

### 5.1 Document rules

| Journey | Always required | Either-or | Optional |
|---------|-----------------|-----------|----------|
| Name Change | `NAME_CHANGE_APPLICATION_FORM` | `GAZETTE_NOTIFICATION` **or** `NEWSPAPER_NOTIFICATION` | — |
| Address Change | `ADDRESS_PROOF` (any one proof from section 2) | — | `RENTAL_AGREEMENT`, `ADDRESS_CHANGE_APPLICATION_FORM` |

- Only these types can be sent back. For address change, send back `ADDRESS_PROOF`,
  not a specific proof; the customer chooses which proof to give.
- QC, the approver, and data entry itself (5.4) can all send a request back; the stage
  that sent it back is recorded (`metadata->>'stage'` = `QC` / `APPROVER` / `DATA_ENTRY`)
  and decides where the request returns to once nothing is pending.
- Either-or: a newspaper notification received when only the gazette was requested
  closes the gazette row as `RECEIVED` (`received_type = NEWSPAPER_NOTIFICATION`); when
  both were requested, the other row is closed as `CANCELLED` (`ALTERNATIVE_RECEIVED`).
- Partial receipt keeps the request in `PENDING_DOCUMENTS`: 3 requested and 1 received
  leaves 2 pending.

### 5.2 State

| Field | Values |
|-------|--------|
| `service_request.status` | `PENDING_DOCUMENTS` while documents are awaited; `DATA_ENTRY_IN_PROGRESS` after a post-office receipt, until the scans are uploaded |
| `service_request.document_status` | `NULL` (never sent back) → `DOCUMENTS_MISSING` (sent back) → `DOCUMENTS_RECEIVED` (nothing pending) |
| `missing_document_request` | One row per requested type: `PENDING` → `RECEIVED`, `CANCELLED` or `EXPIRED`. `received_document_id` = the scan (empty until uploaded in data entry). `metadata` holds `stage` (`DATA_ENTRY` / `QC` / `APPROVER`), `round`, `received_type` |

### 5.3 Post office: record receipt — `POST /nfs/requests/{request_id}/documents-received`

JSON, from any office (not only the indexing office), when the customer hands the
documents over. No scan is needed at this point. When nothing is left pending, the
workflow moves the request to `DATA_ENTRY_IN_PROGRESS` for the scans.

```bash
# address change
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["PASSPORT"],"received_by":900003,"remarks":"Passport received at counter"}'

# name change (form + gazette requested), partial: only the form so far
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["NAME_CHANGE_APPLICATION_FORM"],"received_by":900003}'

# name change, rest: a newspaper notification instead of the gazette → data entry
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["NEWSPAPER_NOTIFICATION"],"received_by":900003}'
```

Response (partial):

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "9f1c…",
    "ticket_number": "NFS-NMC-20261010-000045",
    "status": "PENDING_DOCUMENTS",
    "document_status": "DOCUMENTS_MISSING",
    "received": ["NAME_CHANGE_APPLICATION_FORM"],
    "pending": ["GAZETTE_NOTIFICATION"],
    "awaiting_upload": ["NAME_CHANGE_APPLICATION_FORM"],
    "ready_for_review": false,
    "message": "Documents recorded. The request stays in PENDING_DOCUMENTS until every pending document is received."
  }
}
```

Response (nothing pending — moved to data entry):

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "9f1c…",
    "ticket_number": "NFS-NMC-20261010-000045",
    "status": "DATA_ENTRY_IN_PROGRESS",
    "document_status": "DOCUMENTS_RECEIVED",
    "received": ["NEWSPAPER_NOTIFICATION"],
    "pending": [],
    "awaiting_upload": ["NAME_CHANGE_APPLICATION_FORM", "NEWSPAPER_NOTIFICATION"],
    "ready_for_review": false,
    "message": "All missing documents received. The request has moved to data entry: upload their scans there to send it to quality check."
  }
}
```

| HTTP | When | Message |
|------|------|---------|
| 409 | Request is not waiting for documents (or was auto-withdrawn) | "request … is not waiting for missing documents (status …)" |
| 409 | Already received; the request is in data entry | "the missing documents of request … are already received; upload their scans in data entry" |
| 422 | Type not requested, or already received | "… were not requested or are already received; pending documents: …" |
| 422 | Two proofs for one item | "PASSPORT and WATER_BILL both answer ADDRESS_PROOF; list only one of them" |

### 5.4 Data entry: upload the scans, or send back for missing documents — `PUT .../data-entry`

**Uploading the scans of documents received at a post office.** The request is in
`DATA_ENTRY_IN_PROGRESS`. Data entry works as usual (edits allowed — QC reviews them
next), with one rule while scans are awaited: the `document_type` must be one of the
received documents — `PASSPORT` when a passport was recorded, any proof when
`ADDRESS_PROOF` was recorded, `NEWSPAPER_NOTIFICATION` for a gazette row received as a
newspaper. One document type per call; the call that uploads the last scan sends the
request to quality check (`PENDING_QC`).

```bash
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@form.pdf"
# → status DATA_ENTRY_IN_PROGRESS, "Scan uploaded. Scans still to upload before quality check: NEWSPAPER_NOTIFICATION."

curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NEWSPAPER_NOTIFICATION" \
  -F "uploaded_by=900003" \
  -F "file=@newspaper.pdf"
# → status PENDING_QC (the usual data-entry response)
```

Before the receipt is recorded, data entry and office uploads are refused:
HTTP 422 "request … is waiting for missing documents (…): record them at the post
office via POST /nfs/requests/…/documents-received; the request then moves to data
entry for the scans".

**Data entry sending the request back.** Besides uploading, data entry can itself send
the request back for missing documents — not only QC and the approver. Add
`missing_documents` (and, optionally, `remarks`) to the same `PUT .../data-entry` call:
any document uploaded in that call is kept, and the rest go to `PENDING_DOCUMENTS` the
same way as a QC send-back. The call rejects a `document_type` that is also listed in
`missing_documents`. Not available for Aadhaar-authenticated requests, or while scans
from an earlier post-office receipt are still awaited (upload those first — QC can
still send the request back again afterwards if something else is missing).

```bash
# upload the form now, and send the request back for the gazette / newspaper
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@form.pdf" \
  -F "missing_documents=GAZETTE_NOTIFICATION" \
  -F "remarks=Customer has only the application form today"
# → status PENDING_DOCUMENTS, "Sent back from data entry for missing documents. The
#   customer will be notified by SMS and email. Once the documents are in, the
#   request returns to data entry."
```

Once the customer's documents are in — at a post office or, for a CP request, on the
portal (5.3 / 5.5) — the request comes back to `DATA_ENTRY_IN_PROGRESS` to finish data
entry (and upload any scans), not straight to QC.

Equivalently, `request-documents` (5.7) works while the request is in
`DATA_ENTRY_IN_PROGRESS` too, for a send-back with nothing uploaded in the same call:

```bash
curl -X POST "$BASE/nfs/requests/$RID/request-documents" \
  -H "Content-Type: application/json" \
  -d '{"missing_documents":["GAZETTE_NOTIFICATION"],"message_to_customer":"Customer has only the application form today","requested_by":"900003"}'
```

### 5.5 CP: customer portal — upload and record in one call

For a CP request uploaded from the portal (`channel=CP`), `POST /nfs/documents/upload`
stores the scans in ECMS and records the documents as received in the same call. Only
pending documents are accepted (or their alternative / an accepted address proof).
If the scans do not reach ECMS, the call fails and nothing is recorded. Several files
of one type, or two proofs for `ADDRESS_PROOF`, record that document once. When nothing
is left pending, the request goes back to the stage that sent it back.

```bash
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=100000001" \
  -F "channel=CP" \
  -F "file=@passport.pdf"

# name change: form + newspaper in one call (document_type paired with file by index)
curl -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "document_type=NEWSPAPER_NOTIFICATION" \
  -F "uploaded_by=100000001" \
  -F "channel=CP" \
  -F "file=@form.pdf" \
  -F "file=@newspaper.pdf"
```

Response — the usual `data` array of stored documents, plus `missing_documents` (same
fields as the `documents-received` response):

```json
{
  "status_code": 201,
  "success": true,
  "data": [ { "document_id": "…", "document_type": "PASSPORT", "verification_status": "PENDING", "…": "…" } ],
  "missing_documents": {
    "request_id": "3ab7…",
    "ticket_number": "NFS-ANC-20261010-000123",
    "status": "PENDING_DOCUMENTS",
    "document_status": "DOCUMENTS_RECEIVED",
    "received": ["PASSPORT"],
    "pending": [],
    "awaiting_upload": [],
    "ready_for_review": true,
    "message": "All missing documents received and uploaded. The request has been returned for review."
  }
}
```

### 5.6 List — `GET /nfs/requests/{request_id}/missing-documents`

```bash
curl "$BASE/nfs/requests/$RID/missing-documents"
```

Returns `status`, `document_status`, `pending`, `awaiting_upload` (received, scan not
yet uploaded in data entry), and one entry per row: `document_type`, `document_name`,
`status`, `stage`, `round`, `requested_at`, `received_at`, `received_type`,
`received_document_id`, `reminder_count`, and `accepted_document_types` for
`ADDRESS_PROOF`.

### 5.7 Generic send-back — `POST /nfs/requests/{request_id}/request-documents`

Same effect as a QC send-back (request in `PENDING_QC`), an approver send-back
(request in `PENDING_APPROVAL`), or a data-entry send-back (request in
`DATA_ENTRY_IN_PROGRESS`, 5.4) — goes through the workflow either way.

```bash
curl -X POST "$BASE/nfs/requests/$RID/request-documents" \
  -H "Content-Type: application/json" \
  -d '{"missing_documents":["ADDRESS_PROOF"],"message_to_customer":"Please submit a self-attested address proof","requested_by":"900001"}'
```

### 5.8 SLA and notifications

| When | What happens |
|------|--------------|
| Send-back | SMS + email "documents required"; deadline = send-back + 7 days |
| Day 3 | Reminder SMS + email, if anything is still pending |
| Day 7 | If documents are still not received: auto-withdraw — status `WITHDRAWN`, rows `EXPIRED`, SMS + email "request closed" |

- Config keys `nfs.missing_docs.reminder_days` (default 3) and
  `nfs.missing_docs.expiry_days` (default 7); read when the request is initiated.
- A confirmation that lands right at the deadline wins over the auto-withdraw.
- Where to submit: the SMS and email tell every channel "at your nearest post office".
  The receipt is recorded with `received_via = Portal` for a CP portal upload and
  `PostOffice` when an office confirms it (any channel, CP included).
- The email lists each pending document; for address proof it lists the accepted proofs.

Sample SMS (common DLT templates in `core/constants/sms.go`; deadline in IST):

> Dear Ramesh, 1 document(s) are required to process your PLI/RPLI address change request vide Ticket No. NFS-ANC-20261010-000123. Please submit them at your nearest post office by 17-10-2026, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST

> Dear Ramesh, reminder: 1 document(s) are still pending for your PLI/RPLI address change request vide Ticket No. NFS-ANC-20261010-000123. Please submit them at your nearest post office by 17-10-2026, failing which the request will be closed. If you did not initiate this request, please contact your nearest post office - INDIAPOST

> Dear Ramesh, your PLI/RPLI address change request vide Ticket No. NFS-ANC-20261010-000123 has been closed as the required documents were not received by 17-10-2026. You may submit a fresh request. For assistance, please contact your nearest post office - INDIAPOST

### 5.9 Negative tests (expect 422)

```bash
# a specific proof in a send-back (send back ADDRESS_PROOF instead)
curl -X POST "$BASE/nfs/address-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d '{"decision":"SEND_BACK","reviewed_by":900001,"missing_documents":["PASSPORT"]}'

# two proofs for the same item
curl -X POST "$BASE/nfs/requests/$RID/documents-received" \
  -H "Content-Type: application/json" \
  -d '{"received_documents":["PASSPORT","WATER_BILL"],"received_by":900003}'

# data entry before the receipt is recorded at the post office
curl -X PUT "$BASE/nfs/address-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=PASSPORT" \
  -F "uploaded_by=900003" \
  -F "file=@passport.pdf"

# data-entry send-back: the uploaded document is also listed as missing
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@form.pdf" \
  -F "missing_documents=NAME_CHANGE_APPLICATION_FORM"

# data-entry send-back while post-office scans are still awaited (upload them first)
curl -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=17102077" \
  -F "document_type=NAME_CHANGE_APPLICATION_FORM" \
  -F "uploaded_by=900003" \
  -F "file=@form.pdf" \
  -F "missing_documents=GAZETTE_NOTIFICATION"
```

---

## 6. Withdraw (both journeys) — `POST /nfs/requests/{request_id}/withdraw`

JSON. Allowed in `CREATED`, `DATA_ENTRY_IN_PROGRESS`, `PENDING_DOCUMENTS`,
`PENDING_QC`, `PENDING_APPROVAL`. `IMS`, `IMSCPC` and portal requests are withdrawn at
once; `CP` / `AP` requests get an OTP and finish with
`POST /nfs/requests/{request_id}/withdraw/confirm`. A withdrawal while documents are
awaited also closes the pending missing-document rows.

```bash
curl -X POST "$BASE/nfs/requests/$RID/withdraw" \
  -H "Content-Type: application/json" \
  -d '{"withdrawal_reason":"changed mind","requested_by":"100000001"}'
```

Response:

```json
{
  "status_code": 200,
  "success": true,
  "data": {
    "request_id": "9f1c…",
    "status": "WITHDRAWN",
    "message": "Your request has been withdrawn successfully."
  }
}
```

When `partial_processing_flag = true` the status is `PENDING_WITHDRAWAL_APPROVAL`
(CPC approval required) and `withdrawal_id` is included.

### Error responses (all endpoints)

Errors use the standard envelope, e.g. a bad status transition or a failed HO lookup:

```json
{ "status_code": 422, "success": false, "message": "request … is in status …; data entry is only allowed for DATA_ENTRY_IN_PROGRESS requests or requests waiting for missing documents" }
{ "status_code": 422, "success": false, "message": "invalid servicing office: failed to resolve head office" }
```

---

## 7. Head Office (`ho_office_id`) resolution

At initiation (MANUAL) the handler calls the bemasterdata office-details API with the
`office_id` and stores `data.ho_id` on the request as `ho_office_id` (column added by
migration `026_add_data_entry_status_and_ho_office.sql`). Data entry reuses it.

```
GET {bemasterdata}/offices2/get-office-details?office-id={office_id}
→ data.ho_id   (e.g. office_id 17102077 → ho_id 17360015)
```

Base URL is read from config key `bemasterdata.baseurl`, defaulting to
`https://dev.cept.gov.in/bemasterdata/v1`. If the office cannot be resolved, initiation
fails and no request is created: HTTP `422` ("invalid servicing office: failed to resolve
head office") for a bad office, HTTP `503` when the master data service is unavailable.

---

## 8. Prerequisites

- Apply migration `026_add_data_entry_status_and_ho_office.sql` (adds the
  `DATA_ENTRY_IN_PROGRESS` enum value and the `ho_office_id` column).
- Apply migration `053_missing_documents_send_back.sql` **before** deploying the
  missing-documents code: it adds `service_request.document_status`, the
  missing-document columns and the address-proof document types (PostgreSQL 12+,
  safe to re-run).
- Register the three missing-documents DLT templates and set their IDs in
  `core/constants/sms.go` (`TemplateDocumentsRequired`, `TemplateDocumentsReminder`,
  `TemplateRequestClosedDocsNotReceived`); until then only the email is sent.
- Every Temporal worker must register the activities `MarkDocumentsMissing`,
  `SendMissingDocNotification`, `AutoWithdrawMissingDocs` and `CancelMissingDocs`.
- `office_id` must exist in the bemasterdata office-details service.
- Files: PDF / JPG / JPEG / PNG, max 5 MB each; at least one file per data-entry call.

---

## 9. Same flow for bank detail, customer ID merge / unmerge and Form 121

The manual bank detail change, customer ID merge, customer ID unmerge and Form 121
journeys use the same missing-documents send-back as section 5: QC or the approver
sends back with `missing_documents`; CP customers upload on the portal (one call);
at a post office `documents-received` then data entry for the scans, then QC; reminder
on day 3, auto-withdraw on day 7.

| Journey | Request type | QC review | Approve | Data entry |
|---------|--------------|-----------|---------|------------|
| Bank detail | `BANK_DETAIL_CHANGE` | `POST /nfs/bank-detail/{id}/qc-review` | `POST /nfs/bank-detail/{id}/approve` | `PUT /nfs/bank-detail/{id}/data-entry` |
| Merge | `MERGE_CUSTOMER_ID` | `POST /nfs/cid/{id}/qc-review` | `POST /nfs/cid-merge/{id}/approve` | `PUT /nfs/cid-merge/{id}/data-entry` |
| Unmerge | `UNMERGE_CUSTOMER_ID` | `POST /nfs/cid/{id}/qc-review` | `POST /nfs/cid-unmerge/{id}/approve` | `PUT /nfs/cid-unmerge/{id}/data-entry` |
| Form 121 | `FORM_121_DECLARATION` | `POST /nfs/form-121/{id}/qc-review` | `POST /nfs/form-121/{id}/approve` | `PUT /nfs/form-121/{id}/data-entry` |

Document rules (`core/domain/nfs_document_type.go`):

| Journey | Always required | Either-or | Optional |
|---------|-----------------|-----------|----------|
| Bank detail | — | `CANCELLED_CHEQUE` **or** `BANK_PASSBOOK` **or** `BANK_STATEMENT` | `BANK_DETAIL_CHANGE_APPLICATION_FORM` |
| Merge | `MERGING_FORM` | — | `CID_MERGE_APPLICATION_FORM`, `POLICY_BOND`, `AADHAAR_CARD`, `PAN_CARD`, `IDENTITY_PROOF`, `ADDRESS_PROOF` |
| Unmerge | `ORIGINAL_MERGE_FORM_COPY` | `UNMERGE_FORM` **or** `UNMERGING_FORM` (the same form) | `CID_UNMERGE_APPLICATION_FORM`, `POLICY_BOND`, `AADHAAR_CARD`, `PAN_CARD`, `IDENTITY_PROOF`, `ADDRESS_PROOF` |
| Form 121 | `FORM_121_DECLARATION` | — | `PAN_CARD` |

- Approve accepts `SEND_BACK` with `missing_documents` on all four. For merge / unmerge,
  `REDIRECT` is treated as `SEND_BACK`.
- Unmerge data entry now also accepts `ORIGINAL_MERGE_FORM_COPY`.
- SMS request-type labels: "bank details change", "customer ID merge", "customer ID
  unmerge", "Form 121 declaration".
- Requests started before this change keep the old QC send-back (back to data entry).
- Form 121 declarations filed by an agent without a `customer_id` get no SMS / email
  (the notification looks the customer up by `customer_id`).
