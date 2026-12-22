-- =====================================================================================
-- CID merge re-tag scripts (corrected)  -- review before running; nothing here has been executed
-- Every data-changing run: BEGIN; <script>; check counts; then COMMIT (or ROLLBACK).
-- =====================================================================================


-- =====================================================================================
-- PART 1: policymgmtdb -- 13 policies whose merge failed (11 active + 2 inactive lapse)
-- Expected: updated_policy_rows = 13 (all 13 are not MATURED/SURRENDERED)
-- =====================================================================================
BEGIN;

WITH pairs (primary_cid, secondary_cid, policy_number) AS (
    VALUES
        (75799851::bigint, 76087269::bigint, '0000005732228'),
        (68316282::bigint, 68316401::bigint, '0000002247391'),
        (68316282::bigint, 68427279::bigint, '0000002297513'),
        (95448486::bigint, 74417388::bigint, '0000004996321'),
        (95448486::bigint, 77709792::bigint, '0000006463011'),
        (27258095::bigint, 75871592::bigint, '0000005635036'),
        (27258095::bigint, 91006711::bigint, '0000012194450'),
        (27258095::bigint, 94390598::bigint, '0000013858582'),
        (62997358::bigint, 61561076::bigint, '0000005045617'),
        (62997358::bigint, 61561076::bigint, '0000005045618'),
        (62997358::bigint, 61561076::bigint, '0000005045619'),
        (76171156::bigint, 65138981::bigint, '0000001951690'),  -- inactive_lapse
        (77763955::bigint, 61137109::bigint, '0000000228861')   -- inactive_lapse
),
target_policies AS (
    SELECT DISTINCT pr.primary_cid, pr.secondary_cid, p.policy_number, p.proposal_number
    FROM pairs pr
    JOIN policy_mgmt.policy p ON p.policy_number = pr.policy_number
    WHERE COALESCE(p.current_status::text, '') NOT IN ('MATURED', 'SURRENDERED')
),
upd_policy AS (
    UPDATE policy_mgmt.policy p
    SET customer_id = tp.primary_cid, updated_at = NOW()
    FROM target_policies tp
    WHERE p.policy_number = tp.policy_number
      AND p.customer_id = tp.secondary_cid
    RETURNING p.policy_number
),
target_addr AS (
    SELECT pa.address_id AS id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_address pa ON pa.policy_number = tp.policy_number
    WHERE pa.customer_id = tp.secondary_cid
    UNION
    SELECT pa.address_id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_address pa ON pa.proposal_number = tp.proposal_number
    WHERE tp.proposal_number IS NOT NULL
      AND NULLIF(TRIM(pa.policy_number), '') IS NULL
      AND pa.customer_id = tp.secondary_cid
),
upd_addr AS (
    UPDATE policy_mgmt.policy_address pa
    SET customer_id = ta.primary_cid, updated_at = NOW()
    FROM target_addr ta
    WHERE pa.address_id = ta.id
    RETURNING 1
),
target_contact AS (
    SELECT pc.contact_id AS id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_contact pc ON pc.policy_number = tp.policy_number
    WHERE pc.customer_id = tp.secondary_cid
    UNION
    SELECT pc.contact_id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_contact pc ON pc.proposal_number = tp.proposal_number
    WHERE tp.proposal_number IS NOT NULL
      AND NULLIF(TRIM(pc.policy_number), '') IS NULL
      AND pc.customer_id = tp.secondary_cid
),
upd_contact AS (
    UPDATE policy_mgmt.policy_contact pc
    SET customer_id = tc.primary_cid, updated_at = NOW()
    FROM target_contact tc
    WHERE pc.contact_id = tc.id
    RETURNING 1
)
SELECT
    (SELECT COUNT(*) FROM upd_policy)  AS updated_policy_rows,
    (SELECT COUNT(*) FROM upd_addr)    AS updated_address_rows,
    (SELECT COUNT(*) FROM upd_contact) AS updated_contact_rows;

-- check the counts, then:  COMMIT;   (or ROLLBACK;)


-- -------------------------------------------------------------------------------------
-- PART 1 VERIFY (policymgmtdb) -- must return 0 rows
-- -------------------------------------------------------------------------------------
WITH v(secondary_cid, policy_number) AS (
    VALUES
        (76087269::bigint,'0000005732228'),(68316401::bigint,'0000002247391'),
        (68427279::bigint,'0000002297513'),(74417388::bigint,'0000004996321'),
        (77709792::bigint,'0000006463011'),(75871592::bigint,'0000005635036'),
        (91006711::bigint,'0000012194450'),(94390598::bigint,'0000013858582'),
        (61561076::bigint,'0000005045617'),(61561076::bigint,'0000005045618'),
        (61561076::bigint,'0000005045619'),(65138981::bigint,'0000001951690'),
        (61137109::bigint,'0000000228861')
)
SELECT 'policy' AS tbl, p.policy_number, p.customer_id AS still_on_secondary_cid
FROM policy_mgmt.policy p
JOIN v ON v.policy_number = p.policy_number AND p.customer_id = v.secondary_cid
UNION ALL
SELECT 'address', a.policy_number, a.customer_id
FROM policy_mgmt.policy_address a
JOIN v ON v.policy_number = a.policy_number AND a.customer_id = v.secondary_cid
UNION ALL
SELECT 'contact', c.policy_number, c.customer_id
FROM policy_mgmt.policy_contact c
JOIN v ON v.policy_number = c.policy_number AND c.customer_id = v.secondary_cid
UNION ALL
-- rows matched only through proposal_number (blank policy_number)
SELECT 'address(by proposal)', p.policy_number, a.customer_id
FROM policy_mgmt.policy p
JOIN v ON v.policy_number = p.policy_number
JOIN policy_mgmt.policy_address a ON a.proposal_number = p.proposal_number
 AND NULLIF(TRIM(a.policy_number), '') IS NULL AND a.customer_id = v.secondary_cid
UNION ALL
SELECT 'contact(by proposal)', p.policy_number, c.customer_id
FROM policy_mgmt.policy p
JOIN v ON v.policy_number = p.policy_number
JOIN policy_mgmt.policy_contact c ON c.proposal_number = p.proposal_number
 AND NULLIF(TRIM(c.policy_number), '') IS NULL AND c.customer_id = v.secondary_cid;



-- =====================================================================================
-- PART 2: bulk fix, 4 merge dates (3 + 61 + 233 + 712 = 1009 policies)
--
-- ORDER OF EXECUTION (changed):
--   Step 0  customercoredb  pre-checks
--   Step 1  customercoredb  generate policymgmt scripts (all dates / all 12-01 batches FIRST)
--   Step 3  policymgmtdb    run every generated script, confirm the three counts
--   Step 2  customercoredb  update policy_customer_mapping + customer_merge_history
--   Step 4  customercoredb  verify
--   Step 5  both            cross-database check
-- Step 2 comes AFTER Step 3 so a failed policymgmt run never leaves the mapping saying "moved".
-- Step 1 reads the mapping while customer_id is still the SOURCE cid, so run all Step 1
-- batches before Step 2.
--
-- Date handling: DATE(h.merged_at) depends on the session time zone if merged_at is timestamptz.
-- Run Step 0/1/2/4/5 with the same zone, e.g.  SET TIME ZONE 'Asia/Kolkata';  (use the zone
-- the dates 2026-11-27 / 11-30 / 12-01 / 12-02 were counted in)
-- =====================================================================================


-- -------------------------------------------------------------------------------------
-- STEP 0 (customercoredb) -- pre-checks, all must return 0 rows
-- -------------------------------------------------------------------------------------
-- 0a. Chained merges: a source that is also a target in range (one-hop update would stop at the middle cid)
SELECT h1.merge_id AS first_merge, h2.merge_id AS second_merge, h1.target_customer_id AS middle_cid
FROM customer_core.customer_merge_history h1
JOIN customer_core.customer_merge_history h2 ON h2.source_customer_id = h1.target_customer_id
WHERE COALESCE(h1.restored,false) = false AND COALESCE(h2.restored,false) = false
  AND DATE(h1.merged_at) IN ('2026-11-27','2026-11-30','2026-12-01','2026-12-02')
  AND DATE(h2.merged_at) IN ('2026-11-27','2026-11-30','2026-12-01','2026-12-02');

-- 0b. Primary-key clash: policy already mapped under the target cid (Step 2 would fail)
SELECT s.policy_number, s.customer_id AS source_cid, t.customer_id AS target_cid
FROM customer_core.customer_merge_history h
JOIN customer_core.policy_customer_mapping s ON s.customer_id = h.source_customer_id
JOIN customer_core.policy_customer_mapping t ON t.policy_number = s.policy_number
                                            AND t.customer_id = h.target_customer_id
WHERE COALESCE(h.restored,false) = false
  AND DATE(h.merged_at) IN ('2026-11-27','2026-11-30','2026-12-01','2026-12-02');

-- 0c. Same source merged more than once (Step 2 join would be ambiguous)
SELECT source_customer_id, COUNT(*)
FROM customer_core.customer_merge_history
WHERE COALESCE(restored,false) = false
  AND DATE(merged_at) IN ('2026-11-27','2026-11-30','2026-12-01','2026-12-02')
GROUP BY source_customer_id HAVING COUNT(*) > 1;


-- -------------------------------------------------------------------------------------
-- STEP 1 (customercoredb) -- generate the policymgmtdb script. One date at a time.
-- Dates: 2026-11-27 -> 3 rows | 2026-12-02 -> 61 | 2026-11-30 -> 233 | 2026-12-01 -> 712
-- For 2026-12-01: uncomment LIMIT 300 OFFSET 0 and run 3 times (OFFSET 0, 300, 600).
-- DBeaver: right-click the result cell -> View/Edit Value -> Ctrl+A, Ctrl+C (avoid truncation).
-- The generated script is wrapped in BEGIN ... (you COMMIT after checking counts).
-- -------------------------------------------------------------------------------------
WITH batch AS (
    SELECT DISTINCT
        h.target_customer_id AS primary_cid,
        h.source_customer_id AS secondary_cid,
        pcm.policy_number,
        h.merged_at,
        h.merge_id
    FROM customer_core.customer_merge_history h
    JOIN customer_core.policy_customer_mapping pcm
      ON pcm.customer_id = h.source_customer_id
    WHERE COALESCE(h.restored, false) = false
      AND DATE(h.merged_at) = '2026-11-27'   -- change per date: 2026-11-27 | 2026-12-02 | 2026-11-30 | 2026-12-01
    ORDER BY h.merged_at DESC, h.merge_id DESC, pcm.policy_number
    -- For 2026-12-01 (712 rows), uncomment and run 3 times (OFFSET 0, then 300, then 600):
    -- LIMIT 300 OFFSET 0
)
SELECT
    E'BEGIN;\nWITH pairs (primary_cid, secondary_cid, policy_number) AS (\n    VALUES\n'
    || STRING_AGG(
           format('        (%s::bigint, %s::bigint, %L)',
                  primary_cid, secondary_cid, policy_number),
           E',\n'
       )
    || $sql$
),
target_policies AS (
    SELECT DISTINCT
        pr.primary_cid,
        pr.secondary_cid,
        p.policy_number,
        p.proposal_number
    FROM pairs pr
    JOIN policy_mgmt.policy p
      ON p.policy_number = pr.policy_number
    -- Same rule as Part 1. If you change it here, change it in Step 2 too (mapping must match policy db):
    -- WHERE COALESCE(p.current_status::text, '') NOT IN ('MATURED', 'SURRENDERED')
),
upd_policy AS (
    UPDATE policy_mgmt.policy p
    SET customer_id = tp.primary_cid,
        updated_at  = NOW()
    FROM target_policies tp
    WHERE p.policy_number = tp.policy_number
      AND p.customer_id   = tp.secondary_cid
    RETURNING p.policy_number
),
target_addr AS (
    SELECT pa.address_id AS id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_address pa ON pa.policy_number = tp.policy_number
    WHERE pa.customer_id = tp.secondary_cid
    UNION
    SELECT pa.address_id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_address pa ON pa.proposal_number = tp.proposal_number
    WHERE tp.proposal_number IS NOT NULL
      AND NULLIF(TRIM(pa.policy_number), '') IS NULL
      AND pa.customer_id = tp.secondary_cid
),
upd_addr AS (
    UPDATE policy_mgmt.policy_address pa
    SET customer_id = ta.primary_cid,
        updated_at  = NOW()
    FROM target_addr ta
    WHERE pa.address_id = ta.id
    RETURNING 1
),
target_contact AS (
    SELECT pc.contact_id AS id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_contact pc ON pc.policy_number = tp.policy_number
    WHERE pc.customer_id = tp.secondary_cid
    UNION
    SELECT pc.contact_id, tp.primary_cid
    FROM target_policies tp
    JOIN policy_mgmt.policy_contact pc ON pc.proposal_number = tp.proposal_number
    WHERE tp.proposal_number IS NOT NULL
      AND NULLIF(TRIM(pc.policy_number), '') IS NULL
      AND pc.customer_id = tp.secondary_cid
),
upd_contact AS (
    UPDATE policy_mgmt.policy_contact pc
    SET customer_id = tc.primary_cid,
        updated_at  = NOW()
    FROM target_contact tc
    WHERE pc.contact_id = tc.id
    RETURNING 1
)
SELECT
    (SELECT COUNT(*) FROM upd_policy)  AS updated_policy_rows,
    (SELECT COUNT(*) FROM upd_addr)    AS updated_address_rows,
    (SELECT COUNT(*) FROM upd_contact) AS updated_contact_rows;
-- check updated_policy_rows = number of VALUES rows above (minus any MATURED/SURRENDERED), then COMMIT;$sql$
    AS run_this_in_prod_policymgmtdb
FROM batch;


-- -------------------------------------------------------------------------------------
-- STEP 3 (policymgmtdb) -- run each saved script from Step 1, COMMIT after checking counts.
-- Expected updated_policy_rows per date: 3 | 61 | 233 | 712 (3 batches for 12-01)
-- -------------------------------------------------------------------------------------


-- -------------------------------------------------------------------------------------
-- STEP 2 (customercoredb) -- ONLY after Step 3 is committed and verified. Once per date.
-- BEGIN; <this>; check; COMMIT;
-- Expected crm_policies_updated: 2026-11-27 -> 3 | 2026-12-02 -> 61 | 2026-11-30 -> 233 | 2026-12-01 -> 712
-- -------------------------------------------------------------------------------------
WITH moved AS (
    UPDATE customer_core.policy_customer_mapping pcm
    SET old_customer_id = pcm.customer_id,
        customer_id     = h.target_customer_id,
        updated_at      = NOW()
    FROM customer_core.customer_merge_history h
    WHERE COALESCE(h.restored, false) = false
      AND DATE(h.merged_at) = '2026-11-27'   -- change per date: 2026-11-27 | 2026-12-02 | 2026-11-30 | 2026-12-01
      AND pcm.customer_id = h.source_customer_id
    RETURNING h.merge_id, pcm.policy_number
),
agg AS (
    SELECT merge_id, ARRAY_AGG(policy_number ORDER BY policy_number) AS extra_policies
    FROM moved
    GROUP BY merge_id
),
upd_history AS (
    UPDATE customer_core.customer_merge_history h
    SET policies_moved = (
        SELECT COALESCE(jsonb_agg(DISTINCT val ORDER BY val), '[]'::jsonb)
        FROM (
            SELECT jsonb_array_elements_text(
                CASE
                    WHEN NULLIF(h.policies_moved::text, '') IS NULL THEN '[]'::jsonb
                    WHEN jsonb_typeof(NULLIF(h.policies_moved::text, '')::jsonb) = 'array'
                        THEN NULLIF(h.policies_moved::text, '')::jsonb
                    ELSE '[]'::jsonb
                END
            ) AS val
            UNION ALL
            SELECT UNNEST(a.extra_policies) AS val
        ) s
    )
    FROM agg a
    WHERE h.merge_id = a.merge_id
    RETURNING h.merge_id
)
SELECT
    (SELECT COUNT(*) FROM moved)       AS crm_policies_updated,
    (SELECT COUNT(*) FROM upd_history) AS crm_merge_history_rows_updated;


-- -------------------------------------------------------------------------------------
-- STEP 4 (customercoredb) -- after all 4 dates. Expected: 0 rows.
-- Any row listed is an unrestored merge, on that date, whose source cid still owns policies.
-- -------------------------------------------------------------------------------------
SELECT DATE(h.merged_at) AS merge_date,
       COUNT(*)          AS remaining_needs_update
FROM customer_core.customer_merge_history h
JOIN customer_core.policy_customer_mapping pcm
  ON pcm.customer_id = h.source_customer_id
WHERE COALESCE(h.restored, false) = false
GROUP BY DATE(h.merged_at)
ORDER BY merge_date DESC;


-- -------------------------------------------------------------------------------------
-- STEP 5a (customercoredb) -- generate a cross-database check from the mapping
-- (run after Step 2; one date at a time or use the IN list for all four)
-- -------------------------------------------------------------------------------------
SELECT
    E'WITH v(policy_number, primary_cid, secondary_cid) AS (\n    VALUES\n'
    || STRING_AGG(format('        (%L, %s::bigint, %s::bigint)',
                         pcm.policy_number, h.target_customer_id, h.source_customer_id), E',\n')
    || $sql$
)
SELECT 'policy' AS tbl, p.policy_number, p.customer_id, p.current_status::text AS status
FROM policy_mgmt.policy p JOIN v ON v.policy_number = p.policy_number
WHERE p.customer_id <> v.primary_cid
UNION ALL
SELECT 'address', a.policy_number, a.customer_id, NULL
FROM policy_mgmt.policy_address a JOIN v ON v.policy_number = a.policy_number
WHERE a.customer_id = v.secondary_cid
UNION ALL
SELECT 'contact', c.policy_number, c.customer_id, NULL
FROM policy_mgmt.policy_contact c JOIN v ON v.policy_number = c.policy_number
WHERE c.customer_id = v.secondary_cid;$sql$ AS run_this_in_policymgmtdb_to_verify
FROM customer_core.customer_merge_history h
JOIN customer_core.policy_customer_mapping pcm
  ON pcm.customer_id = h.target_customer_id AND pcm.old_customer_id = h.source_customer_id
WHERE COALESCE(h.restored, false) = false
  AND DATE(h.merged_at) IN ('2026-11-27','2026-11-30','2026-12-01','2026-12-02');
-- STEP 5b: run the generated script in policymgmtdb -> expect 0 rows
--          (any MATURED/SURRENDERED policy skipped on purpose will appear with its status; that is expected)
