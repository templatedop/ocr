-- ============================================================================
-- Migration: 052_form121_employee_id.sql
-- Description: Support EMPLOYEE as a Form 121 declarant_type.
--              An employee is identified by employee_id (payroll employee id).
--              At initiation the declared PAN is compared with the PAN held in
--              payroll (bepayroll GET /v1/bank-details/{employee_id}) — see
--              handler/form_121.go verifyEmployeePAN.
--
--              1. form_121_declaration.employee_id (+ partial index)
--              2. declarant_type CHECK widened to POLICY_HOLDER/AGENT/EMPLOYEE
--                 (035 declared it as an unnamed inline CHECK; it is replaced
--                 by the named chk_form_121_declarant_type)
--              3. 040's chk_form_121_declarant_owner extended: an EMPLOYEE
--                 declaration must carry employee_id
--              4. uin_registry.employee_id (+ partial index)
--
--              service_request needs no change: customer_id has been nullable
--              since 040, and created_by carries the employee id.
-- Idempotent: safe to re-run.
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

-- 1. form_121_declaration.employee_id
ALTER TABLE customer_core.form_121_declaration
    ADD COLUMN IF NOT EXISTS employee_id BIGINT;

CREATE INDEX IF NOT EXISTS idx_form_121_declaration_employee_id
    ON customer_core.form_121_declaration (employee_id)
    WHERE employee_id IS NOT NULL AND deleted_at IS NULL;

-- 2. declarant_type CHECK.
--    035 wrote `CHECK (declarant_type IN ('POLICY_HOLDER','AGENT'))` inline, so
--    PostgreSQL generated its name. Drop it by definition rather than by a
--    guessed name. The 040 owner rule also mentions declarant_type; it is
--    excluded here and replaced explicitly in step 3.
DO $$
DECLARE
    r RECORD;
BEGIN
    FOR r IN
        SELECT con.conname
          FROM pg_constraint con
          JOIN pg_class rel     ON rel.oid = con.conrelid
          JOIN pg_namespace nsp ON nsp.oid = rel.relnamespace
         WHERE nsp.nspname = 'customer_core'
           AND rel.relname = 'form_121_declaration'
           AND con.contype = 'c'
           AND con.conname NOT IN ('chk_form_121_declarant_owner', 'chk_form_121_declarant_type')
           AND pg_get_constraintdef(con.oid) ILIKE '%declarant_type%'
           AND pg_get_constraintdef(con.oid) NOT ILIKE '%customer_id%'
    LOOP
        EXECUTE format('ALTER TABLE customer_core.form_121_declaration DROP CONSTRAINT %I', r.conname);
        RAISE NOTICE '052: dropped legacy declarant_type check %', r.conname;
    END LOOP;
END $$;

ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form_121_declarant_type;

ALTER TABLE customer_core.form_121_declaration
    ADD CONSTRAINT chk_form_121_declarant_type
    CHECK (declarant_type IN ('POLICY_HOLDER', 'AGENT', 'EMPLOYEE'));

-- 3. Owner rule (040): each declarant type must carry its own identifier.
ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form_121_declarant_owner;

ALTER TABLE customer_core.form_121_declaration
    ADD CONSTRAINT chk_form_121_declarant_owner
    CHECK (
        (declarant_type = 'POLICY_HOLDER' AND customer_id IS NOT NULL) OR
        (declarant_type = 'AGENT'         AND agent_code  IS NOT NULL) OR
        (declarant_type = 'EMPLOYEE'      AND employee_id IS NOT NULL)
    ) NOT VALID;

-- 4. uin_registry.employee_id
ALTER TABLE customer_core.uin_registry
    ADD COLUMN IF NOT EXISTS employee_id BIGINT;

CREATE INDEX IF NOT EXISTS idx_uin_registry_employee_id
    ON customer_core.uin_registry (employee_id)
    WHERE employee_id IS NOT NULL;

COMMIT;
