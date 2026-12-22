-- ============================================================================
-- Migration: 051_rename_enums_to_pli_customer.sql   (SPLIT VERSION)
-- Description: Renames enum types to 'pli_customer_*', re-points columns that
--              are still on legacy/duplicate types, widens two audit-log
--              columns, then drops legacy types that are no longer used.
--
-- WHY THIS VERSION
--   The original file did everything inside ONE DO $$ block = ONE transaction,
--   so every big-table rewrite held its ACCESS EXCLUSIVE lock until the very
--   end, and the explicit Step 3 ALTERs rewrote customer_master 4 times and
--   customer_employment 2 times even when the column was ALREADY on the target
--   type (the Step 1 rename already moves it).
--
--   Here:
--     * Every step is ONE statement and commits on its own (run in autocommit;
--       there is deliberately NO BEGIN/COMMIT around the file).
--     * Renames are catalog-only (instant, no table rewrite).
--     * A column is ALTERed only if it is NOT already on the target type, so
--       after the rename most ALTERs are skipped with a NOTICE.
--     * Legacy types are dropped WITHOUT CASCADE and only when no column
--       still uses them (the original CASCADE would have dropped columns).
--
-- HOW TO RUN
--   psql:  psql -v ON_ERROR_STOP=0 -f 051_rename_enums_to_pli_customer.sql
--   GUI (DBeaver/pgAdmin): run as a script in AUTO-COMMIT mode, in ONE
--          session (the pg_temp helper functions live only in that session).
--   Run it off-peak: any ALTER COLUMN that does fire rewrites that table.
--
-- Idempotent: safe to re-run; every step checks state first.
-- ============================================================================

SET lock_timeout = '30s';      -- don't queue behind app traffic forever; re-run if it times out
SET statement_timeout = 0;     -- big rewrites may take a while


-- ----------------------------------------------------------------------------
-- STEP 0: Session-only helper functions (pg_temp = dropped at disconnect)
-- ----------------------------------------------------------------------------

-- Rename <schema>.<old> to <new> if old exists and new does not. Catalog-only.
CREATE OR REPLACE FUNCTION pg_temp.rename_enum(p_schema text, p_old text, p_new text)
RETURNS void LANGUAGE plpgsql AS $f$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
               WHERE n.nspname = p_schema AND t.typname = p_old)
       AND NOT EXISTS (SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
               WHERE n.nspname = p_schema AND t.typname = p_new)
    THEN
        EXECUTE format('ALTER TYPE %I.%I RENAME TO %I', p_schema, p_old, p_new);
        RAISE NOTICE 'Renamed %.% -> %', p_schema, p_old, p_new;
    END IF;
END $f$;

-- Point one column at <new_type>. Skips (no rewrite) if the table/column is
-- missing or the column is already on that type. Target type is looked up in
-- the table's own schema first, then customer_core, public, nfs.
CREATE OR REPLACE FUNCTION pg_temp.retype_col(p_schema text, p_table text, p_col text, p_new_type text)
RETURNS void LANGUAGE plpgsql AS $f$
DECLARE
    v_cur_schema text;
    v_cur_type   text;
    v_tgt_schema text;
BEGIN
    SELECT c.udt_schema, c.udt_name INTO v_cur_schema, v_cur_type
    FROM information_schema.columns c
    WHERE c.table_schema = p_schema AND c.table_name = p_table AND c.column_name = p_col;

    IF NOT FOUND THEN
        RAISE NOTICE 'Skip %.%.% : column not found', p_schema, p_table, p_col;
        RETURN;
    END IF;

    SELECT n.nspname INTO v_tgt_schema
    FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
    WHERE t.typname = p_new_type
      AND n.nspname IN (p_schema, 'customer_core', 'public', 'nfs')
    ORDER BY CASE n.nspname WHEN p_schema THEN 0 WHEN 'customer_core' THEN 1
                            WHEN 'public' THEN 2 ELSE 3 END
    LIMIT 1;

    IF v_tgt_schema IS NULL THEN
        RAISE WARNING 'Skip %.%.% : target type % does not exist', p_schema, p_table, p_col, p_new_type;
        RETURN;
    END IF;

    IF v_cur_schema = v_tgt_schema AND v_cur_type = p_new_type THEN
        RAISE NOTICE 'Skip %.%.% : already %.%', p_schema, p_table, p_col, v_tgt_schema, p_new_type;
        RETURN;
    END IF;

    RAISE NOTICE 'ALTER %.%.% : %.% -> %.%  (table rewrite)',
                 p_schema, p_table, p_col, v_cur_schema, v_cur_type, v_tgt_schema, p_new_type;
    EXECUTE format('ALTER TABLE %I.%I ALTER COLUMN %I TYPE %I.%I USING %I::text::%I.%I',
                   p_schema, p_table, p_col, v_tgt_schema, p_new_type,
                   p_col, v_tgt_schema, p_new_type);
EXCEPTION WHEN OTHERS THEN
    RAISE WARNING 'FAILED %.%.% -> % : %', p_schema, p_table, p_col, p_new_type, SQLERRM;
END $f$;

-- Drop a legacy enum only if it exists and NO live column uses it. No CASCADE.
CREATE OR REPLACE FUNCTION pg_temp.drop_enum_if_unused(p_schema text, p_type text)
RETURNS void LANGUAGE plpgsql AS $f$
DECLARE
    v_oid oid;
    v_uses text;
BEGIN
    SELECT t.oid INTO v_oid FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
    WHERE n.nspname = p_schema AND t.typname = p_type;
    IF v_oid IS NULL THEN RETURN; END IF;

    SELECT string_agg(a.attrelid::regclass || '.' || a.attname, ', ') INTO v_uses
    FROM pg_attribute a
    WHERE a.atttypid = v_oid AND a.attnum > 0 AND NOT a.attisdropped;

    IF v_uses IS NOT NULL THEN
        RAISE WARNING 'Kept %.% : still used by %', p_schema, p_type, v_uses;
        RETURN;
    END IF;

    EXECUTE format('DROP TYPE %I.%I', p_schema, p_type);
    RAISE NOTICE 'Dropped %.%', p_schema, p_type;
EXCEPTION WHEN OTHERS THEN
    RAISE WARNING 'Could not drop %.% : %', p_schema, p_type, SQLERRM;
END $f$;

-- Pre-check (optional, read-only): which legacy enum types exist right now
-- SELECT n.nspname, t.typname FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
-- WHERE t.typtype = 'e' AND n.nspname IN ('customer_core','nfs','public') ORDER BY 1,2;


-- ----------------------------------------------------------------------------
-- STEP 1: Rename enum types (catalog-only, instant, no table rewrite)
--         Columns on these types follow the rename automatically.
--         Where several old names map to one new name, the FIRST existing one
--         is renamed; the rest are handled in Step 2 and dropped in Step 5.
-- ----------------------------------------------------------------------------

-- customer_core
SELECT pg_temp.rename_enum('customer_core', 'request_type_enum', 'pli_customer_request_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'auth_method_enum', 'pli_customer_auth_method_enum');
SELECT pg_temp.rename_enum('customer_core', 'request_status_enum', 'pli_customer_request_status_enum');
SELECT pg_temp.rename_enum('customer_core', 'channel_enum', 'pli_customer_channel_enum');
SELECT pg_temp.rename_enum('customer_core', 'upload_channel_enum', 'pli_customer_upload_channel_enum');
SELECT pg_temp.rename_enum('customer_core', 'document_type_enum', 'pli_customer_document_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'mime_type_enum', 'pli_customer_mime_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'verification_status_enum', 'pli_customer_verification_status_enum');
SELECT pg_temp.rename_enum('customer_core', 'missing_doc_status_enum', 'pli_customer_missing_doc_status_enum');
SELECT pg_temp.rename_enum('customer_core', 'address_role_enum', 'pli_customer_address_role_enum');
SELECT pg_temp.rename_enum('customer_core', 'customer_address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'custoner_address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'salutation_enum', 'pli_customer_salutation_enum');
SELECT pg_temp.rename_enum('customer_core', 'policymgmt_salutation_enum', 'pli_customer_salutation_enum');
SELECT pg_temp.rename_enum('customer_core', 'audit_action_type_enum', 'pli_customer_audit_action_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'approval_decision_enum', 'pli_customer_approval_decision_enum');
SELECT pg_temp.rename_enum('customer_core', 'withdrawal_type_enum', 'pli_customer_withdrawal_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'bank_operation_enum', 'pli_customer_bank_operation_enum');
SELECT pg_temp.rename_enum('customer_core', 'cpc_application_status_enum', 'pli_customer_cpc_application_status_enum');
SELECT pg_temp.rename_enum('customer_core', 'id_proof_type_enum', 'pli_customer_id_proof_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'address_proof_type_enum', 'pli_customer_address_proof_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'kyc_status_enum', 'pli_customer_kyc_status_enum');
SELECT pg_temp.rename_enum('customer_core', 'customer_contact_type_enum', 'pli_customer_contact_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'contact_type_enum', 'pli_customer_contact_type_enum');
SELECT pg_temp.rename_enum('customer_core', 'occupation_enum', 'pli_customer_occupation_enum');
SELECT pg_temp.rename_enum('customer_core', 'policymgmt_occupation_enum', 'pli_customer_occupation_enum');
SELECT pg_temp.rename_enum('customer_core', 'qualification_enum', 'pli_customer_qualification_enum');
SELECT pg_temp.rename_enum('customer_core', 'policymgmt_qualification_enum', 'pli_customer_qualification_enum');
SELECT pg_temp.rename_enum('customer_core', 'dedup_recommendation_enum', 'pli_customer_dedup_recommendation_enum');
SELECT pg_temp.rename_enum('customer_core', 'gender_enum', 'pli_customer_gender_enum');
SELECT pg_temp.rename_enum('customer_core', 'policymgmt_gender_enum', 'pli_customer_gender_enum');
SELECT pg_temp.rename_enum('customer_core', 'nationality_enum', 'pli_customer_nationality_enum');
SELECT pg_temp.rename_enum('customer_core', 'policymgmt_nationality_enum', 'pli_customer_nationality_enum');
SELECT pg_temp.rename_enum('customer_core', 'marital_status_enum', 'pli_customer_marital_status_enum');
SELECT pg_temp.rename_enum('customer_core', 'policymgmt_marital_status_enum', 'pli_customer_marital_status_enum');

-- nfs
SELECT pg_temp.rename_enum('nfs', 'request_type_enum', 'pli_customer_request_type_enum');
SELECT pg_temp.rename_enum('nfs', 'auth_method_enum', 'pli_customer_auth_method_enum');
SELECT pg_temp.rename_enum('nfs', 'request_status_enum', 'pli_customer_request_status_enum');
SELECT pg_temp.rename_enum('nfs', 'channel_enum', 'pli_customer_channel_enum');
SELECT pg_temp.rename_enum('nfs', 'upload_channel_enum', 'pli_customer_upload_channel_enum');
SELECT pg_temp.rename_enum('nfs', 'document_type_enum', 'pli_customer_document_type_enum');
SELECT pg_temp.rename_enum('nfs', 'mime_type_enum', 'pli_customer_mime_type_enum');
SELECT pg_temp.rename_enum('nfs', 'verification_status_enum', 'pli_customer_verification_status_enum');
SELECT pg_temp.rename_enum('nfs', 'missing_doc_status_enum', 'pli_customer_missing_doc_status_enum');
SELECT pg_temp.rename_enum('nfs', 'address_role_enum', 'pli_customer_address_role_enum');
SELECT pg_temp.rename_enum('nfs', 'customer_address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('nfs', 'address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('nfs', 'custoner_address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('nfs', 'salutation_enum', 'pli_customer_salutation_enum');
SELECT pg_temp.rename_enum('nfs', 'policymgmt_salutation_enum', 'pli_customer_salutation_enum');
SELECT pg_temp.rename_enum('nfs', 'audit_action_type_enum', 'pli_customer_audit_action_type_enum');
SELECT pg_temp.rename_enum('nfs', 'approval_decision_enum', 'pli_customer_approval_decision_enum');
SELECT pg_temp.rename_enum('nfs', 'withdrawal_type_enum', 'pli_customer_withdrawal_type_enum');
SELECT pg_temp.rename_enum('nfs', 'bank_operation_enum', 'pli_customer_bank_operation_enum');
SELECT pg_temp.rename_enum('nfs', 'cpc_application_status_enum', 'pli_customer_cpc_application_status_enum');
SELECT pg_temp.rename_enum('nfs', 'id_proof_type_enum', 'pli_customer_id_proof_type_enum');
SELECT pg_temp.rename_enum('nfs', 'address_proof_type_enum', 'pli_customer_address_proof_type_enum');
SELECT pg_temp.rename_enum('nfs', 'kyc_status_enum', 'pli_customer_kyc_status_enum');
SELECT pg_temp.rename_enum('nfs', 'customer_contact_type_enum', 'pli_customer_contact_type_enum');
SELECT pg_temp.rename_enum('nfs', 'contact_type_enum', 'pli_customer_contact_type_enum');
SELECT pg_temp.rename_enum('nfs', 'occupation_enum', 'pli_customer_occupation_enum');
SELECT pg_temp.rename_enum('nfs', 'policymgmt_occupation_enum', 'pli_customer_occupation_enum');
SELECT pg_temp.rename_enum('nfs', 'qualification_enum', 'pli_customer_qualification_enum');
SELECT pg_temp.rename_enum('nfs', 'policymgmt_qualification_enum', 'pli_customer_qualification_enum');
SELECT pg_temp.rename_enum('nfs', 'dedup_recommendation_enum', 'pli_customer_dedup_recommendation_enum');
SELECT pg_temp.rename_enum('nfs', 'gender_enum', 'pli_customer_gender_enum');
SELECT pg_temp.rename_enum('nfs', 'policymgmt_gender_enum', 'pli_customer_gender_enum');
SELECT pg_temp.rename_enum('nfs', 'nationality_enum', 'pli_customer_nationality_enum');
SELECT pg_temp.rename_enum('nfs', 'policymgmt_nationality_enum', 'pli_customer_nationality_enum');
SELECT pg_temp.rename_enum('nfs', 'marital_status_enum', 'pli_customer_marital_status_enum');
SELECT pg_temp.rename_enum('nfs', 'policymgmt_marital_status_enum', 'pli_customer_marital_status_enum');

-- public
SELECT pg_temp.rename_enum('public', 'request_type_enum', 'pli_customer_request_type_enum');
SELECT pg_temp.rename_enum('public', 'auth_method_enum', 'pli_customer_auth_method_enum');
SELECT pg_temp.rename_enum('public', 'request_status_enum', 'pli_customer_request_status_enum');
SELECT pg_temp.rename_enum('public', 'channel_enum', 'pli_customer_channel_enum');
SELECT pg_temp.rename_enum('public', 'upload_channel_enum', 'pli_customer_upload_channel_enum');
SELECT pg_temp.rename_enum('public', 'document_type_enum', 'pli_customer_document_type_enum');
SELECT pg_temp.rename_enum('public', 'mime_type_enum', 'pli_customer_mime_type_enum');
SELECT pg_temp.rename_enum('public', 'verification_status_enum', 'pli_customer_verification_status_enum');
SELECT pg_temp.rename_enum('public', 'missing_doc_status_enum', 'pli_customer_missing_doc_status_enum');
SELECT pg_temp.rename_enum('public', 'address_role_enum', 'pli_customer_address_role_enum');
SELECT pg_temp.rename_enum('public', 'customer_address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('public', 'address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('public', 'custoner_address_type_enum', 'pli_customer_address_type_enum');
SELECT pg_temp.rename_enum('public', 'salutation_enum', 'pli_customer_salutation_enum');
SELECT pg_temp.rename_enum('public', 'policymgmt_salutation_enum', 'pli_customer_salutation_enum');
SELECT pg_temp.rename_enum('public', 'audit_action_type_enum', 'pli_customer_audit_action_type_enum');
SELECT pg_temp.rename_enum('public', 'approval_decision_enum', 'pli_customer_approval_decision_enum');
SELECT pg_temp.rename_enum('public', 'withdrawal_type_enum', 'pli_customer_withdrawal_type_enum');
SELECT pg_temp.rename_enum('public', 'bank_operation_enum', 'pli_customer_bank_operation_enum');
SELECT pg_temp.rename_enum('public', 'cpc_application_status_enum', 'pli_customer_cpc_application_status_enum');
SELECT pg_temp.rename_enum('public', 'id_proof_type_enum', 'pli_customer_id_proof_type_enum');
SELECT pg_temp.rename_enum('public', 'address_proof_type_enum', 'pli_customer_address_proof_type_enum');
SELECT pg_temp.rename_enum('public', 'kyc_status_enum', 'pli_customer_kyc_status_enum');
SELECT pg_temp.rename_enum('public', 'customer_contact_type_enum', 'pli_customer_contact_type_enum');
SELECT pg_temp.rename_enum('public', 'contact_type_enum', 'pli_customer_contact_type_enum');
SELECT pg_temp.rename_enum('public', 'occupation_enum', 'pli_customer_occupation_enum');
SELECT pg_temp.rename_enum('public', 'policymgmt_occupation_enum', 'pli_customer_occupation_enum');
SELECT pg_temp.rename_enum('public', 'qualification_enum', 'pli_customer_qualification_enum');
SELECT pg_temp.rename_enum('public', 'policymgmt_qualification_enum', 'pli_customer_qualification_enum');
SELECT pg_temp.rename_enum('public', 'dedup_recommendation_enum', 'pli_customer_dedup_recommendation_enum');
SELECT pg_temp.rename_enum('public', 'gender_enum', 'pli_customer_gender_enum');
SELECT pg_temp.rename_enum('public', 'policymgmt_gender_enum', 'pli_customer_gender_enum');
SELECT pg_temp.rename_enum('public', 'nationality_enum', 'pli_customer_nationality_enum');
SELECT pg_temp.rename_enum('public', 'policymgmt_nationality_enum', 'pli_customer_nationality_enum');
SELECT pg_temp.rename_enum('public', 'marital_status_enum', 'pli_customer_marital_status_enum');
SELECT pg_temp.rename_enum('public', 'policymgmt_marital_status_enum', 'pli_customer_marital_status_enum');


-- ----------------------------------------------------------------------------
-- STEP 2: Active core columns, one per statement (each commits separately).
--         Skipped with a NOTICE if Step 1 already put them on the target type.
-- ----------------------------------------------------------------------------
SELECT pg_temp.retype_col('customer_core', 'customer_address',    'address_type',   'pli_customer_address_type_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_contact',    'contact_type',   'pli_customer_contact_type_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_contacts',   'contact_type',   'pli_customer_contact_type_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_master',     'gender',         'pli_customer_gender_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_master',     'marital_status', 'pli_customer_marital_status_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_master',     'nationality',    'pli_customer_nationality_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_master',     'salutation',     'pli_customer_salutation_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_employment', 'occupation',     'pli_customer_occupation_enum');
SELECT pg_temp.retype_col('customer_core', 'customer_employment', 'qualification',  'pli_customer_qualification_enum');


-- ----------------------------------------------------------------------------
-- STEP 3: Any OTHER column still on a legacy type (same scope as the original:
--         customer_core/nfs/public, excluding *_log and *_0* tables).
--
--   3a. Review list (read-only) - run this first to see what is left:
-- ----------------------------------------------------------------------------
SELECT c.table_schema, c.table_name, c.column_name, c.udt_schema, c.udt_name, m.new_type
FROM information_schema.columns c
JOIN (VALUES
        ('request_type_enum','pli_customer_request_type_enum'),
        ('auth_method_enum','pli_customer_auth_method_enum'),
        ('request_status_enum','pli_customer_request_status_enum'),
        ('channel_enum','pli_customer_channel_enum'),
        ('upload_channel_enum','pli_customer_upload_channel_enum'),
        ('document_type_enum','pli_customer_document_type_enum'),
        ('mime_type_enum','pli_customer_mime_type_enum'),
        ('verification_status_enum','pli_customer_verification_status_enum'),
        ('missing_doc_status_enum','pli_customer_missing_doc_status_enum'),
        ('address_role_enum','pli_customer_address_role_enum'),
        ('customer_address_type_enum','pli_customer_address_type_enum'),
        ('address_type_enum','pli_customer_address_type_enum'),
        ('custoner_address_type_enum','pli_customer_address_type_enum'),
        ('salutation_enum','pli_customer_salutation_enum'),
        ('policymgmt_salutation_enum','pli_customer_salutation_enum'),
        ('audit_action_type_enum','pli_customer_audit_action_type_enum'),
        ('approval_decision_enum','pli_customer_approval_decision_enum'),
        ('withdrawal_type_enum','pli_customer_withdrawal_type_enum'),
        ('bank_operation_enum','pli_customer_bank_operation_enum'),
        ('cpc_application_status_enum','pli_customer_cpc_application_status_enum'),
        ('id_proof_type_enum','pli_customer_id_proof_type_enum'),
        ('address_proof_type_enum','pli_customer_address_proof_type_enum'),
        ('kyc_status_enum','pli_customer_kyc_status_enum'),
        ('customer_contact_type_enum','pli_customer_contact_type_enum'),
        ('contact_type_enum','pli_customer_contact_type_enum'),
        ('occupation_enum','pli_customer_occupation_enum'),
        ('policymgmt_occupation_enum','pli_customer_occupation_enum'),
        ('qualification_enum','pli_customer_qualification_enum'),
        ('policymgmt_qualification_enum','pli_customer_qualification_enum'),
        ('dedup_recommendation_enum','pli_customer_dedup_recommendation_enum'),
        ('gender_enum','pli_customer_gender_enum'),
        ('policymgmt_gender_enum','pli_customer_gender_enum'),
        ('nationality_enum','pli_customer_nationality_enum'),
        ('policymgmt_nationality_enum','pli_customer_nationality_enum'),
        ('marital_status_enum','pli_customer_marital_status_enum'),
        ('policymgmt_marital_status_enum','pli_customer_marital_status_enum')
     ) AS m(old_type, new_type) ON m.old_type = c.udt_name
WHERE c.table_schema IN ('customer_core', 'nfs', 'public')
  AND c.table_name NOT LIKE '%\_log'
  AND c.table_name NOT LIKE '%\_0%'
ORDER BY 1, 2, 3;

-- ----------------------------------------------------------------------------
--   3b. psql only: runs one retype_col() per row above, each as its OWN
--       statement/transaction. In a GUI, run the 3a query, then run the
--       generated lines below one by one instead:
--         SELECT pg_temp.retype_col('<schema>','<table>','<column>','<new_type>');
-- ----------------------------------------------------------------------------
SELECT format('SELECT pg_temp.retype_col(%L, %L, %L, %L)',
              c.table_schema, c.table_name, c.column_name, m.new_type)
FROM information_schema.columns c
JOIN (VALUES
        ('request_type_enum','pli_customer_request_type_enum'),
        ('auth_method_enum','pli_customer_auth_method_enum'),
        ('request_status_enum','pli_customer_request_status_enum'),
        ('channel_enum','pli_customer_channel_enum'),
        ('upload_channel_enum','pli_customer_upload_channel_enum'),
        ('document_type_enum','pli_customer_document_type_enum'),
        ('mime_type_enum','pli_customer_mime_type_enum'),
        ('verification_status_enum','pli_customer_verification_status_enum'),
        ('missing_doc_status_enum','pli_customer_missing_doc_status_enum'),
        ('address_role_enum','pli_customer_address_role_enum'),
        ('customer_address_type_enum','pli_customer_address_type_enum'),
        ('address_type_enum','pli_customer_address_type_enum'),
        ('custoner_address_type_enum','pli_customer_address_type_enum'),
        ('salutation_enum','pli_customer_salutation_enum'),
        ('policymgmt_salutation_enum','pli_customer_salutation_enum'),
        ('audit_action_type_enum','pli_customer_audit_action_type_enum'),
        ('approval_decision_enum','pli_customer_approval_decision_enum'),
        ('withdrawal_type_enum','pli_customer_withdrawal_type_enum'),
        ('bank_operation_enum','pli_customer_bank_operation_enum'),
        ('cpc_application_status_enum','pli_customer_cpc_application_status_enum'),
        ('id_proof_type_enum','pli_customer_id_proof_type_enum'),
        ('address_proof_type_enum','pli_customer_address_proof_type_enum'),
        ('kyc_status_enum','pli_customer_kyc_status_enum'),
        ('customer_contact_type_enum','pli_customer_contact_type_enum'),
        ('contact_type_enum','pli_customer_contact_type_enum'),
        ('occupation_enum','pli_customer_occupation_enum'),
        ('policymgmt_occupation_enum','pli_customer_occupation_enum'),
        ('qualification_enum','pli_customer_qualification_enum'),
        ('policymgmt_qualification_enum','pli_customer_qualification_enum'),
        ('dedup_recommendation_enum','pli_customer_dedup_recommendation_enum'),
        ('gender_enum','pli_customer_gender_enum'),
        ('policymgmt_gender_enum','pli_customer_gender_enum'),
        ('nationality_enum','pli_customer_nationality_enum'),
        ('policymgmt_nationality_enum','pli_customer_nationality_enum'),
        ('marital_status_enum','pli_customer_marital_status_enum'),
        ('policymgmt_marital_status_enum','pli_customer_marital_status_enum')
     ) AS m(old_type, new_type) ON m.old_type = c.udt_name
WHERE c.table_schema IN ('customer_core', 'nfs', 'public')
  AND c.table_name NOT LIKE '%\_log'
  AND c.table_name NOT LIKE '%\_0%'
ORDER BY c.table_schema, c.table_name, c.column_name
\gexec


-- ----------------------------------------------------------------------------
-- STEP 4: Audit log tables -> VARCHAR(50), one statement each.
--         VARCHAR(20) -> VARCHAR(50) has no USING clause, so it is a metadata
--         change only (no rewrite). Skipped if already >= 50.
-- ----------------------------------------------------------------------------
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'customer_core' AND table_name = 'customer_address_log'
                 AND column_name = 'address_type'
                 AND NOT (data_type = 'character varying' AND COALESCE(character_maximum_length, 0) >= 50)) THEN
        IF (SELECT data_type FROM information_schema.columns
            WHERE table_schema = 'customer_core' AND table_name = 'customer_address_log'
              AND column_name = 'address_type') IN ('character varying', 'text') THEN
            ALTER TABLE customer_core.customer_address_log ALTER COLUMN address_type TYPE VARCHAR(50);
        ELSE
            ALTER TABLE customer_core.customer_address_log ALTER COLUMN address_type TYPE VARCHAR(50) USING address_type::text;
        END IF;
    END IF;
END $$;

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'customer_core' AND table_name = 'customer_bank_account_log'
                 AND column_name = 'account_type'
                 AND NOT (data_type = 'character varying' AND COALESCE(character_maximum_length, 0) >= 50)) THEN
        IF (SELECT data_type FROM information_schema.columns
            WHERE table_schema = 'customer_core' AND table_name = 'customer_bank_account_log'
              AND column_name = 'account_type') IN ('character varying', 'text') THEN
            ALTER TABLE customer_core.customer_bank_account_log ALTER COLUMN account_type TYPE VARCHAR(50);
        ELSE
            ALTER TABLE customer_core.customer_bank_account_log ALTER COLUMN account_type TYPE VARCHAR(50) USING account_type::text;
        END IF;
    END IF;
END $$;


-- ----------------------------------------------------------------------------
-- STEP 5: Drop legacy types that nothing uses any more (NO CASCADE).
--         A type still in use is KEPT and reported with a WARNING listing
--         the columns - fix those, then re-run this step.
-- ----------------------------------------------------------------------------

-- customer_core
SELECT pg_temp.drop_enum_if_unused('customer_core', 'request_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'auth_method_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'request_status_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'channel_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'upload_channel_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'document_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'mime_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'verification_status_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'missing_doc_status_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'address_role_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'customer_address_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'address_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'custoner_address_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'salutation_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'policymgmt_salutation_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'audit_action_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'approval_decision_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'withdrawal_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'bank_operation_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'cpc_application_status_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'id_proof_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'address_proof_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'kyc_status_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'customer_contact_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'contact_type_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'occupation_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'policymgmt_occupation_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'qualification_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'policymgmt_qualification_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'dedup_recommendation_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'gender_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'policymgmt_gender_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'nationality_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'policymgmt_nationality_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'marital_status_enum');
SELECT pg_temp.drop_enum_if_unused('customer_core', 'policymgmt_marital_status_enum');

-- nfs
SELECT pg_temp.drop_enum_if_unused('nfs', 'request_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'auth_method_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'request_status_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'channel_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'upload_channel_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'document_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'mime_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'verification_status_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'missing_doc_status_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'address_role_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'customer_address_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'address_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'custoner_address_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'salutation_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'policymgmt_salutation_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'audit_action_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'approval_decision_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'withdrawal_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'bank_operation_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'cpc_application_status_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'id_proof_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'address_proof_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'kyc_status_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'customer_contact_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'contact_type_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'occupation_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'policymgmt_occupation_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'qualification_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'policymgmt_qualification_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'dedup_recommendation_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'gender_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'policymgmt_gender_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'nationality_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'policymgmt_nationality_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'marital_status_enum');
SELECT pg_temp.drop_enum_if_unused('nfs', 'policymgmt_marital_status_enum');

-- public
SELECT pg_temp.drop_enum_if_unused('public', 'request_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'auth_method_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'request_status_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'channel_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'upload_channel_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'document_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'mime_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'verification_status_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'missing_doc_status_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'address_role_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'customer_address_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'address_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'custoner_address_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'salutation_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'policymgmt_salutation_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'audit_action_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'approval_decision_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'withdrawal_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'bank_operation_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'cpc_application_status_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'id_proof_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'address_proof_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'kyc_status_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'customer_contact_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'contact_type_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'occupation_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'policymgmt_occupation_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'qualification_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'policymgmt_qualification_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'dedup_recommendation_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'gender_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'policymgmt_gender_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'nationality_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'policymgmt_nationality_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'marital_status_enum');
SELECT pg_temp.drop_enum_if_unused('public', 'policymgmt_marital_status_enum');


-- ----------------------------------------------------------------------------
-- VERIFY (read-only): should return no rows when the migration is complete
-- ----------------------------------------------------------------------------
SELECT n.nspname AS schema, t.typname AS legacy_type_still_present
FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
WHERE n.nspname IN ('customer_core', 'nfs', 'public')
  AND t.typname IN ('request_type_enum', 'auth_method_enum', 'request_status_enum', 'channel_enum', 'upload_channel_enum', 'document_type_enum', 'mime_type_enum', 'verification_status_enum', 'missing_doc_status_enum', 'address_role_enum', 'customer_address_type_enum', 'address_type_enum', 'custoner_address_type_enum', 'salutation_enum', 'policymgmt_salutation_enum', 'audit_action_type_enum', 'approval_decision_enum', 'withdrawal_type_enum', 'bank_operation_enum', 'cpc_application_status_enum', 'id_proof_type_enum', 'address_proof_type_enum', 'kyc_status_enum', 'customer_contact_type_enum', 'contact_type_enum', 'occupation_enum', 'policymgmt_occupation_enum', 'qualification_enum', 'policymgmt_qualification_enum', 'dedup_recommendation_enum', 'gender_enum', 'policymgmt_gender_enum', 'nationality_enum', 'policymgmt_nationality_enum', 'marital_status_enum', 'policymgmt_marital_status_enum')
ORDER BY 1, 2;

RESET lock_timeout;
RESET statement_timeout;
