#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# PMTGW (unified Payment Gateway) — DIRECT curls against the bank's APIs.
#
# These bypass customer-service and hit PMTGW itself, to verify our credentials
# (application_id 26 + X-API-Key) and payload shape independently of our stack.
# For curls against OUR OWN endpoints (/v1/payment/*), use payment_curls.sh.
#
# Endpoints (PG_Integration_Document_27072026):
#   §1 Indent Creation   POST {BASE}/indent/unified
#   §2 Checkout redirect GET  {CHECKOUT}/<encrypted-indent-id>   (browser, not curl)
#   §3 Status Check      POST {BASE}/check-transaction-status/unified
#   §4 Callback          PMTGW -> us (see payment_curls.sh section 3)
#
# Requires: curl, jq.
# ─────────────────────────────────────────────────────────────────────────────
set -euo pipefail

# ── config ───────────────────────────────────────────────────────────────────
BASE="https://test.cept.gov.in/besbi/v1/payments"       # prod: https://app.indiapost.gov.in/besbi/v1/payments
CHECKOUT="https://test.cept.gov.in/pmtgw/unified"       # prod: https://app.indiapost.gov.in/pmtgw/unified
API_KEY="Yxh5640OPLaSjhurvkdyhG"
APP_ID=26

# transaction_id: OUR unique id, max 30 chars. Mirrors generateTransactionId()
# in the frontend (proposal-derived + time/random suffix).
TXN_ID="PROP123456$(date +%s | tail -c 9)$(( RANDOM % 900 + 100 ))"
TXN_ID="${TXN_ID:0:30}"

hdr=(-H "Content-Type: application/json" -H "X-API-Key: ${API_KEY}")

echo "transaction_id = $TXN_ID"
echo

# ═════════════════════════════════════════════════════════════════════════════
# 1. INDENT CREATION — SBIEPAY (the Purchase-Policy first-premium flow)
#
#    platform EXTERNAL  = customer portal (INTERNAL is counter/CSI staff).
#    network_address    = MUST be present. PMTGW stores NULL when omitted and
#                         its own indent-detail lookup then 500s with
#                         "cannot scan NULL into *string" when the checkout
#                         page loads. Send a real client IP, never "".
#    app_params         = our context, echoed back on the callback;
#                         AuthorizeCollectionActivity reads it to call
#                         beimscollections. Keys lowercase_with_underscores.
# ═════════════════════════════════════════════════════════════════════════════
echo "=== 1. INDENT CREATION (SBIEPAY / UPI) ====================================="
RESP=$(curl -sS -X POST "${BASE}/indent/unified" "${hdr[@]}" -d @- <<JSON
{
  "application_id": ${APP_ID},
  "transaction_id": "${TXN_ID}",
  "transaction_note": "PLI First Premium - PROP123456",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": {
    "proposal_number": "PROP123456",
    "office_id": 17102077,
    "created_by": 100000001,
    "product_category": "ENDOWMENT",
    "policy_type": "PLI"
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
  "payment_mode": "UPI",
  "pincode": "560001"
}
JSON
)
echo "$RESP" | jq .
INDENT_ID=$(echo "$RESP" | jq -r '.data.indent_id // empty')
echo "indent_id = ${INDENT_ID:-<none>}"
echo

# ═════════════════════════════════════════════════════════════════════════════
# 2. CHECKOUT — browser step, not curl-able.
#
#    The indent_id must be ENCRYPTED with the secret key issued by the PG team,
#    then appended to the checkout URL:
#        ${CHECKOUT}/<encrypted-indent-id>
#
#    An indent is SINGLE-USE and expires 5 MINUTES after creation (§2).
#
#    CONFIRMED 2026-09-13: Cryptr + NEXTAUTH_SECRET_EPAY IS the correct scheme —
#    a URL built that way rendered PMTGW's real checkout page. The earlier note
#    here, that it was "very unlikely to be what PMTGW decrypts", was wrong and
#    is withdrawn. pg_checkout_url.js in the frontend repo root reproduces the
#    format (AES-256-GCM, hex(salt[64] || iv[16] || authTag[16] || ciphertext))
#    without the npm package, to build a checkout URL from a curl-created indent.
#
#    It is a GET you NAVIGATE to, not a form POST. Posting to this URL with the
#    same value repeated in an `encData` body field returns 500 every time —
#    proven by opening the SAME unused indent twice: POST 500, then a plain GET
#    rendered the page. `encData` was never in the integration document.
# ═════════════════════════════════════════════════════════════════════════════
echo "=== 2. CHECKOUT (open in a browser) ========================================"
echo "${CHECKOUT}/<encrypted-indent-id>"
echo

# ═════════════════════════════════════════════════════════════════════════════
# 3. STATUS CHECK  — composite key (transaction_id, indent_id).
#
#    DO NOT POLL THIS (§4 Key Observations). Exceptional use only: callback
#    never arrived, network failure, manual reconciliation, dispute.
#    Success = status_code 200 AND data.status.final_status == "SUCCESS".
# ═════════════════════════════════════════════════════════════════════════════
echo "=== 3. STATUS CHECK ========================================================"
curl -sS -X POST "${BASE}/check-transaction-status/unified" "${hdr[@]}" \
  -d "{\"transaction_id\":\"${TXN_ID}\",\"indent_id\":\"${INDENT_ID}\"}" | jq .
echo

# ═════════════════════════════════════════════════════════════════════════════
# VARIANTS — run individually as needed
# ═════════════════════════════════════════════════════════════════════════════

# ── 4a. SBIDQR (Dynamic QR, §6) ──────────────────────────────────────────────
# No checkout redirect. The response carries data.qr_string (base64); decode it
# to a upi:// intent string and render it as a QR for the customer to scan.
# indent_status comes back as "Signed QR Generated" rather than "Created".
: <<'DQR'
curl -sS -X POST "${BASE}/indent/unified" \
  -H "Content-Type: application/json" -H "X-API-Key: ${API_KEY}" -d @- <<JSON | jq .
{
  "application_id": 26,
  "transaction_id": "${TXN_ID}",
  "transaction_note": "Counter collection",
  "facility_id": "17102077",
  "user_id": "100000001",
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
# decode the QR payload:
#   echo "$RESP" | jq -r '.data.qr_string' | base64 -d
DQR

# ── 4b. SBIPOS (counter card machine) ────────────────────────────────────────
# gateway_params is MANDATORY for SBIPOS only (pincode / counter_number /
# shift_number). Omit it entirely for SBIEPAY and SBIDQR.
: <<'POS'
curl -sS -X POST "${BASE}/indent/unified" \
  -H "Content-Type: application/json" -H "X-API-Key: ${API_KEY}" -d @- <<JSON | jq .
{
  "application_id": 26,
  "transaction_id": "${TXN_ID}",
  "transaction_note": "Counter collection",
  "facility_id": "17102077",
  "user_id": "100000001",
  "gateway_params": {
    "pincode": "560001",
    "counter_number": "4",
    "shift_number": "1"
  },
  "product_id": "101",
  "account_head": { "1234567890": "5000" },
  "amount": "5000",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "INTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIPOS",
  "payment_channel": "CARD",
  "payment_mode": "DC"
}
JSON
POS

# ── 4c. Multiple products / split across heads of account ────────────────────
# product_id accepts comma-separated codes; account_head keys are 10-char HOA
# codes and its values must sum to `amount`.
: <<'SPLIT'
curl -sS -X POST "${BASE}/indent/unified" \
  -H "Content-Type: application/json" -H "X-API-Key: ${API_KEY}" -d @- <<JSON | jq .
{
  "application_id": 26,
  "transaction_id": "${TXN_ID}",
  "transaction_note": "PLI premium + GST",
  "facility_id": "17102077",
  "user_id": "100000001",
  "product_id": "101,102",
  "account_head": { "1234567890": "5000", "2345678901": "900" },
  "amount": "5900",
  "gstbreakup": "NA",
  "authtype": "CUSTOM",
  "platform": "EXTERNAL",
  "network_address": "192.168.1.10",
  "gateway": "SBIEPAY",
  "payment_channel": "NB",
  "payment_mode": "NB",
  "pincode": "560001"
}
JSON
SPLIT
