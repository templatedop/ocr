#!/usr/bin/env bash
# End-to-end MANUAL PAN Change (request_type PAN_CHANGE, migration 063).
#
# Flow (IMS / IMSCPC / other channels):
#   CREATED -> DATA_ENTRY_IN_PROGRESS -> PENDING_QC -> PENDING_APPROVAL -> COMPLETED
# Flow (CP): documents at indexing, data entry skipped:
#   CREATED -> PENDING_QC -> PENDING_APPROVAL -> COMPLETED
#
# Send-back (missing documents) from data entry, QC or the approver:
#   -> PENDING_DOCUMENTS (DOCUMENTS_MISSING) -> documents-received -> back to the stage
#
# Requires: curl, jq. Run top-to-bottom: `bash pan_change_curls.sh`
set -e

# ── config ────────────────────────────────────────────────────────────────────
BASE=http://localhost:8080/v1
CUST=100000001        # a customer_id that EXISTS in your DB
OFFICE=17102077       # 8-digit office_id that is VALID in bemasterdata
IMS_USER=900003       # IMS user creating the request (channel=IMS)
UPLOADER=900001       # operator doing data entry
QC_USER=900001        # QC reviewer id
APPROVER=900002       # approver id
NEW_PAN=ABCDE1234F    # format AAAAA9999A (only the format is checked for now)

# ── conventions ───────────────────────────────────────────────────────────────
#   initiate + data-entry          -> multipart/form-data (-F)
#   qc-review / approve            -> JSON
#   data-entry is a PUT
#   document types: PAN_CARD | PAN_CHANGE_APPLICATION_FORM | IDENTITY_PROOF
#   send-back document types (missing_documents): same list; PAN_CARD is mandatory

printf '%%PDF-1.4 test' > proof.pdf

echo "=== 1. INITIATE (IMS) — indexing, documents come at data entry ========="
INIT=$(curl -s -X POST "$BASE/nfs/pan-change/initiate" \
  -F "customer_id=$CUST" \
  -F "new_pan=$NEW_PAN" \
  -F "channel=IMS" \
  -F "created_by=$IMS_USER" \
  -F "office_id=$OFFICE")
echo "$INIT"
RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID   (workflow moves it to DATA_ENTRY_IN_PROGRESS)"

echo "=== 2. DATA ENTRY (PUT) — office + PAN card -> PENDING_QC ==============="
curl -s -X PUT "$BASE/nfs/pan-change/$RID/data-entry" \
  -F "office_id=$OFFICE" \
  -F "document_type=PAN_CARD" \
  -F "uploaded_by=$UPLOADER" \
  -F "updated_by=$UPLOADER" \
  -F "file=@proof.pdf"
echo
echo "   (optional correction: -F new_pan=ABCDE1235F)"
echo "   (send back from data entry: -F missing_documents=PAN_CHANGE_APPLICATION_FORM -F remarks='form not signed')"

echo "=== 3. QC REVIEW: FORWARD -> PENDING_APPROVAL =========================="
curl -s -X POST "$BASE/nfs/pan-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER}"
echo

echo "=== 4. APPROVE -> COMPLETED (PAN written to customer_identity) ========="
curl -s -X POST "$BASE/nfs/pan-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER,\"remarks\":\"Approved\"}"
echo

echo "=== 5. STATUS ========================================================="
curl -s "$BASE/customer/requests/$RID" | jq '.data | {status, pan_detail}' || true

# ──────────────────────────────────────────────────────────────────────────────
# OPTIONAL VARIANTS
# ──────────────────────────────────────────────────────────────────────────────
#
# CP channel — documents mandatory at indexing, data entry skipped (-> PENDING_QC):
#   curl -s -X POST "$BASE/nfs/pan-change/initiate" \
#     -F "customer_id=$CUST" -F "new_pan=$NEW_PAN" -F "channel=CP" -F "office_id=$OFFICE" \
#     -F "document_type=PAN_CARD" -F "uploaded_by=$CUST" -F "file=@proof.pdf"
#
# QC SEND_BACK (missing documents) -> PENDING_DOCUMENTS:
#   curl -s -X POST "$BASE/nfs/pan-change/$RID/qc-review" -H "Content-Type: application/json" \
#     -d "{\"decision\":\"SEND_BACK\",\"reviewed_by\":$QC_USER,\"remarks\":\"PAN card illegible\",\"missing_documents\":[\"PAN_CARD\"]}"
#   # documents received at the post office -> DATA_ENTRY_IN_PROGRESS (upload scans, then QC):
#   curl -s -X POST "$BASE/nfs/requests/$RID/documents-received" -H "Content-Type: application/json" \
#     -d "{\"received_documents\":[\"PAN_CARD\"],\"received_by\":$UPLOADER}"
#   curl -s -X PUT "$BASE/nfs/pan-change/$RID/data-entry" \
#     -F "office_id=$OFFICE" -F "document_type=PAN_CARD" -F "uploaded_by=$UPLOADER" -F "file=@proof.pdf"
#   curl -s "$BASE/nfs/requests/$RID/missing-documents"
#
# Approver SEND_BACK -> PENDING_DOCUMENTS (back to the approver once received on the portal):
#   curl -s -X POST "$BASE/nfs/pan-change/$RID/approve" -H "Content-Type: application/json" \
#     -d "{\"decision\":\"SEND_BACK\",\"approved_by\":$APPROVER,\"remarks\":\"Need ID proof\",\"missing_documents\":[\"IDENTITY_PROOF\"]}"
#
# Approver REJECT (rejection_reason required):
#   curl -s -X POST "$BASE/nfs/pan-change/$RID/approve" -H "Content-Type: application/json" \
#     -d "{\"decision\":\"REJECT\",\"approved_by\":$APPROVER,\"rejection_reason\":\"PAN does not match the card\"}"
#
# Withdraw (any stage before approval):
#   curl -s -X POST "$BASE/nfs/requests/$RID/withdraw" -H "Content-Type: application/json" \
#     -d "{\"withdrawal_reason\":\"Customer request\",\"requested_by\":\"$CUST\"}"
