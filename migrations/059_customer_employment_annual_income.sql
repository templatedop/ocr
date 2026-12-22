-- ============================================================================
-- Migration: 059_customer_employment_annual_income.sql
-- Description: Adds customer_employment.annual_income. Policy Issue sends the
--              customer's income as an annual figure; it is now stored as
--              received instead of only as annual / 12 in monthly_income.
--              monthly_income is kept (still annual / 12 on the Policy Issue
--              path) so existing readers are unaffected.
--
--              Existing rows are NOT backfilled: annual_income stays NULL until
--              the next Policy Issue signal for that customer, so NULL means
--              "not received", never 0.
-- Schema:      customer_core
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

ALTER TABLE customer_core.customer_employment
    ADD COLUMN IF NOT EXISTS annual_income NUMERIC(14,2);

ALTER TABLE customer_core.customer_employment
    DROP CONSTRAINT IF EXISTS chk_customer_employment_annual_income;
ALTER TABLE customer_core.customer_employment
    ADD CONSTRAINT chk_customer_employment_annual_income
    CHECK (annual_income IS NULL OR annual_income >= 0);

COMMENT ON COLUMN customer_core.customer_employment.annual_income IS
    'Annual income exactly as received from Policy Issue (employment.annual_income). NULL when never received.';

COMMIT;

-- ROLLBACK (manual):
--   ALTER TABLE customer_core.customer_employment DROP CONSTRAINT IF EXISTS chk_customer_employment_annual_income;
--   ALTER TABLE customer_core.customer_employment DROP COLUMN IF EXISTS annual_income;
