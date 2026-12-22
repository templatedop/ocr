#!/usr/bin/env bash
# End-to-end MANUAL Name Change (WF-NFS-004) with the new DATA-ENTRY stage.
#
# Flow:  CREATED -> DATA_ENTRY_IN_PROGRESS -> PENDING_QC -> PENDING_APPROVAL -> COMPLETED
#
# Requires: curl, jq (to auto-capture request_id).
# Run top-to-bottom: `bash name_change_curls.sh`
set -e

# ── config ────────────────────────────────────────────────────────────────────
BASE=http://localhost:8080/v1
CUST=100000001        # a customer_id that EXISTS in your DB
OFFICE=17102077       # 8-digit office_id that is VALID in bemasterdata (ho_id is fetched live)
QC_USER=900001        # QC reviewer id
APPROVER=900002       # approver id
UPLOADER=900001       # operator doing data entry (string)

# ── conventions ───────────────────────────────────────────────────────────────
#   initiate + data-entry           -> multipart/form-data (-F)
#   qc-review / approve / withdraw   -> JSON
#   data-entry is a PUT
#   channel is case-sensitive (Portal/Mobile/PostOffice/CallCenter/AgentPortal)
#   customer_id, office_id, reviewed_by, approved_by -> integers
#   uploaded_by, requested_by                        -> strings
#   name doc types: GAZETTE_NOTIFICATION | NEWSPAPER_NOTIFICATION | NAME_CHANGE_APPLICATION_FORM

echo "=== 1. INITIATE (MANUAL) — indexing only, NO documents ================"
INIT=$(curl -s -X POST "$BASE/nfs/name-change/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=MANUAL" \
  -F 'new_name={"salutation":"Mr","first_name":"Ravi","middle_name":"","last_name":"Kumar"}' \
  -F "channel=Portal" \
  -F "office_id=$OFFICE")
echo "$INIT"
RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID"
echo "   -> status is CREATED; workflow moves it to DATA_ENTRY_IN_PROGRESS"

echo "=== 2. DATA ENTRY (PUT) — office + documents -> PENDING_QC ============="
printf '%%PDF-1.4 test' > proof.pdf
curl -s -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
  -F "office_id=$OFFICE" \
  -F "document_type=GAZETTE_NOTIFICATION" \
  -F "uploaded_by=$UPLOADER" \
  -F "file=@proof.pdf"
echo
echo "   -> resolves ho_office_id from office-details API, stores it, uploads docs,"
echo "      then signals data_entry_submitted -> status PENDING_QC"
echo "      (optional edits: -F new_first_name=Ravindra -F new_last_name=Kumar)"

echo "=== 3. QC REVIEW: FORWARD -> PENDING_APPROVAL ========================="
curl -s -X POST "$BASE/nfs/name-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER}"
echo

echo "=== 4. APPROVE -> COMPLETED =========================================="
curl -s -X POST "$BASE/nfs/name-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER,\"remarks\":\"Approved\"}"
echo
echo "Done. Final status should be COMPLETED."

# ──────────────────────────────────────────────────────────────────────────────
# OPTIONAL VARIANTS
# ──────────────────────────────────────────────────────────────────────────────
#
# QC SEND_BACK -> DATA_ENTRY_IN_PROGRESS, then re-run DATA ENTRY returns to QC:
#   curl -s -X POST "$BASE/nfs/name-change/$RID/qc-review" \
#     -H "Content-Type: application/json" \
#     -d "{\"decision\":\"SEND_BACK\",\"reviewed_by\":$QC_USER,\"remarks\":\"Doc illegible\",\"missing_documents\":[\"GAZETTE_NOTIFICATION\"]}"
#   curl -s -X PUT "$BASE/nfs/name-change/$RID/data-entry" \
#     -F "office_id=$OFFICE" -F "document_type=GAZETTE_NOTIFICATION" \
#     -F "uploaded_by=$UPLOADER" -F "file=@proof.pdf"          # -> back to PENDING_QC
#
# Approver REJECT (rejection_reason required):
#   curl -s -X POST "$BASE/nfs/name-change/$RID/approve" \
#     -H "Content-Type: application/json" \
#     -d "{\"decision\":\"REJECT\",\"approved_by\":$APPROVER,\"rejection_reason\":\"Invalid document\"}"
#
# Withdraw (CREATED / DATA_ENTRY_IN_PROGRESS / PENDING_DOCUMENTS / PENDING_QC / PENDING_APPROVAL):
#   curl -s -X POST "$BASE/nfs/requests/$RID/withdraw" \
#     -H "Content-Type: application/json" \
#     -d "{\"withdrawal_reason\":\"changed mind\",\"requested_by\":\"$CUST\"}"
