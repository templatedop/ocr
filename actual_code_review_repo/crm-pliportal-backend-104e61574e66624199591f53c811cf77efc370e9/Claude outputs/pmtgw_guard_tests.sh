#!/usr/bin/env bash
# =============================================================================
# PMTGW guard tests — authorize / no-downgrade / refund guard / refund stream
#
#   UAT / SIT / TEST ONLY. NEVER RUN AGAINST PRODUCTION.
#
# Usage:
#   1. Edit the CONFIG block below.
#   2. ./pmtgw_guard_tests.sh sql        -> writes 01_setup.sql, 03_verify.sql,
#                                           04_cleanup.sql for this run
#   3. Run 01_setup.sql in the UAT DB (DBeaver / psql).
#   4. ./pmtgw_guard_tests.sh run        -> fires the curls (waits for async
#                                           authorize workflows)
#   5. Run 03_verify.sql — every row must show PASS.
#   6. Run 04_cleanup.sql.
#
# Test rows use app_params = '{}', so any authorize that IS claimed stops at
# "AuthorizeItemsInvalid" before calling beimscollections — no real collection
# is booked. A claim is detected by authorize_claimed_at becoming non-NULL.
# =============================================================================
set -euo pipefail

# ----------------------------- CONFIG ----------------------------------------
BASE="${BASE:-http://localhost:8080/becrmpliportal/v1}"   # service base URL incl. /v1
TOKEN="${TOKEN:-PASTE_UAT_BEARER_TOKEN}"                  # for non-public routes
SECRET="${SECRET:-PASTE_pmtgw.callback.sharedsecret}"     # from configs/config.<env>.yaml
APP_ID="${APP_ID:-26}"                                    # pmtgw.applicationid of the env
RUN="${RUN:-$(cat .pmtgw_run 2>/dev/null || date +%H%M%S)}"  # unique per run (Temporal workflow IDs)
WAIT="${WAIT:-15}"                                        # seconds for async authorize workflows
# -----------------------------------------------------------------------------

echo "$RUN" > .pmtgw_run
T() { echo "GT${RUN}-$1"; }        # transaction_id for case
I() { echo "GI${RUN}-$1"; }        # indent_id for case

write_sql() {
cat > 01_setup.sql <<SQL
-- PMTGW guard tests — setup (run $RUN). UAT ONLY.
INSERT INTO customer_core.payment_transaction
  (application_id, transaction_id, indent_id, transaction_note, facility_id, user_id,
   product_id, platform, gateway, payment_channel, payment_mode, app_params,
   indent_amount, indent_status, final_status,
   authorize_status, authorize_success, authorized_at,
   service_rendered_status, service_rendered_state, is_refund_eligible, service_rendered_at)
VALUES
-- case  txn          indent       ...                                                          final      auth_status   auth_ok auth_at                    rendered rend_state      refund  rendered_at
 ($APP_ID,'$(T C01)','$(I C01)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','PENDING', NULL,      FALSE,NULL,                    NULL,NULL,          NULL,NULL),
 ($APP_ID,'$(T C02)','$(I C02)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','SUCCESS', 'DONE',    TRUE, '2026-01-01 00:00+05:30',TRUE,'RENDERED',    FALSE,NOW()),
 ($APP_ID,'$(T C03)','$(I C03)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','SUCCESS', 'DONE',    TRUE, '2026-01-01 00:00+05:30',TRUE,'RENDERED',    FALSE,NOW()),
 ($APP_ID,'$(T C04)','$(I C04)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','FAILED',  NULL,      FALSE,NULL,                    NULL,NULL,          NULL,NULL),
 ($APP_ID,'$(T C05)','$(I C05)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','FAILED',  NULL,      FALSE,NULL,                    NULL,NULL,          NULL,NULL),
 ($APP_ID,'$(T C06)','$(I C06)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','SUCCESS', 'DONE',    TRUE, '2026-01-01 00:00+05:30',TRUE,'RENDERED',    FALSE,NOW()),
 ($APP_ID,'$(T C07)','$(I C07)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','PENDING', NULL,      FALSE,NULL,                    NULL,NULL,          NULL,NULL),
 ($APP_ID,'$(T C08)','$(I C08)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','PENDING', NULL,      FALSE,NULL,                    NULL,NULL,          NULL,NULL),
 ($APP_ID,'$(T C09)','$(I C09)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','SUCCESS', 'FAILED',  FALSE,NULL,                    NULL,NULL,          TRUE,NULL),
 ($APP_ID,'$(T C10)','$(I C10)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','SUCCESS', 'FAILED',  FALSE,NULL,                    TRUE,'RENDERED',    FALSE,NOW()),
 ($APP_ID,'$(T C11)','$(I C11)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','PENDING', NULL,      FALSE,NULL,                    FALSE,'NOT_RENDERED',TRUE,NOW()),
 ($APP_ID,'$(T C12)','$(I C12)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','PENDING', NULL,      FALSE,NULL,                    NULL,NULL,          NULL,NULL),
 ($APP_ID,'$(T C13)','$(I C13)','guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'CREATED','FAILED',  NULL,      FALSE,NULL,                    FALSE,'NOT_RENDERED',TRUE,NOW()),
 ($APP_ID,'$(T C14)',NULL,      'guard test','TEST','tester','TEST','WEB','SBIEPAY','UPI','UPI','{}',10,'FAILED', 'PENDING', NULL,      FALSE,NULL,                    FALSE,'NOT_RENDERED',TRUE,NOW());

-- Guard 1 (ClaimAuthorize final_status = SUCCESS), checked directly in SQL:
-- the claim's WHERE run against the PENDING C07 row must match 0 rows.
SELECT COUNT(*) AS c07_claimable_must_be_0
FROM customer_core.payment_transaction
WHERE transaction_id = '$(T C07)' AND indent_id = '$(I C07)'
  AND final_status = 'SUCCESS'
  AND service_rendered_status IS NOT FALSE AND is_refund_eligible IS NOT TRUE
  AND authorize_success = FALSE;
SQL

cat > 03_verify.sql <<SQL
-- PMTGW guard tests — verify (run $RUN). Every row must show PASS.
WITH r AS (
  SELECT right(transaction_id, 3) AS c, *
  FROM customer_core.payment_transaction
  WHERE transaction_id LIKE 'GT${RUN}-%'
)
SELECT c AS case_id, test, final_status, authorize_status,
       (authorize_claimed_at IS NOT NULL) AS claimed,
       CASE WHEN ok THEN 'PASS' ELSE 'FAIL' END AS result
FROM (
  SELECT c, final_status, authorize_status, authorize_claimed_at,
    CASE c
      WHEN 'C01' THEN 'PENDING + SUCCESS callback -> SUCCESS, authorize claimed'
      WHEN 'C02' THEN 'SUCCESS + FAILED callback -> stays SUCCESS'
      WHEN 'C03' THEN 'SUCCESS + PENDING callback -> stays SUCCESS'
      WHEN 'C04' THEN 'FAILED + PENDING callback -> stays FAILED'
      WHEN 'C05' THEN 'FAILED + SUCCESS callback -> SUCCESS, authorize claimed'
      WHEN 'C06' THEN 'redelivered SUCCESS -> re-ACK, no new authorize'
      WHEN 'C07' THEN 'PENDING + status-check -> never authorized'
      WHEN 'C08' THEN 'PENDING armed NOT_RENDERED, then SUCCESS -> SUCCESS, NOT authorized'
      WHEN 'C09' THEN 'SUCCESS unauthorized, is_refund_eligible -> status-check does NOT authorize'
      WHEN 'C10' THEN 'SUCCESS unauthorized, RENDERED -> status-check DOES authorize'
      WHEN 'C11' THEN 'stream: PENDING armed (acked during run)'
      WHEN 'C12' THEN 'stream: untouched PENDING (see script output)'
      WHEN 'C13' THEN 'stream: FAILED armed (see script output)'
      WHEN 'C14' THEN 'stream: create-failed, no indent (see script output)'
    END AS test,
    CASE c
      WHEN 'C01' THEN final_status='SUCCESS' AND authorize_claimed_at IS NOT NULL
      WHEN 'C02' THEN final_status='SUCCESS' AND authorize_status='DONE'
      WHEN 'C03' THEN final_status='SUCCESS' AND authorize_status='DONE'
      WHEN 'C04' THEN final_status='FAILED'
      WHEN 'C05' THEN final_status='SUCCESS' AND authorize_claimed_at IS NOT NULL
      WHEN 'C06' THEN final_status='SUCCESS' AND authorize_claimed_at IS NULL
                      AND authorized_at = '2026-01-01 00:00+05:30' AND callback_ack_time IS NOT NULL
      -- live PMTGW may answer FAILED for a fake indent; either way it must not be SUCCESS nor claimed
      WHEN 'C07' THEN final_status IN ('PENDING','FAILED') AND authorize_claimed_at IS NULL AND authorize_status IS NULL
      WHEN 'C08' THEN final_status='SUCCESS' AND authorize_claimed_at IS NULL
                      AND service_rendered_status = FALSE
      WHEN 'C09' THEN authorize_claimed_at IS NULL AND authorize_status='FAILED'
      WHEN 'C10' THEN authorize_claimed_at IS NOT NULL
      WHEN 'C11' THEN streamed_to_pg_at IS NOT NULL
      ELSE TRUE
    END AS ok
  FROM r
) x
ORDER BY c;
SQL

cat > 04_cleanup.sql <<SQL
-- PMTGW guard tests — cleanup (run $RUN).
DELETE FROM customer_core.payment_gateway_api_log WHERE transaction_id LIKE 'GT${RUN}-%';
DELETE FROM customer_core.payment_transaction    WHERE transaction_id LIKE 'GT${RUN}-%';
SQL
echo "Run $RUN: wrote 01_setup.sql, 03_verify.sql, 04_cleanup.sql"
}

# ----------------------------- curl helpers ----------------------------------
callback() {   # $1 case  $2 final_status
  echo "--- $1 callback final_status=$2"
  curl -sS -X POST "$BASE/payment/callback" \
    -H "Content-Type: application/json" \
    -H "X-Shared-Secret: $SECRET" \
    -d "{\"application_id\":$APP_ID,\"transaction_id\":\"$(T "$1")\",\"indent_id\":\"$(I "$1")\",
         \"final_status\":\"$2\",\"status_description\":\"guard test $2\",
         \"transaction_processed_amount\":\"10.00\",\"rrn\":\"TEST$1\",\"bank_transaction_id\":\"BT$1\"}"
  echo
}
status_check() {   # $1 case
  echo "--- $1 status-check"
  curl -sS -X POST "$BASE/payment/sbiepay-status-check" \
    -H "Content-Type: application/json" -H "Authorization: Bearer $TOKEN" \
    -d "{\"transaction_id\":\"$(T "$1")\",\"indent_id\":\"$(I "$1")\"}"
  echo
}
service_rendered() {   # $1 case  $2 state
  echo "--- $1 service-rendered $2"
  curl -sS -X POST "$BASE/payment/service-rendered" \
    -H "Content-Type: application/json" -H "Authorization: Bearer $TOKEN" \
    -d "{\"transaction_id\":\"$(T "$1")\",\"indent_id\":\"$(I "$1")\",\"service_rendered_state\":\"$2\",\"remarks\":\"guard test\"}"
  echo
}
stream() {
  curl -sS -X POST "$BASE/payment/refund-stream" \
    -H "Content-Type: application/json" -H "Authorization: Bearer $TOKEN" \
    -d '{"limit":1000}'
}
stream_ack() {   # $1 case
  echo "--- $1 refund-stream-ack"
  curl -sS -X POST "$BASE/payment/refund-stream-ack" \
    -H "Content-Type: application/json" -H "Authorization: Bearer $TOKEN" \
    -d "{\"transaction_id\":\"$(T "$1")\",\"indent_id\":\"$(I "$1")\"}"
  echo
}
in_stream() {   # $1 case -> prints yes/no
  if grep -q "$(T "$1")" <<<"$STREAM"; then echo yes; else echo no; fi
}
expect() {   # $1 label  $2 actual  $3 expected
  if [[ "$2" == "$3" ]]; then echo "PASS  $1 (in stream: $2)"; else echo "FAIL  $1 (in stream: $2, expected $3)"; fi
}

run_tests() {
  echo "Run $RUN against $BASE"

  # Guard 4 — no going backwards (callback path)
  callback C01 SUCCESS     # PENDING -> SUCCESS        (allowed, starts authorize)
  callback C02 FAILED      # SUCCESS -> FAILED         (refused)
  callback C03 PENDING     # SUCCESS -> PENDING        (refused)
  callback C04 PENDING     # FAILED  -> PENDING        (refused)
  callback C05 SUCCESS     # FAILED  -> SUCCESS        (allowed, starts authorize)
  callback C06 SUCCESS     # SUCCESS -> SUCCESS        (re-ACK, authorize already DONE)

  # Guard 1/2 — PENDING never authorized (status-check path; live PMTGW call
  # for a fake indent fails or says PENDING -> handler answers from DB row)
  status_check C07

  # Guard 3 — refund armed is never authorized
  service_rendered C08 NOT_RENDERED
  callback C08 SUCCESS     # becomes SUCCESS but must NOT be claimed
  status_check C08         # settled SUCCESS -> ensureAuthorized -> claim refused
  status_check C09         # is_refund_eligible = TRUE -> claim refused
  status_check C10         # RENDERED (TRUE) -> claim allowed

  # Change 5 — refund stream
  STREAM="$(stream)"
  echo "--- refund-stream checks"
  expect "C11 PENDING armed is streamed"            "$(in_stream C11)" yes
  expect "C12 untouched PENDING not streamed"       "$(in_stream C12)" no
  expect "C13 FAILED armed not streamed"            "$(in_stream C13)" no
  # C14 has no indent_id, so match on transaction_id only (same helper).
  # EXPECTED 'yes' until the indent_id IS NOT NULL stream fix is applied,
  # 'no' after it. 'yes' here is the known open issue, not a regression.
  expect "C14 create-failed (no indent) not streamed" "$(in_stream C14)" no
  expect "C08 SUCCESS armed is streamed"            "$(in_stream C08)" yes

  stream_ack C11
  STREAM="$(stream)"
  expect "C11 not returned after ack"               "$(in_stream C11)" no

  echo "Waiting ${WAIT}s for async authorize workflows..."
  sleep "$WAIT"
  echo "Now run 03_verify.sql — every row must show PASS."
}

case "${1:-}" in
  sql) write_sql ;;
  run) run_tests ;;
  *)   echo "usage: $0 sql | run"; exit 1 ;;
esac
