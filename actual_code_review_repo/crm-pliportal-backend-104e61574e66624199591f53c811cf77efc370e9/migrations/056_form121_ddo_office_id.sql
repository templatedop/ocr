-- ============================================================================
-- Migration: 056_form121_ddo_office_id.sql
-- Description: Record the deductor's (DDO's) own office on every Form 121
--              declaration and on the UIN issued for it.
--
--              ddo_office_id is the "office_id" field of the betaxation
--              deductor record (GET /deductor/by-office?office_id=…) — the
--              same record the deductor TAN is taken from. It is NOT the
--              servicing office_id that record is queried with
--              (service_request.office_id); the two differ whenever the
--              servicing office's TDS is deducted by a coordinating DDO.
--
--              1. form_121_declaration.ddo_office_id — captured at initiation
--                 alongside tan, because the UIN is not issued until approval
--              2. uin_registry.ddo_office_id — copied from the declaration
--                 inside IssueUIN (+ partial index for per-DDO reporting)
--
--              Both nullable: rows issued before 056, and channels that do not
--              send it, have no value. Not part of any uniqueness key — the
--              TAN already identifies the deductor (051).
-- Idempotent: safe to re-run.
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

-- 1. form_121_declaration.ddo_office_id
ALTER TABLE customer_core.form_121_declaration
    ADD COLUMN IF NOT EXISTS ddo_office_id BIGINT;

COMMENT ON COLUMN customer_core.form_121_declaration.ddo_office_id IS
    'The DDO''s own office_id from the betaxation deductor record the TAN was resolved from. Distinct from service_request.office_id (the office queried with). NULL when the channel did not supply it.';

-- 2. uin_registry.ddo_office_id
ALTER TABLE customer_core.uin_registry
    ADD COLUMN IF NOT EXISTS ddo_office_id BIGINT;

COMMENT ON COLUMN customer_core.uin_registry.ddo_office_id IS
    'Copied from form_121_declaration.ddo_office_id at issuance (IssueUIN). NULL for UINs issued before 056 or without a captured value.';

CREATE INDEX IF NOT EXISTS idx_uin_registry_ddo_office_id
    ON customer_core.uin_registry (ddo_office_id)
    WHERE ddo_office_id IS NOT NULL;

COMMIT;
