#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────────────────
# Bisect the PMTGW "Binding error: Malformed request" (400) on Indent Creation.
#
# Variant A is the doc's §1 sample, known-good (returns 201). Each later
# variant adds exactly ONE thing our real payload has that the sample doesn't.
# Whichever variant flips to 400 is the offending field.
#
#   A  control - doc sample                    expect 201
#   B  A + top-level "pincode"                 not in the §1 request table
#   C  A + app_params with RAW NUMBER values   doc sample uses quoted strings
#   D  A + "account_head": {}                  empty object
#   E  our full original payload               expect 400 (reproduces the bug)
#
# Usage: bash pg_bisect_indent.sh
# ─────────────────────────────────────────────────────────────────────────────
set -uo pipefail

BASE="https://test.cept.gov.in/besbi/v1/payments"
API_KEY="Yxh5640OPLaSjhurvkdyhG"
STAMP=$(date +%s | tail -c 7)

run() {
  local name="$1" body="$2"
  local out code
  out=$(curl -sS -o /tmp/pg_body.$$ -w '%{http_code}' -X POST "${BASE}/indent/unified" \
         -H "Content-Type: application/json" -H "X-API-Key: ${API_KEY}" -d "$body" 2>&1) || true
  code="$out"
  printf '%-4s HTTP %-4s %s\n' "$name" "$code" \
    "$(jq -rc '.error.message // .message // .' /tmp/pg_body.$$ 2>/dev/null || cat /tmp/pg_body.$$)"
  rm -f /tmp/pg_body.$$
}

# ── A: control — the doc's §1 sample ─────────────────────────────────────────
run "A" "$(cat <<JSON
{
  "application_id": 26,
  "transaction_id": "BISECTA${STAMP}",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "beat_id": "5", "batch_id": "1234" },
  "product_id": "101",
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
)"

# ── B: + top-level "pincode" (our DTO invented this; not in the spec) ────────
run "B" "$(cat <<JSON
{
  "application_id": 26,
  "transaction_id": "BISECTB${STAMP}",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "beat_id": "5", "batch_id": "1234" },
  "product_id": "101",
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
)"

# ── C: + app_params with RAW NUMBER values (frontend sends Number(...)) ──────
run "C" "$(cat <<JSON
{
  "application_id": 26,
  "transaction_id": "BISECTC${STAMP}",
  "transaction_note": "Indent creation",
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
)"

# ── C2: same as C but all app_params values QUOTED (the proposed fix) ────────
run "C2" "$(cat <<JSON
{
  "application_id": 26,
  "transaction_id": "BISECTC2${STAMP}",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": {
    "proposal_number": "PROP123456",
    "office_id": "17102077",
    "created_by": "100000001",
    "product_category": "ENDOWMENT",
    "policy_type": "PLI"
  },
  "product_id": "101",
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
)"

# ── D: + empty "account_head": {} ───────────────────────────────────────────
run "D" "$(cat <<JSON
{
  "application_id": 26,
  "transaction_id": "BISECTD${STAMP}",
  "transaction_note": "Indent creation",
  "facility_id": "17102077",
  "user_id": "100000001",
  "app_params": { "beat_id": "5", "batch_id": "1234" },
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
)"

# ── E: our full original payload — expect the 400 to reproduce ──────────────
run "E" "$(cat <<JSON
{
  "application_id": 26,
  "transaction_id": "BISECTE${STAMP}",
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
)"

cat <<'NOTE'

Reading the result:
  B 400  -> top-level "pincode" is the culprit. Remove dto.IndentCreateRequest.Pincode
           from the outbound payload, and drop it from buildIndentPayload (frontend).
  C 400  -> raw-number app_params values. Quote them in buildIndentPayload
           (String(officeId), String(customerId)) and tighten AppParams to
           map[string]string on the backend. C2 should be 201.
  D 400  -> empty account_head{} must be omitted, not sent empty.
  all 201 except E -> the fields interact; narrow by combining two at a time.
NOTE
