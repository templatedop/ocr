#!/usr/bin/env bash
# Aadhaar OTP (AUA/KUA) — dev environment probes.
#
# Purpose: find out WHERE the eKYC OTP call breaks, by testing the same
# gateway from three different vantage points. The NFS address-change flow
# generates OTPs fine in dev while handler/aadhaar_otp.go does not, so the
# difference is not credentials or the gateway itself — run 2 and 3 to see
# which layer actually fails.
#
# Requires: curl (jq optional, for readability).
# Run a section at a time — this is a probe sheet, not an end-to-end flow.
#
#   bash aadhaar_otp_curls.sh          # runs section 1 only
#   AADHAAR_UID=123456789012 bash aadhaar_otp_curls.sh
set -u

# ── config ────────────────────────────────────────────────────────────────────
# Values mirror configs/config.dev.yaml (aadhaar.*). Override via env.
GATEWAY="${GATEWAY:-https://dopauth.cept.gov.in/api/aua-kua}"
CLIENT_ID="${CLIENT_ID:-IPIMS}"
CLIENT_SECRET="${CLIENT_SECRET:-DOPAUA2ck0YWtCJmbTnwJKUlrGqwh8jPJz3V3eUcaJnD4ZYSLzs4FRCwSg9x}"

# The backend wrapper through the dev ingress (handler/aadhaar_otp.go).
PORTAL="${PORTAL:-https://dev.cept.gov.in/becrmpliportal/v1}"

# A real Aadhaar/VID linked to a mobile — otp-gen only succeeds for a live UID.
AADHAAR_UID="${AADHAAR_UID:-999999999999}"

# Bearer token, if the dev ingress enforces Keycloak on this route.
# TOKEN="${TOKEN:-eyJhbGciOi...}"
TOKEN="${TOKEN:-}"
AUTH=()
[ -n "$TOKEN" ] && AUTH=(-H "Authorization: Bearer $TOKEN")

# Pod name for section 2 (kubectl exec into the running dev container).
POD="${POD:-<dev-pod-name>}"
NS="${NS:-<namespace>}"

hr() { printf '\n────────────────────────────────────────────────────────\n%s\n\n' "$1"; }

# ══════════════════════════════════════════════════════════════════════════════
# 1. GATEWAY DIRECT, FROM THIS MACHINE
#    Proves the credentials and the UID are good. If this fails, nothing
#    downstream can work and the problem is not a deployment problem.
# ══════════════════════════════════════════════════════════════════════════════
hr "1. otp-gen — gateway direct from this machine"

curl -sS -i --max-time 60 -X POST "$GATEWAY/otp-gen" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -H "client-id: $CLIENT_ID" \
  -H "client-secret: $CLIENT_SECRET" \
  -d "{\"uidType\":\"uid\",\"uid\":\"$AADHAAR_UID\"}"

# The Go code sends BOTH spellings of each header. If the call above returns
# 401/403, retry with underscores to find out which one the gateway reads:
#
#   -H "client_id: $CLIENT_ID" -H "client_secret: $CLIENT_SECRET"
#
# Expected success body:
#   {"status":"SUCCESS","txn":"...","maskedMobile":"XXXXXX1234","code":"..."}
# Keep the txn — otp-kyc in section 4 needs it (valid ~10 min).


# ══════════════════════════════════════════════════════════════════════════════
# 2. GATEWAY FROM INSIDE THE DEV POD  ← the decisive test
#
#    handler/aadhaar_otp.go used http.DefaultTransport, which honours
#    HTTPS_PROXY; activities/aadhaar_kyc.go builds its own Transport (Proxy
#    nil) and connects directly. If the pod has a proxy set and the gateway is
#    not in NO_PROXY, that alone explains why NFS works and the handler does
#    not. These three commands prove or kill that theory.
# ══════════════════════════════════════════════════════════════════════════════
cat <<EOF

────────────────────────────────────────────────────────
2. Run these by hand against the dev pod:

  # 2a. Is a proxy configured at all?
  kubectl -n $NS exec $POD -- env | grep -i proxy

  # 2b. Through whatever proxy env says (what the OLD handler did)
  kubectl -n $NS exec $POD -- curl -sS -i --max-time 60 -X POST \\
    "$GATEWAY/otp-gen" \\
    -H 'Content-Type: application/json' \\
    -H "client-id: $CLIENT_ID" -H "client-secret: $CLIENT_SECRET" \\
    -d '{"uidType":"uid","uid":"$AADHAAR_UID"}'

  # 2c. Bypassing any proxy (what the NFS activities do, and what the
  #     patched handler now does)
  kubectl -n $NS exec $POD -- curl -sS -i --max-time 60 --noproxy '*' -X POST \\
    "$GATEWAY/otp-gen" \\
    -H 'Content-Type: application/json' \\
    -H "client-id: $CLIENT_ID" -H "client-secret: $CLIENT_SECRET" \\
    -d '{"uidType":"uid","uid":"$AADHAAR_UID"}'

  Reading the result:
    2b fails, 2c works  -> proxy was the cause; the Transport fix resolves it,
                           and dopauth should be added to NO_PROXY at the
                           deployment level for every other internal call.
    both fail           -> egress/firewall or TLS trust from the pod. Check:
                           kubectl -n $NS exec $POD -- curl -sSv https://dopauth.cept.gov.in
    both work           -> the network is fine; the failure is in the request
                           itself (see section 3) or in the UID (section 5).
────────────────────────────────────────────────────────
EOF


# ══════════════════════════════════════════════════════════════════════════════
# 3. BACKEND WRAPPER VIA THE DEV INGRESS
#    POST /v1/aadhaar/otp-gen -> handler.AadhaarOTPHandler.GenerateOTP
# ══════════════════════════════════════════════════════════════════════════════
cat <<EOF

────────────────────────────────────────────────────────
3. The backend wrapper (uncomment to run):

  curl -sS -i --max-time 60 -X POST "$PORTAL/aadhaar/otp-gen" \\
    -H 'Content-Type: application/json' \\
    -H 'Accept: application/json' \\
    \${TOKEN:+-H "Authorization: Bearer \$TOKEN"} \\
    -d '{"uid":"$AADHAAR_UID","uidType":"uid"}'

  After the patch, failures name their own cause:
    500 "aadhaar gateway is not configured: aadhaar.aadharclientid not set"
        -> the container did not load configs/config.dev.yaml
    502 "...: otp-gen: gateway returned status 401: {...}"
        -> credentials rejected (compare with section 1)
    502 "...: otp-gen: POST ...: dial tcp ... i/o timeout"
        -> network/proxy (go back to section 2)
    422 "<errDesc from UIDAI>"
        -> the gateway answered properly and refused this UID (section 5)
    404 -> the route is not registered in this build; confirm the deployed
           image is newer than bootstrap/bootstrapper.go:563
────────────────────────────────────────────────────────
EOF


# ══════════════════════════════════════════════════════════════════════════════
# 4. VERIFY THE OTP (otp-kyc)
# ══════════════════════════════════════════════════════════════════════════════
cat <<EOF

────────────────────────────────────────────────────────
4. Verify, using the txn from step 1 or 3 and the OTP on the mobile:

  # gateway direct
  curl -sS -i --max-time 60 -X POST "$GATEWAY/otp-kyc" \\
    -H 'Content-Type: application/json' \\
    -H "client-id: $CLIENT_ID" -H "client-secret: $CLIENT_SECRET" \\
    -d '{
          "uid":"$AADHAAR_UID",
          "uidType":"uid",
          "otp":"<6-digit-otp>",
          "txn":"<txn-from-otp-gen>",
          "consent":true,
          "consentText":"I hereby consent to the use of my Aadhaar details for the purpose of identity verification and update."
        }'

  # through the backend wrapper
  curl -sS -i --max-time 60 -X POST "$PORTAL/aadhaar/otp-kyc" \\
    -H 'Content-Type: application/json' \\
    \${TOKEN:+-H "Authorization: Bearer \$TOKEN"} \\
    -d '{"uid":"$AADHAAR_UID","uidType":"uid","otp":"<6-digit-otp>","txn":"<txn>","consent":true}'

  NOTE: otp-gen and otp-kyc must hit the SAME host — a txn issued by
  dopauth.cept.gov.in is not valid at dopauth.indiapost.gov.in.
────────────────────────────────────────────────────────
EOF


# ══════════════════════════════════════════════════════════════════════════════
# 5. THE UID DIFFERENCE (why NFS may succeed where the wrapper does not)
# ══════════════════════════════════════════════════════════════════════════════
cat <<EOF

────────────────────────────────────────────────────────
5. NFS never sends a typed-in Aadhaar number. It resolves the customer's
   vault reference_key first, then generates the OTP for THAT uid:

     reference_key -> /vault/uid/by-reference-key/{key} -> uid -> otp-gen

   The wrapper sends whatever the caller posts. To reproduce the NFS path:

     REF_KEY=<customer_identity.reference_key for the test customer>

     curl -sS -i --max-time 60 \\
       "$GATEWAY/vault/uid/by-reference-key/\$REF_KEY" \\
       -H 'Accept: application/json' \\
       -H "client-id: $CLIENT_ID" -H "client-secret: $CLIENT_SECRET"

   Then feed the returned uid into section 1. If the vault-resolved uid works
   and your typed uid does not, the gateway only issues OTPs for vaulted UIDs
   and no transport change will help — the wrapper needs the vault step too.
────────────────────────────────────────────────────────
EOF
