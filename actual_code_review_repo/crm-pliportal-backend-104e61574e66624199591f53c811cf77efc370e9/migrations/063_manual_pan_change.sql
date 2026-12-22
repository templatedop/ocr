-- ============================================================================
-- Migration: 063_manual_pan_change.sql
-- Description: Manual PAN change journey (request_type PAN_CHANGE).
--
--              Operator-assisted change of the PAN held on
--              customer_core.customer_identity, following the same stage machine
--              as the manual name change (WF-NFS-004) / bank detail journeys:
--
--                  CREATED  (indexing == request creation)
--                    -> DATA_ENTRY_IN_PROGRESS   (data_entry_submitted; skipped for CP)
--                    -> PENDING_QC               (qc_decision: FORWARD | SEND_BACK)
--                    -> PENDING_APPROVAL         (approval_decision: APPROVE | REJECT | SEND_BACK)
--                    -> COMPLETED                (customer_identity.pan_* updated)
--
--              SEND_BACK (data entry / QC / approver) uses the missing-documents
--              sub-flow of migration 053: PENDING_DOCUMENTS + DOCUMENTS_MISSING,
--              reminder, auto-withdrawal.
--
--              Channel routing:
--                - CP     : documents uploaded at indexing; data entry skipped.
--                - IMS / IMSCPC / others : documents uploaded at data entry.
--
--              PAN validation against the Income Tax / NSDL service is NOT part of
--              this release; only the PAN format is checked. The
--              pan_validation_* columns are reserved for that later stage.
--
-- References:  030_bank_detail_nfs.sql, 043_manual_mobile_email_change.sql,
--              051_rename_enums_to_pli_customer.sql, 053_missing_documents_send_back.sql
--
-- Idempotent: safe to run more than once. Needs PostgreSQL 12+ (enum values are
-- added inside DO blocks). Run in AUTO-COMMIT mode (no surrounding BEGIN):
-- an enum value added in a transaction cannot be used until that transaction
-- commits.
-- ============================================================================


-- ---------------------------------------------------------------------------
-- SECTION 1 — Enum values.
--
-- The enum names changed in migration 051 (request_type_enum ->
-- pli_customer_request_type_enum, ...), so the types are found from the columns
-- that use them instead of being hard-coded (same approach as migration 053).
-- ---------------------------------------------------------------------------

-- 1.1 Request type PAN_CHANGE on every enum behind a request_type column
--     (service_request, ticket_sequence, ... in customer_core and nfs).
DO $$
DECLARE
    v_type text;
BEGIN
    FOR v_type IN
        SELECT DISTINCT format('%I.%I', c.udt_schema, c.udt_name)
          FROM information_schema.columns c
         WHERE c.table_schema IN ('customer_core', 'nfs')
           AND c.column_name = 'request_type'
           AND c.data_type = 'USER-DEFINED'
    LOOP
        EXECUTE format('ALTER TYPE %s ADD VALUE IF NOT EXISTS %L', v_type, 'PAN_CHANGE');
        RAISE NOTICE 'PAN_CHANGE ensured on %', v_type;
    END LOOP;
END $$;

-- 1.2 Document types accepted for a PAN change. PAN_CARD and IDENTITY_PROOF
--     already exist where 032 / 035 / 043 have run; repeated so this file is
--     self-contained.
DO $$
DECLARE
    v_type  text;
    v_value text;
BEGIN
    FOR v_type IN
        SELECT DISTINCT format('%I.%I', c.udt_schema, c.udt_name)
          FROM information_schema.columns c
         WHERE c.table_schema = 'customer_core'
           AND c.table_name IN ('document_upload', 'missing_document_request')
           AND c.column_name = 'document_type'
           AND c.data_type = 'USER-DEFINED'
    LOOP
        FOREACH v_value IN ARRAY ARRAY['PAN_CARD', 'PAN_CHANGE_APPLICATION_FORM', 'IDENTITY_PROOF'] LOOP
            EXECUTE format('ALTER TYPE %s ADD VALUE IF NOT EXISTS %L', v_type, v_value);
        END LOOP;
        RAISE NOTICE 'PAN change document types ensured on %', v_type;
    END LOOP;
END $$;


-- ---------------------------------------------------------------------------
-- SECTION 2 — customer_core.pan_change_detail
--
-- One row per PAN_CHANGE service_request. PAN values are stored the way
-- customer_core.customer_identity stores them (pan_encrypted BYTEA + pan_masked
-- + pan_hash), so the apply step copies them across unchanged.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS customer_core.pan_change_detail (
    detail_id               UUID          PRIMARY KEY DEFAULT gen_random_uuid(),
    request_id              UUID          NOT NULL,

    -- PAN on file when the request was created (NULL when the customer had none).
    old_pan_encrypted       BYTEA,
    old_pan_masked          VARCHAR(20),

    -- Requested PAN (may be corrected at data entry until QC).
    new_pan_encrypted       BYTEA         NOT NULL,
    new_pan_masked          VARCHAR(20)   NOT NULL,
    new_pan_hash            VARCHAR(128)  NOT NULL,

    -- Reserved for the PAN validation stage (not implemented yet).
    pan_validation_status   VARCHAR(20)   NOT NULL DEFAULT 'NOT_VALIDATED',
    pan_validated_at        TIMESTAMPTZ,
    pan_validation_response JSONB,

    -- Set when the approved PAN is written to customer_identity.
    applied_at              TIMESTAMPTZ,

    created_at              TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ   NOT NULL DEFAULT NOW(),
    created_by              VARCHAR(100)  NOT NULL,
    updated_by              VARCHAR(100),
    deleted_at              TIMESTAMPTZ,
    version                 INTEGER       NOT NULL DEFAULT 1,
    metadata                JSONB         DEFAULT '{}',

    CONSTRAINT uk_pan_change_request UNIQUE (request_id),
    CONSTRAINT chk_pan_change_validation_status
        CHECK (pan_validation_status IN ('NOT_VALIDATED', 'VALID', 'INVALID', 'ERROR'))
);

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_pan_change_request') THEN
        ALTER TABLE customer_core.pan_change_detail
            ADD CONSTRAINT fk_pan_change_request
            FOREIGN KEY (request_id)
            REFERENCES customer_core.service_request (request_id)
            ON DELETE CASCADE;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_pan_change_new_pan_hash
    ON customer_core.pan_change_detail (new_pan_hash);

-- updated_at trigger (customer_core.update_timestamp() comes from migration 030;
-- re-created here so this file does not depend on it).
CREATE OR REPLACE FUNCTION customer_core.update_timestamp()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS tr_pan_change_timestamp ON customer_core.pan_change_detail;
CREATE TRIGGER tr_pan_change_timestamp
    BEFORE UPDATE ON customer_core.pan_change_detail
    FOR EACH ROW EXECUTE FUNCTION customer_core.update_timestamp();

COMMENT ON TABLE customer_core.pan_change_detail IS
    'Per-request manual PAN change snapshot (request_type PAN_CHANGE, migration 063).';
COMMENT ON COLUMN customer_core.pan_change_detail.new_pan_encrypted IS
    'Requested PAN in the same form as customer_identity.pan_encrypted.';
COMMENT ON COLUMN customer_core.pan_change_detail.pan_validation_status IS
    'Reserved for the PAN validation stage: NOT_VALIDATED until that is built.';


-- ============================================================================
-- VERIFICATION
--   SELECT unnest(enum_range(NULL::customer_core.pli_customer_request_type_enum));
--   SELECT unnest(enum_range(NULL::customer_core.pli_customer_document_type_enum));
--   \d customer_core.pan_change_detail
--
-- ROLLBACK (manual; enum values stay):
--   DROP TABLE IF EXISTS customer_core.pan_change_detail;
-- ============================================================================
