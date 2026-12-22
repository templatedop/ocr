-- ============================================================================
-- Why an approved NFS change (mobile / email / address) is not showing on the
-- policy details screen, and how to repair requests approved before the fix.
--
-- The approval updates CRM (customercoredb: customer_core.customer_contact /
-- customer_address). The policy details screen reads Policy Management's own
-- copy (policymgmtdb: policy_mgmt.policy_contact / policy_address), which only
-- changes when CRM's "customer-nfr-completed" Temporal signal reaches the
-- policy's plw-{policy_number} workflow and PM applies it.
--
-- Replace the /*...*/ placeholders before running.
-- ============================================================================


-- ============================================================================
-- PART A — run on customercoredb (CRM)
-- ============================================================================

-- A1. Find the customer (by name or by policy number).
SELECT cm.customer_id, cm.customer_number, cm.first_name, cm.last_name,
       cm.customer_status::text, m.policy_number, m.is_active AS mapping_active
FROM   customer_core.customer_master cm
LEFT   JOIN customer_core.policy_customer_mapping m ON m.customer_id = cm.customer_id
WHERE  cm.first_name ILIKE 'KAVIKA%' AND cm.last_name ILIKE 'KANOJIA%'
   OR  m.policy_number = /*POLICY_NUMBER*/ 'XXXX';

-- A2. The NFS requests the office completed for that customer.
SELECT sr.request_id, sr.ticket_number::text, sr.request_type::text, sr.auth_method::text,
       sr.status::text, sr.channel::text, sr.completed_at, sr.workflow_id,
       mc.new_mobile_number, ec.new_email,
       ad.address_type::text AS addr_type, ad.new_address_line1, ad.new_address_line2, ad.new_pincode::text
FROM   customer_core.service_request sr
LEFT   JOIN customer_core.mobile_change_detail  mc ON mc.request_id = sr.request_id
LEFT   JOIN customer_core.email_change_detail   ec ON ec.request_id = sr.request_id
LEFT   JOIN customer_core.address_change_detail ad ON ad.request_id = sr.request_id
WHERE  sr.customer_id = /*CUSTOMER_ID*/ 0
ORDER  BY sr.created_at DESC;

-- A3. What CRM holds now (this is what "Existing Policyholder Profile" shows).
SELECT contact_type::text, contact_value, is_primary, isactive, updated_at
FROM   customer_core.customer_contact
WHERE  customer_id = /*CUSTOMER_ID*/ 0
ORDER  BY contact_type::text;

SELECT address_type::text, address_line1, address_line2, city, district, state, pincode, isactive, upadated_at
FROM   customer_core.customer_address
WHERE  customer_id = /*CUSTOMER_ID*/ 0;

-- A4. Policies CRM will signal. NO ROWS here = CRM never tells PM (the NFS
--     worker now logs "has no active row in customer_core.policy_customer_mapping").
SELECT policy_number, customer_id, is_active, created_at
FROM   customer_core.policy_customer_mapping
WHERE  customer_id = /*CUSTOMER_ID*/ 0;


-- ============================================================================
-- PART B — run on policymgmtdb (Policy Management)
-- ============================================================================

-- B1. The policy. customer_id must equal CRM's customer_id (A1); workflow_id
--     NULL / not running in Temporal = the signal has nowhere to land.
SELECT policy_id, policy_number, customer_id, workflow_id, current_status::text, proposal_number
FROM   policy_mgmt.policy
WHERE  policy_number = /*POLICY_NUMBER*/ 'XXXX';

-- B2. PM's copy of the contacts (what the policy details screen shows).
--     Look for: no MOBILE / EMAIL row at all (only ALTERNATE_MOBILE / WORK_EMAIL),
--     lower/mixed-case contact_type ('mobile'), or customer_id NULL / different
--     from B1 — each of these made the old PM update match 0 rows.
SELECT contact_id, customer_id, contact_type::text, contact_value, is_primary, isactive, policy_number
FROM   policy_mgmt.policy_contact
WHERE  policy_number = /*POLICY_NUMBER*/ 'XXXX'
ORDER  BY contact_type::text, contact_id;

-- B3. PM's copy of the addresses (same checks, on address_type).
SELECT address_id, customer_id, address_type::text, address_line1, address_line2,
       city, district, state, pincode, isactive
FROM   policy_mgmt.policy_address
WHERE  policy_number = /*POLICY_NUMBER*/ 'XXXX';

-- B4. Did PM receive the change? One row per CRM request_id (A2) that reached the PLW.
--     No row       → the signal never arrived (A4 empty, or plw-* not running).
--     EMAIL_CHANGE → arrived but was dropped (payload key mismatch, fixed now).
--     MOBILE/ADDRESS row but B2/B3 unchanged → PM's update matched no row.
SELECT sl.received_at, sl.request_id, sl.status::text,
       sl.signal_payload->>'request_type'  AS request_type,
       sl.signal_payload->'outcome_payload' AS outcome_payload
FROM   policy_mgmt.policy_signal_log sl
JOIN   policy_mgmt.policy p ON p.policy_id = sl.policy_id
WHERE  p.policy_number = /*POLICY_NUMBER*/ 'XXXX'
  AND  sl.signal_channel = 'customer-nfr-completed'
ORDER  BY sl.received_at DESC;

-- B5. Column check — the PM fix (and the old code) write updated_at on both tables.
SELECT table_name, column_name, data_type, udt_name, is_nullable
FROM   information_schema.columns
WHERE  table_schema = 'policy_mgmt'
  AND  table_name IN ('policy_contact', 'policy_address')
ORDER  BY table_name, ordinal_position;


-- ============================================================================
-- PART C — repair requests approved before the fix
--
-- PM de-duplicates customer-nfr-completed on request_id, so re-sending an old
-- request does nothing. Instead: run C1 / C2 on customercoredb; each returns
-- one ready-made statement per (request, policy) in the "pm_sql" column. Copy
-- that column and run it on policymgmtdb. Same rules as the fixed PM handler:
-- case-insensitive type match, only the policy holder's policy, update the
-- existing row or insert one if the policy has none. Safe to re-run.
-- Drop the "sr.customer_id = ..." line to repair every completed request.
-- ============================================================================

-- C1. Mobile / email.
WITH req AS (
    SELECT sr.ticket_number::text AS ticket_number,
           sr.request_type::text  AS request_type,
           sr.customer_id,
           sr.completed_at,
           CASE sr.request_type::text WHEN 'MOBILE_CHANGE' THEN 'MOBILE' ELSE 'EMAIL' END AS contact_type,
           COALESCE(mc.new_mobile_number, ec.new_email) AS new_value
    FROM   customer_core.service_request sr
    LEFT   JOIN customer_core.mobile_change_detail mc ON mc.request_id = sr.request_id
    LEFT   JOIN customer_core.email_change_detail  ec ON ec.request_id = sr.request_id
    WHERE  sr.status::text = 'COMPLETED'
      AND  sr.request_type::text IN ('MOBILE_CHANGE', 'EMAIL_CHANGE')
      AND  sr.customer_id = /*CUSTOMER_ID*/ 0
)
SELECT format($f$-- %s %s customer %s -> policy %s (completed %s)
WITH upd AS (
    UPDATE policy_mgmt.policy_contact pc
       SET contact_value = %L, updated_at = NOW()
     WHERE pc.policy_number = %L
       AND UPPER(TRIM(pc.contact_type::text)) = %L
       AND COALESCE(pc.isactive, true)
       AND EXISTS (SELECT 1 FROM policy_mgmt.policy p
                    WHERE p.policy_number = pc.policy_number AND p.customer_id = %s)
    RETURNING 1)
INSERT INTO policy_mgmt.policy_contact
       (customer_id, proposal_number, contact_type, contact_value, is_primary, isactive, created_at, policy_number)
SELECT p.customer_id, p.proposal_number, %L, %L, true, true, NOW(), p.policy_number
  FROM policy_mgmt.policy p
 WHERE p.policy_number = %L AND p.customer_id = %s
   AND NOT EXISTS (SELECT 1 FROM upd)
   AND NOT EXISTS (SELECT 1 FROM policy_mgmt.policy_contact pc
                    WHERE pc.policy_number = p.policy_number
                      AND UPPER(TRIM(pc.contact_type::text)) = %L
                      AND COALESCE(pc.isactive, true));$f$,
       r.ticket_number, r.request_type, r.customer_id, m.policy_number, r.completed_at,
       r.new_value, m.policy_number, r.contact_type, r.customer_id,
       r.contact_type, r.new_value, m.policy_number, r.customer_id,
       r.contact_type) AS pm_sql
FROM   req r
JOIN   customer_core.policy_customer_mapping m ON m.customer_id = r.customer_id AND m.is_active
WHERE  r.new_value IS NOT NULL
ORDER  BY r.completed_at, m.policy_number;

-- C2. Address.
WITH req AS (
    SELECT sr.ticket_number::text AS ticket_number,
           sr.customer_id,
           sr.completed_at,
           UPPER(ad.address_type::text) AS address_type,
           ad.new_address_line1, ad.new_address_line2,
           ad.new_city, ad.new_district, ad.new_state,
           ad.new_pincode::text AS new_pincode
    FROM   customer_core.service_request sr
    JOIN   customer_core.address_change_detail ad ON ad.request_id = sr.request_id
    WHERE  sr.status::text = 'COMPLETED'
      AND  sr.request_type::text = 'ADDRESS_CHANGE'
      AND  ad.new_address_line1 <> 'PENDING_AADHAAR_VERIFICATION'
      AND  sr.customer_id = /*CUSTOMER_ID*/ 0
)
SELECT format($f$-- %s ADDRESS_CHANGE (%s) customer %s -> policy %s (completed %s)
WITH upd AS (
    UPDATE policy_mgmt.policy_address pa
       SET address_line1 = %L, address_line2 = %L, city = %L, district = %L,
           state = %L, pincode = %L::int, updated_at = NOW()
     WHERE pa.policy_number = %L
       AND UPPER(TRIM(pa.address_type::text)) = %L
       AND COALESCE(pa.isactive, true)
       AND EXISTS (SELECT 1 FROM policy_mgmt.policy p
                    WHERE p.policy_number = pa.policy_number AND p.customer_id = %s)
    RETURNING 1)
INSERT INTO policy_mgmt.policy_address
       (customer_id, proposal_number, address_type, address_line1, address_line2,
        district, city, state, pincode, country, version_id, isactive, created_at, policy_number)
SELECT p.customer_id, p.proposal_number, %L, %L, %L, %L, %L, %L, %L::int,
       'INDIA', 1, true, NOW(), p.policy_number
  FROM policy_mgmt.policy p
 WHERE p.policy_number = %L AND p.customer_id = %s
   AND NOT EXISTS (SELECT 1 FROM upd)
   AND NOT EXISTS (SELECT 1 FROM policy_mgmt.policy_address pa
                    WHERE pa.policy_number = p.policy_number
                      AND UPPER(TRIM(pa.address_type::text)) = %L
                      AND COALESCE(pa.isactive, true));$f$,
       r.ticket_number, r.address_type, r.customer_id, m.policy_number, r.completed_at,
       r.new_address_line1, r.new_address_line2, r.new_city, r.new_district,
       r.new_state, r.new_pincode, m.policy_number, r.address_type, r.customer_id,
       r.address_type, r.new_address_line1, r.new_address_line2, r.new_district,
       r.new_city, r.new_state, r.new_pincode, m.policy_number, r.customer_id,
       r.address_type) AS pm_sql
FROM   req r
JOIN   customer_core.policy_customer_mapping m ON m.customer_id = r.customer_id AND m.is_active
ORDER  BY r.completed_at, m.policy_number;
