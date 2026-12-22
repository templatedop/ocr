-- ============================================================================
-- Migration: 040_form121_agent_code.sql
-- Description: Support agent_code (string) in Form 121 declarations, UIN registry,
--              and service_request.
--              Allows Form 121 declarations to be filed by agents (AGENT)
--              in addition to policy holders (POLICY_HOLDER).
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

-- 1. Alter service_request
ALTER TABLE customer_core.service_request
    ALTER COLUMN customer_id DROP NOT NULL;

ALTER TABLE customer_core.service_request
    ADD COLUMN IF NOT EXISTS agent_code VARCHAR(50);

CREATE INDEX IF NOT EXISTS idx_service_request_agent_code
    ON customer_core.service_request (agent_code)
    WHERE agent_code IS NOT NULL AND deleted_at IS NULL;

-- 2. Alter form_121_declaration
ALTER TABLE customer_core.form_121_declaration
    DROP CONSTRAINT IF EXISTS chk_form_121_declarant_owner;

ALTER TABLE customer_core.form_121_declaration
    ALTER COLUMN customer_id DROP NOT NULL;

ALTER TABLE customer_core.form_121_declaration
    ADD COLUMN IF NOT EXISTS agent_code VARCHAR(50);

CREATE INDEX IF NOT EXISTS idx_form_121_declaration_agent_code
    ON customer_core.form_121_declaration (agent_code)
    WHERE agent_code IS NOT NULL AND deleted_at IS NULL;

ALTER TABLE customer_core.form_121_declaration
    ADD CONSTRAINT chk_form_121_declarant_owner
    CHECK (
        (declarant_type = 'POLICY_HOLDER' AND customer_id IS NOT NULL) OR
        (declarant_type = 'AGENT' AND agent_code IS NOT NULL) OR
        (declarant_type NOT IN ('POLICY_HOLDER', 'AGENT'))
    ) NOT VALID;

-- 3. Alter uin_registry
ALTER TABLE customer_core.uin_registry
    ALTER COLUMN customer_id DROP NOT NULL;

ALTER TABLE customer_core.uin_registry
    ADD COLUMN IF NOT EXISTS agent_code VARCHAR(50);

CREATE INDEX IF NOT EXISTS idx_uin_registry_agent_code
    ON customer_core.uin_registry (agent_code)
    WHERE agent_code IS NOT NULL;

COMMIT;
