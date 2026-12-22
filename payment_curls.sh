#!/usr/bin/env bash
# Manual curls for the PMTGW Payment Gateway journey.
# Covers migrations 032 + 033 + 041 and handler/payment.go.
#
# Three HTTP endpoints:
#   POST /v1/payment/sbiepay-indent        - create indent (runs PaymentIndentWorkflow)
#   POST /v1/payment/sbiepay-status-check  - DB-backed status read (matches frontend's polling contract)
#   POST /v1/payment/callback              - inbound PMTGW webhook (shared-secret protected)
#
# Section 5/7 endpoints (new):
#   POST /v1/payment/service-rendered      - record fulfilment; ARMS auto-refund
#   POST /v1/payment/refund-assessment     - this team's refund proposal
#   POST /v1/payment/refund-stream         - read the Section 7 records due to PG
#   POST /v1/payment/refund-stream-ack     - mark one row as published
#
# The only step with no endpoint is the PG's refund write-back
# (is_refund_processed / refund_processed_at) — Section 7 marks those "will be
# updated by PG team" and their contract has not been shared, so section 7c
# simulates it with psql rather than inventing a webhook shape.
#
# Requires: curl, jq. Section 7c additionally needs psql.
# Run a section at a time, or `bash payment_curls.sh` for the happy path.
set -euo pipefail

# ── config ────────────────────────────────────────────────────────────────────
# Direct to customer-service. Through the gateway the prefix is
# /becrmpliportal/v1 (this is what the customer portal calls — see
# purchase-policy-payment-service.js getCrmPortalClient), NOT /becrm/crm/v1.
BASE="${BASE:-http://localhost:8080/v1}"
SHARED_SECRET="${SHARED_SECRET:-<secret PMTGW uses to sign/identify callbacks>}"  # configs/*.yaml pmtgw.callback.sharedsecret

# psql connection for sections 6-8. Override to match your environment.
PSQL="${PSQL:-psql -h localhost -U postgres -d customer}"

# transaction_id — mirrors the frontend's generateTransactionId() after the
# 2026-09-13 change: "P" + base36(epoch millis) + 4 random base36 = 13 chars.
# Cap is 30 (max=30 in the DTO, VARCHAR(30) on payment_transaction).
b36() {
  local n=$1 s="" d
  local digits=0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ
  while [ "$n" -gt 0 ]; do d=$(( n % 36 )); s="${digits:$d:1}$s"; n=$(( n / 36 )); done
  printf '%s' "$s"
}
new_txn_id() {
  local ms rand digits=0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ i
  ms=$(date +%s%3N 2>/dev/null) || ms=$(( $(date +%s) * 1000 ))
  case "$ms" in *N*) ms=$(( $(date +%s) * 1000 ));; esac
  rand=""
  for i in 1 2 3 4; do rand="${rand}${digits:$(( RANDOM % 36 )):1}"; done
  printf 'P%s%s' "$(b36 "$ms")" "$rand"
}

TXN_ID="$(new_txn_id)"
echo "transaction_id = $TXN_ID"
echo

# ══════════════════════════════════════════════════════════════════════════════
# 1. CREATE INDENT  (SBIEPAY — the Purchase-Policy first-premium flow)
#
# NEW in this revision: mobile_number / email_id inside app_params.
# They are NOT PMTGW request fields — the bank rejects non-numeric app param
# values, so CreateIndentActivity strips app_params entirely before the
# outbound call. It reads these two out of the map first and persists them on
# payment_transaction (migration 041), so the Section 7 refund stream later
# carries the contact details that were current for THIS payment.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 1. CREATE INDENT (SBIEPAY / UPI) ================================="
INDENT=$(curl -sS -X POST "$BASE/payment/sbiepay-indent" \
  -H "Content-Type: application/json" \
  -d @- <<JSON
{
  "application_id": 26,
  "transaction_id": "$TXN_ID",
  "transaction_note": "PLI First Premium - PROP123456",
  "facility_id": "17102077",
  "user_id": "100000001",
  "pincode": "560001",
  "app_params": {
    "proposal_number": "PROP123456",
    "office_id": 17102077,
    "created_by": 100000001,
    "product_category": "ENDOWMENT",
    "policy_type": "PLI",
    "mobile_number": "9876543210",
    "email_id": "customer@example.com"
  },
  "product_id": "101",
  "account_head": {},
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "UPI",
  "payment_mode": "UPI"
}
JSON
)
echo "$INDENT" | jq .
INDENT_ID=$(echo "$INDENT" | jq -r '.data.indent_id')
echo "transaction_id=$TXN_ID indent_id=$INDENT_ID"
echo
# Expect: data.status = "CREATED", data.qr_string ABSENT (redirect gateway).
# Verify the contact capture landed:
#   $PSQL -c "SELECT mobile_number, email_id FROM customer_core.payment_transaction WHERE transaction_id='$TXN_ID';"

# ══════════════════════════════════════════════════════════════════════════════
# 2. STATUS CHECK (DB-backed; safe to poll — does NOT hit PMTGW live unless the
#    row is stale past pmtgw.staleafter with no final_status)
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 2. STATUS CHECK (before callback: indent_status=CREATED, no final_status) ==="
curl -sS -X POST "$BASE/payment/sbiepay-status-check" \
  -H "Content-Type: application/json" \
  -d "{\"transaction_id\": \"$TXN_ID\", \"indent_id\": \"$INDENT_ID\"}" | jq .
echo

# ══════════════════════════════════════════════════════════════════════════════
# 3. CALLBACK  (simulates PMTGW's inbound webhook — normally called BY PMTGW)
#
# NEW in this revision, all optional and all previously discarded:
#   indent_status_details, interim_status, currency, reference_number
#     - the columns have existed since migration 032 and are read back on every
#       status check, but nothing ever wrote them, so they read NULL forever.
#   transaction_processed_at, indent_updated_at
#     - the BANK's clocks. Previously both columns were stamped with NOW() on
#       our side. Reconciling against the PG's own records is worthless if both
#       sides record our receive-time instead of the bank's event time.
#       Accepted as RFC3339 or "YYYY-MM-DD HH:MM:SS"; anything unparseable
#       silently falls back to NOW(), the old behaviour.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 3. CALLBACK (final_status=SUCCESS, with the enriched fields) ======"
curl -sS -X POST "$BASE/payment/callback" \
  -H "Content-Type: application/json" \
  -d @- <<JSON | jq .
{
  "application_id": 26,
  "transaction_id": "$TXN_ID",
  "indent_id": "$INDENT_ID",
  "final_status": "SUCCESS",
  "sub_status": "AUTHORIZED",
  "status_description": "Transaction completed successfully",
  "transaction_processed_amount": "5000",
  "rrn": "123456789012",
  "arn": "12345678901234567890123",
  "bank_transaction_id": "BT1234567890",
  "cin": "CIN1234567890",
  "indent_status_details": "Success",
  "interim_status": "NA",
  "currency": "INR",
  "reference_number": "REF-2026-0001",
  "transaction_processed_at": "2026-09-14T10:32:15Z",
  "indent_updated_at": "2026-09-14T10:32:16Z",
  "shared_secret": "$SHARED_SECRET"
}
JSON
echo
# Expect: {"callback_ack_status":"ACK","callback_ack_time":"..."} returned fast.
# Confirm the previously-NULL columns are now populated AND that the bank's
# timestamps were stored verbatim rather than overwritten with NOW():
#   $PSQL -c "SELECT indent_status_details, interim_status, currency, reference_number,
#                    transaction_processed_at, indent_updated_at, callback_received_at
#               FROM customer_core.payment_transaction WHERE transaction_id='$TXN_ID';"
# transaction_processed_at must read 10:32:15Z, NOT the time you ran this.

# ══════════════════════════════════════════════════════════════════════════════
# 4. STATUS CHECK AGAIN (after callback: final_status=SUCCESS; the backend's
#    PaymentAuthorizeWorkflow should have called beimscollections authorize)
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 4. STATUS CHECK (after callback) =================================="
curl -sS -X POST "$BASE/payment/sbiepay-status-check" \
  -H "Content-Type: application/json" \
  -d "{\"transaction_id\": \"$TXN_ID\", \"indent_id\": \"$INDENT_ID\"}" | jq .
echo
#   $PSQL -c "SELECT authorize_status, authorized_at FROM customer_core.payment_transaction WHERE transaction_id='$TXN_ID';"

# ══════════════════════════════════════════════════════════════════════════════
# 5. CREATE INDENT — SBIDQR (Dynamic QR, Section 6). NEW: this used to be
#    rejected before it left the building.
#
#    payment_mode "DQR" was not in the oneof on handler.PaymentIndentRequest,
#    its generated validator, or dto.IndentCreateRequest, and not in the
#    payment_mode CHECK constraint — so a DQR indent failed validation with
#    400 "field PaymentMode must be one of BQR UPI UPIN CC DC NB NEFT ALL".
#    All four now accept DQR (migration 041 + the DTO/validator change).
#
#    DQR has NO checkout redirect. The response carries data.qr_string
#    (base64); the client decodes it to a upi:// intent and renders a QR.
#    indent_status comes back from PMTGW as "Signed QR Generated" and is
#    normalised to SIGNED_QR_GENERATED (client.NormaliseIndentStatus).
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 5. CREATE INDENT (SBIDQR / DQR) =================================="
DQR_TXN_ID="$(new_txn_id)"
DQR=$(curl -sS -X POST "$BASE/payment/sbiepay-indent" \
  -H "Content-Type: application/json" \
  -d @- <<JSON
{
  "application_id": 26,
  "transaction_id": "$DQR_TXN_ID",
  "transaction_note": "Counter collection - DQR",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": {
    "proposal_number": "PROP123456",
    "office_id": 17102077,
    "created_by": 100000001,
    "product_category": "ENDOWMENT",
    "policy_type": "PLI",
    "mobile_number": "9876543210"
  },
  "product_id": "101",
  "amount": "5000",
  "authtype": "CUSTOM",
  "platform": "INTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIDQR",
  "payment_channel": "UPI",
  "payment_mode": "DQR"
}
JSON
)
echo "$DQR" | jq .
DQR_INDENT_ID=$(echo "$DQR" | jq -r '.data.indent_id')
echo "dqr transaction_id=$DQR_TXN_ID indent_id=$DQR_INDENT_ID"

# Expect: data.status = "SIGNED_QR_GENERATED" and a non-empty data.qr_string.
# A DQR indent with no qr_string is now a hard failure in the client rather
# than a usable-looking response — there is no checkout page to fall back to,
# so the customer would have nothing to scan.
echo "--- decoded UPI intent ---"
echo "$DQR" | jq -r '.data.qr_string // empty' | base64 -d 2>/dev/null || echo "(no qr_string in response)"
echo
#   $PSQL -c "SELECT indent_status, left(qr_string, 40) || '...' AS qr FROM customer_core.payment_transaction WHERE transaction_id='$DQR_TXN_ID';"

# ══════════════════════════════════════════════════════════════════════════════
# 6. SERVICE RENDERED  (Section 5 + Section 7)
#
#    POST /v1/payment/service-rendered
#
#    THIS IS THE WRITE THAT ARMS AN AUTO-REFUND. PMTGW streams rows where
#    final_status = SUCCESS and service_rendered_status = FALSE, so getting
#    this wrong refunds a customer who was served, or fails to refund one who
#    was not.
#
#    service_rendered_state is 3-valued; the boolean is derived server-side so
#    the two can never disagree:
#        RENDERED     -> service_rendered_status = true
#        NOT_RENDERED -> false   (whole collection becomes refundable)
#        PARTIAL      -> false   (refundable = collected - delivered)
#
#    PARTIAL without service_rendered_amount is rejected 400 — there would be
#    nothing to compute a partial refund from, and treating the whole
#    collection as refundable is not what "partially delivered" means.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 6. SERVICE RENDERED =============================================="

# 6a. PARTIAL — 2500 of 5000 delivered, so 2500 is refundable.
curl -sS -X POST "$BASE/payment/service-rendered" \
  -H "Content-Type: application/json" \
  -d @- <<JSON | jq .
{
  "transaction_id": "$TXN_ID",
  "indent_id": "$INDENT_ID",
  "service_rendered_state": "PARTIAL",
  "service_rendered_amount": 2500,
  "reference_number": "REF-2026-0001",
  "remarks": "Policy issued for a shorter term than quoted"
}
JSON
echo
# Expect data.service_rendered_status = false (PARTIAL is refund-eligible).
#   $PSQL -c "SELECT service_rendered_state, service_rendered_amount,
#                    eligible_refund_amount, remaining_refundable_amount
#               FROM customer_core.payment_transaction WHERE transaction_id='$TXN_ID';"
#   Expect eligible = 2500.00 (5000 processed - 2500 delivered).

# ── 6b/6c/6d variants ────────────────────────────────────────────────────────
: <<'SERVICE_RENDERED_VARIANTS'
# Fully delivered — nothing to refund.
curl -sS -X POST "$BASE/payment/service-rendered" -H "Content-Type: application/json" \
  -d "{\"transaction_id\":\"$TXN_ID\",\"indent_id\":\"$INDENT_ID\",\"service_rendered_state\":\"RENDERED\"}" | jq .

# Not delivered at all — whole collection refundable, no amount needed.
curl -sS -X POST "$BASE/payment/service-rendered" -H "Content-Type: application/json" \
  -d "{\"transaction_id\":\"$TXN_ID\",\"indent_id\":\"$INDENT_ID\",\"service_rendered_state\":\"NOT_RENDERED\"}" | jq .

# PARTIAL with no amount — expect 400.
curl -sS -X POST "$BASE/payment/service-rendered" -H "Content-Type: application/json" \
  -d "{\"transaction_id\":\"$TXN_ID\",\"indent_id\":\"$INDENT_ID\",\"service_rendered_state\":\"PARTIAL\"}" | jq .

# Invalid state — expect 400 from the validator, before the DB CHECK is reached.
curl -sS -X POST "$BASE/payment/service-rendered" -H "Content-Type: application/json" \
  -d "{\"transaction_id\":\"$TXN_ID\",\"indent_id\":\"$INDENT_ID\",\"service_rendered_state\":\"DONE\"}" | jq .
SERVICE_RENDERED_VARIANTS

# ══════════════════════════════════════════════════════════════════════════════
# 7. REFUND ASSESSMENT  (Section 7)
#
#    POST /v1/payment/refund-assessment
#
#    Section 7 allows ONE proposal plus exactly ONE subsequent attempt.
#    Guards enforced server-side (a refusal is 409, not 500 — the request was
#    well-formed, the transaction's state just does not allow it):
#      - first proposal      : final_status must be SUCCESS, not already refunded
#      - subsequent (true)   : the FIRST refund must already be processed by PG,
#                              and its type can only be PARTIAL
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 7. REFUND ASSESSMENT ============================================="

# 7a. Propose the refund.
curl -sS -X POST "$BASE/payment/refund-assessment" \
  -H "Content-Type: application/json" \
  -d @- <<JSON | jq .
{
  "transaction_id": "$TXN_ID",
  "indent_id": "$INDENT_ID",
  "is_refund_eligible": true,
  "refund_type": "PARTIAL",
  "refund_amount": 2500,
  "refund_remarks": "Partial service rendered; balance refundable"
}
JSON
echo

# 7b. The subsequent attempt must be BLOCKED until the first one settles.
#     Expect 409.
echo "--- 7b. subsequent before the first settles (expect 409) ---"
curl -sS -X POST "$BASE/payment/refund-assessment" \
  -H "Content-Type: application/json" \
  -d "{\"transaction_id\":\"$TXN_ID\",\"indent_id\":\"$INDENT_ID\",\"subsequent\":true,\"is_refund_eligible\":true,\"refund_amount\":500}" | jq .
echo

# 7c. PG write-back — first refund settled. No endpoint for this yet: the PG
#     team owns is_refund_processed / refund_processed_at (Section 7 marks them
#     "will be updated by PG team") and their write-back contract has not been
#     shared, so inventing a webhook shape here would be a guess. Simulate via
#     psql to unblock 7d:
: <<'SETTLE'
$PSQL -c "
UPDATE customer_core.payment_transaction
   SET is_refund_processed         = true,
       refund_processed_at         = NOW(),
       previously_refunded_amount  = previously_refunded_amount + 2500::numeric,
       remaining_refundable_amount = GREATEST(COALESCE(eligible_refund_amount,0) - previously_refunded_amount - 2500::numeric, 0)
 WHERE transaction_id = '$TXN_ID' AND indent_id = '$INDENT_ID'
RETURNING previously_refunded_amount, remaining_refundable_amount;"
SETTLE

# 7d. Now the ONE additional attempt is allowed. Run after 7c.
: <<'SUBSEQUENT'
curl -sS -X POST "$BASE/payment/refund-assessment" -H "Content-Type: application/json" -d @- <<JSON | jq .
{
  "transaction_id": "$TXN_ID",
  "indent_id": "$INDENT_ID",
  "subsequent": true,
  "is_refund_eligible": true,
  "refund_amount": 500,
  "refund_remarks": "Residual adjustment"
}
JSON
# refund_type FULL on a subsequent request is rejected 400 — Section 7 lists
# PARTIAL as the only type for the additional attempt.
SUBSEQUENT

# ══════════════════════════════════════════════════════════════════════════════
# 8. REFUND STREAM  (Section 5/7)
#
#    POST /v1/payment/refund-stream      - READ-ONLY list of records due to PG
#    POST /v1/payment/refund-stream-ack  - stamp streamed_to_pg_at, one row
#
#    Records come back in the PG's OWN field names (appid, service_tran_id,
#    trans_amount, channel_type, pay_mode, trans_status, trans_date …), not
#    ours — this is the Section 7 payload, ready for the Kafka producer that
#    does not exist yet (PMTGW_Backend_Implementation.md §10).
#
#    The read deliberately does NOT mark rows streamed. Doing that as a side
#    effect of reading would drop the batch if the publish then failed — a
#    refund that silently never happens. Acknowledge only after your producer
#    confirms the write.
#
#    Not filtered on service_rendered_status = false: PG decides what to auto
#    refund, so RENDERED rows are streamed too and close the loop.
# ══════════════════════════════════════════════════════════════════════════════
echo "=== 8. REFUND STREAM ================================================="
curl -sS -X POST "$BASE/payment/refund-stream" \
  -H "Content-Type: application/json" \
  -d '{"limit": 100}' | jq .
echo
# limit: omitted/0 -> 100, capped at 1000.

echo "--- 8b. acknowledge one row as published ---"
: <<'STREAM_ACK'
curl -sS -X POST "$BASE/payment/refund-stream-ack" \
  -H "Content-Type: application/json" \
  -d "{\"transaction_id\":\"$TXN_ID\",\"indent_id\":\"$INDENT_ID\"}" | jq .
# The same row must now be ABSENT from section 8's read.
curl -sS -X POST "$BASE/payment/refund-stream" -H "Content-Type: application/json" -d '{"limit":100}' \
  | jq --arg t "$TXN_ID" '.data.records | map(select(.service_tran_id == $t)) | length'
# Expect 0.
STREAM_ACK

# Index sanity — the stream read must not be a seq scan:
#   $PSQL -c "EXPLAIN SELECT id FROM customer_core.payment_transaction
#              WHERE final_status='SUCCESS' AND streamed_to_pg_at IS NULL
#                AND service_rendered_status IS NOT NULL
#              ORDER BY service_rendered_at ASC LIMIT 100;"
#   Expect: Index Scan using idx_payment_txn_unstreamed

# ══════════════════════════════════════════════════════════════════════════════
# 9. VARIANTS — run individually as needed
# ══════════════════════════════════════════════════════════════════════════════

# ── 9a. CALLBACK, failure variant (drives the failure_reason surfacing path;
#        the frontend shows it in place of the generic error) ────────────────
: <<'FAILED_CALLBACK'
curl -sS -X POST "$BASE/payment/callback" \
  -H "Content-Type: application/json" -d @- <<JSON | jq .
{
  "application_id": 26,
  "transaction_id": "$TXN_ID",
  "indent_id": "$INDENT_ID",
  "final_status": "FAILED",
  "sub_status": "DECLINED",
  "status_description": "Insufficient funds",
  "interim_status": "NA",
  "currency": "INR",
  "shared_secret": "$SHARED_SECRET"
}
JSON
FAILED_CALLBACK

# ── 9b. Sparse redelivered callback ─────────────────────────────────────────
# Only fields actually present are written, so a thin redelivery cannot blank
# out richer values an earlier callback already stored. Run 3 first, then this,
# then confirm reference_number / currency / the bank timestamps SURVIVED.
: <<'REDELIVERY'
curl -sS -X POST "$BASE/payment/callback" \
  -H "Content-Type: application/json" -d @- <<JSON | jq .
{
  "application_id": 26,
  "transaction_id": "$TXN_ID",
  "indent_id": "$INDENT_ID",
  "final_status": "SUCCESS",
  "shared_secret": "$SHARED_SECRET"
}
JSON
$PSQL -c "SELECT currency, reference_number, interim_status, transaction_processed_at
            FROM customer_core.payment_transaction WHERE transaction_id='$TXN_ID';"
# transaction_processed_at DOES move to NOW() here — the redelivery carried no
# timestamp, and nil means "fall back to NOW()". Only the string fields are
# preserve-on-absent.
REDELIVERY

# ── 9c. Validator check — payment_mode DQR is now accepted ──────────────────
# Before: 400 "field PaymentMode must be one of BQR UPI UPIN CC DC NB NEFT ALL".
# An unknown mode must still be rejected.
: <<'VALIDATOR'
curl -sS -o /dev/null -w '%{http_code}\n' -X POST "$BASE/payment/sbiepay-indent" \
  -H "Content-Type: application/json" \
  -d "{\"application_id\":26,\"transaction_id\":\"$(new_txn_id)\",\"transaction_note\":\"t\",
       \"facility_id\":\"17102077\",\"user_id\":\"100000001\",\"product_id\":\"101\",
       \"amount\":\"1\",\"platform\":\"EXTERNAL\",\"gateway\":\"SBIDQR\",
       \"payment_channel\":\"UPI\",\"payment_mode\":\"WALLET\"}"
# Expect 400 (WALLET is not in the oneof).
VALIDATOR

# ── 9d. Schema sanity — 041 applied? ────────────────────────────────────────
: <<'SCHEMA'
$PSQL -c "
SELECT count(*) FILTER (WHERE column_name IN
  ('mobile_number','email_id','reference_number','service_rendered_state','service_rendered_amount',
   'eligible_refund_amount','previously_refunded_amount','remaining_refundable_amount',
   'is_refund_eligible','refund_type','refund_amount','refund_remarks',
   'is_refund_processed','refund_processed_at',
   'is_subsequent_refund_eligible','subsequent_refund_type','subsequent_refund_amount',
   'subsequent_refund_remarks','is_subsequent_refund_processed','subsequent_refund_processed_at',
   'qr_string')) AS new_cols_present,
  count(*) AS total_cols
 FROM information_schema.columns
WHERE table_schema='customer_core' AND table_name='payment_transaction';"
# Expect new_cols_present = 21, total_cols = 69.
# total_cols MUST equal len(paymentTxnColumns) in payment_transaction_repo.go
# and the number of db-tagged fields on domain.PaymentTransaction — pgx's
# RowToStructByName fails at RUNTIME, not compile time, if they disagree.

$PSQL -c "SELECT conname, pg_get_constraintdef(oid)
            FROM pg_constraint
           WHERE conrelid = 'customer_core.payment_transaction'::regclass
             AND conname IN ('chk_payment_txn_payment_mode','chk_payment_txn_indent_status');"
# payment_mode must include DQR; indent_status must include SIGNED_QR_GENERATED.
SCHEMA
