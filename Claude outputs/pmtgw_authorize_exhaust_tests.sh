#!/usr/bin/env bash
# Tests for: authorize attempt limit -> automatic refund, duplicate-key hold,
# refund stream filter. UAT/dev ONLY. Requires curl, jq, psql.
#
# Usage:  ./pmtgw_authorize_exhaust_tests.sh <section>
#   ims-dup      Discover how IMS answers a repeated Idempotency-Key (do this FIRST)
#   full         attempts used up, nothing booked      -> FULL refund armed, IMS not called
#   partial      attempts used up, 1 of 2 items booked -> PARTIAL refund armed
#   below        attempts below the limit              -> NOT refunded
#   dup-hold     needs_reconciliation row              -> not claimed, not refunded
#   noindent     row without indent_id                 -> NOT in the refund stream
#   show         print the row state for $TXN
#
# Rows come from authorize_curls.sh (indent -> SUCCESS callback with
# beimscollections.mock=true, so the row ends authorize DONE). This script then
# rewinds that row to the state under test. Use a FRESH payment per section.
#
#   TXN / IND      a first-premium payment from authorize_curls.sh      (full, below, dup-hold)
#   TXN2 / IND2    a renewal payment with TWO authorize_items            (partial)
set -euo pipefail

BASE="${BASE:-http://localhost:8080/v1}"
TOKEN="${TOKEN:-}"
PSQL="${PSQL:-psql -h localhost -U postgres -d customer -X -A -t}"
IMS="${IMS:-https://dev.cept.gov.in/beimscollections}"   # beimscollections.baseurl
WAIT="${WAIT:-12}"                                        # seconds for the async authorize workflow
TXN="${TXN:-}"; IND="${IND:-}"; TXN2="${TXN2:-}"; IND2="${IND2:-}"

auth=(); [ -n "$TOKEN" ] && auth=(-H "Authorization: Bearer $TOKEN")
sql() { $PSQL -c "$1"; }
status_check() {   # $1 txn $2 indent
  curl -sS -X POST "$BASE/payment/sbiepay-status-check" -H "Content-Type: application/json" "${auth[@]}" \
    -d "{\"transaction_id\":\"$1\",\"indent_id\":\"$2\"}" | jq -c '{final:(.data.final_status? // .final_status?), auth:(.data.authorize? // null)}'
}
row() {   # $1 txn
  sql "SELECT 'status='||authorize_status||' success='||authorize_success||' attempts='||COALESCE(authorize_response->>'attempts','-')||
       ' recon='||COALESCE(authorize_response->>'needs_reconciliation','-')||' | rendered='||COALESCE(service_rendered_status::text,'-')||
       '/'||COALESCE(service_rendered_state,'-')||' refund='||COALESCE(is_refund_eligible::text,'-')||'/'||COALESCE(refund_type,'-')||'/'||
       COALESCE(refund_amount::text,'-')||' amount='||COALESCE(transaction_processed_amount,indent_amount)||' streamed='||COALESCE(streamed_to_pg_at::text,'-')
       FROM customer_core.payment_transaction WHERE transaction_id='$1';"
}
rewind() {   # $1 txn $2 authorize_response json $3 authorize_status
  sql "UPDATE customer_core.payment_transaction SET authorize_success=false, authorize_status='$3', authorize_response='$2'::jsonb,
         authorize_claimed_at=NULL, authorized_at=NULL, service_rendered_status=NULL, service_rendered_state=NULL, service_rendered_amount=NULL,
         service_rendered_at=NULL, is_refund_eligible=NULL, refund_type=NULL, refund_amount=NULL, refund_remarks=NULL,
         eligible_refund_amount=NULL, remaining_refundable_amount=NULL, streamed_to_pg_at=NULL
       WHERE transaction_id='$1' AND final_status='SUCCESS';"
}
need() { [ -n "$2" ] || { echo "set $1"; exit 2; }; }
expect() { if [ "$2" = "$3" ]; then echo "PASS  $1"; else echo "FAIL  $1  (got '$2', want '$3')"; fi; }
val() { $PSQL -c "SELECT $1 FROM customer_core.payment_transaction WHERE transaction_id='$2';"; }

case "${1:-}" in
ims-dup)
  # Needs a valid authorize body for the dev IMS. Put ONE item in item.json
  # (books a real collection on dev). Same key twice, then same key with a changed body.
  [ -f item.json ] || { echo "create item.json = a JSON array with one valid authorize item"; exit 2; }
  K="dupprobe-$(date +%s)"
  echo "== 1st call, key $K";  curl -sS -i -X POST "$IMS/v1/collections/authorize" -H "Content-Type: application/json" -H "Idempotency-Key: $K" --data @item.json
  echo; echo "== 2nd call, SAME key, SAME body (expect the duplicate answer; note status + body)"
  curl -sS -i -X POST "$IMS/v1/collections/authorize" -H "Content-Type: application/json" -H "Idempotency-Key: $K" --data @item.json
  echo; echo "== 3rd call, SAME key, DIFFERENT body"
  jq '.[0].remarks="changed"' item.json | curl -sS -i -X POST "$IMS/v1/collections/authorize" -H "Content-Type: application/json" -H "Idempotency-Key: $K" --data @-
  echo; echo "Set beimscollections.authorize.duplicate.status to the status of call 2."
  ;;
full)
  need TXN "$TXN"; need IND "$IND"
  rewind "$TXN" '{"success":false,"attempts":6,"items":[{"index":0,"success":false,"error":"seed"}],"last_error":"seed: payload mismatch"}' FAILED
  echo "before:"; row "$TXN"; status_check "$TXN" "$IND"; sleep "$WAIT"; echo "after:"; row "$TXN"
  expect "refund armed FULL" "$(val "is_refund_eligible::text||'/'||refund_type||'/'||service_rendered_state" "$TXN")" "true/FULL/NOT_RENDERED"
  expect "refund = collected" "$(val "(refund_amount = COALESCE(transaction_processed_amount, indent_amount))::text" "$TXN")" "true"
  expect "still not authorized" "$(val "authorize_success::text" "$TXN")" "false"
  echo "Then check IMS: NO new collection for this payment's net_banking_ref."
  ;;
partial)
  need TXN2 "$TXN2"; need IND2 "$IND2"
  rewind "$TXN2" '{"success":false,"attempts":6,"items":[{"index":0,"success":true,"data":{"receipt_number":"R1"}},{"index":1,"success":false,"error":"seed"}],"last_error":"seed"}' FAILED
  echo "before:"; row "$TXN2"; status_check "$TXN2" "$IND2"; sleep "$WAIT"; echo "after:"; row "$TXN2"
  expect "refund armed PARTIAL" "$(val "is_refund_eligible::text||'/'||refund_type||'/'||service_rendered_state" "$TXN2")" "true/PARTIAL/PARTIAL"
  echo "Check by hand: refund_amount = collected - total_payable of item 0 (from app_params.authorize_items[0])."
  sql "SELECT refund_amount, app_params->'authorize_items'->0->>'total_payable' AS item0 FROM customer_core.payment_transaction WHERE transaction_id='$TXN2';"
  ;;
below)
  need TXN "$TXN"; need IND "$IND"
  # attempts=2 and beimscollections.mock=true: the retry should simply book it.
  rewind "$TXN" '{"success":false,"attempts":2,"items":[{"index":0,"success":false,"error":"seed"}],"last_error":"seed"}' FAILED
  status_check "$TXN" "$IND"; sleep "$WAIT"; row "$TXN"
  expect "booked, no refund" "$(val "authorize_success::text||'/'||COALESCE(is_refund_eligible::text,'null')" "$TXN")" "true/null"
  ;;
dup-hold)
  need TXN "$TXN"; need IND "$IND"
  rewind "$TXN" '{"success":false,"attempts":3,"needs_reconciliation":true,"items":[{"index":0,"success":false}],"last_error":"duplicate key"}' FAILED
  status_check "$TXN" "$IND"; sleep "$WAIT"; row "$TXN"
  expect "not claimed, not booked" "$(val "authorize_status||'/'||authorize_success::text" "$TXN")" "FAILED/false"
  expect "not refunded" "$(val "COALESCE(is_refund_eligible::text,'null')" "$TXN")" "null"
  ;;
noindent)
  # Needs a create-failed row (indent_id NULL). Find one, or skip.
  sql "SELECT transaction_id FROM customer_core.payment_transaction WHERE indent_id IS NULL AND service_rendered_status IS NOT NULL AND streamed_to_pg_at IS NULL LIMIT 3;"
  echo "If any row is listed, POST $BASE/payment/refund-stream and confirm that transaction_id is NOT in the list."
  curl -sS -X POST "$BASE/payment/refund-stream" -H "Content-Type: application/json" "${auth[@]}" -d '{"limit":200}' | jq -r '..|.transaction_id? // empty' | sort -u | head -50
  ;;
show) need TXN "$TXN"; row "$TXN" ;;
*) sed -n 2,18p "$0"; exit 1 ;;
esac
