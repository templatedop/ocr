#!/usr/bin/env bash
# SIT / IMS-STG: drive a payment to SUCCESS without the PMTGW / SBI ePay checkout page, then
# let the backend run the authorize step (real call when beimscollections.mock=false).
# Manual alternative to pmtgw.bypass.enabled. See docs/PMTGW_Backend_Implementation.md 10a-bypass.
#
# Usage:  BASE=https://<sit-host>/<prefix>/v1 ./sit_payment_bypass_curls.sh [AMOUNT] [PROPOSAL]
# Requires: curl, jq.   Optional: PSQL="psql -h ... -d customer" to print the DB row.
set -euo pipefail

BASE="${BASE:?set BASE to the SIT backend, e.g. https://sit.cept.gov.in/<prefix>/v1}"
SHARED_SECRET="${SHARED_SECRET:-jADAPfapLFhqMA0Zje5-y_MhP9or70xd1hTdnwU4ERY}"   # pmtgw.callback.sharedsecret
AMOUNT="${1:-5000}"
PROPOSAL="${2:-PROP123456}"

new_txn_id() {   # 13 chars: P + base36(epoch ms) + 4 random - same as the frontend
  local n ms s="" d i digits=0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ
  ms=$(date +%s%3N); n=$ms
  while [ "$n" -gt 0 ]; do d=$(( n % 36 )); s="${digits:$d:1}$s"; n=$(( n / 36 )); done
  for i in 1 2 3 4; do s="${s}${digits:$(( RANDOM % 36 )):1}"; done
  printf 'P%s' "$s"
}

TXN="$(new_txn_id)"
echo "=== 1. indent (txn=$TXN) ==="
R=$(curl -sS -X POST "$BASE/payment/sbiepay-indent" -H "Content-Type: application/json" -d @- <<JSON
{
  "application_id": 26, "transaction_id": "$TXN", "transaction_note": "SIT bypass - $PROPOSAL",
  "facility_id": "17102077", "user_id": "100000001", "pincode": "560001",
  "app_params": {
    "proposal_number": "$PROPOSAL", "collection_type": "INITIAL",
    "office_id": 17102077, "created_by": 100000001,
    "product_category": "EA", "policy_type": "PLI", "mobile_number": "9876543210",
    "authorize_items": [{
      "channel_code": "CP", "collection_type": "INITIAL", "policy_type": "PLI",
      "product_category": "EA", "product_code": 1001,
      "base_amount": $AMOUNT, "advance_amount": 0, "first_year_preimium": $AMOUNT,
      "excess_premium": 0, "renewal_amount": 0, "rebate_amount": 0,
      "cgst_amount": 0, "sgst_amount": 0, "late_fee": 0, "arrears_amount": 0,
      "total_payable": $AMOUNT,
      "office_id": "17102077", "circle_office_id": "17102077", "created_by": "100000001",
      "payment_method": "ONLINE", "net_banking_ref": null, "net_banking_bank": "SBI",
      "remarks": "SIT bypass", "proposal_number": "$PROPOSAL",
      "agent_code": null, "sp_group_id": null,
      "from_month": "2026-10-01", "to_month": "2026-10-31"
    }]
  },
  "product_id": "101", "account_head": {}, "amount": "$AMOUNT", "gstbreakup": "NA",
  "authtype": "CUSTOM", "platform": "EXTERNAL", "network_address": "192.168.1.10",
  "gateway": "SBIEPAY", "payment_channel": "UPI", "payment_mode": "UPI"
}
JSON
)
echo "$R" | jq .
INDENT=$(echo "$R" | jq -r '.data.indent_id')
[ -n "$INDENT" ] && [ "$INDENT" != null ] || { echo "indent failed"; exit 1; }

echo "=== 2. fake PMTGW SUCCESS callback (secret goes in the HEADER) ==="
curl -sS -X POST "$BASE/payment/callback" -H "Content-Type: application/json" \
  -H "X-Shared-Secret: $SHARED_SECRET" -d @- <<JSON | jq .
{
  "application_id": 26, "transaction_id": "$TXN", "indent_id": "$INDENT",
  "final_status": "SUCCESS", "sub_status": "AUTHORIZED",
  "status_description": "Transaction completed successfully",
  "transaction_processed_amount": "$AMOUNT",
  "rrn": "123456789012", "bank_transaction_id": "BT1234567890", "currency": "INR"
}
JSON

echo "=== 3. status check (authorize runs async - waits 4s) ==="
sleep 4
curl -sS -X POST "$BASE/payment/sbiepay-status-check" -H "Content-Type: application/json" \
  -d "{\"transaction_id\": \"$TXN\", \"indent_id\": \"$INDENT\"}" | jq .
# Expect data.authorize.success=true, items[0].receipt_number = "MOCK-$TXN-0"

if [ -n "${PSQL:-}" ]; then
  $PSQL -x -c "SELECT authorize_status, authorize_success, authorized_at FROM customer_core.payment_transaction WHERE transaction_id='$TXN';"
fi
