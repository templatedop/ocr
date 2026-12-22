-- ============================================================================
-- Migration: 049_customer_document_backfill_customer_id.sql
-- Description: Phase 1 of retiring customer_core.customer_kyc.
--              customer_kyc only mapped customer_id -> req_id so documents
--              uploaded at customer creation (customer_document.request_id =
--              customer_kyc.req_id) could be found by customer. customer_document
--              has carried customer_id since migration 034, so the link table is
--              redundant. This migration backfills customer_document.customer_id
--              for rows that predate 034 and indexes the column.
--
--              Safe to run BEFORE the application deploy: it only adds data and
--              an index. 050 (the DROP) must run AFTER the new build is live,
--              because the old build still inserts into customer_kyc.
-- Schema:      customer_core
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

-- Only the legacy customer_kyc (with req_id) can be backfilled from. On a fresh
-- database the CPC-style table from 001_cpc_kyc.sql has no req_id; skip then.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'customer_core'
          AND table_name   = 'customer_kyc'
          AND column_name  = 'req_id'
    ) THEN
        UPDATE customer_core.customer_document d
        SET    customer_id = k.customer_id
        FROM   customer_core.customer_kyc k
        WHERE  d.customer_id IS NULL
          AND  d.request_id::text = k.req_id::text;
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_customer_document_customer_id
    ON customer_core.customer_document (customer_id)
    WHERE customer_id IS NOT NULL;

COMMIT;

-- ROLLBACK (manual): DROP INDEX IF EXISTS customer_core.idx_customer_document_customer_id;
-- (the backfilled customer_id values are harmless and are not reverted)
