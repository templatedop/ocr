#!/usr/bin/env bash
# End-to-end manual curls for the Form 121 / UIN journey
# (migrations 035_form121_uin.sql + 037_form121_full_fields.sql +
#  051_form121_uin_pan_tan_uniqueness.sql, handler/form_121.go).
#
# Form No. 121 [rule 211] — "Declaration under section 393(6) for receipt of
# certain incomes without deduction of tax". Replaces 15G/15H.
#
# Journey (manual only — no Aadhaar path):
#   CREATED -> DATA_ENTRY_IN_PROGRESS -> PENDING_QC -> PENDING_APPROVAL -> COMPLETED
#   (QC SEND_BACK -> DATA_ENTRY_IN_PROGRESS -> re-submit -> PENDING_QC)
#   channel=CP uploads documents at creation and SKIPS data entry.
#
# The UIN is issued asynchronously at approval — poll GET /nfs/form-121/:id.
#
# Requires: curl, jq (to auto-capture request_id).
# Run a section at a time, or `bash form_121_curls.sh` for the happy path.
set -e

# ╔══════════════════════════════════════════════════════════════════════════╗
# ║ BEFORE YOU RUN                                                           ║
# ║  1. The TAN allowlist (tds.allowedtans) is NOT currently enforced —      ║
# ║     domain.ValidateTAN checks the pattern only. Any well-formed TAN      ║
# ║     passes. See the GAP note on domain.ValidateTAN.                      ║
# ║  1b. The PAN must resolve to exactly ONE customer via customer_identity  ║
# ║     (PAN is stored as a SHA-256 hash). Zero matches -> 422, more than    ║
# ║     one -> 409. Seed the customer's PAN before running.                  ║
# ║  2. tds.basicexemptionlimit is 0, so the Note 11 acceptance test logs a   ║
# ║     warning instead of refusing. Set it to exercise the refusal path.    ║
# ║  3. curl exits 0 on HTTP 4xx, so `set -e` will NOT stop this script on   ║
# ║     an API error — check each response body, not the exit code.          ║
# ╚══════════════════════════════════════════════════════════════════════════╝

# ── config ────────────────────────────────────────────────────────────────────
BASE=http://localhost:8080/v1
CUST=100000001        # a customer_id that EXISTS in your DB
OFFICE=17102077       # 8-digit office_id valid in bemasterdata (ho_id fetched live)
QC_USER=900001        # QC reviewer id (integer)
APPROVER=900002       # approver id (integer)
UPLOADER=900001       # operator doing data entry (string)

PAN=ABCDE1234F        # declarant PAN — 5 letters, 4 digits, 1 letter
TAN=BLRD05602E        # deductor TAN. Part of the uniqueness key (051). Allowlist NOT enforced yet.
TAN_2=DELD01234A      # a SECOND well-formed TAN, used by Journey T to prove TAN-scoped uniqueness
TAXYEAR=202627        # FY 2026-27. 6 digits: YYYY + last 2 of the following year
POLICY=PLI0000012345  # for the PSWD UIN-by-policy read

# Note 8: the quarter the UIN is reported under comes from the date the form was
# RECEIVED, not from today. Q1=Apr-Jun Q2=Jul-Sep Q3=Oct-Dec Q4=Jan-Mar.
# It must fall inside $TAXYEAR (1 Apr 2026 .. 31 Mar 2027) and must not precede
# declaration_date.
DECL_DATE=2026-08-10          # foot of Part A — when the declarant signed
RECEIVED_DATE=2026-08-12      # Part B field 18 -> Q2

# ── what changed in 037 (read this before editing the payloads) ──────────────
#   * initiate now carries ALL of Part A. Missing any of the eight address
#     components (Note 2) is a 422, not a silent NULL.
#   * declarant_status (Part A field 4) is NEW and is NOT declarant_type:
#       declarant_status = INDIVIDUAL_RESIDENT | OTHER      <- tax status, Note 3
#       declarant_type   = POLICY_HOLDER | AGENT            <- business relationship
#     Both are required. declarant_status=INDIVIDUAL_RESIDENT forces
#     residential_status=RESIDENT.
#   * residential_status (Note 4) = RESIDENT | NON_RESIDENT |
#     RESIDENT_NOT_ORDINARILY_RESIDENT
#   * nature_of_income (Note 5) is a single letter A..G:
#       A recognised PF accumulated balance
#       B insurance commission
#       C rent from a specified person
#       D mutual fund / specified undertaking / specified company units
#       E interest (securities, bank/co-op bank, post office notified scheme)
#       F life insurance policy payment incl. bonus
#       G dividend from a domestic company
#   * is_senior_citizen (field 5(a)) is NOT accepted from the client — it is
#     derived from date_of_birth against the tax year, because it gates the
#     Note 11 threshold exemption. Send date_of_birth, not the flag.
#   * aggregate_declared_income (field 12) is NOT accepted either — it is a
#     GENERATED column = estimated_income_of_decl + prior_form121_amount.
#   * prior_form121_count / prior_form121_amount (fields 11(a)/11(b)) must both
#     be zero or both non-zero.
#   * prior_itrs (field 14) is a JSON array of at most 2 objects, sent as one
#     multipart field because multipart has no repeating groups.
#   * assessed_to_tax / last_assessment_year are GONE (15G/15H fields).
#   * declaration_received_date is REQUIRED and drives the quarter.
#
# ── conventions (same as bank-detail / address-change) ───────────────────────
#   initiate + data-entry   -> multipart/form-data (-F)
#   qc-review / approve     -> JSON
#   data-entry is a PUT
#   channel: IMSCPC | IMS | CP | AP | DAK_SEWA | WEBSITE | AA
#   doc types: FORM_121_DECLARATION | PAN_CARD
#   customer_id, office_id, reviewed_by, approved_by -> integers
#   uploaded_by                                      -> string
#   one active FORM_121_DECLARATION request per customer at a time
#   uniqueness (051): ONE Form 121 / UIN per (PAN, tax_year, TAN) — see Journey T
printf '%%PDF-1.4 test' > proof.pdf   # tiny dummy document used by the uploads below


# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY A — IMSCPC, non-senior declarant (happy path)
# ══════════════════════════════════════════════════════════════════════════════

echo "=== A1. INITIATE (channel=IMSCPC) ===================================="
INIT=$(curl -s -X POST "$BASE/nfs/form-121/initiate" \
  -F "customer_id=$CUST" \
  -F "tax_year=$TAXYEAR" \
  -F "pan_number=$PAN" \
  -F "tan=$TAN" \
  -F "declarant_type=POLICY_HOLDER" \
  -F "channel=IMSCPC" \
  -F "office_id=$OFFICE" \
  \
  -F "declarant_name=Ramesh Kumar Sharma" \
  \
  -F "addr_country=INDIA" \
  -F "addr_flat_door_building=Flat 402, Shanti Residency" \
  -F "addr_road_street_block=MG Road, Block C" \
  -F "addr_pin_code=560001" \
  -F "addr_post_office=Bangalore GPO" \
  -F "addr_area_locality=Shivajinagar" \
  -F "addr_district=Bengaluru Urban" \
  -F "addr_state=Karnataka" \
  \
  -F "declarant_status=INDIVIDUAL_RESIDENT" \
  -F "residential_status=RESIDENT" \
  -F "date_of_birth=1985-03-20" \
  \
  -F "email_id=ramesh.sharma@example.com" \
  -F "contact_country_code=+91" \
  -F "contact_number=9876543210" \
  \
  -F "nature_of_income=F" \
  -F "estimated_income_of_decl=120000" \
  -F "prior_form121_count=0" \
  -F "prior_form121_amount=0" \
  -F "estimated_total_income=240000" \
  -F 'prior_itrs=[{"sl_no":1,"tax_year":"202526","acknowledgment_number":"123456789012345","returned_income":230000},{"sl_no":2,"tax_year":"202425","acknowledgment_number":"987654321098765","returned_income":210000}]' \
  \
  -F "declaration=true" \
  -F "declaration_place=Bengaluru" \
  -F "declaration_date=$DECL_DATE" \
  -F "declaration_received_date=$RECEIVED_DATE")
echo "$INIT"
RID=$(echo "$INIT" | jq -r '.data.request_id')
echo "request_id = $RID"

echo "=== A2. DATA ENTRY (PUT) — office + document -> PENDING_QC ============"
curl -s -X PUT "$BASE/nfs/form-121/$RID/data-entry" \
  -F "office_id=$OFFICE" \
  -F "document_type=FORM_121_DECLARATION" \
  -F "uploaded_by=$UPLOADER" \
  -F "file=@proof.pdf"
echo

echo "=== A3. QC REVIEW — FORWARD -> PENDING_APPROVAL ======================="
curl -s -X POST "$BASE/nfs/form-121/$RID/qc-review" \
  -H 'Content-Type: application/json' \
  -d "{
        \"decision\": \"FORWARD\",
        \"reviewed_by\": $QC_USER,
        \"remarks\": \"PAN and declaration verified against Part A\"
      }"
echo

echo "=== A4. APPROVE -> COMPLETED, UIN issued asynchronously ==============="
# Notes 9 and 11 are applied here, immediately before the signal. With
# tds.basicexemptionlimit unset (0) Note 11 is logged and allowed through; set
# the config value to make it refuse.
curl -s -X POST "$BASE/nfs/form-121/$RID/approve" \
  -H 'Content-Type: application/json' \
  -d "{
        \"decision\": \"APPROVE\",
        \"approved_by\": $APPROVER,
        \"remarks\": \"Approved — tax on estimated total income is nil\"
      }"
echo

echo "=== A5. POLL for the issued UIN ======================================="
sleep 2
curl -s "$BASE/nfs/form-121/$RID" | jq '.data'
echo


# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY B — CP: documents at creation, data entry SKIPPED
#   CREATED -> PENDING_QC -> PENDING_APPROVAL -> COMPLETED
# ══════════════════════════════════════════════════════════════════════════════

echo "=== B1. INITIATE (channel=CP, senior citizen) ========================="
# USE A DIFFERENT CUSTOMER AND PAN THAN JOURNEY A.
#   Uniqueness (051): ONE Form 121 / UIN per (PAN, tax_year, TAN)
#   (handler GetExistingByPANTaxYearAndTAN -> 409, backed by the partial
#   unique index uq_uin_registry_pan_taxyear_tan). Reusing $PAN with the
#   SAME $TAN here returns:
#     409 "Form 121 declaration already exists for PAN ... for financial year ... against TAN ... (ticket ...)"
#   The same PAN against a DIFFERENT TAN is allowed — see Journey T.
#   Rejected/withdrawn/failed/expired declarations do NOT block a refile.
#
# What this journey exercises:
#   * CP channel — documents at creation, data entry skipped.
#   * A resident individual aged 60+ (date_of_birth 1960): field 5(a) is
#     derived server-side and exempts the declarant from the Note 11 ceiling.
#   * Non-zero fields 11(a)/11(b). Per Note 6 these count Form 121s filed with
#     OTHER deductors during the tax year — not earlier filings with DOP, of
#     which there can be at most one. They drive the generated field 12.
CUST_B=${CUST_B:-100000002}   # a DIFFERENT customer that exists in your DB
PAN_B=${PAN_B:-BCDEF2345G}    # that customer's PAN, seeded in customer_identity
INIT_CP=$(curl -s -X POST "$BASE/nfs/form-121/initiate" \
  -F "customer_id=$CUST_B" \
  -F "tax_year=$TAXYEAR" \
  -F "pan_number=$PAN_B" \
  -F "tan=$TAN" \
  -F "declarant_type=POLICY_HOLDER" \
  -F "channel=CP" \
  -F "office_id=$OFFICE" \
  \
  -F "declarant_name=Sunita Devi Verma" \
  -F "addr_country=INDIA" \
  -F "addr_flat_door_building=Flat 402, Shanti Residency" \
  -F "addr_road_street_block=MG Road, Block C" \
  -F "addr_pin_code=560001" \
  -F "addr_post_office=Bangalore GPO" \
  -F "addr_area_locality=Shivajinagar" \
  -F "addr_district=Bengaluru Urban" \
  -F "addr_state=Karnataka" \
  \
  -F "declarant_status=INDIVIDUAL_RESIDENT" \
  -F "residential_status=RESIDENT" \
  -F "date_of_birth=1960-05-12" \
  \
  -F "email_id=sunita.verma@example.com" \
  -F "contact_country_code=+91" \
  -F "contact_number=9876501234" \
  \
  -F "nature_of_income=E" \
  -F "estimated_income_of_decl=90000" \
  -F "prior_form121_count=1" \
  -F "prior_form121_amount=120000" \
  -F "estimated_total_income=310000" \
  \
  -F "declaration=true" \
  -F "declaration_place=Bengaluru" \
  -F "declaration_date=2026-09-01" \
  -F "declaration_received_date=2026-09-03" \
  \
  -F "document_type=FORM_121_DECLARATION" \
  -F "uploaded_by=$UPLOADER" \
  -F "file=@proof.pdf")
echo "$INIT_CP"
RID_CP=$(echo "$INIT_CP" | jq -r '.data.request_id')
echo "request_id = $RID_CP   (aggregate_declared_income will be 90000 + 120000 = 210000)"

echo "=== B2. QC REVIEW — FORWARD =========================================="
curl -s -X POST "$BASE/nfs/form-121/$RID_CP/qc-review" \
  -H 'Content-Type: application/json' \
  -d "{\"decision\": \"FORWARD\", \"reviewed_by\": $QC_USER}"
echo

echo "=== B3. APPROVE ======================================================"
curl -s -X POST "$BASE/nfs/form-121/$RID_CP/approve" \
  -H 'Content-Type: application/json' \
  -d "{\"decision\": \"APPROVE\", \"approved_by\": $APPROVER}"
echo


# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY C — QC SEND_BACK -> correct -> re-submit
# ══════════════════════════════════════════════════════════════════════════════

# NOTE: Journeys C and D need their OWN request. $RID from Journey A is already
# COMPLETED, and SEND_BACK requires PENDING_QC while approve requires
# PENDING_APPROVAL — reusing it just returns 422. Re-run section A1 (and A2 to
# reach PENDING_QC) and set RID_C to that request_id before running C1.
RID_C=${RID_C:-$RID}

echo "=== C1. QC REVIEW — SEND_BACK -> DATA_ENTRY_IN_PROGRESS =============="
curl -s -X POST "$BASE/nfs/form-121/$RID_C/qc-review" \
  -H 'Content-Type: application/json' \
  -d "{
        \"decision\": \"SEND_BACK\",
        \"reviewed_by\": $QC_USER,
        \"remarks\": \"PAN card copy illegible; nature of income does not match the policy\",
        \"missing_documents\": [\"PAN_CARD\"]
      }"
echo

echo "=== C2. RE-SUBMIT via data entry -> PENDING_QC ========================"
curl -s -X PUT "$BASE/nfs/form-121/$RID_C/data-entry" \
  -F "office_id=$OFFICE" \
  -F "document_type=PAN_CARD" \
  -F "uploaded_by=$UPLOADER" \
  -F "file=@proof.pdf"
echo


# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY D — REJECT at approval
# ══════════════════════════════════════════════════════════════════════════════

# Same caveat as C: this needs a request sitting in PENDING_APPROVAL.
RID_D=${RID_D:-$RID_C}

echo "=== D1. REJECT (rejection_reason is mandatory) ======================="
curl -s -X POST "$BASE/nfs/form-121/$RID_D/approve" \
  -H 'Content-Type: application/json' \
  -d "{
        \"decision\": \"REJECT\",
        \"approved_by\": $APPROVER,
        \"rejection_reason\": \"Estimated total income exceeds the maximum amount not chargeable to tax (Note 11)\"
      }"
echo


# ══════════════════════════════════════════════════════════════════════════════
# READ MODEL
# ══════════════════════════════════════════════════════════════════════════════

echo "=== R1. Full declaration by request_id ==============================="
# Returns the whole notified form since 037 — including the two computed
# fields that are NOT client input:
#   .data.aggregate_declared_income  = field 12 = field 10 + field 11(b)
#   .data.quarter                    = derived from declaration_received_date
# plus .data.address (all eight Note 2 components), .data.is_senior_citizen
# (derived from date_of_birth) and .data.prior_itrs (Part A field 14).
curl -s "$BASE/nfs/form-121/$RID" | jq '.data'
echo
echo "--- the three derived values, isolated ---"
curl -s "$BASE/nfs/form-121/$RID" \
  | jq '{aggregate_declared_income: .data.aggregate_declared_income,
         quarter: .data.quarter,
         is_senior_citizen: .data.is_senior_citizen}'
echo

echo "=== R2. Customer's UIN (tax_year optional; defaults to current FY) ===="
# Since 037 a customer may hold several UINs in a tax year — this returns the
# most recently issued one.
curl -s "$BASE/tds/uin/customer/$CUST?tax_year=$TAXYEAR" | jq '.data'
echo

echo "=== R3. UIN by policy (what PSWD calls for sanctioned letters) ========"
curl -s "$BASE/tds/uin/policy/$POLICY?tax_year=$TAXYEAR" | jq '.data'
echo


# ══════════════════════════════════════════════════════════════════════════════
# NEGATIVE TESTS — the validations 037 added. Each should FAIL as annotated.
# Run these individually; they are not part of the happy path above.
# ══════════════════════════════════════════════════════════════════════════════
: <<'NEGATIVE_TESTS'

# N1 — 422: Note 3 + Note 4. INDIVIDUAL_RESIDENT requires residential_status=RESIDENT.
curl -s -X POST "$BASE/nfs/form-121/initiate" \
  -F "customer_id=$CUST" -F "tax_year=$TAXYEAR" -F "pan_number=$PAN" -F "tan=$TAN" \
  -F "declarant_type=POLICY_HOLDER" -F "channel=IMSCPC" -F "office_id=$OFFICE" \
  -F "declarant_name=Test User" \
  -F "addr_country=INDIA" -F "addr_flat_door_building=1" -F "addr_road_street_block=1" \
  -F "addr_pin_code=560001" -F "addr_post_office=GPO" -F "addr_area_locality=X" \
  -F "addr_district=Y" -F "addr_state=Karnataka" \
  -F "declarant_status=INDIVIDUAL_RESIDENT" \
  -F "residential_status=NON_RESIDENT" \
  -F "date_of_birth=1985-03-20" -F "email_id=a@b.com" \
  -F "contact_country_code=+91" -F "contact_number=9876543210" \
  -F "nature_of_income=F" -F "estimated_income_of_decl=1000" -F "estimated_total_income=2000" \
  -F "declaration=true" -F "declaration_place=Bengaluru" \
  -F "declaration_date=$DECL_DATE" -F "declaration_received_date=$RECEIVED_DATE"
# -> 422 "declarant_status INDIVIDUAL_RESIDENT requires residential_status RESIDENT"

# N2 — 422: Note 2. Address missing addr_post_office and addr_district.
#     (drop those two -F lines from N1) -> 422 "address is incomplete (Note 2), missing: ..."

# N3 — 422: Note 6. Count and amount must both be zero or both non-zero.
#     add: -F "prior_form121_count=2" -F "prior_form121_amount=0"
# -> 422 "prior_form121_count and prior_form121_amount must both be zero or both be non-zero"

# N4 — 422: received date outside the declared tax year (drives the wrong quarter).
#     add: -F "declaration_received_date=2027-05-01"   with tax_year=202627
# -> 422 "declaration_received_date 2027-05-01 falls outside tax year 202627 (2026-04-01 to 2027-03-31)"

# N5 — 422: received date precedes the declaration date.
#     add: -F "declaration_date=2026-08-12" -F "declaration_received_date=2026-08-10"
# -> 422 "declaration_received_date (...) cannot precede declaration_date (...)"

# N6 — 422: Part A field 14 accepts at most two rows.
#     add a third object to prior_itrs -> 422 "prior_itrs accepts at most 2 entries"

# N7 — 400: malformed TAN (structure only — the tds.allowedtans allowlist is
#     NOT enforced yet, see the GAP note on domain.ValidateTAN).
#     replace: -F "tan=ZZZ9999"  -> 400 "invalid tan: tan is not a valid TAN format"

# N8a — 409: one Form 121 per (PAN, tax year, TAN). Re-run A1 unchanged after
#     it has completed.
#     -> 409 "Form 121 declaration already exists for PAN ... for financial year ... against TAN ... (ticket ...)"
#     Same PAN + year with a DIFFERENT TAN is NOT a conflict — Journey T1.
#     Confirm the escape hatch too: reject a declaration (D1), then re-initiate
#     the same PAN+year+TAN — that MUST succeed, because REJECTED / WITHDRAWN /
#     FAILED / DOCUMENTS_EXPIRED are excluded from the check (Journey T3).
#
# N8b — 409: PAN mapped to more than one customer_id.
#     -> 409 "multiple customer IDs are associated with PAN ..."
#
# N8c — 422: PAN not present in customer_identity at all.
#     -> 422 "no customer is associated with PAN ..."

# N9 — 422: field 12 is generated, not client input. There is no
#     aggregate_declared_income form field; sending one is ignored, and the
#     stored value is always estimated_income_of_decl + prior_form121_amount.
#     Verify: curl -s "$BASE/nfs/form-121/$RID_CP" | jq .data.aggregate_declared_income
#     -> 210000   (and .data.quarter -> "Q2" for a 2026-09-03 received date)

# N10 — 422: field 13 must include field 12.
#     -F "estimated_income_of_decl=500000" -F "estimated_total_income=100000"
# -> 422 "estimated_total_income (100000.00, field 13) cannot be less than the
#         aggregate declared income (500000.00, field 12 ...)"

# N11 — 422: enum values are checked in ToDomain, not by the generated
#     validator. -F "nature_of_income=Z" -> 422 "nature_of_income must be one of
#     the seven heads in Note 5 (A-G)". Same for declarant_status /
#     residential_status.

# N12 — 422: prior_itrs must be for the two years preceding tax_year.
#     -F 'prior_itrs=[{"sl_no":1,"tax_year":"202021"}]' with tax_year=202627
# -> 422 "Part A field 14 covers only the two tax years preceding 202627"

NEGATIVE_TESTS

# ══════════════════════════════════════════════════════════════════════════════
# JOURNEY T — TAN-scoped uniqueness (migration 051)
#   Rule: ONE Form 121 / UIN per (PAN, tax_year, TAN).
#   Enforced at initiation (409) and again inside IssueUIN under lock
#   (ErrUINExistsForPANTAN -> request FAILED), backed by the partial unique
#   index uq_uin_registry_pan_taxyear_tan.
#
#   PRE-CONDITION: Journey A for $CUST/$PAN/$TAN must have COMPLETED (UIN
#   issued). CheckDuplicateRequest still allows only ONE in-flight
#   FORM_121_DECLARATION per customer, so T1 is blocked with
#   "pending request exists" while A is still in flight — that is the
#   per-customer guard, not the uniqueness rule.
# ══════════════════════════════════════════════════════════════════════════════

# Shared Part A payload for Journey T (same declarant as Journey A). A bash
# array, so values with spaces survive word-splitting.
T_ARGS=(
  -F "customer_id=$CUST"
  -F "tax_year=$TAXYEAR"
  -F "pan_number=$PAN"
  -F "declarant_type=POLICY_HOLDER"
  -F "channel=IMSCPC"
  -F "office_id=$OFFICE"
  -F "declarant_name=Ramesh Kumar Sharma"
  -F "addr_country=INDIA"
  -F "addr_flat_door_building=Flat 402, Shanti Residency"
  -F "addr_road_street_block=MG Road, Block C"
  -F "addr_pin_code=560001"
  -F "addr_post_office=Bangalore GPO"
  -F "addr_area_locality=Shivajinagar"
  -F "addr_district=Bengaluru Urban"
  -F "addr_state=Karnataka"
  -F "declarant_status=INDIVIDUAL_RESIDENT"
  -F "residential_status=RESIDENT"
  -F "date_of_birth=1985-03-20"
  -F "email_id=ramesh.sharma@example.com"
  -F "contact_country_code=+91"
  -F "contact_number=9876543210"
  -F "nature_of_income=B"
  -F "estimated_income_of_decl=80000"
  -F "estimated_total_income=240000"
  -F "declaration=true"
  -F "declaration_place=Bengaluru"
  -F "declaration_date=$DECL_DATE"
  -F "declaration_received_date=$RECEIVED_DATE"
)

echo "=== T1. SAME PAN + year, DIFFERENT TAN -> 201 (allowed) ==============="
# Part A field 11 — the declarant already filed one Form 121 this year
# (Journey A, against $TAN). Against $TAN_2 this is a second, distinct
# declaration, so 11(a)/11(b) are non-zero and the uniqueness check passes.
INIT_T1=$(curl -s -X POST "$BASE/nfs/form-121/initiate" \
  -F "tan=$TAN_2" \
  -F "prior_form121_count=1" \
  -F "prior_form121_amount=120000" \
  "${T_ARGS[@]}")
echo "$INIT_T1"
RID_T1=$(echo "$INIT_T1" | jq -r '.data.request_id')
echo "request_id = $RID_T1   (expect 201 — different TAN is a different uniqueness key)"
echo

echo "=== T2. SAME PAN + year + SAME TAN as Journey A -> 409 ================"
curl -s -X POST "$BASE/nfs/form-121/initiate" \
  -F "tan=$TAN" \
  -F "prior_form121_count=0" \
  -F "prior_form121_amount=0" \
  "${T_ARGS[@]}"
echo
# -> 409 "Form 121 declaration already exists for PAN ABCDE1234F for financial
#         year 202627 against TAN BLRD05602E (ticket <A's request_id>)"
echo

echo "=== T2b. SAME PAN + year + $TAN_2 while T1 is in flight -> 409 ========"
# In-flight declarations count (only REJECTED/WITHDRAWN/FAILED/DOCUMENTS_EXPIRED
# are excluded), so a second attempt against $TAN_2 is refused immediately,
# before data entry — the ticket in the message is $RID_T1.
curl -s -X POST "$BASE/nfs/form-121/initiate" \
  -F "tan=$TAN_2" \
  -F "prior_form121_count=1" \
  -F "prior_form121_amount=120000" \
  "${T_ARGS[@]}"
echo
echo

echo "=== T3. Complete T1 and verify two active UINs, one per TAN ==========="
curl -s -X PUT "$BASE/nfs/form-121/$RID_T1/data-entry" \
  -F "office_id=$OFFICE" -F "document_type=FORM_121_DECLARATION" \
  -F "uploaded_by=$UPLOADER" -F "file=@proof.pdf"
echo
curl -s -X POST "$BASE/nfs/form-121/$RID_T1/qc-review" -H 'Content-Type: application/json' \
  -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER,\"remarks\":\"ok\"}"
echo
curl -s -X POST "$BASE/nfs/form-121/$RID_T1/approve" -H 'Content-Type: application/json' \
  -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER,\"remarks\":\"ok\"}"
echo
sleep 2
curl -s "$BASE/nfs/form-121/$RID_T1" | jq '{status: .data.status, uin: .data.uin, tan: .data.tan}'
# The two UINs differ in BOTH the sequence digits and the trailing 10-char TAN:
#   A : D000000001 202627 BLRD05602E
#   T1: D000000002 202627 DELD01234A
# DB check:
#   SELECT uin, tan, request_id FROM customer_core.uin_registry
#    WHERE pan_number='$PAN' AND tax_year='$TAXYEAR' AND is_active;
#   -> 2 rows. A third active row for either TAN is refused by
#      uq_uin_registry_pan_taxyear_tan.
echo

echo "=== T4. Refile escape hatch — reject, then same PAN+year+TAN succeeds ="
# Initiate against $TAN_2 is 409 (T1 completed). Reject T1's declaration?
# No — a COMPLETED declaration cannot be rejected. Use a fresh key instead:
# initiate for $CUST_B / $PAN_B against $TAN_2, REJECT it at approval, then
# re-initiate the same $PAN_B + $TAXYEAR + $TAN_2 — that MUST return 201,
# because rejected declarations are excluded from the uniqueness check.
#   1. B1 payload with -F "tan=$TAN_2"            -> 201, capture RID_T4
#   2. POST $BASE/nfs/form-121/$RID_T4/qc-review   decision=FORWARD
#   3. POST $BASE/nfs/form-121/$RID_T4/approve     decision=REJECT, rejection_reason=...
#   4. repeat step 1 unchanged                      -> 201 (not 409)
echo "(manual — see comments)"
echo

# ── read model note ───────────────────────────────────────────────────────────
# GET /tds/uin/customer/:id, /tds/uin/agent/:code and /tds/uin/policy/:policy
# have NO tan filter: with two active UINs per tax year they return the most
# recently issued one (T1's). If PSWD needs the UIN for a specific TAN, those
# endpoints need an optional ?tan= parameter — not implemented yet.


echo "=== done ============================================================="
