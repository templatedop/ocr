#!/usr/bin/env bash
# =============================================================================
# enach_curls.sh — SBI e-Mandate (NPCI e-NACH) registration endpoints.
#
# Companion to payment_curls.sh. Covers all five routes from
# docs/ENACH_Registration_Implementation_Plan.md §6.6, plus the negative cases
# that matter most (checksum failure, replay, amount mismatch).
#
# Usage:
#   ./enach_curls.sh                 # run the happy-path sequence
#   ./enach_curls.sh initiate        # run one section
#   BASE_URL=... ./enach_curls.sh
#
# NOTE: the full end-to-end flow CANNOT be driven by curl alone. Step 2 is a
# browser POST to SBI where the customer authenticates on the bank's own page.
# What curl can do is: initiate (get encdata), then simulate SBI's return POST,
# then verify. Simulating the return POST requires an encdata blob encrypted
# with the merchant key — see the note in the `response` section.
# =============================================================================

set -uo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080}"
API="${BASE_URL}/v1/enach"
CUSTOMER_ID="${CUSTOMER_ID:-101}"
POLICY_NUMBER="${POLICY_NUMBER:-PLI0001234567}"
AUTH_HEADER="${AUTH_HEADER:-}"

CURL_OPTS=(-s -w '\n--- http_status=%{http_code} time=%{time_total}s ---\n')
if [[ -n "$AUTH_HEADER" ]]; then
  CURL_OPTS+=(-H "Authorization: ${AUTH_HEADER}")
fi

hr() { printf '\n\033[1;34m═══ %s ═══\033[0m\n' "$1"; }
note() { printf '\033[0;33m  note: %s\033[0m\n' "$1"; }

# Dates are computed so the script stays runnable without editing. First
# collection defaults to 30 days out, final to ~2 years out.
if date -v+30d >/dev/null 2>&1; then         # BSD/macOS
  FIRST_DT="$(date -v+30d +%Y-%m-%d)"
  FINAL_DT="$(date -v+2y +%Y-%m-%d)"
else                                          # GNU
  FIRST_DT="$(date -d '+30 days' +%Y-%m-%d)"
  FINAL_DT="$(date -d '+2 years' +%Y-%m-%d)"
fi

# -----------------------------------------------------------------------------
# 1. POST /v1/enach/mandate/initiate
# -----------------------------------------------------------------------------
initiate() {
  hr "1. Initiate mandate (variable premium, monthly, MAX amount)"
  note "returns {ref_no, post_url, merchant_code, encdata} — the browser POSTs these to SBI"
  note "503 here means the SBI merchant key/code is not configured yet (Phase 0)"

  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d @- <<JSON
{
  "customer_id": ${CUSTOMER_ID},
  "policy_number": "${POLICY_NUMBER}",
  "amount_type": "M",
  "seq_tp": "RCUR",
  "frqcy": "MNTH",
  "first_colltn_dt": "${FIRST_DT}",
  "fnl_colltn_dt": "${FINAL_DT}",
  "max_amt": "2500.00",
  "debtor_name": "A B Kumar",
  "debtor_acc_no": "987654321012",
  "debtor_bank_ifsc": "SBIN0005678",
  "debtor_bank_name": "State Bank of India",
  "account_type": "SAVINGS",
  "customer_email": "a.kumar@example.com",
  "customer_mobile": "9876543210",
  "consent_given": true,
  "channel": "PORTAL",
  "created_by": "${CUSTOMER_ID}"
}
JSON
}

# Fixed-premium variant: ColltnAmt instead of MaxAmt.
initiate_fixed() {
  hr "1b. Initiate mandate (fixed premium — amount_type F + colltn_amt)"

  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d @- <<JSON
{
  "customer_id": ${CUSTOMER_ID},
  "policy_number": "${POLICY_NUMBER}",
  "amount_type": "F",
  "seq_tp": "RCUR",
  "frqcy": "QURT",
  "first_colltn_dt": "${FIRST_DT}",
  "colltn_amt": "1250.50",
  "debtor_name": "A B Kumar",
  "debtor_acc_no": "987654321012",
  "debtor_bank_ifsc": "SBIN0005678",
  "account_type": "SAVINGS",
  "customer_email": "a.kumar@example.com",
  "customer_mobile": "9876543210",
  "consent_given": true
}
JSON
}

# OFF-US variant: a non-SBI debtor bank, routed through NPCI ONMAGS. Worth
# testing separately — plan §12 requires both ON-US and OFF-US to pass.
initiate_offus() {
  hr "1c. Initiate mandate (OFF-US — non-SBI debtor bank)"
  note "onus_offus should be persisted as OFFUS; expect a longer PENDING window"

  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d @- <<JSON
{
  "customer_id": ${CUSTOMER_ID},
  "amount_type": "M",
  "frqcy": "MNTH",
  "first_colltn_dt": "${FIRST_DT}",
  "max_amt": "3000.00",
  "debtor_name": "A B Kumar",
  "debtor_acc_no": "50100123456789",
  "debtor_bank_ifsc": "HDFC0001234",
  "account_type": "SAVINGS",
  "customer_email": "a.kumar@example.com",
  "customer_mobile": "9876543210",
  "consent_given": true
}
JSON
}

# -----------------------------------------------------------------------------
# 2. POST /v1/enach/mandate/response — the return-URL relay
# -----------------------------------------------------------------------------
response() {
  local encdata="${1:-}"
  hr "2. Relay SBI's mandate response"

  if [[ -z "$encdata" ]]; then
    note "no encdata supplied — pass one as an argument:"
    note "  ./enach_curls.sh response '<base64 encdata>'"
    note ""
    note "To produce a test encdata you need the merchant key, because the"
    note "payload must be AES-128-CBC encrypted (IV = key) AND carry a valid MD5"
    note "checkSum segment. A rejected payload is the CORRECT outcome otherwise."
    note ""
    note "Generate one with the crypto utils that ship with this service:"
    note "  go test ./utils/sbicrypto/ -run TestRoundTrip -v"
    note "or ask SBI for the signed sample encdata (plan §11 open question 1)."
    return 0
  fi

  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/response" \
    -H 'Content-Type: application/json' \
    -d "{\"merchant_code\":\"${MERCHANT_CODE:-}\",\"encdata\":\"${encdata}\"}"
}

# Negative case: garbage encdata must be rejected without any status being read.
response_bad_payload() {
  hr "2b. NEGATIVE — undecryptable encdata must fail closed"
  note "expect 422/503 and an enach_api_log row; NO mandate status change"

  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/response" \
    -H 'Content-Type: application/json' \
    -d '{"merchant_code":"WRONG","encdata":"bm90LXJlYWwtY2lwaGVydGV4dA=="}'
}

response_missing_encdata() {
  hr "2c. NEGATIVE — missing encdata"
  note "expect 400"

  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/response" \
    -H 'Content-Type: application/json' \
    -d '{"merchant_code":"TEST"}'
}

# Replay: the SAME payload twice must be idempotent (plan §6.6, §9.8).
response_replay() {
  local encdata="${1:-}"
  hr "2d. Replay the same response twice — must be idempotent"
  if [[ -z "$encdata" ]]; then
    note "pass an encdata argument to exercise this"
    return 0
  fi
  note "second call should report duplicate=true and start NO second verification"
  response "$encdata"
  response "$encdata"
}

# -----------------------------------------------------------------------------
# 3. POST /v1/enach/mandate/verify — on-demand Double Verification
# -----------------------------------------------------------------------------
verify() {
  local ref_no="${1:-${REF_NO:-}}"
  hr "3. Double Verification / status enquiry"

  if [[ -z "$ref_no" ]]; then
    note "pass a ref_no: ./enach_curls.sh verify PLIEN20260817000001"
    return 0
  fi
  note "this is what the status page polls (5s, 10s, 20s, 30s, 30s...)"
  note "registered=true requires status SUCCESS *and* verification_status VERIFIED"

  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/verify" \
    -H 'Content-Type: application/json' \
    -d "{\"ref_no\":\"${ref_no}\"}"
}

# -----------------------------------------------------------------------------
# 4. GET /v1/enach/mandates — the mandate register
# -----------------------------------------------------------------------------
list_mandates() {
  hr "4. List mandates for a customer"
  curl "${CURL_OPTS[@]}" -X GET "${API}/mandates?customer_id=${CUSTOMER_ID}&limit=20"

  hr "4b. List only LIVE mandates (SUCCESS + VERIFIED)"
  note "what the mandate register screen should show"
  curl "${CURL_OPTS[@]}" -X GET "${API}/mandates?customer_id=${CUSTOMER_ID}&registered_only=true"

  hr "4c. Filter by status and policy"
  curl "${CURL_OPTS[@]}" -X GET "${API}/mandates?customer_id=${CUSTOMER_ID}&status=PENDING&policy_number=${POLICY_NUMBER}"
}

# -----------------------------------------------------------------------------
# 5. GET /v1/enach/mandate/{ref_no}
# -----------------------------------------------------------------------------
get_mandate() {
  local ref_no="${1:-${REF_NO:-}}"
  hr "5. Get one mandate"

  if [[ -z "$ref_no" ]]; then
    note "pass a ref_no: ./enach_curls.sh get PLIEN20260817000001"
    return 0
  fi
  note "debtor_acc_masked must be masked (XXXXXXXX1012) — the full number never leaves the backend"

  curl "${CURL_OPTS[@]}" -X GET "${API}/mandate/${ref_no}"
}

get_mandate_missing() {
  hr "5b. NEGATIVE — unknown ref_no"
  note "expect 404"
  curl "${CURL_OPTS[@]}" -X GET "${API}/mandate/PLIEN99999999999999"
}

# -----------------------------------------------------------------------------
# Validation negatives — server-side enforcement (plan §7.4 mirrored in domain)
# -----------------------------------------------------------------------------
validation_negatives() {
  hr "6. NEGATIVE — validation is enforced server-side"

  note "6a. consent not given -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"frqcy\":\"MNTH\",\"first_colltn_dt\":\"${FIRST_DT}\",\"max_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBIN0005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"9876543210\",\"consent_given\":false}"

  note "6b. malformed IFSC -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"frqcy\":\"MNTH\",\"first_colltn_dt\":\"${FIRST_DT}\",\"max_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBI00005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"9876543210\",\"consent_given\":true}"

  note "6c. recurring mandate with no frequency -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"seq_tp\":\"RCUR\",\"first_colltn_dt\":\"${FIRST_DT}\",\"max_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBIN0005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"9876543210\",\"consent_given\":true}"

  note "6d. amount_type M with colltn_amt instead of max_amt -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"frqcy\":\"MNTH\",\"first_colltn_dt\":\"${FIRST_DT}\",\"colltn_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBIN0005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"9876543210\",\"consent_given\":true}"

  note "6e. first collection date in the past -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"frqcy\":\"MNTH\",\"first_colltn_dt\":\"2020-01-01\",\"max_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBIN0005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"9876543210\",\"consent_given\":true}"

  note "6f. final collection date before first -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"frqcy\":\"MNTH\",\"first_colltn_dt\":\"${FINAL_DT}\",\"fnl_colltn_dt\":\"${FIRST_DT}\",\"max_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBIN0005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"9876543210\",\"consent_given\":true}"

  note "6g. 9-digit mobile -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"frqcy\":\"MNTH\",\"first_colltn_dt\":\"${FIRST_DT}\",\"max_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBIN0005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"987654321\",\"consent_given\":true}"

  note "6h. invalid NPCI frequency -> 422"
  curl "${CURL_OPTS[@]}" -X POST "${API}/mandate/initiate" \
    -H 'Content-Type: application/json' \
    -d "{\"customer_id\":${CUSTOMER_ID},\"amount_type\":\"M\",\"frqcy\":\"MONTHLY\",\"first_colltn_dt\":\"${FIRST_DT}\",\"max_amt\":\"100.00\",\"debtor_name\":\"A B\",\"debtor_acc_no\":\"987654321012\",\"debtor_bank_ifsc\":\"SBIN0005678\",\"account_type\":\"SAVINGS\",\"customer_email\":\"a@b.co\",\"customer_mobile\":\"9876543210\",\"consent_given\":true}"
}

# Double-submit: the same customer+policy must NOT get a second ref_no, because
# each attempt is another Re. 1 debit exposure (plan §6.6).
double_submit() {
  hr "7. Double submit — must reuse the in-flight ref_no, not mint a new one"
  note "compare the two ref_no values; they should be IDENTICAL"
  initiate
  initiate
}

# -----------------------------------------------------------------------------
# DB verification queries (run against customercoredb)
# -----------------------------------------------------------------------------
db_queries() {
  hr "8. DB verification queries"
  cat <<'SQL'
-- Attempts, newest first. Note the deliberate absence of debtor_acc_no here.
SELECT ref_no, customer_id, policy_number, status, verification_status,
       verification_attempts, onus_offus, debtor_acc_last4, debtor_bank_ifsc,
       sbi_ref_no, npci_mndt_req_id, created_at, verified_at
  FROM customer_core.enach_mandate
 ORDER BY created_at DESC
 LIMIT 20;

-- LIVE mandates only. Any other definition of "registered" is a bug.
SELECT ref_no, policy_number, npci_mndt_req_id, debtor_acc_last4, verified_at
  FROM customer_core.enach_mandate
 WHERE status = 'SUCCESS' AND verification_status = 'VERIFIED';

-- Needs human attention: the browser response and Double Verification
-- disagreed. Must never be auto-resolved.
SELECT ref_no, status, status_desc, failure_reason, verification_attempts
  FROM customer_core.enach_mandate
 WHERE verification_status = 'MISMATCH';

-- Reconciliation backlog: no final answer, TAT elapsed.
SELECT ref_no, status, verification_attempts,
       COALESCE(redirected_at, created_at) AS since
  FROM customer_core.enach_mandate
 WHERE status IN ('REDIRECTED','RESPONSE_RECEIVED','PENDING')
 ORDER BY since ASC;

-- Gave up; needs manual confirmation with SBI.
SELECT ref_no, status_desc, verification_attempts
  FROM customer_core.enach_mandate
 WHERE status = 'EXPIRED';

-- Audit trail for one attempt. Payloads must be masked.
SELECT api_name, direction, http_status, checksum_valid, error_message, created_at
  FROM customer_core.enach_api_log
 WHERE ref_no = 'PLIEN20260817000001'
 ORDER BY created_at;

-- SECURITY: any checksum failure is an incident, not noise.
SELECT ref_no, api_name, direction, created_at
  FROM customer_core.enach_api_log
 WHERE checksum_valid = FALSE
 ORDER BY created_at DESC;

-- LEAK CHECK: no unmasked account number may appear in the audit log.
-- Replace the literal with a real test account number. Expect ZERO rows.
SELECT id, ref_no, api_name
  FROM customer_core.enach_api_log
 WHERE request_payload::text  LIKE '%987654321012%'
    OR response_payload::text LIKE '%987654321012%';

-- Ticket linkage (plan §8).
SELECT m.ref_no, m.status, sr.ticket_number, sr.request_type, sr.status AS sr_status
  FROM customer_core.enach_mandate m
  LEFT JOIN customer_core.service_request sr ON sr.request_id = m.request_id
 ORDER BY m.created_at DESC
 LIMIT 20;

-- Today's ref_no counter.
SELECT * FROM customer_core.enach_ref_sequence ORDER BY sequence_date DESC LIMIT 5;
SQL
}

all() {
  initiate
  initiate_fixed
  initiate_offus
  response_missing_encdata
  response_bad_payload
  list_mandates
  get_mandate_missing
  validation_negatives
  db_queries
}

case "${1:-all}" in
  initiate)        initiate ;;
  initiate_fixed)  initiate_fixed ;;
  initiate_offus)  initiate_offus ;;
  response)        response "${2:-}" ;;
  response_replay) response_replay "${2:-}" ;;
  response_bad)    response_bad_payload ;;
  verify)          verify "${2:-}" ;;
  list)            list_mandates ;;
  get)             get_mandate "${2:-}" ;;
  negatives)       validation_negatives ;;
  double_submit)   double_submit ;;
  db)              db_queries ;;
  all)             all ;;
  *)
    echo "usage: $0 {initiate|initiate_fixed|initiate_offus|response <encdata>|response_replay <encdata>|response_bad|verify <ref_no>|list|get <ref_no>|negatives|double_submit|db|all}"
    exit 1
    ;;
esac
