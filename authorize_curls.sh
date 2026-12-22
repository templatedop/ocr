#!/usr/bin/env bash
# Manual curls for the backend-side collections authorize (first premium AND
# renewal / loan). See docs/PMTGW_Backend_Implementation.md section 10a.
#
# Flow under test:
#   indent (app_params.authorize_items) -> callback SUCCESS
#     -> PaymentAuthorizeWorkflow -> POST beimscollections /v1/collections/authorize
#     -> payment_transaction.authorize_response  (+ data.authorize on status-check)
#
# issue_ho_id (2026-10-28): beimscollections refuses a channel_code "CP" authorize
# without a positive issue_ho_id (400 "issue_ho_id must be a positive integer for
# CP authorize"). It is captured by the FRONTEND only and passed through unchanged
# (item issue_ho_id, else app_params.issue_ho_id) - this service never derives it:
#   first premium -> the proposal's CPC office id
#   renewal       -> the Calculate (compute-renewal) response
#   loan          -> the policy-services repayment summary
# Section 0 shows where it comes from; every payload below carries it.
#
# Requires: curl, jq, psql.   Run one section at a time.
#
# beimscollections.mock=true  -> the IMS call is skipped and answered per item with
#                                MOCK-<txn>-<n> receipts (everything else is real).
# beimscollections.mock=false -> the REAL IMS is called; it books real collections
#                                on that environment. Use section 6 first to see
#                                the real response shape.
set -euo pipefail

BASE="${BASE:-http://localhost:8080/v1}"
SHARED_SECRET="${SHARED_SECRET:-jADAPfapLFhqMA0Zje5-y_MhP9or70xd1hTdnwU4ERY}"   # pmtgw.callback.sharedsecret
PSQL="${PSQL:-psql -h localhost -U postgres -d customer}"
IMS="${IMS:-https://dev.cept.gov.in/beimscollections}"                          # beimscollections.baseurl
POLICY_SVC="${POLICY_SVC:-https://dev.cept.gov.in/beimspolicyservices}"         # loan repayment summary
RENEWAL_POLICY="${RENEWAL_POLICY:-PLI/GJ/1001}"
LOAN_POLICY="${LOAN_POLICY:-0000005185723}"

new_txn_id() {   # 13 chars: P + base36(epoch ms) + 4 random - same as the frontend
  local n ms s="" d i digits=0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ
  ms=$(date +%s%3N); n=$ms
  while [ "$n" -gt 0 ]; do d=$(( n % 36 )); s="${digits:$d:1}$s"; n=$(( n / 36 )); done
  for i in 1 2 3 4; do s="${s}${digits:$(( RANDOM % 36 )):1}"; done
  printf 'P%s' "$s"
}

# Helpers: create an indent from a JSON file/stdin body; send SUCCESS callback; poll status.
create_indent() {   # $1 = txn id, $2 = amount, $3 = note, $4 = app_params JSON
  curl -sS -X POST "$BASE/payment/sbiepay-indent" -H "Content-Type: application/json" -d @- <<JSON
{
  "application_id": 26, "transaction_id": "$1", "transaction_note": "$3",
  "facility_id": "17102077", "user_id": "100000001", "pincode": "560001",
  "app_params": $4,
  "product_id": "101", "account_head": {}, "amount": "$2", "gstbreakup": "NA",
  "authtype": "CUSTOM", "platform": "EXTERNAL", "network_address": "192.168.1.10",
  "gateway": "SBIEPAY", "payment_channel": "UPI", "payment_mode": "UPI"
}
JSON
}
callback_success() {   # $1 = txn id, $2 = indent id, $3 = processed amount
  curl -sS -X POST "$BASE/payment/callback" -H "Content-Type: application/json" -d @- <<JSON | jq .
{
  "application_id": 26, "transaction_id": "$1", "indent_id": "$2",
  "final_status": "SUCCESS", "sub_status": "AUTHORIZED",
  "status_description": "Transaction completed successfully",
  "transaction_processed_amount": "$3",
  "rrn": "123456789012", "bank_transaction_id": "BT1234567890", "currency": "INR",
  "shared_secret": "$SHARED_SECRET"
}
JSON
}
status_check() {   # $1 = txn id, $2 = indent id
  curl -sS -X POST "$BASE/payment/sbiepay-status-check" -H "Content-Type: application/json" \
    -d "{\"transaction_id\": \"$1\", \"indent_id\": \"$2\"}" | jq .
}
db_state() {       # $1 = txn id
  $PSQL -x -c "SELECT authorize_status, authorize_success, authorized_at, authorize_claimed_at,
                      jsonb_pretty(authorize_response) AS authorize_response
                 FROM customer_core.payment_transaction WHERE transaction_id='$1';"
}

# ══════════════════════════════════════════════════════════════════════════════
# 0. WHERE issue_ho_id COMES FROM (read-only). Add the auth header your
#    environment needs. A null here means the frontend will refuse the online
#    payment before the indent ("The issuing head office ... is not available").
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 0a. RENEWAL: Calculate (compute-renewal) response ==============="
curl -sS "$IMS/v1/collections/compute/renewal/$(printf %s "$RENEWAL_POLICY" | jq -sRr @uri)?advance_cycles=0&channel_code=CP" \
  -H "Authorization: Bearer ${IMS_TOKEN:-}" \
  | jq '{policy: (.data.policy_summary.policy_number // .policy_summary.policy_number),
         issue_ho_id: (.data.policy_summary.issue_ho_id // .data.issue_ho_id
                       // .policy_summary.issue_ho_id // .issue_ho_id)}'
echo "=== 0b. LOAN: repayment summary ======================================"
curl -sS "$POLICY_SVC/api/v1/policies/$LOAN_POLICY/loans/summary/repayment" \
  -H "Authorization: Bearer ${IMS_TOKEN:-}" \
  | jq '(.data // .) | {issue_ho_id, issue_post_office_id, issue_circle_id,
                        loans0_issue_ho_id: (.loans[0].issue_ho_id // null)}'
# Sample 0000005185723 (2026-10-23): issue_ho_id 32350001, issue_post_office_id 32350001.
echo

# ══════════════════════════════════════════════════════════════════════════════
# 1. FIRST PREMIUM - one INITIAL item, exactly what the frontend now builds
#    (src/lib/purchase-policy-authorize-item.js). net_banking_ref is null here:
#    the backend fills it with the indent id. product_code is an INTEGER.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 1. FIRST PREMIUM (authorize_items, 1 item) ======================"
T1="$(new_txn_id)"
R=$(create_indent "$T1" "5000" "PLI First Premium - PROP123456" '{
    "proposal_number": "PROP123456", "collection_type": "INITIAL",
    "office_id": 17102077, "issue_ho_id": 17102077, "created_by": 100000001,
    "product_category": "EA", "policy_type": "PLI",
    "mobile_number": "9876543210",
    "authorize_items": [{
      "channel_code": "CP", "collection_type": "INITIAL", "policy_type": "PLI",
      "product_category": "EA", "product_code": 1001,
      "base_amount": 5000, "advance_amount": 0, "first_year_preimium": 5000,
      "excess_premium": 0, "renewal_amount": 0, "rebate_amount": 0,
      "cgst_amount": 0, "sgst_amount": 0, "late_fee": 0, "arrears_amount": 0,
      "total_payable": 5000,
      "office_id": "17102077", "circle_office_id": "17102077", "issue_ho_id": 17102077,
      "created_by": "100000001",
      "payment_method": "ONLINE", "net_banking_ref": null, "net_banking_bank": "SBI",
      "remarks": "Initial premium paid online",
      "proposal_number": "PROP123456", "agent_code": null, "sp_group_id": null,
      "from_month": "2026-09-01", "to_month": "2026-09-30"
    }]
  }')
echo "$R" | jq .; I1=$(echo "$R" | jq -r '.data.indent_id')
callback_success "$T1" "$I1" "5000"
sleep 3
status_check "$T1" "$I1"
# Expect data.authorize = {success:true, attempts:1, items:[{index:0, success:true,
#   receipt_number:"...", ...}]}  (mock: receipt_number "MOCK-<txn>-0")
# issue_ho_id = the CPC office id (formData.cpcOfficeId), on the item AND app_params.
db_state "$T1"
# Expect authorize_status=DONE, authorize_success=t, authorize_response.items[0].data,
# and authorize_response.last_response = the raw IMS body.
echo

# ══════════════════════════════════════════════════════════════════════════════
# 2. RENEWAL - two policies in ONE payment (items sum to the amount collected)
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 2. RENEWAL, 2 policies (authorize_items, 2 items) ================"
T2="$(new_txn_id)"
R=$(create_indent "$T2" "3000" "RENEWAL - MULTIPLE" '{
    "policy_number": "MULTIPLE", "policy_numbers": ["PLI/GJ/1001", "PLI/GJ/1002"],
    "collection_type": "RENEWAL", "office_id": 17102077, "created_by": 100000001,
    "product_category": "EA", "policy_type": "PLI",
    "authorize_items": [
      { "channel_code": "CP", "collection_type": "RENEWAL", "policy_type": "PLI",
        "product_category": "EA", "product_code": "1001",
        "base_amount": 1000, "advance_amount": 0, "first_year_preimium": 0, "excess_premium": 0,
        "renewal_amount": 1000, "rebate_amount": 0, "cgst_amount": 0, "sgst_amount": 0,
        "late_fee": 0, "arrears_amount": 0, "total_payable": 1000,
        "office_id": "17102077", "circle_office_id": "17102077", "issue_ho_id": 21360043,
        "created_by": "100000001",
        "payment_method": "ONLINE", "net_banking_ref": "", "net_banking_bank": "SBI",
        "remarks": "Renewal", "policy_number": "PLI/GJ/1001", "agent_code": null, "sp_group_id": null,
        "from_month": "2026-09-01", "to_month": "2026-09-30" },
      { "channel_code": "CP", "collection_type": "RENEWAL", "policy_type": "PLI",
        "product_category": "EA", "product_code": "1001",
        "base_amount": 2000, "advance_amount": 0, "first_year_preimium": 0, "excess_premium": 0,
        "renewal_amount": 2000, "rebate_amount": 0, "cgst_amount": 0, "sgst_amount": 0,
        "late_fee": 0, "arrears_amount": 0, "total_payable": 2000,
        "office_id": "17102077", "circle_office_id": "17102077", "issue_ho_id": 21360043,
        "created_by": "100000001",
        "payment_method": "ONLINE", "net_banking_ref": "", "net_banking_bank": "SBI",
        "remarks": "Renewal", "policy_number": "PLI/GJ/1002", "agent_code": null, "sp_group_id": null,
        "from_month": "2026-09-01", "to_month": "2026-09-30" }
    ]
  }')
echo "$R" | jq .; I2=$(echo "$R" | jq -r '.data.indent_id')
callback_success "$T2" "$I2" "3000"
sleep 3
status_check "$T2" "$I2"
# issue_ho_id on each item = that policy's Calculate response (section 0a).
# Expect data.authorize.items with 2 entries (policy_number PLI/GJ/1001, PLI/GJ/1002),
# each with its own receipt_number. Note product_code "1001" (string) is sent to IMS
# as the integer 1001 - check the IMS request in the app log ("AuthorizeItems ...").
db_state "$T2"
echo

# ══════════════════════════════════════════════════════════════════════════════
# 2b. LOAN REPAYMENT - one LOAN_FULL and one LOAN_PARTIAL item in ONE payment.
#     Slim loan shape (verified 2026-10-02): loan_principal + loan_interest =
#     total_payable. issue_ho_id = the repayment summary's issue_ho_id (0b);
#     office_id = its issue_post_office_id (2026-10-23 decision).
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 2b. LOAN REPAYMENT, full + partial (authorize_items, 2 items) ====="
T2B="$(new_txn_id)"
R=$(create_indent "$T2B" "1500" "LOAN - MULTIPLE" '{
    "policy_number": "MULTIPLE", "policy_numbers": ["0000005185723", "0000001779341"],
    "collection_type": "LOAN", "office_id": 32350001, "created_by": 100000001,
    "product_category": "PLI", "policy_type": "PLI",
    "authorize_items": [
      { "channel_code": "CP", "collection_type": "LOAN_FULL", "created_by": "100000001",
        "expected_status": "ACTIVE", "loan_principal": 900, "loan_interest": 100,
        "total_payable": 1000, "office_id": "32350001", "issue_ho_id": 32350001,
        "payment_method": "ONLINE", "net_banking_ref": "", "net_banking_bank": "SBI",
        "policy_number": "0000005185723" },
      { "channel_code": "CP", "collection_type": "LOAN_PARTIAL", "created_by": "100000001",
        "expected_status": "ACTIVE", "loan_principal": 0, "loan_interest": 500,
        "total_payable": 500, "office_id": "32350001", "issue_ho_id": 32350001,
        "payment_method": "ONLINE", "net_banking_ref": "", "net_banking_bank": "SBI",
        "policy_number": "0000001779341" }
    ]
  }')
echo "$R" | jq .; I2B=$(echo "$R" | jq -r '.data.indent_id')
callback_success "$T2B" "$I2B" "1500"
sleep 3
status_check "$T2B" "$I2B"
# Expect 2 authorize items, each with its own receipt; the IMS request in the app
# log ("AuthorizeItems ...") carries issue_ho_id 32350001 on both.
db_state "$T2B"
echo

# ══════════════════════════════════════════════════════════════════════════════
# 2c. NEGATIVE - renewal item WITHOUT issue_ho_id. The backend does not derive
#     it (not from office_id, not from facility_id), so the item reaches IMS
#     without it. Real IMS: item refused 400 "issue_ho_id must be a positive
#     integer for CP authorize", recorded in authorize_response. Mock: accepted
#     (the mock does not model this rule) - check the app log instead.
#     The online frontend never sends this: it refuses before the indent.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 2c. NO issue_ho_id (refused by real IMS) ========================="
T2C="$(new_txn_id)"
R=$(create_indent "$T2C" "1000" "RENEWAL - NO HO" '{
    "policy_number": "PLI/GJ/1001", "collection_type": "RENEWAL", "office_id": 17102077,
    "authorize_items": [
      { "channel_code": "CP", "collection_type": "RENEWAL", "policy_type": "PLI",
        "product_category": "EA", "product_code": "1001",
        "base_amount": 1000, "advance_amount": 0, "first_year_preimium": 0, "excess_premium": 0,
        "renewal_amount": 1000, "rebate_amount": 0, "cgst_amount": 0, "sgst_amount": 0,
        "late_fee": 0, "arrears_amount": 0, "total_payable": 1000,
        "office_id": "17102077", "circle_office_id": "17102077", "created_by": "100000001",
        "payment_method": "ONLINE", "net_banking_ref": "", "net_banking_bank": "SBI",
        "remarks": "Renewal", "policy_number": "PLI/GJ/1001",
        "from_month": "2026-09-01", "to_month": "2026-09-30" } ]
  }')
I2C=$(echo "$R" | jq -r '.data.indent_id')
callback_success "$T2C" "$I2C" "1000"; sleep 3; status_check "$T2C" "$I2C"
db_state "$T2C"
echo

# ══════════════════════════════════════════════════════════════════════════════
# 3. NEGATIVE - items do not sum to the amount PMTGW collected (2999 vs 3000)
#    The backend must refuse WITHOUT calling IMS and must not retry.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 3. AMOUNT MISMATCH (must be refused, no IMS call) ================="
T3="$(new_txn_id)"
R=$(create_indent "$T3" "3000" "RENEWAL - MISMATCH" '{
    "policy_number": "PLI/GJ/1001", "collection_type": "RENEWAL",
    "authorize_items": [ { "collection_type": "RENEWAL", "product_code": 1001,
      "total_payable": 2999, "policy_number": "PLI/GJ/1001",
      "from_month": "2026-09-01", "to_month": "2026-09-30" } ]
  }')
I3=$(echo "$R" | jq -r '.data.indent_id')
callback_success "$T3" "$I3" "3000"
sleep 3
status_check "$T3" "$I3"
db_state "$T3"
# Expect authorize_status=FAILED, authorize_success=f, authorize_response.last_error
# "authorize_items total_payable 2999.00 does not match the amount collected 3000.00".
# data.authorize.success=false. The status-check does NOT restart it for good:
# each poll retries, and each retry fails the same way (nothing was sent to IMS).
echo

# ══════════════════════════════════════════════════════════════════════════════
# 4. LEGACY / FALLBACK - first premium with NO authorize_items (old frontend).
#    The backend builds the minimal INITIAL item from app_params. proposal_number
#    and product_category are required - drop either and it must fail fast.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 4a. FALLBACK item from app_params ================================"
T4="$(new_txn_id)"
R=$(create_indent "$T4" "5000" "PLI First Premium - PROP777" '{
    "proposal_number": "PROP777", "office_id": 17102077, "issue_ho_id": 17102077,
    "created_by": 100000001, "product_category": "EA", "policy_type": "PLI",
    "product_code": 1001 }')
# The fallback item takes issue_ho_id from app_params.issue_ho_id only.
I4=$(echo "$R" | jq -r '.data.indent_id')
callback_success "$T4" "$I4" "5000"; sleep 3; status_check "$T4" "$I4"
echo "=== 4b. FALLBACK without product_category (must fail, not retried) ===="
T5="$(new_txn_id)"
R=$(create_indent "$T5" "5000" "PLI First Premium - PROP778" '{ "proposal_number": "PROP778" }')
I5=$(echo "$R" | jq -r '.data.indent_id')
callback_success "$T5" "$I5" "5000"; sleep 3; status_check "$T5" "$I5"
db_state "$T5"     # authorize_response.last_error: app_params must carry proposal_number and product_category
echo

# ══════════════════════════════════════════════════════════════════════════════
# 5. IDEMPOTENCY - redeliver the SAME callback and poll repeatedly. Exactly one
#    authorize must happen: attempts stays 1, receipt numbers do not change.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 5. REDELIVERED CALLBACK + REPEATED POLLS ========================="
callback_success "$T1" "$I1" "5000"
status_check "$T1" "$I1" >/dev/null; status_check "$T1" "$I1" | jq '.data.authorize'
$PSQL -c "SELECT authorize_response->>'attempts' AS attempts FROM customer_core.payment_transaction WHERE transaction_id='$T1';"
# Expect attempts = 1.
echo

# ══════════════════════════════════════════════════════════════════════════════
# 6. REAL IMS, DIRECT - run this BEFORE turning mock off, to see the actual
#    response shape ParseAuthorizeResponse must read (array? {data:{items}}?
#    status_code per item?). Add whatever auth header your environment needs.
#    THIS BOOKS A REAL COLLECTION on that environment - use a test proposal.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 6. IMS DIRECT (uncomment to run) ================================="
# curl -sS -i -X POST "$IMS/v1/collections/authorize" \
#   -H "Content-Type: application/json" \
#   -H "Authorization: Bearer $IMS_TOKEN" \
#   -d '[{ "channel_code":"CP","collection_type":"INITIAL","policy_type":"PLI",
#          "product_category":"EA","product_code":1001,"base_amount":5000,
#          "advance_amount":0,"first_year_preimium":5000,"excess_premium":0,
#          "renewal_amount":0,"rebate_amount":0,"cgst_amount":0,"sgst_amount":0,
#          "late_fee":0,"arrears_amount":0,"total_payable":5000,
#          "office_id":"17102077","circle_office_id":"17102077","issue_ho_id":17102077,
#          "created_by":"100000001",
#          "payment_method":"ONLINE","net_banking_ref":"TEST-INDENT-1","net_banking_bank":"SBI",
#          "remarks":"curl test","proposal_number":"PROP123456","agent_code":null,
#          "sp_group_id":null,"from_month":"2026-09-01","to_month":"2026-09-30" }]'
#
# 6b. CASH renewal + loan, the way the portal's pay-premium posts them straight to
#     IMS (no indent). issue_ho_id from the Calculate response / repayment summary.
# curl -sS -i -X POST "$IMS/v1/collections/authorize" \
#   -H "Content-Type: application/json" -H "Authorization: Bearer $IMS_TOKEN" \
#   -d '[{ "channel_code":"CP","collection_type":"RENEWAL","expected_status":"ACTIVE",
#          "base_amount":1000,"advance_amount":0,"first_year_preimium":0,"excess_premium":0,
#          "renewal_amount":1000,"rebate_amount":0,"cgst_amount":0,"sgst_amount":0,
#          "late_fee":0,"arrears_amount":0,"total_payable":1000,
#          "office_id":"21360043","issue_ho_id":21360043,"created_by":"100000001",
#          "payment_method":"CASH","policy_number":"PLI/GJ/1001","remarks":"Payment authorized",
#          "agent_code":"501","sp_group_id":"12001","from_month":"2026-10-01","to_month":"2026-10-31",
#          "shift_no":"01","counter_no":"05" },
#        { "channel_code":"CP","collection_type":"LOAN_PARTIAL","payment_method":"CASH",
#          "loan_principal":0,"loan_interest":500,"total_payable":500,
#          "office_id":"32350001","issue_ho_id":32350001,"created_by":"100000001",
#          "expected_status":"ACTIVE","policy_number":"0000005185723" }]'

# ══════════════════════════════════════════════════════════════════════════════
# 7. STUCK ROWS - SUCCESS payments that still need authorizing (the partial index
#    from migration 042). Anything old here needs a poll, or a manual retry.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 7. SUCCESS but not authorized ===================================="
$PSQL -c "SELECT transaction_id, indent_id, authorize_status, authorize_claimed_at,
                 authorize_response->>'last_error' AS last_error, created_at
            FROM customer_core.payment_transaction
           WHERE final_status='SUCCESS' AND authorize_success=FALSE
           ORDER BY created_at DESC LIMIT 20;"

# ══════════════════════════════════════════════════════════════════════════════
# 8. RECOVER a payment refused for issue_ho_id (e.g. PLI-2026-00000090, 2026-10-27).
#    The backend never derives issue_ho_id, so write the CPC office id onto the
#    row's app_params, then poll: the status check re-claims the row and sends
#    only the items not yet recorded. NEVER ask the customer to pay again.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 8. RECOVER issue_ho_id refusals (edit, then uncomment) ==========="
: <<'RECOVER'
PROPOSAL="PLI-2026-00000090"
CPC_OFFICE_ID=00000000            # the proposal's CPC office id (proposal_indexing.issue_ho_id)
$PSQL -c "SELECT transaction_id, indent_id, authorize_status, app_params->>'issue_ho_id' AS issue_ho_id
            FROM customer_core.payment_transaction
           WHERE app_params->>'proposal_number' = '$PROPOSAL' AND final_status = 'SUCCESS';"
$PSQL -c "UPDATE customer_core.payment_transaction
             SET app_params = jsonb_set(app_params, '{issue_ho_id}', to_jsonb($CPC_OFFICE_ID::bigint))
           WHERE app_params->>'proposal_number' = '$PROPOSAL'
             AND final_status = 'SUCCESS' AND authorize_success = FALSE
          RETURNING transaction_id, indent_id;"
# then, with the ids returned above:
status_check "<transaction_id>" "<indent_id>"
# Expect data.authorize.success = true and a receipt_number.
RECOVER
