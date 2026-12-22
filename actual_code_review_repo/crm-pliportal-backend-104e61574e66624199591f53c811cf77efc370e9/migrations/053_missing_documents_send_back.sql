-- ============================================================================
-- Migration: 053_missing_documents_send_back.sql
-- Description: Missing-documents send-back for manual name / address change.
--   1. service_request.document_status:
--        NULL               - never sent back for documents
--        DOCUMENTS_MISSING  - sent back by QC or approver, waiting for documents
--        DOCUMENTS_RECEIVED - every requested document has been confirmed
--   2. Makes sure missing_document_request has the metadata / reminder columns
--      the send-back flow writes. The send-back round is kept in
--      metadata->>'round' (link_generation_count stays 1, so its 1..3 CHECK and the
--      secure-link flow of other request types are untouched).
--   3. Adds the Address Change SOP address proofs to the document-type enum, so
--      any one of them can be uploaded and confirmed as ADDRESS_PROOF.
-- Idempotent: safe to run more than once. Needs PostgreSQL 12+ (enum values are
-- added inside a DO block).
-- ============================================================================

ALTER TABLE customer_core.service_request
    ADD COLUMN IF NOT EXISTS document_status VARCHAR(30) DEFAULT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_sr_document_status'
    ) THEN
        ALTER TABLE customer_core.service_request
            ADD CONSTRAINT chk_sr_document_status
            CHECK (document_status IS NULL
                   OR document_status IN ('DOCUMENTS_MISSING', 'DOCUMENTS_RECEIVED'));
    END IF;
END $$;

COMMENT ON COLUMN customer_core.service_request.document_status IS
    'Missing-documents sub-status: NULL, DOCUMENTS_MISSING or DOCUMENTS_RECEIVED (migration 053).';

CREATE INDEX IF NOT EXISTS idx_sr_document_status
    ON customer_core.service_request (document_status)
    WHERE document_status IS NOT NULL;

-- Columns the send-back flow writes (present in the original NFS schema; added
-- here only if an environment is missing them).
ALTER TABLE customer_core.missing_document_request
    ADD COLUMN IF NOT EXISTS metadata JSONB DEFAULT '{}';
ALTER TABLE customer_core.missing_document_request
    ADD COLUMN IF NOT EXISTS reminder_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE customer_core.missing_document_request
    ADD COLUMN IF NOT EXISTS last_reminder_at TIMESTAMPTZ;

-- Address proof documents (Address Change SOP, item 2: self-attested copy of any
-- one of the following). Added to the enum behind document_upload.document_type
-- and missing_document_request.document_type (pli_customer_document_type_enum
-- after migration 051), found from the columns so the enum name need not be
-- hard-coded. AADHAAR_CARD already exists where 032 / 043 have run.
--   2.1 AADHAAR_CARD, VOTER_ID            2.5 GOVT_ACCOMMODATION_ALLOTMENT_LETTER
--   2.2 PASSPORT                          2.6 ELECTRICITY_BILL, WATER_BILL
--   2.3 DRIVING_LICENCE                   2.7 COMPETENT_AUTHORITY_CERTIFICATE
--   2.4 RATION_CARD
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
        FOREACH v_value IN ARRAY ARRAY[
            'AADHAAR_CARD', 'VOTER_ID', 'PASSPORT', 'DRIVING_LICENCE', 'RATION_CARD',
            'GOVT_ACCOMMODATION_ALLOTMENT_LETTER', 'ELECTRICITY_BILL', 'WATER_BILL',
            'COMPETENT_AUTHORITY_CERTIFICATE'
        ] LOOP
            EXECUTE format('ALTER TYPE %s ADD VALUE IF NOT EXISTS %L', v_type, v_value);
        END LOOP;
        RAISE NOTICE 'Address proof document types ensured on %', v_type;
    END LOOP;
END $$;

-- Verify:
--   SELECT unnest(enum_range(NULL::customer_core.pli_customer_document_type_enum));
