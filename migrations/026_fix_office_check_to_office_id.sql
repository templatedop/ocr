-- 026_fix_office_check_to_office_id.sql
--
-- Fix stale CHECK constraint after the office_code → office_id migration.
--
-- The original constraint (migration 018) required office_code to be non-null for
-- PostOffice-channel requests:
--   chk_office_code_for_postoffice:
--     CHECK (channel <> 'PostOffice' OR (channel = 'PostOffice' AND office_code IS NOT NULL))
--
-- The application now writes office_id (bigint) and never populates the legacy
-- office_code column, so office_code stays NULL and EVERY PostOffice request fails
-- this check (SQLSTATE 23514). This migration repoints the rule at office_id.
--
-- NOTE: adjust the column name if your live table still differs. Verify with:
--   SELECT conname, pg_get_constraintdef(oid)
--   FROM pg_constraint
--   WHERE conrelid = 'customer_core.service_request'::regclass AND contype = 'c';

ALTER TABLE customer_core.service_request
    DROP CONSTRAINT IF EXISTS chk_office_code_for_postoffice;

ALTER TABLE customer_core.service_request
    DROP CONSTRAINT IF EXISTS chk_office_id_for_postoffice;

-- NOT VALID: enforce the rule on all new and updated rows immediately, WITHOUT
-- failing on pre-existing PostOffice rows that have office_id NULL (legacy data
-- created while the old office_code-based check was in force). Clean those rows up
-- (see below), then run VALIDATE to enforce it across the whole table.
ALTER TABLE customer_core.service_request
    ADD CONSTRAINT chk_office_id_for_postoffice
    CHECK (channel <> 'PostOffice' OR office_id IS NOT NULL) NOT VALID;

-- Inspect the offending legacy rows:
--   SELECT request_id, ticket_number, status, channel, office_id, office_code
--   FROM customer_core.service_request
--   WHERE channel = 'PostOffice' AND office_id IS NULL;
--
-- Backfill office_id from the legacy office_code where possible, e.g.:
--   UPDATE customer_core.service_request
--   SET office_id = office_code::bigint
--   WHERE channel = 'PostOffice' AND office_id IS NULL
--     AND office_code ~ '^\d{8}$';
--
-- Once no violating rows remain, enforce the constraint across the full table:
--   ALTER TABLE customer_core.service_request VALIDATE CONSTRAINT chk_office_id_for_postoffice;
