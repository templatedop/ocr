-- ============================================================================
-- Migration: 034_customer_document_photo_supersede.sql
-- Description: Adds customer linkage and an active-record flag to
--              customer_document so a customer's PHOTO document can be
--              superseded rather than silently duplicated.
--
--              Background: customer_document previously had no customer_id
--              column — it was only reachable via request_id -> service_request
--              joins, which don't apply to documents uploaded at customer
--              creation (request_id there is a KYC request id / idempotency
--              key, not an NFS service_request row). Every PHOTO upload
--              (manual upload at creation, or a later Aadhaar eKYC update)
--              therefore just inserted a new row with no way to tell which
--              one is current.
--
--              customer_id is populated going forward by UploadECMSDocument
--              (repo/postgres/document_upload.go); existing rows are left
--              NULL since we cannot reliably backfill them. is_active
--              defaults TRUE for all rows (existing and new) so nothing
--              currently retrievable becomes invisible; UploadECMSDocument
--              flips prior PHOTO rows for the same customer_id to
--              is_active = FALSE immediately before inserting a new one.
--
-- Schema:      customer_core
-- ============================================================================

BEGIN;

SET search_path TO customer_core, public;

ALTER TABLE customer_core.customer_document
    ADD COLUMN IF NOT EXISTS customer_id BIGINT,
    ADD COLUMN IF NOT EXISTS is_active   BOOLEAN NOT NULL DEFAULT TRUE;

CREATE INDEX IF NOT EXISTS idx_customer_document_customer_photo
    ON customer_core.customer_document (customer_id, document_type, is_active)
    WHERE document_type = 'PHOTO';

COMMENT ON COLUMN customer_core.customer_document.customer_id IS
    'Owning customer. Populated for rows inserted after this migration (UploadECMSDocument); NULL on older rows.';
COMMENT ON COLUMN customer_core.customer_document.is_active IS
    'FALSE once a document has been superseded by a newer upload of the same document_type for the same customer_id. Currently only enforced for document_type = PHOTO (see UploadECMSDocument); other document types default TRUE and are never flipped.';

COMMIT;

-- ============================================================================
-- ROLLBACK (manual):
--   DROP INDEX IF EXISTS customer_core.idx_customer_document_customer_photo;
--   ALTER TABLE customer_core.customer_document
--     DROP COLUMN IF EXISTS customer_id,
--     DROP COLUMN IF EXISTS is_active;
-- ============================================================================
