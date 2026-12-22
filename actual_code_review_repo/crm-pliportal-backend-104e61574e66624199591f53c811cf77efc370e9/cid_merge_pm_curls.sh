#!/usr/bin/env bash
# CID merge / unmerge → Policy Management integration — test sheet.
#
# Exercises the customer-nfr-completed signal that CRM sends to each policy's
# PolicyLifecycleWorkflow (plw-{policy_number}) in Policy Management:
#
#   MERGE_CUSTOMER_ID   outcome_payload.merged_customers  [{secondary_customer_id, policies_moved}]
#   UNMERGE_CUSTOMER_ID outcome_payload.restored_customers [{customer_id, policies_restored}]
#
# PM then re-points policy / policy_address / policy_contact.customer_id
# (secondary → primary on merge, primary → secondary on unmerge).
#
# Flow used: manual (maker-checker) on channel IMS —
#   initiate → data-entry → qc-review FORWARD → approve APPROVE
#
# Requires: curl, jq; temporal CLI and psql for the verify / direct sections.
#
#   bash cid_merge_pm_curls.sh merge            # 1. full merge flow
#   bash cid_merge_pm_curls.sh verify           # 2. check CRM + PM after merge or unmerge
#   bash cid_merge_pm_curls.sh unmerge          # 3. full unmerge flow (reverses step 1)
#   bash cid_merge_pm_curls.sh pm-merge         # 4. signal PM directly (no CRM) — merge
#   bash cid_merge_pm_curls.sh pm-unmerge       # 5. signal PM directly (no CRM) — unmerge
#
#   PRIMARY=100000001 SECONDARY=100000002 POLICY=0000123456 bash cid_merge_pm_curls.sh merge
set -u

# ── config ────────────────────────────────────────────────────────────────────
BASE="${BASE:-http://localhost:8080/v1}"        # CRM PLI portal backend
TOKEN="${TOKEN:-}"                               # Bearer, if your ingress needs it
PRIMARY="${PRIMARY:-100000001}"                  # surviving CID (must be insured)
SECONDARY="${SECONDARY:-100000002}"              # CID merged into PRIMARY
POLICY="${POLICY:-<policy_of_SECONDARY>}"        # a policy mapped to SECONDARY before the merge
OFFICE_ID="${OFFICE_ID:-17102077}"
MAKER="${MAKER:-900001}"                         # initiator / data-entry user
QC_USER="${QC_USER:-900001}"
APPROVER="${APPROVER:-900002}"
DOC="${DOC:-/tmp/cid_test_doc.pdf}"              # any small PDF
WAIT="${WAIT:-4}"                                # seconds for the workflow to reach the next stage

TEMPORAL_NS="${TEMPORAL_NS:-default}"            # both services use "default" in dev
CRM_DB="${CRM_DB:-postgres://user:pass@localhost:5432/crm}"   # customer_core schema
PM_DB="${PM_DB:-postgres://user:pass@localhost:5432/pm}"      # policy_mgmt schema

STATE_FILE="${STATE_FILE:-/tmp/cid_merge_pm_state}"           # remembers request ids between runs

AUTH=(-H "X-User-Id: $MAKER")
[ -n "$TOKEN" ] && AUTH+=(-H "Authorization: Bearer $TOKEN")

hr()   { printf '\n────────────────────────────────────────────────────────\n%s\n\n' "$1"; }
save() { echo "$1=$2" >> "$STATE_FILE"; }
load() { [ -f "$STATE_FILE" ] && grep "^$1=" "$STATE_FILE" | tail -1 | cut -d= -f2-; }
need_doc() { [ -f "$DOC" ] || printf '%%PDF-1.4\n%%test\n' > "$DOC"; }

# ══════════════════════════════════════════════════════════════════════════════
# 1. MERGE  SECONDARY → PRIMARY
# ══════════════════════════════════════════════════════════════════════════════
merge() {
  need_doc
  hr "1a. initiate merge (IMS, MANUAL)"
  RESP=$(curl -s -X POST "$BASE/nfs/cid-merge/initiate" "${AUTH[@]}" \
    -F "primary_customer_id=$PRIMARY" \
    -F "channel=IMS" \
    -F "auth_method=MANUAL" \
    -F "office_id=$OFFICE_ID" \
    -F "initiated_by=$MAKER" \
    -F "items=[{\"secondary_customer_id\":$SECONDARY,\"matched_criteria\":\"PAN\",\"match_score\":75}]" \
    -F "attribute_override_confirmed=true")
  echo "$RESP" | jq .
  MERGE_REQ=$(echo "$RESP" | jq -r '.data.merge_request_id // empty')
  [ -z "$MERGE_REQ" ] && { echo "no merge_request_id — stop"; return 1; }
  save MERGE_REQ "$MERGE_REQ"
  echo "MERGE_REQ=$MERGE_REQ"
  sleep "$WAIT"

  hr "1b. data entry (MERGING_FORM) → PENDING_QC"
  curl -s -X PUT "$BASE/nfs/cid-merge/$MERGE_REQ/data-entry" "${AUTH[@]}" \
    -F "updated_by=$MAKER" \
    -F "office_id=$OFFICE_ID" \
    -F "file=@$DOC;type=application/pdf" \
    -F "document_type=MERGING_FORM" \
    -F "uploaded_by=$MAKER" | jq .
  sleep "$WAIT"

  hr "1c. QC FORWARD → PENDING_APPROVAL"
  curl -s -X POST "$BASE/nfs/cid/$MERGE_REQ/qc-review" "${AUTH[@]}" \
    -H "Content-Type: application/json" \
    -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER,\"remarks\":\"ok\"}" | jq .
  sleep "$WAIT"

  hr "1d. APPROVE → ExecuteMerge → NotifyPolicyManagement (MERGE_CUSTOMER_ID)"
  curl -s -X POST "$BASE/nfs/cid-merge/$MERGE_REQ/approve" "${AUTH[@]}" \
    -H "Content-Type: application/json" \
    -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER,\"remarks\":\"approved\"}" | jq .

  echo; echo "Now run:  bash $0 verify"
}

# ══════════════════════════════════════════════════════════════════════════════
# 2. VERIFY  (run after merge, and again after unmerge)
# ══════════════════════════════════════════════════════════════════════════════
verify() {
  # Defaults to the request saved most recently (merge, unmerge or a pm-* signal).
  REQ="${REQ:-$( [ -f "$STATE_FILE" ] && tail -1 "$STATE_FILE" | cut -d= -f2- )}"
  echo "checking request_id=$REQ  primary=$PRIMARY  secondary=$SECONDARY  policy=$POLICY"

  hr "2a. CRM — request status"
  psql "$CRM_DB" -c "SELECT request_id, request_type, status, updated_at
                     FROM customer_core.service_request WHERE request_id = '$REQ';"

  hr "2b. CRM — policy_customer_mapping (merge: old_customer_id=$SECONDARY; unmerge: back on $SECONDARY)"
  psql "$CRM_DB" -c "SELECT policy_number, customer_id, old_customer_id, is_active, updated_at
                     FROM customer_core.policy_customer_mapping
                     WHERE customer_id IN ($PRIMARY,$SECONDARY) OR old_customer_id IN ($PRIMARY,$SECONDARY)
                     ORDER BY policy_number;"

  hr "2c. PM — signal received by plw-$POLICY (payload must carry merged_customers / restored_customers)"
  psql "$PM_DB" -c "SELECT received_at, signal_channel, status,
                           signal_payload->>'request_type'                     AS request_type,
                           signal_payload->>'outcome'                          AS outcome,
                           signal_payload->'outcome_payload'                   AS outcome_payload
                    FROM policy_mgmt.policy_signal_log
                    WHERE request_id = '$REQ' ORDER BY received_at;"

  hr "2d. PM — customer_id on policy / address / contact (merge → $PRIMARY, unmerge → $SECONDARY)"
  psql "$PM_DB" -c "SELECT 'policy' AS tbl, policy_number, proposal_number, customer_id, updated_at
                      FROM policy_mgmt.policy WHERE policy_number = '$POLICY'
                    UNION ALL
                    SELECT 'address:'||address_type::text, policy_number, proposal_number, customer_id, updated_at
                      FROM policy_mgmt.policy_address
                      WHERE policy_number = '$POLICY'
                         OR proposal_number = (SELECT proposal_number FROM policy_mgmt.policy WHERE policy_number = '$POLICY')
                    UNION ALL
                    SELECT 'contact:'||contact_type::text, policy_number, proposal_number, customer_id, updated_at
                      FROM policy_mgmt.policy_contact
                      WHERE policy_number = '$POLICY'
                         OR proposal_number = (SELECT proposal_number FROM policy_mgmt.policy WHERE policy_number = '$POLICY');"

  hr "2e. Temporal — PLW history: signal + ReassignPolicyCustomerActivity"
  temporal workflow show --namespace "$TEMPORAL_NS" --workflow-id "plw-$POLICY" --output json 2>/dev/null \
    | jq -c '.events[]? | select(
        (.eventType|tostring|test("SIGNALED")) or
        ((.activityTaskScheduledEventAttributes.activityType.name // "")|test("ReassignPolicyCustomer")) or
        (.eventType|tostring|test("MARKER")))
      | {id:.eventId, type:.eventType,
         signal:.workflowExecutionSignaledEventAttributes.signalName,
         activity:.activityTaskScheduledEventAttributes.activityType.name}' | tail -10 \
    || echo "temporal CLI not available — check plw-$POLICY in the Temporal UI"
}

# ══════════════════════════════════════════════════════════════════════════════
# 3. UNMERGE  (reverses the merge from step 1)
# ══════════════════════════════════════════════════════════════════════════════
unmerge() {
  need_doc
  MERGE_REQ="${MERGE_REQ:-$(load MERGE_REQ)}"
  [ -z "$MERGE_REQ" ] && { echo "set MERGE_REQ=<merge request_id> (or run merge first)"; return 1; }

  hr "3a. merged list for $PRIMARY (should show $SECONDARY from $MERGE_REQ)"
  curl -s "$BASE/nfs/cid-unmerge/merged-list/$PRIMARY?primary_customer_id=$PRIMARY" "${AUTH[@]}" | jq .

  hr "3b. initiate unmerge (IMS, MANUAL)"
  RESP=$(curl -s -X POST "$BASE/nfs/cid-unmerge/initiate" "${AUTH[@]}" \
    -F "primary_customer_id=$PRIMARY" \
    -F "channel=IMS" \
    -F "auth_method=MANUAL" \
    -F "office_id=$OFFICE_ID" \
    -F "initiated_by=$MAKER" \
    -F "reason_code=WRONG_MERGE" \
    -F "reason_text=PM integration test" \
    -F "merged_list=[{\"original_merge_request_id\":\"$MERGE_REQ\",\"secondary_cid\":$SECONDARY}]")
  echo "$RESP" | jq .
  UNMERGE_REQ=$(echo "$RESP" | jq -r '.data.unmerge_request_id // empty')
  [ -z "$UNMERGE_REQ" ] && { echo "no unmerge_request_id — stop"; return 1; }
  save UNMERGE_REQ "$UNMERGE_REQ"
  echo "UNMERGE_REQ=$UNMERGE_REQ"
  sleep "$WAIT"

  hr "3c. data entry (UNMERGE_FORM) → PENDING_QC"
  curl -s -X PUT "$BASE/nfs/cid-unmerge/$UNMERGE_REQ/data-entry" "${AUTH[@]}" \
    -F "updated_by=$MAKER" \
    -F "office_id=$OFFICE_ID" \
    -F "file=@$DOC;type=application/pdf" \
    -F "document_type=UNMERGE_FORM" \
    -F "uploaded_by=$MAKER" | jq .
  sleep "$WAIT"

  hr "3d. QC FORWARD → PENDING_APPROVAL"
  curl -s -X POST "$BASE/nfs/cid/$UNMERGE_REQ/qc-review" "${AUTH[@]}" \
    -H "Content-Type: application/json" \
    -d "{\"decision\":\"FORWARD\",\"reviewed_by\":$QC_USER,\"remarks\":\"ok\"}" | jq .
  sleep "$WAIT"

  hr "3e. APPROVE → ExecuteUnmerge → NotifyPolicyManagement (UNMERGE_CUSTOMER_ID + restored policies)"
  curl -s -X POST "$BASE/nfs/cid-unmerge/$UNMERGE_REQ/approve" "${AUTH[@]}" \
    -H "Content-Type: application/json" \
    -d "{\"decision\":\"APPROVE\",\"approved_by\":$APPROVER,\"remarks\":\"approved\"}" | jq .

  echo; echo "Now run:  bash $0 verify"
}

# ══════════════════════════════════════════════════════════════════════════════
# 4 / 5. SIGNAL PM DIRECTLY — tests the PM handler without CRM.
#    Uses a fresh request_id each run (PM de-duplicates on request_id).
#    Make sure policy_mgmt.policy.customer_id for $POLICY is $SECONDARY before
#    pm-merge, and $PRIMARY before pm-unmerge.
# ══════════════════════════════════════════════════════════════════════════════
pm_signal() {
  local type="$1" payload="$2"
  local rid; rid="test-$(echo "$type" | tr 'A-Z_' 'a-z-')-$(date +%s)"
  hr "signal plw-$POLICY  customer-nfr-completed  $type  request_id=$rid"
  temporal workflow signal --namespace "$TEMPORAL_NS" \
    --workflow-id "plw-$POLICY" \
    --name customer-nfr-completed \
    --input "{\"customer_id\":$PRIMARY,\"request_id\":\"$rid\",\"request_type\":\"$type\",\"outcome\":\"APPROVED\",\"outcome_payload\":$payload,\"completed_at\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"}"
  save REQ "$rid"
  sleep "$WAIT"
  REQ="$rid" verify
}

pm_merge() {
  pm_signal MERGE_CUSTOMER_ID \
    "{\"primary_customer_id\":$PRIMARY,\"status\":\"COMPLETED\",\"merged_customers\":[{\"secondary_customer_id\":$SECONDARY,\"policies_moved\":[\"$POLICY\"]}]}"
}

pm_unmerge() {
  pm_signal UNMERGE_CUSTOMER_ID \
    "{\"primary_customer_id\":$PRIMARY,\"status\":\"COMPLETED\",\"restored_customers\":[{\"customer_id\":$SECONDARY,\"policies_restored\":[\"$POLICY\"]}]}"
}

case "${1:-}" in
  merge)      merge ;;
  verify)     verify ;;
  unmerge)    unmerge ;;
  pm-merge)   pm_merge ;;
  pm-unmerge) pm_unmerge ;;
  *) sed -n '2,27p' "$0" ;;
esac
