#!/usr/bin/env bash
# End-to-end manual curls for the Bank Detail NFS journey (migration 030 + handlers).
#
# Two journeys:
#   MANUAL   : initiate -> data-entry -> qc-review -> approve
#   eKYC 2FA : initiate (auth_method=AADHAAR) -> confirm-2fa (Aadhaar) -> confirm-2fa (Email)
#
# Operations carried by every request: ADD | UPDATE | DEACTIVATE (operation flag).
#
# Requires: curl, and jq (to auto-capture request_id).
# Run a section at a time, or `bash bank_detail_curls.sh` for the manual ADD happy path.
set -e

# ── config ────────────────────────────────────────────────────────────────────
BASE=http://localhost:8080/v1
CUST=100000001        # a customer_id that EXISTS in your DB
OFFICE=17102077       # 8-digit office_id valid in bemasterdata (ho_id fetched live)
QC_USER=900001        # QC reviewer id (integer)
APPROVER=900002       # approver id (integer)
UPLOADER=900001       # operator doing data entry (string)
ACCOUNT_ID=555        # an existing customer_bank_account.id (for UPDATE / DEACTIVATE)

# ── conventions ───────────────────────────────────────────────────────────────
#   initiate + data-entry            -> multipart/form-data (-F)
#   confirm-2fa / qc-review / approve -> JSON
#   data-entry is a PUT
#   channel is case-sensitive (Portal/Mobile/PostOffice/CallCenter/AgentPortal)
#   customer_id, office_id, bank_account_id, reviewed_by, approved_by -> integers
#   uploaded_by                                                       -> string
#   bank doc types: CANCELLED_CHEQUE | BANK_PASSBOOK | BANK_STATEMENT |
#                   BANK_DETAIL_CHANGE_APPLICATION_FORM
#   one active BANK_DETAIL_CHANGE request per customer at a time
printf '%%PDF-1.4 test' > proof.pdf   # tiny dummy document used by the uploads below

# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY A — MANUAL: ADD a new bank account (happy path)
#   CREATED -> DATA_ENTRY_IN_PROGRESS -> PENDING_QC -> PENDING_APPROVAL -> COMPLETED
# ══════════════════════════════════════════════════════════════════════════════
echo "=== A1. INITIATE (MANUAL, ADD) ======================================="
INIT=$(curl -s -X POST "$BASE/nfs/bank-detail/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=MANUAL" \
  -F "operation=ADD" \
  -F "channel=Portal" \
  -F "office_id=$OFFICE" \
  -F "account_number=123456789012" \
  -F "ifsc_code=SBIN0001234" \
  -F "bank_name=State Bank of India" \
  -F "branch_name=MG Road" \
  -F "account_type=SAVINGS" \
  -F "purpose=PAYOUT" \
  -F "is_primary=true")
echo "$INIT"
RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID"

echo "=== A2. DATA ENTRY (PUT) — office + document -> PENDING_QC ============"
curl -s -X PUT "$BASE/nfs/bank-detail/$RID/data-entry" \
  -F "office_id=$OFFICE" \
  -F "document_type=CANCELLED_CHEQUE" \
  -F "uploaded_by=$UPLOADER" \
  -F "file=@proof.pdf"
echo
echo "   (optional operator edits: -F new_ifsc_code=HDFC0000123 -F new_bank_name='HDFC Bank' \\"
echo "                             -F new_account_type=SAVINGS -F new_purpose=BOTH)"

echo "=== A3. QC REVIEW: FORWARD -> PENDING_APPROVAL ======================="
curl -s -X POST "$BASE/nfs/bank-detail/$RID/qc-review" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER}"
echo

echo "=== A4. APPROVE -> COMPLETED ========================================="
curl -s -X POST "$BASE/nfs/bank-detail/$RID/approve" \
  -H "Content-Type: application/json" \
  -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER,\"remarks\":\"Verified\"}"
echo
echo "Done. Final status should be COMPLETED."

# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY B — MANUAL: UPDATE an existing bank account
# ══════════════════════════════════════════════════════════════════════════════
echo "=== B1. INITIATE (MANUAL, UPDATE) ===================================="
INIT=$(curl -s -X POST "$BASE/nfs/bank-detail/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=MANUAL" \
  -F "operation=UPDATE" \
  -F "channel=Portal" \
  -F "office_id=$OFFICE" \
  -F "bank_account_id=$ACCOUNT_ID" \
  -F "account_number=987654321098" \
  -F "ifsc_code=HDFC0000123" \
  -F "bank_name=HDFC Bank" \
  -F "branch_name=FC Road" \
  -F "account_type=SAVINGS" \
  -F "purpose=BOTH")
echo "$INIT"; RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID"

echo "=== B2. DATA ENTRY -> PENDING_QC ====================================="
curl -s -X PUT "$BASE/nfs/bank-detail/$RID/data-entry" \
  -F "office_id=$OFFICE" -F "document_type=BANK_PASSBOOK" -F "uploaded_by=$UPLOADER" -F "file=@proof.pdf"; echo
echo "=== B3. QC FORWARD ==================================================="
curl -s -X POST "$BASE/nfs/bank-detail/$RID/qc-review" -H "Content-Type: application/json" \
  -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER}"; echo
echo "=== B4. APPROVE ====================================================="
curl -s -X POST "$BASE/nfs/bank-detail/$RID/approve" -H "Content-Type: application/json" \
  -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER}"; echo

# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY C — MANUAL: DEACTIVATE (make an existing account inactive)
# ══════════════════════════════════════════════════════════════════════════════
echo "=== C1. INITIATE (MANUAL, DEACTIVATE) ================================"
INIT=$(curl -s -X POST "$BASE/nfs/bank-detail/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=MANUAL" \
  -F "operation=DEACTIVATE" \
  -F "channel=Portal" \
  -F "office_id=$OFFICE" \
  -F "bank_account_id=$ACCOUNT_ID" \
  -F "deactivation_reason=Account closed by customer")
echo "$INIT"; RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID"

echo "=== C2. DATA ENTRY -> PENDING_QC ====================================="
curl -s -X PUT "$BASE/nfs/bank-detail/$RID/data-entry" \
  -F "office_id=$OFFICE" -F "document_type=BANK_DETAIL_CHANGE_APPLICATION_FORM" -F "uploaded_by=$UPLOADER" -F "file=@proof.pdf"; echo
echo "=== C3. QC FORWARD ==================================================="
curl -s -X POST "$BASE/nfs/bank-detail/$RID/qc-review" -H "Content-Type: application/json" \
  -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER}"; echo
echo "=== C4. APPROVE ====================================================="
curl -s -X POST "$BASE/nfs/bank-detail/$RID/approve" -H "Content-Type: application/json" \
  -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER}"; echo

# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY D — eKYC 2FA: ADD (Aadhaar OTP + Email OTP, applied immediately)
#   No office / QC / approver. Customer must have completed eKYC (vaulted UIDAI key).
#   CREATED -> (Aadhaar OTP) -> (Email OTP) -> COMPLETED
# ══════════════════════════════════════════════════════════════════════════════
echo "=== D1. INITIATE (AADHAAR / eKYC, ADD) — office not required =========="
INIT=$(curl -s -X POST "$BASE/nfs/bank-detail/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=AADHAAR" \
  -F "operation=ADD" \
  -F "channel=Mobile" \
  -F "account_number=123456789012" \
  -F "ifsc_code=SBIN0001234" \
  -F "bank_name=State Bank of India" \
  -F "account_type=SAVINGS" \
  -F "purpose=PAYOUT")
echo "$INIT"; RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID   (an Aadhaar OTP is now sent to the registered mobile)"

echo "=== D2. CONFIRM 2FA — FACTOR 1 (Aadhaar OTP) ========================="
echo "   response says: 'Aadhaar OTP verified. Email OTP sent ...'"
curl -s -X POST "$BASE/nfs/bank-detail/$RID/confirm-2fa" \
  -H "Content-Type: application/json" \
  -d "{\"otp\":\"123456\"}"
echo

echo "=== D3. CONFIRM 2FA — FACTOR 2 (Email OTP) -> applied, COMPLETED ======"
curl -s -X POST "$BASE/nfs/bank-detail/$RID/confirm-2fa" \
  -H "Content-Type: application/json" \
  -d "{\"otp\":\"654321\"}"
echo
echo "Done. Both factors passed -> change applied -> status COMPLETED."

# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY E — eKYC 2FA: UPDATE and DEACTIVATE (initiate variants)
#   Follow each with the same two D2/D3 confirm-2fa calls.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== E1. INITIATE (AADHAAR, UPDATE) ==================================="
curl -s -X POST "$BASE/nfs/bank-detail/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=AADHAAR" \
  -F "operation=UPDATE" \
  -F "channel=Mobile" \
  -F "bank_account_id=$ACCOUNT_ID" \
  -F "account_number=987654321098" \
  -F "ifsc_code=HDFC0000123" \
  -F "bank_name=HDFC Bank" \
  -F "account_type=SAVINGS" \
  -F "purpose=BOTH"
echo
echo "=== E2. INITIATE (AADHAAR, DEACTIVATE) =============================="
curl -s -X POST "$BASE/nfs/bank-detail/initiate" \
  -F "customer_id=$CUST" \
  -F "auth_method=AADHAAR" \
  -F "operation=DEACTIVATE" \
  -F "channel=Mobile" \
  -F "bank_account_id=$ACCOUNT_ID" \
  -F "deactivation_reason=Account closed by customer"
echo
echo "   -> then POST /nfs/bank-detail/{request_id}/confirm-2fa twice (Aadhaar, then Email)."

# ══════════════════════════════════════════════════════════════════════════════
# OPTIONAL VARIANTS (run manually)
# ══════════════════════════════════════════════════════════════════════════════
#
# QC SEND_BACK (PENDING_QC -> DATA_ENTRY_IN_PROGRESS), then re-run data-entry:
#   curl -s -X POST "$BASE/nfs/bank-detail/$RID/qc-review" \
#     -H "Content-Type: application/json" \
#     -d "{\"decision\":\"SEND_BACK\",\"reviewed_by\":$QC_USER,\"remarks\":\"Cheque illegible\",\"missing_documents\":[\"CANCELLED_CHEQUE\"]}"
#
# APPROVE with REJECT (rejection_reason is mandatory):
#   curl -s -X POST "$BASE/nfs/bank-detail/$RID/approve" \
#     -H "Content-Type: application/json" \
#     -d "{\"decision\":\"REJECT\",\"approved_by\":$APPROVER,\"rejection_reason\":\"Account mismatch\"}"
#
# Initiate with documents attached up-front (Portal/AgentPortal only):
#   add  -F "document_type=CANCELLED_CHEQUE" -F "file=@proof.pdf"  to the A1 initiate call.
