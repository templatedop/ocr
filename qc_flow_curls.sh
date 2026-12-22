#!/usr/bin/env bash
# End-to-end manual NFS QC workflow check (Address Change WF-NFS-002).
# Name Change (WF-NFS-004) is identical — swap the path prefix to /nfs/name-change.
#
# Requires: curl, and jq (to auto-capture request_id). On Git Bash:  `where jq`
# Run step-by-step, or `bash qc_flow_curls.sh` to run the happy path top to bottom.
set -e

# ── config ────────────────────────────────────────────────────────────────────
BASE=http://localhost:8080/v1
CUST=100000001        # a customer_id that EXISTS in your DB
OFFICE=12345678       # 8-digit office_id valid in your env
QC_USER=900001        # QC reviewer id
APPROVER=900002       # approver id

# ── conventions ─────────────────────────────────────────────────────────────
#   initiate + documents/upload  -> multipart/form-data (-F)
#   everything else              -> JSON
#   channel is case-sensitive (Portal/Mobile/PostOffice/CallCenter/AgentPortal)
#   customer_id, office_id, reviewed_by, approved_by  -> integers
#   assigned_to, requested_by, uploaded_by, submitted_by -> strings
#   one active request per customer per type at a time

echo "=== 1. INITIATE (MANUAL) ============================================="
INIT=$(curl -s -X POST "$BASE/nfs/address-change/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=MANUAL" \
  -F "address_update_for=INSURED" \
  -F "address_type=COMMUNICATION" \
  -F "new_address_line1=12 MG Road" \
  -F "new_city=Pune" \
  -F "new_district=Pune" \
  -F "new_state=Maharashtra" \
  -F "new_pincode=411001" \
  -F "channel=Portal" \
  -F "office_id=$OFFICE")
echo "$INIT"
RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID"

echo "=== 2. UPLOAD DOCUMENT -> advances workflow to PENDING_QC ============="
printf '%%PDF-1.4 test' > proof.pdf
curl -s -X POST "$BASE/nfs/documents/upload" \
  -F "request_id=$RID" \
  -F "document_type=ADDRESS_PROOF" \
  -F "uploaded_by=$QC_USER" \
  -F "channel=Portal" \
  -F "file=@proof.pdf"
echo
echo "   -> verify in DB: SELECT status FROM customer_core.service_request WHERE request_id='$RID';  (expect PENDING_QC)"

echo "=== 3. QC REVIEW: FORWARD -> PENDING_APPROVAL ========================="
curl -s -X POST "$BASE/nfs/address-change/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER}"
echo

echo "=== 4. ASSIGN -> IN_PROGRESS ========================================="
curl -s -X POST "$BASE/nfs/requests/$RID/assign" \
  -H "Content-Type: application/json" \
  -d "{\"assigned_to\":\"$APPROVER\",\"reason\":\"pickup\"}"
echo

echo "=== 5. APPROVE -> COMPLETED =========================================="
curl -s -X POST "$BASE/nfs/address-change/$RID/approve" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER,\"remarks\":\"Approved\"}"
echo
echo "Done. Final status should be COMPLETED."

# ──────────────────────────────────────────────────────────────────────────────
# OPTIONAL VARIANTS (run manually, not part of the happy path above)
# ──────────────────────────────────────────────────────────────────────────────
#
# QC SEND_BACK (PENDING_QC -> PENDING_DOCUMENTS), then re-upload returns to QC:
#   curl -s -X POST "$BASE/nfs/address-change/$RID/qc-review" \
#     -H "Content-Type: application/json" \
#     -d "{\"decision\":\"SEND_BACK\",\"reviewed_by\":$QC_USER,\"remarks\":\"Proof illegible\",\"missing_documents\":[\"ADDRESS_PROOF\"]}"
#   curl -s -X POST "$BASE/nfs/documents/upload" \
#     -F "request_id=$RID" -F "document_type=ADDRESS_PROOF" \
#     -F "uploaded_by=$CUST" -F "channel=Portal" -F "file=@proof.pdf"   # -> back to PENDING_QC
#
# Approver REJECT (rejection_reason required):
#   curl -s -X POST "$BASE/nfs/address-change/$RID/approve" \
#     -H "Content-Type: application/json" \
#     -d "{\"decision\":\"REJECT\",\"approved_by\":$APPROVER,\"rejection_reason\":\"Invalid proof\"}"
#
# Withdraw (allowed in CREATED / PENDING_DOCUMENTS / PENDING_QC / PENDING_APPROVAL):
#   curl -s -X POST "$BASE/nfs/requests/$RID/withdraw" \
#     -H "Content-Type: application/json" \
#     -d "{\"withdrawal_reason\":\"changed mind\",\"requested_by\":\"$CUST\"}"
#
# Inspect CPC queue / stats:
#   curl -s "$BASE/nfs/cpc/queue?status=PENDING_QC&office_id=$OFFICE"   # QC-only view
#   curl -s "$BASE/nfs/cpc/queue?office_id=$OFFICE"                     # default (includes PENDING_QC)
#   curl -s "$BASE/nfs/cpc/queue/stats?office_id=$OFFICE"               # data.stats.total_qc
#
# NAME CHANGE: same sequence, prefix /nfs/name-change; initiate also needs
#   -F 'new_name={"salutation":"Mr","first_name":"Ravi","last_name":"Kumar"}'
#   -F "document_type=GAZETTE" -F "uploaded_by=$QC_USER" -F "file=@proof.pdf"
