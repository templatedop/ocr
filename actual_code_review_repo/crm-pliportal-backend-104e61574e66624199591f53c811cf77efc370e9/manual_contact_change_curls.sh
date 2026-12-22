#!/usr/bin/env bash
# ---------------------------------------------------------------------------
# manual_contact_change_curls.sh
#
# End-to-end smoke test for the MANUAL (no-OTP) Mobile Change and Email Change
# journeys (migration 043):
#
#   CREATED  (indexing == request creation)
#     -> DATA_ENTRY_IN_PROGRESS   (PUT  .../data-entry)
#     -> PENDING_QC               (POST .../qc-review   FORWARD | SEND_BACK)
#     -> PENDING_APPROVAL         (POST .../approve     APPROVE | REJECT)
#     -> COMPLETED
#
# No OTP is sent or verified anywhere in this flow.
#
# Usage:
#   ./manual_contact_change_curls.sh                 # run the mobile happy path
#   FLOW=email ./manual_contact_change_curls.sh      # run the email happy path
#   FLOW=mobile CHANNEL=CP ./manual_contact_change_curls.sh
#   FLOW=mobile SENDBACK=1 ./manual_contact_change_curls.sh
#
# Env overrides: BASE_URL, CUSTOMER_ID, OFFICE_ID, CHANNEL, QC_USER,
#                APPROVER, DOC_FILE, NEW_MOBILE, NEW_EMAIL
# ---------------------------------------------------------------------------
set -euo pipefail

BASE_URL="${BASE_URL:-http://localhost:8080/v1}"
CUSTOMER_ID="${CUSTOMER_ID:-1000000001}"
OFFICE_ID="${OFFICE_ID:-11000100}"
# IMSCPC uploads documents at data entry; CP uploads them at creation and skips
# the data-entry stage.
CHANNEL="${CHANNEL:-IMSCPC}"
QC_USER="${QC_USER:-9001}"
APPROVER="${APPROVER:-9002}"
DOC_FILE="${DOC_FILE:-./sample_application_form.pdf}"
FLOW="${FLOW:-mobile}"
SENDBACK="${SENDBACK:-0}"

NEW_MOBILE="${NEW_MOBILE:-9876543210}"
NEW_EMAIL="${NEW_EMAIL:-new.address@example.com}"

if [[ "$FLOW" == "email" ]]; then
  PATH_SEG="email-change"
  DOC_TYPE="EMAIL_CHANGE_APPLICATION_FORM"
  NEW_FIELD="new_email"
  NEW_VALUE="$NEW_EMAIL"
else
  PATH_SEG="mobile-change"
  DOC_TYPE="MOBILE_CHANGE_APPLICATION_FORM"
  NEW_FIELD="new_mobile_number"
  NEW_VALUE="$NEW_MOBILE"
fi

if [[ ! -f "$DOC_FILE" ]]; then
  echo "Creating a placeholder document at $DOC_FILE"
  printf '%%PDF-1.4\n1 0 obj<</Type/Catalog>>endobj\ntrailer<</Root 1 0 R>>\n%%%%EOF\n' > "$DOC_FILE"
fi

jqr() { if command -v jq >/dev/null 2>&1; then jq "$@"; else cat; fi; }
step() { printf '\n\033[1m=== %s ===\033[0m\n' "$1"; }

# ---------------------------------------------------------------------------
# 1. INDEXING — create the request.
#
#    CP     : the document is MANDATORY here and the request goes straight to
#             PENDING_QC.
#    IMSCPC : the document may be omitted here and uploaded at data entry.
# ---------------------------------------------------------------------------
step "1. Indexing — POST /nfs/$PATH_SEG/manual-initiate (channel=$CHANNEL)"

INITIATE_ARGS=(
  -sS -X POST "$BASE_URL/nfs/$PATH_SEG/manual-initiate"
  -H "Accept: application/json"
  -F "customer_id=$CUSTOMER_ID"
  -F "$NEW_FIELD=$NEW_VALUE"
  -F "channel=$CHANNEL"
  -F "office_id=$OFFICE_ID"
)
if [[ "$CHANNEL" == "CP" ]]; then
  INITIATE_ARGS+=(
    -F "document_type=$DOC_TYPE"
    -F "uploaded_by=$CUSTOMER_ID"
    -F "file=@$DOC_FILE"
  )
fi

INITIATE_RESP="$(curl "${INITIATE_ARGS[@]}")"
echo "$INITIATE_RESP" | jqr .

REQUEST_ID="$(echo "$INITIATE_RESP" | jqr -r '.data.request_id')"
if [[ -z "$REQUEST_ID" || "$REQUEST_ID" == "null" ]]; then
  echo "Could not read request_id from the initiate response — stopping." >&2
  exit 1
fi
echo "request_id = $REQUEST_ID"

# ---------------------------------------------------------------------------
# 2. DATA ENTRY — office selection, supporting documents, optional correction.
#    Skipped on the CP channel (documents were captured at indexing).
# ---------------------------------------------------------------------------
if [[ "$CHANNEL" != "CP" ]]; then
  step "2. Data entry — PUT /nfs/$PATH_SEG/$REQUEST_ID/data-entry"
  curl -sS -X PUT "$BASE_URL/nfs/$PATH_SEG/$REQUEST_ID/data-entry" \
    -H "Accept: application/json" \
    -F "office_id=$OFFICE_ID" \
    -F "document_type=$DOC_TYPE" \
    -F "uploaded_by=$QC_USER" \
    -F "$NEW_FIELD=$NEW_VALUE" \
    -F "file=@$DOC_FILE" | jqr .
else
  step "2. Data entry — SKIPPED (CP channel captures documents at indexing)"
fi

# ---------------------------------------------------------------------------
# 3. QUALITY CHECK — optional SEND_BACK round-trip, then FORWARD.
# ---------------------------------------------------------------------------
if [[ "$SENDBACK" == "1" ]]; then
  step "3a. QC SEND_BACK — POST /nfs/$PATH_SEG/$REQUEST_ID/qc-review"
  curl -sS -X POST "$BASE_URL/nfs/$PATH_SEG/$REQUEST_ID/qc-review" \
    -H "Content-Type: application/json" \
    -d "{
          \"decision\": \"SEND_BACK\",
          \"reviewed_by\": $QC_USER,
          \"remarks\": \"Application form is illegible — please rescan\",
          \"missing_documents\": [\"$DOC_TYPE\"]
        }" | jqr .

  step "3b. Re-submit data entry after SEND_BACK"
  curl -sS -X PUT "$BASE_URL/nfs/$PATH_SEG/$REQUEST_ID/data-entry" \
    -H "Accept: application/json" \
    -F "office_id=$OFFICE_ID" \
    -F "document_type=$DOC_TYPE" \
    -F "uploaded_by=$QC_USER" \
    -F "file=@$DOC_FILE" | jqr .
fi

step "3. QC FORWARD — POST /nfs/$PATH_SEG/$REQUEST_ID/qc-review"
curl -sS -X POST "$BASE_URL/nfs/$PATH_SEG/$REQUEST_ID/qc-review" \
  -H "Content-Type: application/json" \
  -d "{
        \"decision\": \"FORWARD\",
        \"reviewed_by\": $QC_USER,
        \"remarks\": \"Documents verified against the application form\"
      }" | jqr .

# ---------------------------------------------------------------------------
# 4. APPROVAL — APPROVE applies the change and versions the contact.
# ---------------------------------------------------------------------------
step "4. Approval — POST /nfs/$PATH_SEG/$REQUEST_ID/approve"
curl -sS -X POST "$BASE_URL/nfs/$PATH_SEG/$REQUEST_ID/approve" \
  -H "Content-Type: application/json" \
  -d "{
        \"decision\": \"APPROVE\",
        \"approved_by\": $APPROVER,
        \"remarks\": \"Approved\"
      }" | jqr .

# ---------------------------------------------------------------------------
# 5. Confirm the terminal state.
# ---------------------------------------------------------------------------
step "5. Status — GET /nfs/requests/$REQUEST_ID"
curl -sS "$BASE_URL/nfs/requests/$REQUEST_ID" -H "Accept: application/json" | jqr .

cat <<EOF

---------------------------------------------------------------------------
Rejection path, for reference:

  curl -sS -X POST "$BASE_URL/nfs/$PATH_SEG/\$REQUEST_ID/approve" \\
    -H "Content-Type: application/json" \\
    -d '{"decision":"REJECT","approved_by":$APPROVER,
         "rejection_reason":"Supporting documents do not match the customer record"}'

Expected status sequence (channel != CP):
  CREATED → DATA_ENTRY_IN_PROGRESS → PENDING_QC → PENDING_APPROVAL → COMPLETED
Expected status sequence (channel == CP):
  CREATED → PENDING_QC → PENDING_APPROVAL → COMPLETED
---------------------------------------------------------------------------
EOF
