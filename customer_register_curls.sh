#!/usr/bin/env bash
# Customer portal registration — end-to-end probe sheet.
#
# The journey is four calls, and each one gates the next:
#
#   1. POST {POLICYMGMT}/v1/common/policies/verify   (beimspolicymgmt)
#      Matches policy number + customer id + DOB + mobile + e-mail. The ONLY
#      place those are checked. Everything downstream trusts matched=true.
#   2. POST {CRM}/customer/verify                    (becrmpliportal)
#      Sends the OTP to the mobile in the payload, parks the Keycloak identity
#      on the service_request row, returns request_id.
#   3. POST {CRM}/customer/verify-otp                (becrmpliportal)
#      Verifies the OTP and, in the same call, provisions the Keycloak account.
#   4. (4) is what (3) does internally — run it standalone only to isolate a
#      role-management failure.
#
# Requires: curl (jq optional, for readability — without it the script cannot
# auto-chain and prints the request_id for you to export by hand).
#
#   bash customer_register_curls.sh                 # runs 1 and 2, then prompts for the OTP
#   OTP=976082 REQUEST_ID=... bash customer_register_curls.sh 3
#   bash customer_register_curls.sh 4               # role management only
set -u

# ── config ────────────────────────────────────────────────────────────────────
# Two DIFFERENT services: they cannot both hold :8080 when run side by side.
# Point these at whichever ports/ingress you are testing against.
POLICYMGMT="${POLICYMGMT:-http://localhost:8080}"
CRM="${CRM:-http://localhost:8080/v1}"
ROLEMGMT="${ROLEMGMT:-https://dev.cept.gov.in/beitrolemgmt/rolemanagement/v1/auth/CreatePLICustomerUser}"

# Test identity. POLICY_NUMBER/CUSTOMER_ID/DOB/MOBILE/EMAIL must all belong to
# the SAME policy or step 1 refuses with a reason code.
POLICY_NUMBER="${POLICY_NUMBER:-UP-221579-CS}"
CUSTOMER_ID="${CUSTOMER_ID:-26567284}"
DOB="${DOB:-1987-05-15}"
MOBILE="${MOBILE:-8923287568}"
EMAIL="${EMAIL:-kumar.jindra437@gmail.com}"
USER_NAME="${USER_NAME:-}"           # optional; CRM prefers customer_master
REALM="${REALM:-pli-customer}"

REQUEST_ID="${REQUEST_ID:-}"
OTP="${OTP:-}"

HAS_JQ=0; command -v jq >/dev/null 2>&1 && HAS_JQ=1
show() { if [ "$HAS_JQ" = 1 ]; then jq .; else cat; echo; fi; }
rule() { printf '\n── %s ─────────────────────────────────────────────\n' "$1"; }

# ── 1. policy verification ────────────────────────────────────────────────────
# matched=true                      -> carry on to step 2
# matched=false reason=EMAIL_MISMATCH   -> e-mail is not the one on the policy
# success=false reason=EMAIL_NOT_LINKED -> policy has no e-mail on record at all
step1() {
  rule "1. POST /v1/common/policies/verify"
  curl -sS -X POST "${POLICYMGMT}/v1/common/policies/verify" \
    -H 'Content-Type: application/json' \
    -d "{
  \"policy_number\": \"${POLICY_NUMBER}\",
  \"mobile_number\": \"${MOBILE}\",
  \"date_of_birth\": \"${DOB}\",
  \"customer_id\": \"${CUSTOMER_ID}\",
  \"email_id\": \"${EMAIL}\"
}" | show
}

# ── 2. send the OTP ───────────────────────────────────────────────────────────
# user_id is the Customer ID and becomes the Keycloak username.
# user_name is advisory — the handler prefers the name in customer_master.
step2() {
  rule "2. POST /customer/verify"
  local body
  body="{
  \"user_id\": \"${CUSTOMER_ID}\",
  \"user_name\": \"${USER_NAME}\",
  \"user_email\": \"${EMAIL}\",
  \"realm\": \"${REALM}\",
  \"mobile\": \"${MOBILE}\",
  \"policy_number\": \"${POLICY_NUMBER}\",
  \"date_of_birth\": \"${DOB}\"
}"
  local out
  out=$(curl -sS -X POST "${CRM}/customer/verify" \
    -H 'Content-Type: application/json' -d "${body}")
  echo "${out}" | show
  if [ "$HAS_JQ" = 1 ]; then
    REQUEST_ID=$(echo "${out}" | jq -r '.data.request_id // empty')
    [ -n "${REQUEST_ID}" ] && echo "request_id=${REQUEST_ID}"
  fi
}

# ── 3. verify the OTP (this is what creates the Keycloak account) ─────────────
# A 502 here means the OTP was right but role management refused: the OTP is
# deliberately left active, so retry the same one rather than restarting.
step3() {
  rule "3. POST /customer/verify-otp"
  curl -sS -X POST "${CRM}/customer/verify-otp" \
    -H 'Content-Type: application/json' \
    -d "{
  \"request_id\": \"${REQUEST_ID}\",
  \"otp\": \"${OTP}\"
}" | show
}

# ── 4. role management, direct ────────────────────────────────────────────────
# Step 3 calls this for you. Run it alone only to prove whether a registration
# failure is CRM's or IDAM's. Note it reports business failures inside a 200.
step4() {
  rule "4. POST CreatePLICustomerUser (role management, direct)"
  curl -sS -X POST "${ROLEMGMT}" \
    -H 'Content-Type: application/json' \
    -d "{
  \"user_id\": \"${CUSTOMER_ID}\",
  \"user_name\": \"${USER_NAME}\",
  \"user_email\": \"${EMAIL}\",
  \"realm\": \"${REALM}\"
}" | show
}

case "${1:-all}" in
  1) step1 ;;
  2) step2 ;;
  3) [ -n "${REQUEST_ID}" ] && [ -n "${OTP}" ] || { echo "set REQUEST_ID and OTP"; exit 1; }; step3 ;;
  4) step4 ;;
  all)
    step1
    step2
    [ -n "${REQUEST_ID}" ] || { echo "No request_id — fix step 2 before going on."; exit 1; }
    rule "OTP"
    read -r -p "OTP sent to ${MOBILE}: " OTP
    step3
    ;;
  *) echo "usage: $0 [1|2|3|4|all]"; exit 1 ;;
esac
