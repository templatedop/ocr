-- ============================================================================
-- Migration: 051_form121_uin_pan_tan_uniqueness.sql
-- Description: Adds the deductor TAN to the Form 121 / UIN uniqueness key.
--
--              Rule after this migration: ONE active UIN per
--              (pan_number, tax_year, tan).
--
--              History:
--                035  one active UIN per customer_id per tax_year AND one per
--                     pan_number per tax_year (both partial unique indexes).
--                037  dropped both — the notified form allows a declarant to
--                     file several Form 121s in a tax year (Part A fields
--                     11, 11(a), 11(b)), typically one per deductor. Uniqueness
--                     became one UIN per request_id (uq_uin_registry_request),
--                     and "one Form 121 per PAN per tax year" survived only as
--                     a handler-level policy (GetExistingByPANAndTaxYear).
--                051  (this) reinstates a PAN-level constraint, but scoped to
--                     the TAN: a declarant may hold one UIN per deductor TAN
--                     per tax year, which is exactly the multiplicity 037 was
--                     opened up to allow. The same PAN filing twice against
--                     the SAME TAN in the same tax year is a duplicate and is
--                     rejected — at initiation by the handler (409), and here
--                     as a backstop against a race between two in-flight
--                     declarations.
--
--              uq_uin_registry_request (one UIN per declaration) is retained;
--              the two indexes are complementary.
--
--              The customer_id/PAN duplicate-CID cross-check (cid_mismatch_flag)
--              is unchanged.
--
-- Pre-check (run before applying; any row returned means this migration will
-- abort on CREATE UNIQUE INDEX and the duplicates must be deactivated first):
--   SELECT pan_number, tax_year, tan, count(*)
--     FROM customer_core.uin_registry
--    WHERE is_active = TRUE
--    GROUP BY pan_number, tax_year, tan
--   HAVING count(*) > 1;
--
-- Schema:      customer_core (matches 035 / 037).
-- Transactions: fully transactional.
-- Depends on:  037_form121_full_fields.sql
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

-- Abort with a readable message rather than a bare 23505 if live duplicates
-- exist for the new key.
DO $$
DECLARE
    dup_count bigint := 0;
BEGIN
    SELECT count(*) INTO dup_count
    FROM (
        SELECT 1
        FROM customer_core.uin_registry
        WHERE is_active = TRUE
        GROUP BY pan_number, tax_year, tan
        HAVING count(*) > 1
    ) d;

    IF dup_count > 0 THEN
        RAISE EXCEPTION
            '051: % (pan_number, tax_year, tan) group(s) have more than one active UIN; deactivate the duplicates before applying this migration',
            dup_count;
    END IF;
END $$;

-- One active UIN per PAN per tax year per deductor TAN.
CREATE UNIQUE INDEX IF NOT EXISTS uq_uin_registry_pan_taxyear_tan
    ON customer_core.uin_registry (pan_number, tax_year, tan)
    WHERE is_active = TRUE;

COMMENT ON INDEX customer_core.uq_uin_registry_pan_taxyear_tan IS
    'One active UIN per (pan_number, tax_year, tan). Backstop for the handler-level 409 at initiation; see repo/postgres/form_121.go IssueUIN / ErrUINExistsForPANTAN.';

COMMENT ON TABLE customer_core.uin_registry IS
    'System of record for issued UINs. One UIN per declaration (uq_uin_registry_request) AND one active UIN per (pan_number, tax_year, tan) (uq_uin_registry_pan_taxyear_tan, since 051). This service is the sole issuer — no McCamish integration.';

COMMIT;

-- ============================================================================
-- ROLLBACK (manual):
--   DROP INDEX IF EXISTS customer_core.uq_uin_registry_pan_taxyear_tan;
-- ============================================================================
